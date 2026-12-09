package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-replay-nonce-window"
)

func testWindowConfig() impl.Config {
	return impl.Config{
		WindowBits: 128,
		MaxStreams: 4,
		MaxAdvance: 4096,
		MaxBatch:   8,
	}
}

func registerStream(t *testing.T, w *impl.ReplayNonceWindow, stream string) {
	t.Helper()
	if err := w.RegisterStream(stream); err != nil {
		t.Fatalf("RegisterStream(%q) failed: %v", stream, err)
	}
}

func acceptNonce(t *testing.T, w *impl.ReplayNonceWindow, stream string, nonce uint64) impl.Verdict {
	t.Helper()
	verdict, err := w.AcceptReplay(stream, nonce)
	if err != nil {
		t.Fatalf("AcceptReplay(%q, %d) failed: %v", stream, nonce, err)
	}
	return verdict
}

func TestAcceptReplayAdmitsFirstNonce(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "arena-1")
	verdict := acceptNonce(t, w, "arena-1", 1)
	if !verdict.Accepted || verdict.Reason != impl.ReasonAccepted {
		t.Fatalf("verdict = %+v, want an accepted nonce", verdict)
	}
	if verdict.High != 1 {
		t.Fatalf("high water mark = %d, want 1", verdict.High)
	}
	if verdict.Words < 0 || verdict.Words > 2 {
		t.Fatalf("words examined = %d, want at most 2", verdict.Words)
	}
	state, ok := w.State("arena-1")
	if !ok || state.StreamID != "arena-1" || state.High != 1 || state.Low != 1 || state.Generation != 1 {
		t.Fatalf("window state = %+v/%v, want high 1 and low 1 at generation 1", state, ok)
	}
	if oldest := w.Oldest("arena-1"); oldest != 1 {
		t.Fatalf("oldest acceptable nonce = %d, want 1", oldest)
	}
	if stats := w.Stats(); stats.Streams != 1 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want one stream and one acceptance", stats)
	}
}

func TestConfigureRejectsNarrowWindow(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	zeroWindow := impl.Config{WindowBits: 0, MaxStreams: 4, MaxAdvance: 4096, MaxBatch: 8}
	if err := w.Configure(zeroWindow); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero window error = %v, want ErrInvalidArgument", err)
	}
	oddWindow := impl.Config{WindowBits: 100, MaxStreams: 4, MaxAdvance: 4096, MaxBatch: 8}
	if err := w.Configure(oddWindow); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("unaligned window error = %v, want ErrInvalidArgument", err)
	}
	good := impl.Config{WindowBits: 256, MaxStreams: 4, MaxAdvance: 2048, MaxBatch: 8}
	if err := w.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := w.Config(); cfg.WindowBits != 256 || cfg.MaxAdvance != 2048 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
}

func TestRegisterStreamRejectsEmptyAndRepeat(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	if err := w.RegisterStream(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty stream error = %v, want ErrInvalidArgument", err)
	}
	registerStream(t, w, "arena-a")
	if err := w.RegisterStream("arena-a"); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("repeat stream error = %v, want ErrStreamExists", err)
	}
	streams := w.Streams()
	if len(streams) != 1 || streams[0] != "arena-a" {
		t.Fatalf("streams = %v, want exactly arena-a", streams)
	}
	if stats := w.Stats(); stats.Streams != 1 {
		t.Fatalf("stream count = %d, want 1", stats.Streams)
	}
}

func TestAcceptReplayRejectsDuplicateNonce(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "arena-1")
	acceptNonce(t, w, "arena-1", 7)
	verdict, err := w.AcceptReplay("arena-1", 7)
	if !errors.Is(err, impl.ErrReplayNonce) {
		t.Fatalf("duplicate nonce error = %v, want ErrReplayNonce", err)
	}
	if verdict.Accepted || verdict.Reason != impl.ReasonReplay {
		t.Fatalf("verdict = %+v, want a replay rejection", verdict)
	}
	if state, ok := w.State("arena-1"); !ok || state.High != 7 {
		t.Fatalf("window state = %+v/%v, want high 7 unchanged", state, ok)
	}
	if stats := w.Stats(); stats.Replays != 1 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want one replay and one acceptance", stats)
	}
}

func TestAcceptReplayRejectsNonceBelowWindow(t *testing.T) {
	cfg := testWindowConfig()
	cfg.WindowBits = 64
	w := impl.NewReplayNonceWindow(cfg)
	registerStream(t, w, "arena-1")
	acceptNonce(t, w, "arena-1", 100)
	verdict, err := w.AcceptReplay("arena-1", 30)
	if !errors.Is(err, impl.ErrStaleNonce) {
		t.Fatalf("old nonce error = %v, want ErrStaleNonce", err)
	}
	if verdict.Accepted || verdict.Reason != impl.ReasonStale {
		t.Fatalf("verdict = %+v, want a stale rejection", verdict)
	}
	if state, ok := w.State("arena-1"); !ok || state.High != 100 || state.Low != 37 {
		t.Fatalf("window state = %+v/%v, want high 100 and low 37", state, ok)
	}
	if stats := w.Stats(); stats.Stale != 1 {
		t.Fatalf("stale count = %d, want 1", stats.Stale)
	}
}

