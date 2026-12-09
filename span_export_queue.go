// Package task implements a bounded export queue for finished spans.
//
// A queue owns one table of spans that are still being recorded, an ordered
// table of export batches, a resident capacity measured in spans, a set of
// cumulative counters and a queue generation. Every finished span consumes
// exactly one unit of resident capacity when it enters an open batch. Sealing
// a batch with Export moves no capacity: the spans stay resident until Flush
// acknowledges the batch. Dropping a queued span releases its unit exactly
// once. A successful Restore replaces the whole queue atomically, advances the
// queue generation, mints fresh span handles and therefore fences every span
// reference captured before the restore.
package task

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Errors reported while validating queue configuration, starting and ending
// spans, sealing and acknowledging export batches, dropping queued spans and
// restoring snapshots.
var (
	ErrInvalidQueueConfig     = errors.New("span export queue: invalid configuration")
	ErrBlankSpanID            = errors.New("span export queue: blank span identifier")
	ErrDuplicateSpanStart     = errors.New("span export queue: span already started")
	ErrSpanNotFound           = errors.New("span export queue: span not found")
	ErrSpanAlreadyEnded       = errors.New("span export queue: span already ended")
	ErrOpenSpanLimit          = errors.New("span export queue: open span limit reached")
	ErrQueueAtCapacity        = errors.New("span export queue: span capacity exhausted")
	ErrInvalidSpanSize        = errors.New("span export queue: invalid span size")
	ErrInvalidBatchSize       = errors.New("span export queue: invalid batch size")
	ErrExportBatchNotFound    = errors.New("span export queue: export batch not found")
	ErrExportBatchFull        = errors.New("span export queue: export batch is full")
	ErrBatchAlreadyAcked      = errors.New("span export queue: export batch already acknowledged")
	ErrInvalidCapacity        = errors.New("span export queue: invalid capacity")
	ErrClockWentBackwards     = errors.New("span export queue: clock moved backwards")
	ErrStaleQueueGeneration   = errors.New("span export queue: stale queue generation")
	ErrSpanRefMismatch        = errors.New("span export queue: span reference does not match")
	ErrMalformedQueueSnapshot = errors.New("span export queue: malformed snapshot")
)

// Absolute bounds and encoding constants. MaxQueueBytes is the resident memory
// ceiling of one queue. QueueSnapshotVersion is the only snapshot encoding a
// restore accepts.
const (
	MaxQueueBytes        = 64 << 20
	QueueSnapshotVersion = 1
)

// Span states reported by Lookup.
const (
	SpanOpen    = "open"
	SpanBatched = "batched"
)

// Config bounds one span export queue. CapacitySpans is the maximum number of
// resident spans, counting both spans in the open batch and spans held by
// sealed batches that have not been acknowledged. MaxBatchSpans bounds one
// export batch, MaxSpanBytes bounds the attributes of a single span and
// MaxOpenSpans bounds spans that have been started but not ended. A
// configuration is usable only when every field is positive, MaxBatchSpans
// does not exceed CapacitySpans, and the product of CapacitySpans and
// MaxSpanBytes does not exceed MaxQueueBytes.
type Config struct {
	CapacitySpans int
	MaxBatchSpans int
	MaxSpanBytes  int
	MaxOpenSpans  int
}

// SpanRef identifies one live span recording. Generation is the queue
// generation the reference was minted in and Handle is the opaque capability
// for that exact recording. End rejects a reference whose generation or handle
// no longer matches the live recording.
type SpanRef struct {
	TraceID    string
	SpanID     string
	Handle     uint64
	Generation uint64
}

// Span is one finished span held by the queue. Bytes is the recorded attribute
// size, Sequence is unique for the lifetime of the queue and Generation is the
// queue generation that admitted it.
type Span struct {
	TraceID    string
	SpanID     string
	Bytes      int
	StartedAt  time.Time
	EndedAt    time.Time
	Sequence   uint64
	Generation uint64
}

// ExportBatch is one sealed group of spans waiting for acknowledgement.
type ExportBatch struct {
	BatchID    string
	Spans      []Span
	SpanCount  int
	Bytes      int
	Sealed     bool
	Generation uint64
}

// FlushResult reports the capacity released by one acknowledgement.
type FlushResult struct {
	BatchID       string
	ReleasedSpans int
	ResidentSpans int
}

