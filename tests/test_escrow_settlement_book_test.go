package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-escrow-settlement-wide"
)

func escrowTestConfig() impl.EscrowConfig {
	return impl.EscrowConfig{
		MaxEscrows:          8,
		MaxOpenBatches:      4,
		MaxEscrowsPerBatch:  8,
		MaxAmountPerEscrow:  1000,
		SettlementWindow:    1,
		CompactionRetention: 1,
	}
}

func mustCreateEscrow(t *testing.T, b *impl.EscrowSettlementBook, escrowID string, amount int64) impl.EscrowRecord {
	t.Helper()
	record, err := b.CreateEscrow(impl.EscrowSpec{
		EscrowID: escrowID,
		Payer:    "payer-" + escrowID,
		Payee:    "payee-" + escrowID,
		Amount:   amount,
	})
	if err != nil {
		t.Fatalf("CreateEscrow(%q): %v", escrowID, err)
	}
	return record
}

func mustDepositEscrow(t *testing.T, b *impl.EscrowSettlementBook, escrowID string, amount int64) impl.DepositResult {
	t.Helper()
	result, err := b.Deposit(escrowID, amount)
	if err != nil {
		t.Fatalf("Deposit(%q, %d): %v", escrowID, amount, err)
	}
	return result
}

func TestConfigureRejectsDegenerateEscrowBounds(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	if err := b.Configure(impl.EscrowConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := b.Config().MaxEscrows; got != 8 {
		t.Fatalf("MaxEscrows after rejected configure = %d, want 8", got)
	}
	if got := b.Config().SettlementWindow; got != 1 {
		t.Fatalf("SettlementWindow after rejected configure = %d, want 1", got)
	}
}

func TestConfigureAppliesNewBoundsToOpenBook(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-existing", 300)
	cfg := escrowTestConfig()
	cfg.MaxEscrows = 2
	cfg.MaxOpenBatches = 1
	cfg.MaxEscrowsPerBatch = 2
	cfg.MaxAmountPerEscrow = 500
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := b.Config(); got.MaxEscrows != 2 || got.MaxAmountPerEscrow != 500 || got.MaxOpenBatches != 1 {
		t.Fatalf("Config after configure = %+v, want the new bounds", got)
	}
	if record, ok := b.Escrow("escrow-existing"); !ok || record.Target != 300 || record.State != impl.EscrowOpen {
		t.Fatalf("existing escrow = %+v/%v, want it untouched", record, ok)
	}
	if _, err := b.CreateEscrow(impl.EscrowSpec{EscrowID: "escrow-too-large", Payer: "p", Payee: "q", Amount: 501}); !errors.Is(err, impl.ErrAmountBudget) {
		t.Fatalf("oversized create error = %v, want ErrAmountBudget", err)
	}
	if _, err := b.OpenBatch("batch-one"); err != nil {
		t.Fatalf("OpenBatch after configure: %v", err)
	}
}

func TestRotateGenerationStampsNewEscrows(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	first := mustCreateEscrow(t, b, "escrow-first", 100)
	if first.Generation != 1 {
		t.Fatalf("first generation = %d, want 1", first.Generation)
	}
	if got := b.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := b.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustCreateEscrow(t, b, "escrow-second", 100)
	if second.Generation != 2 {
		t.Fatalf("second generation = %d, want 2", second.Generation)
	}
	if stored, ok := b.Escrow("escrow-first"); !ok || stored.Generation != 1 {
		t.Fatalf("first escrow after rotation = %+v/%v, want generation 1", stored, ok)
	}
}

func TestCreateEscrowStartsOpenWithTarget(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	record := mustCreateEscrow(t, b, "escrow-open", 300)
	if record.State != impl.EscrowOpen || record.Target != 300 || record.Held != 0 || record.Generation != 1 {
		t.Fatalf("created escrow = %+v, want an open unfunded record at generation 1", record)
	}
	if got := b.EscrowCount(); got != 1 {
		t.Fatalf("EscrowCount = %d, want 1", got)
	}
	stored, ok := b.Escrow("escrow-open")
	if !ok || stored.Payer != "payer-escrow-open" || stored.Payee != "payee-escrow-open" {
		t.Fatalf("stored escrow = %+v/%v, want the registered parties", stored, ok)
	}
	if records := b.Escrows(); len(records) != 1 || records[0].EscrowID != "escrow-open" {
		t.Fatalf("Escrows = %+v, want the single record", records)
	}
	if _, ok := b.Escrow("escrow-missing"); ok {
		t.Fatal("Escrow returned a record for an identifier that was never created")
	}
}

func TestDepositFundsEscrowInTwoSteps(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-deposit", 300)
	first := mustDepositEscrow(t, b, "escrow-deposit", 120)
	if first.Held != 120 || first.Target != 300 || first.State != impl.EscrowOpen {
		t.Fatalf("first deposit = %+v, want 120 of 300 held and still open", first)
	}
	second := mustDepositEscrow(t, b, "escrow-deposit", 180)
	if second.Held != 300 || second.State != impl.EscrowFunded {
		t.Fatalf("second deposit = %+v, want 300 held and funded", second)
	}
	if stats := b.Stats(); stats.HeldAmount != 300 || stats.Deposits != 2 || stats.Funded != 1 {
		t.Fatalf("stats = %+v, want two deposits and 300 held", stats)
	}
}

func TestSettleFundedEscrowMintsOneSettlement(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-settle", 250)
	mustDepositEscrow(t, b, "escrow-settle", 250)
	verdict, err := b.Settle("escrow-settle")
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if !verdict.Settled || verdict.EscrowID != "escrow-settle" || verdict.Amount != 250 || verdict.Reason != impl.ReasonSettled {
		t.Fatalf("verdict = %+v, want one settled escrow of 250", verdict)
	}
	record, ok := b.Escrow("escrow-settle")
	if !ok || record.State != impl.EscrowSettled || record.Held != 0 {
		t.Fatalf("settled escrow = %+v/%v, want settled with nothing held", record, ok)
	}
	if stats := b.Stats(); stats.Settlements != 1 || stats.HeldAmount != 0 || stats.SettledAmount != 250 {
		t.Fatalf("stats = %+v, want one settlement of 250", stats)
	}
	if _, err := b.Settle("escrow-settle"); !errors.Is(err, impl.ErrEscrowClosed) {
		t.Fatalf("second settle error = %v, want ErrEscrowClosed", err)
	}
	if stats := b.Stats(); stats.Settlements != 1 || stats.SettledAmount != 250 {
		t.Fatalf("stats after repeated settle = %+v, want the first settlement only", stats)
	}
}

func TestSealAndSettleBatchAppliesMembersAndRejectsRepeats(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-batch-a", 100)
	mustCreateEscrow(t, b, "escrow-batch-b", 200)
	mustDepositEscrow(t, b, "escrow-batch-a", 100)
	mustDepositEscrow(t, b, "escrow-batch-b", 200)
	opened, err := b.OpenBatch("batch-main")
	if err != nil {
		t.Fatalf("OpenBatch: %v", err)
	}
	if opened.BatchID != "batch-main" || opened.Sealed || opened.Entries != 0 || opened.Settled != 0 {
		t.Fatalf("opened batch = %+v, want an empty open batch", opened)
	}
	if _, err := b.SettleBatch("batch-main", []string{"escrow-batch-a", "escrow-batch-b"}); !errors.Is(err, impl.ErrBatchNotSealed) {
		t.Fatalf("settle before seal error = %v, want ErrBatchNotSealed", err)
	}
	sealed, err := b.SealBatch("batch-main")
	if err != nil {
		t.Fatalf("SealBatch: %v", err)
	}
	if !sealed.Sealed || sealed.BatchID != "batch-main" {
		t.Fatalf("sealed batch = %+v, want a sealed batch", sealed)
	}
	if _, err := b.SealBatch("batch-main"); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("second seal error = %v, want ErrBatchSealed", err)
	}
	if _, err := b.SettleBatch("batch-main", []string{"escrow-batch-a", "escrow-batch-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate member error = %v, want ErrInvalidArgument", err)
	}
	settledBatch, err := b.SettleBatch("batch-main", []string{"escrow-batch-a", "escrow-batch-b"})
	if err != nil {
		t.Fatalf("SettleBatch: %v", err)
	}
	if settledBatch.Entries != 2 || settledBatch.Settled != 2 || !settledBatch.Sealed {
		t.Fatalf("settled batch = %+v, want two settled members", settledBatch)
	}
	if _, err := b.SettleBatch("batch-main", []string{"escrow-batch-a"}); !errors.Is(err, impl.ErrBatchSettled) {
		t.Fatalf("second batch settlement error = %v, want ErrBatchSettled", err)
	}
	if stats := b.Stats(); stats.Settlements != 2 || stats.SettledAmount != 300 {
		t.Fatalf("stats = %+v, want two settlements totalling 300", stats)
	}
}

