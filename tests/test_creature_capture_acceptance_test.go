package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-dev-17"
)

func newConcurrentCaptureWarden(t *testing.T) *impl.CreatureCaptureWarden {
	t.Helper()
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	for i := 0; i < 64; i++ {
		mustRegisterPlayer(t, w, fmt.Sprintf("scout-%02d", i), 1)
	}
	mustRegisterTool(t, w, "net", 20, 64)
	mustSetCaptureHealth(t, w, "boar", 10)
	return w
}

func TestAcceptanceConcurrentInitiateWriteBudget(t *testing.T) {
	const rounds = 64
	var maxWrites int64
	for round := 0; round < rounds; round++ {
		w := newConcurrentCaptureWarden(t)
		if writes := w.StateWrites(); writes != 0 {
			t.Fatalf("round %d setup writes = %d, want 0", round, writes)
		}
		w.ResetRuntimeStateWrites()

		start := make(chan struct{})
		errs := make(chan error, 64)
		var wg sync.WaitGroup
		for i := 0; i < 64; i++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				<-start
				_, err := w.Initiate("boar", fmt.Sprintf("scout-%02d", index), "net")
				errs <- err
			}(i)
		}
		close(start)
		wg.Wait()
		close(errs)

		wins := 0
		for err := range errs {
			if err == nil {
				wins++
				continue
			}
			if !errors.Is(err, impl.ErrTargetOccupied) {
				t.Fatalf("round %d concurrent initiate error = %v, want ErrTargetOccupied", round, err)
			}
		}
		if wins != 1 {
			t.Fatalf("round %d winning initiates = %d, want 1", round, wins)
		}
		writes := w.RuntimeStateWrites()
		if writes > maxWrites {
			maxWrites = writes
		}
		if writes > 2 {
			t.Fatalf("round %d state writes = %d, want <= 2", round, writes)
		}
		if charges := w.ToolCharges("net"); charges != 63 {
			t.Fatalf("round %d tool charges = %d, want 63", round, charges)
		}
		session, ok := w.Session("boar")
		if !ok || session.NextShake != 1 || session.ToolID != "net" {
			t.Fatalf("round %d session = %+v, %v, want one live occupation", round, session, ok)
		}
		stats := w.Stats()
		if stats.Initiations != 1 || stats.Rejected != 63 {
			t.Fatalf("round %d stats = %+v, want one initiation and 63 rejections", round, stats)
		}
	}
	t.Logf("rounds=%d maxStateWrites=%d concurrentInitiations=64 winners=1", rounds, maxWrites)
}

func TestAcceptanceConcurrentNonOccupantShakesRejected(t *testing.T) {
	w := newConcurrentCaptureWarden(t)
	mustInitiateCapture(t, w, "boar", "scout-00", "net")
	w.ResetRuntimeStateWrites()
	charges := w.ToolCharges("net")

	start := make(chan struct{})
	errs := make(chan error, 63)
	var wg sync.WaitGroup
	for i := 1; i < 64; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			_, err := w.Shake("boar", fmt.Sprintf("scout-%02d", index), index%5)
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if !errors.Is(err, impl.ErrNotOccupant) {
			t.Fatalf("non-occupant shake error = %v, want ErrNotOccupant", err)
		}
	}
	if writes := w.RuntimeStateWrites(); writes != 0 {
		t.Fatalf("rejected non-occupant shakes wrote state %d times, want 0", writes)
	}
	if after := w.ToolCharges("net"); after != charges {
		t.Fatalf("tool charges after rejected shakes = %d, want %d", after, charges)
	}
	if session, ok := w.Session("boar"); !ok || session.PlayerID != "scout-00" {
		t.Fatalf("occupation after rejected shakes = %+v, %v, want scout-00", session, ok)
	}
	t.Logf("rejectedNonOccupantShakes=63 stateWrites=0 charges=%d", charges)
}

