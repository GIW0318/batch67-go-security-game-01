package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-guild-bank-audit"
)

func TestConcurrentAuditSameTransactionAuditedOnce(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)

	const workers = 32
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(flagged bool) {
			defer wg.Done()
			_, err := b.Audit("tx-1", flagged)
			results <- err
		}(worker%2 == 0)
	}
	wg.Wait()
	close(results)

	successes := 0
	already := 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, impl.ErrAlreadyAudited):
			already++
		default:
			t.Fatalf("Audit(tx-1) = %v, want success or ErrAlreadyAudited", err)
		}
	}
	if successes != 1 || already != workers-1 {
		t.Fatalf("same-transaction audits = %d success/%d already, want 1/%d", successes, already, workers-1)
	}
	if got := len(b.AuditsInGuild("g-1")); got != 1 {
		t.Fatalf("AuditsInGuild(g-1) has %d records, want 1", got)
	}
	if got := b.GuildAuditCount("g-1"); got != 1 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 1", got)
	}
	if got := b.GuildAuditedAmount("g-1"); got != 10 {
		t.Fatalf("GuildAuditedAmount(g-1) = %d, want 10", got)
	}
	member, _ := b.Member("m-1")
	if member.Audits != 1 {
		t.Fatalf("Member(m-1).Audits = %d, want 1", member.Audits)
	}
	stats := b.Stats()
	if stats.AuditsTotal != 1 || stats.AmountAudited != 10 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want one audit worth 10", stats)
	}
	if got := b.Sequence(); got != 3 {
		t.Fatalf("Sequence() = %d, want 3", got)
	}
}

func TestAuditBatchRejectsWithoutChangingCounts(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	mustRecordTransaction(t, b, "tx-2", "m-1", impl.KindDeposit, 20)
	mustAuditTransaction(t, b, "tx-1", false)

	before := b.Stats()
	sequence := b.Sequence()
	_, err := b.AuditBatch([]impl.AuditRequest{{TxID: "tx-2"}, {TxID: "tx-1"}})
	if !errors.Is(err, impl.ErrAlreadyAudited) {
		t.Fatalf("AuditBatch with an audited item = %v, want ErrAlreadyAudited", err)
	}
	after := b.Stats()
	if after.Sequence != sequence || after.AuditsTotal != before.AuditsTotal ||
		after.AmountAudited != before.AmountAudited || after.Pending != before.Pending ||
		after.Transactions != before.Transactions {
		t.Fatalf("Stats() after rejected batch = %+v, want %+v apart from Rejected", after, before)
	}
	if tx, ok := b.Transaction("tx-2"); !ok || tx.State != impl.StatePending {
		t.Fatalf("Transaction(tx-2) after rejected batch = %+v/%v, want pending", tx, ok)
	}
	if got := b.PendingTransactions("g-1"); got != 1 {
		t.Fatalf("PendingTransactions(g-1) = %d, want 1", got)
	}
}

func TestSnapshotRestoreCountersAndFutureAuditsStayConsistent(t *testing.T) {
	cfg := guildTestConfig()
	cfg.CompactBudget = 1
	b := impl.NewGuildBankAudit(cfg)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRegisterMember(t, b, "m-2", "g-2")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 100)
	mustRecordTransaction(t, b, "tx-2", "m-1", impl.KindWithdraw, 30)
	mustRecordTransaction(t, b, "tx-3", "m-2", impl.KindDeposit, 50)
	mustAuditTransaction(t, b, "tx-1", false)
	mustAuditTransaction(t, b, "tx-2", true)
	if _, err := b.Compact(); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewGuildBankAudit(impl.Config{
		MaxGuilds:       1,
		MaxMembers:      1,
		MaxTransactions: 1,
		MaxAuditBatch:   1,
		SweepBudget:     1,
		CompactBudget:   1,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if got, want := restored.Stats(), b.Stats(); got != want {
		t.Fatalf("Stats() after restore = %+v, want %+v", got, want)
	}
	again, err := restored.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot after restore: %v", err)
	}
	if string(again) != string(data) {
		t.Fatalf("snapshot changed across restore")
	}
	for _, guildID := range []string{"g-1", "g-2"} {
		if got, want := restored.GuildAuditCount(guildID), b.GuildAuditCount(guildID); got != want {
			t.Fatalf("GuildAuditCount(%s) = %d, want %d", guildID, got, want)
		}
		if got, want := restored.GuildAuditedAmount(guildID), b.GuildAuditedAmount(guildID); got != want {
			t.Fatalf("GuildAuditedAmount(%s) = %d, want %d", guildID, got, want)
		}
	}
	if member, ok := restored.Member("m-1"); !ok || member.Audits != 2 || member.Flagged != 1 ||
		member.Transactions != 1 {
		t.Fatalf("Member(m-1) after restore = %+v/%v, want two audits and one live transaction", member, ok)
	}
	if got := restored.PendingTransactions("g-2"); got != 1 {
		t.Fatalf("PendingTransactions(g-2) = %d, want 1", got)
	}

	mustAuditTransaction(t, restored, "tx-3", false)
	if got := restored.GuildAuditCount("g-2"); got != 1 {
		t.Fatalf("GuildAuditCount(g-2) after new audit = %d, want 1", got)
	}
	if got := restored.GuildAuditedAmount("g-2"); got != 50 {
		t.Fatalf("GuildAuditedAmount(g-2) after new audit = %d, want 50", got)
	}
	if got := restored.PendingTransactions("g-2"); got != 0 {
		t.Fatalf("PendingTransactions(g-2) = %d, want 0", got)
	}
}

