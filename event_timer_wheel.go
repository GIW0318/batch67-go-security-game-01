package task

import (
	"bytes"
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the event timer wheel.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTimerUnknown    = errors.New("timer is not defined")
	ErrTimerExists     = errors.New("timer is already defined")
	ErrTimerLimit      = errors.New("timer capacity reached")
	ErrDeadlineOrder   = errors.New("deadline is outside the allowed order")
	ErrTimeOrder       = errors.New("the wheel cannot move backwards")
	ErrTimerState      = errors.New("timer is not in a usable state")
	ErrTombstoneExists = errors.New("timer already carries this tombstone")
	ErrStaleGeneration = errors.New("wheel generation is out of date")
	ErrPlanUnknown     = errors.New("advance plan is not known")
	ErrPlanStale       = errors.New("advance plan no longer matches the wheel")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Timer states kept by the wheel.
const (
	TimerPending   = "pending"
	TimerCancelled = "cancelled"
	TimerFired     = "fired"
)

// Tombstone kinds stored in the invalidation ledger.
const (
	TombstoneCancel     = "cancel"
	TombstoneReschedule = "reschedule"
)

// snapshotMagicLine prefixes every serialized payload. The framing is three
// compact lines: magic, JSON body, CRC32 checksum.
const snapshotMagicLine = "GSB-BATCH67-ETW-SNAPSHOT-V1"

const snapshotPayloadMagic = "gsb-batch67-event-timer-wheel"

// WheelConfig bounds one timer wheel. MaxTimers and MaxPhases may become
// smaller than the current wheel after a configuration change; existing timers
// are never dropped by a configuration or by a restore.
type WheelConfig struct {
	MaxTimers    int // timers the wheel may hold at once
	MaxPhases    int // encounter phases the wheel accepts
	ExpireBudget int // tombstones one expiry pass may inspect
}

// TimerView reports one timer. Repeat is the interval added to a fired
// deadline; zero means the timer fires once.
type TimerView struct {
	TimerID    string
	Phase      int
	Repeat     int
	Deadline   uint64
	State      string
	Generation uint64
	Revision   uint64
}

// FireRecord reports one fired occurrence.
type FireRecord struct {
	TimerID  string
	Phase    int
	Deadline uint64
	Repeat   int
	Sequence uint64
}

// TombstoneView reports one invalidation record. Kind is "cancel" or
// "reschedule"; NewDeadline is only meaningful for a reschedule.
type TombstoneView struct {
	TimerID     string
	Deadline    uint64
	Kind        string
	NewDeadline uint64
	Generation  uint64
	Revision    uint64
}

// AdvancePlan identifies one prepared clock advance. It is an opaque handle:
// the timers it will fire are only visible after it is committed.
type AdvancePlan struct {
	PlanID     string
	Phase      int
	Now        uint64
	Generation uint64
	Revision   uint64
}

// AdvanceReport is the outcome of one accepted clock advance.
type AdvanceReport struct {
	PlanID     string
	Phase      int
	Now        uint64
	Fired      int // timers fired in this advance
	Repeated   int // fired timers that were re-armed
	Generation uint64
	Revision   uint64
}

// ExpireReport is the outcome of one bounded tombstone expiry pass.
type ExpireReport struct {
	Examined   int // tombstones inspected in this pass
	Expired    int // tombstones removed
	Remaining  int // tombstones still waiting
	BudgetLeft int // tombstones the pass was allowed to inspect but did not
	Generation uint64
}

// WheelStats counts the activity of one timer wheel.
type WheelStats struct {
	Timers      int
	Pending     int
	Completed   int
	Cancelled   int
	Tombstones  int
	Adds        int64
	Reschedules int64
	Cancels     int64
	Advances    int64
	Fires       int64
	Expirations int64
	Rejected    int64
	Generation  uint64
	Revision    uint64
}

// wheelTimer is one stored timer. The view is the single source of truth for
// the timer table; the slot buckets and the tombstone index are derived
// indexes kept transactionally in sync with it.
type wheelTimer struct {
	view TimerView
}

// planIntent is one timer occurrence captured by a staged plan.
type planIntent struct {
	timerID  string
	deadline uint64
}

// wheelPlan is one prepared advance.
type wheelPlan struct {
	view    AdvancePlan
	closed  bool
	intents []planIntent
}

// deadlineHeap is a min-heap of slot deadlines. Duplicate and stale entries
// are tolerated and validated against the live slot map when inspected.
type deadlineHeap []uint64

func (h deadlineHeap) Len() int           { return len(h) }
func (h deadlineHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h deadlineHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *deadlineHeap) Push(value any) {
	*h = append(*h, value.(uint64))
}

func (h *deadlineHeap) Pop() any {
	old := *h
	n := len(old)
	value := old[n-1]
	*h = old[:n-1]
	return value
}

// snapshotPayload is the versioned, checksummed on-disk representation.
type snapshotPayload struct {
	Magic      string          `json:"magic"`
	Version    int             `json:"version"`
	Config     WheelConfig     `json:"config"`
	Generation uint64          `json:"generation"`
	Revision   uint64          `json:"revision"`
	Now        uint64          `json:"now"`
	Sequence   uint64          `json:"sequence"`
	Timers     []TimerView     `json:"timers"`
	Tombstones []TombstoneView `json:"tombstones"`
	Fired      []FireRecord    `json:"fired"`
	Stats      WheelStats      `json:"stats"`
}

// EventTimerWheel arbitrates the timer table, the deadline slots, the phase
// cursor, the tombstone ledger, the fired log and the expiry cursor shared by
// the add, reschedule, cancel, advance and restore paths.
type EventTimerWheel struct {
	cfg WheelConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	idCounter  uint64
	now        uint64
	timers     map[string]*wheelTimer
	slots      map[uint64][]string
	heap       deadlineHeap
	tombstones []TombstoneView
	fired      []FireRecord
	plans      map[string]*wheelPlan
	expireAt   int
	stats      WheelStats
}

// NewEventTimerWheel builds a usable, empty wheel with the given bounds. The
// wheel starts at clock zero, generation 1 and revision 0.
func NewEventTimerWheel(cfg WheelConfig) *EventTimerWheel {
	return &EventTimerWheel{
		cfg:        cfg,
		generation: 1,
		timers:     make(map[string]*wheelTimer),
		slots:      make(map[uint64][]string),
		plans:      make(map[string]*wheelPlan),
		heap:       make(deadlineHeap, 0),
		stats:      WheelStats{Generation: 1},
	}
}

// Config returns the bounds the wheel was built with.
func (w *EventTimerWheel) Config() WheelConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Now reports the current wheel clock.
func (w *EventTimerWheel) Now() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

// Generation reports the current wheel generation. It advances on every
// accepted configuration and is re-established by a restore. Adding,
// rescheduling, cancelling and advancing leave it unchanged.
func (w *EventTimerWheel) Generation() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.generation
}

