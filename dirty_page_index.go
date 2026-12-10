package task

import (
	"encoding/binary"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the dirty page index.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPageMissing     = errors.New("page is not present")
	ErrPageClean       = errors.New("page is already clean")
	ErrPageCapacity    = errors.New("page capacity reached")
	ErrNotFlushed      = errors.New("page was never written back")
	ErrFlushMissing    = errors.New("flush token is not known")
	ErrFlushStale      = errors.New("flush token no longer matches its page")
	ErrFlushOpen       = errors.New("page already has an open flush")
	ErrFlushBudget     = errors.New("open flush budget exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// PageConfig bounds one dirty page index.
type PageConfig struct {
	PageSize     int // largest payload one page may hold
	MaxPages     int // pages the index may hold at once
	FlushBudget  int // pages one FlushAll pass may write back
	ExpireBudget int // pages one Expire pass may examine
	MaxPending   int // flush tokens that may be open at once
}

// PageInfo is the visible state of one page.
type PageInfo struct {
	PageID     int
	Bytes      int
	Version    uint64 // written once per accepted Write
	Dirty      bool
	Flushes    int64 // write-backs accepted for this page
	Generation uint64
}

// FlushToken identifies one prepared write-back.
type FlushToken struct {
	ID      string
	PageID  int
	Version uint64
}

// FlushReceipt is the outcome of one accepted write-back.
type FlushReceipt struct {
	PageID     int
	Bytes      int
	Version    uint64
	QueueLeft  int
	Generation uint64
}

// FlushReport is the outcome of one bounded FlushAll pass.
type FlushReport struct {
	Examined   int
	Flushed    int
	Bytes      int
	BudgetLeft int
	Generation uint64
}

// ExpireReport is the outcome of one bounded Expire pass.
type ExpireReport struct {
	Examined     int
	Evicted      int
	Bytes        int
	DirtySkipped int
	BudgetLeft   int
	Generation   uint64
}

// PageStats counts the activity of one dirty page index.
type PageStats struct {
	Pages        int
	Dirty        int
	DirtyBytes   int64
	Queue        int
	Writes       int64
	WriteBytes   int64
	Flushes      int64
	FlushedBytes int64
	Expired      int64
	Rejected     int64
	Generation   uint64
}

// ReconcileReport compares the page table, the dirty queue and the counters.
type ReconcileReport struct {
	Pages      int
	Dirty      int
	Queue      int
	DirtyBytes int64
	Consistent bool
	Generation uint64
}

// pageEntry is one page plus the write-back history the queue reconciles
// against. The qprev/qnext links form the intrusive dirty FIFO: enqueue,
// arbitrary dequeue and move-to-tail are all O(1) and never shift a slice.
type pageEntry struct {
	id      int
	data    []byte
	version uint64
	dirty   bool
	flushed []byte
	flushes int64
	qprev   *pageEntry
	qnext   *pageEntry
}

// DirtyPageIndex keeps one page table, one dirty queue, one set of open
// write-back tokens, one generation counter and the counters that reconcile
// them.
type DirtyPageIndex struct {
	cfg PageConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	pages      map[int]*pageEntry
	order      []int      // every stored page id in ascending order
	qhead      *pageEntry // oldest dirty page; nil while the queue is empty
	qtail      *pageEntry // newest dirty page
	qlen       int
	dirtyBytes int64
	pending    map[string]*FlushToken
	stats      PageStats // cumulative activity counters; gauges are derived
}

const (
	snapshotMagic   = "DPI1"
	snapshotVersion = uint16(1)
	maxSnapshotIDs  = 1_000_000
)

// NewDirtyPageIndex builds an empty index with the given bounds. The index
// starts at generation 1, with no pages, no dirty pages and no open
// write-backs.
func NewDirtyPageIndex(cfg PageConfig) *DirtyPageIndex {
	return &DirtyPageIndex{
		cfg:        cfg,
		generation: 1,
		pages:      make(map[int]*pageEntry),
		pending:    make(map[string]*FlushToken),
		stats:      PageStats{Generation: 1},
	}
}

// Config returns the bounds the index was built with.
func (d *DirtyPageIndex) Config() PageConfig {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

// Generation reports the current generation. Every accepted state change
// advances the generation by exactly one step; a rejected operation and a
// read-only query leave it unchanged.
func (d *DirtyPageIndex) Generation() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.generation
}

// Stats returns a copy of the counters. Stats.Generation mirrors Generation.
func (d *DirtyPageIndex) Stats() PageStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return PageStats{
		Pages:        len(d.pages),
		Dirty:        d.qlen,
		DirtyBytes:   d.dirtyBytes,
		Queue:        d.qlen,
		Writes:       d.stats.Writes,
		WriteBytes:   d.stats.WriteBytes,
		Flushes:      d.stats.Flushes,
		FlushedBytes: d.stats.FlushedBytes,
		Expired:      d.stats.Expired,
		Rejected:     d.stats.Rejected,
		Generation:   d.generation,
	}
}

// PageCount reports how many pages the index holds.
func (d *DirtyPageIndex) PageCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.pages)
}

