package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-barrier-epoch-ledger"
)

func testBarrierConfig() impl.BarrierConfig {
	return impl.BarrierConfig{
		Expected:          2,
		InitialGeneration: 1,
		MaxRecords:        32,
		SealBudget:        8,
	}
}

func newBarrier(t *testing.T, cfg impl.BarrierConfig) *impl.EpochBarrier {
	t.Helper()
	barrier := impl.NewEpochBarrier(cfg)
	if barrier == nil {
		t.Fatal("NewEpochBarrier returned nil")
	}
	return barrier
}

func mustArrive(t *testing.T, barrier *impl.EpochBarrier, workerID string) impl.ArrivalReceipt {
	t.Helper()
	receipt, err := barrier.Arrive(barrier.Generation(), workerID)
	if err != nil {
		t.Fatalf("Arrive(%s): %v", workerID, err)
	}
	return receipt
}

func mustAdvance(t *testing.T, barrier *impl.EpochBarrier) impl.AdvanceReport {
	t.Helper()
	report, err := barrier.Advance()
	if err != nil {
		t.Fatalf("Advance: %v", err)
	}
	return report
}

func mustSeal(t *testing.T, barrier *impl.EpochBarrier) impl.SealReport {
	t.Helper()
	report, err := barrier.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return report
}

func TestNewBarrierStartsEmpty(t *testing.T) {
	cfg := testBarrierConfig()
	barrier := newBarrier(t, cfg)
	if got := barrier.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := barrier.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := barrier.Expected(); got != 2 {
		t.Fatalf("Expected() = %d, want 2", got)
	}
	if got := barrier.Sealed(); got {
		t.Fatal("Sealed() = true, want an open generation")
	}
	if got := barrier.ArrivalCount(); got != 0 {
		t.Fatalf("ArrivalCount() = %d, want 0", got)
	}
	if got := barrier.Complete(); got {
		t.Fatal("Complete() = true, want an empty generation")
	}
	if got := barrier.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() = %d, want 0", got)
	}
	if got := barrier.PendingRecords(); got != 0 {
		t.Fatalf("PendingRecords() = %d, want 0", got)
	}
	if got := barrier.WorkerCount(); got != 0 {
		t.Fatalf("WorkerCount() = %d, want 0", got)
	}
	if got := barrier.SealedEpochCount(); got != 0 {
		t.Fatalf("SealedEpochCount() = %d, want 0", got)
	}
	if got := barrier.Arrivals(); len(got) != 0 {
		t.Fatalf("Arrivals() = %+v, want no arrivals", got)
	}
	if got := barrier.Workers(); len(got) != 0 {
		t.Fatalf("Workers() = %+v, want no workers", got)
	}
	if got := barrier.EpochRecords(1); len(got) != 0 {
		t.Fatalf("EpochRecords(1) = %+v, want no records", got)
	}
	if got := barrier.SealedEpochs(); len(got) != 0 {
		t.Fatalf("SealedEpochs() = %+v, want no summaries", got)
	}
	wait := barrier.Wait()
	if wait.Generation != 1 || wait.Arrived != 0 || wait.Expected != 2 || wait.Complete || wait.Sealed {
		t.Fatalf("Wait() = %+v, want an empty open generation", wait)
	}
	stats := barrier.Stats()
	if stats.Generation != 1 || stats.Expected != 2 || stats.Arrivals != 0 || stats.Records != 0 {
		t.Fatalf("Stats() = %+v, want an empty barrier", stats)
	}
	audit, err := barrier.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Generation != 1 || audit.Expected != 2 || audit.Arrived != 0 || audit.Records != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty barrier", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testBarrierConfig()
	barrier := newBarrier(t, cfg)
	wider := cfg
	wider.Expected = 3
	wider.MaxRecords = 64
	wider.SealBudget = 16
	if err := barrier.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := barrier.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := barrier.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := barrier.Expected(); got != 3 {
		t.Fatalf("Expected() = %d, want 3", got)
	}
	first := mustArrive(t, barrier, "w1")
	second := mustArrive(t, barrier, "w2")
	third := mustArrive(t, barrier, "w3")
	if first.Arrived != 1 || first.Expected != 3 || first.Complete {
		t.Fatalf("first Arrive = %+v, want one of three", first)
	}
	if second.Arrived != 2 || second.Complete {
		t.Fatalf("second Arrive = %+v, want two of three", second)
	}
	if third.Arrived != 3 || !third.Complete {
		t.Fatalf("third Arrive = %+v, want three of three", third)
	}
	if got := barrier.Generation(); got != 2 {
		t.Fatalf("Generation() after arrivals = %d, want arrivals to leave it at 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBarrierConfig()
	barrier := newBarrier(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BarrierConfig
	}{
		{"zero expected", impl.BarrierConfig{Expected: 0, InitialGeneration: 1, MaxRecords: 8, SealBudget: 2}},
		{"zero generation", impl.BarrierConfig{Expected: 2, InitialGeneration: 0, MaxRecords: 8, SealBudget: 2}},
		{"zero records", impl.BarrierConfig{Expected: 2, InitialGeneration: 1, MaxRecords: 0, SealBudget: 2}},
		{"zero seal budget", impl.BarrierConfig{Expected: 2, InitialGeneration: 1, MaxRecords: 8, SealBudget: 0}},
	}
	for _, testCase := range cases {
		if err := barrier.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustArrive(t, barrier, "w1")
	busy := cfg
	busy.Expected = 2
	if err := barrier.Configure(busy); !errors.Is(err, impl.ErrBarrierBusy) {
		t.Fatalf("Configure with a live arrival = %v, want ErrBarrierBusy", err)
	}
	mustArrive(t, barrier, "w2")
	mustAdvance(t, barrier)
	tooSmall := cfg
	tooSmall.MaxRecords = 1
	if err := barrier.Configure(tooSmall); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the retained record count = %v, want ErrInvalidArgument", err)
	}
	if got := barrier.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := barrier.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
	if err := barrier.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := barrier.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one accepted configuration", got)
	}
}