// DropResult reports the capacity released by one dropped span.
type DropResult struct {
	SpanID        string
	ReleasedSpans int
	ResidentSpans int
	Dropped       uint64
}

// SpanState is the lookup view of one span. State is SpanOpen when the span
// has been started but not ended, and SpanBatched when it is held by an export
// batch. BatchID is empty for an open span.
type SpanState struct {
	Span    Span
	State   string
	BatchID string
}

// QueueStats is the cumulative accounting of one queue. OpenSpans, BatchedSpans
// and ResidentSpans are gauges; the remaining counters are monotonic. Batches
// counts sealed batches that have not been acknowledged, and Dropped counts
// successful Drop calls rather than the number of spans removed.
type QueueStats struct {
	OpenSpans     int
	BatchedSpans  int
	Batches       int
	ResidentSpans int
	CapacitySpans int
	Started       uint64
	Ended         uint64
	Exported      uint64
	Flushed       uint64
	Dropped       uint64
	Rejected      uint64
}

// OpenSpanSnapshot is the portable form of one live span recording.
type OpenSpanSnapshot struct {
	TraceID   string
	SpanID    string
	Handle    uint64
	StartedAt time.Time
}

// BatchSnapshot is the portable form of one export batch.
type BatchSnapshot struct {
	BatchID string
	Sealed  bool
	Acked   bool
	Spans   []Span
}

// QueueSnapshot is a complete, self-contained copy of one queue. Spans inside
// batches are ordered by sequence, and batches are ordered by BatchID. The
// snapshot carries the generation, the handle and sequence allocators, the
// open span table, every batch and the cumulative counters.
type QueueSnapshot struct {
	Version      uint64
	Config       Config
	Generation   uint64
	NextHandle   uint64
	NextSequence uint64
	NextBatch    uint64
	Open         []OpenSpanSnapshot
	Batches      []BatchSnapshot
	Stats        QueueStats
}

// SpanExportQueue owns the open span table, the batch table, the resident span
// capacity, the drop counter and the queue generation. Every mutation is
// linearised under one lock so concurrent callers observe complete state
// transitions rather than a mixture of old and new batches.
type SpanExportQueue struct {
	mu            sync.Mutex
	cfg           Config
	generation    uint64
	nextHandle    uint64
	nextSequence  uint64
	nextBatch     uint64
	open          map[string]*openSpan
	batches       map[string]*spanBatch
	order         []string
	acked         map[string]struct{}
	activeBatchID string
	spanIndex     map[string]spanLocation
	resident      int
	stats         QueueStats
	now           time.Time
}

// openSpan is one span that has been started but not ended.
type openSpan struct {
	traceID   string
	spanID    string
	handle    uint64
	startedAt time.Time
}

// spanBatch is one ordered group of finished spans.
type spanBatch struct {
	batchID string
	sealed  bool
	acked   bool
	spans   []Span
}

// spanLocation points from a live span identifier to its ordered batch slot.
// Indices are rebuilt for the suffix after an ordered deletion.
type spanLocation struct {
	batchID string
	index   int
}

// NewSpanExportQueue builds an empty queue at generation one with empty tables.
func NewSpanExportQueue(cfg Config) *SpanExportQueue {
	return &SpanExportQueue{
		cfg:          cfg,
		generation:   1,
		nextHandle:   1,
		nextSequence: 1,
		nextBatch:    1,
		open:         make(map[string]*openSpan),
		batches:      make(map[string]*spanBatch),
		acked:        make(map[string]struct{}),
		spanIndex:    make(map[string]spanLocation),
		now:          time.Unix(0, 0),
	}
}

// Config returns the effective queue configuration.
func (q *SpanExportQueue) Config() Config {
	return q.cfg
}

// Configure validates and installs a new configuration. Every field must be
// positive, MaxBatchSpans must not exceed CapacitySpans, the implied resident
// byte bound must not exceed MaxQueueBytes, and the new capacity must not be
// smaller than the number of spans already resident. A rejected configuration
// leaves the queue unchanged and reports ErrInvalidQueueConfig.
func (q *SpanExportQueue) Configure(cfg Config) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !validQueueConfig(cfg) || cfg.CapacitySpans < q.resident {
		return ErrInvalidQueueConfig
	}

	q.cfg = cfg
	q.syncGaugesLocked()
	return nil
}

