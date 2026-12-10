package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-sandbox-egress-restore"
)

func testSandboxConfig() impl.SandboxConfig {
	return impl.SandboxConfig{
		MaxSessions:  8,
		EgressRules:  4,
		MaxTargets:   8,
		ExpireBudget: 4,
	}
}

func newTestSandbox(t *testing.T, cfg impl.SandboxConfig) *impl.Sandbox {
	t.Helper()
	return impl.NewSandbox(cfg)
}

func defineSandboxPolicy(t *testing.T, sandbox *impl.Sandbox, policyID string, targets ...string) impl.Policy {
	t.Helper()
	policy, err := sandbox.DefinePolicy(policyID, targets)
	if err != nil {
		t.Fatalf("DefinePolicy(%s): %v", policyID, err)
	}
	return policy
}

func openSandboxSession(t *testing.T, sandbox *impl.Sandbox, sessionID, toolset string) impl.SessionView {
	t.Helper()
	session, err := sandbox.OpenSession(sessionID, toolset)
	if err != nil {
		t.Fatalf("OpenSession(%s, %s): %v", sessionID, toolset, err)
	}
	return session
}

func allowSandboxTarget(t *testing.T, sandbox *impl.Sandbox, sessionID, target string) {
	t.Helper()
	if err := sandbox.AllowEgress(sessionID, target); err != nil {
		t.Fatalf("AllowEgress(%s, %s): %v", sessionID, target, err)
	}
}

func authorizeSandboxTool(t *testing.T, sandbox *impl.Sandbox, sessionID, tool string, rounds int) impl.ToolGrant {
	t.Helper()
	grant, err := sandbox.AuthorizeTool(sessionID, tool, rounds)
	if err != nil {
		t.Fatalf("AuthorizeTool(%s, %s, %d): %v", sessionID, tool, rounds, err)
	}
	return grant
}

func dialSandboxTarget(t *testing.T, sandbox *impl.Sandbox, sessionID, target string) impl.DialReport {
	t.Helper()
	report, err := sandbox.Dial(sessionID, target)
	if err != nil {
		t.Fatalf("Dial(%s, %s): %v", sessionID, target, err)
	}
	return report
}

