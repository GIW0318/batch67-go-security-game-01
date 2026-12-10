package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-guild-bank-audit"
)

func guildTestConfig() impl.Config {
	return impl.Config{
		MaxGuilds:       4,
		MaxMembers:      10,
		MaxTransactions: 12,
		MaxAuditBatch:   4,
		SweepBudget:     3,
		CompactBudget:   2,
	}
}

func newGuildAudit(t *testing.T) *impl.GuildBankAudit {
	t.Helper()
	return impl.NewGuildBankAudit(guildTestConfig())
}

func mustRegisterMember(t *testing.T, b *impl.GuildBankAudit, memberID, guildID string) impl.Member {
	t.Helper()
	member, err := b.RegisterMember(memberID, guildID)
	if err != nil {
		t.Fatalf("RegisterMember(%s, %s): %v", memberID, guildID, err)
	}
	return member
}

func mustRecordTransaction(t *testing.T, b *impl.GuildBankAudit, txID, memberID, kind string, amount int64) impl.Transaction {
	t.Helper()
	tx, err := b.RecordTransaction(txID, memberID, kind, amount)
	if err != nil {
		t.Fatalf("RecordTransaction(%s): %v", txID, err)
	}
	return tx
}

func mustAuditTransaction(t *testing.T, b *impl.GuildBankAudit, txID string, flagged bool) impl.AuditReceipt {
	t.Helper()
	receipt, err := b.Audit(txID, flagged)
	if err != nil {
		t.Fatalf("Audit(%s): %v", txID, err)
	}
	return receipt
}