// DirtyCount reports how many pages are dirty. Every dirty page is queued
// exactly once, so the queue length is the dirty count.
func (d *DirtyPageIndex) DirtyCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.qlen
}

// DirtyBytes reports how many payload bytes the dirty pages hold.
func (d *DirtyPageIndex) DirtyBytes() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dirtyBytes
}

// PendingFlushes reports how many write-backs are prepared but not committed.
func (d *DirtyPageIndex) PendingFlushes() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.pending)
}

// Configure replaces the bounds without touching the pages, the dirty queue or
// the open write-backs. Every bound must be positive, and the page size must
// not be smaller than the payload of any stored page. Shrinking the page
// ceiling below the current page count is accepted: the stored pages are kept
// and the ceiling only limits new pages. A successful configuration advances
// the generation.
func (d *DirtyPageIndex) Configure(cfg PageConfig) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := validateConfig(cfg); err != nil {
		return err
	}
	for _, entry := range d.pages {
		if len(entry.data) > cfg.PageSize {
			return ErrInvalidArgument
		}
	}
	d.cfg = cfg
	d.generation++
	return nil
}

// Write stores data in one page and marks the page dirty. The page identifier
// must be positive, the data must not be empty and must not exceed the page
// size ceiling. A new page is refused once the page ceiling is reached; an
// existing page is updated in place. Every accepted write re-dirties the page
// and puts it at the tail of the dirty queue, advances the page version and
// advances the generation.
func (d *DirtyPageIndex) Write(pageID int, data []byte) (PageInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if pageID <= 0 || len(data) == 0 || len(data) > d.cfg.PageSize {
		d.stats.Rejected++
		return PageInfo{}, ErrInvalidArgument
	}

	payload := cloneBytes(data)
	entry, exists := d.pages[pageID]
	if !exists {
		if len(d.pages) >= d.cfg.MaxPages {
			d.stats.Rejected++
			return PageInfo{}, ErrPageCapacity
		}
		entry = &pageEntry{id: pageID}
		d.pages[pageID] = entry
		d.insertOrderLocked(pageID)
	}

	previousLength := len(entry.data)
	wasDirty := entry.dirty
	entry.data = payload
	entry.version++

	if wasDirty {
		d.dirtyBytes += int64(len(payload) - previousLength)
		d.moveToTailLocked(entry)
	} else {
		entry.dirty = true
		d.dirtyBytes += int64(len(payload))
		d.enqueueTailLocked(entry)
	}

	d.stats.Writes++
	d.stats.WriteBytes += int64(len(payload))
	d.generation++
	return d.infoLocked(entry), nil
}

// Read returns a copy of the current page content, including content that has
// not been written back yet.
func (d *DirtyPageIndex) Read(pageID int) ([]byte, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pages[pageID]
	if !ok {
		return nil, false
	}
	return cloneBytes(entry.data), true
}