// Revision reports the current revision of the wheel.
func (w *EventTimerWheel) Revision() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.revision
}

// Stats returns the counters of the wheel. The state-derived counts are
// recomputed from the timer table and tombstone ledger so every report stays
// consistent with the shared facts.
func (w *EventTimerWheel) Stats() WheelStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.statsViewLocked()
}

func (w *EventTimerWheel) statsViewLocked() WheelStats {
	stats := w.stats
	stats.Generation = w.generation
	stats.Revision = w.revision
	stats.Timers = len(w.timers)
	stats.Tombstones = len(w.tombstones)
	var pending, completed, cancelled int
	for _, timer := range w.timers {
		switch timer.view.State {
		case TimerPending:
			pending++
		case TimerFired:
			completed++
		case TimerCancelled:
			cancelled++
		}
	}
	stats.Pending = pending
	stats.Completed = completed
	stats.Cancelled = cancelled
	return stats
}

// Timer reports one timer, including cancelled and fired timers that have not
// been expired yet.
func (w *EventTimerWheel) Timer(timerID string) (TimerView, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	timer, ok := w.timers[timerID]
	if !ok {
		return TimerView{}, false
	}
	return timer.view, true
}

// Timers reports every timer in ascending identifier order.
func (w *EventTimerWheel) Timers() []TimerView {
	w.mu.Lock()
	defer w.mu.Unlock()
	views := make([]TimerView, 0, len(w.timers))
	for _, timer := range w.timers {
		views = append(views, timer.view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].TimerID < views[j].TimerID })
	return views
}

// Fired reports the fired occurrences in fire order.
func (w *EventTimerWheel) Fired() []FireRecord {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]FireRecord(nil), w.fired...)
}

// FiredCount reports how many occurrences have fired.
func (w *EventTimerWheel) FiredCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.fired)
}

// Tombstones reports every invalidation record in ascending timer identifier
// order, ties broken by ascending deadline.
func (w *EventTimerWheel) Tombstones() []TombstoneView {
	w.mu.Lock()
	defer w.mu.Unlock()
	records := append([]TombstoneView(nil), w.tombstones...)
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].TimerID != records[j].TimerID {
			return records[i].TimerID < records[j].TimerID
		}
		return records[i].Deadline < records[j].Deadline
	})
	return records
}

// ExpirePending reports how many tombstones are waiting for an expiry pass.
func (w *EventTimerWheel) ExpirePending() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.tombstones)
}

