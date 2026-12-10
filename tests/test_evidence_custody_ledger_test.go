package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-evidence-custody-ledger"
)

func testCustodyConfig() impl.Config {
	return impl.Config{
		MaxItems:   8,
		OfficerCap: 4,
		SealDepth:  2,
		SealBudget: 4,
	}
}

func newTestCustodyLedger(t *testing.T, cfg impl.Config) *impl.CustodyLedger {
	t.Helper()
	return impl.NewCustodyLedger(cfg)
}

func registerTestOfficer(t *testing.T, ledger *impl.CustodyLedger, officerID string) impl.Officer {
	t.Helper()
	officer, err := ledger.RegisterOfficer(officerID)
	if err != nil {
		t.Fatalf("RegisterOfficer(%s): %v", officerID, err)
	}
	return officer
}

func intakeTestItem(t *testing.T, ledger *impl.CustodyLedger, itemID, officerID string) impl.CustodyItem {
	t.Helper()
	item, err := ledger.Intake(itemID, officerID)
	if err != nil {
		t.Fatalf("Intake(%s, %s): %v", itemID, officerID, err)
	}
	return item
}

func transferTestItem(t *testing.T, ledger *impl.CustodyLedger, itemID, toOfficer string) impl.TransferReceipt {
	t.Helper()
	receipt, err := ledger.Transfer(itemID, toOfficer)
	if err != nil {
		t.Fatalf("Transfer(%s, %s): %v", itemID, toOfficer, err)
	}
	return receipt
}