func TestRejectedOperationsRemainUnchanged(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	mustAuditTransaction(t, b, "tx-1", false)
	sequence := b.Sequence()

	checks := []struct {
		name string
		call func() error
		want error
	}{
		{"register empty member", func() error { _, err := b.RegisterMember("", "g-1"); return err }, impl.ErrInvalidArgument},
		{"register duplicate", func() error { _, err := b.RegisterMember("m-1", "g-1"); return err }, impl.ErrMemberExists},
		{"record empty transaction", func() error { _, err := b.RecordTransaction("", "m-1", impl.KindDeposit, 1); return err }, impl.ErrInvalidArgument},
		{"record unknown member", func() error { _, err := b.RecordTransaction("tx-2", "m-ghost", impl.KindDeposit, 1); return err }, impl.ErrMemberMissing},
		{"record duplicate transaction", func() error { _, err := b.RecordTransaction("tx-1", "m-1", impl.KindDeposit, 1); return err }, impl.ErrTransactionExists},
		{"record invalid kind", func() error { _, err := b.RecordTransaction("tx-2", "m-1", "transfer", 1); return err }, impl.ErrInvalidArgument},
		{"record non-positive amount", func() error { _, err := b.RecordTransaction("tx-2", "m-1", impl.KindDeposit, 0); return err }, impl.ErrInvalidArgument},
		{"audit already audited", func() error { _, err := b.Audit("tx-1", true); return err }, impl.ErrAlreadyAudited},
		{"audit unknown", func() error { _, err := b.Audit("tx-ghost", false); return err }, impl.ErrTransactionMissing},
		{"audit empty", func() error { _, err := b.Audit("", false); return err }, impl.ErrInvalidArgument},
		{"batch duplicate", func() error {
			_, err := b.AuditBatch([]impl.AuditRequest{{TxID: "tx-ghost"}, {TxID: "tx-ghost"}})
			return err
		}, impl.ErrTransactionMissing},
	}
	for _, check := range checks {
		if err := check.call(); !errors.Is(err, check.want) {
			t.Fatalf("%s = %v, want %v", check.name, err, check.want)
		}
	}
	if got := b.Sequence(); got != sequence {
		t.Fatalf("Sequence() after rejected operations = %d, want %d", got, sequence)
	}
	if got := b.GuildAuditCount("g-1"); got != 1 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 1", got)
	}
	if got := b.Stats().AuditsTotal; got != 1 {
		t.Fatalf("AuditsTotal = %d, want 1", got)
	}
}

func TestLargeSweepFollowsPendingQueueBudget(t *testing.T) {
	cfg := guildTestConfig()
	cfg.MaxMembers = 1
	cfg.MaxTransactions = 20000
	cfg.SweepBudget = 8
	b := impl.NewGuildBankAudit(cfg)
	mustRegisterMember(t, b, "m-1", "g-1")
	for index := 0; index < 20000; index++ {
		mustRecordTransaction(t, b, fmt.Sprintf("tx-%d", index), "m-1", impl.KindDeposit, 1)
	}
	report, err := b.Sweep("g-1")
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 8 || report.Audited != 8 || report.Pending != 19992 || report.BudgetLeft != 0 {
		t.Fatalf("Sweep = %+v, want exactly the bounded pass", report)
	}
	if got := b.Stats().Pending; got != 19992 {
		t.Fatalf("Pending = %d, want 19992", got)
	}
}
