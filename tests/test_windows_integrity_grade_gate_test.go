package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-01"
)

func testGradeConfig() impl.GradeConfig {
	return impl.GradeConfig{
		MaxPendingRequests:   2,
		MaxRequestsPerUser:   2,
		MaxRequestsPerBinary: 2,
		CooldownEpochs:       2,
		ElevatedLevel:        impl.LevelHigh,
		MaxTokens:            8,
		MaxObjects:           8,
	}
}

func createTestToken(t *testing.T, g *impl.WindowsIntegrityGradeGate, user, session string) impl.Token {
	t.Helper()
	token, err := g.CreateToken(user, session)
	if err != nil {
		t.Fatalf("CreateToken(%q, %q) failed: %v", user, session, err)
	}
	return token
}

func elevateTestToken(t *testing.T, g *impl.WindowsIntegrityGradeGate, token impl.Token, binary string) impl.Token {
	t.Helper()
	request, err := g.RequestElevation(token.ID, binary, "install-update")
	if err != nil {
		t.Fatalf("RequestElevation failed: %v", err)
	}
	elevated, err := g.ApproveElevation(request.ID, "consent-ticket")
	if err != nil {
		t.Fatalf("ApproveElevation failed: %v", err)
	}
	return elevated
}

func TestCreateTokenStartsAtMedium(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	first := createTestToken(t, g, "alice", "session-1")
	if first.ID == "" || first.Level != impl.LevelMedium || first.Session != "session-1" {
		t.Fatalf("token = %+v, want a medium token bound to the session", first)
	}
	second := createTestToken(t, g, "alice", "session-1")
	if second.ID == first.ID {
		t.Fatal("two tokens share the same identifier")
	}
	stored, ok := g.Token(first.ID)
	if !ok || stored.User != "alice" || stored.Level != impl.LevelMedium {
		t.Fatalf("stored token = %+v/%v, want the created medium token", stored, ok)
	}
	if stats := g.Stats(); stats.Tokens != 2 {
		t.Fatalf("token count = %d, want 2", stats.Tokens)
	}
}

func TestCreateTokenValidatesArgumentsAndBudget(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	if _, err := g.CreateToken(" ", "session-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank user error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.CreateToken("alice", " "); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank session error = %v, want ErrInvalidArgument", err)
	}
	cfg := testGradeConfig()
	cfg.MaxTokens = 1
	small := impl.NewWindowsIntegrityGradeGate(cfg)
	createTestToken(t, small, "alice", "session-1")
	if _, err := small.CreateToken("bob", "session-2"); !errors.Is(err, impl.ErrTokenBudget) {
		t.Fatalf("token budget error = %v, want ErrTokenBudget", err)
	}
}

func TestRegisterObjectValidatesLabel(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	if err := g.RegisterObject(" ", impl.LevelHigh, false); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank object error = %v, want ErrInvalidArgument", err)
	}
	if err := g.RegisterObject("x", 0, false); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("zero level error = %v, want ErrInvalidLevel", err)
	}
	if err := g.RegisterObject("x", impl.IntegrityLevel(5), false); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("out-of-range level error = %v, want ErrInvalidLevel", err)
	}
	if err := g.RegisterObject("report.txt", impl.LevelHigh, false); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	if err := g.RegisterObject("report.txt", impl.LevelLow, true); !errors.Is(err, impl.ErrObjectExists) {
		t.Fatalf("duplicate object error = %v, want ErrObjectExists", err)
	}
	cfg := testGradeConfig()
	cfg.MaxObjects = 1
	small := impl.NewWindowsIntegrityGradeGate(cfg)
	if err := small.RegisterObject("one", impl.LevelMedium, false); err != nil {
		t.Fatalf("first object failed: %v", err)
	}
	if err := small.RegisterObject("two", impl.LevelMedium, false); !errors.Is(err, impl.ErrObjectBudget) {
		t.Fatalf("object budget error = %v, want ErrObjectBudget", err)
	}
}

