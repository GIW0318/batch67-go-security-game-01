package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-escrow-trade-ledger"
)

func testLedgerConfig() impl.LedgerConfig {
	return impl.LedgerConfig{
		MaxActiveEscrows: 4,
		MaxAmount:        1000,
		MaxSettleAmount:  500,
	}
}

func openTestEscrow(t *testing.T, l *impl.EscrowLedger, id, payer, payee string, amount int64) impl.Escrow {
	t.Helper()
	escrow, err := l.Open(id, payer, payee, amount)
	if err != nil {
		t.Fatalf("Open(%q) failed: %v", id, err)
	}
	return escrow
}

func TestOpenRecordsEscrowForLaterFunding(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	escrow := openTestEscrow(t, l, "esc-1", "alice", "bob", 250)
	if escrow.ID != "esc-1" || escrow.Payer != "alice" || escrow.Payee != "bob" || escrow.Amount != 250 || escrow.State != impl.EscrowOpen {
		t.Fatalf("escrow = %+v, want an open escrow for 250 from alice to bob", escrow)
	}
	stored, ok := l.Escrow("esc-1")
	if !ok || stored.State != impl.EscrowOpen || stored.Amount != 250 {
		t.Fatalf("stored escrow = %+v/%v, want the open escrow for 250", stored, ok)
	}
	stats := l.Stats()
	if stats.Escrows != 1 || stats.Active != 1 || stats.TotalHeld != 0 {
		t.Fatalf("stats = %+v, want one active escrow holding nothing yet", stats)
	}
}

func TestConfigureReplacesLedgerLimits(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	cfg := impl.LedgerConfig{
		MaxActiveEscrows: 6,
		MaxAmount:        2000,
		MaxSettleAmount:  1800,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		openTestEscrow(t, l, fmt.Sprintf("esc-cfg-%d", i), "alice", "bob", int64(100+i))
	}
	if stats := l.Stats(); stats.Escrows != 6 || stats.Active != 6 {
		t.Fatalf("stats = %+v, want six active escrows under the new limits", stats)
	}
}

func TestOpenRejectsEmptyIdentity(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	if _, err := l.Open("esc-bad", "", "bob", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty payer error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.Open("esc-bad", "alice", "", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty payee error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.Open("esc-bad", "alice", "bob", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero amount error = %v, want ErrInvalidArgument", err)
	}
	if stats := l.Stats(); stats.Escrows != 0 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want no escrows after rejected opens", stats)
	}
}

func TestFundHoldsPayerAmount(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-f1", "alice", "bob", 300)
	funded, err := l.Fund("esc-f1")
	if err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	if funded.State != impl.EscrowFunded || funded.Amount != 300 {
		t.Fatalf("funded escrow = %+v, want the 300 escrow marked funded", funded)
	}
	stored, ok := l.Escrow("esc-f1")
	if !ok || stored.State != impl.EscrowFunded {
		t.Fatalf("stored escrow = %+v/%v, want the funded state", stored, ok)
	}
	if stats := l.Stats(); stats.Funded != 1 || stats.TotalHeld != 300 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one funded escrow holding 300", stats)
	}
}

func TestSettleCreditsDefaultPayee(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-s1", "alice", "bob", 300)
	if _, err := l.Fund("esc-s1"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	settled, err := l.Settle("esc-s1")
	if err != nil {
		t.Fatalf("Settle failed: %v", err)
	}
	if settled.EscrowID != "esc-s1" || settled.Receiver != "bob" || settled.Amount != 300 || settled.Refund {
		t.Fatalf("settlement = %+v, want 300 paid to the registered payee bob", settled)
	}
	if credit := l.Credit("bob"); credit != 300 {
		t.Fatalf("bob credit = %d, want 300", credit)
	}
	if credit := l.Credit("alice"); credit != 0 {
		t.Fatalf("alice credit = %d, want 0", credit)
	}
	stored, ok := l.Escrow("esc-s1")
	if !ok || stored.State != impl.EscrowSettled {
		t.Fatalf("stored escrow = %+v/%v, want the settled state", stored, ok)
	}
	stats := l.Stats()
	if stats.Settled != 1 || stats.TotalSettled != 300 || stats.TotalHeld != 0 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one settlement of 300 and nothing held", stats)
	}
}

