package task

import (
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the replication slot retention ledger.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrSlotExists        = errors.New("replication slot already exists")
	ErrSlotMissing       = errors.New("replication slot is not known")
	ErrSlotLimit         = errors.New("replication slot capacity reached")
	ErrSegmentLimit      = errors.New("retained segment capacity reached")
	ErrPendingLimit      = errors.New("pending advance capacity reached")
	ErrStaleSlot         = errors.New("replication slot generation is stale")
	ErrPositionOrder     = errors.New("confirmed position must move forward")
	ErrPositionRecycled  = errors.New("confirmed position is already recycled")
	ErrRecycleOrder      = errors.New("recycle boundary must move forward")
	ErrRecycleAhead      = errors.New("recycle boundary is beyond the log end")
	ErrAdvanceMissing    = errors.New("pending advance is not known")
	ErrAdvanceStale      = errors.New("pending advance no longer matches the slot")
	ErrSnapshotRetention = errors.New("snapshot references a recycled interval")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// SlotRetentionConfig bounds one replication slot retention ledger.
type SlotRetentionConfig struct {
	MaxSlots      int // replication slots the ledger may hold at once
	MaxSegments   int // retained log segments the ledger may keep
	RecycleBudget int // segments one recycle pass may drop
	MaxPending    int // advance preparations that may be open at once
}

// SlotHandle names one replication slot at one generation. A slot that is
// dropped and created again under the same name gets a new generation and
// every handle of an earlier generation stops working.
type SlotHandle struct {
	Name       string
	Generation uint64
}

// SlotRecord is the visible state of one replication slot.
type SlotRecord struct {
	Name         string
	RestartLSN   uint64 // position the slot restarts from
	ConfirmedLSN uint64 // position the slot has confirmed
	Lag          uint64 // log end minus the confirmed position
	Generation   uint64 // slot generation
	Advances     int64
}

// LogSegment is one retained interval [From, To) of the log.
type LogSegment struct {
	From uint64
	To   uint64
}

// AdvanceToken identifies one prepared confirmation.
type AdvanceToken struct {
	ID             string
	Name           string
	SlotGeneration uint64
	TargetLSN      uint64
}

// AdvanceReceipt is the outcome of one accepted confirmation.
type AdvanceReceipt struct {
	Name           string
	ConfirmedLSN   uint64
	Lag            uint64
	SlotGeneration uint64
	Generation     uint64
}

// RecycleReceipt is the outcome of one bounded recycle pass.
type RecycleReceipt struct {
	RetainedFrom  uint64 // boundary after the pass
	Through       uint64 // boundary the pass asked for
	Dropped       int    // segments removed by this pass
	Deferred      int    // segments at or below Through that stayed
	RetainedBytes int64
	Generation    uint64
}

// SlotRetentionStats counts the activity of one ledger.
type SlotRetentionStats struct {
	Slots         int
	Segments      int
	RetainedBytes int64
	Advances      int64
	Recycles      int64
	Rejected      int64
	Generation    uint64
}

// RetentionAudit reconciles the slot table with the retained segment table.
type RetentionAudit struct {
	Slots        int
	Segments     int
	RetainedFrom uint64
	LogEnd       uint64
	Consistent   bool
	Generation   uint64
}

// slotEntry is one replication slot plus its bookkeeping.
type slotEntry struct {
	name       string
	restart    uint64
	confirmed  uint64
	generation uint64
	advances   int64
}

// pendingAdvance is one prepared confirmation.
type pendingAdvance struct {
	id         string
	name       string
	generation uint64
	confirmed  uint64
	target     uint64
}

// SlotRetentionLedger arbitrates the replication slot table, the retained log
// segment table, the prepared confirmations and the counters that reconcile
// them. The slot table and the segment table share one generation and one
// recycle boundary.
type SlotRetentionLedger struct {
	cfg SlotRetentionConfig

	mu           sync.Mutex
	generation   uint64
	sequence     uint64
	retainedFrom uint64
	logEnd       uint64
	slots        map[string]*slotEntry
	segments     []LogSegment
	pending      map[string]*pendingAdvance
	stats        SlotRetentionStats
}

// NewSlotRetentionLedger builds an empty ledger with the given bounds. The
// ledger starts at generation 1, with no slots, no retained segments and no
// open confirmation.
func NewSlotRetentionLedger(cfg SlotRetentionConfig) *SlotRetentionLedger {
	return &SlotRetentionLedger{
		cfg:        cfg,
		generation: 1,
		slots:      make(map[string]*slotEntry),
		pending:    make(map[string]*pendingAdvance),
		stats:      SlotRetentionStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *SlotRetentionLedger) Config() SlotRetentionConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Generation reports the current ledger generation.
func (l *SlotRetentionLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// RetainedFrom reports the first log position still retained.
func (l *SlotRetentionLedger) RetainedFrom() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.retainedFrom
}

// LogEnd reports the end of the written log.
func (l *SlotRetentionLedger) LogEnd() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.logEnd
}

// SlotCount reports how many replication slots the ledger holds.
func (l *SlotRetentionLedger) SlotCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.slots)
}

