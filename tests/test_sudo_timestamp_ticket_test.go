package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-sudo-timestamp-ticket"
)

func testTicketConfig() impl.TicketConfig {
	return impl.TicketConfig{
		TicketTTL:   8,
		MaxTickets:  12,
		PerUserCap:  4,
		SweepBudget: 2,
	}
}

func newTicketStore(t *testing.T, cfg impl.TicketConfig) *impl.TicketStore {
	t.Helper()
	return impl.NewTicketStore(cfg)
}

func setTicketGroups(t *testing.T, store *impl.TicketStore, userID string, groups []string) impl.UserRecord {
	t.Helper()
	user, err := store.SetGroups(userID, groups)
	if err != nil {
		t.Fatalf("SetGroups(%s, %+v): %v", userID, groups, err)
	}
	return user
}

func loginTerminal(t *testing.T, store *impl.TicketStore, userID, terminal string) impl.SessionRecord {
	t.Helper()
	session, err := store.Login(userID, terminal)
	if err != nil {
		t.Fatalf("Login(%s, %s): %v", userID, terminal, err)
	}
	return session
}

func issueTicket(t *testing.T, store *impl.TicketStore, userID, sessionID string) impl.TicketReceipt {
	t.Helper()
	receipt, err := store.Issue(userID, sessionID)
	if err != nil {
		t.Fatalf("Issue(%s, %s): %v", userID, sessionID, err)
	}
	return receipt
}

func checkTicket(t *testing.T, store *impl.TicketStore, userID, terminal, ticketID, group string) impl.TicketVerdict {
	t.Helper()
	verdict, err := store.Check(userID, terminal, ticketID, group)
	if err != nil {
		t.Fatalf("Check(%s, %s, %s, %s): %v", userID, terminal, ticketID, group, err)
	}
	return verdict
}

