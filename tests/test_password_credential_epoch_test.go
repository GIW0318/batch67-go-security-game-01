package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-password-credential-epoch"
)

func testCredentialConfig() impl.CredentialConfig {
	return impl.CredentialConfig{
		HistoryDepth:  4,
		MaxAccounts:   8,
		PendingCap:    4,
		ExpireBudget:  4,
		ReclaimBudget: 4,
	}
}

func newCredentialGate(t *testing.T, cfg impl.CredentialConfig) *impl.CredentialGate {
	t.Helper()
	return impl.NewCredentialGate(cfg)
}

func enrollAccount(t *testing.T, gate *impl.CredentialGate, accountID, password string) impl.CredentialAccount {
	t.Helper()
	account, err := gate.Enroll(accountID, password)
	if err != nil {
		t.Fatalf("Enroll(%s): %v", accountID, err)
	}
	return account
}

func verifyCredential(t *testing.T, gate *impl.CredentialGate, accountID, password string, generation uint64) impl.VerifyVerdict {
	t.Helper()
	verdict, err := gate.Verify(accountID, password, generation)
	if err != nil {
		t.Fatalf("Verify(%s, gen %d): %v", accountID, generation, err)
	}
	return verdict
}

func changeCredential(t *testing.T, gate *impl.CredentialGate, accountID, current, next string) impl.CredentialChange {
	t.Helper()
	change, err := gate.ChangePassword(accountID, current, next)
	if err != nil {
		t.Fatalf("ChangePassword(%s): %v", accountID, err)
	}
	return change
}

func beginChange(t *testing.T, gate *impl.CredentialGate, accountID string) impl.ChangeTicket {
	t.Helper()
	ticket, err := gate.BeginChange(accountID)
	if err != nil {
		t.Fatalf("BeginChange(%s): %v", accountID, err)
	}
	return ticket
}

func commitChange(t *testing.T, gate *impl.CredentialGate, ticketID, password string) impl.CredentialChange {
	t.Helper()
	change, err := gate.CommitChange(ticketID, password)
	if err != nil {
		t.Fatalf("CommitChange(%s): %v", ticketID, err)
	}
	return change
}