func TestCompactReclaimsRetainedEntriesAndReportsCounts(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-compact-a", 100)
	mustCreateEscrow(t, b, "escrow-compact-b", 100)
	mustCreateEscrow(t, b, "escrow-compact-c", 100)
	mustDepositEscrow(t, b, "escrow-compact-a", 100)
	mustDepositEscrow(t, b, "escrow-compact-b", 100)
	mustDepositEscrow(t, b, "escrow-compact-c", 100)
	if _, err := b.Settle("escrow-compact-a"); err != nil {
		t.Fatalf("settle a: %v", err)
	}
	if _, err := b.Settle("escrow-compact-b"); err != nil {
		t.Fatalf("settle b: %v", err)
	}
	if err := b.CancelEscrow("escrow-compact-c"); err != nil {
		t.Fatalf("cancel c: %v", err)
	}
	b.RotateGeneration()
	if got := b.RotateGeneration(); got != 3 {
		t.Fatalf("generation after two rotations = %d, want 3", got)
	}
	status, err := b.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if status.Applied != 3 || status.Pending != 0 || status.Generation != 3 {
		t.Fatalf("compaction status = %+v, want three reclaimed at generation 3", status)
	}
	if got := b.EscrowCount(); got != 0 {
		t.Fatalf("EscrowCount after compaction = %d, want 0", got)
	}
	if records := b.Escrows(); len(records) != 0 {
		t.Fatalf("Escrows after compaction = %+v, want none", records)
	}
	stats := b.Stats()
	if stats.Compactions != 1 || stats.Compacted != 3 || stats.Escrows != 0 {
		t.Fatalf("stats = %+v, want one compaction reclaiming three records", stats)
	}
	if last := b.Compaction(); last.Applied != 3 || last.Generation != 3 {
		t.Fatalf("Compaction = %+v, want the last pass", last)
	}
}