func TestNewTicketStoreStartsEmpty(t *testing.T) {
	cfg := testTicketConfig()
	store := newTicketStore(t, cfg)
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh store", got)
	}
	if got := store.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh store", got)
	}
	if got := store.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no live tickets", got)
	}
	if got := store.SessionCount(); got != 0 {
		t.Fatalf("SessionCount() = %d, want no live sessions", got)
	}
	if got := store.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want empty tables", got)
	}
	if _, ok := store.User("alice"); ok {
		t.Fatal("User reported a user that was never registered")
	}
	if got := store.Users(); len(got) != 0 {
		t.Fatalf("Users() = %+v, want no users", got)
	}
	if _, ok := store.Ticket("ticket-1"); ok {
		t.Fatal("Ticket reported a ticket that was never issued")
	}
	if got := store.Tickets("alice"); len(got) != 0 {
		t.Fatalf("Tickets(alice) = %+v, want no tickets", got)
	}
	if _, ok := store.Session("session-1"); ok {
		t.Fatal("Session reported a session that was never opened")
	}
	if got := store.Sessions("alice"); len(got) != 0 {
		t.Fatalf("Sessions(alice) = %+v, want no sessions", got)
	}
	if got := store.Groups("alice"); len(got) != 0 {
		t.Fatalf("Groups(alice) = %+v, want no groups", got)
	}
	stats := store.Stats()
	if stats.Users != 0 || stats.Sessions != 0 || stats.Tickets != 0 || stats.Issues != 0 || stats.Round != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty store at generation 1 and round 0", stats)
	}
	user := setTicketGroups(t, store, "alice", []string{"ops"})
	if user.UserID != "alice" || user.Generation != 1 || len(user.Groups) != 1 || user.Groups[0] != "ops" {
		t.Fatalf("SetGroups = %+v, want alice holding ops", user)
	}
	if got := store.Groups("alice"); len(got) != 1 || got[0] != "ops" {
		t.Fatalf("Groups(alice) = %+v, want ops", got)
	}
	if got := store.Users(); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Users() = %+v, want alice", got)
	}
	session := loginTerminal(t, store, "alice", "pts-3")
	if session.UserID != "alice" || session.Terminal != "pts-3" || session.State != impl.SessionActive || session.SessionID == "" {
		t.Fatalf("Login = %+v, want a live session on pts-3", session)
	}
	if got := store.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want 1", got)
	}
	if got := store.Sessions("alice"); len(got) != 1 || got[0] != session.SessionID {
		t.Fatalf("Sessions(alice) = %+v, want the new session", got)
	}
	stored, ok := store.Session(session.SessionID)
	if !ok || stored.State != impl.SessionActive || stored.Terminal != "pts-3" {
		t.Fatalf("Session(%s) = %+v/%v, want the live session", session.SessionID, stored, ok)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	tight := impl.TicketConfig{TicketTTL: 4, MaxTickets: 4, PerUserCap: 2, SweepBudget: 1}
	if err := store.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := store.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	first := issueTicket(t, store, "alice", session.SessionID)
	issueTicket(t, store, "alice", session.SessionID)
	if _, err := store.Issue("alice", session.SessionID); !errors.Is(err, impl.ErrTicketLimit) {
		t.Fatalf("Issue beyond the per-user limit = %v, want ErrTicketLimit", err)
	}
	if got := store.TicketCount(); got != 2 {
		t.Fatalf("TicketCount() = %d, want the two accepted tickets", got)
	}
	verdict := checkTicket(t, store, "alice", "pts-3", first.TicketID, "ops")
	if !verdict.Accepted || verdict.Reason != impl.TicketAccepted {
		t.Fatalf("Check = %+v, want an acceptance", verdict)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testTicketConfig()
	store := newTicketStore(t, cfg)
	cases := []struct {
		name string
		cfg  impl.TicketConfig
	}{
		{"zero lifetime", impl.TicketConfig{TicketTTL: 0, MaxTickets: 2, PerUserCap: 2, SweepBudget: 2}},
		{"negative tickets", impl.TicketConfig{TicketTTL: 2, MaxTickets: -1, PerUserCap: 2, SweepBudget: 2}},
		{"zero per user", impl.TicketConfig{TicketTTL: 2, MaxTickets: 2, PerUserCap: 0, SweepBudget: 2}},
		{"negative sweep budget", impl.TicketConfig{TicketTTL: 2, MaxTickets: 2, PerUserCap: 2, SweepBudget: -2}},
	}
	for _, testCase := range cases {
		if err := store.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := store.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	issueTicket(t, store, "alice", session.SessionID)
	issueTicket(t, store, "alice", session.SessionID)
	shrunk := cfg
	shrunk.PerUserCap = 1
	if err := store.Configure(shrunk); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the live per-user count = %v, want ErrInvalidArgument", err)
	}
	if got := store.Config(); got != cfg {
		t.Fatalf("Config() after the rejected shrink = %+v, want %+v", got, cfg)
	}
	before := store.Generation()
	wider := cfg
	wider.MaxTickets = 20
	if err := store.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := store.Generation(); got != before+1 {
		t.Fatalf("Generation() = %d, want %d after one accepted configuration", got, before+1)
	}
}

func TestLoginIssueAndCheckAccepted(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	receipt := issueTicket(t, store, "alice", session.SessionID)
	if receipt.TicketID == "" || receipt.UserID != "alice" || receipt.SessionID != session.SessionID {
		t.Fatalf("Issue = %+v, want a ticket bound to the session", receipt)
	}
	if receipt.ExpiresRound != 8 {
		t.Fatalf("Issue expiry = %d, want round 8 for a lifetime of eight", receipt.ExpiresRound)
	}
	stored, ok := store.Ticket(receipt.TicketID)
	if !ok || stored.State != impl.TicketLive || stored.IssuedRound != 0 || stored.ExpiresRound != 8 || stored.Uses != 0 {
		t.Fatalf("Ticket = %+v/%v, want a live ticket issued at round 0", stored, ok)
	}
	verdict := checkTicket(t, store, "alice", "pts-3", receipt.TicketID, "ops")
	if !verdict.Accepted || verdict.Reason != impl.TicketAccepted {
		t.Fatalf("Check = %+v, want an acceptance", verdict)
	}
	if verdict.TicketID != receipt.TicketID || verdict.UserID != "alice" || verdict.SessionID != session.SessionID || verdict.Group != "ops" || verdict.Round != 0 {
		t.Fatalf("Check = %+v, want the ticket and session reported", verdict)
	}
	stats := store.Stats()
	if stats.Users != 1 || stats.Sessions != 1 || stats.Tickets != 1 || stats.Issues != 1 || stats.Checks != 1 || stats.Accepted != 1 {
		t.Fatalf("Stats() = %+v, want one user, session, issue and acceptance", stats)
	}
	if got := store.Tickets("alice"); len(got) != 1 || got[0] != receipt.TicketID {
		t.Fatalf("Tickets(alice) = %+v, want the live ticket", got)
	}
}

func TestSeparateTerminalsKeepSeparateTickets(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	setTicketGroups(t, store, "alice", []string{"ops"})
	first := loginTerminal(t, store, "alice", "pts-3")
	second := loginTerminal(t, store, "alice", "pts-4")
	firstTicket := issueTicket(t, store, "alice", first.SessionID)
	secondTicket := issueTicket(t, store, "alice", second.SessionID)
	if got := checkTicket(t, store, "alice", "pts-3", firstTicket.TicketID, "ops"); !got.Accepted {
		t.Fatalf("Check on pts-3 = %+v, want an acceptance", got)
	}
	if got := checkTicket(t, store, "alice", "pts-4", secondTicket.TicketID, "ops"); !got.Accepted {
		t.Fatalf("Check on pts-4 = %+v, want an acceptance", got)
	}
	if got := checkTicket(t, store, "alice", "pts-3", firstTicket.TicketID, "ops"); !got.Accepted {
		t.Fatalf("repeated Check on pts-3 = %+v, want an acceptance", got)
	}
	if got := store.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() = %d, want two live sessions", got)
	}
	if got := store.TicketCount(); got != 2 {
		t.Fatalf("TicketCount() = %d, want two live tickets", got)
	}
	if stats := store.Stats(); stats.Accepted != 3 || stats.Checks != 3 || stats.CrossSession != 0 {
		t.Fatalf("Stats() = %+v, want three acceptances", stats)
	}
}

