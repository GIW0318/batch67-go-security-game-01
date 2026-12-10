package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-audit-log-shipper"
)

func shipperTestConfig() impl.Config {
	return impl.Config{
		MaxBatches:        8,
		MaxEventsPerBatch: 8,
		MaxScopes:         4,
		BatchRetention:    1,
	}
}

func mustSubmitBatch(t *testing.T, s *impl.AuditLogShipper, batchID, scope string, seq uint64, events ...string) impl.BatchRecord {
	t.Helper()
	record, err := s.SubmitBatch(impl.BatchSpec{BatchID: batchID, Scope: scope, Seq: seq, Events: events})
	if err != nil {
		t.Fatalf("SubmitBatch(%q): %v", batchID, err)
	}
	return record
}

func mustSealBatch(t *testing.T, s *impl.AuditLogShipper, batchID string) impl.BatchRecord {
	t.Helper()
	record, err := s.SealBatch(batchID)
	if err != nil {
		t.Fatalf("SealBatch(%q): %v", batchID, err)
	}
	return record
}

func mustAckBatch(t *testing.T, s *impl.AuditLogShipper, batchID string) impl.BatchRecord {
	t.Helper()
	record, err := s.AckBatch(batchID)
	if err != nil {
		t.Fatalf("AckBatch(%q): %v", batchID, err)
	}
	return record
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	if err := s.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := s.Config(); got != shipperTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesBatchAndScopeCaps(t *testing.T) {
	cfg := impl.Config{
		MaxBatches:        2,
		MaxEventsPerBatch: 1,
		MaxScopes:         1,
		BatchRetention:    1,
	}
	s := impl.NewAuditLogShipper(shipperTestConfig())
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustSubmitBatch(t, s, "batch-a", "scope-one", 1, "event-a")
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-too-large", Scope: "scope-one", Seq: 2, Events: []string{"event-b", "event-c"}}); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("oversized batch error = %v, want ErrBatchTooLarge", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-new-scope", Scope: "scope-two", Seq: 1, Events: []string{"event-d"}}); !errors.Is(err, impl.ErrScopeCapacity) {
		t.Fatalf("over-capacity scope error = %v, want ErrScopeCapacity", err)
	}
	mustSubmitBatch(t, s, "batch-b", "scope-one", 2, "event-e")
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-c", Scope: "scope-one", Seq: 3, Events: []string{"event-f"}}); !errors.Is(err, impl.ErrBatchCapacity) {
		t.Fatalf("over-capacity batch error = %v, want ErrBatchCapacity", err)
	}
	if got := s.BatchCount(); got != 2 {
		t.Fatalf("BatchCount = %d, want 2", got)
	}
	stats := s.Stats()
	if stats.Submitted != 2 || stats.Batches != 2 || stats.Events != 2 {
		t.Fatalf("stats = %+v, want two submitted batches with one event each", stats)
	}
}

func TestRotateGenerationStampsBatchesAndCursors(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	first := mustSubmitBatch(t, s, "batch-first", "scope-first", 1, "event-first")
	if first.Generation != 1 || first.Revision != 1 || first.State != impl.BatchOpen {
		t.Fatalf("first batch = %+v, want an open batch at generation 1 revision 1", first)
	}
	if got := s.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := s.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustSubmitBatch(t, s, "batch-second", "scope-first", 2, "event-second")
	if second.Generation != 2 || second.Revision != 2 {
		t.Fatalf("second batch = %+v, want generation 2 at revision 2", second)
	}
	third := mustSubmitBatch(t, s, "batch-third", "scope-second", 1, "event-third")
	if third.Generation != 2 || third.Revision != 3 {
		t.Fatalf("third batch = %+v, want generation 2 at revision 3", third)
	}
	oldCursor, ok := s.Cursor("scope-first")
	if !ok || oldCursor.Generation != 1 || oldCursor.Revision != 1 || oldCursor.Cursor != 0 {
		t.Fatalf("old cursor = %+v/%v, want generation 1 at revision 1", oldCursor, ok)
	}
	newCursor, ok := s.Cursor("scope-second")
	if !ok || newCursor.Generation != 2 || newCursor.Revision != 3 || newCursor.Cursor != 0 {
		t.Fatalf("new cursor = %+v/%v, want generation 2 at revision 3", newCursor, ok)
	}
	if got := s.Revision(); got != 3 {
		t.Fatalf("Revision = %d, want 3", got)
	}
	stats := s.Stats()
	if stats.Batches != 3 || stats.Pending != 3 || stats.Generation != 2 || stats.Revision != 3 {
		t.Fatalf("stats = %+v, want three pending batches at generation 2", stats)
	}
}

