package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-darts-checkout-ledger"
)

func testDartsConfig() impl.DartsConfig {
	return impl.DartsConfig{
		MaxMatches: 8,
		MaxPlayers: 4,
		MaxThrow:   60,
		MaxThrows:  12,
	}
}

func newTestDartsLedger(t *testing.T) *impl.DartsCheckoutLedger {
	t.Helper()
	return impl.NewDartsCheckoutLedger(testDartsConfig())
}

func openTestDartsMatch(t *testing.T, l *impl.DartsCheckoutLedger, id string, start int64) impl.Match {
	t.Helper()
	match, err := l.OpenMatch(id, "alice", "bob", start)
	if err != nil {
		t.Fatalf("OpenMatch(%q) failed: %v", id, err)
	}
	return match
}

func throwTestDart(t *testing.T, l *impl.DartsCheckoutLedger, matchID, throwID, player string, points int64) impl.Throw {
	t.Helper()
	thr, err := l.ThrowDarts(matchID, throwID, player, points)
	if err != nil {
		t.Fatalf("ThrowDarts(%q) failed: %v", throwID, err)
	}
	return thr
}

func TestOpenMatchStartsScore(t *testing.T) {
	l := newTestDartsLedger(t)
	match := openTestDartsMatch(t, l, "match-1", 501)
	if match.ID != "match-1" || match.Home != "alice" || match.Away != "bob" ||
		match.Turn != "alice" || match.State != impl.MatchActive || match.Winner != "" || match.Throws != 0 {
		t.Fatalf("match = %+v, want an active match with alice to throw", match)
	}
	alice, ok := l.Player("match-1", "alice")
	if !ok || alice.Remaining != 501 || alice.Busts != 0 || alice.Checkouts != 0 {
		t.Fatalf("alice = %+v/%v, want 501 remaining", alice, ok)
	}
	bob, ok := l.Player("match-1", "bob")
	if !ok || bob.Remaining != 501 {
		t.Fatalf("bob = %+v/%v, want 501 remaining", bob, ok)
	}
	if scores := l.Scores("match-1"); len(scores) != 2 {
		t.Fatalf("scores = %+v, want two", scores)
	}
	if active := l.ActiveMatches(); len(active) != 1 || active[0] != "match-1" {
		t.Fatalf("active = %+v, want match-1", active)
	}
	if stats := l.Stats(); stats.Matches != 1 || stats.Players != 2 {
		t.Fatalf("stats = %+v, want one match with two players", stats)
	}
}

func TestConfigureReplacesDartsBounds(t *testing.T) {
	l := newTestDartsLedger(t)
	cfg := impl.DartsConfig{
		MaxMatches: 12,
		MaxPlayers: 4,
		MaxThrow:   60,
		MaxThrows:  20,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		openTestDartsMatch(t, l, fmt.Sprintf("match-cfg-%02d", i), 301)
	}
	if stats := l.Stats(); stats.Matches != 12 {
		t.Fatalf("stats = %+v, want twelve matches", stats)
	}
}

func TestOpenMatchCustomStart(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 301)
	if got := l.Remaining("match-1", "alice"); got != 301 {
		t.Fatalf("alice remaining = %d, want 301", got)
	}
	if got := l.Remaining("match-1", "bob"); got != 301 {
		t.Fatalf("bob remaining = %d, want 301", got)
	}
	if got := l.Turn("match-1"); got != "alice" {
		t.Fatalf("turn = %q, want alice", got)
	}
}

func TestThrowSubtractsScore(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 501)
	thrown := throwTestDart(t, l, "match-1", "throw-1", "alice", 60)
	if thrown.Player != "alice" || thrown.Points != 60 || thrown.Remaining != 441 || thrown.State != impl.ThrowScored {
		t.Fatalf("throw = %+v, want alice scoring 60 down to 441", thrown)
	}
	if got := l.Remaining("match-1", "alice"); got != 441 {
		t.Fatalf("alice remaining = %d, want 441", got)
	}
	if got := l.Turn("match-1"); got != "bob" {
		t.Fatalf("turn = %q, want bob", got)
	}
	if got := l.ThrowCount("match-1"); got != 1 {
		t.Fatalf("throw count = %d, want 1", got)
	}
	if throws := l.Throws("match-1"); len(throws) != 1 || throws[0].Points != 60 {
		t.Fatalf("throws = %+v, want one sixty-point throw", throws)
	}
	if stats := l.Stats(); stats.Throws != 1 || stats.Checkouts != 0 {
		t.Fatalf("stats = %+v, want one throw", stats)
	}
}