func TestAcceptReplayAdmitsOutOfOrderWindow(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "arena-1")
	for _, nonce := range []uint64{10, 8, 9, 7} {
		verdict := acceptNonce(t, w, "arena-1", nonce)
		if verdict.High != 10 {
			t.Fatalf("high water mark after %d = %d, want 10", nonce, verdict.High)
		}
	}
	if _, err := w.AcceptReplay("arena-1", 8); !errors.Is(err, impl.ErrReplayNonce) {
		t.Fatalf("repeat nonce 8 error = %v, want ErrReplayNonce", err)
	}
	if stats := w.Stats(); stats.Accepted != 4 || stats.Replays != 1 {
		t.Fatalf("stats = %+v, want four acceptances and one replay", stats)
	}
}

func TestAcceptBatchCountsAcceptedAndReplays(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "arena-1")
	result, err := w.AcceptBatch("arena-1", []uint64{3, 4, 4, 5})
	if err != nil {
		t.Fatalf("AcceptBatch failed: %v", err)
	}
	if result.Accepted != 3 || result.Replays != 1 || result.Stale != 0 {
		t.Fatalf("batch result = %+v, want three accepted and one replay", result)
	}
	if len(result.Verdicts) != 4 {
		t.Fatalf("verdict count = %d, want 4", len(result.Verdicts))
	}
	if result.Verdicts[2].Accepted || result.Verdicts[2].Reason != impl.ReasonReplay {
		t.Fatalf("third verdict = %+v, want a replay rejection", result.Verdicts[2])
	}
	if state, ok := w.State("arena-1"); !ok || state.High != 5 {
		t.Fatalf("window state = %+v/%v, want high 5", state, ok)
	}
	stats := w.Stats()
	if stats.Accepted != 3 || stats.Replays != 1 || stats.Batches != 1 {
		t.Fatalf("stats = %+v, want three acceptances, one replay and one batch", stats)
	}
}

func TestAcceptReplayRejectsAdvanceBeyondLimit(t *testing.T) {
	cfg := testWindowConfig()
	cfg.MaxAdvance = 100
	w := impl.NewReplayNonceWindow(cfg)
	registerStream(t, w, "arena-1")
	acceptNonce(t, w, "arena-1", 5)
	verdict, err := w.AcceptReplay("arena-1", 500)
	if !errors.Is(err, impl.ErrNonceTooFar) {
		t.Fatalf("far advance error = %v, want ErrNonceTooFar", err)
	}
	if verdict.Accepted || verdict.Reason != impl.ReasonTooFar {
		t.Fatalf("verdict = %+v, want a too-far rejection", verdict)
	}
	if state, ok := w.State("arena-1"); !ok || state.High != 5 {
		t.Fatalf("window state = %+v/%v, want high 5 unchanged", state, ok)
	}
	if stats := w.Stats(); stats.TooFar != 1 {
		t.Fatalf("too-far count = %d, want 1", stats.TooFar)
	}
	next := acceptNonce(t, w, "arena-1", 50)
	if next.High != 50 {
		t.Fatalf("high water mark after bounded advance = %d, want 50", next.High)
	}
}

func TestSeenReportsKnownNonce(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "arena-1")
	acceptNonce(t, w, "arena-1", 20)
	if !w.Seen("arena-1", 20) {
		t.Fatal("accepted nonce 20 is not reported as seen")
	}
	if w.Seen("arena-1", 19) {
		t.Fatal("nonce 19 is reported as seen although it was never submitted")
	}
	if w.Seen("arena-1", 0) {
		t.Fatal("nonce 0 is reported as seen although it is not a valid nonce")
	}
	if w.Seen("arena-absent", 20) {
		t.Fatal("an unknown stream reported a seen nonce")
	}
	if oldest := w.Oldest("arena-absent"); oldest != 0 {
		t.Fatalf("oldest for unknown stream = %d, want 0", oldest)
	}
}

func TestRetireStreamDropsState(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "arena-a")
	registerStream(t, w, "arena-b")
	if err := w.RetireStream(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty retire error = %v, want ErrInvalidArgument", err)
	}
	if err := w.RetireStream("arena-a"); err != nil {
		t.Fatalf("RetireStream(arena-a) failed: %v", err)
	}
	if _, ok := w.State("arena-a"); ok {
		t.Fatal("retired stream arena-a still reports a window")
	}
	state, ok := w.State("arena-b")
	if !ok || state.High != 0 || state.Low != 1 {
		t.Fatalf("stream arena-b = %+v/%v, want an untouched empty window", state, ok)
	}
	if err := w.RetireStream("arena-a"); !errors.Is(err, impl.ErrStreamMissing) {
		t.Fatalf("repeat retire error = %v, want ErrStreamMissing", err)
	}
	streams := w.Streams()
	if len(streams) != 1 || streams[0] != "arena-b" {
		t.Fatalf("streams = %v, want only arena-b", streams)
	}
}

