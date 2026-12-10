package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-password-change-session-revoke"
)

func testSessionConfig() impl.SessionConfig {
	return impl.SessionConfig{
		MaxSessionsPerUser: 8,
		TokenTTL:           8,
		MaxUsers:           64,
	}
}

func newSessionGate(t *testing.T, cfg impl.SessionConfig) *impl.SessionGate {
	t.Helper()
	return impl.NewSessionGate(cfg)
}

func loginSession(t *testing.T, gate *impl.SessionGate, userID, deviceID string) impl.LoginReceipt {
	t.Helper()
	receipt, err := gate.Login(userID, deviceID)
	if err != nil {
		t.Fatalf("Login(%s, %s): %v", userID, deviceID, err)
	}
	return receipt
}

func refreshSession(t *testing.T, gate *impl.SessionGate, userID, deviceID, tokenID string) impl.RefreshReceipt {
	t.Helper()
	receipt, err := gate.Refresh(userID, deviceID, tokenID)
	if err != nil {
		t.Fatalf("Refresh(%s, %s, %s): %v", userID, deviceID, tokenID, err)
	}
	return receipt
}

func changeSessionPassword(t *testing.T, gate *impl.SessionGate, userID string) impl.PasswordChangeReport {
	t.Helper()
	report, err := gate.ChangePassword(userID)
	if err != nil {
		t.Fatalf("ChangePassword(%s): %v", userID, err)
	}
	return report
}

func beginSessionRevocation(t *testing.T, gate *impl.SessionGate, userID string) impl.RevocationPlan {
	t.Helper()
	plan, err := gate.BeginPasswordChange(userID)
	if err != nil {
		t.Fatalf("BeginPasswordChange(%s): %v", userID, err)
	}
	return plan
}

func commitSessionRevocation(t *testing.T, gate *impl.SessionGate, planID string) impl.PasswordChangeReport {
	t.Helper()
	report, err := gate.CommitPasswordChange(planID)
	if err != nil {
		t.Fatalf("CommitPasswordChange(%s): %v", planID, err)
	}
	return report
}

