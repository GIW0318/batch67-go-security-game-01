package task

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-span-export-queue-01"
)

func testQueueConfig() impl.Config {
	return impl.Config{
		CapacitySpans: 4,
		MaxBatchSpans: 2,
		MaxSpanBytes:  128,
		MaxOpenSpans:  4,
	}
}

func newTestQueue() *impl.SpanExportQueue {
	return impl.NewSpanExportQueue(testQueueConfig())
}

func mustStartSpan(t *testing.T, q *impl.SpanExportQueue, traceID, spanID string, at time.Time) impl.SpanRef {
	t.Helper()
	ref, err := q.Start(traceID, spanID, at)
	if err != nil {
		t.Fatalf("Start(%q, %q): %v", traceID, spanID, err)
	}
	return ref
}

func mustEndSpan(t *testing.T, q *impl.SpanExportQueue, ref impl.SpanRef, sizeBytes int, at time.Time) impl.Span {
	t.Helper()
	span, err := q.End(ref, sizeBytes, at)
	if err != nil {
		t.Fatalf("End(%q): %v", ref.SpanID, err)
	}
	return span
}

func TestConfigureValidatesCapacityAndBatchBounds(t *testing.T) {
	cfg := impl.Config{CapacitySpans: 8, MaxBatchSpans: 4, MaxSpanBytes: 64, MaxOpenSpans: 6}
	q := impl.NewSpanExportQueue(cfg)
	if err := q.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := q.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	badBatch := cfg
	badBatch.MaxBatchSpans = cfg.CapacitySpans + 1
	if err := q.Configure(badBatch); !errors.Is(err, impl.ErrInvalidQueueConfig) {
		t.Fatalf("Configure(batch above capacity) = %v, want ErrInvalidQueueConfig", err)
	}
	huge := impl.Config{CapacitySpans: 1 << 20, MaxBatchSpans: 1, MaxSpanBytes: 1 << 20, MaxOpenSpans: 1}
	if err := q.Configure(huge); !errors.Is(err, impl.ErrInvalidQueueConfig) {
		t.Fatalf("Configure(byte bound above ceiling) = %v, want ErrInvalidQueueConfig", err)
	}
	if got := q.Config(); got != cfg {
		t.Fatalf("Config() after rejections = %+v, want the accepted %+v", got, cfg)
	}
}

func TestStartRejectsBlankDuplicateAndUnknownEnd(t *testing.T) {
	q := newTestQueue()
	if _, err := q.Start("", "span-2a", time.Unix(100, 0)); !errors.Is(err, impl.ErrBlankSpanID) {
		t.Fatalf("Start(blank trace) = %v, want ErrBlankSpanID", err)
	}
	ref, err := q.Start("trace-2", "span-2a", time.Unix(100, 0))
	if err != nil {
		t.Fatalf("Start(first): %v", err)
	}
	if ref.Handle == 0 || ref.Generation != 1 || ref.SpanID != "span-2a" || ref.TraceID != "trace-2" {
		t.Fatalf("reference = %+v, want a generation-one handle for span-2a", ref)
	}
	if _, err := q.Start("trace-2", "span-2a", time.Unix(101, 0)); !errors.Is(err, impl.ErrDuplicateSpanStart) {
		t.Fatalf("Start(duplicate) = %v, want ErrDuplicateSpanStart", err)
	}
	badHandle := impl.SpanRef{TraceID: "trace-2", SpanID: "span-2a", Handle: ref.Handle + 1, Generation: ref.Generation}
	if _, err := q.End(badHandle, 16, time.Unix(102, 0)); !errors.Is(err, impl.ErrSpanRefMismatch) {
		t.Fatalf("End(wrong handle) = %v, want ErrSpanRefMismatch", err)
	}
	missing := impl.SpanRef{TraceID: "trace-2", SpanID: "span-missing", Handle: ref.Handle, Generation: ref.Generation}
	if _, err := q.End(missing, 16, time.Unix(102, 0)); !errors.Is(err, impl.ErrSpanNotFound) {
		t.Fatalf("End(unknown span) = %v, want ErrSpanNotFound", err)
	}
}