func TestNewGuildBankReportsEmptyState(t *testing.T) {
	b := newGuildAudit(t)
	if got := b.Config(); got != guildTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, guildTestConfig())
	}
	if got := b.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := b.Sequence(); got != 0 {
		t.Fatalf("Sequence() = %d, want 0", got)
	}
	if got := b.GuildCount(); got != 0 {
		t.Fatalf("GuildCount() = %d, want 0", got)
	}
	if got := b.Guilds(); len(got) != 0 {
		t.Fatalf("Guilds() = %+v, want no guilds", got)
	}
	if _, ok := b.Member("m-1"); ok {
		t.Fatal("Member reported a registration that was never made")
	}
	if got := b.GuildMembers("g-1"); len(got) != 0 {
		t.Fatalf("GuildMembers(g-1) = %+v, want no members", got)
	}
	if got := b.MemberCount("g-1"); got != 0 {
		t.Fatalf("MemberCount(g-1) = %d, want 0", got)
	}
	if _, ok := b.Transaction("tx-1"); ok {
		t.Fatal("Transaction reported a record that was never added")
	}
	if got := b.TransactionsOf("m-1"); len(got) != 0 {
		t.Fatalf("TransactionsOf(m-1) = %+v, want no records", got)
	}
	if got := b.TransactionsInGuild("g-1"); len(got) != 0 {
		t.Fatalf("TransactionsInGuild(g-1) = %+v, want no records", got)
	}
	if got := b.PendingTransactions("g-1"); got != 0 {
		t.Fatalf("PendingTransactions(g-1) = %d, want 0", got)
	}
	if _, ok := b.AuditOf("tx-1"); ok {
		t.Fatal("AuditOf reported an audit that was never made")
	}
	if got := b.AuditsOf("m-1"); len(got) != 0 {
		t.Fatalf("AuditsOf(m-1) = %+v, want no audits", got)
	}
	if got := b.AuditsInGuild("g-1"); len(got) != 0 {
		t.Fatalf("AuditsInGuild(g-1) = %+v, want no audits", got)
	}
	if got := b.MemberAuditCount("m-1"); got != 0 {
		t.Fatalf("MemberAuditCount(m-1) = %d, want 0", got)
	}
	if got := b.MemberFlagCount("m-1"); got != 0 {
		t.Fatalf("MemberFlagCount(m-1) = %d, want 0", got)
	}
	if got := b.GuildAuditCount("g-1"); got != 0 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 0", got)
	}
	if got := b.GuildFlagCount("g-1"); got != 0 {
		t.Fatalf("GuildFlagCount(g-1) = %d, want 0", got)
	}
	if got := b.GuildAuditedAmount("g-1"); got != 0 {
		t.Fatalf("GuildAuditedAmount(g-1) = %d, want 0", got)
	}
	stats := b.Stats()
	if stats.Guilds != 0 || stats.Members != 0 || stats.Transactions != 0 || stats.Pending != 0 || stats.Audited != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Generation != 1 || stats.Sequence != 0 {
		t.Fatalf("Stats() = %+v, want generation 1 at sequence 0", stats)
	}
	member := mustRegisterMember(t, b, "m-1", "g-1")
	if member.MemberID != "m-1" || member.GuildID != "g-1" {
		t.Fatalf("first member = %+v, want m-1 in g-1", member)
	}
	if member.Transactions != 0 || member.Audits != 0 || member.Flagged != 0 || member.Sequence != 1 {
		t.Fatalf("first member = %+v, want empty counters at sequence 1", member)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	b := newGuildAudit(t)
	base := b.Config()
	invalid := []impl.Config{
		{MaxGuilds: 0, MaxMembers: 10, MaxTransactions: 12, MaxAuditBatch: 4, SweepBudget: 3, CompactBudget: 2},
		{MaxGuilds: 4, MaxMembers: 0, MaxTransactions: 12, MaxAuditBatch: 4, SweepBudget: 3, CompactBudget: 2},
		{MaxGuilds: 4, MaxMembers: 10, MaxTransactions: 0, MaxAuditBatch: 4, SweepBudget: 3, CompactBudget: 2},
		{MaxGuilds: 4, MaxMembers: 10, MaxTransactions: 12, MaxAuditBatch: 0, SweepBudget: 3, CompactBudget: 2},
		{MaxGuilds: 4, MaxMembers: 10, MaxTransactions: 12, MaxAuditBatch: 4, SweepBudget: 0, CompactBudget: 2},
		{MaxGuilds: 4, MaxMembers: 10, MaxTransactions: 12, MaxAuditBatch: 4, SweepBudget: 3, CompactBudget: 0},
		{MaxGuilds: 4, MaxMembers: -1, MaxTransactions: 12, MaxAuditBatch: 4, SweepBudget: 3, CompactBudget: 2},
	}
	for i, cfg := range invalid {
		if err := b.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := b.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := b.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
}

func TestConfigureAppliesBoundsAndKeepsState(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	mustAuditTransaction(t, b, "tx-1", false)
	tight := impl.Config{
		MaxGuilds:       1,
		MaxMembers:      3,
		MaxTransactions: 2,
		MaxAuditBatch:   1,
		SweepBudget:     1,
		CompactBudget:   1,
	}
	if err := b.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := b.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := b.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	if member, ok := b.Member("m-1"); !ok || member.GuildID != "g-1" {
		t.Fatalf("Member(m-1) = %+v/%v, want the registered member", member, ok)
	}
	if tx, ok := b.Transaction("tx-1"); !ok || tx.State != impl.StateClean {
		t.Fatalf("Transaction(tx-1) = %+v/%v, want the clean record", tx, ok)
	}
	if _, ok := b.AuditOf("tx-1"); !ok {
		t.Fatal("AuditOf(tx-1) disappeared after reconfiguration")
	}
	mustRegisterMember(t, b, "m-2", "g-1")
	if _, err := b.RegisterMember("m-3", "g-2"); !errors.Is(err, impl.ErrGuildLimit) {
		t.Fatalf("RegisterMember in a new guild = %v, want ErrGuildLimit", err)
	}
	mustRecordTransaction(t, b, "tx-2", "m-1", impl.KindWithdraw, 5)
	if _, err := b.RecordTransaction("tx-3", "m-1", impl.KindDeposit, 1); !errors.Is(err, impl.ErrTransactionLimit) {
		t.Fatalf("RecordTransaction past the transaction budget = %v, want ErrTransactionLimit", err)
	}
	mustAuditTransaction(t, b, "tx-2", true)
	if got := b.PendingTransactions("g-1"); got != 0 {
		t.Fatalf("PendingTransactions(g-1) = %d, want 0", got)
	}
}

func TestRegisterMemberIndexesGuild(t *testing.T) {
	b := newGuildAudit(t)
	first := mustRegisterMember(t, b, "m-1", "g-1")
	second := mustRegisterMember(t, b, "m-2", "g-1")
	third := mustRegisterMember(t, b, "m-3", "g-2")
	if first.Sequence != 1 || second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("member sequences = %d/%d/%d, want 1/2/3", first.Sequence, second.Sequence, third.Sequence)
	}
	if got := b.MemberCount("g-1"); got != 2 {
		t.Fatalf("MemberCount(g-1) = %d, want 2", got)
	}
	if got := b.MemberCount("g-2"); got != 1 {
		t.Fatalf("MemberCount(g-2) = %d, want 1", got)
	}
	if got := b.GuildCount(); got != 2 {
		t.Fatalf("GuildCount() = %d, want 2", got)
	}
	guilds := b.Guilds()
	if len(guilds) != 2 || guilds[0] != "g-1" || guilds[1] != "g-2" {
		t.Fatalf("Guilds() = %+v, want g-1 then g-2", guilds)
	}
	members := b.GuildMembers("g-1")
	if len(members) != 2 || members[0].MemberID != "m-1" || members[1].MemberID != "m-2" {
		t.Fatalf("GuildMembers(g-1) = %+v, want m-1 then m-2", members)
	}
	if stored, ok := b.Member("m-2"); !ok || stored.GuildID != "g-1" {
		t.Fatalf("Member(m-2) = %+v/%v, want m-2 in g-1", stored, ok)
	}
	if _, err := b.RegisterMember("m-1", "g-2"); !errors.Is(err, impl.ErrMemberExists) {
		t.Fatalf("duplicate RegisterMember = %v, want ErrMemberExists", err)
	}
	if _, err := b.RegisterMember("", "g-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterMember with an empty member = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.RegisterMember("m-4", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterMember with an empty guild = %v, want ErrInvalidArgument", err)
	}
	if got := b.Stats().Members; got != 3 {
		t.Fatalf("Members = %d, want 3", got)
	}
}

