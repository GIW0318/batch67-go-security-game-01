package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-tacacs-command-authorization"
)

func testCommandConfig() impl.CommandConfig {
	return impl.CommandConfig{
		MaxRules:       8,
		MaxSessions:    8,
		MaxComparisons: 4,
	}
}

func registerTestCommandRule(t *testing.T, s *impl.CommandAuthorizationService, id, device, command string, minPrivilege int, effect string) impl.CommandRule {
	t.Helper()
	rule, err := s.RegisterRule(id, device, command, minPrivilege, effect)
	if err != nil {
		t.Fatalf("RegisterRule(%q) failed: %v", id, err)
	}
	return rule
}

func openTestAdminSession(t *testing.T, s *impl.CommandAuthorizationService, id, admin, device string, privilege int) impl.AdminSession {
	t.Helper()
	session, err := s.OpenSession(id, admin, device, privilege)
	if err != nil {
		t.Fatalf("OpenSession(%q) failed: %v", id, err)
	}
	return session
}

func issueTestCommandTicket(t *testing.T, s *impl.CommandAuthorizationService, sessionID, command string) impl.CommandTicket {
	t.Helper()
	ticket, err := s.IssueTicket(sessionID, command)
	if err != nil {
		t.Fatalf("IssueTicket(%q, %q) failed: %v", sessionID, command, err)
	}
	return ticket
}

func TestRegisterRuleRecordsEffect(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	rule := registerTestCommandRule(t, s, "rule-1", "router-1", "show version", 1, impl.EffectAllow)
	if rule.ID != "rule-1" || rule.Device != "router-1" || rule.Command != "show version" || rule.MinPrivilege != 1 || rule.Effect != impl.EffectAllow {
		t.Fatalf("rule = %+v, want an allow rule for show version", rule)
	}
	stored, ok := s.RuleView("rule-1")
	if !ok || stored.Effect != impl.EffectAllow {
		t.Fatalf("RuleView = %+v/%v, want the registered rule", stored, ok)
	}
	if !s.HasRule("router-1", "show version") {
		t.Fatalf("HasRule(router-1, show version) = false, want true")
	}
	if stats := s.Stats(); stats.Rules != 1 {
		t.Fatalf("stats = %+v, want one rule", stats)
	}
}

func TestConfigureReplacesCommandLimits(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	cfg := impl.CommandConfig{
		MaxRules:       16,
		MaxSessions:    16,
		MaxComparisons: 8,
	}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		registerTestCommandRule(t, s, fmt.Sprintf("rule-%02d", i), "router-1", fmt.Sprintf("command-%02d", i), 1, impl.EffectAllow)
	}
	if stats := s.Stats(); stats.Rules != 5 {
		t.Fatalf("stats = %+v, want five rules under the new limits", stats)
	}
}

func TestOpenSessionRecordsPrivilege(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	session := openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	if session.ID != "sess-1" || session.Admin != "netops" || session.Device != "router-1" || session.Privilege != 5 || session.State != impl.SessionActive {
		t.Fatalf("session = %+v, want an active privilege-five session", session)
	}
	stored, ok := s.SessionView("sess-1")
	if !ok || stored.Privilege != 5 {
		t.Fatalf("SessionView = %+v/%v, want the active session", stored, ok)
	}
	if stats := s.Stats(); stats.Sessions != 1 || stats.ActiveSessions != 1 {
		t.Fatalf("stats = %+v, want one active session", stats)
	}
}

func TestAuthorizeAllowsPermittedCommand(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	registerTestCommandRule(t, s, "rule-1", "router-1", "show version", 1, impl.EffectAllow)
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	ticket := issueTestCommandTicket(t, s, "sess-1", "show version")
	authorization, err := s.Authorize(ticket.ID)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if authorization.SessionID != "sess-1" || authorization.Command != "show version" || authorization.Effect != impl.EffectAllow {
		t.Fatalf("authorization = %+v, want an allowed show version", authorization)
	}
	if ticket, ok := s.TicketView(ticket.ID); !ok || ticket.State != impl.TicketConsumed {
		t.Fatalf("TicketView = %+v/%v, want the consumed ticket", ticket, ok)
	}
	if stats := s.Stats(); stats.Allowed != 1 || stats.Consumed != 1 {
		t.Fatalf("stats = %+v, want one allowed command and one consumed ticket", stats)
	}
}

func TestAuthorizeDeniesExplicitDenyRule(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	registerTestCommandRule(t, s, "rule-1", "router-1", "reload", 1, impl.EffectDeny)
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 15)
	ticket := issueTestCommandTicket(t, s, "sess-1", "reload")
	authorization, err := s.Authorize(ticket.ID)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if authorization.Effect != impl.EffectDeny {
		t.Fatalf("authorization = %+v, want deny", authorization)
	}
	if stats := s.Stats(); stats.Denied != 1 || stats.Allowed != 0 {
		t.Fatalf("stats = %+v, want one denied command", stats)
	}
}

func TestAuthorizeDefaultsToDenyWithoutRule(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 15)
	ticket := issueTestCommandTicket(t, s, "sess-1", "erase startup-config")
	authorization, err := s.Authorize(ticket.ID)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if authorization.Effect != impl.EffectDeny {
		t.Fatalf("authorization = %+v, want deny by default", authorization)
	}
}

func TestCloseSessionClosesSession(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	if err := s.CloseSession("sess-1"); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	stored, ok := s.SessionView("sess-1")
	if !ok || stored.State != impl.SessionClosed {
		t.Fatalf("SessionView = %+v/%v, want the closed state", stored, ok)
	}
	if active := s.ActiveSessionCount(); active != 0 {
		t.Fatalf("active sessions = %d, want 0", active)
	}
}