func TestArriveAndWait(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	first := mustArrive(t, barrier, "w1")
	if first.WorkerID != "w1" || first.Generation != 1 || first.Arrived != 1 || first.Expected != 2 || first.Complete {
		t.Fatalf("first Arrive = %+v, want one of two at generation 1", first)
	}
	second := mustArrive(t, barrier, "w2")
	if second.Arrived != 2 || !second.Complete {
		t.Fatalf("second Arrive = %+v, want the generation complete", second)
	}
	if !barrier.Complete() {
		t.Fatal("Complete() = false, want the generation complete")
	}
	if got := barrier.ArrivalCount(); got != 2 {
		t.Fatalf("ArrivalCount() = %d, want 2", got)
	}
	if got := barrier.Arrivals(); len(got) != 2 || got[0] != "w1" || got[1] != "w2" {
		t.Fatalf("Arrivals() = %+v, want w1 and w2", got)
	}
	if !barrier.Arrived("w1") {
		t.Fatal("Arrived(w1) = false, want true")
	}
	if barrier.Arrived("w3") {
		t.Fatal("Arrived(w3) = true, want false")
	}
	if got := barrier.Workers(); len(got) != 2 || got[0] != "w1" || got[1] != "w2" {
		t.Fatalf("Workers() = %+v, want w1 and w2", got)
	}
	wait := barrier.Wait()
	if wait.Generation != 1 || wait.Arrived != 2 || wait.Expected != 2 || !wait.Complete || wait.Sealed {
		t.Fatalf("Wait() = %+v, want a complete open generation", wait)
	}
	stats := barrier.Stats()
	if stats.Arrivals != 2 || stats.Arrived != 2 || stats.Records != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two arrivals", stats)
	}
}

func TestAdvanceStartsNextGeneration(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	mustArrive(t, barrier, "w1")
	mustArrive(t, barrier, "w2")
	report := mustAdvance(t, barrier)
	if report.From != 1 || report.To != 2 || report.Arrived != 2 || !report.Complete || report.Generation != 2 {
		t.Fatalf("Advance = %+v, want generation 1 to 2 after two arrivals", report)
	}
	if got := barrier.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if got := barrier.ArrivalCount(); got != 0 {
		t.Fatalf("ArrivalCount() = %d, want the arrival set cleared", got)
	}
	if got := barrier.Complete(); got {
		t.Fatal("Complete() = true, want the new generation empty")
	}
	if got := barrier.SealedEpochCount(); got != 1 {
		t.Fatalf("SealedEpochCount() = %d, want 1", got)
	}
	summaries := barrier.SealedEpochs()
	if len(summaries) != 1 || summaries[0].Epoch != 1 || summaries[0].Arrived != 2 || !summaries[0].Complete {
		t.Fatalf("SealedEpochs() = %+v, want the finished generation 1", summaries)
	}
	records := barrier.EpochRecords(1)
	if len(records) != 2 || records[0].WorkerID != "w1" || records[1].WorkerID != "w2" {
		t.Fatalf("EpochRecords(1) = %+v, want w1 then w2", records)
	}
	if got := barrier.RecordCount(); got != 2 {
		t.Fatalf("RecordCount() = %d, want 2", got)
	}
	next := mustArrive(t, barrier, "w3")
	if next.Generation != 2 || next.Arrived != 1 || next.Complete {
		t.Fatalf("Arrive in the new generation = %+v, want one of two at generation 2", next)
	}
}