// ReadBack returns a copy of the content the last accepted write-back stored
// for the page. A page that was never written back reports ErrNotFlushed.
func (d *DirtyPageIndex) ReadBack(pageID int) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pages[pageID]
	if !ok {
		d.stats.Rejected++
		return nil, ErrPageMissing
	}
	if entry.flushed == nil {
		d.stats.Rejected++
		return nil, ErrNotFlushed
	}
	return cloneBytes(entry.flushed), nil
}

// IsDirty reports whether the page still has to be written back.
func (d *DirtyPageIndex) IsDirty(pageID int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pages[pageID]
	return ok && entry.dirty
}

// PageInfoOf reports the visible state of one page.
func (d *DirtyPageIndex) PageInfoOf(pageID int) (PageInfo, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pages[pageID]
	if !ok {
		return PageInfo{}, false
	}
	return d.infoLocked(entry), true
}

// Pages reports every stored page identifier in ascending order.
func (d *DirtyPageIndex) Pages() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]int(nil), d.order...)
}

// DirtyQueue reports the pages that still have to be written back, oldest
// write first.
func (d *DirtyPageIndex) DirtyQueue() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	queue := make([]int, 0, d.qlen)
	for entry := d.qhead; entry != nil; entry = entry.qnext {
		queue = append(queue, entry.id)
	}
	return queue
}

// Flush writes one dirty page back in a single step. The page must exist and
// must be dirty; a page that is already clean reports ErrPageClean. On success
// the page becomes clean, leaves the dirty queue, keeps its content readable
// through Read and ReadBack, and the generation advances. An open write-back
// token of the same page no longer matches after a single-step flush.
func (d *DirtyPageIndex) Flush(pageID int) (FlushReceipt, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pages[pageID]
	if !ok {
		d.stats.Rejected++
		return FlushReceipt{}, ErrPageMissing
	}
	if !entry.dirty {
		d.stats.Rejected++
		return FlushReceipt{}, ErrPageClean
	}
	d.flushPageLocked(entry)
	d.generation++
	return d.receiptLocked(entry), nil
}

// BeginFlush prepares a two-phase write-back and returns its token. The page
// must exist, must be dirty and must not already have an open token; no more
// than MaxPending tokens may be open at once. Preparation changes nothing
// visible and does not advance the generation.
func (d *DirtyPageIndex) BeginFlush(pageID int) (FlushToken, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.pages[pageID]
	if !ok {
		d.stats.Rejected++
		return FlushToken{}, ErrPageMissing
	}
	if !entry.dirty {
		d.stats.Rejected++
		return FlushToken{}, ErrPageClean
	}
	for _, token := range d.pending {
		if token.PageID == pageID {
			d.stats.Rejected++
			return FlushToken{}, ErrFlushOpen
		}
	}
	if len(d.pending) >= d.cfg.MaxPending {
		d.stats.Rejected++
		return FlushToken{}, ErrFlushBudget
	}

	d.sequence++
	token := FlushToken{
		ID:      "tok-" + strconv.FormatUint(d.sequence, 10),
		PageID:  pageID,
		Version: entry.version,
	}
	d.pending[token.ID] = &token
	return token, nil
}

// CommitFlush writes back the page captured by BeginFlush. The token must
// still be known and the page must still be dirty at the recorded version; a
// page that was written, flushed or expired since the token was handed out is
// rejected with ErrFlushStale and the index is left untouched. An accepted
// commit makes the page clean, dequeues it and advances the generation.
func (d *DirtyPageIndex) CommitFlush(token FlushToken) (FlushReceipt, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	stored, ok := d.pending[token.ID]
	if !ok {
		d.stats.Rejected++
		return FlushReceipt{}, ErrFlushMissing
	}
	entry, exists := d.pages[stored.PageID]
	if !exists || !entry.dirty || entry.version != stored.Version {
		d.stats.Rejected++
		return FlushReceipt{}, ErrFlushStale
	}

	delete(d.pending, stored.ID)
	d.flushPageLocked(entry)
	d.generation++
	return d.receiptLocked(entry), nil
}