func TestTurnAlternates(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 501)
	throwTestDart(t, l, "match-1", "throw-1", "alice", 60)
	throwTestDart(t, l, "match-1", "throw-2", "bob", 45)
	if got := l.Remaining("match-1", "alice"); got != 441 {
		t.Fatalf("alice remaining = %d, want 441", got)
	}
	if got := l.Remaining("match-1", "bob"); got != 456 {
		t.Fatalf("bob remaining = %d, want 456", got)
	}
	if got := l.Turn("match-1"); got != "alice" {
		t.Fatalf("turn = %q, want alice", got)
	}
	if got := l.ThrowCount("match-1"); got != 2 {
		t.Fatalf("throw count = %d, want 2", got)
	}
}

func TestBustKeepsRemaining(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 50)
	thrown := throwTestDart(t, l, "match-1", "throw-1", "alice", 49)
	if thrown.State != impl.ThrowBust || thrown.Remaining != 50 {
		t.Fatalf("throw = %+v, want a bust leaving the score at 50", thrown)
	}
	if got := l.Remaining("match-1", "alice"); got != 50 {
		t.Fatalf("alice remaining = %d, want 50", got)
	}
	if got := l.Busts("match-1", "alice"); got != 1 {
		t.Fatalf("alice busts = %d, want 1", got)
	}
	if got := l.Turn("match-1"); got != "bob" {
		t.Fatalf("turn = %q, want bob", got)
	}
	if stats := l.Stats(); stats.Busts != 1 || stats.Checkouts != 0 {
		t.Fatalf("stats = %+v, want one bust", stats)
	}
}

func TestCheckoutWinsMatch(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 50)
	thrown := throwTestDart(t, l, "match-1", "throw-1", "alice", 50)
	if thrown.State != impl.ThrowCheckout || thrown.Remaining != 0 {
		t.Fatalf("throw = %+v, want a checkout to zero", thrown)
	}
	if got := l.Remaining("match-1", "alice"); got != 0 {
		t.Fatalf("alice remaining = %d, want 0", got)
	}
	if got := l.Winner("match-1"); got != "alice" {
		t.Fatalf("winner = %q, want alice", got)
	}
	if got := l.State("match-1"); got != impl.MatchFinished {
		t.Fatalf("state = %q, want finished", got)
	}
	if got := l.Checkouts("match-1", "alice"); got != 1 {
		t.Fatalf("alice checkouts = %d, want 1", got)
	}
	if _, err := l.ThrowDarts("match-1", "throw-2", "bob", 10); !errors.Is(err, impl.ErrMatchClosed) {
		t.Fatalf("throw after checkout error = %v, want ErrMatchClosed", err)
	}
	if finished := l.FinishedMatches(); len(finished) != 1 || finished[0] != "match-1" {
		t.Fatalf("finished = %+v, want match-1", finished)
	}
}

func TestThrowRejectsWrongPlayer(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 501)
	if _, err := l.ThrowDarts("match-1", "throw-1", "bob", 60); !errors.Is(err, impl.ErrWrongPlayer) {
		t.Fatalf("wrong player error = %v, want ErrWrongPlayer", err)
	}
	if got := l.ThrowCount("match-1"); got != 0 {
		t.Fatalf("throw count = %d, want 0", got)
	}
	if got := l.Remaining("match-1", "bob"); got != 501 {
		t.Fatalf("bob remaining = %d, want 501", got)
	}
	if got := l.Turn("match-1"); got != "alice" {
		t.Fatalf("turn = %q, want alice", got)
	}
}

func TestThrowRejectsInvalidThrow(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 501)
	if _, err := l.ThrowDarts("match-1", "throw-1", "alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero throw error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.ThrowDarts("match-1", "throw-2", "alice", 61); !errors.Is(err, impl.ErrInvalidThrow) {
		t.Fatalf("over-cap throw error = %v, want ErrInvalidThrow", err)
	}
	if got := l.Remaining("match-1", "alice"); got != 501 {
		t.Fatalf("alice remaining = %d, want 501", got)
	}
	if got := l.ThrowCount("match-1"); got != 0 {
		t.Fatalf("throw count = %d, want 0", got)
	}
}

func TestThrowRejectsFinishedMatch(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 50)
	throwTestDart(t, l, "match-1", "throw-1", "alice", 50)
	if _, err := l.ThrowDarts("match-1", "throw-2", "bob", 10); !errors.Is(err, impl.ErrMatchClosed) {
		t.Fatalf("throw after finish error = %v, want ErrMatchClosed", err)
	}
	match, ok := l.Match("match-1")
	if !ok || match.State != impl.MatchFinished || match.Throws != 1 {
		t.Fatalf("match = %+v/%v, want the finished match with one throw", match, ok)
	}
	if _, err := l.Resign("match-1", "bob"); !errors.Is(err, impl.ErrMatchClosed) {
		t.Fatalf("resign after finish error = %v, want ErrMatchClosed", err)
	}
}