func TestNewSandboxStartsEmpty(t *testing.T) {
	cfg := testSandboxConfig()
	sandbox := newTestSandbox(t, cfg)
	if got := sandbox.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := sandbox.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh sandbox", got)
	}
	if got := sandbox.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh sandbox", got)
	}
	if got := sandbox.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh sandbox", got)
	}
	if got := sandbox.SessionCount(); got != 0 {
		t.Fatalf("SessionCount() = %d, want no sessions", got)
	}
	if got := sandbox.OpenCount(); got != 0 {
		t.Fatalf("OpenCount() = %d, want no open sessions", got)
	}
	if got := sandbox.TargetCount(); got != 0 {
		t.Fatalf("TargetCount() = %d, want no targets", got)
	}
	if got := sandbox.ToolCount(); got != 0 {
		t.Fatalf("ToolCount() = %d, want no tools", got)
	}
	if got := sandbox.PolicyCount(); got != 0 {
		t.Fatalf("PolicyCount() = %d, want no policies", got)
	}
	if got := sandbox.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := sandbox.Policy("egress-1"); ok {
		t.Fatal("Policy reported a template that was never defined")
	}
	if got := sandbox.Policies(); len(got) != 0 {
		t.Fatalf("Policies() = %+v, want none", got)
	}
	if _, ok := sandbox.Session("ten-1"); ok {
		t.Fatal("Session reported a session that was never opened")
	}
	if got := sandbox.Sessions(); len(got) != 0 {
		t.Fatalf("Sessions() = %+v, want none", got)
	}
	if got := sandbox.TargetsOf("ten-1"); len(got) != 0 {
		t.Fatalf("TargetsOf(ten-1) = %+v, want none", got)
	}
	if got := sandbox.ToolsOf("ten-1"); len(got) != 0 {
		t.Fatalf("ToolsOf(ten-1) = %+v, want none", got)
	}
	if got := sandbox.SessionsByTool("tools-a"); len(got) != 0 {
		t.Fatalf("SessionsByTool(tools-a) = %+v, want none", got)
	}
	if got := sandbox.PolicyOf("ten-1"); got != "" {
		t.Fatalf("PolicyOf(ten-1) = %q, want an empty policy", got)
	}
	if got := sandbox.PolicyEpoch("ten-1"); got != 0 {
		t.Fatalf("PolicyEpoch(ten-1) = %d, want 0", got)
	}
	stats := sandbox.Stats()
	if stats.Sessions != 0 || stats.Targets != 0 || stats.Opened != 0 || stats.DeniedDials != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh sandbox", stats)
	}
	audit, err := sandbox.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Sessions != 0 || audit.Open != 0 || audit.Targets != 0 || audit.Tools != 0 || audit.Policies != 0 || audit.StaleTargets != 0 {
		t.Fatalf("Audit() = %+v, want an empty sandbox", audit)
	}
	policy := defineSandboxPolicy(t, sandbox, "egress-1", "api.example", "db.internal")
	if policy.PolicyID != "egress-1" || len(policy.Targets) != 2 || policy.Revision != 1 || policy.Generation != 2 {
		t.Fatalf("DefinePolicy = %+v, want two targets at revision 1 and generation 2", policy)
	}
	if got := sandbox.PolicyCount(); got != 1 {
		t.Fatalf("PolicyCount() = %d, want 1", got)
	}
	session := openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if session.SessionID != "ten-1" || session.Toolset != "tools-a" || session.State != impl.SessionOpen {
		t.Fatalf("OpenSession = %+v, want an open session", session)
	}
	if session.PolicyID != "default" || session.PolicyEpoch != 1 || session.Revision != 2 || session.Generation != 3 {
		t.Fatalf("OpenSession = %+v, want the default policy at epoch 1", session)
	}
	allowSandboxTarget(t, sandbox, "ten-1", "api.example")
	if got := sandbox.TargetsOf("ten-1"); len(got) != 1 || got[0] != "api.example" {
		t.Fatalf("TargetsOf(ten-1) = %+v, want api.example", got)
	}
	report := dialSandboxTarget(t, sandbox, "ten-1", "api.example")
	if !report.Allowed || report.Target != "api.example" || report.PolicyEpoch != 2 {
		t.Fatalf("Dial = %+v, want an allowed attempt at policy epoch 2", report)
	}
	stats = sandbox.Stats()
	if stats.Sessions != 1 || stats.Open != 1 || stats.Targets != 1 || stats.Opened != 1 || stats.AllowedDials != 1 {
		t.Fatalf("Stats() = %+v, want one open session with one allowed dial", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testSandboxConfig()
	sandbox := newTestSandbox(t, cfg)
	wider := cfg
	wider.MaxSessions = 12
	wider.EgressRules = 8
	wider.MaxTargets = 12
	wider.ExpireBudget = 8
	if err := sandbox.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := sandbox.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := sandbox.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := sandbox.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	defineSandboxPolicy(t, sandbox, "egress-1", "api.example", "db.internal")
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if err := sandbox.SetPolicy("ten-1", "egress-1"); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}
	allowSandboxTarget(t, sandbox, "ten-1", "extra.example")
	openSandboxSession(t, sandbox, "ten-2", "tools-b")
	tight := wider
	tight.MaxSessions = 1
	if err := sandbox.Configure(tight); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Configure below the session count = %v, want ErrSessionLimit", err)
	}
	tight = wider
	tight.MaxTargets = 2
	if err := sandbox.Configure(tight); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("Configure below a session target count = %v, want ErrTargetLimit", err)
	}
	tight = wider
	tight.EgressRules = 1
	if err := sandbox.Configure(tight); !errors.Is(err, impl.ErrEgressLimit) {
		t.Fatalf("Configure below a policy target count = %v, want ErrEgressLimit", err)
	}
	if got := sandbox.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := sandbox.Generation(); got != 7 {
		t.Fatalf("Generation() after rejected configurations = %d, want 7", got)
	}
	if got := sandbox.Revision(); got != 6 {
		t.Fatalf("Revision() after rejected configurations = %d, want 6", got)
	}
	accepted := wider
	accepted.MaxSessions = 16
	if err := sandbox.Configure(accepted); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := sandbox.Generation(); got != 8 {
		t.Fatalf("Generation() = %d, want 8 after two accepted configurations", got)
	}
	if got := sandbox.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7 after two accepted configurations", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSandboxConfig()
	sandbox := newTestSandbox(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SandboxConfig
	}{
		{"zero sessions", impl.SandboxConfig{MaxSessions: 0, EgressRules: 4, MaxTargets: 8, ExpireBudget: 4}},
		{"negative sessions", impl.SandboxConfig{MaxSessions: -2, EgressRules: 4, MaxTargets: 8, ExpireBudget: 4}},
		{"zero rules", impl.SandboxConfig{MaxSessions: 8, EgressRules: 0, MaxTargets: 8, ExpireBudget: 4}},
		{"negative rules", impl.SandboxConfig{MaxSessions: 8, EgressRules: -1, MaxTargets: 8, ExpireBudget: 4}},
		{"zero targets", impl.SandboxConfig{MaxSessions: 8, EgressRules: 4, MaxTargets: 0, ExpireBudget: 4}},
		{"negative targets", impl.SandboxConfig{MaxSessions: 8, EgressRules: 4, MaxTargets: -3, ExpireBudget: 4}},
		{"zero budget", impl.SandboxConfig{MaxSessions: 8, EgressRules: 4, MaxTargets: 8, ExpireBudget: 0}},
		{"negative budget", impl.SandboxConfig{MaxSessions: 8, EgressRules: 4, MaxTargets: 8, ExpireBudget: -2}},
	}
	for _, testCase := range cases {
		if err := sandbox.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := sandbox.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := sandbox.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := sandbox.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.MaxSessions = 10
	if err := sandbox.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := sandbox.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestPolicyAndSessionLifecycle(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	policy := defineSandboxPolicy(t, sandbox, "egress-1", "db.internal", "api.example")
	if len(policy.Targets) != 2 || policy.Targets[0] != "api.example" || policy.Targets[1] != "db.internal" {
		t.Fatalf("DefinePolicy = %+v, want targets in ascending order", policy)
	}
	if _, err := sandbox.DefinePolicy("egress-1", []string{"api.example"}); !errors.Is(err, impl.ErrPolicyExists) {
		t.Fatalf("duplicate DefinePolicy = %v, want ErrPolicyExists", err)
	}
	first := openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if first.PolicyID != "default" || first.PolicyEpoch != 1 || first.State != impl.SessionOpen {
		t.Fatalf("OpenSession = %+v, want the default policy at epoch 1", first)
	}
	openSandboxSession(t, sandbox, "ten-2", "tools-b")
	if got := sandbox.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() = %d, want 2", got)
	}
	if got := sandbox.OpenCount(); got != 2 {
		t.Fatalf("OpenCount() = %d, want 2", got)
	}
	sessions := sandbox.Sessions()
	if len(sessions) != 2 || sessions[0].SessionID != "ten-1" || sessions[1].SessionID != "ten-2" {
		t.Fatalf("Sessions() = %+v, want ten-1 and ten-2 in ascending order", sessions)
	}
	if err := sandbox.CloseSession("ten-2"); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if _, ok := sandbox.Session("ten-2"); ok {
		t.Fatal("Session still reports a closed session")
	}
	if got := sandbox.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() after close = %d, want 1", got)
	}
	if got := sandbox.OpenCount(); got != 1 {
		t.Fatalf("OpenCount() after close = %d, want 1", got)
	}
	if err := sandbox.CloseSession("ten-2"); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("repeated CloseSession = %v, want ErrSessionUnknown", err)
	}
	reopened := openSandboxSession(t, sandbox, "ten-2", "tools-c")
	if reopened.SessionID != "ten-2" || reopened.Toolset != "tools-c" {
		t.Fatalf("OpenSession after close = %+v, want a fresh session", reopened)
	}
	if got := sandbox.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	if got := sandbox.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6", got)
	}
}

