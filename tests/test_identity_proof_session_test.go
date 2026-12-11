package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-identity-proof-session"
)

func testProofConfig() impl.ProofConfig {
	return impl.ProofConfig{
		MaxSessions:           8,
		MaxEvidencePerSession: 4,
		MinScore:              70,
		MaxComparisons:        4,
	}
}

func openTestProofSession(t *testing.T, g *impl.IdentityProofGate, id, principal string) impl.ProofSession {
	t.Helper()
	session, err := g.OpenSession(id, principal)
	if err != nil {
		t.Fatalf("OpenSession(%q) failed: %v", id, err)
	}
	return session
}

func submitTestEvidence(t *testing.T, g *impl.IdentityProofGate, sessionID, evidenceID, kind string, score int) impl.ProofEvidence {
	t.Helper()
	evidence, err := g.SubmitEvidence(sessionID, evidenceID, kind, score)
	if err != nil {
		t.Fatalf("SubmitEvidence(%q, %q) failed: %v", sessionID, evidenceID, err)
	}
	return evidence
}

func evaluateTestSession(t *testing.T, g *impl.IdentityProofGate, sessionID string) impl.ProofVerdict {
	t.Helper()
	verdict, err := g.Evaluate(sessionID)
	if err != nil {
		t.Fatalf("Evaluate(%q) failed: %v", sessionID, err)
	}
	return verdict
}

func TestOpenSessionRecordsOpenState(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	session := openTestProofSession(t, g, "proof-1", "alice")
	if session.ID != "proof-1" || session.Principal != "alice" || session.State != impl.SessionOpen || session.Attempts != 0 {
		t.Fatalf("session = %+v, want an open proof session for alice", session)
	}
	stored, ok := g.SessionView("proof-1")
	if !ok || stored.State != impl.SessionOpen {
		t.Fatalf("SessionView = %+v/%v, want the open session", stored, ok)
	}
	if stats := g.Stats(); stats.Sessions != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one active session", stats)
	}
}

func TestConfigureReplacesProofLimits(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	cfg := impl.ProofConfig{
		MaxSessions:           16,
		MaxEvidencePerSession: 6,
		MinScore:              60,
		MaxComparisons:        8,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		openTestProofSession(t, g, fmt.Sprintf("proof-%02d", i), fmt.Sprintf("user-%02d", i))
	}
	if stats := g.Stats(); stats.Sessions != 6 || stats.Active != 6 {
		t.Fatalf("stats = %+v, want six active sessions under the new limits", stats)
	}
}

func TestSubmitEvidenceRecordsKind(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	evidence := submitTestEvidence(t, g, "proof-1", "ev-1", "document", 40)
	if evidence.ID != "ev-1" || evidence.SessionID != "proof-1" || evidence.Kind != "document" || evidence.Score != 40 {
		t.Fatalf("evidence = %+v, want the document evidence for proof-1", evidence)
	}
	stored, ok := g.EvidenceView("ev-1")
	if !ok || stored.Kind != "document" || stored.Score != 40 {
		t.Fatalf("EvidenceView = %+v/%v, want the submitted evidence", stored, ok)
	}
	if count, err := g.EvidenceCount("proof-1"); err != nil || count != 1 {
		t.Fatalf("EvidenceCount = %d/%v, want 1", count, err)
	}
	if stats := g.Stats(); stats.Evidence != 1 {
		t.Fatalf("stats = %+v, want one evidence item", stats)
	}
}

func TestEvaluateVerifiesSession(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	submitTestEvidence(t, g, "proof-1", "ev-1", "document", 40)
	submitTestEvidence(t, g, "proof-1", "ev-2", "liveness", 40)
	verdict := evaluateTestSession(t, g, "proof-1")
	if verdict.SessionID != "proof-1" || verdict.Principal != "alice" || verdict.State != impl.SessionVerified || verdict.Score != 80 {
		t.Fatalf("verdict = %+v, want an eighty-point verified verdict", verdict)
	}
	stored, ok := g.SessionView("proof-1")
	if !ok || stored.State != impl.SessionVerified || stored.Attempts != 1 {
		t.Fatalf("SessionView = %+v/%v, want the verified session", stored, ok)
	}
	if stats := g.Stats(); stats.Verified != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one verified session and no active session", stats)
	}
}