// NextDeadline reports the earliest deadline among pending timers. The heap
// is a lazy min-index: stale top entries are discarded in amortized logarithmic
// work and the steady-state query is O(1).
func (w *EventTimerWheel) NextDeadline() (uint64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for w.heap.Len() > 0 {
		deadline := w.heap[0]
		if _, ok := w.slots[deadline]; ok {
			return deadline, true
		}
		heap.Pop(&w.heap)
	}
	return 0, false
}

// SlotDeadlines reports every deadline that currently holds at least one
// pending timer, in ascending order.
func (w *EventTimerWheel) SlotDeadlines() []uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	deadlines := make([]uint64, 0, len(w.slots))
	for deadline := range w.slots {
		deadlines = append(deadlines, deadline)
	}
	sort.Slice(deadlines, func(i, j int) bool { return deadlines[i] < deadlines[j] })
	return deadlines
}

// PhaseTimers reports every pending timer of one phase in ascending identifier
// order.
func (w *EventTimerWheel) PhaseTimers(phase int) []TimerView {
	w.mu.Lock()
	defer w.mu.Unlock()
	views := make([]TimerView, 0)
	for _, timer := range w.timers {
		if timer.view.State == TimerPending && timer.view.Phase == phase {
			views = append(views, timer.view)
		}
	}
	sort.Slice(views, func(i, j int) bool { return views[i].TimerID < views[j].TimerID })
	return views
}

// Configure replaces the bounds without touching the clock, timers,
// tombstones or the fired log. Every bound must be positive; an invalid bound
// is rejected with ErrInvalidArgument. Existing timers are preserved even when
// MaxTimers is smaller than the current timer count. A successful configuration
// advances the generation and leaves the revision unchanged.
func (w *EventTimerWheel) Configure(cfg WheelConfig) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cfg.MaxTimers <= 0 || cfg.MaxPhases <= 0 || cfg.ExpireBudget <= 0 {
		w.stats.Rejected++
		return ErrInvalidArgument
	}
	w.cfg = cfg
	w.generation++
	return nil
}

// SetNow moves the clock forward without firing anything. The new time must not
// be smaller than the current time; moving forward advances the revision and
// setting the same time changes nothing.
func (w *EventTimerWheel) SetNow(now uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if now < w.now {
		w.stats.Rejected++
		return ErrTimeOrder
	}
	if now == w.now {
		return nil
	}
	w.now = now
	w.revision++
	return nil
}

// AddTimer defines one timer. The identifier must not be empty and must be
// unused, the phase must fall between one and MaxPhases, the repeat interval
// must not be negative, the first deadline must not lie before the current
// time and the wheel must stay within MaxTimers. A fresh timer starts pending
// at the current generation. An accepted definition advances the revision and
// arms the deadline slot.
func (w *EventTimerWheel) AddTimer(timerID string, phase, repeat int, first uint64, generation uint64) (TimerView, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if timerID == "" || phase < 1 || phase > w.cfg.MaxPhases || repeat < 0 {
		w.stats.Rejected++
		return TimerView{}, ErrInvalidArgument
	}
	if generation != w.generation {
		w.stats.Rejected++
		return TimerView{}, ErrStaleGeneration
	}
	if first < w.now {
		w.stats.Rejected++
		return TimerView{}, ErrDeadlineOrder
	}
	if _, exists := w.timers[timerID]; exists {
		w.stats.Rejected++
		return TimerView{}, ErrTimerExists
	}
	if len(w.timers) >= w.cfg.MaxTimers {
		w.stats.Rejected++
		return TimerView{}, ErrTimerLimit
	}

	w.revision++
	view := TimerView{
		TimerID:    timerID,
		Phase:      phase,
		Repeat:     repeat,
		Deadline:   first,
		State:      TimerPending,
		Generation: w.generation,
		Revision:   w.revision,
	}
	w.timers[timerID] = &wheelTimer{view: view}
	w.armSlotLocked(first, timerID)
	w.stats.Adds++
	return view, nil
}

// Reschedule moves one pending timer to a later or earlier deadline. The timer
// must exist, must still be pending, the new deadline must not lie before the
// current time and the caller must present the current generation. The old
// deadline slot is invalidated with a reschedule tombstone carrying the new
// deadline. An accepted reschedule advances the revision.
func (w *EventTimerWheel) Reschedule(timerID string, next uint64, generation uint64) (TimerView, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if generation != w.generation {
		w.stats.Rejected++
		return TimerView{}, ErrStaleGeneration
	}
	timer, ok := w.timers[timerID]
	if !ok {
		w.stats.Rejected++
		return TimerView{}, ErrTimerUnknown
	}
	if timer.view.State != TimerPending {
		w.stats.Rejected++
		return TimerView{}, ErrTimerState
	}
	if next < w.now {
		w.stats.Rejected++
		return TimerView{}, ErrDeadlineOrder
	}

	oldDeadline := timer.view.Deadline
	w.revision++
	tombstone := TombstoneView{
		TimerID:     timerID,
		Deadline:    oldDeadline,
		Kind:        TombstoneReschedule,
		NewDeadline: next,
		Generation:  w.generation,
		Revision:    w.revision,
	}
	w.appendTombstoneLocked(tombstone)
	w.disarmSlotLocked(oldDeadline, timerID)

	timer.view.Deadline = next
	timer.view.Revision = w.revision
	w.armSlotLocked(next, timerID)
	w.stats.Reschedules++
	return timer.view, nil
}