func TestAllowEgressAndDial(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	allowSandboxTarget(t, sandbox, "ten-1", "db.internal")
	allowSandboxTarget(t, sandbox, "ten-1", "api.example")
	targets := sandbox.TargetsOf("ten-1")
	if len(targets) != 2 || targets[0] != "api.example" || targets[1] != "db.internal" {
		t.Fatalf("TargetsOf(ten-1) = %+v, want targets in ascending order", targets)
	}
	for _, target := range []string{"api.example", "db.internal"} {
		report := dialSandboxTarget(t, sandbox, "ten-1", target)
		if !report.Allowed || report.Target != target {
			t.Fatalf("Dial(%s) = %+v, want an allowed attempt", target, report)
		}
	}
	if err := sandbox.RemoveEgress("ten-1", "api.example"); err != nil {
		t.Fatalf("RemoveEgress: %v", err)
	}
	if got := sandbox.TargetsOf("ten-1"); len(got) != 1 || got[0] != "db.internal" {
		t.Fatalf("TargetsOf(ten-1) after removal = %+v, want db.internal", got)
	}
	if _, err := sandbox.Dial("ten-1", "api.example"); !errors.Is(err, impl.ErrEgressDenied) {
		t.Fatalf("Dial after removal = %v, want ErrEgressDenied", err)
	}
	if got := sandbox.PolicyEpoch("ten-1"); got != 4 {
		t.Fatalf("PolicyEpoch(ten-1) = %d, want 4", got)
	}
	stats := sandbox.Stats()
	if stats.Targets != 1 || stats.AllowedDials != 2 || stats.DeniedDials != 1 {
		t.Fatalf("Stats() = %+v, want two allowed and one denied dial", stats)
	}
	audit, err := sandbox.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Sessions != 1 || audit.Targets != 1 || audit.DeniedDials != 1 || audit.StaleTargets != 0 {
		t.Fatalf("Audit() = %+v, want one current target", audit)
	}
	if audit.Bytes <= 0 {
		t.Fatalf("Audit() resident bytes = %d, want a positive size", audit)
	}
}