// Start begins recording one span and returns its reference. A blank trace or
// span identifier reports ErrBlankSpanID, a span identifier already present in
// the open table or in an export batch reports ErrDuplicateSpanStart, and a
// queue already holding MaxOpenSpans live recordings reports ErrOpenSpanLimit.
// Starting a span consumes no resident capacity; only End does.
func (q *SpanExportQueue) Start(traceID string, spanID string, at time.Time) (SpanRef, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if isBlankIdentifier(traceID) || isBlankIdentifier(spanID) {
		return SpanRef{}, ErrBlankSpanID
	}
	if _, exists := q.open[spanID]; exists {
		return SpanRef{}, ErrDuplicateSpanStart
	}
	if _, exists := q.spanIndex[spanID]; exists {
		return SpanRef{}, ErrDuplicateSpanStart
	}
	if len(q.open) >= q.cfg.MaxOpenSpans {
		return SpanRef{}, ErrOpenSpanLimit
	}

	handle := q.nextHandle
	q.nextHandle++
	q.open[spanID] = &openSpan{
		traceID:   traceID,
		spanID:    spanID,
		handle:    handle,
		startedAt: at,
	}
	q.stats.Started++
	q.syncGaugesLocked()

	return SpanRef{
		TraceID:    traceID,
		SpanID:     spanID,
		Handle:     handle,
		Generation: q.generation,
	}, nil
}

// End finishes one span recording and appends it to the open export batch. The
// reference must match the live queue generation and handle, otherwise
// ErrStaleQueueGeneration or ErrSpanRefMismatch is reported. An unknown or
// already ended span reports ErrSpanNotFound or ErrSpanAlreadyEnded. The byte
// size must be positive and must not exceed MaxSpanBytes, otherwise
// ErrInvalidSpanSize is reported. A full resident capacity reports
// ErrQueueAtCapacity and a current batch that already holds MaxBatchSpans
// reports ErrExportBatchFull; in both cases the span remains open and no
// capacity is consumed. A successful call consumes exactly one resident span,
// assigns the next sequence and returns the stored span.
func (q *SpanExportQueue) End(ref SpanRef, sizeBytes int, at time.Time) (Span, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if ref.Generation != q.generation {
		return Span{}, ErrStaleQueueGeneration
	}

	recording, isOpen := q.open[ref.SpanID]
	if !isOpen {
		if _, finished := q.spanIndex[ref.SpanID]; finished {
			return Span{}, ErrSpanAlreadyEnded
		}
		return Span{}, ErrSpanNotFound
	}
	if ref.TraceID != recording.traceID || ref.Handle != recording.handle {
		return Span{}, ErrSpanRefMismatch
	}
	if sizeBytes <= 0 || sizeBytes > q.cfg.MaxSpanBytes {
		return Span{}, ErrInvalidSpanSize
	}
	if q.resident >= q.cfg.CapacitySpans {
		q.stats.Rejected++
		return Span{}, ErrQueueAtCapacity
	}

	batch := q.writableBatchLocked()
	if batch != nil && len(batch.spans) >= q.cfg.MaxBatchSpans {
		q.stats.Rejected++
		return Span{}, ErrExportBatchFull
	}

	if batch == nil {
		batchID := batchLabel(q.nextBatch)
		q.nextBatch++
		batch = &spanBatch{batchID: batchID}
		q.batches[batchID] = batch
		q.order = append(q.order, batchID)
		q.activeBatchID = batchID
	}

	sequence := q.nextSequence
	q.nextSequence++
	span := Span{
		TraceID:    recording.traceID,
		SpanID:     recording.spanID,
		Bytes:      sizeBytes,
		StartedAt:  recording.startedAt,
		EndedAt:    at,
		Sequence:   sequence,
		Generation: q.generation,
	}

	q.spanIndex[span.SpanID] = spanLocation{
		batchID: batch.batchID,
		index:   len(batch.spans),
	}
	batch.spans = append(batch.spans, span)
	delete(q.open, ref.SpanID)
	q.resident++
	q.stats.Ended++
	q.syncGaugesLocked()

	return cloneSpan(span), nil
}