func TestSealCompactsHistory(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	mustArrive(t, barrier, "w1")
	mustArrive(t, barrier, "w2")
	mustAdvance(t, barrier)
	mustArrive(t, barrier, "w3")
	mustArrive(t, barrier, "w4")
	mustAdvance(t, barrier)
	if got := barrier.RecordCount(); got != 4 {
		t.Fatalf("RecordCount() = %d, want 4", got)
	}
	if got := barrier.PendingRecords(); got != 4 {
		t.Fatalf("PendingRecords() = %d, want 4", got)
	}
	if got := barrier.SealedEpochCount(); got != 2 {
		t.Fatalf("SealedEpochCount() = %d, want 2", got)
	}
	report := mustSeal(t, barrier)
	if !barrier.Sealed() {
		t.Fatal("Sealed() = false after Seal")
	}
	if report.Generation != 3 || report.Arrived != 0 || report.Expected != 2 || report.Complete {
		t.Fatalf("Seal = %+v, want the empty generation 3 sealed", report)
	}
	if report.Examined != 4 || report.Compacted != 4 || report.Kept != 0 || report.BudgetLeft != 4 || report.Records != 0 {
		t.Fatalf("Seal compaction = %+v, want all four historical records compacted", report)
	}
	if got := barrier.RecordCount(); got != 0 {
		t.Fatalf("RecordCount() after the seal = %d, want 0", got)
	}
	if got := barrier.SealedEpochCount(); got != 2 {
		t.Fatalf("SealedEpochCount() after the seal = %d, want the summaries preserved", got)
	}
	again := mustSeal(t, barrier)
	if again.Examined != 0 || again.Compacted != 0 || again.BudgetLeft != 8 {
		t.Fatalf("second Seal = %+v, want no history left to compact", again)
	}
}

func TestSealIncompleteGeneration(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	mustArrive(t, barrier, "w1")
	report := mustSeal(t, barrier)
	if report.Arrived != 1 || report.Expected != 2 || report.Complete {
		t.Fatalf("Seal = %+v, want an incomplete generation sealed", report)
	}
	if !barrier.Sealed() {
		t.Fatal("Sealed() = false, want true")
	}
	if _, err := barrier.Arrive(barrier.Generation(), "w2"); !errors.Is(err, impl.ErrBarrierSealed) {
		t.Fatalf("Arrive after Seal = %v, want ErrBarrierSealed", err)
	}
	wait := barrier.Wait()
	if !wait.Sealed || wait.Complete || wait.Arrived != 1 {
		t.Fatalf("Wait() = %+v, want a sealed incomplete generation", wait)
	}
	advance := mustAdvance(t, barrier)
	if advance.From != 1 || advance.To != 2 || advance.Arrived != 1 || advance.Complete {
		t.Fatalf("Advance after Seal = %+v, want the incomplete generation closed", advance)
	}
	if barrier.Sealed() {
		t.Fatal("Sealed() = true, want the new generation open")
	}
	mustArrive(t, barrier, "w3")
}

func TestArriveRejectsInvalidWorkers(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	if _, err := barrier.Arrive(barrier.Generation(), ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Arrive with an empty worker = %v, want ErrInvalidArgument", err)
	}
	mustArrive(t, barrier, "w1")
	mustSeal(t, barrier)
	if _, err := barrier.Arrive(barrier.Generation(), "w2"); !errors.Is(err, impl.ErrBarrierSealed) {
		t.Fatalf("Arrive in a sealed generation = %v, want ErrBarrierSealed", err)
	}
	if got := barrier.ArrivalCount(); got != 1 {
		t.Fatalf("ArrivalCount() after the rejected arrivals = %d, want 1", got)
	}
	if got := barrier.EpochRecords(9); len(got) != 0 {
		t.Fatalf("EpochRecords(9) = %+v, want no records", got)
	}
	if got := barrier.SealedEpochs(); len(got) != 0 {
		t.Fatalf("SealedEpochs() = %+v, want no summaries before an advance", got)
	}
	stats := barrier.Stats()
	if stats.Rejected != 2 || stats.Arrivals != 1 {
		t.Fatalf("Stats() = %+v, want two rejected arrivals and one accepted", stats)
	}
}