func TestSetPolicyAndToolGrants(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	defineSandboxPolicy(t, sandbox, "egress-1", "api.example", "db.internal")
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if err := sandbox.SetPolicy("ten-1", "egress-1"); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}
	if got := sandbox.PolicyOf("ten-1"); got != "egress-1" {
		t.Fatalf("PolicyOf(ten-1) = %q, want egress-1", got)
	}
	if got := sandbox.PolicyEpoch("ten-1"); got != 2 {
		t.Fatalf("PolicyEpoch(ten-1) = %d, want 2", got)
	}
	if got := sandbox.TargetsOf("ten-1"); len(got) != 2 {
		t.Fatalf("TargetsOf(ten-1) = %+v, want the policy targets", got)
	}
	report := dialSandboxTarget(t, sandbox, "ten-1", "api.example")
	if !report.Allowed {
		t.Fatalf("Dial = %+v, want an allowed attempt", report)
	}
	grant := authorizeSandboxTool(t, sandbox, "ten-1", "tool-a", 3)
	if grant.Tool != "tool-a" || grant.ExpiresRound != 3 || grant.Revision != 4 {
		t.Fatalf("AuthorizeTool = %+v, want tool-a expiring at round 3", grant)
	}
	if got := sandbox.ToolsOf("ten-1"); len(got) != 1 || got[0] != "tool-a" {
		t.Fatalf("ToolsOf(ten-1) = %+v, want tool-a", got)
	}
	if got := sandbox.SessionsByTool("tool-a"); len(got) != 1 || got[0] != "ten-1" {
		t.Fatalf("SessionsByTool(tool-a) = %+v, want ten-1", got)
	}
	if _, err := sandbox.ExecuteTool("ten-1", "tool-a"); err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if err := sandbox.RevokeTool("ten-1", "tool-a"); err != nil {
		t.Fatalf("RevokeTool: %v", err)
	}
	if got := sandbox.ToolsOf("ten-1"); len(got) != 0 {
		t.Fatalf("ToolsOf(ten-1) after revocation = %+v, want none", got)
	}
	if _, err := sandbox.ExecuteTool("ten-1", "tool-a"); !errors.Is(err, impl.ErrToolMissing) {
		t.Fatalf("ExecuteTool after revocation = %v, want ErrToolMissing", err)
	}
	stats := sandbox.Stats()
	if stats.Authorizations != 1 || stats.Revocations != 1 || stats.Tools != 0 {
		t.Fatalf("Stats() = %+v, want one authorization and one revocation", stats)
	}
	if got := sandbox.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	if got := sandbox.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6", got)
	}
}

func TestAdvanceRoundExpiresTools(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	authorizeSandboxTool(t, sandbox, "ten-1", "tool-a", 3)
	authorizeSandboxTool(t, sandbox, "ten-1", "tool-b", 5)
	first, err := sandbox.AdvanceRound(3)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if first.Previous != 0 || first.Current != 3 || first.Expired != 1 {
		t.Fatalf("AdvanceRound = %+v, want tool-a expired at round 3", first)
	}
	if _, err := sandbox.ExecuteTool("ten-1", "tool-a"); !errors.Is(err, impl.ErrToolExpired) {
		t.Fatalf("ExecuteTool(tool-a) = %v, want ErrToolExpired", err)
	}
	if _, err := sandbox.ExecuteTool("ten-1", "tool-b"); err != nil {
		t.Fatalf("ExecuteTool(tool-b): %v", err)
	}
	second, err := sandbox.AdvanceRound(2)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if second.Previous != 3 || second.Current != 5 || second.Expired != 1 {
		t.Fatalf("AdvanceRound = %+v, want tool-b expired at round 5", second)
	}
	if _, err := sandbox.ExecuteTool("ten-1", "tool-b"); !errors.Is(err, impl.ErrToolExpired) {
		t.Fatalf("ExecuteTool(tool-b) = %v, want ErrToolExpired", err)
	}
	if got := sandbox.ToolsOf("ten-1"); len(got) != 0 {
		t.Fatalf("ToolsOf(ten-1) = %+v, want none", got)
	}
	if _, err := sandbox.AdvanceRound(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound by zero = %v, want ErrInvalidArgument", err)
	}
	if got := sandbox.Round(); got != 5 {
		t.Fatalf("Round() = %d, want 5", got)
	}
	if got := sandbox.Stats().Expired; got != 2 {
		t.Fatalf("Stats().Expired = %d, want 2", got)
	}
	if got := sandbox.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	if got := sandbox.Generation(); got != 6 {
		t.Fatalf("Generation() = %d, want 6", got)
	}
}

