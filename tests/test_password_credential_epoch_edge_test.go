package task

import (
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	impl "gsb/batch67-go-security-password-credential-epoch"
)

func TestLocalCredentialFactsStayTogether(t *testing.T) {
	cfg := impl.CredentialConfig{HistoryDepth: 4, MaxAccounts: 2, PendingCap: 4, ExpireBudget: 2, ReclaimBudget: 2}
	gate := impl.NewCredentialGate(cfg)
	if _, err := gate.Enroll("alice", "pw-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.ChangePassword("alice", "pw-1", "pw-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Verify("alice", "pw-1", 2); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("old password current generation: %v", err)
	}
	if _, err := gate.Verify("alice", "pw-2", 1); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("current password old generation: %v", err)
	}
	if _, err := gate.Verify("alice", "pw-3", 2); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("unknown password: %v", err)
	}
	if _, err := gate.Verify("alice", "pw-2", 2); err != nil {
		t.Fatalf("current password: %v", err)
	}

	a, err := gate.BeginChange("alice")
	if err != nil {
		t.Fatal(err)
	}
	b, err := gate.BeginChange("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.CommitChange(a.TicketID, "pw-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.CommitChange(b.TicketID, "pw-b"); !errors.Is(err, impl.ErrTicketStale) {
		t.Fatalf("second ticket after commit: %v", err)
	}
	if _, err := gate.CommitChange(a.TicketID, "pw-a"); !errors.Is(err, impl.ErrTicketStale) {
		t.Fatalf("replayed ticket: %v", err)
	}
	if _, err := gate.Verify("alice", "pw-a", 3); err != nil {
		t.Fatalf("committed credential: %v", err)
	}
	if _, err := gate.Verify("alice", "pw-b", 3); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("losing ticket credential: %v", err)
	}

	if _, err := gate.Enroll("bob", "pw-bob"); err != nil {
		t.Fatal(err)
	}
	if err := gate.Retire("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Enroll("carol", "pw-carol"); err != nil {
		t.Fatalf("retire did not release capacity: %v", err)
	}
	if audit, _ := gate.Audit(); !audit.Agree || audit.Orphans != 0 {
		t.Fatalf("audit = %+v", audit)
	}
}