// Cancel stops one pending timer. The timer must exist, must still be pending
// and the caller must present the current generation. The deadline slot is
// invalidated with a cancel tombstone and the timer moves to the cancelled
// state. Cancelling an already cancelled timer is rejected with
// ErrTombstoneExists. An accepted cancellation advances the revision.
func (w *EventTimerWheel) Cancel(timerID string, generation uint64) (TimerView, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if generation != w.generation {
		w.stats.Rejected++
		return TimerView{}, ErrStaleGeneration
	}
	timer, ok := w.timers[timerID]
	if !ok {
		w.stats.Rejected++
		return TimerView{}, ErrTimerUnknown
	}
	switch timer.view.State {
	case TimerCancelled:
		w.stats.Rejected++
		return TimerView{}, ErrTombstoneExists
	case TimerFired:
		w.stats.Rejected++
		return TimerView{}, ErrTimerState
	}

	oldDeadline := timer.view.Deadline
	w.revision++
	tombstone := TombstoneView{
		TimerID:    timerID,
		Deadline:   oldDeadline,
		Kind:       TombstoneCancel,
		Generation: w.generation,
		Revision:   w.revision,
	}
	w.appendTombstoneLocked(tombstone)
	w.disarmSlotLocked(oldDeadline, timerID)

	timer.view.State = TimerCancelled
	timer.view.Revision = w.revision
	w.stats.Cancels++
	return timer.view, nil
}

// AdvanceTo fires every pending timer of the given phase whose deadline is not
// later than the new time, in deadline order and ascending identifier order
// within one deadline. A repeated timer is re-armed at its deadline plus the
// repeat interval and fires at most once in one advance; a once timer becomes
// fired. The new time must not be smaller than the current time and the phase
// must be valid. A timer whose phase differs, whose deadline no longer matches
// the slot or whose slot carries a tombstone is never fired. An advance that
// moves the clock or fires anything advances the revision.
func (w *EventTimerWheel) AdvanceTo(phase int, now uint64) (AdvanceReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if phase < 1 || phase > w.cfg.MaxPhases {
		w.stats.Rejected++
		return AdvanceReport{}, ErrInvalidArgument
	}
	if now < w.now {
		w.stats.Rejected++
		return AdvanceReport{}, ErrTimeOrder
	}

	dueDeadlines, intents := w.collectDueLocked(phase, now)
	planID := w.nextIDLocked("advance")
	report := w.commitIntentsLocked(phase, now, intents, planID)
	w.restoreHeapRepresentativesLocked(dueDeadlines)
	w.stats.Advances++
	return report, nil
}

// StageAdvance prepares one clock advance without firing anything. The caller
// must present the current generation, the phase must be valid and the new time
// must not lie before the current time. The plan records the revision it was
// prepared from; staging changes neither the clock nor the revision.
func (w *EventTimerWheel) StageAdvance(phase int, now uint64, generation uint64) (AdvancePlan, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if generation != w.generation {
		w.stats.Rejected++
		return AdvancePlan{}, ErrStaleGeneration
	}
	if phase < 1 || phase > w.cfg.MaxPhases {
		w.stats.Rejected++
		return AdvancePlan{}, ErrInvalidArgument
	}
	if now < w.now {
		w.stats.Rejected++
		return AdvancePlan{}, ErrTimeOrder
	}

	dueDeadlines, intents := w.collectDueLocked(phase, now)
	// Staging must not change the observable index: put one representative for
	// every surviving due bucket back into the heap.
	w.restoreHeapRepresentativesLocked(dueDeadlines)

	planID := w.nextIDLocked("plan")
	plan := AdvancePlan{
		PlanID:     planID,
		Phase:      phase,
		Now:        now,
		Generation: w.generation,
		Revision:   w.revision,
	}
	w.plans[planID] = &wheelPlan{view: plan, intents: intents}
	return plan, nil
}