func TestEvaluateReturnsScore(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	submitTestEvidence(t, g, "proof-1", "ev-1", "document", 45)
	submitTestEvidence(t, g, "proof-1", "ev-2", "liveness", 45)
	evaluateTestSession(t, g, "proof-1")
	if score, ok := g.VerdictScore("proof-1"); !ok || score != 90 {
		t.Fatalf("VerdictScore = %d/%v, want 90", score, ok)
	}
	if !g.HasVerifiedProof("alice") {
		t.Fatalf("HasVerifiedProof(alice) = false, want true")
	}
	if _, err := g.Evaluate("proof-1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("second evaluate error = %v, want ErrSessionClosed", err)
	}
}

func TestRejectSessionClosesSession(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	closed, err := g.RejectSession("proof-1")
	if err != nil {
		t.Fatalf("RejectSession failed: %v", err)
	}
	if closed.State != impl.SessionRejected {
		t.Fatalf("rejected session = %+v, want the rejected state", closed)
	}
	if stats := g.Stats(); stats.Rejected != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one rejection and no active session", stats)
	}
}

func TestExpireSessionClosesSession(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	closed, err := g.ExpireSession("proof-1")
	if err != nil {
		t.Fatalf("ExpireSession failed: %v", err)
	}
	if closed.State != impl.SessionExpired {
		t.Fatalf("expired session = %+v, want the expired state", closed)
	}
	if stats := g.Stats(); stats.Expired != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one expiry and no active session", stats)
	}
}

func TestSubmitEvidenceRejectsDuplicateID(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	submitTestEvidence(t, g, "proof-1", "ev-1", "document", 40)
	if _, err := g.SubmitEvidence("proof-1", "ev-1", "liveness", 40); !errors.Is(err, impl.ErrEvidenceExists) {
		t.Fatalf("duplicate evidence error = %v, want ErrEvidenceExists", err)
	}
	if count, err := g.EvidenceCount("proof-1"); err != nil || count != 1 {
		t.Fatalf("EvidenceCount = %d/%v, want 1", count, err)
	}
}

func TestEvaluateRejectsInsufficientKinds(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	submitTestEvidence(t, g, "proof-1", "ev-1", "document", 50)
	if _, err := g.Evaluate("proof-1"); !errors.Is(err, impl.ErrEvidenceInvalid) {
		t.Fatalf("single kind error = %v, want ErrEvidenceInvalid", err)
	}
	if session, ok := g.SessionView("proof-1"); !ok || session.State != impl.SessionOpen {
		t.Fatalf("SessionView = %+v/%v, want the session to stay open", session, ok)
	}
	if stats := g.Stats(); stats.Verified != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no verification and one rejection", stats)
	}
}

func TestEvaluateRejectsLowScore(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	submitTestEvidence(t, g, "proof-1", "ev-1", "document", 20)
	submitTestEvidence(t, g, "proof-1", "ev-2", "liveness", 20)
	if _, err := g.Evaluate("proof-1"); !errors.Is(err, impl.ErrScoreTooLow) {
		t.Fatalf("low score error = %v, want ErrScoreTooLow", err)
	}
	if session, ok := g.SessionView("proof-1"); !ok || session.State != impl.SessionOpen {
		t.Fatalf("SessionView = %+v/%v, want the session to stay open", session, ok)
	}
	if g.HasVerifiedProof("alice") {
		t.Fatalf("HasVerifiedProof(alice) = true, want false")
	}
}