func TestCheckAccessAllowsSameLevelWrite(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	if err := g.RegisterObject("notes.txt", impl.LevelMedium, false); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	verdict, err := g.CheckAccess(token.ID, "notes.txt", impl.AccessWrite, true)
	if err != nil {
		t.Fatalf("CheckAccess failed: %v", err)
	}
	if !verdict.Allowed || verdict.Reason != impl.AccessReasonAllowed || verdict.Level != impl.LevelMedium {
		t.Fatalf("verdict = %+v, want an allowed medium write", verdict)
	}
}

func TestCheckAccessDeniesLowWriteUpEvenWhenGranted(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	if err := g.RegisterObject("system.bin", impl.LevelHigh, true); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	for _, access := range []impl.AccessKind{impl.AccessWrite, impl.AccessCreate, impl.AccessDelete} {
		verdict, err := g.CheckAccess(token.ID, "system.bin", access, true)
		if err != nil {
			t.Fatalf("CheckAccess(%q) failed: %v", access, err)
		}
		if verdict.Allowed || verdict.Reason != impl.AccessReasonWriteUp {
			t.Fatalf("verdict for %q = %+v, want a mandatory write-up rejection", access, verdict)
		}
	}
}

func TestCheckAccessReadUpFollowsObjectPolicy(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	if err := g.RegisterObject("open.log", impl.LevelHigh, true); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	if err := g.RegisterObject("closed.log", impl.LevelHigh, false); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	open, err := g.CheckAccess(token.ID, "open.log", impl.AccessRead, true)
	if err != nil {
		t.Fatalf("CheckAccess failed: %v", err)
	}
	if !open.Allowed || open.Reason != impl.AccessReasonAllowed {
		t.Fatalf("open read verdict = %+v, want allowed read-up", open)
	}
	closed, err := g.CheckAccess(token.ID, "closed.log", impl.AccessRead, true)
	if err != nil {
		t.Fatalf("CheckAccess failed: %v", err)
	}
	if closed.Allowed || closed.Reason != impl.AccessReasonReadUp {
		t.Fatalf("closed read verdict = %+v, want a mandatory read-up rejection", closed)
	}
}

func TestCheckAccessDeniesWithoutNormalPermission(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	if err := g.RegisterObject("notes.txt", impl.LevelMedium, true); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	verdict, err := g.CheckAccess(token.ID, "notes.txt", impl.AccessRead, false)
	if err != nil {
		t.Fatalf("CheckAccess failed: %v", err)
	}
	if verdict.Allowed || verdict.Reason != impl.AccessReasonNormalDenied {
		t.Fatalf("verdict = %+v, want a normal-permission rejection", verdict)
	}
	if _, err := g.CheckAccess("missing-token", "notes.txt", impl.AccessRead, true); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("missing token error = %v, want ErrTokenNotFound", err)
	}
}

func TestRequestElevationCreatesPendingRequest(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	request, err := g.RequestElevation(token.ID, "/opt/installer", "apply-patch")
	if err != nil {
		t.Fatalf("RequestElevation failed: %v", err)
	}
	if request.ID == "" || request.State != impl.RequestPending || request.User != "alice" || request.Binary != "/opt/installer" {
		t.Fatalf("request = %+v, want a pending request for the token owner", request)
	}
	pending := g.PendingElevations()
	if len(pending) != 1 || pending[0].ID != request.ID {
		t.Fatalf("pending requests = %+v, want the recorded request", pending)
	}
	stored, ok := g.Token(token.ID)
	if !ok || stored.Level != impl.LevelMedium {
		t.Fatalf("original token = %+v/%v, want it unchanged at medium level", stored, ok)
	}
}

