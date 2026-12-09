package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-ip-reputation-window"
)

func windowTestConfig() impl.Config {
	return impl.Config{
		WindowSlots:    8,
		MaxAddresses:   16,
		BlockThreshold: 5,
	}
}

func mustObserve(t *testing.T, w *impl.ReputationWindow, address string, weight int) impl.Verdict {
	t.Helper()
	verdict, err := w.Observe(impl.Observation{Address: address, Weight: weight})
	if err != nil {
		t.Fatalf("Observe(%q, %d) failed: %v", address, weight, err)
	}
	return verdict
}

func mustScore(t *testing.T, w *impl.ReputationWindow, address string) int {
	t.Helper()
	score, err := w.Score(address)
	if err != nil {
		t.Fatalf("Score(%q) failed: %v", address, err)
	}
	return score
}

func mustAllow(t *testing.T, w *impl.ReputationWindow, address string) bool {
	t.Helper()
	allowed, err := w.Allow(address)
	if err != nil {
		t.Fatalf("Allow(%q) failed: %v", address, err)
	}
	return allowed
}

func mustSnapshot(t *testing.T, w *impl.ReputationWindow) []byte {
	t.Helper()
	snapshot, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	return snapshot
}

func TestObserveAccumulatesScoreAndWindowState(t *testing.T) {
	w := impl.NewReputationWindow(windowTestConfig())

	first := mustObserve(t, w, "203.0.113.9", 2)
	if first.Score != 2 || first.SampleCount != 1 || first.Evicted != 0 || !first.Allowed {
		t.Fatalf("first verdict = %+v, want score 2, one sample, allowed", first)
	}

	second := mustObserve(t, w, "203.0.113.9", 3)
	if second.Score != 5 || second.SampleCount != 2 || second.Allowed {
		t.Fatalf("second verdict = %+v, want score 5 and denial at the threshold", second)
	}

	state, ok := w.Window("203.0.113.9")
	if !ok || state.Score != 5 || state.SampleCount != 2 || state.Allowed {
		t.Fatalf("window = %+v/%v, want score 5, two samples, denied", state, ok)
	}

	stats := w.Stats()
	if stats.Observations != 2 || stats.Addresses != 1 || stats.Evictions != 0 {
		t.Fatalf("stats = %+v, want two observations on one address", stats)
	}
}

func TestObserveEvictsOldestWhenWindowFull(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 3
	cfg.BlockThreshold = 100
	w := impl.NewReputationWindow(cfg)

	for _, weight := range []int{1, 2, 3} {
		verdict := mustObserve(t, w, "198.51.100.24", weight)
		if verdict.Evicted != 0 {
			t.Fatalf("verdict for weight %d evicted %d, want 0 before the window is full", weight, verdict.Evicted)
		}
	}
	if score := mustScore(t, w, "198.51.100.24"); score != 6 {
		t.Fatalf("score before eviction = %d, want 6", score)
	}

	verdict := mustObserve(t, w, "198.51.100.24", 2)
	if verdict.Evicted != 1 || verdict.Score != 7 || verdict.SampleCount != 3 {
		t.Fatalf("verdict after overflow = %+v, want eviction of weight 1 and score 7", verdict)
	}

	state, ok := w.Window("198.51.100.24")
	if !ok || state.Score != 7 || state.SampleCount != 3 {
		t.Fatalf("window = %+v/%v, want score 7 with three samples", state, ok)
	}
	if stats := w.Stats(); stats.Evictions != 1 || stats.Observations != 4 {
		t.Fatalf("stats = %+v, want one eviction after four observations", stats)
	}
}

func TestAllowDeniesExactlyAtThreshold(t *testing.T) {
	cfg := windowTestConfig()
	cfg.BlockThreshold = 4
	w := impl.NewReputationWindow(cfg)

	if !mustAllow(t, w, "192.0.2.31") {
		t.Fatal("an address with no history was denied")
	}
	if verdict := mustObserve(t, w, "192.0.2.31", 3); !verdict.Allowed || verdict.Score != 3 {
		t.Fatalf("verdict = %+v, want score 3 still allowed", verdict)
	}
	verdict := mustObserve(t, w, "192.0.2.31", 1)
	if verdict.Score != 4 || verdict.Allowed {
		t.Fatalf("verdict = %+v, want score 4 denied exactly at the threshold", verdict)
	}
	if mustAllow(t, w, "192.0.2.31") {
		t.Fatal("Allow returned true at the blocking threshold")
	}
}