// CommitAdvance applies one prepared advance atomically. The plan must be
// known, must not have been closed, its generation must still be current and
// the wheel must still stand at the revision the plan was prepared from;
// otherwise the plan is rejected with ErrPlanUnknown or ErrPlanStale and
// nothing changes. An accepted commit fires the due timers and advances the
// revision exactly like a direct advance.
func (w *EventTimerWheel) CommitAdvance(plan AdvancePlan) (AdvanceReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	prepared, ok := w.plans[plan.PlanID]
	if !ok {
		w.stats.Rejected++
		return AdvanceReport{}, ErrPlanUnknown
	}
	if prepared.closed {
		w.stats.Rejected++
		return AdvanceReport{}, ErrPlanUnknown
	}
	if prepared.view.Generation != w.generation || prepared.view.Revision != w.revision {
		w.stats.Rejected++
		return AdvanceReport{}, ErrPlanStale
	}

	report := w.commitIntentsLocked(prepared.view.Phase, prepared.view.Now, prepared.intents, prepared.view.PlanID)
	prepared.closed = true
	w.stats.Advances++
	return report, nil
}

// AbortAdvance drops one prepared advance without touching the clock, the
// timers or the revision. An unknown or already closed plan is rejected with
// ErrPlanUnknown.
func (w *EventTimerWheel) AbortAdvance(plan AdvancePlan) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	prepared, ok := w.plans[plan.PlanID]
	if !ok || prepared.closed {
		w.stats.Rejected++
		return ErrPlanUnknown
	}
	prepared.closed = true
	return nil
}

// Expire inspects at most ExpireBudget tombstones, continuing where the
// previous pass stopped and wrapping at the end, and removes them. A cancel
// tombstone also removes the cancelled timer record, which frees timer
// capacity; a reschedule tombstone is removed without touching the live timer.
// It reports how many tombstones it examined, how many it removed, how many
// remain and how much of the budget was left. A pass that removes anything
// advances the revision.
func (w *EventTimerWheel) Expire() (ExpireReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	budget := w.cfg.ExpireBudget
	remaining := len(w.tombstones)
	report := ExpireReport{Generation: w.generation, Remaining: remaining, BudgetLeft: budget}

	if remaining == 0 || budget <= 0 {
		return report, nil
	}

	examined := budget
	if examined > remaining {
		examined = remaining
	}
	for index := 0; index < examined; index++ {
		record := w.tombstones[index]
		if record.Kind == TombstoneCancel {
			if timer, ok := w.timers[record.TimerID]; ok && timer.view.State == TimerCancelled {
				delete(w.timers, record.TimerID)
			}
		}
	}

	// The ledger is a FIFO queue whose head is the expiry cursor; consuming the
	// inspected prefix costs O(examined), never O(total tombstones).
	w.tombstones = w.tombstones[examined:]
	if len(w.tombstones) == 0 {
		w.tombstones = nil
		w.expireAt = 0
	}
	w.expireAt = 0

	w.revision++
	w.stats.Expirations++
	return ExpireReport{
		Examined:   examined,
		Expired:    examined,
		Remaining:  len(w.tombstones),
		BudgetLeft: budget - examined,
		Generation: w.generation,
	}, nil
}

// Snapshot exports the wheel as opaque bytes. The payload carries the bounds,
// the generation, the revision, the clock, every timer with its phase, repeat
// interval, deadline and state, the tombstone ledger, the fired log and the
// counters. Prepared advance plans are not part of the payload.
func (w *EventTimerWheel) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	timers := make([]TimerView, 0, len(w.timers))
	for _, timer := range w.timers {
		timers = append(timers, timer.view)
	}
	sort.Slice(timers, func(i, j int) bool { return timers[i].TimerID < timers[j].TimerID })

	payload := snapshotPayload{
		Magic:      snapshotPayloadMagic,
		Version:    1,
		Config:     w.cfg,
		Generation: w.generation,
		Revision:   w.revision,
		Now:        w.now,
		Sequence:   w.sequence,
		Timers:     timers,
		Tombstones: append([]TombstoneView(nil), w.tombstones...),
		Fired:      append([]FireRecord(nil), w.fired...),
		Stats:      w.statsViewLocked(),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	checksum := crc32.ChecksumIEEE(body)
	var buffer bytes.Buffer
	buffer.WriteString(snapshotMagicLine)
	buffer.WriteByte('\n')
	buffer.Write(body)
	buffer.WriteByte('\n')
	fmt.Fprintf(&buffer, "%08x\n", checksum)
	return buffer.Bytes(), nil
}