func TestNewSessionGateStartsEmpty(t *testing.T) {
	cfg := testSessionConfig()
	gate := newSessionGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := gate.UserCount(); got != 0 {
		t.Fatalf("UserCount() = %d, want 0", got)
	}
	if got := gate.SessionCount(); got != 0 {
		t.Fatalf("SessionCount() = %d, want 0", got)
	}
	if got := gate.ActiveSessions("alice"); got != 0 {
		t.Fatalf("ActiveSessions(alice) = %d, want 0", got)
	}
	if got := gate.Sessions("alice"); len(got) != 0 {
		t.Fatalf("Sessions(alice) = %+v, want none", got)
	}
	if _, ok := gate.Session("alice", "dev-1"); ok {
		t.Fatal("Session(alice, dev-1) succeeded on an empty gate")
	}
	if _, ok := gate.Token("alice", "token-1"); ok {
		t.Fatal("Token(alice, token-1) succeeded on an empty gate")
	}
	if got := gate.Tokens("alice"); len(got) != 0 {
		t.Fatalf("Tokens(alice) = %+v, want none", got)
	}
	if got := gate.Epoch("alice"); got != 1 {
		t.Fatalf("Epoch(alice) = %d, want the initial 1", got)
	}
	if got := gate.RevokedTokens("alice"); len(got) != 0 {
		t.Fatalf("RevokedTokens(alice) = %+v, want none", got)
	}
	if got := gate.RevokedSessions("alice"); len(got) != 0 {
		t.Fatalf("RevokedSessions(alice) = %+v, want none", got)
	}
	if got := gate.PendingRevocations(); got != 0 {
		t.Fatalf("PendingRevocations() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Users != 0 || stats.Sessions != 0 || stats.Logins != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	loginSession(t, gate, "alice", "dev-1")
}

func TestConfigureSessionBoundsAdvancesGeneration(t *testing.T) {
	cfg := testSessionConfig()
	gate := newSessionGate(t, cfg)
	wider := cfg
	wider.MaxSessionsPerUser = 16
	wider.TokenTTL = 10
	wider.MaxUsers = 80
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := gate.Epoch("alice"); got != 1 {
		t.Fatalf("Epoch(alice) after Configure = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidSessionBounds(t *testing.T) {
	cfg := testSessionConfig()
	gate := newSessionGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SessionConfig
	}{
		{"zero sessions", impl.SessionConfig{MaxSessionsPerUser: 0, TokenTTL: 2, MaxUsers: 2}},
		{"negative ttl", impl.SessionConfig{MaxSessionsPerUser: 2, TokenTTL: -1, MaxUsers: 2}},
		{"zero users", impl.SessionConfig{MaxSessionsPerUser: 2, TokenTTL: 2, MaxUsers: 0}},
		{"negative sessions", impl.SessionConfig{MaxSessionsPerUser: -4, TokenTTL: 2, MaxUsers: 2}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxUsers = 96
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestLoginSessionOpensSessionAndToken(t *testing.T) {
	gate := newSessionGate(t, testSessionConfig())
	receipt := loginSession(t, gate, "alice", "dev-1")
	if receipt.UserID != "alice" || receipt.DeviceID != "dev-1" || receipt.TokenID == "" {
		t.Fatalf("Login = %+v, want an issued token for alice on dev-1", receipt)
	}
	if receipt.TTL != 8 || receipt.Epoch != 1 || receipt.Generation != 1 || receipt.Revision != 1 {
		t.Fatalf("Login = %+v, want ttl 8 at epoch 1 and revision 1", receipt)
	}
	session, ok := gate.Session("alice", "dev-1")
	if !ok || session.State != impl.SessionActive || session.Epoch != 1 {
		t.Fatalf("Session(alice, dev-1) = %+v/%v, want an active epoch 1 session", session, ok)
	}
	token, ok := gate.Token("alice", receipt.TokenID)
	if !ok || token.State != impl.TokenActive || token.TTL != 8 || token.Generation != 1 || token.Epoch != 1 {
		t.Fatalf("Token = %+v/%v, want an active token with ttl 8", token, ok)
	}
	if got := gate.ActiveSessions("alice"); got != 1 {
		t.Fatalf("ActiveSessions(alice) = %d, want 1", got)
	}
	if got := gate.UserCount(); got != 1 {
		t.Fatalf("UserCount() = %d, want 1", got)
	}
	if got := gate.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want 1", got)
	}
	if got := gate.Epoch("alice"); got != 1 {
		t.Fatalf("Epoch(alice) = %d, want 1", got)
	}
	stats := gate.Stats()
	if stats.Users != 1 || stats.Sessions != 1 || stats.Active != 1 || stats.Tokens != 1 || stats.Logins != 1 {
		t.Fatalf("Stats() = %+v, want one active session and token", stats)
	}
}

func TestRefreshSessionRotatesToken(t *testing.T) {
	gate := newSessionGate(t, testSessionConfig())
	login := loginSession(t, gate, "alice", "dev-1")
	refreshed := refreshSession(t, gate, "alice", "dev-1", login.TokenID)
	if refreshed.TokenID == login.TokenID || refreshed.TokenID == "" {
		t.Fatalf("Refresh = %+v, want a fresh token identifier", refreshed)
	}
	if refreshed.Generation != 2 || refreshed.TTL != 7 || refreshed.Epoch != 1 || refreshed.Revision != 2 {
		t.Fatalf("Refresh = %+v, want generation 2, ttl 7 at revision 2", refreshed)
	}
	old, ok := gate.Token("alice", login.TokenID)
	if !ok || old.State != impl.TokenRotated {
		t.Fatalf("Token(previous) = %+v/%v, want the rotated state", old, ok)
	}
	active, ok := gate.Token("alice", refreshed.TokenID)
	if !ok || active.State != impl.TokenActive || active.TTL != 7 || active.Generation != 2 {
		t.Fatalf("Token(new) = %+v/%v, want the active rotated token", active, ok)
	}
	verdict, err := gate.Validate("alice", "dev-1", refreshed.TokenID)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !verdict.Active || verdict.Reason != impl.VerdictOK || verdict.Epoch != 1 {
		t.Fatalf("Validate = %+v, want an accepted epoch 1 token", verdict)
	}
	if got := gate.Stats().Refreshes; got != 1 {
		t.Fatalf("Stats().Refreshes = %d, want 1", got)
	}
}

func TestChangePasswordRevokesEverySessionOnce(t *testing.T) {
	gate := newSessionGate(t, testSessionConfig())
	first := loginSession(t, gate, "alice", "dev-1")
	second := loginSession(t, gate, "alice", "dev-2")
	report := changeSessionPassword(t, gate, "alice")
	if report.Sessions != 2 || report.Tokens != 2 {
		t.Fatalf("ChangePassword = %+v, want two revoked sessions and tokens", report)
	}
	if report.Epoch != 2 || report.Generation != 2 || report.Revision != 3 {
		t.Fatalf("ChangePassword = %+v, want epoch 2 at generation 2 and revision 3", report)
	}
	if got := gate.Epoch("alice"); got != 2 {
		t.Fatalf("Epoch(alice) = %d, want 2", got)
	}
	if got := gate.ActiveSessions("alice"); got != 0 {
		t.Fatalf("ActiveSessions(alice) = %d, want 0", got)
	}
	for _, deviceID := range []string{"dev-1", "dev-2"} {
		session, ok := gate.Session("alice", deviceID)
		if !ok || session.State != impl.SessionRevoked || session.Epoch != 2 {
			t.Fatalf("Session(%s) = %+v/%v, want a revoked epoch 2 session", deviceID, session, ok)
		}
	}
	revoked := gate.RevokedTokens("alice")
	if len(revoked) != 2 || revoked[0] != first.TokenID || revoked[1] != second.TokenID {
		t.Fatalf("RevokedTokens(alice) = %+v, want both accepted tokens sorted", revoked)
	}
	verdict, err := gate.Validate("alice", "dev-1", first.TokenID)
	if err != nil {
		t.Fatalf("Validate(revoked): %v", err)
	}
	if verdict.Active || verdict.Reason == impl.VerdictOK {
		t.Fatalf("Validate(revoked) = %+v, want a rejected verdict", verdict)
	}
	fresh := loginSession(t, gate, "alice", "dev-3")
	if fresh.Epoch != 2 || fresh.Revision != 4 {
		t.Fatalf("Login after the change = %+v, want epoch 2 at revision 4", fresh)
	}
	stats := gate.Stats()
	if stats.PasswordChanges != 1 || stats.RevokedTokens != 2 || stats.RevokedSessions != 2 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want one change revoking two entries", stats)
	}
}

func TestTwoPhasePasswordChangeCommits(t *testing.T) {
	gate := newSessionGate(t, testSessionConfig())
	login := loginSession(t, gate, "alice", "dev-1")
	plan := beginSessionRevocation(t, gate, "alice")
	if plan.UserID != "alice" || plan.Epoch != 1 || plan.Sessions != 1 || plan.Revision != 1 {
		t.Fatalf("BeginPasswordChange = %+v, want one session at epoch 1", plan)
	}
	if got := gate.PendingRevocations(); got != 1 {
		t.Fatalf("PendingRevocations() = %d, want 1", got)
	}
	report := commitSessionRevocation(t, gate, plan.PlanID)
	if report.Sessions != 1 || report.Tokens != 1 || report.Epoch != 2 || report.Generation != 2 {
		t.Fatalf("CommitPasswordChange = %+v, want one revocation at epoch 2", report)
	}
	if got := gate.PendingRevocations(); got != 0 {
		t.Fatalf("PendingRevocations() after commit = %d, want 0", got)
	}
	session, ok := gate.Session("alice", "dev-1")
	if !ok || session.State != impl.SessionRevoked {
		t.Fatalf("Session(dev-1) = %+v/%v, want the revoked session", session, ok)
	}
	verdict, err := gate.Validate("alice", "dev-1", login.TokenID)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if verdict.Active {
		t.Fatalf("Validate = %+v, want the revoked token rejected", verdict)
	}
}

func TestLoginRejectsInvalidDuplicateAndCapacity(t *testing.T) {
	cfg := testSessionConfig()
	cfg.MaxSessionsPerUser = 2
	cfg.MaxUsers = 1
	gate := newSessionGate(t, cfg)
	if _, err := gate.Login("", "dev-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Login with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Login("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Login with an empty device = %v, want ErrInvalidArgument", err)
	}
	loginSession(t, gate, "alice", "dev-1")
	loginSession(t, gate, "alice", "dev-2")
	if _, err := gate.Login("alice", "dev-1"); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate Login = %v, want ErrSessionExists", err)
	}
	if _, err := gate.Login("alice", "dev-3"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Login beyond MaxSessionsPerUser = %v, want ErrSessionLimit", err)
	}
	if _, err := gate.Login("bob", "dev-1"); !errors.Is(err, impl.ErrUserCapacity) {
		t.Fatalf("Login beyond MaxUsers = %v, want ErrUserCapacity", err)
	}
	if got := gate.ActiveSessions("alice"); got != 2 {
		t.Fatalf("ActiveSessions(alice) = %d, want 2", got)
	}
	if got := gate.UserCount(); got != 1 {
		t.Fatalf("UserCount() = %d, want 1", got)
	}
	if got := gate.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
}

func TestRefreshRejectsUnknownExpiredAndLoggedOut(t *testing.T) {
	cfg := testSessionConfig()
	cfg.TokenTTL = 2
	gate := newSessionGate(t, cfg)
	login := loginSession(t, gate, "alice", "dev-1")
	if _, err := gate.Refresh("alice", "dev-1", "token-x"); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("Refresh with an unknown token = %v, want ErrTokenUnknown", err)
	}
	if _, err := gate.Refresh("alice", "dev-2", login.TokenID); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("Refresh from another device = %v, want ErrTokenUnknown", err)
	}
	first := refreshSession(t, gate, "alice", "dev-1", login.TokenID)
	if first.TTL != 1 {
		t.Fatalf("first Refresh = %+v, want ttl 1", first)
	}
	second := refreshSession(t, gate, "alice", "dev-1", first.TokenID)
	if second.TTL != 0 {
		t.Fatalf("second Refresh = %+v, want ttl 0", second)
	}
	if _, err := gate.Refresh("alice", "dev-1", second.TokenID); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("Refresh after the lifetime is exhausted = %v, want ErrTokenExpired", err)
	}
	if err := gate.Logout("alice", "dev-1"); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := gate.Refresh("alice", "dev-1", second.TokenID); !errors.Is(err, impl.ErrSessionState) {
		t.Fatalf("Refresh on a logged-out session = %v, want ErrSessionState", err)
	}
	stats := gate.Stats()
	if stats.Refreshes != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two refreshes and four rejections", stats)
	}
}