func TestSubmitBatchCreatesPendingBatchAndCursor(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	record := mustSubmitBatch(t, s, "batch-main", "scope-main", 1, "event-one", "event-two")
	if record.BatchID != "batch-main" || record.Scope != "scope-main" || record.Seq != 1 {
		t.Fatalf("submitted batch = %+v, want the recorded identifiers", record)
	}
	if record.EventCount != 2 || record.State != impl.BatchOpen || record.Attempts != 0 {
		t.Fatalf("submitted batch = %+v, want an open batch with two events", record)
	}
	if got := s.BatchCount(); got != 1 {
		t.Fatalf("BatchCount = %d, want 1", got)
	}
	if got := s.PendingCount(); got != 1 {
		t.Fatalf("PendingCount = %d, want 1", got)
	}
	if got := s.AckedCount(); got != 0 {
		t.Fatalf("AckedCount = %d, want 0", got)
	}
	cursor, ok := s.Cursor("scope-main")
	if !ok || cursor.Cursor != 0 || cursor.Scope != "scope-main" {
		t.Fatalf("cursor = %+v/%v, want an empty cursor", cursor, ok)
	}
	if value, ok := s.ResolveCursor("scope-main"); !ok || value != 0 {
		t.Fatalf("ResolveCursor = %d/%v, want 0/true", value, ok)
	}
	stats := s.Stats()
	if stats.Submitted != 1 || stats.Events != 2 || stats.Batches != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want one submitted batch with two events", stats)
	}
}

func TestSealAndAckAdvancesCursor(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	mustSubmitBatch(t, s, "batch-one", "scope-one", 1, "event-one")
	sealed := mustSealBatch(t, s, "batch-one")
	if sealed.State != impl.BatchSealed || sealed.Revision != 2 {
		t.Fatalf("sealed batch = %+v, want a sealed batch at revision 2", sealed)
	}
	acked := mustAckBatch(t, s, "batch-one")
	if acked.State != impl.BatchAcked || acked.Revision != 3 {
		t.Fatalf("acked batch = %+v, want an acknowledged batch at revision 3", acked)
	}
	if got := s.AckedCount(); got != 1 {
		t.Fatalf("AckedCount = %d, want 1", got)
	}
	if got := s.PendingCount(); got != 0 {
		t.Fatalf("PendingCount = %d, want 0", got)
	}
	cursor, ok := s.Cursor("scope-one")
	if !ok || cursor.Cursor != 1 || cursor.Revision != 3 {
		t.Fatalf("cursor = %+v/%v, want cursor 1 at revision 3", cursor, ok)
	}
	if _, err := s.AckBatch("batch-one"); !errors.Is(err, impl.ErrBatchAlreadyAcked) {
		t.Fatalf("repeated acknowledge error = %v, want ErrBatchAlreadyAcked", err)
	}
	if got := s.AckedCount(); got != 1 {
		t.Fatalf("AckedCount after repeated acknowledge = %d, want 1", got)
	}
	if value, _ := s.ResolveCursor("scope-one"); value != 1 {
		t.Fatalf("cursor after repeated acknowledge = %d, want 1", value)
	}
	stats := s.Stats()
	if stats.Sealed != 1 || stats.Acks != 1 || stats.Acked != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one seal and one acknowledgement", stats)
	}
}