// Restore replaces the bounds, clock, timers, tombstones, fired log,
// generation, revision and counters with one snapshot atomically. Tombstones
// recorded by the live wheel after the payload was produced are retained and
// re-applied on top of the restored state: a timer the live wheel cancelled
// stays cancelled, and a rescheduled timer keeps the deadline the live wheel
// gave it. Deadline slots are rebuilt from the resulting timer states, never
// copied from the payload. A malformed payload is rejected with ErrBadSnapshot
// and leaves the current wheel untouched.
func (w *EventTimerWheel) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	payload, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	// Capture the live ledger before replacing anything. Records that are
	// exact copies of payload records belong to the snapshot; every other live
	// record is a post-snapshot invalidation that must keep applying.
	liveTombstones := append([]TombstoneView(nil), w.tombstones...)
	delta := postSnapshotTombstones(payload.Tombstones, liveTombstones)

	newTimers := make(map[string]*wheelTimer, len(payload.Timers))
	for index := range payload.Timers {
		view := payload.Timers[index]
		newTimers[view.TimerID] = &wheelTimer{view: view}
	}

	// Re-apply post-snapshot invalidations in ledger order. The snapshot's own
	// timer states already reflect its own tombstones; the delta converges the
	// restored facts to the live wheel's latest decisions.
	for _, record := range delta {
		timer, ok := newTimers[record.TimerID]
		if !ok {
			continue
		}
		switch record.Kind {
		case TombstoneCancel:
			if timer.view.State == TimerPending {
				timer.view.State = TimerCancelled
			}
		case TombstoneReschedule:
			if timer.view.State == TimerPending {
				timer.view.Deadline = record.NewDeadline
			}
		}
	}

	mergedTombstones := make([]TombstoneView, 0, len(payload.Tombstones)+len(delta))
	mergedTombstones = append(mergedTombstones, payload.Tombstones...)
	mergedTombstones = append(mergedTombstones, delta...)

	// Rebuild every slot and the heap strictly from the reconciled timer facts;
	// the tombstone ledger itself is the reconciliation record.
	newSlots := make(map[uint64][]string, len(newTimers))
	newHeap := make(deadlineHeap, 0, len(newTimers))
	timerIDs := make([]string, 0, len(newTimers))
	for timerID := range newTimers {
		timerIDs = append(timerIDs, timerID)
	}
	sort.Strings(timerIDs)
	for _, timerID := range timerIDs {
		timer := newTimers[timerID]
		if timer.view.State != TimerPending {
			continue
		}
		deadline := timer.view.Deadline
		if len(newSlots[deadline]) == 0 {
			heap.Push(&newHeap, deadline)
		}
		newSlots[deadline] = insertSortedID(newSlots[deadline], timerID)
	}

	restoredStats := payload.Stats
	restoredStats.Generation = payload.Generation
	restoredStats.Revision = payload.Revision
	restoredStats.Timers = len(newTimers)
	restoredStats.Tombstones = len(mergedTombstones)
	var pending, completed, cancelled int
	for _, timer := range newTimers {
		switch timer.view.State {
		case TimerPending:
			pending++
		case TimerFired:
			completed++
		case TimerCancelled:
			cancelled++
		}
	}
	restoredStats.Pending = pending
	restoredStats.Completed = completed
	restoredStats.Cancelled = cancelled

	// Commit the replacement only after the whole payload has been decoded,
	// validated and reconciled.
	w.cfg = payload.Config
	w.generation = payload.Generation
	w.revision = payload.Revision
	w.now = payload.Now
	w.sequence = payload.Sequence
	w.timers = newTimers
	w.slots = newSlots
	w.heap = newHeap
	w.tombstones = mergedTombstones
	w.fired = append([]FireRecord(nil), payload.Fired...)
	w.stats = restoredStats
	w.plans = make(map[string]*wheelPlan)
	w.expireAt = 0
	return nil
}

// armSlotLocked adds one timer identifier to its deadline bucket and makes the
// heap observe the bucket when the bucket was created.
func (w *EventTimerWheel) armSlotLocked(deadline uint64, timerID string) {
	bucket := w.slots[deadline]
	if len(bucket) == 0 {
		heap.Push(&w.heap, deadline)
	}
	w.slots[deadline] = insertSortedID(bucket, timerID)
}

// disarmSlotLocked removes one timer identifier from its deadline bucket and
// drops the bucket once it is empty. The heap keeps lazy entries that are
// validated against the slot map when popped.
func (w *EventTimerWheel) disarmSlotLocked(deadline uint64, timerID string) {
	bucket := removeSortedID(w.slots[deadline], timerID)
	if len(bucket) == 0 {
		delete(w.slots, deadline)
		return
	}
	w.slots[deadline] = bucket
}

// appendTombstoneLocked records one invalidation in the ledger.
func (w *EventTimerWheel) appendTombstoneLocked(record TombstoneView) {
	w.tombstones = append(w.tombstones, record)
}

func (w *EventTimerWheel) nextIDLocked(prefix string) string {
	w.idCounter++
	return fmt.Sprintf("%s-%d", prefix, w.idCounter)
}

