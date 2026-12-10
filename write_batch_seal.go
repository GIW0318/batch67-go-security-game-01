package task

import (
	"errors"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the write batch writer.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBatchFull       = errors.New("open batch is full")
	ErrBatchEmpty      = errors.New("open batch holds no entry")
	ErrBatchLimit      = errors.New("sealed batch limit reached")
	ErrSealOpen        = errors.New("a seal is already prepared")
	ErrSealMissing     = errors.New("seal token is not known")
	ErrSealStale       = errors.New("seal token no longer matches the open batch")
	ErrSnapshotStale   = errors.New("snapshot predates the latest sealed batch")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// BatchConfig bounds one write batch writer.
type BatchConfig struct {
	BatchEntries int // entries one batch may hold
	MaxEntrySize int // largest entry payload
	MaxBatches   int // sealed batches the writer may hold
}

// AppendReceipt is the outcome of one accepted append.
type AppendReceipt struct {
	Seq        uint64
	Batch      uint64 // batch number the entry belongs to once the open batch is sealed
	Pending    int
	Generation uint64
}

// SealToken identifies one prepared seal.
type SealToken struct {
	ID         string
	Batch      uint64
	Entries    int
	Generation uint64
}

// SealReceipt is the outcome of one accepted seal.
type SealReceipt struct {
	Batch      uint64
	Entries    int
	Watermark  uint64
	Generation uint64
}

// BatchSummary is the visible state of one batch.
type BatchSummary struct {
	Number uint64
	Count  int
	Sealed bool
}

// BatchStat reports the sealed set and the batch number watermark.
type BatchStat struct {
	Batches    int // batches that are sealed
	Entries    int // entries held by sealed batches
	Pending    int // entries held by the open batch
	Watermark  uint64
	Generation uint64
}

// WriterStats counts the activity of one writer.
type WriterStats struct {
	Batches       int
	Entries       int
	Pending       int
	Appends       int64
	AppendBytes   int64
	Seals         int64
	SealedEntries int64
	Rejected      int64
	Watermark     uint64
	Generation    uint64
}

// ReconcileReport compares the sealed batches, the open batch and the batch
// number watermark.
type ReconcileReport struct {
	Batches    int
	Entries    int
	Pending    int
	Watermark  uint64
	Consistent bool
	Generation uint64
}

// batchEntry is one appended entry and the batch that sealed it, if any.
type batchEntry struct {
	seq  uint64
	data []byte
}

// writeBatch is one batch of entries, open or sealed.
type writeBatch struct {
	number  uint64
	entries []*batchEntry
	sealed  bool
}

// WriteBatchWriter keeps one ordered list of sealed batches, one open batch,
// one seal plan, one batch number watermark, one generation counter and the
// counters that reconcile them.
type WriteBatchWriter struct {
	cfg BatchConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	watermark  uint64
	sealed     []*writeBatch
	open       *writeBatch
	plan       *SealToken
	stats      WriterStats
}

// NewWriteBatchWriter builds an empty writer with the given bounds. The writer
// starts at generation 1, batch number watermark 0, with no entries, no sealed
// batches and no open seal.
func NewWriteBatchWriter(cfg BatchConfig) *WriteBatchWriter {
	return &WriteBatchWriter{
		cfg:        cfg,
		generation: 1,
		stats:      WriterStats{Generation: 1},
	}
}

// Config returns the bounds the writer was built with.
func (w *WriteBatchWriter) Config() BatchConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Generation reports the current generation. Every accepted state change
// advances the generation by exactly one step; a rejected operation and a
// read-only query leave it unchanged.
func (w *WriteBatchWriter) Generation() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.generation
}

// Stats returns a copy of the counters. Stats.Generation and Stats.Watermark
// mirror Generation and Watermark.
func (w *WriteBatchWriter) Stats() WriterStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// EntryCount reports how many entries the writer holds, sealed or not.
func (w *WriteBatchWriter) EntryCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return 0
}

// PendingCount reports how many entries the open batch holds.
func (w *WriteBatchWriter) PendingCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return 0
}

// BatchCount reports how many batches are sealed.
func (w *WriteBatchWriter) BatchCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return 0
}

// Watermark reports the number of the latest sealed batch, zero while nothing
// is sealed.
func (w *WriteBatchWriter) Watermark() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.watermark
}