func TestRegisterMemberRejectsInvalidAndLimits(t *testing.T) {
	cfg := impl.Config{
		MaxGuilds:       1,
		MaxMembers:      2,
		MaxTransactions: 5,
		MaxAuditBatch:   2,
		SweepBudget:     1,
		CompactBudget:   1,
	}
	b := impl.NewGuildBankAudit(cfg)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRegisterMember(t, b, "m-2", "g-1")
	if _, err := b.RegisterMember("m-3", "g-1"); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("RegisterMember past the member budget = %v, want ErrMemberLimit", err)
	}
	if got := b.Stats().Members; got != 2 {
		t.Fatalf("Members = %d, want 2", got)
	}
	if got := b.GuildCount(); got != 1 {
		t.Fatalf("GuildCount() = %d, want 1", got)
	}
	wideMembers := cfg
	wideMembers.MaxMembers = 5
	guildBound := impl.NewGuildBankAudit(wideMembers)
	mustRegisterMember(t, guildBound, "m-1", "g-1")
	mustRegisterMember(t, guildBound, "m-2", "g-1")
	if _, err := guildBound.RegisterMember("m-3", "g-2"); !errors.Is(err, impl.ErrGuildLimit) {
		t.Fatalf("RegisterMember in a new guild = %v, want ErrGuildLimit", err)
	}
	if got := guildBound.GuildCount(); got != 1 {
		t.Fatalf("GuildCount() after rejected guild = %d, want 1", got)
	}
}

func TestRecordTransactionIndexesMemberAndGuild(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRegisterMember(t, b, "m-2", "g-1")
	first := mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 100)
	if first.TxID != "tx-1" || first.MemberID != "m-1" || first.GuildID != "g-1" {
		t.Fatalf("first transaction = %+v, want tx-1 by m-1 in g-1", first)
	}
	if first.Kind != impl.KindDeposit || first.Amount != 100 || first.State != impl.StatePending {
		t.Fatalf("first transaction = %+v, want a pending deposit of 100", first)
	}
	if first.Sequence != 3 || first.AuditSequence != 0 {
		t.Fatalf("first transaction = %+v, want sequence 3 without an audit", first)
	}
	mustRecordTransaction(t, b, "tx-2", "m-2", impl.KindWithdraw, 40)
	mustRecordTransaction(t, b, "tx-3", "m-1", impl.KindDeposit, 5)
	if stored, ok := b.Transaction("tx-1"); !ok || stored.Amount != 100 {
		t.Fatalf("Transaction(tx-1) = %+v/%v, want amount 100", stored, ok)
	}
	mine := b.TransactionsOf("m-1")
	if len(mine) != 2 || mine[0].TxID != "tx-1" || mine[1].TxID != "tx-3" {
		t.Fatalf("TransactionsOf(m-1) = %+v, want tx-1 then tx-3", mine)
	}
	guild := b.TransactionsInGuild("g-1")
	if len(guild) != 3 || guild[0].TxID != "tx-1" || guild[1].TxID != "tx-2" || guild[2].TxID != "tx-3" {
		t.Fatalf("TransactionsInGuild(g-1) = %+v, want tx-1, tx-2 then tx-3", guild)
	}
	if got := b.PendingTransactions("g-1"); got != 3 {
		t.Fatalf("PendingTransactions(g-1) = %d, want 3", got)
	}
	if member, ok := b.Member("m-1"); !ok || member.Transactions != 2 {
		t.Fatalf("Member(m-1) = %+v/%v, want two transactions", member, ok)
	}
	stats := b.Stats()
	if stats.Guilds != 1 || stats.Members != 2 || stats.Transactions != 3 || stats.Pending != 3 {
		t.Fatalf("Stats() = %+v, want three pending transactions over two members", stats)
	}
}