// Export seals the current open batch and returns it. A non-positive maxSpans,
// a maxSpans above MaxBatchSpans or a current batch larger than maxSpans
// reports ErrInvalidBatchSize. An empty queue without an open batch reports
// ErrExportBatchNotFound. Sealing does not release resident capacity; the
// spans stay resident until Flush acknowledges the returned batch.
func (q *SpanExportQueue) Export(maxSpans int) (ExportBatch, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if maxSpans < 1 || maxSpans > q.cfg.MaxBatchSpans {
		return ExportBatch{}, ErrInvalidBatchSize
	}

	batch := q.writableBatchLocked()
	if batch == nil || len(batch.spans) == 0 {
		return ExportBatch{}, ErrExportBatchNotFound
	}
	if maxSpans < len(batch.spans) {
		return ExportBatch{}, ErrInvalidBatchSize
	}

	batch.sealed = true
	q.activeBatchID = ""
	q.stats.Exported += uint64(len(batch.spans))
	q.syncGaugesLocked()

	return q.exportBatchViewLocked(batch), nil
}

// Flush acknowledges one sealed batch and releases every span it holds. A blank
// or unknown identifier reports ErrExportBatchNotFound and an already
// acknowledged batch reports ErrBatchAlreadyAcked. A successful call releases
// exactly the batch span count, removes the batch and returns the remaining
// resident span count. Flushing the only batch leaves the queue empty.
func (q *SpanExportQueue) Flush(batchID string) (FlushResult, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if isBlankIdentifier(batchID) {
		return FlushResult{}, ErrExportBatchNotFound
	}

	batch, exists := q.batches[batchID]
	if !exists {
		if _, acknowledged := q.acked[batchID]; acknowledged {
			return FlushResult{}, ErrBatchAlreadyAcked
		}
		return FlushResult{}, ErrExportBatchNotFound
	}
	if batch.acked {
		return FlushResult{}, ErrBatchAlreadyAcked
	}

	released := len(batch.spans)
	for _, span := range batch.spans {
		delete(q.spanIndex, span.SpanID)
	}
	delete(q.batches, batchID)
	q.acked[batchID] = struct{}{}
	if q.activeBatchID == batchID {
		q.activeBatchID = ""
	}

	q.resident -= released
	q.stats.Flushed += uint64(released)
	q.syncGaugesLocked()

	return FlushResult{
		BatchID:       batchID,
		ReleasedSpans: released,
		ResidentSpans: q.resident,
	}, nil
}

// Drop removes one queued span and releases its resident capacity exactly
// once. The span may live in the open batch or in a sealed batch that has not
// been acknowledged. A blank, unknown, already dropped or still open span
// reports ErrSpanNotFound. A successful call increments the dropped counter by
// one and never leaves the span visible to Lookup or Export.
func (q *SpanExportQueue) Drop(spanID string) (DropResult, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if isBlankIdentifier(spanID) {
		return DropResult{}, ErrSpanNotFound
	}

	location, exists := q.spanIndex[spanID]
	if !exists {
		return DropResult{}, ErrSpanNotFound
	}
	batch := q.batches[location.batchID]
	if batch == nil {
		delete(q.spanIndex, spanID)
		return DropResult{}, ErrSpanNotFound
	}

	index := location.index
	if index < 0 || index >= len(batch.spans) || batch.spans[index].SpanID != spanID {
		index = -1
		for candidate, span := range batch.spans {
			if span.SpanID == spanID {
				index = candidate
				break
			}
		}
		if index < 0 {
			delete(q.spanIndex, spanID)
			return DropResult{}, ErrSpanNotFound
		}
	}

	oldLength := len(batch.spans)
	copy(batch.spans[index:], batch.spans[index+1:oldLength])
	batch.spans[oldLength-1] = Span{}
	batch.spans = batch.spans[:oldLength-1]
	delete(q.spanIndex, spanID)
	for shifted := index; shifted < len(batch.spans); shifted++ {
		shiftedID := batch.spans[shifted].SpanID
		q.spanIndex[shiftedID] = spanLocation{
			batchID: batch.batchID,
			index:   shifted,
		}
	}

	q.resident--
	q.stats.Dropped++
	q.syncGaugesLocked()

	return DropResult{
		SpanID:        spanID,
		ReleasedSpans: 1,
		ResidentSpans: q.resident,
		Dropped:       q.stats.Dropped,
	}, nil
}