func TestUnknownAddressScoresZeroAndIsAllowed(t *testing.T) {
	w := impl.NewReputationWindow(windowTestConfig())

	if score := mustScore(t, w, "198.51.100.77"); score != 0 {
		t.Fatalf("Score of an unseen address = %d, want 0", score)
	}
	if !mustAllow(t, w, "198.51.100.77") {
		t.Fatal("an unseen address was denied")
	}
	if _, ok := w.Window("198.51.100.77"); ok {
		t.Fatal("a read created a window for an unseen address")
	}
	if stats := w.Stats(); stats.Addresses != 0 || stats.Observations != 0 {
		t.Fatalf("stats = %+v, want no activity for an unseen address", stats)
	}
}

func TestObserveRejectsOutOfRangeWeight(t *testing.T) {
	w := impl.NewReputationWindow(windowTestConfig())

	for _, weight := range []int{-1, 0, 4, 9} {
		if _, err := w.Observe(impl.Observation{Address: "203.0.113.40", Weight: weight}); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Observe weight %d error = %v, want ErrInvalidArgument", weight, err)
		}
	}
	if score := mustScore(t, w, "203.0.113.40"); score != 0 {
		t.Fatalf("score after rejected observations = %d, want 0", score)
	}
	if _, ok := w.Window("203.0.113.40"); ok {
		t.Fatal("a rejected observation created a window")
	}
	if stats := w.Stats(); stats.Rejected != 4 || stats.Observations != 0 {
		t.Fatalf("stats = %+v, want four rejections and no observations", stats)
	}
}

func TestRestartKeepsWindowScoreAndDenial(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 4
	cfg.BlockThreshold = 5
	w := impl.NewReputationWindow(cfg)

	mustObserve(t, w, "203.0.113.61", 2)
	mustObserve(t, w, "203.0.113.61", 2)
	snapshot := mustSnapshot(t, w)

	restarted := impl.NewReputationWindow(cfg)
	if err := restarted.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}

	state, ok := restarted.Window("203.0.113.61")
	if !ok || state.SampleCount != 2 || state.Score != 4 || !state.Allowed {
		t.Fatalf("restored window = %+v/%v, want two samples with score 4 allowed", state, ok)
	}
	if score := mustScore(t, restarted, "203.0.113.61"); score != 4 {
		t.Fatalf("restored score = %d, want the pre-restart value 4", score)
	}
	if !mustAllow(t, restarted, "203.0.113.61") {
		t.Fatal("restored address was denied below the threshold")
	}
}

func TestRestartKeepsVisibleScore(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 4
	cfg.BlockThreshold = 6
	w := impl.NewReputationWindow(cfg)

	for i := 0; i < 3; i++ {
		mustObserve(t, w, "198.51.100.90", 2)
	}
	snapshot := mustSnapshot(t, w)

	restarted := impl.NewReputationWindow(cfg)
	if err := restarted.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}

	state, ok := restarted.Window("198.51.100.90")
	if !ok || state.SampleCount != 3 || state.Score != 6 || state.Allowed {
		t.Fatalf("restored window = %+v/%v, want three samples with score 6 denied", state, ok)
	}
	if score := mustScore(t, restarted, "198.51.100.90"); score != 6 {
		t.Fatalf("restored score = %d, want the pre-restart value 6", score)
	}
	if mustAllow(t, restarted, "198.51.100.90") {
		t.Fatal("restored address was allowed at the blocking threshold")
	}
}

func TestRestartRejectsMalformedSnapshotWithoutStateLoss(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 4
	cfg.BlockThreshold = 4
	w := impl.NewReputationWindow(cfg)

	mustObserve(t, w, "203.0.113.120", 3)
	mustObserve(t, w, "203.0.113.120", 3)
	snapshot := mustSnapshot(t, w)

	malformed := [][]byte{nil, {}, []byte("{"), snapshot[:len(snapshot)/2]}
	for _, data := range malformed {
		if err := w.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%d bytes) error = %v, want ErrBadSnapshot", len(data), err)
		}
		if score := mustScore(t, w, "203.0.113.120"); score != 6 {
			t.Fatalf("score after rejected restore = %d, want 6", score)
		}
		if mustAllow(t, w, "203.0.113.120") {
			t.Fatal("a rejected restore changed the blocking decision")
		}
	}
	if stats := w.Stats(); stats.Restores != 0 || stats.Observations != 2 {
		t.Fatalf("stats = %+v, want no successful restore and two observations", stats)
	}
}