// collectDueLocked drains the heap prefix at or before now and builds the
// ordered fire intent list for one phase. Deadlines are visited ascending and
// every bucket slice is kept sorted by identifier, so the intent order is
// exactly deadline order then identifier order. Each timer appears at most
// once because intents are captured before any mutation.
func (w *EventTimerWheel) collectDueLocked(phase int, now uint64) ([]uint64, []planIntent) {
	popped := make([]uint64, 0)
	for w.heap.Len() > 0 && w.heap[0] <= now {
		popped = append(popped, heap.Pop(&w.heap).(uint64))
	}

	seenDeadlines := make(map[uint64]struct{}, len(popped))
	dueDeadlines := make([]uint64, 0, len(popped))
	intents := make([]planIntent, 0)
	for _, deadline := range popped {
		if _, exists := w.slots[deadline]; !exists {
			continue // lazy heap entry for a bucket that was already removed
		}
		if _, duplicate := seenDeadlines[deadline]; duplicate {
			continue
		}
		seenDeadlines[deadline] = struct{}{}
		dueDeadlines = append(dueDeadlines, deadline)

		for _, timerID := range w.slots[deadline] {
			timer := w.timers[timerID]
			if timer == nil {
				continue
			}
			view := timer.view
			if view.State != TimerPending || view.Phase != phase || view.Deadline != deadline {
				continue
			}
			intents = append(intents, planIntent{timerID: timerID, deadline: deadline})
		}
	}
	return dueDeadlines, intents
}

// restoreHeapRepresentativesLocked puts one heap entry back for each due
// bucket that still holds timers after planning or committing.
func (w *EventTimerWheel) restoreHeapRepresentativesLocked(dueDeadlines []uint64) {
	for _, deadline := range dueDeadlines {
		if len(w.slots[deadline]) > 0 {
			heap.Push(&w.heap, deadline)
		}
	}
}

// commitIntentsLocked applies a captured plan as one atomic group. Fire
// records are appended in intent order; repeating timers are re-armed at the
// fired deadline plus their interval (never at the current clock), and a timer
// is never present twice in intents so one advance fires it at most once.
func (w *EventTimerWheel) commitIntentsLocked(phase int, now uint64, intents []planIntent, planID string) AdvanceReport {
	fired := 0
	repeated := 0
	committed := make([]planIntent, 0, len(intents))
	rearms := make(map[uint64][]string)
	for _, intent := range intents {
		timer := w.timers[intent.timerID]
		if timer == nil {
			continue
		}
		view := &timer.view
		if view.State != TimerPending || view.Phase != phase || view.Deadline != intent.deadline {
			continue
		}

		w.sequence++
		w.fired = append(w.fired, FireRecord{
			TimerID:  intent.timerID,
			Phase:    phase,
			Deadline: intent.deadline,
			Repeat:   view.Repeat,
			Sequence: w.sequence,
		})
		fired++
		committed = append(committed, intent)

		if view.Repeat > 0 {
			nextDeadline := intent.deadline + uint64(view.Repeat)
			view.Deadline = nextDeadline
			view.State = TimerPending
			repeated++
			rearms[nextDeadline] = append(rearms[nextDeadline], intent.timerID)
		} else {
			view.State = TimerFired
		}
	}

	// Reconcile every bucket that supplied intents in one pass per deadline:
	// filtering the sorted bucket is O(bucket size) and keeps a whole shared
	// slot firing in one advance free of O(k^2) shifts.
	droppedByDeadline := make(map[uint64]map[string]struct{})
	for _, intent := range committed {
		dropped, ok := droppedByDeadline[intent.deadline]
		if !ok {
			dropped = make(map[string]struct{})
			droppedByDeadline[intent.deadline] = dropped
		}
		dropped[intent.timerID] = struct{}{}
	}
	for deadline, dropped := range droppedByDeadline {
		bucket := w.slots[deadline]
		kept := make([]string, 0, len(bucket))
		for _, timerID := range bucket {
			if _, isDropped := dropped[timerID]; isDropped {
				continue
			}
			kept = append(kept, timerID)
		}
		if len(kept) == 0 {
			delete(w.slots, deadline)
		} else {
			w.slots[deadline] = kept
		}
	}

	// Re-arm repeating timers into their new buckets and merge identifiers in
	// sorted order so later deadline-ordered scans stay deterministic.
	for nextDeadline, timerIDs := range rearms {
		sort.Strings(timerIDs)
		existing := w.slots[nextDeadline]
		if len(existing) == 0 {
			w.slots[nextDeadline] = append(make([]string, 0, len(timerIDs)), timerIDs...)
			heap.Push(&w.heap, nextDeadline)
			continue
		}
		w.slots[nextDeadline] = mergeSortedStrings(existing, timerIDs)
	}

	if now > w.now || fired > 0 {
		w.revision++
	}
	w.now = now
	w.stats.Fires += int64(fired)
	return AdvanceReport{
		PlanID:     planID,
		Phase:      phase,
		Now:        now,
		Fired:      fired,
		Repeated:   repeated,
		Generation: w.generation,
		Revision:   w.revision,
	}
}

