package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-logout-token-fanout"
)

func testLogoutConfig() impl.LogoutConfig {
	return impl.LogoutConfig{
		MaxSessions:             8,
		MaxSessionsPerPrincipal: 4,
		MaxComparisons:          4,
	}
}

func loginTestSession(t *testing.T, b *impl.LogoutTokenBroker, sessionID, principal, clientID string) impl.Session {
	t.Helper()
	session, err := b.Login(sessionID, principal, clientID)
	if err != nil {
		t.Fatalf("Login(%q) failed: %v", sessionID, err)
	}
	return session
}

func issueTestLogoutToken(t *testing.T, b *impl.LogoutTokenBroker, sessionID, issuer string) impl.LogoutToken {
	t.Helper()
	token, err := b.IssueLogoutToken(sessionID, issuer)
	if err != nil {
		t.Fatalf("IssueLogoutToken(%q) failed: %v", sessionID, err)
	}
	return token
}

func consumeTestLogoutToken(t *testing.T, b *impl.LogoutTokenBroker, tokenID, issuer string) impl.LogoutResult {
	t.Helper()
	result, err := b.ConsumeLogoutToken(tokenID, issuer)
	if err != nil {
		t.Fatalf("ConsumeLogoutToken(%q) failed: %v", tokenID, err)
	}
	return result
}

func TestLoginRecordsActiveSession(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	session := loginTestSession(t, b, "sess-1", "alice", "web")
	if session.ID != "sess-1" || session.Principal != "alice" || session.ClientID != "web" || session.State != impl.SessionActive {
		t.Fatalf("session = %+v, want an active alice session on the web client", session)
	}
	stored, ok := b.SessionView("sess-1")
	if !ok || stored.State != impl.SessionActive {
		t.Fatalf("SessionView = %+v/%v, want the active session", stored, ok)
	}
	if stats := b.Stats(); stats.Sessions != 1 || stats.ActiveSessions != 1 {
		t.Fatalf("stats = %+v, want one active session", stats)
	}
}

func TestConfigureReplacesSessionLimits(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	cfg := impl.LogoutConfig{
		MaxSessions:             16,
		MaxSessionsPerPrincipal: 8,
		MaxComparisons:          8,
	}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		loginTestSession(t, b, fmt.Sprintf("sess-%02d", i), fmt.Sprintf("user-%02d", i), "web")
	}
	if stats := b.Stats(); stats.Sessions != 6 || stats.ActiveSessions != 6 {
		t.Fatalf("stats = %+v, want six active sessions under the new limits", stats)
	}
}

func TestIssueLogoutTokenBindsSession(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	token := issueTestLogoutToken(t, b, "sess-1", "idp-a")
	if token.ID == "" || token.SessionID != "sess-1" || token.Issuer != "idp-a" || token.State != impl.TokenIssued {
		t.Fatalf("token = %+v, want an issued token for sess-1", token)
	}
	stored, ok := b.LogoutTokenView(token.ID)
	if !ok || stored.SessionID != "sess-1" || stored.State != impl.TokenIssued {
		t.Fatalf("LogoutTokenView = %+v/%v, want the issued token", stored, ok)
	}
	if count := b.TokenCount("sess-1"); count != 1 {
		t.Fatalf("tokens for sess-1 = %d, want 1", count)
	}
}

func TestConsumeTerminatesTargetSession(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	token := issueTestLogoutToken(t, b, "sess-1", "idp-a")
	result := consumeTestLogoutToken(t, b, token.ID, "idp-a")
	if result.TokenID != token.ID || result.SessionID != "sess-1" || result.Issuer != "idp-a" || result.Terminated != 1 {
		t.Fatalf("result = %+v, want one terminated session", result)
	}
	if session, ok := b.SessionView("sess-1"); !ok || session.State != impl.SessionClosed {
		t.Fatalf("SessionView = %+v/%v, want the closed session", session, ok)
	}
	stored, ok := b.LogoutTokenView(token.ID)
	if !ok || stored.State != impl.TokenConsumed {
		t.Fatalf("LogoutTokenView = %+v/%v, want the consumed token", stored, ok)
	}
	if stats := b.Stats(); stats.Consumed != 1 || stats.Terminated != 1 || stats.ActiveSessions != 0 {
		t.Fatalf("stats = %+v, want one consumed token and no active session", stats)
	}
}