func TestCursorWaitsForSequenceGap(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	mustSubmitBatch(t, s, "batch-first", "scope-gap", 1, "event-one")
	mustSubmitBatch(t, s, "batch-second", "scope-gap", 2, "event-two")
	mustSealBatch(t, s, "batch-first")
	mustSealBatch(t, s, "batch-second")
	mustAckBatch(t, s, "batch-second")
	if value, _ := s.ResolveCursor("scope-gap"); value != 0 {
		t.Fatalf("cursor with a gap = %d, want 0", value)
	}
	if got := s.AckedCount(); got != 1 {
		t.Fatalf("AckedCount = %d, want 1", got)
	}
	mustAckBatch(t, s, "batch-first")
	if value, _ := s.ResolveCursor("scope-gap"); value != 2 {
		t.Fatalf("cursor after the gap closed = %d, want 2", value)
	}
	cursor, ok := s.Cursor("scope-gap")
	if !ok || cursor.Cursor != 2 {
		t.Fatalf("cursor = %+v/%v, want cursor 2", cursor, ok)
	}
	stats := s.Stats()
	if stats.Acks != 2 || stats.Acked != 2 {
		t.Fatalf("stats = %+v, want two acknowledgements", stats)
	}
}

func TestFailAndRetryBatch(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	mustSubmitBatch(t, s, "batch-retry", "scope-retry", 1, "event-one")
	mustSealBatch(t, s, "batch-retry")
	failed, err := s.FailBatch("batch-retry", "network")
	if err != nil {
		t.Fatalf("FailBatch: %v", err)
	}
	if failed.State != impl.BatchFailed || failed.Attempts != 1 || failed.Revision != 3 {
		t.Fatalf("failed batch = %+v, want a failed batch at revision 3", failed)
	}
	retried, err := s.RetryBatch("batch-retry")
	if err != nil {
		t.Fatalf("RetryBatch: %v", err)
	}
	if retried.State != impl.BatchOpen || retried.Attempts != 1 || retried.Revision != 4 {
		t.Fatalf("retried batch = %+v, want an open batch at revision 4", retried)
	}
	mustSealBatch(t, s, "batch-retry")
	acked := mustAckBatch(t, s, "batch-retry")
	if acked.State != impl.BatchAcked || acked.Attempts != 1 {
		t.Fatalf("acked batch = %+v, want an acknowledged batch with one attempt", acked)
	}
	stats := s.Stats()
	if stats.Failures != 1 || stats.Retries != 1 || stats.Acks != 1 || stats.Sealed != 2 {
		t.Fatalf("stats = %+v, want one failure, one retry and one acknowledgement", stats)
	}
}