func TestEndQueuesSpanAndConsumesCapacity(t *testing.T) {
	q := newTestQueue()
	ref := mustStartSpan(t, q, "trace-3", "span-3a", time.Unix(110, 0))
	span, err := q.End(ref, 48, time.Unix(111, 0))
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	if span.SpanID != "span-3a" || span.TraceID != "trace-3" || span.Bytes != 48 {
		t.Fatalf("finished span = %+v, want span-3a with 48 bytes", span)
	}
	if span.Sequence != 1 || span.Generation != 1 {
		t.Fatalf("sequence/generation = %d/%d, want 1/1", span.Sequence, span.Generation)
	}
	if !span.StartedAt.Equal(time.Unix(110, 0)) || !span.EndedAt.Equal(time.Unix(111, 0)) {
		t.Fatalf("timestamps = %v/%v, want the supplied start and end", span.StartedAt, span.EndedAt)
	}
	state, ok := q.Lookup("span-3a")
	if !ok || state.State != impl.SpanBatched || state.Span.Sequence != 1 || state.BatchID == "" {
		t.Fatalf("lookup = %+v/%v, want one batched span with a batch identifier", state, ok)
	}
	stats := q.Stats()
	if stats.OpenSpans != 0 || stats.BatchedSpans != 1 || stats.ResidentSpans != 1 || stats.Batches != 1 {
		t.Fatalf("stats = %+v, want one resident batched span in one batch", stats)
	}
	if stats.Started != 1 || stats.Ended != 1 || stats.Exported != 0 || stats.Dropped != 0 {
		t.Fatalf("counters = %+v, want one start and one end with no export or drop", stats)
	}
}

func TestEndQueuesSpan(t *testing.T) {
	q := newTestQueue()
	ref := mustStartSpan(t, q, "trace-4", "span-4a", time.Unix(120, 0))
	span, err := q.End(ref, 16, time.Unix(121, 0))
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	if span.SpanID != "span-4a" || span.TraceID != "trace-4" || span.Bytes != 16 {
		t.Fatalf("finished span = %+v, want span-4a with 16 bytes", span)
	}
	if span.Sequence != 1 || span.Generation != 1 {
		t.Fatalf("sequence/generation = %d/%d, want 1/1", span.Sequence, span.Generation)
	}
	stats := q.Stats()
	if stats.ResidentSpans != 1 || stats.Ended != 1 || stats.BatchedSpans != 1 {
		t.Fatalf("stats = %+v, want one ended and batched span", stats)
	}
}

func TestEndRejectsWhenOpenBatchIsFull(t *testing.T) {
	q := newTestQueue()
	for i, spanID := range []string{"span-5a", "span-5b"} {
		ref := mustStartSpan(t, q, "trace-5", spanID, time.Unix(int64(150+i), 0))
		mustEndSpan(t, q, ref, 24, time.Unix(int64(151+i), 0))
	}
	ref := mustStartSpan(t, q, "trace-5", "span-5c", time.Unix(160, 0))
	if _, err := q.End(ref, 24, time.Unix(161, 0)); !errors.Is(err, impl.ErrExportBatchFull) {
		t.Fatalf("End(full open batch) = %v, want ErrExportBatchFull", err)
	}
	if state, ok := q.Lookup("span-5c"); !ok || state.State != impl.SpanOpen {
		t.Fatalf("span-5c after rejected end = %+v/%v, want it left open", state, ok)
	}
	if _, err := q.Export(2); err != nil {
		t.Fatalf("Export(first batch): %v", err)
	}
	if _, err := q.End(ref, 24, time.Unix(162, 0)); err != nil {
		t.Fatalf("End after making room: %v", err)
	}
	stats := q.Stats()
	if stats.BatchedSpans != 3 || stats.Batches != 2 || stats.ResidentSpans != 3 {
		t.Fatalf("stats = %+v, want three resident spans in two batches", stats)
	}
	if stats.Rejected != 1 {
		t.Fatalf("rejected = %d, want 1", stats.Rejected)
	}
}