func TestRecordTransactionRejectsInvalid(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	if _, err := b.RecordTransaction("tx-1", "m-1", impl.KindDeposit, 10); !errors.Is(err, impl.ErrTransactionExists) {
		t.Fatalf("duplicate RecordTransaction = %v, want ErrTransactionExists", err)
	}
	if _, err := b.RecordTransaction("", "m-1", impl.KindDeposit, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RecordTransaction with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.RecordTransaction("tx-2", "", impl.KindDeposit, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RecordTransaction with an empty member = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.RecordTransaction("tx-2", "m-ghost", impl.KindDeposit, 1); !errors.Is(err, impl.ErrMemberMissing) {
		t.Fatalf("RecordTransaction for an unknown member = %v, want ErrMemberMissing", err)
	}
	if _, err := b.RecordTransaction("tx-2", "m-1", "transfer", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RecordTransaction with an unknown kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.RecordTransaction("tx-2", "m-1", impl.KindDeposit, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RecordTransaction with a zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.RecordTransaction("tx-2", "m-1", impl.KindWithdraw, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RecordTransaction with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if got := b.PendingTransactions("g-1"); got != 1 {
		t.Fatalf("PendingTransactions(g-1) after rejected records = %d, want 1", got)
	}
	if got := b.Stats().Transactions; got != 1 {
		t.Fatalf("Transactions after rejected records = %d, want 1", got)
	}
}

func TestAuditMarksTransactionAndCounts(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 100)
	receipt := mustAuditTransaction(t, b, "tx-1", false)
	if receipt.TxID != "tx-1" || receipt.MemberID != "m-1" || receipt.GuildID != "g-1" {
		t.Fatalf("Audit(tx-1) = %+v, want tx-1 by m-1 in g-1", receipt)
	}
	if receipt.Flagged || receipt.Amount != 100 || receipt.Sequence != 3 || receipt.AuditOrder != 1 {
		t.Fatalf("Audit(tx-1) = %+v, want a clean audit of 100 at sequence 3 order 1", receipt)
	}
	stored, ok := b.Transaction("tx-1")
	if !ok || stored.State != impl.StateClean || stored.AuditSequence != 3 {
		t.Fatalf("Transaction(tx-1) = %+v/%v, want the clean audited record", stored, ok)
	}
	record, ok := b.AuditOf("tx-1")
	if !ok || record.Flagged || record.Amount != 100 || record.Kind != impl.KindDeposit || record.AuditOrder != 1 {
		t.Fatalf("AuditOf(tx-1) = %+v/%v, want the clean audit", record, ok)
	}
	if got := b.AuditsOf("m-1"); len(got) != 1 || got[0].TxID != "tx-1" {
		t.Fatalf("AuditsOf(m-1) = %+v, want tx-1", got)
	}
	if got := b.AuditsInGuild("g-1"); len(got) != 1 || got[0].TxID != "tx-1" {
		t.Fatalf("AuditsInGuild(g-1) = %+v, want tx-1", got)
	}
	if member, ok := b.Member("m-1"); !ok || member.Audits != 1 || member.Flagged != 0 {
		t.Fatalf("Member(m-1) = %+v/%v, want one clean audit", member, ok)
	}
	if got := b.MemberAuditCount("m-1"); got != 1 {
		t.Fatalf("MemberAuditCount(m-1) = %d, want 1", got)
	}
	if got := b.GuildAuditCount("g-1"); got != 1 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 1", got)
	}
	if got := b.GuildFlagCount("g-1"); got != 0 {
		t.Fatalf("GuildFlagCount(g-1) = %d, want 0", got)
	}
	if got := b.GuildAuditedAmount("g-1"); got != 100 {
		t.Fatalf("GuildAuditedAmount(g-1) = %d, want 100", got)
	}
	if got := b.PendingTransactions("g-1"); got != 0 {
		t.Fatalf("PendingTransactions(g-1) = %d, want 0", got)
	}
	mustRegisterMember(t, b, "m-2", "g-1")
	mustRecordTransaction(t, b, "tx-2", "m-2", impl.KindWithdraw, 40)
	flagged := mustAuditTransaction(t, b, "tx-2", true)
	if !flagged.Flagged || flagged.AuditOrder != 2 || flagged.Sequence != 6 {
		t.Fatalf("Audit(tx-2) = %+v, want a flagged audit at sequence 6 order 2", flagged)
	}
	if member, ok := b.Member("m-2"); !ok || member.Audits != 1 || member.Flagged != 1 {
		t.Fatalf("Member(m-2) = %+v/%v, want one flagged audit", member, ok)
	}
	if got := b.GuildAuditCount("g-1"); got != 2 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 2", got)
	}
	if got := b.GuildFlagCount("g-1"); got != 1 {
		t.Fatalf("GuildFlagCount(g-1) = %d, want 1", got)
	}
	if got := b.GuildAuditedAmount("g-1"); got != 140 {
		t.Fatalf("GuildAuditedAmount(g-1) = %d, want 140", got)
	}
	stats := b.Stats()
	if stats.AuditsTotal != 2 || stats.FlaggedTotal != 1 || stats.AmountAudited != 140 {
		t.Fatalf("Stats() = %+v, want two audits with one flagged worth 140", stats)
	}
}

func TestAuditRejectsUnknownAndRepeated(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	mustAuditTransaction(t, b, "tx-1", false)
	if _, err := b.Audit("tx-1", true); !errors.Is(err, impl.ErrAlreadyAudited) {
		t.Fatalf("repeated Audit = %v, want ErrAlreadyAudited", err)
	}
	if _, err := b.Audit("", false); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Audit with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.Audit("tx-ghost", false); !errors.Is(err, impl.ErrTransactionMissing) {
		t.Fatalf("Audit of an unknown transaction = %v, want ErrTransactionMissing", err)
	}
	if got := b.GuildAuditCount("g-1"); got != 1 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 1", got)
	}
	if got := b.AuditsInGuild("g-1"); len(got) != 1 {
		t.Fatalf("AuditsInGuild(g-1) = %+v, want one audit", got)
	}
}

func TestAuditBatchIsAtomic(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 100)
	mustRecordTransaction(t, b, "tx-2", "m-1", impl.KindDeposit, 40)
	mustRecordTransaction(t, b, "tx-3", "m-1", impl.KindWithdraw, 5)
	if _, err := b.AuditBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AuditBatch(empty) = %v, want ErrInvalidArgument", err)
	}
	over := make([]impl.AuditRequest, 5)
	for i := range over {
		over[i] = impl.AuditRequest{TxID: "tx-1"}
	}
	if _, err := b.AuditBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized AuditBatch = %v, want ErrBatchBudget", err)
	}
	if _, err := b.AuditBatch([]impl.AuditRequest{{TxID: "tx-1"}, {TxID: "tx-1"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AuditBatch with a repeated transaction = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.AuditBatch([]impl.AuditRequest{{TxID: "tx-1"}, {TxID: "tx-ghost"}}); !errors.Is(err, impl.ErrTransactionMissing) {
		t.Fatalf("AuditBatch with an unknown transaction = %v, want ErrTransactionMissing", err)
	}
	if got := b.PendingTransactions("g-1"); got != 3 {
		t.Fatalf("PendingTransactions after rejected batches = %d, want 3", got)
	}
	report, err := b.AuditBatch([]impl.AuditRequest{
		{TxID: "tx-1", Flagged: true},
		{TxID: "tx-2"},
	})
	if err != nil {
		t.Fatalf("AuditBatch(valid): %v", err)
	}
	if report.Applied != 2 || report.Clean != 1 || report.Flagged != 1 || report.Amount != 140 {
		t.Fatalf("AuditBatch(valid) = %+v, want two applied worth 140", report)
	}
	if tx, ok := b.Transaction("tx-1"); !ok || tx.State != impl.StateFlagged {
		t.Fatalf("Transaction(tx-1) after batch = %+v/%v, want flagged", tx, ok)
	}
	if tx, ok := b.Transaction("tx-2"); !ok || tx.State != impl.StateClean {
		t.Fatalf("Transaction(tx-2) after batch = %+v/%v, want clean", tx, ok)
	}
	if tx, ok := b.Transaction("tx-3"); !ok || tx.State != impl.StatePending {
		t.Fatalf("Transaction(tx-3) after batch = %+v/%v, want pending", tx, ok)
	}
	if _, err := b.AuditBatch([]impl.AuditRequest{{TxID: "tx-1"}}); !errors.Is(err, impl.ErrAlreadyAudited) {
		t.Fatalf("AuditBatch over an audited transaction = %v, want ErrAlreadyAudited", err)
	}
	if got := b.GuildAuditCount("g-1"); got != 2 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 2", got)
	}
}

func TestSweepAuditsPendingWithinBudget(t *testing.T) {
	cfg := guildTestConfig()
	cfg.SweepBudget = 2
	b := impl.NewGuildBankAudit(cfg)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	mustRecordTransaction(t, b, "tx-2", "m-1", impl.KindDeposit, 20)
	mustRecordTransaction(t, b, "tx-3", "m-1", impl.KindWithdraw, 30)
	first, err := b.Sweep("g-1")
	if err != nil {
		t.Fatalf("Sweep(first): %v", err)
	}
	if first.GuildID != "g-1" || first.Examined != 2 || first.Audited != 2 || first.Flagged != 0 {
		t.Fatalf("first sweep = %+v, want two clean audits", first)
	}
	if first.Pending != 1 || first.BudgetLeft != 0 {
		t.Fatalf("first sweep = %+v, want one pending and no budget left", first)
	}
	if tx, ok := b.Transaction("tx-1"); !ok || tx.State != impl.StateClean {
		t.Fatalf("Transaction(tx-1) after sweep = %+v/%v, want clean", tx, ok)
	}
	if tx, ok := b.Transaction("tx-2"); !ok || tx.State != impl.StateClean {
		t.Fatalf("Transaction(tx-2) after sweep = %+v/%v, want clean", tx, ok)
	}
	if tx, ok := b.Transaction("tx-3"); !ok || tx.State != impl.StatePending {
		t.Fatalf("Transaction(tx-3) after sweep = %+v/%v, want pending", tx, ok)
	}
	second, err := b.Sweep("g-1")
	if err != nil {
		t.Fatalf("Sweep(second): %v", err)
	}
	if second.Examined != 1 || second.Audited != 1 || second.Pending != 0 || second.BudgetLeft != 1 {
		t.Fatalf("second sweep = %+v, want the last transaction audited", second)
	}
	third, err := b.Sweep("g-1")
	if err != nil {
		t.Fatalf("Sweep(third): %v", err)
	}
	if third.Examined != 0 || third.Audited != 0 || third.Pending != 0 {
		t.Fatalf("third sweep = %+v, want an empty pass", third)
	}
	if _, err := b.Sweep("g-ghost"); !errors.Is(err, impl.ErrGuildMissing) {
		t.Fatalf("Sweep(unknown guild) = %v, want ErrGuildMissing", err)
	}
	if got := b.GuildAuditCount("g-1"); got != 3 {
		t.Fatalf("GuildAuditCount(g-1) = %d, want 3", got)
	}
}

func TestTransactionCapacityLimits(t *testing.T) {
	cfg := guildTestConfig()
	cfg.MaxTransactions = 2
	b := impl.NewGuildBankAudit(cfg)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	mustRecordTransaction(t, b, "tx-2", "m-1", impl.KindDeposit, 20)
	if _, err := b.RecordTransaction("tx-3", "m-1", impl.KindDeposit, 30); !errors.Is(err, impl.ErrTransactionLimit) {
		t.Fatalf("RecordTransaction past the transaction budget = %v, want ErrTransactionLimit", err)
	}
	if got := b.PendingTransactions("g-1"); got != 2 {
		t.Fatalf("PendingTransactions(g-1) = %d, want 2", got)
	}
	if got := b.Stats().Transactions; got != 2 {
		t.Fatalf("Transactions = %d, want 2", got)
	}
}

func TestCompactRemovesAuditedWithinBudget(t *testing.T) {
	cfg := guildTestConfig()
	cfg.CompactBudget = 1
	b := impl.NewGuildBankAudit(cfg)
	mustRegisterMember(t, b, "m-1", "g-1")
	mustRecordTransaction(t, b, "tx-1", "m-1", impl.KindDeposit, 10)
	mustRecordTransaction(t, b, "tx-2", "m-1", impl.KindWithdraw, 20)
	mustRecordTransaction(t, b, "tx-3", "m-1", impl.KindDeposit, 30)
	mustAuditTransaction(t, b, "tx-1", false)
	mustAuditTransaction(t, b, "tx-2", true)
	first, err := b.Compact()
	if err != nil {
		t.Fatalf("Compact(first): %v", err)
	}
	if first.Removed != 1 || first.Remaining != 1 {
		t.Fatalf("first Compact = %+v, want one removed and one remaining", first)
	}
	if got := b.LastCompact(); got != first {
		t.Fatalf("LastCompact() = %+v, want the first pass", got)
	}
	if _, ok := b.Transaction("tx-1"); ok {
		t.Fatal("Transaction(tx-1) survived the first compaction pass")
	}
	mine := b.TransactionsOf("m-1")
	if len(mine) != 2 || mine[0].TxID != "tx-2" || mine[1].TxID != "tx-3" {
		t.Fatalf("TransactionsOf(m-1) after first compact = %+v, want tx-2 then tx-3", mine)
	}
	if got := b.PendingTransactions("g-1"); got != 1 {
		t.Fatalf("PendingTransactions(g-1) after first compact = %d, want 1", got)
	}
	if _, ok := b.AuditOf("tx-1"); !ok {
		t.Fatal("AuditOf(tx-1) disappeared with its live transaction")
	}
	if got := b.AuditsOf("m-1"); len(got) != 2 {
		t.Fatalf("AuditsOf(m-1) after first compact = %+v, want two records", got)
	}
	if member, ok := b.Member("m-1"); !ok || member.Transactions != 2 {
		t.Fatalf("Member(m-1) after first compact = %+v/%v, want two live transactions", member, ok)
	}
	stats := b.Stats()
	if stats.Transactions != 2 || stats.Audited != 1 || stats.Flagged != 1 || stats.AuditsTotal != 2 {
		t.Fatalf("Stats() after first compact = %+v, want one live audit of each verdict", stats)
	}
	second, err := b.Compact()
	if err != nil {
		t.Fatalf("Compact(second): %v", err)
	}
	if second.Removed != 1 || second.Remaining != 0 {
		t.Fatalf("second Compact = %+v, want the last audited record removed", second)
	}
	if got := b.Stats().Transactions; got != 1 {
		t.Fatalf("Transactions after second compact = %d, want 1", got)
	}
	third, err := b.Compact()
	if err != nil {
		t.Fatalf("Compact(third): %v", err)
	}
	if third.Removed != 0 || third.Remaining != 0 {
		t.Fatalf("third Compact = %+v, want an empty pass", third)
	}
	if got := b.Stats().Reclaimed; got != 2 {
		t.Fatalf("Reclaimed = %d, want 2", got)
	}
}

func TestSnapshotRestorePreservesAudits(t *testing.T) {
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
	if _, err := b.Sweep("g-2"); err != nil {
		t.Fatalf("Sweep(g-2): %v", err)
	}
	if report, err := b.Compact(); err != nil || report.Removed != 1 {
		t.Fatalf("Compact before snapshot = %+v/%v, want one removed", report, err)
	}
	sequence := b.Sequence()
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewGuildBankAudit(impl.Config{
		MaxGuilds:       1,
		MaxMembers:      1,
		MaxTransactions: 1,
		MaxAuditBatch:   1,
		SweepBudget:     1,
		CompactBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Sequence(); got != sequence {
		t.Fatalf("Sequence() after restore = %d, want %d", got, sequence)
	}
	if got := fresh.GuildCount(); got != 2 {
		t.Fatalf("GuildCount() after restore = %d, want 2", got)
	}
	if _, ok := fresh.Member("m-1"); !ok {
		t.Fatal("Member(m-1) disappeared across the snapshot")
	}
	if _, ok := fresh.Transaction("tx-1"); ok {
		t.Fatal("Transaction(tx-1) reappeared after its compaction")
	}
	if tx, ok := fresh.Transaction("tx-2"); !ok || tx.State != impl.StateFlagged {
		t.Fatalf("Transaction(tx-2) after restore = %+v/%v, want the flagged record", tx, ok)
	}
	if tx, ok := fresh.Transaction("tx-3"); !ok || tx.State != impl.StateClean {
		t.Fatalf("Transaction(tx-3) after restore = %+v/%v, want the clean record", tx, ok)
	}
	if _, ok := fresh.AuditOf("tx-1"); !ok {
		t.Fatal("AuditOf(tx-1) disappeared across the snapshot")
	}
	if got := fresh.PendingTransactions("g-1"); got != 0 {
		t.Fatalf("PendingTransactions(g-1) after restore = %d, want 0", got)
	}
	if got := fresh.GuildAuditCount("g-1"); got != 2 {
		t.Fatalf("GuildAuditCount(g-1) after restore = %d, want 2", got)
	}
	if got := fresh.GuildFlagCount("g-1"); got != 1 {
		t.Fatalf("GuildFlagCount(g-1) after restore = %d, want 1", got)
	}
	if got := fresh.GuildAuditedAmount("g-1"); got != 130 {
		t.Fatalf("GuildAuditedAmount(g-1) after restore = %d, want 130", got)
	}
	if got := fresh.GuildAuditCount("g-2"); got != 1 {
		t.Fatalf("GuildAuditCount(g-2) after restore = %d, want 1", got)
	}
	if got := fresh.GuildAuditedAmount("g-2"); got != 50 {
		t.Fatalf("GuildAuditedAmount(g-2) after restore = %d, want 50", got)
	}
	if got := fresh.Stats().Transactions; got != 2 {
		t.Fatalf("Transactions after restore = %d, want 2", got)
	}
	if got := fresh.Stats().AuditsTotal; got != 3 {
		t.Fatalf("AuditsTotal after restore = %d, want 3", got)
	}
	mustRecordTransaction(t, fresh, "tx-4", "m-2", impl.KindDeposit, 70)
	mustAuditTransaction(t, fresh, "tx-4", false)
	if got := fresh.GuildAuditCount("g-2"); got != 2 {
		t.Fatalf("GuildAuditCount(g-2) after new audit = %d, want 2", got)
	}
	if got := fresh.GuildAuditedAmount("g-2"); got != 120 {
		t.Fatalf("GuildAuditedAmount(g-2) after new audit = %d, want 120", got)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.Stats().Transactions; got != 3 {
		t.Fatalf("Transactions after rejected restore = %d, want 3", got)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.GuildAuditCount("g-2"); got != 2 {
		t.Fatalf("GuildAuditCount(g-2) after rejected restores = %d, want 2", got)
	}
}

func TestConcurrentAuditDistinctTransactions(t *testing.T) {
	b := newGuildAudit(t)
	mustRegisterMember(t, b, "m-1", "g-1")
	const count = 6
	for i := 0; i < count; i++ {
		mustRecordTransaction(t, b, fmt.Sprintf("tx-%d", i), "m-1", impl.KindDeposit, 10)
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			receipt, err := b.Audit(fmt.Sprintf("tx-%d", index), index%2 == 0)
			if err != nil {
				failures <- fmt.Errorf("Audit(tx-%d): %w", index, err)
				return
			}
			if receipt.Amount != 10 || receipt.Flagged != (index%2 == 0) {
				failures <- fmt.Errorf("Audit(tx-%d) = %+v, want amount ten with the requested verdict", index, receipt)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent audit: %v", err)
	}
	if got := b.GuildAuditCount("g-1"); got != count {
		t.Fatalf("GuildAuditCount(g-1) = %d, want %d", got, count)
	}
	if got := b.GuildFlagCount("g-1"); got != 3 {
		t.Fatalf("GuildFlagCount(g-1) = %d, want 3", got)
	}
	if got := b.GuildAuditedAmount("g-1"); got != 60 {
		t.Fatalf("GuildAuditedAmount(g-1) = %d, want 60", got)
	}
	if got := b.PendingTransactions("g-1"); got != 0 {
		t.Fatalf("PendingTransactions(g-1) = %d, want 0", got)
	}
	if got := b.Stats().AuditsTotal; got != count {
		t.Fatalf("AuditsTotal = %d, want %d", got, count)
	}
	if got := len(b.AuditsInGuild("g-1")); got != count {
		t.Fatalf("AuditsInGuild(g-1) has %d records, want %d", got, count)
	}
}