func TestSubmitEvidenceRejectsClosedSession(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	if _, err := g.RejectSession("proof-1"); err != nil {
		t.Fatalf("RejectSession failed: %v", err)
	}
	if _, err := g.SubmitEvidence("proof-1", "ev-1", "document", 40); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("evidence for closed session error = %v, want ErrSessionClosed", err)
	}
	if stats := g.Stats(); stats.Evidence != 0 {
		t.Fatalf("stats = %+v, want no evidence", stats)
	}
}

func TestOpenSessionEnforcesCap(t *testing.T) {
	cfg := testProofConfig()
	cfg.MaxSessions = 2
	g := impl.NewIdentityProofGate(cfg)
	openTestProofSession(t, g, "proof-1", "alice")
	openTestProofSession(t, g, "proof-2", "bob")
	if _, err := g.OpenSession("proof-3", "carol"); !errors.Is(err, impl.ErrSessionCap) {
		t.Fatalf("session over capacity error = %v, want ErrSessionCap", err)
	}
	if count := g.ActiveSessionCount(); count != 2 {
		t.Fatalf("active sessions = %d, want 2", count)
	}
}

func TestEvaluateHonorsComparisonBudget(t *testing.T) {
	cfg := testProofConfig()
	cfg.MaxSessions = 32
	cfg.MaxComparisons = 4
	g := impl.NewIdentityProofGate(cfg)
	for i := 0; i < 32; i++ {
		openTestProofSession(t, g, fmt.Sprintf("proof-%02d", i), fmt.Sprintf("user-%02d", i))
	}
	submitTestEvidence(t, g, "proof-31", "ev-doc", "document", 40)
	submitTestEvidence(t, g, "proof-31", "ev-live", "liveness", 40)
	evaluateTestSession(t, g, "proof-31")
	stats := g.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresVerifiedSession(t *testing.T) {
	g := impl.NewIdentityProofGate(testProofConfig())
	openTestProofSession(t, g, "proof-1", "alice")
	submitTestEvidence(t, g, "proof-1", "ev-1", "document", 40)
	submitTestEvidence(t, g, "proof-1", "ev-2", "liveness", 45)
	evaluateTestSession(t, g, "proof-1")
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewIdentityProofGate(testProofConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	session, ok := restored.SessionView("proof-1")
	if !ok || session.State != impl.SessionVerified || session.Attempts != 1 {
		t.Fatalf("restored session = %+v/%v, want the verified session", session, ok)
	}
	if score, ok := restored.VerdictScore("proof-1"); !ok || score != 85 {
		t.Fatalf("restored VerdictScore = %d/%v, want 85", score, ok)
	}
	if !restored.HasVerifiedProof("alice") {
		t.Fatalf("HasVerifiedProof(alice) = false after restore, want true")
	}
	if _, err := restored.Evaluate("proof-1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("evaluate after restore error = %v, want ErrSessionClosed", err)
	}
}

func TestConcurrentEvaluationsOnDistinctSessions(t *testing.T) {
	cfg := testProofConfig()
	cfg.MaxSessions = 16
	g := impl.NewIdentityProofGate(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		sessionID := fmt.Sprintf("proof-%02d", i)
		openTestProofSession(t, g, sessionID, fmt.Sprintf("user-%02d", i))
		submitTestEvidence(t, g, sessionID, fmt.Sprintf("ev-doc-%02d", i), "document", 40)
		submitTestEvidence(t, g, sessionID, fmt.Sprintf("ev-live-%02d", i), "liveness", 40)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = g.Evaluate(fmt.Sprintf("proof-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("evaluation %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Verified != workers || stats.Active != 0 {
		t.Fatalf("stats = %+v, want %d verified sessions", stats, workers)
	}
	for i := 0; i < workers; i++ {
		if session, ok := g.SessionView(fmt.Sprintf("proof-%02d", i)); !ok || session.State != impl.SessionVerified {
			t.Fatalf("session %d = %+v/%v, want verified", i, session, ok)
		}
	}
}