// Lookup returns the current view of one span. A span still being recorded is
// reported in state SpanOpen, a span held by any unacknowledged batch is
// reported in state SpanBatched with its batch identifier, and an unknown or
// dropped span reports false.
func (q *SpanExportQueue) Lookup(spanID string) (SpanState, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if recording, exists := q.open[spanID]; exists {
		return SpanState{
			Span: Span{
				TraceID:   recording.traceID,
				SpanID:    recording.spanID,
				StartedAt: recording.startedAt,
			},
			State: SpanOpen,
		}, true
	}

	location, exists := q.spanIndex[spanID]
	if !exists {
		return SpanState{}, false
	}
	batch := q.batches[location.batchID]
	if batch == nil || location.index < 0 || location.index >= len(batch.spans) {
		return SpanState{}, false
	}

	return SpanState{
		Span:    cloneSpan(batch.spans[location.index]),
		State:   SpanBatched,
		BatchID: batch.batchID,
	}, true
}

// SetCapacity changes the resident span capacity. The new capacity must be
// positive, must not be smaller than the resident span count and must keep the
// implied byte bound within MaxQueueBytes; otherwise ErrInvalidCapacity is
// reported and the capacity is unchanged. Growing the capacity is immediate.
func (q *SpanExportQueue) SetCapacity(spans int) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if spans <= 0 || spans < q.resident || q.cfg.MaxSpanBytes <= 0 ||
		spans > MaxQueueBytes/q.cfg.MaxSpanBytes {
		return ErrInvalidCapacity
	}

	q.cfg.CapacitySpans = spans
	q.syncGaugesLocked()
	return nil
}

// SetClock installs the logical clock used to stamp span activity. A time
// earlier than the current clock reports ErrClockWentBackwards and leaves the
// clock unchanged.
func (q *SpanExportQueue) SetClock(now time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if now.Before(q.now) {
		return ErrClockWentBackwards
	}
	q.now = now
	return nil
}

// Stats returns the cumulative queue accounting.
func (q *SpanExportQueue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stats
}

// Snapshot captures the whole queue. The snapshot is self-contained and
// deterministic: open spans and batches are ordered by identifier, spans inside
// a batch are ordered by sequence, and the snapshot carries the configuration,
// generation, allocators, tables and counters.
func (q *SpanExportQueue) Snapshot() (QueueSnapshot, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	openIDs := make([]string, 0, len(q.open))
	for spanID := range q.open {
		openIDs = append(openIDs, spanID)
	}
	sort.Strings(openIDs)

	openSpans := make([]OpenSpanSnapshot, 0, len(openIDs))
	for _, spanID := range openIDs {
		recording := q.open[spanID]
		openSpans = append(openSpans, OpenSpanSnapshot{
			TraceID:   recording.traceID,
			SpanID:    recording.spanID,
			Handle:    recording.handle,
			StartedAt: recording.startedAt,
		})
	}

	batches := make([]BatchSnapshot, 0, len(q.order))
	for _, batchID := range q.order {
		if batch, exists := q.batches[batchID]; exists {
			batches = append(batches, BatchSnapshot{
				BatchID: batch.batchID,
				Sealed:  batch.sealed,
				Acked:   false,
				Spans:   cloneSpans(batch.spans),
			})
			continue
		}
		if _, acknowledged := q.acked[batchID]; acknowledged {
			batches = append(batches, BatchSnapshot{
				BatchID: batchID,
				Sealed:  true,
				Acked:   true,
			})
		}
	}
	sort.Slice(batches, func(i, j int) bool {
		return batches[i].BatchID < batches[j].BatchID
	})

	q.syncGaugesLocked()
	return QueueSnapshot{
		Version:      QueueSnapshotVersion,
		Config:       q.cfg,
		Generation:   q.generation,
		NextHandle:   q.nextHandle,
		NextSequence: q.nextSequence,
		NextBatch:    q.nextBatch,
		Open:         openSpans,
		Batches:      batches,
		Stats:        q.stats,
	}, nil
}