func TestRejectEmptyDuplicateAndUnknownInputs(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	if _, err := s.SubmitBatch(impl.BatchSpec{Scope: "scope-one", Seq: 1, Events: []string{"event"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-no-scope", Seq: 1, Events: []string{"event"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty scope error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-no-seq", Scope: "scope-one", Events: []string{"event"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero sequence error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-no-events", Scope: "scope-one", Seq: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty event list error = %v, want ErrInvalidArgument", err)
	}
	mustSubmitBatch(t, s, "batch-dup", "scope-dup", 1, "event-one")
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-dup", Scope: "scope-dup", Seq: 2, Events: []string{"event-two"}}); !errors.Is(err, impl.ErrBatchExists) {
		t.Fatalf("duplicate batch error = %v, want ErrBatchExists", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-other", Scope: "scope-dup", Seq: 1, Events: []string{"event-two"}}); !errors.Is(err, impl.ErrSequenceExists) {
		t.Fatalf("duplicate sequence error = %v, want ErrSequenceExists", err)
	}
	if _, ok := s.Batch("batch-missing"); ok {
		t.Fatal("Batch(missing) returned a record")
	}
	if _, err := s.SealBatch("batch-missing"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown seal error = %v, want ErrBatchNotFound", err)
	}
	if _, err := s.AckBatch("batch-missing"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown acknowledge error = %v, want ErrBatchNotFound", err)
	}
	if _, err := s.FailBatch("batch-missing", "reason"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown failure error = %v, want ErrBatchNotFound", err)
	}
	if _, err := s.RetryBatch("batch-missing"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown retry error = %v, want ErrBatchNotFound", err)
	}
	if _, err := s.FailBatch("batch-dup", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty failure reason error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.AckBatch("batch-dup"); !errors.Is(err, impl.ErrBatchState) {
		t.Fatalf("acknowledge of an open batch error = %v, want ErrBatchState", err)
	}
	if _, err := s.RetryBatch("batch-dup"); !errors.Is(err, impl.ErrBatchState) {
		t.Fatalf("retry of an open batch error = %v, want ErrBatchState", err)
	}
	if got := s.BatchCount(); got != 1 {
		t.Fatalf("BatchCount after rejected inputs = %d, want 1", got)
	}
	stats := s.Stats()
	if stats.Submitted != 1 || stats.Batches != 1 || stats.Acks != 0 || stats.Failures != 0 {
		t.Fatalf("stats = %+v, want one submitted batch", stats)
	}
}

func TestBatchCapacityReleasesAfterCompaction(t *testing.T) {
	cfg := shipperTestConfig()
	cfg.MaxBatches = 2
	s := impl.NewAuditLogShipper(cfg)
	mustSubmitBatch(t, s, "batch-cap-one", "scope-cap-one", 1, "event-one")
	mustSubmitBatch(t, s, "batch-cap-two", "scope-cap-two", 1, "event-two")
	mustSealBatch(t, s, "batch-cap-one")
	mustSealBatch(t, s, "batch-cap-two")
	mustAckBatch(t, s, "batch-cap-one")
	mustAckBatch(t, s, "batch-cap-two")
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-cap-three", Scope: "scope-cap-three", Seq: 1, Events: []string{"event-three"}}); !errors.Is(err, impl.ErrBatchCapacity) {
		t.Fatalf("over-capacity batch error = %v, want ErrBatchCapacity", err)
	}
	if got := s.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := s.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedBatches != 0 || report.RemainingBatches != 2 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := s.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = s.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedBatches != 2 || report.RemainingBatches != 0 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want both batches reclaimed", report)
	}
	if got := s.BatchCount(); got != 0 {
		t.Fatalf("BatchCount after compaction = %d, want 0", got)
	}
	if value, ok := s.ResolveCursor("scope-cap-one"); !ok || value != 1 {
		t.Fatalf("cursor after compaction = %d/%v, want 1/true", value, ok)
	}
	mustSubmitBatch(t, s, "batch-cap-three", "scope-cap-three", 1, "event-three")
	if got := s.BatchCount(); got != 1 {
		t.Fatalf("BatchCount after reuse = %d, want 1", got)
	}
	stats := s.Stats()
	if stats.Compactions != 2 || stats.ReclaimedBatches != 2 || stats.Acks != 2 || stats.Submitted != 3 {
		t.Fatalf("stats = %+v, want two compactions and three submissions", stats)
	}
	if last := s.LastCompaction(); last.ReclaimedBatches != 2 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestScopeAndEventCapacityLimits(t *testing.T) {
	cfg := shipperTestConfig()
	cfg.MaxScopes = 1
	cfg.MaxEventsPerBatch = 2
	s := impl.NewAuditLogShipper(cfg)
	mustSubmitBatch(t, s, "batch-one", "scope-one", 1, "event-one")
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-two", Scope: "scope-two", Seq: 1, Events: []string{"event-two"}}); !errors.Is(err, impl.ErrScopeCapacity) {
		t.Fatalf("over-capacity scope error = %v, want ErrScopeCapacity", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-three", Scope: "scope-one", Seq: 2, Events: []string{"event-a", "event-b", "event-c"}}); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("oversized event list error = %v, want ErrBatchTooLarge", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-four", Scope: "scope-one", Seq: 2, Events: []string{""}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty event id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.SubmitBatch(impl.BatchSpec{BatchID: "batch-five", Scope: "scope-one", Seq: 2, Events: []string{"event-a", "event-a"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate event id error = %v, want ErrInvalidArgument", err)
	}
	if got := s.BatchCount(); got != 1 {
		t.Fatalf("BatchCount after rejected inputs = %d, want 1", got)
	}
	stats := s.Stats()
	if stats.Submitted != 1 || stats.Events != 1 || stats.Batches != 1 {
		t.Fatalf("stats = %+v, want one submitted batch with one event", stats)
	}
}

func TestBatchesAndCursorsAreOrdered(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	mustSubmitBatch(t, s, "batch-b", "scope-b", 1, "event-b")
	mustSubmitBatch(t, s, "batch-a", "scope-a", 1, "event-a")
	mustSubmitBatch(t, s, "batch-c", "scope-a", 2, "event-c")
	batches := s.Batches()
	if len(batches) != 3 || batches[0].BatchID != "batch-a" || batches[1].BatchID != "batch-b" || batches[2].BatchID != "batch-c" {
		t.Fatalf("Batches = %+v, want identifier order", batches)
	}
	cursors := s.Cursors()
	if len(cursors) != 2 || cursors[0].Scope != "scope-a" || cursors[1].Scope != "scope-b" {
		t.Fatalf("Cursors = %+v, want scope order", cursors)
	}
	if got := s.CursorCount(); got != 2 {
		t.Fatalf("CursorCount = %d, want 2", got)
	}
	if got := s.BatchCount(); got != 3 {
		t.Fatalf("BatchCount = %d, want 3", got)
	}
	stats := s.Stats()
	if stats.Submitted != 3 || stats.Events != 3 || stats.Revision != 3 {
		t.Fatalf("stats = %+v, want three submissions at revision 3", stats)
	}
}

func TestPendingAndAckedCountsTrackBatchStates(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	mustSubmitBatch(t, s, "batch-one", "scope-one", 1, "event-one")
	mustSubmitBatch(t, s, "batch-two", "scope-two", 1, "event-two")
	mustSubmitBatch(t, s, "batch-three", "scope-three", 1, "event-three")
	mustSealBatch(t, s, "batch-one")
	mustSealBatch(t, s, "batch-two")
	mustAckBatch(t, s, "batch-one")
	if _, err := s.FailBatch("batch-two", "timeout"); err != nil {
		t.Fatalf("FailBatch: %v", err)
	}
	if got := s.BatchCount(); got != 3 {
		t.Fatalf("BatchCount = %d, want 3", got)
	}
	if got := s.PendingCount(); got != 1 {
		t.Fatalf("PendingCount = %d, want 1", got)
	}
	if got := s.AckedCount(); got != 1 {
		t.Fatalf("AckedCount = %d, want 1", got)
	}
	if value, _ := s.ResolveCursor("scope-one"); value != 1 {
		t.Fatalf("acknowledged cursor = %d, want 1", value)
	}
	if value, _ := s.ResolveCursor("scope-two"); value != 0 {
		t.Fatalf("failed cursor = %d, want 0", value)
	}
	stats := s.Stats()
	if stats.Batches != 3 || stats.Pending != 1 || stats.Acked != 1 || stats.Failed != 1 || stats.Failures != 1 {
		t.Fatalf("stats = %+v, want one pending, one acknowledged and one failed batch", stats)
	}
}

func TestCompactReclaimsTerminalBatchesWithoutRewindingCursor(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	mustSubmitBatch(t, s, "batch-one", "scope-one", 1, "event-one")
	mustSubmitBatch(t, s, "batch-two", "scope-one", 2, "event-two")
	mustSealBatch(t, s, "batch-one")
	mustSealBatch(t, s, "batch-two")
	mustAckBatch(t, s, "batch-one")
	if _, err := s.FailBatch("batch-two", "timeout"); err != nil {
		t.Fatalf("FailBatch: %v", err)
	}
	if got := s.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := s.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedBatches != 0 || report.RemainingBatches != 2 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := s.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = s.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedBatches != 2 || report.RemainingBatches != 0 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want both terminal batches reclaimed", report)
	}
	if _, ok := s.Batch("batch-one"); ok {
		t.Fatal("reclaimed acknowledged batch is still stored")
	}
	if _, ok := s.Batch("batch-two"); ok {
		t.Fatal("reclaimed failed batch is still stored")
	}
	if value, ok := s.ResolveCursor("scope-one"); !ok || value != 1 {
		t.Fatalf("cursor after compaction = %d/%v, want 1/true", value, ok)
	}
	if cursors := s.Cursors(); len(cursors) != 1 || cursors[0].Scope != "scope-one" {
		t.Fatalf("Cursors after compaction = %+v, want the surviving scope", cursors)
	}
	stats := s.Stats()
	if stats.Compactions != 2 || stats.ReclaimedBatches != 2 || stats.Acks != 1 || stats.Failures != 1 {
		t.Fatalf("stats = %+v, want two compactions over one acknowledged and one failed batch", stats)
	}
}

func TestSnapshotRestorePreservesShipper(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	mustSubmitBatch(t, s, "batch-snap-one", "scope-snap-one", 1, "event-one", "event-two")
	mustSubmitBatch(t, s, "batch-snap-two", "scope-snap-two", 1, "event-three")
	mustSealBatch(t, s, "batch-snap-one")
	mustSealBatch(t, s, "batch-snap-two")
	mustAckBatch(t, s, "batch-snap-one")
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewAuditLogShipper(shipperTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.BatchCount(); got != 2 {
		t.Fatalf("restored BatchCount = %d, want 2", got)
	}
	if got := restored.AckedCount(); got != 1 {
		t.Fatalf("restored AckedCount = %d, want 1", got)
	}
	if got := restored.PendingCount(); got != 1 {
		t.Fatalf("restored PendingCount = %d, want 1", got)
	}
	one, ok := restored.Batch("batch-snap-one")
	if !ok || one.State != impl.BatchAcked || one.EventCount != 2 {
		t.Fatalf("restored batch one = %+v/%v, want an acknowledged batch with two events", one, ok)
	}
	two, ok := restored.Batch("batch-snap-two")
	if !ok || two.State != impl.BatchSealed {
		t.Fatalf("restored batch two = %+v/%v, want a sealed batch", two, ok)
	}
	if value, ok := restored.ResolveCursor("scope-snap-one"); !ok || value != 1 {
		t.Fatalf("restored cursor one = %d/%v, want 1/true", value, ok)
	}
	if value, ok := restored.ResolveCursor("scope-snap-two"); !ok || value != 0 {
		t.Fatalf("restored cursor two = %d/%v, want 0/true", value, ok)
	}
	submitted, err := restored.SubmitBatch(impl.BatchSpec{BatchID: "batch-snap-three", Scope: "scope-snap-three", Seq: 1, Events: []string{"event-four"}})
	if err != nil {
		t.Fatalf("SubmitBatch after restore: %v", err)
	}
	if submitted.Revision != 6 || submitted.Generation != 1 {
		t.Fatalf("submitted batch after restore = %+v, want revision 6 at generation 1", submitted)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.BatchCount(); got != 3 {
		t.Fatalf("BatchCount after rejected restore = %d, want 3", got)
	}
	if got := restored.Revision(); got != 6 {
		t.Fatalf("Revision after rejected restore = %d, want 6", got)
	}
	stats := restored.Stats()
	if stats.Submitted != 3 || stats.Sealed != 2 || stats.Acks != 1 || stats.Events != 4 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one submission", stats)
	}
}

func TestConcurrentAckDistinctBatches(t *testing.T) {
	s := impl.NewAuditLogShipper(shipperTestConfig())
	const workerCount = 8
	for i := 0; i < workerCount; i++ {
		batchID := fmt.Sprintf("batch-concurrent-%02d", i)
		scope := fmt.Sprintf("scope-concurrent-%02d", i)
		mustSubmitBatch(t, s, batchID, scope, 1, fmt.Sprintf("event-%02d", i))
		mustSealBatch(t, s, batchID)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	failures := make(chan error, workerCount)
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			record, err := s.AckBatch(fmt.Sprintf("batch-concurrent-%02d", index))
			if err != nil {
				failures <- fmt.Errorf("AckBatch(%d): %w", index, err)
				return
			}
			if record.State != impl.BatchAcked {
				failures <- fmt.Errorf("acknowledged batch %d = %+v", index, record)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent acknowledge: %v", err)
	}
	if got := s.AckedCount(); got != workerCount {
		t.Fatalf("AckedCount = %d, want %d", got, workerCount)
	}
	if got := s.PendingCount(); got != 0 {
		t.Fatalf("PendingCount = %d, want 0", got)
	}
	if got := s.CursorCount(); got != workerCount {
		t.Fatalf("CursorCount = %d, want %d", got, workerCount)
	}
	for i := 0; i < workerCount; i++ {
		scope := fmt.Sprintf("scope-concurrent-%02d", i)
		cursor, ok := s.Cursor(scope)
		if !ok || cursor.Cursor != 1 {
			t.Fatalf("cursor %d = %+v/%v, want cursor 1", i, cursor, ok)
		}
	}
	stats := s.Stats()
	if stats.Acks != workerCount || stats.Acked != workerCount || stats.Sealed != workerCount {
		t.Fatalf("stats = %+v, want %d acknowledgements", stats, workerCount)
	}
}