func TestRenewExtendsLiveTicket(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	receipt := issueTicket(t, store, "alice", session.SessionID)
	report, err := store.AdvanceRound(3)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if report.Round != 3 {
		t.Fatalf("AdvanceRound = %+v, want round 3", report)
	}
	renewed, err := store.Renew(receipt.TicketID)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.ExpiresRound != 11 {
		t.Fatalf("Renew expiry = %d, want round 11", renewed.ExpiresRound)
	}
	stored, ok := store.Ticket(receipt.TicketID)
	if !ok || stored.Uses != 1 || stored.ExpiresRound != 11 || stored.State != impl.TicketLive {
		t.Fatalf("Ticket after Renew = %+v/%v, want one use and expiry round 11", stored, ok)
	}
	verdict := checkTicket(t, store, "alice", "pts-3", receipt.TicketID, "ops")
	if !verdict.Accepted || verdict.Round != 3 {
		t.Fatalf("Check after Renew = %+v, want an acceptance at round 3", verdict)
	}
	if stats := store.Stats(); stats.Renewals != 1 {
		t.Fatalf("Stats().Renewals = %d, want 1", stats)
	}
}

func TestRevokeAndRevokeAllCloseTickets(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	first := issueTicket(t, store, "alice", session.SessionID)
	second := issueTicket(t, store, "alice", session.SessionID)
	if err := store.Revoke(first.TicketID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := store.Check("alice", "pts-3", first.TicketID, "ops"); !errors.Is(err, impl.ErrTicketRevoked) {
		t.Fatalf("Check of a revoked ticket = %v, want ErrTicketRevoked", err)
	}
	if err := store.Revoke(first.TicketID); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("repeated Revoke = %v, want ErrTicketUnknown", err)
	}
	retired, err := store.RevokeAll("alice")
	if err != nil {
		t.Fatalf("RevokeAll: %v", err)
	}
	if retired != 1 {
		t.Fatalf("RevokeAll retired %d tickets, want 1", retired)
	}
	if _, err := store.Check("alice", "pts-3", second.TicketID, "ops"); !errors.Is(err, impl.ErrTicketRevoked) {
		t.Fatalf("Check after RevokeAll = %v, want ErrTicketRevoked", err)
	}
	if got := store.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no live ticket", got)
	}
	stored, ok := store.Ticket(first.TicketID)
	if !ok || stored.State != impl.TicketRevoked {
		t.Fatalf("Ticket = %+v/%v, want the revoked record", stored, ok)
	}
	if stats := store.Stats(); stats.Revoked != 2 || stats.Tickets != 0 {
		t.Fatalf("Stats() = %+v, want two revocations", stats)
	}
}