func TestAssignRoutesSettlementToBeneficiary(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-a1", "alice", "bob", 400)
	if _, err := l.Assign("esc-a1", "carol"); err != nil {
		t.Fatalf("Assign failed: %v", err)
	}
	if _, err := l.Fund("esc-a1"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	settled, err := l.Settle("esc-a1")
	if err != nil {
		t.Fatalf("Settle failed: %v", err)
	}
	if settled.Receiver != "carol" || settled.Amount != 400 {
		t.Fatalf("settlement = %+v, want 400 paid to the assigned receiver carol", settled)
	}
	if credit := l.Credit("carol"); credit != 400 {
		t.Fatalf("carol credit = %d, want 400", credit)
	}
	if credit := l.Credit("bob"); credit != 0 {
		t.Fatalf("bob credit = %d, want 0 after the assignment", credit)
	}
	if stats := l.Stats(); stats.Assignments != 1 {
		t.Fatalf("stats = %+v, want one assignment", stats)
	}
}

func TestRefundReturnsFundsToPayer(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-r1", "alice", "bob", 320)
	if _, err := l.Fund("esc-r1"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	refunded, err := l.Refund("esc-r1")
	if err != nil {
		t.Fatalf("Refund failed: %v", err)
	}
	if refunded.Receiver != "alice" || refunded.Amount != 320 || !refunded.Refund {
		t.Fatalf("refund = %+v, want 320 returned to the payer alice", refunded)
	}
	if credit := l.Credit("alice"); credit != 320 {
		t.Fatalf("alice credit = %d, want 320", credit)
	}
	if credit := l.Credit("bob"); credit != 0 {
		t.Fatalf("bob credit = %d, want 0", credit)
	}
	stored, ok := l.Escrow("esc-r1")
	if !ok || stored.State != impl.EscrowRefunded {
		t.Fatalf("stored escrow = %+v/%v, want the refunded state", stored, ok)
	}
	stats := l.Stats()
	if stats.Refunded != 1 || stats.TotalRefunded != 320 || stats.TotalHeld != 0 {
		t.Fatalf("stats = %+v, want one refund of 320 and nothing held", stats)
	}
}

func TestOpenRejectsDuplicateEscrowID(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-d1", "alice", "bob", 150)
	if _, err := l.Open("esc-d1", "carol", "dave", 50); !errors.Is(err, impl.ErrDuplicateEscrow) {
		t.Fatalf("duplicate escrow error = %v, want ErrDuplicateEscrow", err)
	}
	if stats := l.Stats(); stats.Escrows != 1 {
		t.Fatalf("stats = %+v, want the original escrow only", stats)
	}
	stored, ok := l.Escrow("esc-d1")
	if !ok || stored.Payee != "bob" || stored.Amount != 150 {
		t.Fatalf("stored escrow = %+v/%v, want the original escrow untouched", stored, ok)
	}
}

func TestSettleRejectsUnknownEscrow(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	if _, err := l.Settle("esc-missing"); !errors.Is(err, impl.ErrEscrowNotFound) {
		t.Fatalf("unknown settle error = %v, want ErrEscrowNotFound", err)
	}
	if _, err := l.Refund("esc-missing"); !errors.Is(err, impl.ErrEscrowNotFound) {
		t.Fatalf("unknown refund error = %v, want ErrEscrowNotFound", err)
	}
	if stats := l.Stats(); stats.Settled != 0 || stats.Refunded != 0 || stats.TotalSettled != 0 {
		t.Fatalf("stats = %+v, want no settlements and no refunds", stats)
	}
}

func TestFundRejectsClosedEscrow(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-x1", "alice", "bob", 200)
	if _, err := l.Fund("esc-x1"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	if _, err := l.Refund("esc-x1"); err != nil {
		t.Fatalf("Refund failed: %v", err)
	}
	if _, err := l.Fund("esc-x1"); !errors.Is(err, impl.ErrEscrowClosed) {
		t.Fatalf("refund of closed escrow error = %v, want ErrEscrowClosed", err)
	}
	if _, err := l.Settle("esc-x1"); !errors.Is(err, impl.ErrEscrowClosed) {
		t.Fatalf("settle of closed escrow error = %v, want ErrEscrowClosed", err)
	}
	if stats := l.Stats(); stats.Funded != 1 || stats.Refunded != 1 || stats.Settled != 0 {
		t.Fatalf("stats = %+v, want the closed escrow to keep its original outcome", stats)
	}
}

func TestOpenEnforcesActiveEscrowCap(t *testing.T) {
	cfg := testLedgerConfig()
	cfg.MaxActiveEscrows = 2
	l := impl.NewEscrowLedger(cfg)
	openTestEscrow(t, l, "esc-cap-1", "alice", "bob", 100)
	openTestEscrow(t, l, "esc-cap-2", "alice", "bob", 100)
	if _, err := l.Open("esc-cap-3", "alice", "bob", 100); !errors.Is(err, impl.ErrLedgerFull) {
		t.Fatalf("open over capacity error = %v, want ErrLedgerFull", err)
	}
	if stats := l.Stats(); stats.Escrows != 2 || stats.Active != 2 {
		t.Fatalf("stats after rejected open = %+v, want two active escrows", stats)
	}
	if _, err := l.Fund("esc-cap-1"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	if _, err := l.Settle("esc-cap-1"); err != nil {
		t.Fatalf("Settle failed: %v", err)
	}
	openTestEscrow(t, l, "esc-cap-3", "alice", "bob", 100)
	if stats := l.Stats(); stats.Escrows != 3 || stats.Active != 2 {
		t.Fatalf("stats after capacity was released = %+v, want three escrows and two active", stats)
	}
}

func TestSettleEnforcesAmountCap(t *testing.T) {
	cfg := testLedgerConfig()
	cfg.MaxAmount = 1000
	cfg.MaxSettleAmount = 200
	l := impl.NewEscrowLedger(cfg)
	openTestEscrow(t, l, "esc-cap-4", "alice", "bob", 500)
	if _, err := l.Fund("esc-cap-4"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	if _, err := l.Settle("esc-cap-4"); !errors.Is(err, impl.ErrSettlementCap) {
		t.Fatalf("settle over cap error = %v, want ErrSettlementCap", err)
	}
	if credit := l.Credit("bob"); credit != 0 {
		t.Fatalf("bob credit = %d, want 0 after the rejected settlement", credit)
	}
	if stats := l.Stats(); stats.Settled != 0 || stats.TotalSettled != 0 || stats.TotalHeld != 500 {
		t.Fatalf("stats = %+v, want the 500 still held and nothing settled", stats)
	}
	stored, ok := l.Escrow("esc-cap-4")
	if !ok || stored.State != impl.EscrowFunded {
		t.Fatalf("stored escrow = %+v/%v, want the funded state", stored, ok)
	}
}

func TestSnapshotCarriesFundedEscrow(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-p1", "alice", "bob", 320)
	openTestEscrow(t, l, "esc-p2", "carol", "dave", 90)
	if _, err := l.Fund("esc-p1"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewEscrowLedger(testLedgerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	held, ok := restored.Escrow("esc-p1")
	if !ok || held.State != impl.EscrowFunded || held.Amount != 320 || held.Payer != "alice" || held.Payee != "bob" {
		t.Fatalf("restored escrow = %+v/%v, want the funded 320 escrow", held, ok)
	}
	fresh, ok := restored.Escrow("esc-p2")
	if !ok || fresh.State != impl.EscrowOpen || fresh.Amount != 90 {
		t.Fatalf("restored escrow = %+v/%v, want the untouched open escrow", fresh, ok)
	}
	if stats := restored.Stats(); stats.Escrows != 2 || stats.Active != 2 || stats.TotalHeld != 320 {
		t.Fatalf("stats = %+v, want two active escrows holding 320", stats)
	}
	settled, err := restored.Settle("esc-p1")
	if err != nil {
		t.Fatalf("Settle after restore failed: %v", err)
	}
	if settled.Receiver != "bob" || settled.Amount != 320 {
		t.Fatalf("settlement = %+v, want 320 paid to bob", settled)
	}
	if credit := restored.Credit("bob"); credit != 320 {
		t.Fatalf("bob credit = %d, want 320", credit)
	}
	if _, err := restored.Fund("esc-p2"); err != nil {
		t.Fatalf("Fund after restore failed: %v", err)
	}
	if stored, ok := restored.Escrow("esc-p2"); !ok || stored.State != impl.EscrowFunded {
		t.Fatalf("escrow after funding = %+v/%v, want the funded state", stored, ok)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := impl.NewEscrowLedger(testLedgerConfig())
	openTestEscrow(t, l, "esc-v1", "alice", "bob", 250)
	if _, err := l.Fund("esc-v1"); err != nil {
		t.Fatalf("Fund failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	stored, ok := l.Escrow("esc-v1")
	if !ok || stored.State != impl.EscrowFunded || stored.Amount != 250 {
		t.Fatalf("escrow after rejected restore = %+v/%v, want the untouched escrow", stored, ok)
	}
	if stats := l.Stats(); stats.TotalHeld != 250 || stats.Escrows != 1 {
		t.Fatalf("stats = %+v, want the untouched ledger", stats)
	}
}

func TestConcurrentOpensAreAllRecorded(t *testing.T) {
	cfg := testLedgerConfig()
	cfg.MaxActiveEscrows = 16
	l := impl.NewEscrowLedger(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Open(fmt.Sprintf("esc-c%02d", i), "alice", "bob", int64(10+i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("open %d failed: %v", i, err)
		}
	}
	if stats := l.Stats(); stats.Escrows != workers || stats.Active != workers {
		t.Fatalf("stats = %+v, want %d active escrows", stats, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := l.Escrow(fmt.Sprintf("esc-c%02d", i)); !ok {
			t.Fatalf("escrow %d missing after concurrent opens", i)
		}
	}
}