func TestLogoutAndRevokeRejectTerminalSessions(t *testing.T) {
	gate := newSessionGate(t, testSessionConfig())
	if err := gate.Logout("alice", "dev-9"); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("Logout of an unknown session = %v, want ErrSessionUnknown", err)
	}
	loginSession(t, gate, "alice", "dev-1")
	if err := gate.Logout("alice", "dev-1"); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if err := gate.Logout("alice", "dev-1"); !errors.Is(err, impl.ErrSessionState) {
		t.Fatalf("repeated Logout = %v, want ErrSessionState", err)
	}
	if err := gate.RevokeSession("alice", "dev-9"); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("RevokeSession of an unknown session = %v, want ErrSessionUnknown", err)
	}
	loginSession(t, gate, "alice", "dev-2")
	if err := gate.RevokeSession("alice", "dev-2"); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	if err := gate.RevokeSession("alice", "dev-2"); !errors.Is(err, impl.ErrSessionState) {
		t.Fatalf("repeated RevokeSession = %v, want ErrSessionState", err)
	}
	session, ok := gate.Session("alice", "dev-1")
	if !ok || session.State != impl.SessionLoggedOut {
		t.Fatalf("Session(dev-1) = %+v/%v, want the logged-out state", session, ok)
	}
	stats := gate.Stats()
	if stats.Rejected != 4 || stats.RevokedSessions != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one revoke", stats)
	}
}