func TestAcceptanceCooldownRejectionsConsumeNothing(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "wolf", 1)
	for i := 0; i < 64; i++ {
		mustRegisterPlayer(t, w, fmt.Sprintf("scout-%02d", i), 1)
	}
	mustRegisterTool(t, w, "net", 20, 64)
	mustSetCaptureHealth(t, w, "wolf", 0)

	// Force a deterministic shake miss and enter cooldown.
	mustRegisterTool(t, w, "frail-net", 0, 64)
	mustInitiateCapture(t, w, "wolf", "scout-00", "frail-net")
	result := mustShake(t, w, "wolf", "scout-00", 1)
	if result.Captured || !result.Escaped || result.Cooldown != 4 {
		t.Fatalf("failed shake = %+v, want an escape and four-frame cooldown", result)
	}
	if session, ok := w.Session("wolf"); ok {
		t.Fatalf("escaped target still occupied: %+v", session)
	}
	w.ResetRuntimeStateWrites()
	charges := w.ToolCharges("frail-net")

	start := make(chan struct{})
	errs := make(chan error, 64)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			_, err := w.Initiate("wolf", fmt.Sprintf("scout-%02d", index), "frail-net")
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if !errors.Is(err, impl.ErrCooldown) {
			t.Fatalf("cooldown initiate error = %v, want ErrCooldown", err)
		}
	}
	if writes := w.RuntimeStateWrites(); writes != 0 {
		t.Fatalf("rejected cooldown initiates wrote state %d times, want 0", writes)
	}
	if after := w.ToolCharges("frail-net"); after != charges {
		t.Fatalf("tool charges after cooldown rejects = %d, want %d", after, charges)
	}

	if _, err := w.AdvanceFrame(4); err != nil {
		t.Fatalf("AdvanceFrame failed: %v", err)
	}
	if _, err := w.Initiate("wolf", "scout-17", "frail-net"); err != nil {
		t.Fatalf("Initiate after cooldown failed: %v", err)
	}
}

func TestAcceptanceCompensationAccumulatesAndCaps(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 0, 10)
	mustSetCaptureHealth(t, w, "boar", 0)

	wants := []int{5, 10, 15, 20, 20, 20}
	for i, want := range wants {
		session := mustInitiateCapture(t, w, "boar", "scout", "net")
		wantBefore := 0
		if i > 0 {
			wantBefore = i * 5
			if wantBefore > 20 {
				wantBefore = 20
			}
		}
		if session.CaptureValue != wantBefore {
			t.Fatalf("attempt %d session value = %d", i, session.CaptureValue)
		}
		result := mustShake(t, w, "boar", "scout", 1)
		if result.Captured {
			t.Fatalf("attempt %d failed shake was counted as a capture: %+v", i, result)
		}
		if !result.Escaped {
			t.Fatalf("attempt %d shake = %+v, want an escape", i, result)
		}
		if _, err := w.AdvanceFrame(4); err != nil {
			t.Fatalf("attempt %d AdvanceFrame failed: %v", i, err)
		}
		value, err := w.CaptureValue("boar", "scout", "net")
		if err != nil {
			t.Fatalf("attempt %d CaptureValue failed: %v", i, err)
		}
		if value != want {
			t.Fatalf("attempt %d compensated value = %d, want %d", i, value, want)
		}
	}
	if stats := w.Stats(); stats.Captures != 0 || stats.Escapes != len(wants) {
		t.Fatalf("stats after failed attempts = %+v, want zero captures and %d escapes", stats, len(wants))
	}
}

func TestAcceptancePartialShakeFailureDoesNotCapture(t *testing.T) {
	w := impl.NewCreatureCaptureWarden(defaultCaptureConfig())
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 35, 2)
	mustSetCaptureHealth(t, w, "boar", 20)
	session := mustInitiateCapture(t, w, "boar", "scout", "net")
	if session.CaptureValue != 55 {
		t.Fatalf("capture value = %d, want 55", session.CaptureValue)
	}
	first := mustShake(t, w, "boar", "scout", 1)
	if !first.Passed || first.Captured || first.Escaped || first.NextShake != 2 {
		t.Fatalf("first shake = %+v, want a pass without capture", first)
	}
	second := mustShake(t, w, "boar", "scout", 2)
	if second.Passed || second.Captured || !second.Escaped {
		t.Fatalf("second shake = %+v, want an escape, not a capture", second)
	}
	if _, ok := w.Session("boar"); ok {
		t.Fatalf("partial failure left the occupation behind")
	}
	if stats := w.Stats(); stats.Captures != 0 || stats.Escapes != 1 {
		t.Fatalf("stats after partial failure = %+v, want zero captures and one escape", stats)
	}
}