func TestAuthorizeRejectsConsumedTicket(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	registerTestCommandRule(t, s, "rule-1", "router-1", "show version", 1, impl.EffectAllow)
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	ticket := issueTestCommandTicket(t, s, "sess-1", "show version")
	if _, err := s.Authorize(ticket.ID); err != nil {
		t.Fatalf("first authorization failed: %v", err)
	}
	if _, err := s.Authorize(ticket.ID); !errors.Is(err, impl.ErrTicketConsumed) {
		t.Fatalf("second authorization error = %v, want ErrTicketConsumed", err)
	}
	if stats := s.Stats(); stats.Allowed != 1 || stats.Consumed != 1 {
		t.Fatalf("stats = %+v, want one allowed command", stats)
	}
}

func TestAuthorizeRejectsLowPrivilege(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	registerTestCommandRule(t, s, "rule-1", "router-1", "configure terminal", 10, impl.EffectAllow)
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 1)
	ticket := issueTestCommandTicket(t, s, "sess-1", "configure terminal")
	if _, err := s.Authorize(ticket.ID); !errors.Is(err, impl.ErrPrivilegeTooLow) {
		t.Fatalf("low privilege error = %v, want ErrPrivilegeTooLow", err)
	}
	if stats := s.Stats(); stats.Allowed != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no allowed command and one rejection", stats)
	}
}

func TestIssueTicketRejectsClosedSession(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	if err := s.CloseSession("sess-1"); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	if _, err := s.IssueTicket("sess-1", "show version"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("ticket for closed session error = %v, want ErrSessionClosed", err)
	}
	if stats := s.Stats(); stats.Tickets != 0 {
		t.Fatalf("stats = %+v, want no ticket", stats)
	}
}

func TestOpenSessionRejectsDuplicate(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	if _, err := s.OpenSession("sess-1", "other", "router-2", 1); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate session error = %v, want ErrSessionExists", err)
	}
	if stats := s.Stats(); stats.Sessions != 1 {
		t.Fatalf("stats = %+v, want one session", stats)
	}
}

func TestRegisterRuleEnforcesCap(t *testing.T) {
	cfg := testCommandConfig()
	cfg.MaxRules = 2
	s := impl.NewCommandAuthorizationService(cfg)
	registerTestCommandRule(t, s, "rule-1", "router-1", "show version", 1, impl.EffectAllow)
	registerTestCommandRule(t, s, "rule-2", "router-1", "show interfaces", 1, impl.EffectAllow)
	if _, err := s.RegisterRule("rule-3", "router-1", "reload", 1, impl.EffectDeny); !errors.Is(err, impl.ErrRuleCap) {
		t.Fatalf("rule over capacity error = %v, want ErrRuleCap", err)
	}
	if stats := s.Stats(); stats.Rules != 2 {
		t.Fatalf("stats = %+v, want two rules", stats)
	}
}

func TestAuthorizeHonorsComparisonBudget(t *testing.T) {
	cfg := testCommandConfig()
	cfg.MaxRules = 32
	cfg.MaxComparisons = 4
	s := impl.NewCommandAuthorizationService(cfg)
	for i := 0; i < 32; i++ {
		registerTestCommandRule(t, s, fmt.Sprintf("rule-%02d", i), "router-1", fmt.Sprintf("command-%02d", i), 1, impl.EffectAllow)
	}
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	ticket := issueTestCommandTicket(t, s, "sess-1", "command-31")
	if _, err := s.Authorize(ticket.ID); err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	stats := s.Stats()
	if stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresTickets(t *testing.T) {
	s := impl.NewCommandAuthorizationService(testCommandConfig())
	registerTestCommandRule(t, s, "rule-1", "router-1", "show version", 1, impl.EffectAllow)
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	ticket := issueTestCommandTicket(t, s, "sess-1", "show version")
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCommandAuthorizationService(testCommandConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if stored, ok := restored.TicketView(ticket.ID); !ok || stored.State != impl.TicketIssued {
		t.Fatalf("restored ticket = %+v/%v, want issued", stored, ok)
	}
	authorization, err := restored.Authorize(ticket.ID)
	if err != nil || authorization.Effect != impl.EffectAllow {
		t.Fatalf("authorization after restore = %+v/%v, want allow", authorization, err)
	}
	if _, err := restored.Authorize(ticket.ID); !errors.Is(err, impl.ErrTicketConsumed) {
		t.Fatalf("replay after restore error = %v, want ErrTicketConsumed", err)
	}
}

func TestConcurrentAuthorizesOnDistinctTickets(t *testing.T) {
	cfg := testCommandConfig()
	cfg.MaxSessions = 16
	s := impl.NewCommandAuthorizationService(cfg)
	registerTestCommandRule(t, s, "rule-1", "router-1", "show version", 1, impl.EffectAllow)
	openTestAdminSession(t, s, "sess-1", "netops", "router-1", 5)
	const workers = 8
	tickets := make([]string, workers)
	for i := 0; i < workers; i++ {
		ticket := issueTestCommandTicket(t, s, "sess-1", "show version")
		tickets[i] = ticket.ID
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Authorize(tickets[i])
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("authorization %d failed: %v", i, err)
		}
	}
	if stats := s.Stats(); stats.Allowed != workers || stats.Consumed != workers {
		t.Fatalf("stats = %+v, want %d allowed commands", stats, workers)
	}
}