func TestExportSealsBatchAndRejectsBadSizes(t *testing.T) {
	q := newTestQueue()
	ref := mustStartSpan(t, q, "trace-6", "span-6a", time.Unix(170, 0))
	mustEndSpan(t, q, ref, 32, time.Unix(171, 0))
	if _, err := q.Export(0); !errors.Is(err, impl.ErrInvalidBatchSize) {
		t.Fatalf("Export(0) = %v, want ErrInvalidBatchSize", err)
	}
	if _, err := q.Export(3); !errors.Is(err, impl.ErrInvalidBatchSize) {
		t.Fatalf("Export(above batch bound) = %v, want ErrInvalidBatchSize", err)
	}
	batch, err := q.Export(2)
	if err != nil {
		t.Fatalf("Export(2): %v", err)
	}
	if batch.BatchID == "" || !batch.Sealed || batch.SpanCount != 1 || len(batch.Spans) != 1 {
		t.Fatalf("batch = %+v, want one sealed span with an identifier", batch)
	}
	if batch.Bytes != 32 || batch.Generation != 1 || batch.Spans[0].SpanID != "span-6a" {
		t.Fatalf("batch contents = %+v, want span-6a with 32 bytes at generation 1", batch)
	}
	stats := q.Stats()
	if stats.Exported != 1 || stats.Batches != 1 || stats.ResidentSpans != 1 {
		t.Fatalf("stats = %+v, want one exported span still resident in one batch", stats)
	}
	if _, err := q.Export(2); !errors.Is(err, impl.ErrExportBatchNotFound) {
		t.Fatalf("Export(empty) = %v, want ErrExportBatchNotFound", err)
	}
}

func TestFlushSealsBatch(t *testing.T) {
	q := newTestQueue()
	for i, spanID := range []string{"span-7a", "span-7b"} {
		ref := mustStartSpan(t, q, "trace-7", spanID, time.Unix(int64(180+i), 0))
		mustEndSpan(t, q, ref, 40, time.Unix(int64(181+i), 0))
	}
	batch, err := q.Export(2)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	result, err := q.Flush(batch.BatchID)
	if err != nil {
		t.Fatalf("Flush(%q): %v", batch.BatchID, err)
	}
	if result.BatchID != batch.BatchID {
		t.Fatalf("flushed batch = %q, want %q", result.BatchID, batch.BatchID)
	}
	stats := q.Stats()
	if stats.Batches != 0 || stats.Flushed != 2 {
		t.Fatalf("stats after flush = %+v, want no open batches and two flushed spans", stats)
	}
}

func TestDropCountsOnce(t *testing.T) {
	q := newTestQueue()
	for i, spanID := range []string{"span-8a", "span-8b"} {
		ref := mustStartSpan(t, q, "trace-8", spanID, time.Unix(int64(200+i), 0))
		mustEndSpan(t, q, ref, 28, time.Unix(int64(201+i), 0))
	}
	result, err := q.Drop("span-8a")
	if err != nil {
		t.Fatalf("Drop(span-8a): %v", err)
	}
	if result.Dropped != 1 {
		t.Fatalf("drop counter = %d, want 1", result.Dropped)
	}
	if stats := q.Stats(); stats.Dropped != 1 {
		t.Fatalf("stats dropped = %d, want 1", stats.Dropped)
	}
}

func TestDropIncrementsCounter(t *testing.T) {
	q := newTestQueue()
	for i, spanID := range []string{"span-9a", "span-9b"} {
		ref := mustStartSpan(t, q, "trace-9", spanID, time.Unix(int64(210+i), 0))
		mustEndSpan(t, q, ref, 20, time.Unix(int64(211+i), 0))
	}
	first, err := q.Drop("span-9a")
	if err != nil {
		t.Fatalf("Drop(span-9a): %v", err)
	}
	if first.Dropped != 1 {
		t.Fatalf("first drop counter = %d, want 1", first.Dropped)
	}
	second, err := q.Drop("span-9b")
	if err != nil {
		t.Fatalf("Drop(span-9b): %v", err)
	}
	if second.Dropped != 2 {
		t.Fatalf("second drop counter = %d, want 2", second.Dropped)
	}
	if stats := q.Stats(); stats.Dropped != 2 {
		t.Fatalf("stats dropped = %d, want 2", stats.Dropped)
	}
}