func TestNewCustodyLedgerStartsEmpty(t *testing.T) {
	cfg := testCustodyConfig()
	ledger := newTestCustodyLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.ItemCount(); got != 0 {
		t.Fatalf("ItemCount() = %d, want no items", got)
	}
	if got := ledger.OfficerCount(); got != 0 {
		t.Fatalf("OfficerCount() = %d, want no officers", got)
	}
	if got := ledger.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() = %d, want no open tickets", got)
	}
	if _, ok := ledger.Item("item-1"); ok {
		t.Fatal("Item(item-1) reported an item that was never intaken")
	}
	if got := ledger.Items(); len(got) != 0 {
		t.Fatalf("Items() = %+v, want no items", got)
	}
	if _, ok := ledger.Officer("o-a"); ok {
		t.Fatal("Officer(o-a) reported an officer that was never registered")
	}
	if got := ledger.Officers(); len(got) != 0 {
		t.Fatalf("Officers() = %+v, want no officers", got)
	}
	if got := ledger.Holders("item-1"); len(got) != 0 {
		t.Fatalf("Holders(item-1) = %+v, want no holders", got)
	}
	if _, err := ledger.Chain("item-1"); !errors.Is(err, impl.ErrItemMissing) {
		t.Fatalf("Chain(item-1) = %v, want ErrItemMissing", err)
	}
	if stats := ledger.Stats(); stats.Items != 0 || stats.Officers != 0 || stats.Transfers != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh ledger", stats)
	}
	audit, err := ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Items != 0 || audit.Officers != 0 || audit.ActiveOfficers != 0 || audit.Orphaned != 0 || audit.ChainSteps != 0 {
		t.Fatalf("Audit() = %+v, want an empty ledger", audit)
	}
	officer := registerTestOfficer(t, ledger, "o-a")
	if !officer.Active || officer.OfficerID != "o-a" {
		t.Fatalf("RegisterOfficer = %+v, want an active officer", officer)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one registration", got)
	}
	if got := ledger.OfficerCount(); got != 1 {
		t.Fatalf("OfficerCount() = %d, want 1", got)
	}
	item := intakeTestItem(t, ledger, "item-1", "o-a")
	if item.Holder != "o-a" || item.Sealed || item.Orphaned || item.Revision != 1 || item.Generation != 2 {
		t.Fatalf("Intake = %+v, want an unsealed item held by o-a at revision 1", item)
	}
	if got := ledger.ItemCount(); got != 1 {
		t.Fatalf("ItemCount() = %d, want 1", got)
	}
	if got := ledger.Holders("item-1"); len(got) != 1 || got[0] != "o-a" {
		t.Fatalf("Holders(item-1) = %+v, want o-a", got)
	}
	chain, err := ledger.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	if len(chain) != 1 || chain[0].Action != impl.CustodyIntake || chain[0].From != "" || chain[0].To != "o-a" {
		t.Fatalf("Chain(item-1) = %+v, want the intake step into o-a", chain)
	}
	if stats := ledger.Stats(); stats.Items != 1 || stats.Officers != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one item and one officer", stats)
	}
	audit, err = ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Items != 1 || audit.Officers != 1 || audit.ActiveOfficers != 1 || audit.Orphaned != 0 || audit.ChainSteps != 1 {
		t.Fatalf("Audit() = %+v, want one item with one chain step", audit)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	wider := impl.Config{MaxItems: 8, OfficerCap: 4, SealDepth: 2, SealBudget: 4}
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	intakeTestItem(t, ledger, "item-1", "o-a")
	tooFewOfficers := wider
	tooFewOfficers.OfficerCap = 1
	if err := ledger.Configure(tooFewOfficers); !errors.Is(err, impl.ErrOfficerLimit) {
		t.Fatalf("Configure below the active officer count = %v, want ErrOfficerLimit", err)
	}
	intakeTestItem(t, ledger, "item-2", "o-a")
	tooFewItems := wider
	tooFewItems.MaxItems = 1
	if err := ledger.Configure(tooFewItems); !errors.Is(err, impl.ErrItemLimit) {
		t.Fatalf("Configure below the item count = %v, want ErrItemLimit", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 4 {
		t.Fatalf("Generation() after rejected configurations = %d, want 4", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCustodyConfig()
	ledger := newTestCustodyLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.Config
	}{
		{"zero items", impl.Config{MaxItems: 0, OfficerCap: 4, SealDepth: 2, SealBudget: 4}},
		{"negative items", impl.Config{MaxItems: -4, OfficerCap: 4, SealDepth: 2, SealBudget: 4}},
		{"zero officers", impl.Config{MaxItems: 4, OfficerCap: 0, SealDepth: 2, SealBudget: 4}},
		{"zero depth", impl.Config{MaxItems: 4, OfficerCap: 4, SealDepth: 0, SealBudget: 4}},
		{"negative depth", impl.Config{MaxItems: 4, OfficerCap: 4, SealDepth: -2, SealBudget: 4}},
		{"zero budget", impl.Config{MaxItems: 4, OfficerCap: 4, SealDepth: 2, SealBudget: 0}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestIntakeAndTransferLifecycle(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	item := intakeTestItem(t, ledger, "item-1", "o-a")
	if item.Holder != "o-a" || item.Revision != 1 {
		t.Fatalf("Intake = %+v, want o-a at revision 1", item)
	}
	moved := transferTestItem(t, ledger, "item-1", "o-b")
	if moved.From != "o-a" || moved.To != "o-b" || moved.ItemID != "item-1" {
		t.Fatalf("Transfer = %+v, want o-a to o-b", moved)
	}
	stored, ok := ledger.Item("item-1")
	if !ok || stored.Holder != "o-b" || stored.Revision != 2 || stored.Sealed || stored.Orphaned {
		t.Fatalf("Item(item-1) = %+v/%v, want o-b at revision 2", stored, ok)
	}
	chain, err := ledger.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	if len(chain) != 2 || chain[1].From != "o-a" || chain[1].To != "o-b" || chain[1].Action != impl.CustodyMove {
		t.Fatalf("Chain(item-1) = %+v, want the intake and transfer steps", chain)
	}
	back := transferTestItem(t, ledger, "item-1", "o-a")
	if back.From != "o-b" || back.To != "o-a" {
		t.Fatalf("second Transfer = %+v, want o-b back to o-a", back)
	}
	stored, ok = ledger.Item("item-1")
	if !ok || stored.Holder != "o-a" || stored.Revision != 3 {
		t.Fatalf("Item(item-1) after the second transfer = %+v/%v, want o-a at revision 3", stored, ok)
	}
	if got := ledger.Stats(); got.Transfers != 2 || got.Items != 1 {
		t.Fatalf("Stats() = %+v, want two transfers", got)
	}
}

func TestSealPreventsFurtherTransfers(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	intakeTestItem(t, ledger, "item-1", "o-a")
	transferTestItem(t, ledger, "item-1", "o-b")
	report, err := ledger.Seal("item-1")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.Examined != 1 || report.Sealed != 1 || report.Folded != 0 || report.BudgetLeft != 3 {
		t.Fatalf("Seal = %+v, want one sealed item with no folded steps", report)
	}
	if report.Generation != 4 {
		t.Fatalf("Seal generation = %d, want 4", report.Generation)
	}
	stored, ok := ledger.Item("item-1")
	if !ok || !stored.Sealed {
		t.Fatalf("Item(item-1) after Seal = %+v/%v, want a sealed item", stored, ok)
	}
	if _, err := ledger.Transfer("item-1", "o-a"); !errors.Is(err, impl.ErrItemSealed) {
		t.Fatalf("Transfer on a sealed item = %v, want ErrItemSealed", err)
	}
	if _, err := ledger.Seal("item-1"); !errors.Is(err, impl.ErrItemSealed) {
		t.Fatalf("repeated Seal = %v, want ErrItemSealed", err)
	}
	chain, err := ledger.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	if len(chain) != 2 {
		t.Fatalf("Chain(item-1) = %+v, want the two handover steps", chain)
	}
	if got := ledger.Stats(); got.Sealed != 1 {
		t.Fatalf("Stats() = %+v, want one sealed item", got)
	}
}

func TestRetireOfficerOrphansItems(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	intakeTestItem(t, ledger, "item-1", "o-a")
	intakeTestItem(t, ledger, "item-2", "o-a")
	transferTestItem(t, ledger, "item-1", "o-b")
	report, err := ledger.RetireOfficer("o-b")
	if err != nil {
		t.Fatalf("RetireOfficer: %v", err)
	}
	if report.OfficerID != "o-b" || report.Items != 1 || report.Orphaned != 1 {
		t.Fatalf("RetireOfficer = %+v, want one orphaned item", report)
	}
	orphaned, ok := ledger.Item("item-1")
	if !ok || orphaned.Holder != "" || !orphaned.Orphaned {
		t.Fatalf("Item(item-1) after retirement = %+v/%v, want an orphaned item", orphaned, ok)
	}
	untouched, ok := ledger.Item("item-2")
	if !ok || untouched.Holder != "o-a" || untouched.Orphaned {
		t.Fatalf("Item(item-2) after retirement = %+v/%v, want it still held by o-a", untouched, ok)
	}
	retired, ok := ledger.Officer("o-b")
	if !ok || retired.Active {
		t.Fatalf("Officer(o-b) = %+v/%v, want a retired officer", retired, ok)
	}
	if _, err := ledger.RetireOfficer("o-b"); !errors.Is(err, impl.ErrOfficerInactive) {
		t.Fatalf("repeated RetireOfficer = %v, want ErrOfficerInactive", err)
	}
	chain, err := ledger.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	if len(chain) != 3 || chain[2].Action != impl.CustodyOrphan || chain[2].To != "" {
		t.Fatalf("Chain(item-1) = %+v, want the intake, transfer and orphan steps", chain)
	}
	audit, err := ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Items != 2 || audit.Orphaned != 1 || audit.ActiveOfficers != 1 {
		t.Fatalf("Audit() = %+v, want one orphaned item", audit)
	}
	if stats := ledger.Stats(); stats.Retirements != 1 || stats.Orphaned != 1 {
		t.Fatalf("Stats() = %+v, want one retirement and one orphaned item", stats)
	}
}

func TestTwoPhaseTransferCommitAndAbort(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	intakeTestItem(t, ledger, "item-1", "o-a")
	ticket, err := ledger.BeginTransfer("item-1", "o-b")
	if err != nil {
		t.Fatalf("BeginTransfer: %v", err)
	}
	if ticket.TicketID == "" || ticket.ItemID != "item-1" || ticket.From != "o-a" || ticket.To != "o-b" || ticket.Revision != 1 {
		t.Fatalf("BeginTransfer = %+v, want an open ticket from o-a to o-b at revision 1", ticket)
	}
	if got := ledger.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() = %d, want 1", got)
	}
	stored, _ := ledger.Item("item-1")
	if stored.Holder != "o-a" {
		t.Fatalf("Item(item-1) before the commit is held by %q, want o-a", stored.Holder)
	}
	receipt, err := ledger.CommitTransfer(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitTransfer: %v", err)
	}
	if receipt.From != "o-a" || receipt.To != "o-b" || receipt.ItemID != "item-1" {
		t.Fatalf("CommitTransfer = %+v, want o-a to o-b", receipt)
	}
	if got := ledger.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the commit = %d, want 0", got)
	}
	stored, _ = ledger.Item("item-1")
	if stored.Holder != "o-b" {
		t.Fatalf("Item(item-1) after the commit is held by %q, want o-b", stored.Holder)
	}
	second, err := ledger.BeginTransfer("item-1", "o-a")
	if err != nil {
		t.Fatalf("BeginTransfer for the abort: %v", err)
	}
	if err := ledger.AbortTransfer(second.TicketID); err != nil {
		t.Fatalf("AbortTransfer: %v", err)
	}
	if got := ledger.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the abort = %d, want 0", got)
	}
	stored, _ = ledger.Item("item-1")
	if stored.Holder != "o-b" {
		t.Fatalf("Item(item-1) after the abort is held by %q, want o-b", stored.Holder)
	}
	chain, err := ledger.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	if len(chain) != 2 {
		t.Fatalf("Chain(item-1) = %+v, want the intake and committed transfer steps", chain)
	}
	if stats := ledger.Stats(); stats.Transfers != 1 {
		t.Fatalf("Stats() = %+v, want one committed transfer", stats)
	}
}

func TestRegisterAndIntakeRejectsInvalid(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	if _, err := ledger.RegisterOfficer(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterOfficer with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	registerTestOfficer(t, ledger, "o-a")
	if _, err := ledger.RegisterOfficer("o-a"); !errors.Is(err, impl.ErrOfficerExists) {
		t.Fatalf("duplicate RegisterOfficer = %v, want ErrOfficerExists", err)
	}
	if _, err := ledger.RetireOfficer("o-x"); !errors.Is(err, impl.ErrOfficerUnknown) {
		t.Fatalf("RetireOfficer on an unknown officer = %v, want ErrOfficerUnknown", err)
	}
	if _, err := ledger.Intake("", "o-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Intake with an empty item = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Intake("item-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Intake with an empty officer = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Intake("item-1", "o-x"); !errors.Is(err, impl.ErrOfficerUnknown) {
		t.Fatalf("Intake with an unknown officer = %v, want ErrOfficerUnknown", err)
	}
	intakeTestItem(t, ledger, "item-1", "o-a")
	if _, err := ledger.Intake("item-1", "o-a"); !errors.Is(err, impl.ErrItemExists) {
		t.Fatalf("duplicate Intake = %v, want ErrItemExists", err)
	}
	if got := ledger.ItemCount(); got != 1 {
		t.Fatalf("ItemCount() after rejected intakes = %d, want 1", got)
	}
	if got := ledger.OfficerCount(); got != 1 {
		t.Fatalf("OfficerCount() after rejected registrations = %d, want 1", got)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after rejections = %d, want 2", got)
	}
	if stats := ledger.Stats(); stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want seven rejections", stats)
	}
}

func TestTransferRejectsInvalidRequests(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	intakeTestItem(t, ledger, "item-1", "o-a")
	intakeTestItem(t, ledger, "item-2", "o-a")
	if _, err := ledger.Seal("item-2"); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := ledger.Transfer("", "o-b"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Transfer with an empty item = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Transfer("item-x", "o-b"); !errors.Is(err, impl.ErrItemMissing) {
		t.Fatalf("Transfer of an unknown item = %v, want ErrItemMissing", err)
	}
	if _, err := ledger.Transfer("item-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Transfer to an empty officer = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Transfer("item-1", "o-x"); !errors.Is(err, impl.ErrOfficerUnknown) {
		t.Fatalf("Transfer to an unknown officer = %v, want ErrOfficerUnknown", err)
	}
	if _, err := ledger.Transfer("item-1", "o-a"); !errors.Is(err, impl.ErrSameHolder) {
		t.Fatalf("Transfer to the current holder = %v, want ErrSameHolder", err)
	}
	if _, err := ledger.Transfer("item-2", "o-b"); !errors.Is(err, impl.ErrItemSealed) {
		t.Fatalf("Transfer of a sealed item = %v, want ErrItemSealed", err)
	}
	stored, ok := ledger.Item("item-1")
	if !ok || stored.Holder != "o-a" {
		t.Fatalf("Item(item-1) after rejected transfers = %+v/%v, want it held by o-a", stored, ok)
	}
	chain, err := ledger.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	if len(chain) != 1 {
		t.Fatalf("Chain(item-1) = %+v, want only the intake step", chain)
	}
	if stats := ledger.Stats(); stats.Rejected != 6 || stats.Transfers != 0 {
		t.Fatalf("Stats() = %+v, want six rejections and no transfers", stats)
	}
}

func TestItemCapacityEnforced(t *testing.T) {
	cfg := testCustodyConfig()
	cfg.MaxItems = 2
	ledger := newTestCustodyLedger(t, cfg)
	registerTestOfficer(t, ledger, "o-a")
	intakeTestItem(t, ledger, "item-1", "o-a")
	intakeTestItem(t, ledger, "item-2", "o-a")
	if _, err := ledger.Intake("item-3", "o-a"); !errors.Is(err, impl.ErrItemLimit) {
		t.Fatalf("Intake beyond the item capacity = %v, want ErrItemLimit", err)
	}
	if got := ledger.ItemCount(); got != 2 {
		t.Fatalf("ItemCount() = %d, want 2", got)
	}
	wider := cfg
	wider.MaxItems = 3
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	intakeTestItem(t, ledger, "item-3", "o-a")
	if got := ledger.ItemCount(); got != 3 {
		t.Fatalf("ItemCount() after widening = %d, want 3", got)
	}
	if stats := ledger.Stats(); stats.Rejected != 1 || stats.Items != 3 {
		t.Fatalf("Stats() = %+v, want one rejection and three items", stats)
	}
}

func TestOfficerCapacityFreesOnRetirement(t *testing.T) {
	cfg := testCustodyConfig()
	cfg.OfficerCap = 2
	ledger := newTestCustodyLedger(t, cfg)
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	if _, err := ledger.RegisterOfficer("o-c"); !errors.Is(err, impl.ErrOfficerLimit) {
		t.Fatalf("RegisterOfficer beyond the capacity = %v, want ErrOfficerLimit", err)
	}
	if _, err := ledger.RetireOfficer("o-a"); err != nil {
		t.Fatalf("RetireOfficer: %v", err)
	}
	registerTestOfficer(t, ledger, "o-c")
	audit, err := ledger.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Officers != 3 || audit.ActiveOfficers != 2 {
		t.Fatalf("Audit() = %+v, want three registered and two active officers", audit)
	}
	if got := ledger.Officers(); len(got) != 3 {
		t.Fatalf("Officers() = %+v, want all three registered officers", got)
	}
	if got := ledger.OfficerCount(); got != 3 {
		t.Fatalf("OfficerCount() = %d, want 3", got)
	}
}

func TestSealPendingStaysWithinBudget(t *testing.T) {
	cfg := testCustodyConfig()
	cfg.SealBudget = 2
	cfg.SealDepth = 2
	ledger := newTestCustodyLedger(t, cfg)
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	for i := 1; i <= 3; i++ {
		itemID := fmt.Sprintf("item-%d", i)
		intakeTestItem(t, ledger, itemID, "o-a")
		transferTestItem(t, ledger, itemID, "o-b")
		transferTestItem(t, ledger, itemID, "o-a")
	}
	first, err := ledger.SealPending()
	if err != nil {
		t.Fatalf("SealPending: %v", err)
	}
	if first.Examined != 2 || first.Sealed != 2 || first.Folded != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first SealPending = %+v, want two sealed with two folded steps", first)
	}
	if first.Generation != 4 {
		t.Fatalf("first SealPending generation = %d, want 4", first.Generation)
	}
	second, err := ledger.SealPending()
	if err != nil {
		t.Fatalf("second SealPending: %v", err)
	}
	if second.Examined != 1 || second.Sealed != 1 || second.Folded != 1 || second.BudgetLeft != 1 {
		t.Fatalf("second SealPending = %+v, want the last item sealed", second)
	}
	if second.Generation != 5 {
		t.Fatalf("second SealPending generation = %d, want 5", second.Generation)
	}
	empty, err := ledger.SealPending()
	if err != nil {
		t.Fatalf("empty SealPending: %v", err)
	}
	if empty.Examined != 0 || empty.Sealed != 0 || empty.Folded != 0 || empty.BudgetLeft != cfg.SealBudget || empty.Generation != 5 {
		t.Fatalf("empty SealPending = %+v, want no change at generation 5", empty)
	}
	stored, ok := ledger.Item("item-1")
	if !ok || !stored.Sealed {
		t.Fatalf("Item(item-1) = %+v/%v, want a sealed item", stored, ok)
	}
	chain, err := ledger.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	if len(chain) != cfg.SealDepth {
		t.Fatalf("Chain(item-1) = %d steps, want the folded depth %d", len(chain), cfg.SealDepth)
	}
	if stats := ledger.Stats(); stats.Seals != 3 || stats.Sealed != 3 {
		t.Fatalf("Stats() = %+v, want three sealing passes and three sealed items", stats)
	}
}

func TestSnapshotRoundTripKeepsCustody(t *testing.T) {
	cfg := testCustodyConfig()
	ledger := newTestCustodyLedger(t, cfg)
	registerTestOfficer(t, ledger, "o-a")
	registerTestOfficer(t, ledger, "o-b")
	intakeTestItem(t, ledger, "item-1", "o-a")
	transferTestItem(t, ledger, "item-1", "o-b")
	if _, err := ledger.Seal("item-1"); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	intakeTestItem(t, ledger, "item-2", "o-a")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCustodyLedger(impl.Config{MaxItems: 2, OfficerCap: 2, SealDepth: 2, SealBudget: 1})
	registerTestOfficer(t, fresh, "o-a")
	registerTestOfficer(t, fresh, "o-b")
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != ledger.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, ledger.Generation())
	}
	if got := fresh.ItemCount(); got != 2 {
		t.Fatalf("ItemCount() after restore = %d, want 2", got)
	}
	first, ok := fresh.Item("item-1")
	if !ok || first.Holder != "o-b" || !first.Sealed || first.Orphaned {
		t.Fatalf("Item(item-1) after restore = %+v/%v, want a sealed item held by o-b", first, ok)
	}
	second, ok := fresh.Item("item-2")
	if !ok || second.Holder != "o-a" || second.Sealed {
		t.Fatalf("Item(item-2) after restore = %+v/%v, want an unsealed item held by o-a", second, ok)
	}
	chain, err := fresh.Chain("item-1")
	if err != nil {
		t.Fatalf("Chain after restore: %v", err)
	}
	if len(chain) != 2 {
		t.Fatalf("Chain(item-1) after restore = %+v, want the two handover steps", chain)
	}
	moved := transferTestItem(t, fresh, "item-2", "o-b")
	if moved.From != "o-a" || moved.To != "o-b" {
		t.Fatalf("Transfer after restore = %+v, want o-a to o-b", moved)
	}
	if _, err := fresh.Seal("item-2"); err != nil {
		t.Fatalf("Seal after restore: %v", err)
	}
	retired, err := fresh.RetireOfficer("o-a")
	if err != nil {
		t.Fatalf("RetireOfficer after restore: %v", err)
	}
	if retired.Items != 0 || retired.Orphaned != 0 {
		t.Fatalf("RetireOfficer after restore = %+v, want no held items", retired)
	}
	audit, err := fresh.Audit()
	if err != nil {
		t.Fatalf("Audit after restore: %v", err)
	}
	if audit.Items != 2 || audit.Orphaned != 0 || audit.Sealed != 2 || audit.ActiveOfficers != 1 {
		t.Fatalf("Audit() after restore = %+v, want two sealed items and one active officer", audit)
	}
	if stats := fresh.Stats(); stats.Transfers != 2 || stats.Items != 2 {
		t.Fatalf("Stats() after restore = %+v, want two transfers and two items", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newTestCustodyLedger(t, testCustodyConfig())
	registerTestOfficer(t, ledger, "o-a")
	intakeTestItem(t, ledger, "item-1", "o-a")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-custody-chain"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	generation := ledger.Generation()
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := ledger.ItemCount(); got != 1 {
			t.Fatalf("ItemCount() after rejected payload %d = %d, want 1", i, got)
		}
		stored, ok := ledger.Item("item-1")
		if !ok || stored.Holder != "o-a" {
			t.Fatalf("Item(item-1) after rejected payload %d = %+v/%v, want it held by o-a", i, stored, ok)
		}
		if got := ledger.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	intakeTestItem(t, ledger, "item-2", "o-a")
	if got := ledger.ItemCount(); got != 2 {
		t.Fatalf("ItemCount() after the rejected payloads = %d, want 2", got)
	}
	if stats := ledger.Stats(); stats.Rejected != 0 || stats.Items != 2 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live ledger untouched", stats)
	}
}

func TestParallelIntakesDistinctItems(t *testing.T) {
	cfg := testCustodyConfig()
	cfg.MaxItems = 16
	ledger := newTestCustodyLedger(t, cfg)
	registerTestOfficer(t, ledger, "o-a")
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			itemID := fmt.Sprintf("item-%d", index)
			if _, err := ledger.Intake(itemID, "o-a"); err != nil {
				failures <- fmt.Errorf("Intake(%s): %w", itemID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel intake: %v", err)
	}
	if got := ledger.ItemCount(); got != 6 {
		t.Fatalf("ItemCount() = %d, want 6", got)
	}
	seen := make(map[uint64]bool, 6)
	highest := uint64(0)
	for i := 0; i < 6; i++ {
		itemID := fmt.Sprintf("item-%d", i)
		item, ok := ledger.Item(itemID)
		if !ok || item.Holder != "o-a" || item.Sealed {
			t.Fatalf("Item(%s) = %+v/%v, want an unsealed item held by o-a", itemID, item, ok)
		}
		if seen[item.Revision] {
			t.Fatalf("revision %d was handed out twice", item.Revision)
		}
		seen[item.Revision] = true
		if item.Revision > highest {
			highest = item.Revision
		}
		chain, err := ledger.Chain(itemID)
		if err != nil {
			t.Fatalf("Chain(%s): %v", itemID, err)
		}
		if len(chain) != 1 {
			t.Fatalf("Chain(%s) = %+v, want one intake step", itemID, chain)
		}
	}
	if highest != 6 {
		t.Fatalf("highest revision = %d, want 6", highest)
	}
	if stats := ledger.Stats(); stats.Items != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent items", stats)
	}
}
