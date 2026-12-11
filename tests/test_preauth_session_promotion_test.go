package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-preauth-session-promotion"
)

func testPreAuthConfig() impl.PreAuthConfig {
	return impl.PreAuthConfig{
		MaxPreAuth:     8,
		MaxSessions:    8,
		MaxComparisons: 4,
	}
}

func beginTestPreAuth(t *testing.T, g *impl.PreAuthSessionGate, id, account string, expiresAt int64) (impl.PreAuth, string) {
	t.Helper()
	preAuth, proof, err := g.Begin(id, account, expiresAt)
	if err != nil {
		t.Fatalf("Begin(%q) failed: %v", id, err)
	}
	return preAuth, proof
}

func promoteTestPreAuth(t *testing.T, g *impl.PreAuthSessionGate, preAuthID, proof string, now int64) (impl.AuthSession, impl.Promotion) {
	t.Helper()
	session, promotion, err := g.Promote(preAuthID, proof, now)
	if err != nil {
		t.Fatalf("Promote(%q) failed: %v", preAuthID, err)
	}
	return session, promotion
}

func TestBeginRecordsOpenPreAuth(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	if preAuth.ID != "pa-1" || preAuth.Account != "alice" || preAuth.State != impl.PreAuthOpen || preAuth.ExpiresAt != 10 {
		t.Fatalf("pre-auth = %+v, want an open session for alice", preAuth)
	}
	if proof == "" {
		t.Fatalf("proof is empty, want a one-time promotion proof")
	}
	stored, ok := g.PreAuthView("pa-1")
	if !ok || stored.State != impl.PreAuthOpen {
		t.Fatalf("PreAuthView = %+v/%v, want the open pre-auth session", stored, ok)
	}
	if stats := g.Stats(); stats.PreAuths != 1 || stats.OpenPreAuths != 1 {
		t.Fatalf("stats = %+v, want one open pre-auth session", stats)
	}
}

func TestConfigureReplacesPreAuthLimits(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	cfg := impl.PreAuthConfig{
		MaxPreAuth:     16,
		MaxSessions:    16,
		MaxComparisons: 8,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		beginTestPreAuth(t, g, fmt.Sprintf("pa-%02d", i), fmt.Sprintf("user-%02d", i), 100)
	}
	if stats := g.Stats(); stats.PreAuths != 6 || stats.OpenPreAuths != 6 {
		t.Fatalf("stats = %+v, want six open pre-auth sessions under the new limits", stats)
	}
}

func TestPromoteCreatesActiveSession(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	session, _ := promoteTestPreAuth(t, g, preAuth.ID, proof, 1)
	if session.ID == "" || session.Account != "alice" || session.State != impl.SessionActive {
		t.Fatalf("session = %+v, want an active session for alice", session)
	}
	stored, ok := g.PreAuthView("pa-1")
	if !ok || stored.State != impl.PreAuthPromoted {
		t.Fatalf("PreAuthView = %+v/%v, want the promoted state", stored, ok)
	}
	if stats := g.Stats(); stats.Promoted != 1 || stats.ActiveSessions != 1 {
		t.Fatalf("stats = %+v, want one promotion and one active session", stats)
	}
}

func TestPromoteReturnsSessionAndPromotion(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	session, promotion := promoteTestPreAuth(t, g, preAuth.ID, proof, 1)
	if promotion.PreAuthID != preAuth.ID || promotion.SessionID != session.ID || promotion.Account != "alice" {
		t.Fatalf("promotion = %+v, want the pa-1 to session binding", promotion)
	}
	if count, err := g.SessionCount("alice"); err != nil || count != 1 {
		t.Fatalf("SessionCount = %d/%v, want 1", count, err)
	}
	if !g.HasSession("alice") {
		t.Fatalf("HasSession(alice) = false, want true")
	}
}

func TestAbandonClosesPreAuth(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	if err := g.Abandon(preAuth.ID); err != nil {
		t.Fatalf("Abandon failed: %v", err)
	}
	if stored, ok := g.PreAuthView("pa-1"); !ok || stored.State != impl.PreAuthAbandoned {
		t.Fatalf("PreAuthView = %+v/%v, want the abandoned state", stored, ok)
	}
	if _, _, err := g.Promote(preAuth.ID, proof, 1); !errors.Is(err, impl.ErrPreAuthClosed) {
		t.Fatalf("promotion after abandon error = %v, want ErrPreAuthClosed", err)
	}
}

func TestExpireDueClosesPreAuths(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	beginTestPreAuth(t, g, "pa-1", "alice", 10)
	beginTestPreAuth(t, g, "pa-2", "bob", 20)
	expired, err := g.ExpireDue(15)
	if err != nil {
		t.Fatalf("ExpireDue failed: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired sessions = %d, want 1", expired)
	}
	if first, ok := g.PreAuthView("pa-1"); !ok || first.State != impl.PreAuthExpired {
		t.Fatalf("first pre-auth = %+v/%v, want expired", first, ok)
	}
	if second, ok := g.PreAuthView("pa-2"); !ok || second.State != impl.PreAuthOpen {
		t.Fatalf("second pre-auth = %+v/%v, want open", second, ok)
	}
	if open := g.OpenPreAuthCount(); open != 1 {
		t.Fatalf("open pre-auth sessions = %d, want 1", open)
	}
}

func TestCloseSessionClosesSession(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	session, _ := promoteTestPreAuth(t, g, preAuth.ID, proof, 1)
	if err := g.CloseSession(session.ID); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	stored, ok := g.SessionView(session.ID)
	if !ok || stored.State != impl.SessionClosed {
		t.Fatalf("SessionView = %+v/%v, want the closed state", stored, ok)
	}
	if active := g.ActiveSessionCount(); active != 0 {
		t.Fatalf("active sessions = %d, want 0", active)
	}
}