func TestSetCapacityRejectsBelowResident(t *testing.T) {
	q := newTestQueue()
	for i, spanID := range []string{"span-10a", "span-10b"} {
		ref := mustStartSpan(t, q, "trace-10", spanID, time.Unix(int64(230+i), 0))
		mustEndSpan(t, q, ref, 36, time.Unix(int64(231+i), 0))
	}
	if err := q.SetCapacity(1); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("SetCapacity(below resident) = %v, want ErrInvalidCapacity", err)
	}
	if err := q.SetCapacity(0); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("SetCapacity(zero) = %v, want ErrInvalidCapacity", err)
	}
	if err := q.SetCapacity(8); err != nil {
		t.Fatalf("SetCapacity(growth): %v", err)
	}
	if stats := q.Stats(); stats.CapacitySpans != 8 || stats.ResidentSpans != 2 {
		t.Fatalf("stats after growth = %+v, want capacity 8 and resident 2", stats)
	}
	tooLarge := impl.MaxQueueBytes/testQueueConfig().MaxSpanBytes + 1
	if err := q.SetCapacity(tooLarge); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("SetCapacity(above byte ceiling) = %v, want ErrInvalidCapacity", err)
	}
}

func TestLookupTracksOpenQueuedAndBatchedSpans(t *testing.T) {
	q := newTestQueue()
	ref := mustStartSpan(t, q, "trace-11", "span-11a", time.Unix(240, 0))
	openState, ok := q.Lookup("span-11a")
	if !ok || openState.State != impl.SpanOpen || openState.BatchID != "" || openState.Span.Bytes != 0 {
		t.Fatalf("open lookup = %+v/%v, want an open span without a batch", openState, ok)
	}
	span := mustEndSpan(t, q, ref, 44, time.Unix(241, 0))
	queuedState, ok := q.Lookup("span-11a")
	if !ok || queuedState.State != impl.SpanBatched || queuedState.BatchID == "" {
		t.Fatalf("queued lookup = %+v/%v, want a batched span with an identifier", queuedState, ok)
	}
	if queuedState.Span.Sequence != span.Sequence || queuedState.Span.Bytes != 44 {
		t.Fatalf("queued span = %+v, want sequence %d and 44 bytes", queuedState.Span, span.Sequence)
	}
	batch, err := q.Export(2)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	sealedState, ok := q.Lookup("span-11a")
	if !ok || sealedState.State != impl.SpanBatched || sealedState.BatchID != batch.BatchID {
		t.Fatalf("sealed lookup = %+v/%v, want batch %q", sealedState, ok, batch.BatchID)
	}
	if _, err := q.Flush(batch.BatchID); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if _, ok := q.Lookup("span-11a"); ok {
		t.Fatal("acknowledged span is still visible")
	}
}

func TestSnapshotRoundTripPreservesQueueAndStats(t *testing.T) {
	q := newTestQueue()
	refA := mustStartSpan(t, q, "trace-12", "span-12a", time.Unix(250, 0))
	mustEndSpan(t, q, refA, 40, time.Unix(251, 0))
	batch, err := q.Export(2)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	mustStartSpan(t, q, "trace-12", "span-12b", time.Unix(252, 0))
	snap, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	fresh := impl.NewSpanExportQueue(testQueueConfig())
	if err := fresh.Restore(snap); err != nil {
		t.Fatalf("Restore(snapshot): %v", err)
	}
	if !reflect.DeepEqual(fresh.Stats(), snap.Stats) {
		t.Fatalf("restored stats = %+v, want %+v", fresh.Stats(), snap.Stats)
	}
	if fresh.Generation() != snap.Generation+1 {
		t.Fatalf("restored generation = %d, want %d", fresh.Generation(), snap.Generation+1)
	}
	batched, ok := fresh.Lookup("span-12a")
	if !ok || batched.State != impl.SpanBatched || batched.BatchID != batch.BatchID {
		t.Fatalf("restored batched span = %+v/%v, want batch %q", batched, ok, batch.BatchID)
	}
	open, ok := fresh.Lookup("span-12b")
	if !ok || open.State != impl.SpanOpen {
		t.Fatalf("restored open span = %+v/%v, want it still open", open, ok)
	}
}