func TestAdvanceRejectsIncompleteGeneration(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	mustArrive(t, barrier, "w1")
	if _, err := barrier.Advance(); !errors.Is(err, impl.ErrBarrierIncomplete) {
		t.Fatalf("Advance before the generation is complete = %v, want ErrBarrierIncomplete", err)
	}
	if got := barrier.Generation(); got != 1 {
		t.Fatalf("Generation() after the rejected advance = %d, want 1", got)
	}
	if got := barrier.ArrivalCount(); got != 1 {
		t.Fatalf("ArrivalCount() after the rejected advance = %d, want 1", got)
	}
	if got := barrier.SealedEpochCount(); got != 0 {
		t.Fatalf("SealedEpochCount() after the rejected advance = %d, want 0", got)
	}
	mustSeal(t, barrier)
	report := mustAdvance(t, barrier)
	if report.From != 1 || report.To != 2 {
		t.Fatalf("Advance after Seal = %+v, want generation 1 to 2", report)
	}
}

func TestRecordLimitIsReleasedBySeal(t *testing.T) {
	cfg := testBarrierConfig()
	cfg.MaxRecords = 2
	barrier := newBarrier(t, cfg)
	mustArrive(t, barrier, "w1")
	mustArrive(t, barrier, "w2")
	if _, err := barrier.Arrive(barrier.Generation(), "w3"); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Arrive at the record ceiling = %v, want ErrRecordLimit", err)
	}
	mustAdvance(t, barrier)
	if _, err := barrier.Arrive(barrier.Generation(), "w3"); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Arrive with the old records retained = %v, want ErrRecordLimit", err)
	}
	report := mustSeal(t, barrier)
	if report.Compacted != 2 || report.Records != 0 {
		t.Fatalf("Seal = %+v, want the two historical records compacted", report)
	}
	mustAdvance(t, barrier)
	mustArrive(t, barrier, "w3")
	receipt := mustArrive(t, barrier, "w4")
	if !receipt.Complete {
		t.Fatalf("Arrive after the quota was released = %+v, want a complete generation", receipt)
	}
}

func TestSealStaysWithinBudget(t *testing.T) {
	cfg := testBarrierConfig()
	cfg.MaxRecords = 16
	cfg.SealBudget = 2
	barrier := newBarrier(t, cfg)
	for epoch := 0; epoch < 3; epoch++ {
		mustArrive(t, barrier, fmt.Sprintf("w%d-a", epoch))
		mustArrive(t, barrier, fmt.Sprintf("w%d-b", epoch))
		mustAdvance(t, barrier)
	}
	if got := barrier.RecordCount(); got != 6 {
		t.Fatalf("RecordCount() = %d, want 6", got)
	}
	first := mustSeal(t, barrier)
	if first.Examined != 2 || first.Compacted != 2 || first.Kept != 4 || first.BudgetLeft != 0 || first.Records != 4 {
		t.Fatalf("first Seal = %+v, want two records compacted", first)
	}
	second := mustSeal(t, barrier)
	if second.Examined != 2 || second.Compacted != 2 || second.Kept != 2 || second.Records != 2 {
		t.Fatalf("second Seal = %+v, want two more records compacted", second)
	}
	third := mustSeal(t, barrier)
	if third.Examined != 2 || third.Compacted != 2 || third.Kept != 0 || third.Records != 0 {
		t.Fatalf("third Seal = %+v, want the last records compacted", third)
	}
	empty := mustSeal(t, barrier)
	if empty.Examined != 0 || empty.Compacted != 0 || empty.BudgetLeft != cfg.SealBudget || empty.Generation != third.Generation {
		t.Fatalf("empty Seal = %+v, want no change", empty)
	}
	if got := barrier.SealedEpochCount(); got != 3 {
		t.Fatalf("SealedEpochCount() = %d, want the three summaries preserved", got)
	}
}