func TestAcceptanceSnapshotKeepsCooldownAndCompensation(t *testing.T) {
	cfg := defaultCaptureConfig()
	w := impl.NewCreatureCaptureWarden(cfg)
	mustRegisterCreature(t, w, "boar", 1)
	mustRegisterPlayer(t, w, "scout", 1)
	mustRegisterTool(t, w, "net", 0, 5)
	mustSetCaptureHealth(t, w, "boar", 0)
	mustInitiateCapture(t, w, "boar", "scout", "net")
	result := mustShake(t, w, "boar", "scout", 1)
	if result.Captured || !result.Escaped {
		t.Fatalf("failed shake = %+v, want an escape", result)
	}

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCreatureCaptureWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != w.Config() || restored.StateWrites() != w.StateWrites() {
		t.Fatalf("restored config/writes = %+v/%d, want %+v/%d", restored.Config(), restored.StateWrites(), w.Config(), w.StateWrites())
	}
	if restored.Stats() != w.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", restored.Stats(), w.Stats())
	}
	if _, err := restored.Initiate("boar", "scout", "net"); !errors.Is(err, impl.ErrCooldown) {
		t.Fatalf("restored cooldown initiate error = %v, want ErrCooldown", err)
	}
	if ended, err := restored.AdvanceFrame(4); err != nil || ended != 1 {
		t.Fatalf("restored AdvanceFrame = %d, %v, want one ended cooldown", ended, err)
	}
	value, err := restored.CaptureValue("boar", "scout", "net")
	if err != nil {
		t.Fatalf("restored CaptureValue failed: %v", err)
	}
	if value != 5 {
		t.Fatalf("restored compensated value = %d, want 5", value)
	}
	session, err := restored.Initiate("boar", "scout", "net")
	if err != nil {
		t.Fatalf("restored initiate failed: %v", err)
	}
	if session.CaptureValue != 5 || session.NextShake != 1 {
		t.Fatalf("restored session = %+v, want value 5 at shake 1", session)
	}
}

func TestAcceptanceConcurrentInvalidRequestsStayAtomic(t *testing.T) {
	w := newConcurrentCaptureWarden(t)
	mustInitiateCapture(t, w, "boar", "scout-00", "net")
	w.ResetRuntimeStateWrites()
	charges := w.ToolCharges("net")
	type result struct {
		kind int
		err  error
	}

	start := make(chan struct{})
	results := make(chan result, 64)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			var err error
			switch index % 4 {
			case 0:
				_, err = w.Initiate("", "scout-00", "net")
			case 1:
				_, err = w.Shake("boar", "", index)
			case 2:
				err = w.Release("", "scout-00")
			default:
				_, err = w.Shake("boar", "scout-00", 0)
			}
			results <- result{kind: index % 4, err: err}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	for outcome := range results {
		if outcome.kind == 3 {
			if !errors.Is(outcome.err, impl.ErrShakeOrder) {
				t.Fatalf("out-of-order shake error = %v, want ErrShakeOrder", outcome.err)
			}
			continue
		}
		if !errors.Is(outcome.err, impl.ErrInvalidRequest) {
			t.Fatalf("invalid request error = %v, want ErrInvalidRequest", outcome.err)
		}
	}
	if writes := w.StateWrites(); writes != 0 {
		t.Fatalf("invalid/out-of-order requests wrote state %d times, want 0", writes)
	}
	if after := w.ToolCharges("net"); after != charges {
		t.Fatalf("tool charges after rejected invalid requests = %d, want %d", after, charges)
	}
	if session, ok := w.Session("boar"); !ok || session.PlayerID != "scout-00" {
		t.Fatalf("occupation after rejected invalid requests = %+v, %v", session, ok)
	}
	if _, err := w.AdvanceFrame(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative AdvanceFrame error = %v, want ErrInvalidRequest", err)
	}
}