func TestSessionLimitRejectsExtraDevices(t *testing.T) {
	cfg := testSessionConfig()
	cfg.MaxSessionsPerUser = 4
	gate := newSessionGate(t, cfg)
	for i := 0; i < 4; i++ {
		loginSession(t, gate, "alice", fmt.Sprintf("dev-%d", i))
	}
	if _, err := gate.Login("alice", "dev-4"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Login beyond MaxSessionsPerUser = %v, want ErrSessionLimit", err)
	}
	if got := gate.ActiveSessions("alice"); got != 4 {
		t.Fatalf("ActiveSessions(alice) = %d, want 4", got)
	}
	if got := gate.SessionCount(); got != 4 {
		t.Fatalf("SessionCount() = %d, want 4", got)
	}
	stats := gate.Stats()
	if stats.Active != 4 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four active sessions and one rejection", stats)
	}
}

func TestCompactSessionsStaysWithinBudget(t *testing.T) {
	cfg := testSessionConfig()
	cfg.MaxSessionsPerUser = 4
	gate := newSessionGate(t, cfg)
	for i := 0; i < 3; i++ {
		loginSession(t, gate, "alice", fmt.Sprintf("dev-%d", i))
	}
	report := changeSessionPassword(t, gate, "alice")
	if report.Sessions != 3 || report.Tokens != 3 {
		t.Fatalf("ChangePassword = %+v, want three revoked sessions", report)
	}
	compacted, err := gate.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.Examined < 1 || compacted.Examined > cfg.MaxSessionsPerUser {
		t.Fatalf("Compact examined %d sessions, want between 1 and %d", compacted.Examined, cfg.MaxSessionsPerUser)
	}
	if compacted.Dropped != 3 || compacted.BudgetLeft != cfg.MaxSessionsPerUser-compacted.Examined {
		t.Fatalf("Compact = %+v, want three dropped sessions and the exact budget left", compacted)
	}
	if compacted.Generation != 3 {
		t.Fatalf("Compact generation = %d, want 3", compacted.Generation)
	}
	if got := gate.SessionCount(); got != 0 {
		t.Fatalf("SessionCount() after Compact = %d, want 0", got)
	}
	if got := gate.RevokedTokens("alice"); len(got) != 3 {
		t.Fatalf("RevokedTokens(alice) after Compact = %+v, want the retained revocation index", got)
	}
	again, err := gate.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if again.Dropped != 0 || again.Generation != 3 {
		t.Fatalf("empty Compact = %+v, want no change at generation 3", again)
	}
}