func TestCreateEscrowRejectsEmptyDuplicateAndNonPositive(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-reject", 100)
	if _, err := b.CreateEscrow(impl.EscrowSpec{EscrowID: "", Payer: "p", Payee: "q", Amount: 10}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.CreateEscrow(impl.EscrowSpec{EscrowID: "escrow-no-payer", Payer: "", Payee: "q", Amount: 10}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty payer error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.CreateEscrow(impl.EscrowSpec{EscrowID: "escrow-zero", Payer: "p", Payee: "q", Amount: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero amount error = %v, want ErrInvalidArgument", err)
	}
	if _, err := b.CreateEscrow(impl.EscrowSpec{EscrowID: "escrow-reject", Payer: "p", Payee: "q", Amount: 100}); !errors.Is(err, impl.ErrEscrowExists) {
		t.Fatalf("duplicate identifier error = %v, want ErrEscrowExists", err)
	}
	if got := b.EscrowCount(); got != 1 {
		t.Fatalf("EscrowCount after rejected creates = %d, want 1", got)
	}
}

func TestDepositRejectsOverTargetAndClosedEscrow(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-guard", 100)
	if _, err := b.Deposit("escrow-guard", 150); !errors.Is(err, impl.ErrAmountBudget) {
		t.Fatalf("over-target deposit error = %v, want ErrAmountBudget", err)
	}
	if record, ok := b.Escrow("escrow-guard"); !ok || record.Held != 0 || record.State != impl.EscrowOpen {
		t.Fatalf("escrow after rejected deposit = %+v/%v, want it untouched", record, ok)
	}
	mustDepositEscrow(t, b, "escrow-guard", 100)
	if err := b.CancelEscrow("escrow-guard"); err != nil {
		t.Fatalf("CancelEscrow: %v", err)
	}
	if _, err := b.Deposit("escrow-guard", 10); !errors.Is(err, impl.ErrEscrowClosed) {
		t.Fatalf("deposit after cancel error = %v, want ErrEscrowClosed", err)
	}
}

func TestSettleRejectsUnknownCancelledAndStale(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	if _, err := b.Settle("escrow-missing"); !errors.Is(err, impl.ErrEscrowNotFound) {
		t.Fatalf("unknown settle error = %v, want ErrEscrowNotFound", err)
	}
	mustCreateEscrow(t, b, "escrow-cancelled", 100)
	mustDepositEscrow(t, b, "escrow-cancelled", 100)
	if err := b.CancelEscrow("escrow-cancelled"); err != nil {
		t.Fatalf("CancelEscrow: %v", err)
	}
	if _, err := b.Settle("escrow-cancelled"); !errors.Is(err, impl.ErrEscrowClosed) {
		t.Fatalf("cancelled settle error = %v, want ErrEscrowClosed", err)
	}
	mustCreateEscrow(t, b, "escrow-stale", 100)
	mustDepositEscrow(t, b, "escrow-stale", 100)
	b.RotateGeneration()
	b.RotateGeneration()
	if _, err := b.Settle("escrow-stale"); !errors.Is(err, impl.ErrGenerationStale) {
		t.Fatalf("stale settle error = %v, want ErrGenerationStale", err)
	}
	if record, ok := b.Escrow("escrow-stale"); !ok || record.State != impl.EscrowFunded {
		t.Fatalf("stale escrow = %+v/%v, want it still funded and unsettled", record, ok)
	}
}

func TestEscrowCapacityStopsAtConfiguredLimit(t *testing.T) {
	cfg := escrowTestConfig()
	cfg.MaxEscrows = 3
	b := impl.NewEscrowSettlementBook(cfg)
	mustCreateEscrow(t, b, "escrow-cap-a", 10)
	mustCreateEscrow(t, b, "escrow-cap-b", 10)
	mustCreateEscrow(t, b, "escrow-cap-c", 10)
	if _, err := b.CreateEscrow(impl.EscrowSpec{EscrowID: "escrow-cap-d", Payer: "p", Payee: "q", Amount: 10}); !errors.Is(err, impl.ErrEscrowCapacity) {
		t.Fatalf("over-capacity create error = %v, want ErrEscrowCapacity", err)
	}
	if got := b.EscrowCount(); got != 3 {
		t.Fatalf("EscrowCount = %d, want 3", got)
	}
}

func TestOpenBatchCapacityStopsAtConfiguredBatchLimit(t *testing.T) {
	cfg := escrowTestConfig()
	cfg.MaxOpenBatches = 2
	b := impl.NewEscrowSettlementBook(cfg)
	if _, err := b.OpenBatch("batch-cap-a"); err != nil {
		t.Fatalf("OpenBatch a: %v", err)
	}
	if _, err := b.OpenBatch("batch-cap-b"); err != nil {
		t.Fatalf("OpenBatch b: %v", err)
	}
	if _, err := b.OpenBatch("batch-cap-c"); !errors.Is(err, impl.ErrBatchCapacity) {
		t.Fatalf("over-capacity open error = %v, want ErrBatchCapacity", err)
	}
	if got := b.BatchCount(); got != 2 {
		t.Fatalf("BatchCount = %d, want 2", got)
	}
}

func TestSnapshotRestorePreservesStatesAndSettles(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	mustCreateEscrow(t, b, "escrow-snap-open", 100)
	mustCreateEscrow(t, b, "escrow-snap-done", 200)
	mustDepositEscrow(t, b, "escrow-snap-open", 100)
	mustDepositEscrow(t, b, "escrow-snap-done", 200)
	if _, err := b.Settle("escrow-snap-done"); err != nil {
		t.Fatalf("settle before snapshot: %v", err)
	}
	before := b.Stats()
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewEscrowSettlementBook(escrowTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 1 {
		t.Fatalf("restored generation = %d, want 1", got)
	}
	if got := restored.EscrowCount(); got != 2 {
		t.Fatalf("restored EscrowCount = %d, want 2", got)
	}
	openRecord, ok := restored.Escrow("escrow-snap-open")
	if !ok || openRecord.State != impl.EscrowFunded || openRecord.Held != 100 {
		t.Fatalf("restored open escrow = %+v/%v, want it funded with 100 held", openRecord, ok)
	}
	if _, err := restored.Settle("escrow-snap-done"); !errors.Is(err, impl.ErrEscrowClosed) {
		t.Fatalf("settle of restored terminal escrow error = %v, want ErrEscrowClosed", err)
	}
	verdict, err := restored.Settle("escrow-snap-open")
	if err != nil || !verdict.Settled {
		t.Fatalf("settle of restored funded escrow = %+v/%v, want success", verdict, err)
	}
	if stats := restored.Stats(); stats.Settlements != before.Settlements+1 || stats.SettledAmount != before.SettledAmount+100 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one settlement", stats)
	}
}

func TestConcurrentSettleDistinctEscrows(t *testing.T) {
	b := impl.NewEscrowSettlementBook(escrowTestConfig())
	const count = 8
	ids := make([]string, count)
	for i := 0; i < count; i++ {
		ids[i] = fmt.Sprintf("escrow-concurrent-%d", i)
		mustCreateEscrow(t, b, ids[i], 10)
		mustDepositEscrow(t, b, ids[i], 10)
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for _, id := range ids {
		wg.Add(1)
		go func(escrowID string) {
			defer wg.Done()
			verdict, err := b.Settle(escrowID)
			if err != nil {
				failures <- fmt.Errorf("Settle(%q): %w", escrowID, err)
				return
			}
			if !verdict.Settled || verdict.Amount != 10 {
				failures <- fmt.Errorf("Settle(%q) verdict = %+v", escrowID, verdict)
			}
		}(id)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent settle: %v", err)
	}
	stats := b.Stats()
	if stats.Settlements != count || stats.SettledAmount != count*10 {
		t.Fatalf("stats = %+v, want %d settlements", stats, count)
	}
	for _, id := range ids {
		record, ok := b.Escrow(id)
		if !ok || record.State != impl.EscrowSettled {
			t.Fatalf("escrow %q = %+v/%v, want settled", id, record, ok)
		}
	}
}