func TestConsumeFansOutToClientSessions(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	loginTestSession(t, b, "sess-2", "alice", "web")
	loginTestSession(t, b, "sess-3", "alice", "mobile")
	token := issueTestLogoutToken(t, b, "sess-1", "idp-a")
	result := consumeTestLogoutToken(t, b, token.ID, "idp-a")
	if result.Terminated != 2 {
		t.Fatalf("terminated = %d, want 2", result.Terminated)
	}
	for _, id := range []string{"sess-1", "sess-2"} {
		if session, ok := b.SessionView(id); !ok || session.State != impl.SessionClosed {
			t.Fatalf("session %q = %+v/%v, want closed", id, session, ok)
		}
	}
	if session, ok := b.SessionView("sess-3"); !ok || session.State != impl.SessionActive {
		t.Fatalf("mobile session = %+v/%v, want active", session, ok)
	}
}

func TestRevokeSessionClosesOneSession(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	loginTestSession(t, b, "sess-2", "alice", "web")
	closed, err := b.RevokeSession("sess-1")
	if err != nil {
		t.Fatalf("RevokeSession failed: %v", err)
	}
	if closed.State != impl.SessionClosed {
		t.Fatalf("revoked session = %+v, want the closed state", closed)
	}
	if session, ok := b.SessionView("sess-2"); !ok || session.State != impl.SessionActive {
		t.Fatalf("other session = %+v/%v, want active", session, ok)
	}
	if active := b.ActiveSessionCount(); active != 1 {
		t.Fatalf("active sessions = %d, want 1", active)
	}
}

func TestPurgePrincipalClosesSessions(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	loginTestSession(t, b, "sess-2", "alice", "mobile")
	closed, err := b.PurgePrincipal("alice")
	if err != nil {
		t.Fatalf("PurgePrincipal failed: %v", err)
	}
	if closed != 2 {
		t.Fatalf("closed sessions = %d, want 2", closed)
	}
	if active, err := b.ActiveSessions("alice"); err != nil || len(active) != 0 {
		t.Fatalf("ActiveSessions = %v/%v, want none after purge", active, err)
	}
	if b.HasActiveSession("alice") {
		t.Fatalf("HasActiveSession(alice) = true, want false after purge")
	}
}

func TestConsumeRejectsConsumedToken(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	token := issueTestLogoutToken(t, b, "sess-1", "idp-a")
	consumeTestLogoutToken(t, b, token.ID, "idp-a")
	if _, err := b.ConsumeLogoutToken(token.ID, "idp-a"); !errors.Is(err, impl.ErrTokenConsumed) {
		t.Fatalf("second consume error = %v, want ErrTokenConsumed", err)
	}
	if stats := b.Stats(); stats.Consumed != 1 || stats.Terminated != 1 {
		t.Fatalf("stats = %+v, want one consumption and one termination", stats)
	}
}

func TestConsumeRejectsWrongIssuer(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	token := issueTestLogoutToken(t, b, "sess-1", "idp-a")
	if _, err := b.ConsumeLogoutToken(token.ID, "idp-b"); !errors.Is(err, impl.ErrIssuerMismatch) {
		t.Fatalf("wrong issuer error = %v, want ErrIssuerMismatch", err)
	}
	if stored, ok := b.LogoutTokenView(token.ID); !ok || stored.State != impl.TokenIssued {
		t.Fatalf("token after rejected consume = %+v/%v, want issued", stored, ok)
	}
	if session, ok := b.SessionView("sess-1"); !ok || session.State != impl.SessionActive {
		t.Fatalf("session after rejected consume = %+v/%v, want active", session, ok)
	}
}

func TestConsumeRejectsUnknownToken(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	if _, err := b.ConsumeLogoutToken("no-such-token", "idp-a"); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("unknown token error = %v, want ErrTokenNotFound", err)
	}
	if stats := b.Stats(); stats.Consumed != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no consumption and one rejection", stats)
	}
}