func TestRejectInvalidPoliciesAndSessions(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	policyCases := []struct {
		name    string
		policy  string
		targets []string
		want    error
	}{
		{"empty policy", "", []string{"api.example"}, impl.ErrInvalidArgument},
		{"empty targets", "egress-1", nil, impl.ErrInvalidArgument},
		{"too many targets", "egress-1", []string{"a.example", "b.example", "c.example", "d.example", "e.example"}, impl.ErrEgressLimit},
		{"duplicate targets", "egress-1", []string{"api.example", "api.example"}, impl.ErrInvalidArgument},
		{"scheme target", "egress-1", []string{"http://api.example"}, impl.ErrInvalidArgument},
		{"double dot target", "egress-1", []string{"a..b"}, impl.ErrInvalidArgument},
		{"path target", "egress-1", []string{"a/b"}, impl.ErrInvalidArgument},
	}
	for _, testCase := range policyCases {
		if _, err := sandbox.DefinePolicy(testCase.policy, testCase.targets); !errors.Is(err, testCase.want) {
			t.Fatalf("DefinePolicy(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	sessionCases := []struct {
		name    string
		session string
		toolset string
	}{
		{"empty session", "", "tools-a"},
		{"empty toolset", "ten-1", ""},
	}
	for _, testCase := range sessionCases {
		if _, err := sandbox.OpenSession(testCase.session, testCase.toolset); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("OpenSession(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	defineSandboxPolicy(t, sandbox, "egress-1", "api.example")
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if _, err := sandbox.DefinePolicy("egress-1", []string{"api.example"}); !errors.Is(err, impl.ErrPolicyExists) {
		t.Fatalf("duplicate DefinePolicy = %v, want ErrPolicyExists", err)
	}
	if _, err := sandbox.OpenSession("ten-1", "tools-b"); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate OpenSession = %v, want ErrSessionExists", err)
	}
	if got := sandbox.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected calls = %d, want 2", got)
	}
	if got := sandbox.Generation(); got != 3 {
		t.Fatalf("Generation() after rejected calls = %d, want 3", got)
	}
	if got := sandbox.Stats().Rejected; got != int64(len(policyCases)+len(sessionCases)+2) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(policyCases)+len(sessionCases)+2)
	}
}

func TestRejectInvalidTargetsAndTools(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if err := sandbox.AllowEgress("ten-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AllowEgress with an empty target = %v, want ErrInvalidArgument", err)
	}
	if err := sandbox.AllowEgress("missing", "api.example"); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("AllowEgress for an unknown session = %v, want ErrSessionUnknown", err)
	}
	allowSandboxTarget(t, sandbox, "ten-1", "api.example")
	if err := sandbox.AllowEgress("ten-1", "api.example"); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate AllowEgress = %v, want ErrTargetExists", err)
	}
	if err := sandbox.RemoveEgress("ten-1", "db.internal"); !errors.Is(err, impl.ErrTargetMissing) {
		t.Fatalf("RemoveEgress for an unrecorded target = %v, want ErrTargetMissing", err)
	}
	if _, err := sandbox.AuthorizeTool("ten-1", "", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AuthorizeTool with an empty tool = %v, want ErrInvalidArgument", err)
	}
	if _, err := sandbox.AuthorizeTool("ten-1", "tool-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AuthorizeTool with zero rounds = %v, want ErrInvalidArgument", err)
	}
	if _, err := sandbox.AuthorizeTool("ten-1", "tool-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AuthorizeTool with negative rounds = %v, want ErrInvalidArgument", err)
	}
	if _, err := sandbox.AuthorizeTool("missing", "tool-a", 2); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("AuthorizeTool for an unknown session = %v, want ErrSessionUnknown", err)
	}
	authorizeSandboxTool(t, sandbox, "ten-1", "tool-a", 2)
	if _, err := sandbox.AuthorizeTool("ten-1", "tool-a", 2); !errors.Is(err, impl.ErrToolExists) {
		t.Fatalf("duplicate AuthorizeTool = %v, want ErrToolExists", err)
	}
	if _, err := sandbox.ExecuteTool("ten-1", "tool-b"); !errors.Is(err, impl.ErrToolMissing) {
		t.Fatalf("ExecuteTool for an unknown tool = %v, want ErrToolMissing", err)
	}
	if _, err := sandbox.ExecuteTool("missing", "tool-a"); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("ExecuteTool for an unknown session = %v, want ErrSessionUnknown", err)
	}
	if err := sandbox.RevokeTool("ten-1", "tool-b"); !errors.Is(err, impl.ErrToolMissing) {
		t.Fatalf("RevokeTool for an unknown tool = %v, want ErrToolMissing", err)
	}
	if got := sandbox.Revision(); got != 3 {
		t.Fatalf("Revision() after rejected calls = %d, want 3", got)
	}
	if got := sandbox.Generation(); got != 4 {
		t.Fatalf("Generation() after rejected calls = %d, want 4", got)
	}
	if got := sandbox.Stats().Rejected; got != 12 {
		t.Fatalf("Stats().Rejected = %d, want 12", got)
	}
}