// Restore validates a snapshot completely and then replaces the whole queue in
// one atomic step. A zero or unsupported version, an invalid configuration, a
// zero generation or allocator, duplicate span identifiers across open spans
// and batches, an open span that also appears in a batch, a batch whose stored
// span count disagrees with its slice, a resident count above capacity,
// sequence numbers that are zero, duplicated or out of order, and statistics
// that contradict the retained tables all report ErrMalformedQueueSnapshot. On
// any failure the current queue is untouched.
//
// A successful restore advances the queue generation, mints a fresh handle for
// every open span and keeps every existing batch and span identifier, so
// references captured before the restore are rejected by End.
func (q *SpanExportQueue) Restore(s QueueSnapshot) error {
	candidate, err := validateQueueSnapshot(s)
	if err != nil {
		return err
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	q.cfg = s.Config
	q.generation = s.Generation + 1
	q.nextHandle = s.NextHandle
	q.nextSequence = s.NextSequence
	q.nextBatch = s.NextBatch
	q.open = candidate.open
	q.batches = candidate.batches
	q.order = candidate.order
	q.acked = candidate.acked
	q.activeBatchID = candidate.activeBatchID
	q.spanIndex = candidate.spanIndex
	q.resident = candidate.resident
	q.stats = s.Stats
	for _, recording := range q.open {
		recording.handle = q.nextHandle
		q.nextHandle++
	}
	q.syncGaugesLocked()
	return nil
}

// Generation returns the current queue generation.
func (q *SpanExportQueue) Generation() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.generation
}

// validQueueConfig reports whether one configuration is usable.
func validQueueConfig(cfg Config) bool {
	return cfg.CapacitySpans > 0 &&
		cfg.MaxBatchSpans > 0 &&
		cfg.MaxBatchSpans <= cfg.CapacitySpans &&
		cfg.MaxSpanBytes > 0 &&
		cfg.MaxOpenSpans > 0 &&
		cfg.CapacitySpans <= MaxQueueBytes/cfg.MaxSpanBytes
}

// batchLabel renders the identifier of one batch allocation.
func batchLabel(seq uint64) string {
	return fmt.Sprintf("batch-%d", seq)
}

func isBlankIdentifier(value string) bool {
	return strings.TrimSpace(value) == ""
}

func cloneSpan(span Span) Span {
	return span
}

func cloneSpans(spans []Span) []Span {
	if len(spans) == 0 {
		return nil
	}
	copied := make([]Span, len(spans))
	copy(copied, spans)
	return copied
}

// syncGaugesLocked copies the authoritative gauge state. The batch map and
// resident counter are maintained by every mutation, so counting them on each
// call avoids scanning the complete historical batch order. Cumulative
// counters are never recomputed.
func (q *SpanExportQueue) syncGaugesLocked() {
	q.stats.OpenSpans = len(q.open)
	q.stats.Batches = len(q.batches)
	q.stats.BatchedSpans = q.resident
	q.stats.ResidentSpans = q.resident
	q.stats.CapacitySpans = q.cfg.CapacitySpans
}

// writableBatchLocked returns the single unsealed batch that can receive End
// results. Sealed and acknowledged batches are never selected.
func (q *SpanExportQueue) writableBatchLocked() *spanBatch {
	if q.activeBatchID == "" {
		return nil
	}
	batch := q.batches[q.activeBatchID]
	if batch == nil || batch.sealed || batch.acked {
		q.activeBatchID = ""
		return nil
	}
	return batch
}

func (q *SpanExportQueue) exportBatchViewLocked(batch *spanBatch) ExportBatch {
	spans := cloneSpans(batch.spans)
	bytesTotal := 0
	for _, span := range spans {
		bytesTotal += span.Bytes
	}
	return ExportBatch{
		BatchID:    batch.batchID,
		Spans:      spans,
		SpanCount:  len(spans),
		Bytes:      bytesTotal,
		Sealed:     batch.sealed,
		Generation: q.generation,
	}
}

type restoredQueue struct {
	open          map[string]*openSpan
	batches       map[string]*spanBatch
	order         []string
	acked         map[string]struct{}
	activeBatchID string
	spanIndex     map[string]spanLocation
	resident      int
}

