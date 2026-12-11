package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-session-idle-timeout"
)

func testLifetimeConfig() impl.LifetimeConfig {
	return impl.LifetimeConfig{
		MaxSessions:    8,
		IdleRounds:     5,
		AbsoluteRounds: 20,
		MaxComparisons: 4,
	}
}

func createTestSession(t *testing.T, g *impl.SessionLifetimeGate, id, account string, now int64) (impl.LifetimeSession, string) {
	t.Helper()
	session, permit, err := g.Create(id, account, now)
	if err != nil {
		t.Fatalf("Create(%q) failed: %v", id, err)
	}
	return session, permit
}

func renewTestSession(t *testing.T, g *impl.SessionLifetimeGate, id, permit string, now int64) (impl.LifetimeSession, string) {
	t.Helper()
	session, next, err := g.Renew(id, permit, now)
	if err != nil {
		t.Fatalf("Renew(%q) failed: %v", id, err)
	}
	return session, next
}

func TestCreateRecordsActiveSession(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	session, permit := createTestSession(t, g, "sess-1", "alice", 0)
	if session.ID != "sess-1" || session.Account != "alice" || session.State != impl.LifetimeActive {
		t.Fatalf("session = %+v, want an active session for alice", session)
	}
	if session.IdleUntil != 5 || session.AbsoluteUntil != 20 {
		t.Fatalf("deadlines = %d/%d, want 5 and 20", session.IdleUntil, session.AbsoluteUntil)
	}
	if permit == "" {
		t.Fatalf("permit is empty, want a renewal permit")
	}
	if stats := g.Stats(); stats.Sessions != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one active session", stats)
	}
}

func TestConfigureReplacesLifetimeLimits(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	cfg := impl.LifetimeConfig{
		MaxSessions:    16,
		IdleRounds:     8,
		AbsoluteRounds: 40,
		MaxComparisons: 8,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		createTestSession(t, g, fmt.Sprintf("sess-%02d", i), fmt.Sprintf("user-%02d", i), 0)
	}
	if stats := g.Stats(); stats.Sessions != 6 || stats.Active != 6 {
		t.Fatalf("stats = %+v, want six active sessions under the new limits", stats)
	}
}

func TestCreateIssuesRenewalPermit(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	_, first := createTestSession(t, g, "sess-1", "alice", 0)
	_, second := createTestSession(t, g, "sess-2", "bob", 0)
	if first == "" || second == "" || first == second {
		t.Fatalf("permits = %q and %q, want two distinct non-empty permits", first, second)
	}
	if !g.HasPermit("sess-1") || !g.HasPermit("sess-2") {
		t.Fatalf("HasPermit = false, want permits on both sessions")
	}
}

func TestRenewExtendsIdleDeadline(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	_, permit := createTestSession(t, g, "sess-1", "alice", 0)
	session, next := renewTestSession(t, g, "sess-1", permit, 3)
	if session.IdleUntil != 8 || session.AbsoluteUntil != 20 || session.State != impl.LifetimeActive {
		t.Fatalf("renewed session = %+v, want idle until 8 and absolute until 20", session)
	}
	if next == "" || next == permit {
		t.Fatalf("next permit = %q, want a fresh non-empty permit", next)
	}
	if stats := g.Stats(); stats.Renewed != 1 {
		t.Fatalf("stats = %+v, want one renewal", stats)
	}
}

func TestRenewCapsAtAbsoluteDeadline(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	_, permit := createTestSession(t, g, "sess-1", "alice", 0)
	session, _ := renewTestSession(t, g, "sess-1", permit, 18)
	if session.IdleUntil != 20 || session.AbsoluteUntil != 20 {
		t.Fatalf("renewed deadlines = %d/%d, want both capped at 20", session.IdleUntil, session.AbsoluteUntil)
	}
}

func TestExpireDueClosesIdleSession(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	createTestSession(t, g, "sess-1", "alice", 0)
	expired, err := g.ExpireDue(5)
	if err != nil {
		t.Fatalf("ExpireDue failed: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired sessions = %d, want 1", expired)
	}
	stored, ok := g.SessionView("sess-1")
	if !ok || stored.State != impl.LifetimeIdleExpired {
		t.Fatalf("SessionView = %+v/%v, want the idle-expired state", stored, ok)
	}
	if active := g.ActiveSessionCount(); active != 0 {
		t.Fatalf("active sessions = %d, want 0", active)
	}
}

func TestCloseSessionClosesSession(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	createTestSession(t, g, "sess-1", "alice", 0)
	if err := g.Close("sess-1"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if state := g.SessionState("sess-1"); state != impl.LifetimeClosed {
		t.Fatalf("SessionState = %q, want %q", state, impl.LifetimeClosed)
	}
	if active := g.ActiveSessionCount(); active != 0 {
		t.Fatalf("active sessions = %d, want 0", active)
	}
}

func TestRenewRejectsConsumedPermit(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	_, permit := createTestSession(t, g, "sess-1", "alice", 0)
	renewTestSession(t, g, "sess-1", permit, 1)
	if _, _, err := g.Renew("sess-1", permit, 2); !errors.Is(err, impl.ErrPermitConsumed) {
		t.Fatalf("reused permit error = %v, want ErrPermitConsumed", err)
	}
	if stats := g.Stats(); stats.Renewed != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one renewal and one rejection", stats)
	}
}