func TestPromoteRejectsReusedPreAuth(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	promoteTestPreAuth(t, g, preAuth.ID, proof, 1)
	if _, _, err := g.Promote(preAuth.ID, proof, 2); !errors.Is(err, impl.ErrPreAuthClosed) {
		t.Fatalf("second promotion error = %v, want ErrPreAuthClosed", err)
	}
	if stats := g.Stats(); stats.Promoted != 1 || stats.ActiveSessions != 1 {
		t.Fatalf("stats = %+v, want one promotion and one session", stats)
	}
}

func TestPromoteRejectsWrongProof(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, _ := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	if _, _, err := g.Promote(preAuth.ID, "wrong-proof", 1); !errors.Is(err, impl.ErrProofMismatch) {
		t.Fatalf("wrong proof error = %v, want ErrProofMismatch", err)
	}
	if stored, ok := g.PreAuthView("pa-1"); !ok || stored.State != impl.PreAuthOpen {
		t.Fatalf("PreAuthView = %+v/%v, want the session to stay open", stored, ok)
	}
	if stats := g.Stats(); stats.Promoted != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no promotion and one rejection", stats)
	}
}

func TestPromoteRejectsExpiredPreAuth(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 10)
	if _, _, err := g.Promote(preAuth.ID, proof, 10); !errors.Is(err, impl.ErrPreAuthExpired) {
		t.Fatalf("expired promotion error = %v, want ErrPreAuthExpired", err)
	}
	if stored, ok := g.PreAuthView("pa-1"); !ok || stored.State != impl.PreAuthExpired {
		t.Fatalf("PreAuthView = %+v/%v, want the expired state", stored, ok)
	}
	if active := g.ActiveSessionCount(); active != 0 {
		t.Fatalf("active sessions = %d, want 0", active)
	}
}

func TestBeginRejectsDuplicateID(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	beginTestPreAuth(t, g, "pa-1", "alice", 10)
	if _, _, err := g.Begin("pa-1", "bob", 20); !errors.Is(err, impl.ErrPreAuthExists) {
		t.Fatalf("duplicate pre-auth error = %v, want ErrPreAuthExists", err)
	}
	if count := g.PreAuthCount(); count != 1 {
		t.Fatalf("pre-auth count = %d, want 1", count)
	}
}

func TestBeginEnforcesPreAuthCap(t *testing.T) {
	cfg := testPreAuthConfig()
	cfg.MaxPreAuth = 2
	g := impl.NewPreAuthSessionGate(cfg)
	beginTestPreAuth(t, g, "pa-1", "alice", 10)
	beginTestPreAuth(t, g, "pa-2", "bob", 10)
	if _, _, err := g.Begin("pa-3", "carol", 10); !errors.Is(err, impl.ErrPreAuthCap) {
		t.Fatalf("begin over capacity error = %v, want ErrPreAuthCap", err)
	}
	if open := g.OpenPreAuthCount(); open != 2 {
		t.Fatalf("open pre-auth sessions = %d, want 2", open)
	}
}

func TestPromoteHonorsComparisonBudget(t *testing.T) {
	cfg := testPreAuthConfig()
	cfg.MaxPreAuth = 32
	cfg.MaxComparisons = 4
	g := impl.NewPreAuthSessionGate(cfg)
	var last impl.PreAuth
	var proof string
	for i := 0; i < 32; i++ {
		last, proof = beginTestPreAuth(t, g, fmt.Sprintf("pa-%02d", i), fmt.Sprintf("user-%02d", i), 100)
	}
	if _, _, err := g.Promote(last.ID, proof, 1); err != nil {
		t.Fatalf("Promote failed: %v", err)
	}
	stats := g.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresPreAuthAndSession(t *testing.T) {
	g := impl.NewPreAuthSessionGate(testPreAuthConfig())
	preAuth, proof := beginTestPreAuth(t, g, "pa-1", "alice", 100)
	session, _ := promoteTestPreAuth(t, g, preAuth.ID, proof, 1)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPreAuthSessionGate(testPreAuthConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.SessionView(session.ID)
	if !ok || stored.Account != "alice" || stored.State != impl.SessionActive {
		t.Fatalf("restored session = %+v/%v, want the active alice session", stored, ok)
	}
	if pre, ok := restored.PreAuthView(preAuth.ID); !ok || pre.State != impl.PreAuthPromoted {
		t.Fatalf("restored pre-auth = %+v/%v, want the promoted state", pre, ok)
	}
	if _, _, err := restored.Promote(preAuth.ID, proof, 2); !errors.Is(err, impl.ErrPreAuthClosed) {
		t.Fatalf("promotion after restore error = %v, want ErrPreAuthClosed", err)
	}
}

func TestConcurrentPromotionsOnDistinctPreAuths(t *testing.T) {
	cfg := testPreAuthConfig()
	cfg.MaxPreAuth = 16
	g := impl.NewPreAuthSessionGate(cfg)
	const workers = 8
	ids := make([]string, workers)
	proofs := make([]string, workers)
	for i := 0; i < workers; i++ {
		preAuth, proof := beginTestPreAuth(t, g, fmt.Sprintf("pa-%02d", i), fmt.Sprintf("user-%02d", i), 100)
		ids[i] = preAuth.ID
		proofs[i] = proof
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, _, errs[i] = g.Promote(ids[i], proofs[i], 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("promotion %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Promoted != workers || stats.ActiveSessions != workers {
		t.Fatalf("stats = %+v, want %d promotions and sessions", stats, workers)
	}
}