func TestNewCredentialGateStartsEmpty(t *testing.T) {
	cfg := testCredentialConfig()
	gate := newCredentialGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.AccountCount(); got != 0 {
		t.Fatalf("AccountCount() = %d, want no active accounts", got)
	}
	if got := gate.PendingChanges(); got != 0 {
		t.Fatalf("PendingChanges() = %d, want no pending changes", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want an empty account table", got)
	}
	if _, ok := gate.Account("alice"); ok {
		t.Fatal("Account reported an account that was never enrolled")
	}
	if got := gate.Accounts(); len(got) != 0 {
		t.Fatalf("Accounts() = %+v, want no accounts", got)
	}
	if got := gate.History("alice"); len(got) != 0 {
		t.Fatalf("History(alice) = %+v, want no retained generations", got)
	}
	stats := gate.Stats()
	if stats.Accounts != 0 || stats.Active != 0 || stats.Retired != 0 || stats.Enrollments != 0 || stats.Verifications != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	account := enrollAccount(t, gate, "alice", "pw-a")
	if account.AccountID != "alice" || account.State != impl.CredentialActive || account.Generation != 1 || account.Verifications != 0 {
		t.Fatalf("Enroll = %+v, want an active account at generation 1", account)
	}
	if got := gate.AccountCount(); got != 1 {
		t.Fatalf("AccountCount() = %d, want 1", got)
	}
	if got := gate.Accounts(); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Accounts() = %+v, want alice", got)
	}
	if got := gate.History("alice"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("History(alice) = %+v, want the first generation", got)
	}
	if stats := gate.Stats(); stats.Enrollments != 1 || stats.Active != 1 || stats.Accounts != 1 {
		t.Fatalf("Stats() = %+v, want one enrolled account", stats)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	tight := impl.CredentialConfig{
		HistoryDepth:  2,
		MaxAccounts:   2,
		PendingCap:    2,
		ExpireBudget:  1,
		ReclaimBudget: 1,
	}
	if err := gate.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	enrollAccount(t, gate, "alice", "pw-a")
	enrollAccount(t, gate, "bob", "pw-b")
	if _, err := gate.Enroll("carol", "pw-c"); !errors.Is(err, impl.ErrAccountLimit) {
		t.Fatalf("Enroll at the configured capacity = %v, want ErrAccountLimit", err)
	}
	if got := gate.AccountCount(); got != 2 {
		t.Fatalf("AccountCount() = %d, want the two accepted accounts", got)
	}
	verifyCredential(t, gate, "alice", "pw-a", 1)
	if stats := gate.Stats(); stats.Active != 2 || stats.Enrollments != 2 {
		t.Fatalf("Stats() = %+v, want two enrollments", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCredentialConfig()
	gate := newCredentialGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CredentialConfig
	}{
		{"zero history", impl.CredentialConfig{HistoryDepth: 0, MaxAccounts: 2, PendingCap: 2, ExpireBudget: 2, ReclaimBudget: 2}},
		{"negative history", impl.CredentialConfig{HistoryDepth: -1, MaxAccounts: 2, PendingCap: 2, ExpireBudget: 2, ReclaimBudget: 2}},
		{"zero accounts", impl.CredentialConfig{HistoryDepth: 2, MaxAccounts: 0, PendingCap: 2, ExpireBudget: 2, ReclaimBudget: 2}},
		{"negative pending", impl.CredentialConfig{HistoryDepth: 2, MaxAccounts: 2, PendingCap: -2, ExpireBudget: 2, ReclaimBudget: 2}},
		{"zero expire budget", impl.CredentialConfig{HistoryDepth: 2, MaxAccounts: 2, PendingCap: 2, ExpireBudget: 0, ReclaimBudget: 2}},
		{"negative reclaim budget", impl.CredentialConfig{HistoryDepth: 2, MaxAccounts: 2, PendingCap: 2, ExpireBudget: 2, ReclaimBudget: -4}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxAccounts = 12
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestEnrollAndVerifyCurrentCredential(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	account := enrollAccount(t, gate, "alice", "pw-a")
	if account.Generation != 1 || account.State != impl.CredentialActive {
		t.Fatalf("Enroll = %+v, want generation 1 in the active state", account)
	}
	verdict := verifyCredential(t, gate, "alice", "pw-a", 1)
	if !verdict.Accepted || verdict.Reason != impl.CredentialAccepted {
		t.Fatalf("Verify = %+v, want an acceptance", verdict)
	}
	if verdict.AccountID != "alice" || verdict.Generation != 1 || verdict.Current != 1 {
		t.Fatalf("Verify = %+v, want the current generation reported", verdict)
	}
	rejected, err := gate.Verify("alice", "pw-b", 1)
	if !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("Verify with a wrong credential = %v, want ErrCredentialMismatch", err)
	}
	if rejected.Accepted || rejected.Reason != impl.CredentialWrong {
		t.Fatalf("Verify with a wrong credential = %+v, want a mismatch", rejected)
	}
	if got := gate.History("alice"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("History(alice) = %+v, want the enrolled generation", got)
	}
	stats := gate.Stats()
	if stats.Verifications != 1 || stats.Enrollments != 1 {
		t.Fatalf("Stats() = %+v, want one enrollment and one accepted check", stats)
	}
	stored, ok := gate.Account("alice")
	if !ok || stored.Verifications != 1 || stored.Generation != 1 {
		t.Fatalf("Account(alice) = %+v/%v, want one accepted check", stored, ok)
	}
}

func TestChangePasswordAdvancesGeneration(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	enrollAccount(t, gate, "alice", "pw-a")
	change := changeCredential(t, gate, "alice", "pw-a", "pw-b")
	if change.AccountID != "alice" || change.Previous != 1 || change.Current != 2 {
		t.Fatalf("ChangePassword = %+v, want generation 1 replaced by 2", change)
	}
	verifyCredential(t, gate, "alice", "pw-b", 2)
	if got := gate.History("alice"); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("History(alice) = %+v, want generations 1 and 2", got)
	}
	if _, err := gate.ChangePassword("alice", "pw-z", "pw-c"); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("ChangePassword with a wrong credential = %v, want ErrCredentialMismatch", err)
	}
	if _, err := gate.ChangePassword("alice", "pw-b", "pw-b"); !errors.Is(err, impl.ErrCredentialReuse) {
		t.Fatalf("ChangePassword to the current credential = %v, want ErrCredentialReuse", err)
	}
	stored, ok := gate.Account("alice")
	if !ok || stored.Generation != 2 || stored.Changes != 1 {
		t.Fatalf("Account(alice) = %+v/%v, want generation 2 after one change", stored, ok)
	}
	stats := gate.Stats()
	if stats.Changes != 1 || stats.Verifications != 1 {
		t.Fatalf("Stats() = %+v, want one change and one accepted check", stats)
	}
}

func TestBeginCommitTwoPhaseChange(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	enrollAccount(t, gate, "alice", "pw-a")
	ticket := beginChange(t, gate, "alice")
	if ticket.AccountID != "alice" || ticket.BaseGeneration != 1 || ticket.Serial != 1 || ticket.TicketID == "" {
		t.Fatalf("BeginChange = %+v, want a ticket against generation 1", ticket)
	}
	if got := gate.PendingChanges(); got != 1 {
		t.Fatalf("PendingChanges() = %d, want 1", got)
	}
	change := commitChange(t, gate, ticket.TicketID, "pw-b")
	if change.Previous != 1 || change.Current != 2 {
		t.Fatalf("CommitChange = %+v, want generation 1 replaced by 2", change)
	}
	if got := gate.PendingChanges(); got != 0 {
		t.Fatalf("PendingChanges() after the commit = %d, want 0", got)
	}
	verifyCredential(t, gate, "alice", "pw-b", 2)
	if got := gate.History("alice"); len(got) != 2 || got[1] != 2 {
		t.Fatalf("History(alice) = %+v, want generations 1 and 2", got)
	}
	if stats := gate.Stats(); stats.Changes != 1 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want one committed change and no pending ticket", stats)
	}
}

func TestRetireHidesAccountUntilReclaim(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	enrollAccount(t, gate, "alice", "pw-a")
	enrollAccount(t, gate, "bob", "pw-b")
	if err := gate.Retire("alice"); err != nil {
		t.Fatalf("Retire: %v", err)
	}
	stored, ok := gate.Account("alice")
	if !ok || stored.State != impl.CredentialRetired {
		t.Fatalf("Account(alice) = %+v/%v, want the retired record", stored, ok)
	}
	if got := gate.AccountCount(); got != 1 {
		t.Fatalf("AccountCount() = %d, want the retired record excluded", got)
	}
	if got := gate.Accounts(); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("Accounts() = %+v, want bob only", got)
	}
	if _, err := gate.Verify("alice", "pw-a", 1); !errors.Is(err, impl.ErrAccountUnknown) {
		t.Fatalf("Verify on a retired account = %v, want ErrAccountUnknown", err)
	}
	if err := gate.Retire("alice"); !errors.Is(err, impl.ErrAccountUnknown) {
		t.Fatalf("repeated Retire = %v, want ErrAccountUnknown", err)
	}
	if _, err := gate.Enroll("alice", "pw-x"); !errors.Is(err, impl.ErrAccountExists) {
		t.Fatalf("Enroll over a retired record = %v, want ErrAccountExists", err)
	}
	report, err := gate.Reclaim()
	if err != nil {
		t.Fatalf("Reclaim: %v", err)
	}
	if report.Examined != 1 || report.Removed != 1 || report.BudgetLeft != 3 {
		t.Fatalf("Reclaim = %+v, want the single retired record removed", report)
	}
	if _, ok := gate.Account("alice"); ok {
		t.Fatal("Account(alice) after Reclaim succeeded, want the record removed")
	}
	renewed := enrollAccount(t, gate, "alice", "pw-x")
	if renewed.Generation != 1 || renewed.State != impl.CredentialActive {
		t.Fatalf("Enroll after Reclaim = %+v, want a fresh account", renewed)
	}
	if got := gate.AccountCount(); got != 2 {
		t.Fatalf("AccountCount() = %d, want alice and bob", got)
	}
	stats := gate.Stats()
	if stats.Retired != 0 || stats.Active != 2 || stats.Reclaims != 1 {
		t.Fatalf("Stats() = %+v, want two active accounts and one reclaim", stats)
	}
}