func TestSnapshotRoundTripKeepsSessionsAndRevocations(t *testing.T) {
	cfg := testSessionConfig()
	gate := newSessionGate(t, cfg)
	first := loginSession(t, gate, "alice", "dev-1")
	loginSession(t, gate, "alice", "dev-2")
	refreshed := refreshSession(t, gate, "alice", "dev-1", first.TokenID)
	report := changeSessionPassword(t, gate, "alice")
	if report.Sessions != 2 || report.Tokens != 2 {
		t.Fatalf("ChangePassword = %+v, want two revoked sessions", report)
	}
	freshLogin := loginSession(t, gate, "alice", "dev-3")
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := impl.NewSessionGate(impl.SessionConfig{MaxSessionsPerUser: 2, TokenTTL: 2, MaxUsers: 2})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := restored.Epoch("alice"); got != 2 {
		t.Fatalf("Epoch(alice) after restore = %d, want 2", got)
	}
	if got := restored.ActiveSessions("alice"); got != 1 {
		t.Fatalf("ActiveSessions(alice) after restore = %d, want 1", got)
	}
	if got := restored.SessionCount(); got != 3 {
		t.Fatalf("SessionCount() after restore = %d, want 3", got)
	}
	if got := restored.RevokedTokens("alice"); len(got) != 2 {
		t.Fatalf("RevokedTokens(alice) after restore = %+v, want 2", got)
	}
	if got := restored.RevokedSessions("alice"); len(got) != 2 {
		t.Fatalf("RevokedSessions(alice) after restore = %+v, want 2", got)
	}
	verdict, err := restored.Validate("alice", "dev-3", freshLogin.TokenID)
	if err != nil {
		t.Fatalf("Validate(active) after restore: %v", err)
	}
	if !verdict.Active || verdict.Epoch != 2 {
		t.Fatalf("Validate(active) after restore = %+v, want an accepted epoch 2 token", verdict)
	}
	old, err := restored.Validate("alice", "dev-1", refreshed.TokenID)
	if err != nil {
		t.Fatalf("Validate(revoked) after restore: %v", err)
	}
	if old.Active {
		t.Fatalf("Validate(revoked) after restore = %+v, want the revoked token rejected", old)
	}
	next := loginSession(t, restored, "alice", "dev-4")
	if next.Epoch != 2 {
		t.Fatalf("Login after restore = %+v, want epoch 2", next)
	}
	rotated := refreshSession(t, restored, "alice", "dev-3", freshLogin.TokenID)
	if rotated.Generation != 2 || rotated.TTL != 7 {
		t.Fatalf("Refresh after restore = %+v, want generation 2 at ttl 7", rotated)
	}
}