func TestRequestElevationBudgetAndCooldown(t *testing.T) {
	cfg := testGradeConfig()
	cfg.MaxRequestsPerUser = 1
	cfg.CooldownEpochs = 2
	g := impl.NewWindowsIntegrityGradeGate(cfg)
	token := createTestToken(t, g, "alice", "session-1")
	if _, err := g.RequestElevation(token.ID, "/opt/installer", "first"); err != nil {
		t.Fatalf("first request failed: %v", err)
	}
	if _, err := g.RequestElevation(token.ID, "/opt/installer", "second"); !errors.Is(err, impl.ErrElevationBudget) {
		t.Fatalf("budget error = %v, want ErrElevationBudget", err)
	}
	if _, err := g.RequestElevation(token.ID, "/opt/installer", "third"); !errors.Is(err, impl.ErrElevationCooldown) {
		t.Fatalf("cooldown error = %v, want ErrElevationCooldown", err)
	}
	g.AdvanceEpoch()
	if _, err := g.RequestElevation(token.ID, "/opt/installer", "fourth"); !errors.Is(err, impl.ErrElevationCooldown) {
		t.Fatalf("early cooldown exit error = %v, want ErrElevationCooldown", err)
	}
	g.AdvanceEpoch()
	if _, err := g.RequestElevation(token.ID, "/opt/installer", "after-cooldown"); err != nil {
		t.Fatalf("request after cooldown failed: %v", err)
	}
	if stats := g.Stats(); stats.BudgetRejects != 1 || stats.CooldownRejects != 2 {
		t.Fatalf("stats = %+v, want one budget and two cooldown rejections", stats)
	}
}

func TestApproveElevationIssuesNewToken(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	request, err := g.RequestElevation(token.ID, "/opt/installer", "apply-patch")
	if err != nil {
		t.Fatalf("RequestElevation failed: %v", err)
	}
	elevated, err := g.ApproveElevation(request.ID, "consent-1")
	if err != nil {
		t.Fatalf("ApproveElevation failed: %v", err)
	}
	if elevated.ID == token.ID || elevated.Level != impl.LevelHigh {
		t.Fatalf("elevated token = %+v, want a new high-level token", elevated)
	}
	if elevated.LinkedToken != token.ID || elevated.ElevationFrom != request.ID || elevated.Session != "session-1" {
		t.Fatalf("elevated token = %+v, want the original token and request recorded", elevated)
	}
	original, ok := g.Token(token.ID)
	if !ok || original.Level != impl.LevelMedium {
		t.Fatalf("original token = %+v/%v, want it left at medium level", original, ok)
	}
	if _, err := g.ApproveElevation(request.ID, "consent-2"); !errors.Is(err, impl.ErrConsentConsumed) {
		t.Fatalf("second approval error = %v, want ErrConsentConsumed", err)
	}
	if stats := g.Stats(); stats.Tokens != 2 || stats.ElevationTokens != 1 || stats.Approved != 1 {
		t.Fatalf("stats = %+v, want two tokens and one elevation token", stats)
	}
}

func TestDenyElevationBlocksApproval(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	request, err := g.RequestElevation(token.ID, "/opt/installer", "apply-patch")
	if err != nil {
		t.Fatalf("RequestElevation failed: %v", err)
	}
	if err := g.DenyElevation(request.ID); err != nil {
		t.Fatalf("DenyElevation failed: %v", err)
	}
	if _, err := g.ApproveElevation(request.ID, "consent-1"); !errors.Is(err, impl.ErrRequestNotPending) {
		t.Fatalf("approval after denial error = %v, want ErrRequestNotPending", err)
	}
	if pending := g.PendingElevations(); len(pending) != 0 {
		t.Fatalf("pending requests = %+v, want none", pending)
	}
	if stats := g.Stats(); stats.Denied != 1 {
		t.Fatalf("denied requests = %d, want 1", stats.Denied)
	}
}