// insertSortedID inserts an identifier into a bucket kept in ascending order.
// Buckets are normally tiny (one deadline per sparse timer); the shift is O(k)
// only inside one shared bucket.
func insertSortedID(ids []string, timerID string) []string {
	index := sort.SearchStrings(ids, timerID)
	ids = append(ids, "")
	copy(ids[index+1:], ids[index:])
	ids[index] = timerID
	return ids
}

// mergeSortedStrings merges two ascending identifier lists into one ascending
// list.
func mergeSortedStrings(left, right []string) []string {
	merged := make([]string, 0, len(left)+len(right))
	i, j := 0, 0
	for i < len(left) && j < len(right) {
		if left[i] <= right[j] {
			merged = append(merged, left[i])
			i++
		} else {
			merged = append(merged, right[j])
			j++
		}
	}
	merged = append(merged, left[i:]...)
	merged = append(merged, right[j:]...)
	return merged
}

// removeSortedID removes one identifier from an ascending bucket.
func removeSortedID(ids []string, timerID string) []string {
	index := sort.SearchStrings(ids, timerID)
	if index < len(ids) && ids[index] == timerID {
		ids = append(ids[:index], ids[index+1:]...)
	}
	return ids
}

// postSnapshotTombstones returns the live ledger records that were not part of
// the snapshot ledger. Exact record matching with a multiset keeps chained and
// duplicated invalidations unambiguous.
func postSnapshotTombstones(snapshotRecords, liveRecords []TombstoneView) []TombstoneView {
	remaining := make(map[TombstoneView]int, len(snapshotRecords))
	for _, record := range snapshotRecords {
		remaining[record]++
	}
	delta := make([]TombstoneView, 0)
	for _, record := range liveRecords {
		if count := remaining[record]; count > 0 {
			remaining[record] = count - 1
			continue
		}
		delta = append(delta, record)
	}
	return delta
}

// decodeSnapshot verifies the framing, checksum and structural validity of a
// payload. Any problem is reported as an error and mapped to ErrBadSnapshot by
// the caller.
func decodeSnapshot(data []byte) (*snapshotPayload, error) {
	if len(data) == 0 {
		return nil, errors.New("empty snapshot")
	}
	parts := bytes.Split(data, []byte{'\n'})
	if len(parts) != 4 || len(parts[3]) != 0 {
		return nil, errors.New("snapshot framing is truncated or malformed")
	}
	if string(parts[0]) != snapshotMagicLine {
		return nil, errors.New("snapshot magic mismatch")
	}
	body := parts[1]
	checksumText := string(parts[2])
	if len(checksumText) != 8 {
		return nil, errors.New("snapshot checksum missing")
	}
	expectedChecksum := fmt.Sprintf("%08x", crc32.ChecksumIEEE(body))
	if checksumText != expectedChecksum {
		return nil, errors.New("snapshot checksum mismatch")
	}

	var payload snapshotPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.Magic != snapshotPayloadMagic || payload.Version != 1 {
		return nil, errors.New("snapshot version mismatch")
	}
	if err := validateSnapshotPayload(&payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

func validateSnapshotPayload(payload *snapshotPayload) error {
	cfg := payload.Config
	if cfg.MaxTimers <= 0 || cfg.MaxPhases <= 0 || cfg.ExpireBudget <= 0 {
		return errors.New("snapshot bounds are invalid")
	}
	seenTimers := make(map[string]struct{}, len(payload.Timers))
	for _, timer := range payload.Timers {
		if timer.TimerID == "" {
			return errors.New("snapshot contains an empty timer id")
		}
		if _, duplicate := seenTimers[timer.TimerID]; duplicate {
			return errors.New("snapshot contains a duplicate timer")
		}
		seenTimers[timer.TimerID] = struct{}{}
		if timer.Phase < 1 || timer.Repeat < 0 {
			return errors.New("snapshot timer phase or repeat is invalid")
		}
		switch timer.State {
		case TimerPending, TimerCancelled, TimerFired:
		default:
			return errors.New("snapshot timer state is invalid")
		}
	}
	for _, record := range payload.Tombstones {
		if record.TimerID == "" {
			return errors.New("snapshot tombstone has no timer id")
		}
		switch record.Kind {
		case TombstoneCancel, TombstoneReschedule:
		default:
			return errors.New("snapshot tombstone kind is invalid")
		}
	}
	for _, record := range payload.Fired {
		if record.TimerID == "" || record.Phase < 1 {
			return errors.New("snapshot fired record is invalid")
		}
	}
	return nil
}