func TestSessionStateRejectsUnknownOperations(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if err := sandbox.SetPolicy("ten-1", "missing"); !errors.Is(err, impl.ErrPolicyUnknown) {
		t.Fatalf("SetPolicy with an unknown policy = %v, want ErrPolicyUnknown", err)
	}
	defineSandboxPolicy(t, sandbox, "egress-1", "api.example")
	cases := []struct {
		name string
		call func() error
	}{
		{"set policy missing session", func() error { return sandbox.SetPolicy("missing", "egress-1") }},
		{"allow missing session", func() error { return sandbox.AllowEgress("missing", "api.example") }},
		{"remove missing session", func() error { return sandbox.RemoveEgress("missing", "api.example") }},
		{"dial missing session", func() error { _, err := sandbox.Dial("missing", "api.example"); return err }},
		{"execute missing session", func() error { _, err := sandbox.ExecuteTool("missing", "tool-a"); return err }},
		{"close missing session", func() error { return sandbox.CloseSession("missing") }},
		{"revoke missing session", func() error { return sandbox.RevokeTool("missing", "tool-a") }},
	}
	for _, testCase := range cases {
		if err := testCase.call(); !errors.Is(err, impl.ErrSessionUnknown) {
			t.Fatalf("%s = %v, want ErrSessionUnknown", testCase.name, err)
		}
	}
	if got := sandbox.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected calls = %d, want 2", got)
	}
	if got := sandbox.Generation(); got != 3 {
		t.Fatalf("Generation() after rejected calls = %d, want 3", got)
	}
	if got := sandbox.Stats().Rejected; got != int64(len(cases)+1) {
		t.Fatalf("Stats().Rejected = %d, want %d", got, len(cases)+1)
	}
}

func TestSessionAndTargetCapacity(t *testing.T) {
	cfg := testSandboxConfig()
	cfg.MaxSessions = 2
	cfg.MaxTargets = 2
	cfg.EgressRules = 2
	sandbox := newTestSandbox(t, cfg)
	defineSandboxPolicy(t, sandbox, "egress-2", "api.example", "db.internal")
	if _, err := sandbox.DefinePolicy("egress-3", []string{"a.example", "b.example", "c.example"}); !errors.Is(err, impl.ErrEgressLimit) {
		t.Fatalf("DefinePolicy beyond the rule capacity = %v, want ErrEgressLimit", err)
	}
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	openSandboxSession(t, sandbox, "ten-2", "tools-b")
	if _, err := sandbox.OpenSession("ten-3", "tools-c"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("OpenSession beyond the session capacity = %v, want ErrSessionLimit", err)
	}
	allowSandboxTarget(t, sandbox, "ten-1", "a.example")
	allowSandboxTarget(t, sandbox, "ten-1", "b.example")
	if err := sandbox.AllowEgress("ten-1", "c.example"); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("AllowEgress beyond the target capacity = %v, want ErrTargetLimit", err)
	}
	if err := sandbox.AllowEgress("ten-1", "a.example"); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("duplicate AllowEgress = %v, want ErrTargetExists", err)
	}
	if err := sandbox.RemoveEgress("ten-1", "a.example"); err != nil {
		t.Fatalf("RemoveEgress: %v", err)
	}
	allowSandboxTarget(t, sandbox, "ten-1", "c.example")
	tight := cfg
	tight.MaxSessions = 1
	if err := sandbox.Configure(tight); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Configure below the session count = %v, want ErrSessionLimit", err)
	}
	tight = cfg
	tight.MaxTargets = 1
	if err := sandbox.Configure(tight); !errors.Is(err, impl.ErrTargetLimit) {
		t.Fatalf("Configure below the session target count = %v, want ErrTargetLimit", err)
	}
	tight = cfg
	tight.EgressRules = 1
	if err := sandbox.Configure(tight); !errors.Is(err, impl.ErrEgressLimit) {
		t.Fatalf("Configure below the policy target count = %v, want ErrEgressLimit", err)
	}
	wider := cfg
	wider.MaxSessions = 3
	if err := sandbox.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	stats := sandbox.Stats()
	if stats.Rejected != 7 || stats.Opened != 2 || stats.Targets != 2 {
		t.Fatalf("Stats() = %+v, want seven rejections and two targets", stats)
	}
	if got := sandbox.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8", got)
	}
	if got := sandbox.Generation(); got != 9 {
		t.Fatalf("Generation() = %d, want 9", got)
	}
}