// AbortFlush drops one prepared write-back and releases its slot. The page
// stays dirty and stays in the dirty queue. An unknown token is rejected.
func (d *DirtyPageIndex) AbortFlush(token FlushToken) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.pending[token.ID]; !ok {
		d.stats.Rejected++
		return ErrFlushMissing
	}
	delete(d.pending, token.ID)
	d.generation++
	return nil
}

// FlushAll writes back at most FlushBudget dirty pages, oldest write first. It
// reports how many pages it examined, how many it wrote back, how many bytes
// that covered and how much of the budget was left. A pass that writes back at
// least one page advances the generation once.
func (d *DirtyPageIndex) FlushAll() (FlushReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	budget := d.cfg.FlushBudget
	report := FlushReport{BudgetLeft: budget, Generation: d.generation}
	examined := 0
	flushed := 0
	bytesCovered := 0

	for entry := d.qhead; budget > 0 && examined < budget && entry != nil; {
		next := entry.qnext
		d.flushPageLocked(entry)
		examined++
		flushed++
		bytesCovered += len(entry.data)
		entry = next
	}

	report.Examined = examined
	report.Flushed = flushed
	report.Bytes = bytesCovered
	report.BudgetLeft = budget - examined
	if flushed > 0 {
		d.generation++
	}
	report.Generation = d.generation
	return report, nil
}

// Expire evicts at most ExpireBudget clean pages in ascending page order and
// skips dirty pages. It reports how many pages it examined, how many it
// evicted, how many bytes that released and how many dirty pages it had to
// skip. A pass that evicts at least one page advances the generation once.
func (d *DirtyPageIndex) Expire() (ExpireReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	budget := d.cfg.ExpireBudget
	report := ExpireReport{BudgetLeft: budget, Generation: d.generation}
	examined := 0
	evicted := 0
	dirtySkipped := 0
	bytesReleased := 0

	index := 0
	for budget > 0 && examined < budget && index < len(d.order) {
		pageID := d.order[index]
		entry := d.pages[pageID]
		examined++
		if entry.dirty {
			dirtySkipped++
			index++
			continue
		}

		bytesReleased += len(entry.data)
		delete(d.pages, pageID)
		copy(d.order[index:], d.order[index+1:])
		d.order = d.order[:len(d.order)-1]
		d.stats.Expired++
		evicted++
	}

	report.Examined = examined
	report.Evicted = evicted
	report.Bytes = bytesReleased
	report.DirtySkipped = dirtySkipped
	report.BudgetLeft = budget - examined
	if evicted > 0 {
		d.generation++
	}
	report.Generation = d.generation
	return report, nil
}

// Reconcile compares the page table, the dirty queue, the dirty byte count and
// the counters, and reports whether they agree.
func (d *DirtyPageIndex) Reconcile() ReconcileReport {
	d.mu.Lock()
	defer d.mu.Unlock()

	pageCount := len(d.pages)
	dirtyCount := 0
	var dirtyBytes int64
	dirtyIDs := make(map[int]struct{})
	for pageID, entry := range d.pages {
		if entry.dirty {
			dirtyCount++
			dirtyBytes += int64(len(entry.data))
			dirtyIDs[pageID] = struct{}{}
		}
	}

	queueCount := 0
	var queueBytes int64
	queueIDs := make(map[int]struct{})
	chainConsistent := true
	steps := 0
	for entry := d.qhead; entry != nil; {
		steps++
		if steps > d.qlen+1 {
			chainConsistent = false
			break
		}
		pageID := entry.id
		if !entry.dirty {
			chainConsistent = false
		} else {
			queueBytes += int64(len(entry.data))
		}
		if _, duplicated := queueIDs[pageID]; duplicated {
			chainConsistent = false
		}
		queueIDs[pageID] = struct{}{}
		queueCount++

		if entry.qnext == nil {
			if entry != d.qtail {
				chainConsistent = false
			}
			break
		}
		if entry.qnext == entry {
			chainConsistent = false
			break
		}
		entry = entry.qnext
	}
	if d.qhead == nil && d.qtail != nil {
		chainConsistent = false
	}
	if d.qlen != queueCount || d.dirtyBytes != dirtyBytes {
		chainConsistent = false
	}

	consistent := chainConsistent &&
		dirtyCount == queueCount &&
		dirtyBytes == queueBytes &&
		len(dirtyIDs) == len(queueIDs)
	if consistent {
		for pageID := range dirtyIDs {
			if _, queued := queueIDs[pageID]; !queued {
				consistent = false
				break
			}
		}
	}

	return ReconcileReport{
		Pages:      pageCount,
		Dirty:      dirtyCount,
		Queue:      queueCount,
		DirtyBytes: dirtyBytes,
		Consistent: consistent,
		Generation: d.generation,
	}
}