func TestRestoreRejectsUnreadableSessionPayload(t *testing.T) {
	gate := newSessionGate(t, testSessionConfig())
	login := loginSession(t, gate, "alice", "dev-1")
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-session-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := gate.UserCount(); got != 1 {
			t.Fatalf("UserCount() after payload %d = %d, want 1", i, got)
		}
		if got := gate.ActiveSessions("alice"); got != 1 {
			t.Fatalf("ActiveSessions(alice) after payload %d = %d, want 1", i, got)
		}
		if got := gate.Epoch("alice"); got != 1 {
			t.Fatalf("Epoch(alice) after payload %d = %d, want 1", i, got)
		}
		verdict, err := gate.Validate("alice", "dev-1", login.TokenID)
		if err != nil {
			t.Fatalf("Validate after payload %d: %v", i, err)
		}
		if !verdict.Active {
			t.Fatalf("Validate after payload %d = %+v, want the live token", i, verdict)
		}
	}
	loginSession(t, gate, "alice", "dev-2")
	if got := gate.ActiveSessions("alice"); got != 2 {
		t.Fatalf("ActiveSessions(alice) after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelLoginsUseDistinctUsers(t *testing.T) {
	cfg := testSessionConfig()
	cfg.MaxUsers = 16
	gate := newSessionGate(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	tokens := make(chan impl.LoginReceipt, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			userID := fmt.Sprintf("user-%d", index)
			receipt, err := gate.Login(userID, "dev-1")
			if err != nil {
				failures <- fmt.Errorf("Login(%s): %w", userID, err)
				return
			}
			tokens <- receipt
		}(i)
	}
	wg.Wait()
	close(failures)
	close(tokens)
	for err := range failures {
		t.Fatalf("parallel login: %v", err)
	}
	if got := gate.UserCount(); got != 6 {
		t.Fatalf("UserCount() = %d, want 6", got)
	}
	if got := gate.SessionCount(); got != 6 {
		t.Fatalf("SessionCount() = %d, want 6", got)
	}
	for receipt := range tokens {
		verdict, err := gate.Validate(receipt.UserID, "dev-1", receipt.TokenID)
		if err != nil {
			t.Fatalf("Validate(%s): %v", receipt.UserID, err)
		}
		if !verdict.Active {
			t.Fatalf("Validate(%s) = %+v, want an active session", receipt.UserID, verdict)
		}
	}
	stats := gate.Stats()
	if stats.Users != 6 || stats.Active != 6 || stats.Logins != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six accepted logins", stats)
	}
}