func TestRestoreRejectsMalformedQueueSnapshot(t *testing.T) {
	q := newTestQueue()
	if err := q.Restore(impl.QueueSnapshot{}); !errors.Is(err, impl.ErrMalformedQueueSnapshot) {
		t.Fatalf("Restore(zero snapshot) = %v, want ErrMalformedQueueSnapshot", err)
	}
	truncated := impl.QueueSnapshot{
		Version: impl.QueueSnapshotVersion,
		Config:  impl.Config{},
	}
	if err := q.Restore(truncated); !errors.Is(err, impl.ErrMalformedQueueSnapshot) {
		t.Fatalf("Restore(truncated configuration) = %v, want ErrMalformedQueueSnapshot", err)
	}
	unsupported := impl.QueueSnapshot{
		Version:      impl.QueueSnapshotVersion + 1,
		Config:       testQueueConfig(),
		Generation:   1,
		NextHandle:   1,
		NextSequence: 1,
		NextBatch:    1,
		Stats:        impl.QueueStats{CapacitySpans: 4},
	}
	if err := q.Restore(unsupported); !errors.Is(err, impl.ErrMalformedQueueSnapshot) {
		t.Fatalf("Restore(unsupported version) = %v, want ErrMalformedQueueSnapshot", err)
	}
	stats := q.Stats()
	if stats.ResidentSpans != 0 || stats.Batches != 0 {
		t.Fatalf("queue changed after rejected restores: %+v", stats)
	}
}

func TestRestoreReplacesState(t *testing.T) {
	snap := impl.QueueSnapshot{
		Version:      impl.QueueSnapshotVersion,
		Config:       testQueueConfig(),
		Generation:   1,
		NextHandle:   3,
		NextSequence: 2,
		NextBatch:    2,
		Batches: []impl.BatchSnapshot{{
			BatchID: "batch-1",
			Sealed:  true,
			Spans: []impl.Span{{
				TraceID: "trace-14", SpanID: "span-14", Bytes: 24, Sequence: 1, Generation: 1,
			}},
		}},
		Stats: impl.QueueStats{BatchedSpans: 1, ResidentSpans: 1, Batches: 1, CapacitySpans: 4, Ended: 1, Exported: 1},
	}
	q := impl.NewSpanExportQueue(testQueueConfig())
	if err := q.Restore(snap); err != nil {
		t.Fatalf("Restore(valid snapshot): %v", err)
	}
	state, ok := q.Lookup("span-14")
	if !ok || state.State != impl.SpanBatched || state.BatchID != "batch-1" || state.Span.Bytes != 24 {
		t.Fatalf("restored span = %+v/%v, want span-14 in batch-1", state, ok)
	}
	stats := q.Stats()
	if stats.ResidentSpans != 1 || stats.BatchedSpans != 1 || stats.Batches != 1 {
		t.Fatalf("restored stats = %+v, want one resident batched span", stats)
	}
}

func TestConcurrentEndAndFlushDoNotPanic(t *testing.T) {
	q := newTestQueue()
	const workers = 8
	const perWorker = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*2+32)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				spanID := fmt.Sprintf("span-15-%d-%d", worker, i)
				ref, err := q.Start("trace-15", spanID, time.Unix(int64(270+i), 0))
				if err != nil {
					if !errors.Is(err, impl.ErrOpenSpanLimit) && !errors.Is(err, impl.ErrQueueAtCapacity) {
						errs <- err
					}
					continue
				}
				if _, err := q.End(ref, 24, time.Unix(int64(271+i), 0)); err != nil {
					if !errors.Is(err, impl.ErrQueueAtCapacity) && !errors.Is(err, impl.ErrExportBatchFull) {
						errs <- err
					}
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 24; i++ {
			batch, err := q.Export(1)
			if err != nil {
				if !errors.Is(err, impl.ErrExportBatchNotFound) && !errors.Is(err, impl.ErrInvalidBatchSize) {
					errs <- err
				}
				continue
			}
			if _, err := q.Flush(batch.BatchID); err != nil &&
				!errors.Is(err, impl.ErrExportBatchNotFound) &&
				!errors.Is(err, impl.ErrBatchAlreadyAcked) {
				errs <- err
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent operation: %v", err)
	}
	if stats := q.Stats(); stats.CapacitySpans != testQueueConfig().CapacitySpans {
		t.Fatalf("capacity gauge = %d, want %d", stats.CapacitySpans, testQueueConfig().CapacitySpans)
	}
}