func TestEnrollRejectsInvalidAndDuplicate(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	if _, err := gate.Enroll("", "pw-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Enroll("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty credential = %v, want ErrInvalidArgument", err)
	}
	enrollAccount(t, gate, "alice", "pw-a")
	if _, err := gate.Enroll("alice", "pw-b"); !errors.Is(err, impl.ErrAccountExists) {
		t.Fatalf("duplicate Enroll = %v, want ErrAccountExists", err)
	}
	if got := gate.AccountCount(); got != 1 {
		t.Fatalf("AccountCount() = %d, want a single account", got)
	}
	stats := gate.Stats()
	if stats.Accounts != 1 || stats.Enrollments != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want one enrolled account", stats)
	}
	if got := gate.History("alice"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("History(alice) = %+v, want the first generation", got)
	}
}

func TestVerifyRejectsUnknownAndEmpty(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	enrollAccount(t, gate, "alice", "pw-a")
	enrollAccount(t, gate, "bob", "pw-b")
	if _, err := gate.Verify("", "pw-a", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Verify with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Verify("alice", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Verify with an empty credential = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Verify("carol", "pw-a", 1); !errors.Is(err, impl.ErrAccountUnknown) {
		t.Fatalf("Verify for an unknown account = %v, want ErrAccountUnknown", err)
	}
	if verdicts, err := gate.VerifyBatch(nil); err != nil || len(verdicts) != 0 {
		t.Fatalf("empty VerifyBatch = %+v/%v, want no verdicts and no error", verdicts, err)
	}
	verdicts, err := gate.VerifyBatch([]impl.VerifyQuery{
		{AccountID: "alice", Password: "pw-a", Generation: 1},
		{AccountID: "bob", Password: "wrong", Generation: 1},
		{AccountID: "bob", Password: "pw-b", Generation: 1},
	})
	if !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("VerifyBatch with a wrong credential = %v, want ErrCredentialMismatch", err)
	}
	if len(verdicts) != 1 || verdicts[0].AccountID != "alice" || !verdicts[0].Accepted {
		t.Fatalf("VerifyBatch = %+v, want the accepted check before the rejection", verdicts)
	}
	stored, ok := gate.Account("bob")
	if !ok || stored.Verifications != 0 || stored.Generation != 1 {
		t.Fatalf("Account(bob) = %+v/%v, want the untouched account", stored, ok)
	}
}

func TestChangeAndTicketShortfalls(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	if _, err := gate.ChangePassword("carol", "pw-a", "pw-b"); !errors.Is(err, impl.ErrAccountUnknown) {
		t.Fatalf("ChangePassword for an unknown account = %v, want ErrAccountUnknown", err)
	}
	enrollAccount(t, gate, "alice", "pw-a")
	if _, err := gate.ChangePassword("alice", "pw-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ChangePassword to an empty credential = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.ChangePassword("alice", "wrong", "pw-b"); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("ChangePassword with a wrong credential = %v, want ErrCredentialMismatch", err)
	}
	if _, err := gate.ChangePassword("alice", "pw-a", "pw-a"); !errors.Is(err, impl.ErrCredentialReuse) {
		t.Fatalf("ChangePassword to the current credential = %v, want ErrCredentialReuse", err)
	}
	if _, err := gate.CommitChange("", "pw-b"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitChange with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.CommitChange("ticket-x", "pw-b"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitChange for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	if err := gate.AbortChange("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortChange for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	stored, ok := gate.Account("alice")
	if !ok || stored.Generation != 1 || stored.Changes != 0 {
		t.Fatalf("Account(alice) = %+v/%v, want the generation untouched", stored, ok)
	}
	if got := gate.History("alice"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("History(alice) = %+v, want a single retained generation", got)
	}
	if stats := gate.Stats(); stats.Changes != 0 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want no accepted changes", stats)
	}
}

func TestAccountCapacityRejectsExtraEnrollment(t *testing.T) {
	cfg := testCredentialConfig()
	cfg.MaxAccounts = 2
	gate := newCredentialGate(t, cfg)
	enrollAccount(t, gate, "alice", "pw-a")
	enrollAccount(t, gate, "bob", "pw-b")
	if _, err := gate.Enroll("carol", "pw-c"); !errors.Is(err, impl.ErrAccountLimit) {
		t.Fatalf("Enroll beyond the account capacity = %v, want ErrAccountLimit", err)
	}
	if got := gate.AccountCount(); got != 2 {
		t.Fatalf("AccountCount() = %d, want 2", got)
	}
	verifyCredential(t, gate, "bob", "pw-b", 1)
	wider := cfg
	wider.MaxAccounts = 3
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	carol := enrollAccount(t, gate, "carol", "pw-c")
	if carol.Generation != 1 {
		t.Fatalf("Enroll after widening = %+v, want generation 1", carol)
	}
	if got := gate.AccountCount(); got != 3 {
		t.Fatalf("AccountCount() = %d, want 3", got)
	}
}

func TestPendingCapacityAndExpireBudget(t *testing.T) {
	cfg := testCredentialConfig()
	cfg.PendingCap = 2
	cfg.ExpireBudget = 1
	gate := newCredentialGate(t, cfg)
	enrollAccount(t, gate, "alice", "pw-a")
	first := beginChange(t, gate, "alice")
	beginChange(t, gate, "alice")
	if _, err := gate.BeginChange("alice"); !errors.Is(err, impl.ErrTicketLimit) {
		t.Fatalf("BeginChange beyond the pending capacity = %v, want ErrTicketLimit", err)
	}
	if got := gate.PendingChanges(); got != 2 {
		t.Fatalf("PendingChanges() = %d, want 2", got)
	}
	report, err := gate.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Examined != 1 || report.Expired != 0 || report.BudgetLeft != 0 {
		t.Fatalf("Expire with no stale ticket = %+v, want one inspection and no expiry", report)
	}
	if got := gate.PendingChanges(); got != 2 {
		t.Fatalf("PendingChanges() after the first pass = %d, want 2", got)
	}
	commitChange(t, gate, first.TicketID, "pw-b")
	if got := gate.PendingChanges(); got != 1 {
		t.Fatalf("PendingChanges() after the commit = %d, want 1", got)
	}
	report, err = gate.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if report.Examined != 1 || report.Expired != 1 || report.BudgetLeft != 0 {
		t.Fatalf("Expire with a stale ticket = %+v, want one expiry", report)
	}
	if got := gate.PendingChanges(); got != 0 {
		t.Fatalf("PendingChanges() after the second pass = %d, want 0", got)
	}
	if stats := gate.Stats(); stats.Expiries != 1 || stats.Changes != 1 {
		t.Fatalf("Stats() = %+v, want one change and one expiry", stats)
	}
}

func TestSnapshotRoundTripKeepsCredentialState(t *testing.T) {
	cfg := testCredentialConfig()
	gate := newCredentialGate(t, cfg)
	enrollAccount(t, gate, "alice", "pw-a")
	changeCredential(t, gate, "alice", "pw-a", "pw-b")
	enrollAccount(t, gate, "bob", "pw-b")
	ticket := beginChange(t, gate, "bob")
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCredentialGate(impl.CredentialConfig{
		HistoryDepth:  1,
		MaxAccounts:   1,
		PendingCap:    1,
		ExpireBudget:  1,
		ReclaimBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got, want := fresh.Generation(), gate.Generation(); got != want {
		t.Fatalf("Generation() after restore = %d, want %d", got, want)
	}
	if got := fresh.AccountCount(); got != 2 {
		t.Fatalf("AccountCount() after restore = %d, want 2", got)
	}
	if got := fresh.PendingChanges(); got != 1 {
		t.Fatalf("PendingChanges() after restore = %d, want 1", got)
	}
	alice, ok := fresh.Account("alice")
	if !ok || alice.Generation != 2 || alice.Verifications != 0 {
		t.Fatalf("Account(alice) after restore = %+v/%v, want generation 2", alice, ok)
	}
	if got := fresh.History("alice"); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("History(alice) after restore = %+v, want generations 1 and 2", got)
	}
	verifyCredential(t, fresh, "alice", "pw-b", 2)
	commitChange(t, fresh, ticket.TicketID, "pw-c")
	bob, ok := fresh.Account("bob")
	if !ok || bob.Generation != 2 {
		t.Fatalf("Account(bob) after the restored commit = %+v/%v, want generation 2", bob, ok)
	}
	enrollAccount(t, fresh, "carol", "pw-c")
	if got := fresh.AccountCount(); got != 3 {
		t.Fatalf("AccountCount() after restore = %d, want 3", got)
	}
	stats := fresh.Stats()
	if stats.Accounts != 3 || stats.Active != 3 || stats.Changes != 2 || stats.Pending != 0 {
		t.Fatalf("Stats() after restore = %+v, want three accounts and two changes", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newCredentialGate(t, testCredentialConfig())
	enrollAccount(t, gate, "alice", "pw-a")
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-credential-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.AccountCount(); got != 1 {
			t.Fatalf("AccountCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := gate.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		verifyCredential(t, gate, "alice", "pw-a", 1)
	}
	enrollAccount(t, gate, "bob", "pw-b")
	if got := gate.AccountCount(); got != 2 {
		t.Fatalf("AccountCount() after rejected payloads = %d, want 2", got)
	}
	if stats := gate.Stats(); stats.Accounts != 2 || stats.Active != 2 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live accounts untouched", stats)
	}
}

func TestParallelAccountsEnrollAndVerify(t *testing.T) {
	cfg := testCredentialConfig()
	cfg.MaxAccounts = 16
	gate := newCredentialGate(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			accountID := fmt.Sprintf("account-%d", index)
			password := fmt.Sprintf("pw-%d", index)
			if _, err := gate.Enroll(accountID, password); err != nil {
				failures <- fmt.Errorf("Enroll(%s): %w", accountID, err)
				return
			}
			verdict, err := gate.Verify(accountID, password, 1)
			if err != nil {
				failures <- fmt.Errorf("Verify(%s): %w", accountID, err)
				return
			}
			if !verdict.Accepted {
				failures <- fmt.Errorf("Verify(%s) = %+v, want an acceptance", accountID, verdict)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel account: %v", err)
	}
	if got := gate.AccountCount(); got != 6 {
		t.Fatalf("AccountCount() = %d, want 6", got)
	}
	for i := 0; i < 6; i++ {
		accountID := fmt.Sprintf("account-%d", i)
		stored, ok := gate.Account(accountID)
		if !ok || stored.Generation != 1 || stored.Verifications != 1 || stored.State != impl.CredentialActive {
			t.Fatalf("Account(%s) = %+v/%v, want one accepted check", accountID, stored, ok)
		}
	}
	stats := gate.Stats()
	if stats.Accounts != 6 || stats.Enrollments != 6 || stats.Verifications != 6 {
		t.Fatalf("Stats() = %+v, want six independent accounts", stats)
	}
}