func TestOpenMatchEnforcesMatchCap(t *testing.T) {
	cfg := testDartsConfig()
	cfg.MaxMatches = 2
	l := impl.NewDartsCheckoutLedger(cfg)
	openTestDartsMatch(t, l, "match-1", 301)
	openTestDartsMatch(t, l, "match-2", 301)
	if _, err := l.OpenMatch("match-3", "alice", "bob", 301); !errors.Is(err, impl.ErrMatchCap) {
		t.Fatalf("match cap error = %v, want ErrMatchCap", err)
	}
	if stats := l.Stats(); stats.Matches != 2 {
		t.Fatalf("stats = %+v, want two matches", stats)
	}
}

func TestThrowEnforcesThrowCap(t *testing.T) {
	cfg := testDartsConfig()
	cfg.MaxThrows = 2
	l := impl.NewDartsCheckoutLedger(cfg)
	openTestDartsMatch(t, l, "match-1", 100)
	throwTestDart(t, l, "match-1", "throw-1", "alice", 60)
	throwTestDart(t, l, "match-1", "throw-2", "bob", 60)
	if _, err := l.ThrowDarts("match-1", "throw-3", "alice", 10); !errors.Is(err, impl.ErrThrowCap) {
		t.Fatalf("throw cap error = %v, want ErrThrowCap", err)
	}
	if got := l.ThrowCount("match-1"); got != 2 {
		t.Fatalf("throw count = %d, want 2", got)
	}
	if got := l.Remaining("match-1", "alice"); got != 40 {
		t.Fatalf("alice remaining = %d, want 40", got)
	}
}

func TestSnapshotRestoresScoreAndTurn(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 100)
	throwTestDart(t, l, "match-1", "throw-1", "alice", 30)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDartsCheckoutLedger(testDartsConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Remaining("match-1", "alice"); got != 70 {
		t.Fatalf("alice remaining = %d, want 70 after restore", got)
	}
	if got := restored.Remaining("match-1", "bob"); got != 100 {
		t.Fatalf("bob remaining = %d, want 100 after restore", got)
	}
	if got := restored.Turn("match-1"); got != "bob" {
		t.Fatalf("turn = %q, want bob", got)
	}
	bob := throwTestDart(t, restored, "match-1", "throw-2", "bob", 20)
	if bob.Remaining != 80 {
		t.Fatalf("bob throw = %+v, want 80 remaining", bob)
	}
	if got := restored.Turn("match-1"); got != "alice" {
		t.Fatalf("turn = %q, want alice", got)
	}
	if got := restored.ThrowCount("match-1"); got != 2 {
		t.Fatalf("throw count = %d, want 2", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestDartsLedger(t)
	openTestDartsMatch(t, l, "match-1", 100)
	throwTestDart(t, l, "match-1", "throw-1", "alice", 30)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := l.Remaining("match-1", "alice"); got != 70 {
		t.Fatalf("alice remaining after rejected restore = %d, want 70", got)
	}
	if got := l.Turn("match-1"); got != "bob" {
		t.Fatalf("turn after rejected restore = %q, want bob", got)
	}
	if got := l.ThrowCount("match-1"); got != 1 {
		t.Fatalf("throw count after rejected restore = %d, want 1", got)
	}
}

func TestConcurrentDistinctMatchesAreIsolated(t *testing.T) {
	cfg := testDartsConfig()
	cfg.MaxMatches = 16
	l := impl.NewDartsCheckoutLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		openTestDartsMatch(t, l, fmt.Sprintf("match-%02d", i), 100)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.ThrowDarts(fmt.Sprintf("match-%02d", i), "throw-1", "alice", 30)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("match %d throw failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		id := fmt.Sprintf("match-%02d", i)
		if got := l.Remaining(id, "alice"); got != 70 {
			t.Fatalf("%s alice remaining = %d, want 70", id, got)
		}
		if got := l.Turn(id); got != "bob" {
			t.Fatalf("%s turn = %q, want bob", id, got)
		}
		if got := l.ThrowCount(id); got != 1 {
			t.Fatalf("%s throw count = %d, want 1", id, got)
		}
	}
	if stats := l.Stats(); stats.Throws != workers {
		t.Fatalf("stats = %+v, want %d throws", stats, workers)
	}
}