func TestLocalExpireCursorReachesEveryTicket(t *testing.T) {
	cfg := impl.CredentialConfig{HistoryDepth: 2, MaxAccounts: 1, PendingCap: 8, ExpireBudget: 2, ReclaimBudget: 2}
	gate := impl.NewCredentialGate(cfg)
	if _, err := gate.Enroll("alice", "pw-1"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err := gate.BeginChange("alice"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gate.ChangePassword("alice", "pw-1", "pw-2"); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 2; pass++ {
		report, err := gate.Expire()
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined != 2 || report.Expired != 2 || report.BudgetLeft != 0 {
			t.Fatalf("pass %d = %+v", pass, report)
		}
	}
	if got := gate.PendingChanges(); got != 0 {
		t.Fatalf("pending = %d", got)
	}
}

func TestLocalRestoreKeepsCursorHistoryAndClosedTickets(t *testing.T) {
	cfg := impl.CredentialConfig{HistoryDepth: 4, MaxAccounts: 3, PendingCap: 4, ExpireBudget: 1, ReclaimBudget: 2}
	gate := impl.NewCredentialGate(cfg)
	for _, id := range []string{"a", "b", "c"} {
		if _, err := gate.Enroll(id, "pw-"+id+"-1"); err != nil {
			t.Fatal(err)
		}
		if _, err := gate.ChangePassword(id, "pw-"+id+"-1", "pw-"+id+"-2"); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a", "b", "c"} {
		if _, err := gate.BeginChange(id); err != nil {
			t.Fatal(err)
		}
	}
	if report, err := gate.Expire(); err != nil || report.Examined != 1 || report.Expired != 0 {
		t.Fatalf("prime expire = %+v/%v", report, err)
	}
	closed, err := gate.BeginChange("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.CommitChange(closed.TicketID, "pw-a-3"); err != nil {
		t.Fatal(err)
	}
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewCredentialGate(impl.CredentialConfig{HistoryDepth: 1, MaxAccounts: 1, PendingCap: 1, ExpireBudget: 1, ReclaimBudget: 1})
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.CommitChange(closed.TicketID, "pw-a-4"); !errors.Is(err, impl.ErrTicketStale) {
		t.Fatalf("restored replay = %v", err)
	}
	if got := restored.History("a"); len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Fatalf("history = %v", got)
	}
	if _, err := restored.ChangePassword("b", "pw-b-2", "pw-b-3"); err != nil {
		t.Fatal(err)
	}
	report, err := restored.Expire()
	if err != nil {
		t.Fatal(err)
	}
	if report.Examined != 1 || report.Expired != 1 {
		t.Fatalf("expire after restore = %+v", report)
	}
	if audit, _ := restored.Audit(); !audit.Agree {
		t.Fatalf("audit = %+v", audit)
	}
}

func TestLocalDeepHistoryStillRejectsOldPasswords(t *testing.T) {
	cfg := impl.CredentialConfig{HistoryDepth: 8, MaxAccounts: 1, PendingCap: 2, ExpireBudget: 1, ReclaimBudget: 1}
	gate := impl.NewCredentialGate(cfg)
	if _, err := gate.Enroll("alice", "pw-1"); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 8; i++ {
		if _, err := gate.ChangePassword("alice", fmt.Sprintf("pw-%d", i-1), fmt.Sprintf("pw-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(gate.History("alice")); got != 8 {
		t.Fatalf("history length = %d", got)
	}
	if _, err := gate.Verify("alice", "pw-1", 8); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("deep old password = %v", err)
	}
	if _, err := gate.ChangePassword("alice", "pw-1", "pw-9"); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("deep old password change = %v", err)
	}
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewCredentialGate(impl.CredentialConfig{HistoryDepth: 1, MaxAccounts: 1, PendingCap: 1, ExpireBudget: 1, ReclaimBudget: 1})
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Verify("alice", "pw-1", 8); !errors.Is(err, impl.ErrCredentialExpired) {
		t.Fatalf("restored deep old password = %v", err)
	}
}

func TestLocalFiftyThousandBudget(t *testing.T) {
	const accounts = 50000
	cfg := impl.CredentialConfig{HistoryDepth: 4, MaxAccounts: accounts, PendingCap: 1000, ExpireBudget: 64, ReclaimBudget: 64}
	gate := impl.NewCredentialGate(cfg)
	for i := 0; i < accounts; i++ {
		id := fmt.Sprintf("account-%05d", i)
		if _, err := gate.Enroll(id, "pw-"+id); err != nil {
			t.Fatal(err)
		}
	}
	if bytes := gate.ResidentBytes(); bytes > 64<<20 {
		t.Fatalf("resident bytes = %d", bytes)
	}
	verifyDurations := make([]time.Duration, 5000)
	for i := range verifyDurations {
		id := fmt.Sprintf("account-%05d", i)
		start := time.Now()
		if _, err := gate.Verify(id, "pw-"+id, 1); err != nil {
			t.Fatal(err)
		}
		verifyDurations[i] = time.Since(start)
	}
	sort.Slice(verifyDurations, func(i, j int) bool { return verifyDurations[i] < verifyDurations[j] })
	verifyP99 := verifyDurations[len(verifyDurations)*99/100]
	if verifyP99 > 2*time.Millisecond {
		t.Fatalf("verify p99 = %s", verifyP99)
	}

	tickets := make([]impl.ChangeTicket, 0, 500)
	for i := 0; i < 500; i++ {
		id := fmt.Sprintf("account-%05d", i)
		ticket, err := gate.BeginChange(id)
		if err != nil {
			t.Fatal(err)
		}
		tickets = append(tickets, ticket)
	}
	expireDurations := make([]time.Duration, 200)
	for i := range expireDurations {
		start := time.Now()
		report, err := gate.Expire()
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > cfg.ExpireBudget {
			t.Fatalf("expire examined = %d", report.Examined)
		}
		expireDurations[i] = time.Since(start)
	}
	sort.Slice(expireDurations, func(i, j int) bool { return expireDurations[i] < expireDurations[j] })
	expireP99 := expireDurations[len(expireDurations)*99/100]
	if expireP99 > 5*time.Millisecond {
		t.Fatalf("expire p99 = %s", expireP99)
	}
	commitDurations := make([]time.Duration, len(tickets))
	for i, ticket := range tickets {
		start := time.Now()
		if _, err := gate.CommitChange(ticket.TicketID, fmt.Sprintf("new-pw-%05d", i)); err != nil {
			t.Fatal(err)
		}
		commitDurations[i] = time.Since(start)
	}
	sort.Slice(commitDurations, func(i, j int) bool { return commitDurations[i] < commitDurations[j] })
	commitP99 := commitDurations[len(commitDurations)*99/100]
	if commitP99 > 2*time.Millisecond {
		t.Fatalf("commit p99 = %s", commitP99)
	}
	t.Logf("resident=%d verify-p99=%s expire-p99=%s commit-p99=%s", gate.ResidentBytes(), verifyP99, expireP99, commitP99)
}