func TestRestoreReplacesExistingState(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 4
	cfg.MaxAddresses = 4
	cfg.BlockThreshold = 10

	source := impl.NewReputationWindow(cfg)
	mustObserve(t, source, "203.0.113.140", 3)
	snapshot := mustSnapshot(t, source)

	target := impl.NewReputationWindow(cfg)
	mustObserve(t, target, "198.51.100.140", 2)
	mustObserve(t, target, "198.51.100.140", 2)
	if err := target.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}

	if score := mustScore(t, target, "203.0.113.140"); score != 3 {
		t.Fatalf("restored score = %d, want 3", score)
	}
	if _, ok := target.Window("198.51.100.140"); ok {
		t.Fatal("the previous window survived a full restore")
	}
	if stats := target.Stats(); stats.Addresses != 1 || stats.Restores != 1 {
		t.Fatalf("stats = %+v, want exactly the restored address after one restore", stats)
	}

	verdict := mustObserve(t, target, "203.0.113.140", 1)
	if verdict.Score != 4 || verdict.Evicted != 0 {
		t.Fatalf("verdict after restored continuation = %+v, want score 4 with no eviction", verdict)
	}
}

func TestConcurrentObserveKeepsSampleCount(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 256
	cfg.MaxAddresses = 16
	cfg.BlockThreshold = 1000
	w := impl.NewReputationWindow(cfg)

	const workers = 16
	const perWorker = 8
	start := make(chan struct{})
	errs := make(chan error, workers*perWorker)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < perWorker; j++ {
				verdict, err := w.Observe(impl.Observation{Address: "203.0.113.160", Weight: 1})
				if err != nil {
					errs <- err
					return
				}
				if !verdict.Allowed {
					errs <- errors.New("an observation below the threshold was denied")
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Observe failed: %v", err)
	}

	state, ok := w.Window("203.0.113.160")
	if !ok || state.SampleCount != 128 {
		t.Fatalf("window = %+v/%v, want 128 retained samples", state, ok)
	}
}

func TestConcurrentObserveAtFullWindowKeepsLiveSlots(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 3
	cfg.MaxAddresses = 4
	cfg.BlockThreshold = 100
	w := impl.NewReputationWindow(cfg)

	for _, weight := range []int{1, 2, 3} {
		mustObserve(t, w, "198.51.100.160", weight)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := w.Observe(impl.Observation{Address: "198.51.100.160", Weight: 2}); err != nil {
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Observe failed: %v", err)
	}

	state, ok := w.Window("198.51.100.160")
	if !ok || state.SampleCount != 3 {
		t.Fatalf("window = %+v/%v, want three retained slots after racing writes", state, ok)
	}
}

func TestConcurrentObserveIsolatesAddresses(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 64
	cfg.MaxAddresses = 16
	cfg.BlockThreshold = 1000
	w := impl.NewReputationWindow(cfg)

	addresses := []string{
		"203.0.113.201", "203.0.113.202", "203.0.113.203", "203.0.113.204",
		"203.0.113.205", "203.0.113.206", "203.0.113.207", "203.0.113.208",
	}
	const perAddress = 25
	start := make(chan struct{})
	errs := make(chan error, len(addresses)*perAddress)
	var wg sync.WaitGroup
	for _, address := range addresses {
		address := address
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < perAddress; j++ {
				if _, err := w.Observe(impl.Observation{Address: address, Weight: 1}); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Observe failed: %v", err)
	}

	for _, address := range addresses {
		state, ok := w.Window(address)
		if !ok || state.SampleCount != perAddress {
			t.Fatalf("window of %s = %+v/%v, want %d retained samples", address, state, ok, perAddress)
		}
	}
}

func TestSlideEvictsOneSampleAndUpdatesScore(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 4
	cfg.BlockThreshold = 10
	w := impl.NewReputationWindow(cfg)

	for _, weight := range []int{1, 2, 3} {
		mustObserve(t, w, "192.0.2.170", weight)
	}

	score, err := w.Slide("192.0.2.170")
	if err != nil {
		t.Fatalf("Slide() failed: %v", err)
	}
	if score != 5 {
		t.Fatalf("score after first slide = %d, want 5", score)
	}
	state, ok := w.Window("192.0.2.170")
	if !ok || state.SampleCount != 2 || state.Score != 5 {
		t.Fatalf("window after first slide = %+v/%v, want two samples and score 5", state, ok)
	}

	if score, err = w.Slide("192.0.2.170"); err != nil || score != 3 {
		t.Fatalf("second slide = %d/%v, want score 3", score, err)
	}
	if score, err = w.Slide("192.0.2.170"); err != nil || score != 0 {
		t.Fatalf("third slide = %d/%v, want score 0", score, err)
	}
	if score := mustScore(t, w, "192.0.2.170"); score != 0 {
		t.Fatalf("score after all samples slid out = %d, want 0", score)
	}
	state, ok = w.Window("192.0.2.170")
	if !ok || state.SampleCount != 0 || state.Score != 0 || !state.Allowed {
		t.Fatalf("empty window = %+v/%v, want zero samples allowed", state, ok)
	}

	removed, err := w.Sweep()
	if err != nil {
		t.Fatalf("Sweep() failed: %v", err)
	}
	if removed != 1 {
		t.Fatalf("Sweep removed %d windows, want 1", removed)
	}
	if _, ok := w.Window("192.0.2.170"); ok {
		t.Fatal("the empty window survived the sweep")
	}
	if _, err := w.Slide("192.0.2.170"); !errors.Is(err, impl.ErrNotFound) {
		t.Fatalf("Slide on a swept window error = %v, want ErrNotFound", err)
	}
	if stats := w.Stats(); stats.Evictions != 3 {
		t.Fatalf("stats = %+v, want three evictions", stats)
	}
}

func TestResetReleasesAddressCapacity(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 4
	cfg.MaxAddresses = 1
	cfg.BlockThreshold = 10
	w := impl.NewReputationWindow(cfg)

	mustObserve(t, w, "203.0.113.220", 2)
	if _, err := w.Observe(impl.Observation{Address: "198.51.100.220", Weight: 1}); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("Observe beyond capacity error = %v, want ErrCapacity", err)
	}
	if err := w.Reset("203.0.113.220"); err != nil {
		t.Fatalf("Reset() failed: %v", err)
	}
	if _, ok := w.Window("203.0.113.220"); ok {
		t.Fatal("the reset window is still visible")
	}
	verdict := mustObserve(t, w, "198.51.100.220", 1)
	if verdict.Score != 1 || !verdict.Allowed || verdict.SampleCount != 1 {
		t.Fatalf("verdict after capacity release = %+v, want score 1 allowed", verdict)
	}
	if stats := w.Stats(); stats.Resets != 1 || stats.Rejected != 1 || stats.Addresses != 1 {
		t.Fatalf("stats = %+v, want one reset, one rejection and one live address", stats)
	}
}

func TestStatsReportObservationsEvictionsAndRestores(t *testing.T) {
	cfg := windowTestConfig()
	cfg.WindowSlots = 2
	cfg.MaxAddresses = 4
	cfg.BlockThreshold = 3
	w := impl.NewReputationWindow(cfg)

	mustObserve(t, w, "203.0.113.240", 1)
	mustObserve(t, w, "203.0.113.240", 2)
	mustObserve(t, w, "203.0.113.240", 2)
	if _, err := w.Observe(impl.Observation{Address: "203.0.113.240", Weight: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("invalid observation error = %v, want ErrInvalidArgument", err)
	}
	if _, err := w.Slide("203.0.113.240"); err != nil {
		t.Fatalf("Slide() failed: %v", err)
	}
	if err := w.Reset("203.0.113.240"); err != nil {
		t.Fatalf("Reset() failed: %v", err)
	}

	snapshot := mustSnapshot(t, w)
	restarted := impl.NewReputationWindow(cfg)
	if err := restarted.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	stats := restarted.Stats()
	if stats.Observations != 3 || stats.Rejected != 1 || stats.Evictions != 2 || stats.Resets != 1 || stats.Restores != 1 {
		t.Fatalf("restored stats = %+v, want 3 observations, 1 rejection, 2 evictions, 1 reset and 1 restore", stats)
	}
	if stats.Addresses != 0 {
		t.Fatalf("restored stats address count = %d, want 0", stats.Addresses)
	}
}