// Reset drops every page, every queued page, every open token and every
// counter, and returns the index to an empty state. The generation advances.
func (d *DirtyPageIndex) Reset() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.pages = make(map[int]*pageEntry)
	d.pending = make(map[string]*FlushToken)
	d.order = nil
	d.qhead = nil
	d.qtail = nil
	d.qlen = 0
	d.dirtyBytes = 0
	d.sequence = 0
	d.stats = PageStats{}
	d.generation++
	return nil
}

// Snapshot exports the whole index as opaque bytes. The payload carries the
// bounds, the pages, the dirty queue, the write-back history and the
// counters.
func (d *DirtyPageIndex) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	enc := snapshotEncoder{}
	enc.appendBytes([]byte(snapshotMagic))
	enc.u16(snapshotVersion)

	enc.i64(int64(d.cfg.PageSize))
	enc.i64(int64(d.cfg.MaxPages))
	enc.i64(int64(d.cfg.FlushBudget))
	enc.i64(int64(d.cfg.ExpireBudget))
	enc.i64(int64(d.cfg.MaxPending))

	enc.u64(d.generation)
	enc.u64(d.sequence)

	enc.i64(d.stats.Writes)
	enc.i64(d.stats.WriteBytes)
	enc.i64(d.stats.Flushes)
	enc.i64(d.stats.FlushedBytes)
	enc.i64(d.stats.Expired)
	enc.i64(d.stats.Rejected)

	enc.u32(uint32(d.qlen))
	for entry := d.qhead; entry != nil; entry = entry.qnext {
		enc.i64(int64(entry.id))
	}

	enc.u32(uint32(len(d.order)))
	for _, pageID := range d.order {
		entry := d.pages[pageID]
		enc.i64(int64(entry.id))
		enc.u64(entry.version)
		var flags uint8
		if entry.dirty {
			flags |= snapshotFlagDirty
		}
		enc.u8(flags)
		enc.payload(entry.data)
		enc.payload(entry.flushed)
		enc.i64(entry.flushes)
	}

	tokenIDs := make([]string, 0, len(d.pending))
	for tokenID := range d.pending {
		tokenIDs = append(tokenIDs, tokenID)
	}
	sort.Strings(tokenIDs)
	enc.u32(uint32(len(tokenIDs)))
	for _, tokenID := range tokenIDs {
		token := d.pending[tokenID]
		enc.text(token.ID)
		enc.i64(int64(token.PageID))
		enc.u64(token.Version)
	}

	return enc.buf, nil
}

// Restore replaces the whole index state with one snapshot atomically,
// including the bounds: a restored index adopts the bounds of the snapshot. A
// malformed payload is rejected with ErrBadSnapshot and leaves the current
// state untouched.
func (d *DirtyPageIndex) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	d.cfg = restored.cfg
	d.generation = restored.generation
	d.sequence = restored.sequence
	d.pages = restored.pages
	d.order = restored.order
	d.qhead = restored.qhead
	d.qtail = restored.qtail
	d.qlen = len(restored.queueOrder)
	d.dirtyBytes = restored.dirtyBytes
	d.pending = restored.pending
	d.stats = PageStats{
		Writes:       restored.writes,
		WriteBytes:   restored.writeBytes,
		Flushes:      restored.flushes,
		FlushedBytes: restored.flushedBytes,
		Expired:      restored.expired,
		Rejected:     restored.rejected,
	}
	return nil
}