func TestAuditReconcilesArrivalsAndRecords(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	mustArrive(t, barrier, "w1")
	audit, err := barrier.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Generation != 1 || audit.Arrived != 1 || audit.Records != 1 || audit.Workers != 1 {
		t.Fatalf("Audit() = %+v, want one arrival and one record", audit)
	}
	mustArrive(t, barrier, "w2")
	mustAdvance(t, barrier)
	audit, err = barrier.Audit()
	if err != nil {
		t.Fatalf("Audit after Advance: %v", err)
	}
	if !audit.Consistent || audit.Generation != 2 || audit.Arrived != 0 || audit.Records != 2 {
		t.Fatalf("Audit() after Advance = %+v, want an empty current generation and two records", audit)
	}
	mustSeal(t, barrier)
	audit, err = barrier.Audit()
	if err != nil {
		t.Fatalf("Audit after Seal: %v", err)
	}
	if !audit.Consistent || audit.Records != 0 {
		t.Fatalf("Audit() after Seal = %+v, want a consistent compacted barrier", audit)
	}
}

func TestSnapshotRoundTripKeepsBarrier(t *testing.T) {
	cfg := testBarrierConfig()
	cfg.MaxRecords = 8
	barrier := newBarrier(t, cfg)
	mustArrive(t, barrier, "w1")
	mustArrive(t, barrier, "w2")
	mustAdvance(t, barrier)
	mustArrive(t, barrier, "w3")
	generation := barrier.Generation()
	data, err := barrier.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewEpochBarrier(impl.BarrierConfig{
		Expected:          3,
		InitialGeneration: 1,
		MaxRecords:        1,
		SealBudget:        1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.ArrivalCount(); got != 1 {
		t.Fatalf("ArrivalCount() after restore = %d, want 1", got)
	}
	if got := fresh.Arrivals(); len(got) != 1 || got[0] != "w3" {
		t.Fatalf("Arrivals() after restore = %+v, want w3", got)
	}
	if got := fresh.RecordCount(); got != 3 {
		t.Fatalf("RecordCount() after restore = %d, want 3", got)
	}
	if got := fresh.SealedEpochCount(); got != 1 {
		t.Fatalf("SealedEpochCount() after restore = %d, want 1", got)
	}
	if got := fresh.PendingRecords(); got != 2 {
		t.Fatalf("PendingRecords() after restore = %d, want 2", got)
	}
	receipt := mustArrive(t, fresh, "w4")
	if !receipt.Complete {
		t.Fatalf("Arrive after restore = %+v, want the restored generation completed", receipt)
	}
	advance := mustAdvance(t, fresh)
	if advance.From != generation || advance.To != generation+1 {
		t.Fatalf("Advance after restore = %+v, want %d to %d", advance, generation, generation+1)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	barrier := newBarrier(t, testBarrierConfig())
	mustArrive(t, barrier, "w1")
	good, err := barrier.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-barrier-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := barrier.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := barrier.ArrivalCount(); got != 1 {
			t.Fatalf("ArrivalCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := barrier.RecordCount(); got != 1 {
			t.Fatalf("RecordCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := barrier.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	mustArrive(t, barrier, "w2")
	if !barrier.Complete() {
		t.Fatal("Complete() after the rejected payloads = false, want the live generation completed")
	}
}

func TestParallelArrivalsSeparateWorkers(t *testing.T) {
	cfg := testBarrierConfig()
	cfg.Expected = 6
	cfg.MaxRecords = 16
	barrier := newBarrier(t, cfg)
	const workers = 6
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			workerID := fmt.Sprintf("w%d", index)
			if _, err := barrier.Arrive(barrier.Generation(), workerID); err != nil {
				failures <- fmt.Errorf("Arrive(%s): %w", workerID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel arrival: %v", err)
	}
	if !barrier.Complete() {
		t.Fatal("Complete() = false, want six distinct arrivals")
	}
	if got := barrier.ArrivalCount(); got != workers {
		t.Fatalf("ArrivalCount() = %d, want %d", got, workers)
	}
	if got := len(barrier.Arrivals()); got != workers {
		t.Fatalf("len(Arrivals()) = %d, want %d", got, workers)
	}
	if got := barrier.RecordCount(); got != workers {
		t.Fatalf("RecordCount() = %d, want %d", got, workers)
	}
	stats := barrier.Stats()
	if stats.Arrivals != workers || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want six arrivals at generation 1", stats)
	}
}