func TestPendingRequestBudgetEnforced(t *testing.T) {
	cfg := testGradeConfig()
	cfg.MaxPendingRequests = 1
	g := impl.NewWindowsIntegrityGradeGate(cfg)
	first := createTestToken(t, g, "alice", "session-1")
	second := createTestToken(t, g, "bob", "session-2")
	if _, err := g.RequestElevation(first.ID, "/opt/installer", "first"); err != nil {
		t.Fatalf("first request failed: %v", err)
	}
	if _, err := g.RequestElevation(second.ID, "/opt/installer", "second"); !errors.Is(err, impl.ErrPendingBudget) {
		t.Fatalf("pending budget error = %v, want ErrPendingBudget", err)
	}
	if pending := g.PendingElevations(); len(pending) != 1 {
		t.Fatalf("pending requests = %d, want 1", len(pending))
	}
}

func TestLaunchProcessRequiresMatchingSession(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	elevated := elevateTestToken(t, g, token, "/opt/installer")
	if _, err := g.LaunchProcess(elevated.ID, "/opt/app", "session-2"); !errors.Is(err, impl.ErrSessionMismatch) {
		t.Fatalf("wrong session error = %v, want ErrSessionMismatch", err)
	}
	process, err := g.LaunchProcess(elevated.ID, "/opt/app", "session-1")
	if err != nil {
		t.Fatalf("LaunchProcess failed: %v", err)
	}
	if process.ID == "" || process.Level != impl.LevelHigh || process.User != "alice" || process.Session != "session-1" {
		t.Fatalf("process = %+v, want a high-level process in the token session", process)
	}
}

func TestStatsCountsGateActivity(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	if err := g.RegisterObject("system.bin", impl.LevelHigh, false); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	elevated := elevateTestToken(t, g, token, "/opt/installer")
	if _, err := g.LaunchProcess(elevated.ID, "/opt/app", "session-1"); err != nil {
		t.Fatalf("LaunchProcess failed: %v", err)
	}
	if _, err := g.CheckAccess(token.ID, "system.bin", impl.AccessWrite, true); err != nil {
		t.Fatalf("CheckAccess failed: %v", err)
	}
	stats := g.Stats()
	if stats.Tokens != 2 || stats.Objects != 1 || stats.Approved != 1 || stats.ElevationTokens != 1 {
		t.Fatalf("stats = %+v, want two tokens, one object and one elevation token", stats)
	}
	if stats.Processes != 1 || stats.Pending != 0 || stats.Denied != 0 {
		t.Fatalf("stats = %+v, want one process and no pending request", stats)
	}
}

func TestSnapshotRestorePreservesTokensAndLabels(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	token := createTestToken(t, g, "alice", "session-1")
	if err := g.RegisterObject("system.bin", impl.LevelHigh, false); err != nil {
		t.Fatalf("RegisterObject failed: %v", err)
	}
	elevated := elevateTestToken(t, g, token, "/opt/installer")
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWindowsIntegrityGradeGate(testGradeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restoredToken, ok := restored.Token(elevated.ID)
	if !ok || restoredToken.Level != impl.LevelHigh || restoredToken.Session != "session-1" {
		t.Fatalf("restored elevated token = %+v/%v, want high level in the original session", restoredToken, ok)
	}
	if _, err := restored.LaunchProcess(elevated.ID, "/opt/app", "session-2"); !errors.Is(err, impl.ErrSessionMismatch) {
		t.Fatalf("restored wrong-session error = %v, want ErrSessionMismatch", err)
	}
	if _, err := restored.LaunchProcess(elevated.ID, "/opt/app", "session-1"); err != nil {
		t.Fatalf("restored LaunchProcess failed: %v", err)
	}
	allowed, err := restored.CheckAccess(elevated.ID, "system.bin", impl.AccessWrite, true)
	if err != nil {
		t.Fatalf("restored CheckAccess failed: %v", err)
	}
	if !allowed.Allowed {
		t.Fatalf("restored elevated write verdict = %+v, want allowed", allowed)
	}
	denied, err := restored.CheckAccess(token.ID, "system.bin", impl.AccessWrite, true)
	if err != nil {
		t.Fatalf("restored CheckAccess failed: %v", err)
	}
	if denied.Allowed {
		t.Fatalf("restored medium write verdict = %+v, want a write-up rejection", denied)
	}
}