func TestRenewRejectsWrongPermit(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	createTestSession(t, g, "sess-1", "alice", 0)
	if _, _, err := g.Renew("sess-1", "wrong-permit", 1); !errors.Is(err, impl.ErrPermitMismatch) {
		t.Fatalf("wrong permit error = %v, want ErrPermitMismatch", err)
	}
	if state := g.SessionState("sess-1"); state != impl.LifetimeActive {
		t.Fatalf("SessionState = %q, want the session to stay active", state)
	}
}

func TestRenewRejectsIdleExpired(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	_, permit := createTestSession(t, g, "sess-1", "alice", 0)
	if _, _, err := g.Renew("sess-1", permit, 5); !errors.Is(err, impl.ErrIdleExpired) {
		t.Fatalf("idle expiry error = %v, want ErrIdleExpired", err)
	}
	if state := g.SessionState("sess-1"); state != impl.LifetimeIdleExpired {
		t.Fatalf("SessionState = %q, want %q", state, impl.LifetimeIdleExpired)
	}
}

func TestRenewRejectsAbsoluteExpired(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	_, permit := createTestSession(t, g, "sess-1", "alice", 0)
	if _, _, err := g.Renew("sess-1", permit, 20); !errors.Is(err, impl.ErrAbsoluteExpired) {
		t.Fatalf("absolute expiry error = %v, want ErrAbsoluteExpired", err)
	}
	if state := g.SessionState("sess-1"); state != impl.LifetimeAbsoluteExpired {
		t.Fatalf("SessionState = %q, want %q", state, impl.LifetimeAbsoluteExpired)
	}
}

func TestCreateEnforcesSessionCap(t *testing.T) {
	cfg := testLifetimeConfig()
	cfg.MaxSessions = 2
	g := impl.NewSessionLifetimeGate(cfg)
	createTestSession(t, g, "sess-1", "alice", 0)
	createTestSession(t, g, "sess-2", "bob", 0)
	if _, _, err := g.Create("sess-3", "carol", 0); !errors.Is(err, impl.ErrSessionCap) {
		t.Fatalf("create over capacity error = %v, want ErrSessionCap", err)
	}
	if active := g.ActiveSessionCount(); active != 2 {
		t.Fatalf("active sessions = %d, want 2", active)
	}
}

func TestRenewHonorsComparisonBudget(t *testing.T) {
	cfg := testLifetimeConfig()
	cfg.MaxSessions = 32
	cfg.MaxComparisons = 4
	g := impl.NewSessionLifetimeGate(cfg)
	permits := make([]string, 32)
	for i := 0; i < 32; i++ {
		_, permit := createTestSession(t, g, fmt.Sprintf("sess-%02d", i), fmt.Sprintf("user-%02d", i), 0)
		permits[i] = permit
	}
	renewTestSession(t, g, "sess-31", permits[31], 1)
	stats := g.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresDeadlines(t *testing.T) {
	g := impl.NewSessionLifetimeGate(testLifetimeConfig())
	_, permit := createTestSession(t, g, "sess-1", "alice", 0)
	_, next := renewTestSession(t, g, "sess-1", permit, 3)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSessionLifetimeGate(testLifetimeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	session, ok := restored.SessionView("sess-1")
	if !ok || session.IdleUntil != 8 || session.AbsoluteUntil != 20 || session.State != impl.LifetimeActive {
		t.Fatalf("restored session = %+v/%v, want idle 8 and absolute 20", session, ok)
	}
	if _, _, err := restored.Renew("sess-1", permit, 4); !errors.Is(err, impl.ErrPermitConsumed) {
		t.Fatalf("old permit after restore error = %v, want ErrPermitConsumed", err)
	}
	renewTestSession(t, restored, "sess-1", next, 6)
}

func TestConcurrentRenewsOnDistinctSessions(t *testing.T) {
	cfg := testLifetimeConfig()
	cfg.MaxSessions = 16
	g := impl.NewSessionLifetimeGate(cfg)
	const workers = 8
	permits := make([]string, workers)
	for i := 0; i < workers; i++ {
		_, permit := createTestSession(t, g, fmt.Sprintf("sess-%02d", i), fmt.Sprintf("user-%02d", i), 0)
		permits[i] = permit
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, _, errs[i] = g.Renew(fmt.Sprintf("sess-%02d", i), permits[i], 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("renewal %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Renewed != workers || stats.Active != workers {
		t.Fatalf("stats = %+v, want %d renewals and active sessions", stats, workers)
	}
}