func TestRejectsEmptyAndUnknown(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	if _, err := store.SetGroups("", []string{"ops"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetGroups with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.SetGroups("alice", []string{""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetGroups with an empty group = %v, want ErrInvalidArgument", err)
	}
	setTicketGroups(t, store, "alice", []string{"ops"})
	if _, err := store.Login("", "pts-3"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Login with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Login("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Login with an empty terminal = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Login("carol", "pts-3"); !errors.Is(err, impl.ErrUserUnknown) {
		t.Fatalf("Login for an unknown user = %v, want ErrUserUnknown", err)
	}
	session := loginTerminal(t, store, "alice", "pts-3")
	if _, err := store.Issue("alice", "session-x"); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("Issue for an unknown session = %v, want ErrSessionUnknown", err)
	}
	receipt := issueTicket(t, store, "alice", session.SessionID)
	if _, err := store.Check("", "pts-3", receipt.TicketID, "ops"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Check with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Check("alice", "", receipt.TicketID, "ops"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Check with an empty terminal = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Check("alice", "pts-3", "", "ops"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Check with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Check("alice", "pts-3", receipt.TicketID, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Check with an empty group = %v, want ErrInvalidArgument", err)
	}
	if _, err := store.Check("alice", "pts-3", "ticket-x", "ops"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("Check of an unknown ticket = %v, want ErrTicketUnknown", err)
	}
}

func TestSessionLifecycleClosesChecks(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	setTicketGroups(t, store, "alice", []string{"ops"})
	first := loginTerminal(t, store, "alice", "pts-3")
	if _, err := store.Login("alice", "pts-3"); !errors.Is(err, impl.ErrSessionActive) {
		t.Fatalf("second Login on the same terminal = %v, want ErrSessionActive", err)
	}
	second := loginTerminal(t, store, "alice", "pts-4")
	if second.SessionID == first.SessionID {
		t.Fatal("Login on a second terminal reused the first session identifier")
	}
	if err := store.Logout(first.SessionID); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if err := store.Logout(first.SessionID); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("repeated Logout = %v, want ErrSessionUnknown", err)
	}
	if err := store.Logout("session-x"); !errors.Is(err, impl.ErrSessionUnknown) {
		t.Fatalf("Logout of an unknown session = %v, want ErrSessionUnknown", err)
	}
	if got := store.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want the second session only", got)
	}
	third := loginTerminal(t, store, "alice", "pts-3")
	if third.SessionID == first.SessionID {
		t.Fatal("Login after Logout reused the closed session identifier")
	}
	receipt := issueTicket(t, store, "alice", third.SessionID)
	if got := checkTicket(t, store, "alice", "pts-3", receipt.TicketID, "ops"); !got.Accepted {
		t.Fatalf("Check with a ticket of the new session = %+v, want an acceptance", got)
	}
}

func TestGroupDeniedWithoutMembership(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	receipt := issueTicket(t, store, "alice", session.SessionID)
	verdict, err := store.Check("alice", "pts-3", receipt.TicketID, "dev")
	if !errors.Is(err, impl.ErrGroupDenied) {
		t.Fatalf("Check for a group the user never held = %v, want ErrGroupDenied", err)
	}
	if verdict.Accepted || verdict.Reason != impl.TicketGroupDenied {
		t.Fatalf("Check = %+v, want a denial", verdict)
	}
	if got := checkTicket(t, store, "alice", "pts-3", receipt.TicketID, "ops"); !got.Accepted {
		t.Fatalf("Check for the held group = %+v, want an acceptance", got)
	}
	if stats := store.Stats(); stats.Denied != 1 || stats.Accepted != 1 {
		t.Fatalf("Stats() = %+v, want one denial and one acceptance", stats)
	}
}

func TestPerUserTicketCapacity(t *testing.T) {
	cfg := testTicketConfig()
	cfg.PerUserCap = 2
	store := newTicketStore(t, cfg)
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	first := issueTicket(t, store, "alice", session.SessionID)
	issueTicket(t, store, "alice", session.SessionID)
	if _, err := store.Issue("alice", session.SessionID); !errors.Is(err, impl.ErrTicketLimit) {
		t.Fatalf("Issue beyond the per-user capacity = %v, want ErrTicketLimit", err)
	}
	if got := store.TicketCount(); got != 2 {
		t.Fatalf("TicketCount() = %d, want 2", got)
	}
	if err := store.Revoke(first.TicketID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	issueTicket(t, store, "alice", session.SessionID)
	if got := store.TicketCount(); got != 2 {
		t.Fatalf("TicketCount() after the replacement = %d, want 2", got)
	}
}

func TestSweepBudgetBoundsInspection(t *testing.T) {
	cfg := testTicketConfig()
	cfg.SweepBudget = 2
	store := newTicketStore(t, cfg)
	setTicketGroups(t, store, "alice", []string{"ops"})
	setTicketGroups(t, store, "bob", []string{"ops"})
	aliceSession := loginTerminal(t, store, "alice", "pts-3")
	bobSession := loginTerminal(t, store, "bob", "pts-4")
	for i := 0; i < 3; i++ {
		issueTicket(t, store, "alice", aliceSession.SessionID)
	}
	for i := 0; i < 2; i++ {
		issueTicket(t, store, "bob", bobSession.SessionID)
	}
	if got := store.TicketCount(); got != 5 {
		t.Fatalf("TicketCount() = %d, want 5", got)
	}
	if _, err := store.AdvanceRound(1); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	first, err := store.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Round != 1 || first.Examined != 2 || first.Expired != 0 || first.BudgetLeft != 0 {
		t.Fatalf("Sweep = %+v, want two inspections and no expiry", first)
	}
	second, err := store.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if second.Examined != 2 || second.Expired != 0 {
		t.Fatalf("second Sweep = %+v, want two inspections", second)
	}
	third, err := store.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if third.Examined != 1 || third.Expired != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Sweep = %+v, want the last ticket inspected", third)
	}
	if got := store.TicketCount(); got != 5 {
		t.Fatalf("TicketCount() after the sweeps = %d, want the tickets still live", got)
	}
	if stats := store.Stats(); stats.Sweeps != 3 {
		t.Fatalf("Stats().Sweeps = %d, want 3", stats)
	}
}

func TestSnapshotRoundTripKeepsTicketState(t *testing.T) {
	cfg := testTicketConfig()
	store := newTicketStore(t, cfg)
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	receipt := issueTicket(t, store, "alice", session.SessionID)
	if _, err := store.AdvanceRound(3); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	data, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTicketStore(impl.TicketConfig{TicketTTL: 1, MaxTickets: 1, PerUserCap: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got, want := fresh.Generation(), store.Generation(); got != want {
		t.Fatalf("Generation() after restore = %d, want %d", got, want)
	}
	if got := fresh.Round(); got != 3 {
		t.Fatalf("Round() after restore = %d, want 3", got)
	}
	if got := fresh.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() after restore = %d, want 1", got)
	}
	if got := fresh.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() after restore = %d, want 1", got)
	}
	if got := fresh.Groups("alice"); len(got) != 1 || got[0] != "ops" {
		t.Fatalf("Groups(alice) after restore = %+v, want ops", got)
	}
	stored, ok := fresh.Ticket(receipt.TicketID)
	if !ok || stored.State != impl.TicketLive || stored.IssuedRound != 0 || stored.ExpiresRound != 8 {
		t.Fatalf("Ticket after restore = %+v/%v, want the live ticket at round 0", stored, ok)
	}
	next := issueTicket(t, fresh, "alice", session.SessionID)
	if next.ExpiresRound != 11 {
		t.Fatalf("Issue after restore = %+v, want expiry round 11", next)
	}
	verdict := checkTicket(t, fresh, "alice", "pts-3", next.TicketID, "ops")
	if !verdict.Accepted || verdict.Round != 3 {
		t.Fatalf("Check after restore = %+v, want an acceptance at round 3", verdict)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	store := newTicketStore(t, testTicketConfig())
	setTicketGroups(t, store, "alice", []string{"ops"})
	session := loginTerminal(t, store, "alice", "pts-3")
	receipt := issueTicket(t, store, "alice", session.SessionID)
	good, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	live := store.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-ticket-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := store.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := store.TicketCount(); got != 1 {
			t.Fatalf("TicketCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := store.Round(); got != 0 {
			t.Fatalf("Round() after rejected payload %d = %d, want 0", i, got)
		}
		if got := store.Generation(); got != live {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, live)
		}
		if got := checkTicket(t, store, "alice", "pts-3", receipt.TicketID, "ops"); !got.Accepted {
			t.Fatalf("Check after rejected payload %d = %+v, want the live ticket", i, got)
		}
	}
	issueTicket(t, store, "alice", session.SessionID)
	if got := store.TicketCount(); got != 2 {
		t.Fatalf("TicketCount() after rejected payloads = %d, want 2", got)
	}
}

func TestParallelUsersIssueAndCheck(t *testing.T) {
	cfg := testTicketConfig()
	cfg.MaxTickets = 16
	cfg.PerUserCap = 2
	store := newTicketStore(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			userID := fmt.Sprintf("user-%d", index)
			terminal := fmt.Sprintf("pts-%d", index)
			if _, err := store.SetGroups(userID, []string{"ops"}); err != nil {
				failures <- fmt.Errorf("SetGroups(%s): %w", userID, err)
				return
			}
			session, err := store.Login(userID, terminal)
			if err != nil {
				failures <- fmt.Errorf("Login(%s): %w", userID, err)
				return
			}
			receipt, err := store.Issue(userID, session.SessionID)
			if err != nil {
				failures <- fmt.Errorf("Issue(%s): %w", userID, err)
				return
			}
			verdict, err := store.Check(userID, terminal, receipt.TicketID, "ops")
			if err != nil {
				failures <- fmt.Errorf("Check(%s): %w", userID, err)
				return
			}
			if !verdict.Accepted {
				failures <- fmt.Errorf("Check(%s) = %+v, want an acceptance", userID, verdict)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel user: %v", err)
	}
	if got := store.SessionCount(); got != 6 {
		t.Fatalf("SessionCount() = %d, want 6", got)
	}
	if got := store.TicketCount(); got != 6 {
		t.Fatalf("TicketCount() = %d, want 6", got)
	}
	stats := store.Stats()
	if stats.Users != 6 || stats.Sessions != 6 || stats.Tickets != 6 || stats.Issues != 6 || stats.Accepted != 6 {
		t.Fatalf("Stats() = %+v, want six independent users", stats)
	}
}