// ---- internal helpers ----------------------------------------------------

func cloneBytes(source []byte) []byte {
	if source == nil {
		return nil
	}
	clone := make([]byte, len(source))
	copy(clone, source)
	return clone
}

func validateConfig(cfg PageConfig) error {
	if cfg.PageSize <= 0 || cfg.MaxPages <= 0 ||
		cfg.FlushBudget <= 0 || cfg.ExpireBudget <= 0 || cfg.MaxPending <= 0 {
		return ErrInvalidArgument
	}
	return nil
}

func (d *DirtyPageIndex) infoLocked(entry *pageEntry) PageInfo {
	return PageInfo{
		PageID:     entry.id,
		Bytes:      len(entry.data),
		Version:    entry.version,
		Dirty:      entry.dirty,
		Flushes:    entry.flushes,
		Generation: d.generation,
	}
}

func (d *DirtyPageIndex) receiptLocked(entry *pageEntry) FlushReceipt {
	return FlushReceipt{
		PageID:     entry.id,
		Bytes:      len(entry.data),
		Version:    entry.version,
		QueueLeft:  d.qlen,
		Generation: d.generation,
	}
}

// flushPageLocked applies the page-level write-back transition: clear the
// dirty bit, leave the queue, preserve the acknowledged copy and count the
// write-back. It does not advance the generation; each public caller advances
// exactly one generation step (or one step per bounded pass).
func (d *DirtyPageIndex) flushPageLocked(entry *pageEntry) {
	entry.dirty = false
	d.unlinkQueueLocked(entry)
	entry.flushed = cloneBytes(entry.data)
	entry.flushes++
	d.dirtyBytes -= int64(len(entry.data))
	d.stats.Flushes++
	d.stats.FlushedBytes += int64(len(entry.data))
}

func (d *DirtyPageIndex) enqueueTailLocked(entry *pageEntry) {
	entry.qprev = d.qtail
	entry.qnext = nil
	if d.qtail != nil {
		d.qtail.qnext = entry
	} else {
		d.qhead = entry
	}
	d.qtail = entry
	d.qlen++
}

func (d *DirtyPageIndex) unlinkQueueLocked(entry *pageEntry) {
	if entry.qprev != nil {
		entry.qprev.qnext = entry.qnext
	} else {
		d.qhead = entry.qnext
	}
	if entry.qnext != nil {
		entry.qnext.qprev = entry.qprev
	} else {
		d.qtail = entry.qprev
	}
	entry.qprev = nil
	entry.qnext = nil
	d.qlen--
}

func (d *DirtyPageIndex) moveToTailLocked(entry *pageEntry) {
	d.unlinkQueueLocked(entry)
	d.enqueueTailLocked(entry)
}

func (d *DirtyPageIndex) insertOrderLocked(pageID int) {
	position := sort.SearchInts(d.order, pageID)
	d.order = append(d.order, 0)
	copy(d.order[position+1:], d.order[position:])
	d.order[position] = pageID
}

// ---- opaque snapshot codec ----------------------------------------------

const snapshotFlagDirty = uint8(1)

type snapshotEncoder struct {
	buf []byte
}

func (e *snapshotEncoder) appendBytes(value []byte) {
	e.buf = append(e.buf, value...)
}

func (e *snapshotEncoder) u8(value uint8) {
	e.buf = append(e.buf, value)
}

func (e *snapshotEncoder) u16(value uint16) {
	e.buf = binary.BigEndian.AppendUint16(e.buf, value)
}

func (e *snapshotEncoder) u32(value uint32) {
	e.buf = binary.BigEndian.AppendUint32(e.buf, value)
}

func (e *snapshotEncoder) u64(value uint64) {
	e.buf = binary.BigEndian.AppendUint64(e.buf, value)
}

func (e *snapshotEncoder) i64(value int64) {
	e.u64(uint64(value))
}