func TestExpireToolsStaysWithinBudget(t *testing.T) {
	cfg := testSandboxConfig()
	cfg.ExpireBudget = 2
	sandbox := newTestSandbox(t, cfg)
	for i := 0; i < 4; i++ {
		sessionID := fmt.Sprintf("ten-%d", i)
		openSandboxSession(t, sandbox, sessionID, "tools-a")
		authorizeSandboxTool(t, sandbox, sessionID, "tool-a", 1)
	}
	advance, err := sandbox.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if advance.Previous != 0 || advance.Current != 1 || advance.Expired != 2 {
		t.Fatalf("AdvanceRound = %+v, want two of four grants expired", advance)
	}
	if got := sandbox.ToolCount(); got != 2 {
		t.Fatalf("ToolCount() after the bounded step = %d, want 2", got)
	}
	first, err := sandbox.ExpireTools()
	if err != nil {
		t.Fatalf("ExpireTools: %v", err)
	}
	if first.Examined != 2 || first.Expired != 2 || first.Kept != 0 || first.BudgetLeft != 0 {
		t.Fatalf("ExpireTools = %+v, want the remaining two expired", first)
	}
	if first.Round != 1 || first.Generation != 11 {
		t.Fatalf("ExpireTools = %+v, want round 1 at generation 11", first)
	}
	if got := sandbox.ToolCount(); got != 0 {
		t.Fatalf("ToolCount() after expiry = %d, want 0", got)
	}
	empty, err := sandbox.ExpireTools()
	if err != nil {
		t.Fatalf("empty ExpireTools: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != cfg.ExpireBudget || empty.Generation != 11 {
		t.Fatalf("empty ExpireTools = %+v, want no change at generation 11", empty)
	}
	if got := sandbox.Stats().Expired; got != 4 {
		t.Fatalf("Stats().Expired = %d, want 4", got)
	}
	if got := sandbox.Revision(); got != 10 {
		t.Fatalf("Revision() = %d, want 10", got)
	}
	if _, err := sandbox.ExecuteTool("ten-0", "tool-a"); !errors.Is(err, impl.ErrToolMissing) {
		t.Fatalf("ExecuteTool after expiry = %v, want ErrToolMissing", err)
	}
}

func TestSnapshotRoundTripKeepsEgress(t *testing.T) {
	cfg := testSandboxConfig()
	sandbox := newTestSandbox(t, cfg)
	defineSandboxPolicy(t, sandbox, "egress-1", "api.example")
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if err := sandbox.SetPolicy("ten-1", "egress-1"); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}
	authorizeSandboxTool(t, sandbox, "ten-1", "tool-a", 4)
	data, err := sandbox.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSandbox(impl.SandboxConfig{MaxSessions: 1, EgressRules: 1, MaxTargets: 1, ExpireBudget: 1})
	defineSandboxPolicy(t, fresh, "egress-1", "api.example")
	openSandboxSession(t, fresh, "ten-1", "tools-a")
	if err := fresh.SetPolicy("ten-1", "egress-1"); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	if got := fresh.Round(); got != 0 {
		t.Fatalf("Round() after restore = %d, want 0", got)
	}
	if got := fresh.TargetsOf("ten-1"); len(got) != 1 || got[0] != "api.example" {
		t.Fatalf("TargetsOf(ten-1) after restore = %+v, want api.example", got)
	}
	if got := fresh.ToolsOf("ten-1"); len(got) != 1 || got[0] != "tool-a" {
		t.Fatalf("ToolsOf(ten-1) after restore = %+v, want tool-a", got)
	}
	if got := fresh.PolicyOf("ten-1"); got != "egress-1" {
		t.Fatalf("PolicyOf(ten-1) after restore = %q, want egress-1", got)
	}
	if got := fresh.PolicyEpoch("ten-1"); got != 2 {
		t.Fatalf("PolicyEpoch(ten-1) after restore = %d, want 2", got)
	}
	report := dialSandboxTarget(t, fresh, "ten-1", "api.example")
	if !report.Allowed {
		t.Fatalf("Dial after restore = %+v, want an allowed attempt", report)
	}
	if _, err := fresh.ExecuteTool("ten-1", "tool-a"); err != nil {
		t.Fatalf("ExecuteTool after restore: %v", err)
	}
	allowSandboxTarget(t, fresh, "ten-1", "db.internal")
	stats := fresh.Stats()
	if stats.Sessions != 1 || stats.Targets != 2 || stats.Tools != 1 || stats.AllowedDials != 1 {
		t.Fatalf("Stats() after restore = %+v, want two targets and one allowed dial", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	sandbox := newTestSandbox(t, testSandboxConfig())
	defineSandboxPolicy(t, sandbox, "egress-1", "api.example")
	openSandboxSession(t, sandbox, "ten-1", "tools-a")
	if err := sandbox.SetPolicy("ten-1", "egress-1"); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}
	authorizeSandboxTool(t, sandbox, "ten-1", "tool-a", 4)
	good, err := sandbox.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-sandbox-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := sandbox.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := sandbox.TargetsOf("ten-1"); len(got) != 1 || got[0] != "api.example" {
			t.Fatalf("TargetsOf after payload %d = %+v, want api.example", i, got)
		}
		if got := sandbox.ToolsOf("ten-1"); len(got) != 1 || got[0] != "tool-a" {
			t.Fatalf("ToolsOf after payload %d = %+v, want tool-a", i, got)
		}
		if got := sandbox.Generation(); got != 5 {
			t.Fatalf("Generation() after payload %d = %d, want 5", i, got)
		}
		if got := sandbox.Revision(); got != 4 {
			t.Fatalf("Revision() after payload %d = %d, want 4", i, got)
		}
		if _, err := sandbox.ExecuteTool("ten-1", "tool-a"); err != nil {
			t.Fatalf("ExecuteTool after payload %d: %v", i, err)
		}
	}
	if err := sandbox.Restore(good); err != nil {
		t.Fatalf("Restore of a complete payload: %v", err)
	}
	allowSandboxTarget(t, sandbox, "ten-1", "db.internal")
	if got := sandbox.TargetsOf("ten-1"); len(got) != 2 {
		t.Fatalf("TargetsOf after a complete restore = %+v, want two targets", got)
	}
}