// validateQueueSnapshot fully validates a snapshot and builds the replacement
// state. It does not touch the live queue, so a rejected restore is atomic.
func validateQueueSnapshot(snapshot QueueSnapshot) (*restoredQueue, error) {
	if snapshot.Version != QueueSnapshotVersion ||
		!validQueueConfig(snapshot.Config) ||
		snapshot.Generation == 0 ||
		snapshot.NextHandle == 0 ||
		snapshot.NextSequence == 0 ||
		snapshot.NextBatch == 0 {
		return nil, ErrMalformedQueueSnapshot
	}

	candidate := &restoredQueue{
		open:      make(map[string]*openSpan),
		batches:   make(map[string]*spanBatch),
		acked:     make(map[string]struct{}),
		spanIndex: make(map[string]spanLocation),
	}

	seenSpanIDs := make(map[string]struct{})
	seenBatchIDs := make(map[string]struct{})
	seenSequences := make(map[uint64]struct{})
	liveBatchCount := 0
	batchedSpanCount := 0
	unsealedBatchCount := 0

	for _, openSnapshot := range snapshot.Open {
		if isBlankIdentifier(openSnapshot.TraceID) ||
			isBlankIdentifier(openSnapshot.SpanID) ||
			openSnapshot.Handle == 0 {
			return nil, ErrMalformedQueueSnapshot
		}
		if _, duplicate := candidate.open[openSnapshot.SpanID]; duplicate {
			return nil, ErrMalformedQueueSnapshot
		}
		if _, duplicate := seenSpanIDs[openSnapshot.SpanID]; duplicate {
			return nil, ErrMalformedQueueSnapshot
		}

		candidate.open[openSnapshot.SpanID] = &openSpan{
			traceID:   openSnapshot.TraceID,
			spanID:    openSnapshot.SpanID,
			handle:    openSnapshot.Handle,
			startedAt: openSnapshot.StartedAt,
		}
		seenSpanIDs[openSnapshot.SpanID] = struct{}{}
	}

	for _, batchSnapshot := range snapshot.Batches {
		batchID := batchSnapshot.BatchID
		if isBlankIdentifier(batchID) {
			return nil, ErrMalformedQueueSnapshot
		}
		if _, duplicate := seenBatchIDs[batchID]; duplicate {
			return nil, ErrMalformedQueueSnapshot
		}
		seenBatchIDs[batchID] = struct{}{}
		candidate.order = append(candidate.order, batchID)

		if batchSnapshot.Acked {
			if len(batchSnapshot.Spans) != 0 || batchSnapshot.Sealed == false {
				return nil, ErrMalformedQueueSnapshot
			}
			candidate.acked[batchID] = struct{}{}
			continue
		}

		liveBatchCount++
		previousSequence := uint64(0)
		if !batchSnapshot.Sealed {
			unsealedBatchCount++
			if unsealedBatchCount > 1 {
				return nil, ErrMalformedQueueSnapshot
			}
			candidate.activeBatchID = batchID
		}

		batch := &spanBatch{
			batchID: batchID,
			sealed:  batchSnapshot.Sealed,
			spans:   make([]Span, 0, len(batchSnapshot.Spans)),
		}

		for position, span := range batchSnapshot.Spans {
			if isBlankIdentifier(span.SpanID) || span.Sequence == 0 {
				return nil, ErrMalformedQueueSnapshot
			}
			if span.Sequence <= previousSequence {
				return nil, ErrMalformedQueueSnapshot
			}
			if _, duplicate := seenSequences[span.Sequence]; duplicate {
				return nil, ErrMalformedQueueSnapshot
			}
			if _, duplicate := seenSpanIDs[span.SpanID]; duplicate {
				return nil, ErrMalformedQueueSnapshot
			}

			previousSequence = span.Sequence
			seenSequences[span.Sequence] = struct{}{}
			seenSpanIDs[span.SpanID] = struct{}{}
			batch.spans = append(batch.spans, span)
			candidate.spanIndex[span.SpanID] = spanLocation{
				batchID: batchID,
				index:   position,
			}
		}

		candidate.batches[batchID] = batch
		batchedSpanCount += len(batch.spans)
	}

	stats := snapshot.Stats
	if stats.CapacitySpans != snapshot.Config.CapacitySpans ||
		stats.OpenSpans != len(snapshot.Open) ||
		stats.Batches != liveBatchCount ||
		stats.BatchedSpans != batchedSpanCount ||
		stats.ResidentSpans != batchedSpanCount ||
		batchedSpanCount > snapshot.Config.CapacitySpans ||
		stats.ResidentSpans > snapshot.Config.CapacitySpans {
		return nil, ErrMalformedQueueSnapshot
	}

	for sequence := range seenSequences {
		if sequence >= snapshot.NextSequence {
			return nil, ErrMalformedQueueSnapshot
		}
	}

	candidate.resident = batchedSpanCount
	return candidate, nil
}