func (e *snapshotEncoder) payload(value []byte) {
	e.u32(uint32(len(value)))
	e.buf = append(e.buf, value...)
}

func (e *snapshotEncoder) text(value string) {
	e.u32(uint32(len(value)))
	e.buf = append(e.buf, value...)
}

type snapshotDecoder struct {
	data []byte
	pos  int
}

func (r *snapshotDecoder) remaining() int {
	return len(r.data) - r.pos
}

func (r *snapshotDecoder) take(count int) ([]byte, error) {
	if count < 0 || count > r.remaining() {
		return nil, ErrBadSnapshot
	}
	value := append([]byte(nil), r.data[r.pos:r.pos+count]...)
	r.pos += count
	return value, nil
}

func (r *snapshotDecoder) readU8() (uint8, error) {
	value, err := r.take(1)
	if err != nil {
		return 0, err
	}
	return value[0], nil
}

func (r *snapshotDecoder) readU16() (uint16, error) {
	value, err := r.take(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(value), nil
}

func (r *snapshotDecoder) readU32() (uint32, error) {
	value, err := r.take(4)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(value), nil
}

func (r *snapshotDecoder) readU64() (uint64, error) {
	value, err := r.take(8)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(value), nil
}

func (r *snapshotDecoder) readI64() (int64, error) {
	value, err := r.readU64()
	return int64(value), err
}

func (r *snapshotDecoder) readPayload() ([]byte, error) {
	length, err := r.readU32()
	if err != nil {
		return nil, err
	}
	if length > uint32(r.remaining()) {
		return nil, ErrBadSnapshot
	}
	return r.take(int(length))
}

func (r *snapshotDecoder) readText() (string, error) {
	value, err := r.readPayload()
	if err != nil {
		return "", err
	}
	return string(value), nil
}

type restoredSnapshot struct {
	cfg          PageConfig
	generation   uint64
	sequence     uint64
	writes       int64
	writeBytes   int64
	flushes      int64
	flushedBytes int64
	expired      int64
	rejected     int64
	pages        map[int]*pageEntry
	order        []int
	queueOrder   []int
	qhead        *pageEntry
	qtail        *pageEntry
	dirtyBytes   int64
	pending      map[string]*FlushToken
}

func decodeSnapshot(data []byte) (*restoredSnapshot, error) {
	reader := &snapshotDecoder{data: data}

	magic, err := reader.take(len(snapshotMagic))
	if err != nil || string(magic) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	version, err := reader.readU16()
	if err != nil || version != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	pageSize, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	maxPages, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	flushBudget, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	expireBudget, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	maxPending, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	cfg := PageConfig{
		PageSize:     int(pageSize),
		MaxPages:     int(maxPages),
		FlushBudget:  int(flushBudget),
		ExpireBudget: int(expireBudget),
		MaxPending:   int(maxPending),
	}
	if validateConfig(cfg) != nil {
		return nil, ErrBadSnapshot
	}

	generation, err := reader.readU64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sequence, err := reader.readU64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	writes, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	writeBytes, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	flushes, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	flushedBytes, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	expired, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	rejected, err := reader.readI64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if writes < 0 || writeBytes < 0 || flushes < 0 || flushedBytes < 0 || expired < 0 || rejected < 0 {
		return nil, ErrBadSnapshot
	}

	queueCount32, err := reader.readU32()
	if err != nil || queueCount32 > maxSnapshotIDs {
		return nil, ErrBadSnapshot
	}
	queueOrder := make([]int, 0, int(queueCount32))
	for i := uint32(0); i < queueCount32; i++ {
		pageID, err := reader.readI64()
		if err != nil || pageID <= 0 {
			return nil, ErrBadSnapshot
		}
		queueOrder = append(queueOrder, int(pageID))
	}

	pageCount32, err := reader.readU32()
	if err != nil || pageCount32 > maxSnapshotIDs {
		return nil, ErrBadSnapshot
	}
	pages := make(map[int]*pageEntry, int(pageCount32))
	order := make([]int, 0, int(pageCount32))
	for i := uint32(0); i < pageCount32; i++ {
		pageID64, err := reader.readI64()
		if err != nil || pageID64 <= 0 {
			return nil, ErrBadSnapshot
		}
		pageID := int(pageID64)
		if _, exists := pages[pageID]; exists {
			return nil, ErrBadSnapshot
		}
		pageVersion, err := reader.readU64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		flags, err := reader.readU8()
		if err != nil || flags&^snapshotFlagDirty != 0 {
			return nil, ErrBadSnapshot
		}
		pageData, err := reader.readPayload()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		flushedData, err := reader.readPayload()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		flushCount, err := reader.readI64()
		if err != nil || flushCount < 0 {
			return nil, ErrBadSnapshot
		}
		if len(pageData) == 0 || len(pageData) > cfg.PageSize {
			return nil, ErrBadSnapshot
		}
		entry := &pageEntry{
			id:      pageID,
			data:    pageData,
			version: pageVersion,
			dirty:   flags&snapshotFlagDirty != 0,
			flushes: flushCount,
		}
		if len(flushedData) > 0 {
			if len(flushedData) > cfg.PageSize {
				return nil, ErrBadSnapshot
			}
			entry.flushed = flushedData
		}
		pages[pageID] = entry
		order = append(order, pageID)
	}
	sort.Ints(order)

	// The queue is the single source of the dirty set in the snapshot: every
	// queued id must exist and be dirty, ids must be unique, and every dirty
	// page must appear exactly once.
	queued := make(map[int]struct{}, len(queueOrder))
	for _, pageID := range queueOrder {
		entry, exists := pages[pageID]
		if !exists || !entry.dirty {
			return nil, ErrBadSnapshot
		}
		if _, duplicated := queued[pageID]; duplicated {
			return nil, ErrBadSnapshot
		}
		queued[pageID] = struct{}{}
	}
	for pageID, entry := range pages {
		if entry.dirty {
			if _, listed := queued[pageID]; !listed {
				return nil, ErrBadSnapshot
			}
		}
	}

	pendingCount32, err := reader.readU32()
	if err != nil || pendingCount32 > maxSnapshotIDs {
		return nil, ErrBadSnapshot
	}
	pending := make(map[string]*FlushToken, int(pendingCount32))
	for i := uint32(0); i < pendingCount32; i++ {
		tokenID, err := reader.readText()
		if err != nil || tokenID == "" {
			return nil, ErrBadSnapshot
		}
		pageID, err := reader.readI64()
		if err != nil || pageID <= 0 {
			return nil, ErrBadSnapshot
		}
		tokenVersion, err := reader.readU64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		if _, duplicated := pending[tokenID]; duplicated {
			return nil, ErrBadSnapshot
		}
		pending[tokenID] = &FlushToken{
			ID:      tokenID,
			PageID:  int(pageID),
			Version: tokenVersion,
		}
	}

	if reader.pos != len(reader.data) {
		return nil, ErrBadSnapshot
	}

	var qhead, qtail *pageEntry
	dirtyBytes := int64(0)
	for _, pageID := range queueOrder {
		entry := pages[pageID]
		entry.qprev = qtail
		entry.qnext = nil
		if qtail != nil {
			qtail.qnext = entry
		} else {
			qhead = entry
		}
		qtail = entry
		dirtyBytes += int64(len(entry.data))
	}
	for _, entry := range pages {
		if entry.dirty {
			continue
		}
		// Clean pages must not carry queue links from a previous life.
		entry.qprev = nil
		entry.qnext = nil
	}

	return &restoredSnapshot{
		cfg:          cfg,
		generation:   generation,
		sequence:     sequence,
		writes:       writes,
		writeBytes:   writeBytes,
		flushes:      flushes,
		flushedBytes: flushedBytes,
		expired:      expired,
		rejected:     rejected,
		pages:        pages,
		order:        order,
		queueOrder:   queueOrder,
		qhead:        qhead,
		qtail:        qtail,
		dirtyBytes:   dirtyBytes,
		pending:      pending,
	}, nil
}