// PendingAdvances reports how many confirmations are prepared but not
// committed.
func (l *SlotRetentionLedger) PendingAdvances() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.pending)
}

// Slots reports every slot name in ascending order.
func (l *SlotRetentionLedger) Slots() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	names := make([]string, 0, len(l.slots))
	for name := range l.slots {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Slot reports one replication slot.
func (l *SlotRetentionLedger) Slot(name string) (SlotRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	slot, ok := l.slots[name]
	if !ok {
		return SlotRecord{}, false
	}
	return l.recordLocked(slot), true
}

// SlotView reports every slot in ascending name order. The view is a copy:
// rewriting it leaves the ledger untouched.
func (l *SlotRetentionLedger) SlotView() []SlotRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	names := make([]string, 0, len(l.slots))
	for name := range l.slots {
		names = append(names, name)
	}
	sort.Strings(names)
	view := make([]SlotRecord, 0, len(names))
	for _, name := range names {
		view = append(view, l.recordLocked(l.slots[name]))
	}
	return view
}

// Segments reports the retained log segments in ascending order.
func (l *SlotRetentionLedger) Segments() []LogSegment {
	l.mu.Lock()
	defer l.mu.Unlock()
	segments := make([]LogSegment, len(l.segments))
	copy(segments, l.segments)
	return segments
}

// RetainedBytes reports how many log positions the retained segments cover.
func (l *SlotRetentionLedger) RetainedBytes() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.retainedBytesLocked()
}

// Stats returns the counters of the ledger.
func (l *SlotRetentionLedger) Stats() SlotRetentionStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Reconcile compares the slot table, the retained segment table and the
// recycle boundary, and reports whether they agree.
func (l *SlotRetentionLedger) Reconcile() RetentionAudit {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.auditLocked()
}

// Configure replaces the bounds without touching slots, segments or the
// retained boundary. Every bound must be positive. Shrinking a bound below the
// current population is accepted: existing slots and segments are kept and the
// bound only limits later growth. A successful configuration advances the
// generation.
func (l *SlotRetentionLedger) Configure(cfg SlotRetentionConfig) error {
	return errNotImplemented
}

// CreateSlot creates one replication slot at the current log end and returns
// its handle. The name must not be empty, must not be in use and the ledger
// must stay within MaxSlots. A slot that was dropped earlier is created at a
// new generation.
func (l *SlotRetentionLedger) CreateSlot(name string) (SlotHandle, error) {
	return SlotHandle{}, errNotImplemented
}

// DropSlot removes one replication slot. The handle must be of the current
// slot generation. Dropping advances the generation.
func (l *SlotRetentionLedger) DropSlot(handle SlotHandle) error {
	return errNotImplemented
}

// Advance moves the confirmed position of one slot forward and reports the new
// state. The target must be beyond the confirmed position and must not be
// below the retained boundary. A target beyond the log end extends the log and
// appends one retained segment. An accepted advance advances the generation.
func (l *SlotRetentionLedger) Advance(handle SlotHandle, lsn uint64) (AdvanceReceipt, error) {
	return AdvanceReceipt{}, errNotImplemented
}