// SealOpen reports whether a seal is prepared but not committed.
func (w *WriteBatchWriter) SealOpen() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.plan != nil
}

// Configure replaces the bounds without touching the entries, the sealed
// batches, the open batch or the watermark. Every bound must be positive. A
// smaller batch ceiling only limits new entries; no entry is dropped. A
// successful configuration advances the generation.
func (w *WriteBatchWriter) Configure(cfg BatchConfig) error {
	return ErrNotImplemented
}

// Append adds one entry to the open batch. The payload must not be empty and
// must not exceed the entry size ceiling, and the open batch must not already
// hold the configured number of entries. An accepted append advances the
// generation; the entry stays pending until the open batch is sealed.
func (w *WriteBatchWriter) Append(data []byte) (AppendReceipt, error) {
	return AppendReceipt{}, ErrNotImplemented
}

// Seal closes the open batch under the next batch number, advances the batch
// number watermark and the generation and reports how many entries the batch
// holds. Sealing while the open batch is empty is rejected.
func (w *WriteBatchWriter) Seal() (SealReceipt, error) {
	return SealReceipt{}, ErrNotImplemented
}

// BeginSeal prepares a seal of the open batch and returns its token. Only one
// seal may be prepared at a time and the batch number the seal will use is
// reserved in the token. Preparing changes nothing visible and does not
// advance the generation.
func (w *WriteBatchWriter) BeginSeal() (SealToken, error) {
	return SealToken{}, ErrNotImplemented
}

// CommitSeal seals the entries the token captured. The token must still be the
// open one and the open batch must still hold exactly the entries it held when
// the token was handed out: an entry appended after the preparation makes the
// commit stale, so the seal is rejected with ErrSealStale and every entry
// stays pending. A batch that holds no entry reports ErrBatchEmpty. An
// accepted commit advances the watermark and the generation.
func (w *WriteBatchWriter) CommitSeal(token SealToken) (SealReceipt, error) {
	return SealReceipt{}, ErrNotImplemented
}

// AbortSeal drops one prepared seal and releases it. The entries stay pending
// in the same open batch. An unknown token is rejected.
func (w *WriteBatchWriter) AbortSeal(token SealToken) error {
	return ErrNotImplemented
}

// BatchView reports every sealed batch in batch number order, followed by the
// open batch when it holds at least one entry.
func (w *WriteBatchWriter) BatchView() []BatchSummary {
	w.mu.Lock()
	defer w.mu.Unlock()
	return nil
}

// BatchStat reports how many batches are sealed, how many entries the sealed
// batches hold, how many entries the open batch holds and the batch number
// watermark.
func (w *WriteBatchWriter) BatchStat() BatchStat {
	w.mu.Lock()
	defer w.mu.Unlock()
	return BatchStat{}
}

// BatchEntries reports the entries of one sealed batch in append order.
func (w *WriteBatchWriter) BatchEntries(batch uint64) ([][]byte, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return nil, false
}

// Entry reports one entry by its sequence number.
func (w *WriteBatchWriter) Entry(seq uint64) ([]byte, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return nil, false
}

// Sealed reports whether one batch number is sealed.
func (w *WriteBatchWriter) Sealed(batch uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return false
}

// Reconcile compares the sealed batches, the open batch and the batch number
// watermark, and reports whether they agree.
func (w *WriteBatchWriter) Reconcile() ReconcileReport {
	w.mu.Lock()
	defer w.mu.Unlock()
	return ReconcileReport{}
}

// Reset drops every entry, every sealed batch, the open batch, the open seal
// and every counter, and returns the writer to an empty state. The generation
// advances.
func (w *WriteBatchWriter) Reset() error {
	return ErrNotImplemented
}

// Snapshot exports the whole writer as opaque bytes. The payload carries the
// bounds, the sealed batches, the open batch, the open seal, the watermark and
// the counters.
func (w *WriteBatchWriter) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole writer state with one snapshot atomically,
// including the bounds: a restored writer adopts the bounds of the snapshot. A
// malformed payload is rejected with ErrBadSnapshot and leaves the current
// state untouched. A payload whose watermark is older than the current one is
// rejected with ErrSnapshotStale: a snapshot taken before the latest seal must
// never roll the sealed set back.
func (w *WriteBatchWriter) Restore(data []byte) error {
	return ErrNotImplemented
}