func TestIssueRejectsClosedSession(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	if _, err := b.RevokeSession("sess-1"); err != nil {
		t.Fatalf("RevokeSession failed: %v", err)
	}
	if _, err := b.IssueLogoutToken("sess-1", "idp-a"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("issue for closed session error = %v, want ErrSessionClosed", err)
	}
	if tokens := b.IssuedTokenCount(); tokens != 0 {
		t.Fatalf("issued tokens = %d, want 0", tokens)
	}
}

func TestLoginEnforcesPrincipalCap(t *testing.T) {
	cfg := testLogoutConfig()
	cfg.MaxSessionsPerPrincipal = 2
	b := impl.NewLogoutTokenBroker(cfg)
	loginTestSession(t, b, "sess-1", "alice", "web")
	loginTestSession(t, b, "sess-2", "alice", "mobile")
	if _, err := b.Login("sess-3", "alice", "tablet"); !errors.Is(err, impl.ErrSessionCap) {
		t.Fatalf("login over principal cap error = %v, want ErrSessionCap", err)
	}
	if count, err := b.SessionCount("alice"); err != nil || count != 2 {
		t.Fatalf("SessionCount = %d/%v, want 2", count, err)
	}
}

func TestConsumeHonorsComparisonBudget(t *testing.T) {
	cfg := testLogoutConfig()
	cfg.MaxSessions = 32
	cfg.MaxComparisons = 4
	b := impl.NewLogoutTokenBroker(cfg)
	for i := 0; i < 32; i++ {
		loginTestSession(t, b, fmt.Sprintf("sess-%02d", i), fmt.Sprintf("user-%02d", i), "web")
	}
	token := issueTestLogoutToken(t, b, "sess-00", "idp-a")
	if _, err := b.ConsumeLogoutToken(token.ID, "idp-a"); err != nil {
		t.Fatalf("ConsumeLogoutToken failed: %v", err)
	}
	stats := b.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresConsumedTokens(t *testing.T) {
	b := impl.NewLogoutTokenBroker(testLogoutConfig())
	loginTestSession(t, b, "sess-1", "alice", "web")
	loginTestSession(t, b, "sess-2", "alice", "web")
	loginTestSession(t, b, "sess-3", "alice", "mobile")
	token := issueTestLogoutToken(t, b, "sess-1", "idp-a")
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewLogoutTokenBroker(testLogoutConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if active := restored.ActiveSessionCount(); active != 3 {
		t.Fatalf("active sessions after restore = %d, want 3", active)
	}
	result := consumeTestLogoutToken(t, restored, token.ID, "idp-a")
	if result.Terminated != 2 {
		t.Fatalf("terminated after restore = %d, want 2", result.Terminated)
	}
	if _, err := restored.ConsumeLogoutToken(token.ID, "idp-a"); !errors.Is(err, impl.ErrTokenConsumed) {
		t.Fatalf("replay after restore error = %v, want ErrTokenConsumed", err)
	}
	if session, ok := restored.SessionView("sess-3"); !ok || session.State != impl.SessionActive {
		t.Fatalf("mobile session after restore = %+v/%v, want active", session, ok)
	}
}

func TestConcurrentConsumesOnDistinctSessions(t *testing.T) {
	cfg := testLogoutConfig()
	cfg.MaxSessions = 16
	b := impl.NewLogoutTokenBroker(cfg)
	const workers = 8
	tokens := make([]string, workers)
	for i := 0; i < workers; i++ {
		loginTestSession(t, b, fmt.Sprintf("sess-%02d", i), fmt.Sprintf("user-%02d", i), "web")
		token := issueTestLogoutToken(t, b, fmt.Sprintf("sess-%02d", i), "idp-a")
		tokens[i] = token.ID
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.ConsumeLogoutToken(tokens[i], "idp-a")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("consume %d failed: %v", i, err)
		}
	}
	if stats := b.Stats(); stats.Consumed != workers || stats.Terminated != workers || stats.ActiveSessions != 0 {
		t.Fatalf("stats = %+v, want %d consumptions and no active session", stats, workers)
	}
}