func TestWindowCheckExaminesAtMostTwoWords(t *testing.T) {
	cfg := testWindowConfig()
	cfg.WindowBits = 128
	w := impl.NewReplayNonceWindow(cfg)
	registerStream(t, w, "arena-1")
	for _, nonce := range []uint64{1, 64, 100} {
		verdict := acceptNonce(t, w, "arena-1", nonce)
		if verdict.Words < 0 || verdict.Words > 2 {
			t.Fatalf("words examined for nonce %d = %d, want at most 2", nonce, verdict.Words)
		}
	}
	stats := w.Stats()
	if stats.LastWords > 2 || stats.MaxWords > 2 {
		t.Fatalf("stats = %+v, want word counts within 2", stats)
	}
	if state, ok := w.State("arena-1"); !ok || state.High != 100 {
		t.Fatalf("window state = %+v/%v, want high 100", state, ok)
	}
}

func TestStreamBudgetRejectsExtraStream(t *testing.T) {
	cfg := testWindowConfig()
	cfg.MaxStreams = 2
	w := impl.NewReplayNonceWindow(cfg)
	registerStream(t, w, "arena-a")
	registerStream(t, w, "arena-b")
	if err := w.RegisterStream("arena-c"); !errors.Is(err, impl.ErrStreamBudget) {
		t.Fatalf("stream budget error = %v, want ErrStreamBudget", err)
	}
	streams := w.Streams()
	if len(streams) != 2 || streams[0] != "arena-a" || streams[1] != "arena-b" {
		t.Fatalf("streams = %v, want the original two streams", streams)
	}
	if _, ok := w.State("arena-c"); ok {
		t.Fatal("the rejected stream was tracked anyway")
	}
}

func TestCheckpointKeepsWindowVisible(t *testing.T) {
	cfg := testWindowConfig()
	w := impl.NewReplayNonceWindow(cfg)
	registerStream(t, w, "match-1")
	for _, nonce := range []uint64{10, 11, 12} {
		acceptNonce(t, w, "match-1", nonce)
	}
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	next := impl.NewReplayNonceWindow(cfg)
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after checkpoint = %d, want 2", generation)
	}
	state, ok := next.State("match-1")
	if !ok || state.High != 12 || state.Low != 1 || state.Generation != 2 {
		t.Fatalf("restored window = %+v/%v, want high 12 and low 1 at generation 2", state, ok)
	}
	if oldest := next.Oldest("match-1"); oldest != 1 {
		t.Fatalf("restored oldest nonce = %d, want 1", oldest)
	}
	registerStream(t, next, "match-2")
	verdict := acceptNonce(t, next, "match-2", 5)
	if !verdict.Accepted || verdict.High != 5 {
		t.Fatalf("verdict on a fresh stream = %+v, want an accepted nonce 5", verdict)
	}
}

func TestMalformedStateKeepsWindowIntact(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "match-1")
	acceptNonce(t, w, "match-1", 10)
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	cut := data[:len(data)/2]
	if err := w.Restore(cut); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated state error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil state error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore([]byte("not-a-window-state")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage state error = %v, want ErrBadSnapshot", err)
	}
	state, ok := w.State("match-1")
	if !ok || state.High != 10 {
		t.Fatalf("window after rejected states = %+v/%v, want high 10", state, ok)
	}
	if !w.Seen("match-1", 10) {
		t.Fatal("accepted nonce 10 was lost after rejected states")
	}
}

func TestConcurrentReplaysAdmitDistinctNonces(t *testing.T) {
	w := impl.NewReplayNonceWindow(testWindowConfig())
	registerStream(t, w, "live")
	const workers = 8
	verdicts := make([]impl.Verdict, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			verdict, err := w.AcceptReplay("live", uint64(idx+1))
			verdicts[idx] = verdict
			errs[idx] = err
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent AcceptReplay(%d) failed: %v", i+1, err)
		}
	}
	for i, verdict := range verdicts {
		if !verdict.Accepted {
			t.Fatalf("nonce %d = %+v, want it accepted", i+1, verdict)
		}
	}
	state, ok := w.State("live")
	if !ok || state.High != workers {
		t.Fatalf("window state = %+v/%v, want high %d", state, ok, workers)
	}
	stats := w.Stats()
	if stats.Accepted != workers || stats.Streams != 1 {
		t.Fatalf("stats = %+v, want %d acceptances on one stream", stats, workers)
	}
	for i := 0; i < workers; i++ {
		if !w.Seen("live", uint64(i+1)) {
			t.Fatalf("nonce %d is not recorded after the concurrent run", i+1)
		}
	}
}