// BeginAdvance prepares one confirmation without changing the visible slot
// state. The target is validated against the slot and the retained boundary,
// at most MaxPending preparations may be open at once and a slot may have only
// one preparation open. Preparation does not advance the generation.
func (l *SlotRetentionLedger) BeginAdvance(handle SlotHandle, lsn uint64) (AdvanceToken, error) {
	return AdvanceToken{}, errNotImplemented
}

// CommitAdvance applies one prepared confirmation. The slot must still exist
// at the same generation, must not have advanced since the preparation and the
// target must still be above the retained boundary; otherwise the commit is
// rejected with ErrAdvanceStale and the ledger is left untouched. An accepted
// commit advances the generation.
func (l *SlotRetentionLedger) CommitAdvance(token AdvanceToken) (AdvanceReceipt, error) {
	return AdvanceReceipt{}, errNotImplemented
}

// AbortAdvance drops one prepared confirmation and releases its slot.
func (l *SlotRetentionLedger) AbortAdvance(token AdvanceToken) error {
	return errNotImplemented
}

// Recycle drops retained segments that end at or below Through, oldest first and
// at most RecycleBudget per pass. Through must be beyond the retained boundary
// and must not exceed the log end. The retained boundary moves to the end of
// the last dropped segment. A pass that drops at least one segment advances the
// generation.
func (l *SlotRetentionLedger) Recycle(through uint64) (RecycleReceipt, error) {
	return RecycleReceipt{}, errNotImplemented
}

// Reset drops every slot, every segment, every preparation and every counter,
// and returns the ledger to an empty state at the current generation plus one.
func (l *SlotRetentionLedger) Reset() error {
	return errNotImplemented
}

// Snapshot exports the whole ledger as opaque bytes. The payload carries the
// bounds, the slots, the retained segments, the recycle boundary, the log end
// and the counters.
func (l *SlotRetentionLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A snapshot whose retained
// boundary is older than the live boundary is rejected with
// ErrSnapshotRetention because the intervals it names have already been
// recycled. Every rejected restore leaves the live state untouched.
func (l *SlotRetentionLedger) Restore(data []byte) error {
	return errNotImplemented
}

// recordLocked builds the visible record of one slot. The caller holds l.mu.
func (l *SlotRetentionLedger) recordLocked(slot *slotEntry) SlotRecord {
	lag := uint64(0)
	if l.logEnd > slot.confirmed {
		lag = l.logEnd - slot.confirmed
	}
	return SlotRecord{
		Name:         slot.name,
		RestartLSN:   slot.restart,
		ConfirmedLSN: slot.confirmed,
		Lag:          lag,
		Generation:   slot.generation,
		Advances:     slot.advances,
	}
}

// retainedBytesLocked sums the covered positions. The caller holds l.mu.
func (l *SlotRetentionLedger) retainedBytesLocked() int64 {
	var total int64
	for _, segment := range l.segments {
		if segment.To > segment.From {
			total += int64(segment.To - segment.From)
		}
	}
	return total
}

// auditLocked compares the slot table with the retained segment table. The
// caller holds l.mu.
func (l *SlotRetentionLedger) auditLocked() RetentionAudit {
	audit := RetentionAudit{
		Slots:        len(l.slots),
		Segments:     len(l.segments),
		RetainedFrom: l.retainedFrom,
		LogEnd:       l.logEnd,
		Consistent:   true,
		Generation:   l.generation,
	}
	expected := l.retainedFrom
	for _, segment := range l.segments {
		if segment.From != expected || segment.To <= segment.From {
			audit.Consistent = false
		}
		expected = segment.To
	}
	if expected != l.logEnd || l.retainedFrom > l.logEnd {
		audit.Consistent = false
	}
	for _, slot := range l.slots {
		if slot.restart > slot.confirmed || slot.confirmed > l.logEnd {
			audit.Consistent = false
		}
	}
	return audit
}