func TestParallelSessionsStayIndependent(t *testing.T) {
	cfg := testSandboxConfig()
	cfg.MaxSessions = 16
	cfg.EgressRules = 4
	cfg.MaxTargets = 8
	sandbox := newTestSandbox(t, cfg)
	defineSandboxPolicy(t, sandbox, "egress-open", "api.example")
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			sessionID := fmt.Sprintf("ten-%02d", n)
			if _, err := sandbox.OpenSession(sessionID, "tools-a"); err != nil {
				failures <- fmt.Errorf("OpenSession(%s): %w", sessionID, err)
				return
			}
			if err := sandbox.SetPolicy(sessionID, "egress-open"); err != nil {
				failures <- fmt.Errorf("SetPolicy(%s): %w", sessionID, err)
				return
			}
			if err := sandbox.AllowEgress(sessionID, "db.internal"); err != nil {
				failures <- fmt.Errorf("AllowEgress(%s): %w", sessionID, err)
				return
			}
			if _, err := sandbox.AuthorizeTool(sessionID, "tool-a", 4); err != nil {
				failures <- fmt.Errorf("AuthorizeTool(%s): %w", sessionID, err)
				return
			}
			for _, target := range []string{"api.example", "db.internal"} {
				if _, err := sandbox.Dial(sessionID, target); err != nil {
					failures <- fmt.Errorf("Dial(%s, %s): %w", sessionID, target, err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel session: %v", err)
	}
	if got := sandbox.SessionCount(); got != 6 {
		t.Fatalf("SessionCount() = %d, want 6", got)
	}
	if got := sandbox.TargetCount(); got != 12 {
		t.Fatalf("TargetCount() = %d, want 12", got)
	}
	if got := sandbox.ToolCount(); got != 6 {
		t.Fatalf("ToolCount() = %d, want 6", got)
	}
	if got := sandbox.SessionsByTool("tool-a"); len(got) != 6 {
		t.Fatalf("SessionsByTool(tool-a) = %+v, want six sessions", got)
	}
	for i := 0; i < 6; i++ {
		sessionID := fmt.Sprintf("ten-%02d", i)
		targets := sandbox.TargetsOf(sessionID)
		if len(targets) != 2 || targets[0] != "api.example" || targets[1] != "db.internal" {
			t.Fatalf("TargetsOf(%s) = %+v, want both targets", sessionID, targets)
		}
		if got := sandbox.ToolsOf(sessionID); len(got) != 1 || got[0] != "tool-a" {
			t.Fatalf("ToolsOf(%s) = %+v, want tool-a", sessionID, got)
		}
	}
	if got := sandbox.Revision(); got != 25 {
		t.Fatalf("Revision() = %d, want 25", got)
	}
	if got := sandbox.Generation(); got != 26 {
		t.Fatalf("Generation() = %d, want 26", got)
	}
	stats := sandbox.Stats()
	if stats.Opened != 6 || stats.Authorizations != 6 || stats.AllowedDials != 12 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six sessions and twelve allowed dials", stats)
	}
}
