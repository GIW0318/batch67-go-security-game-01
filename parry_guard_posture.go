package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the parry guard board.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrCombatantUnknown = errors.New("combatant is not tracked")
	ErrCombatantExists  = errors.New("combatant is already tracked")
	ErrCombatantLimit   = errors.New("combatant capacity reached")
	ErrGuardBroken      = errors.New("guard is broken")
	ErrGuardStanding    = errors.New("guard is not broken")
	ErrAlreadyBroken    = errors.New("guard is already broken")
	ErrWindowClosed     = errors.New("parry window is closed")
	ErrPostureLow       = errors.New("posture is too low for another parry")
	ErrParryExists      = errors.New("attack is already parried in this window")
	ErrTicketUnknown    = errors.New("parry ticket is not pending")
	ErrTicketStale      = errors.New("parry ticket belongs to an older guard generation")
	ErrBadSnapshot      = errors.New("malformed snapshot")
	ErrInvariant        = errors.New("board invariant violated")
)

// GuardConfig bounds one parry guard board. ParryCost is the posture spent by
// the first parry of a window and CostStep is added for every further parry of
// the same window, so consecutive parries cost more and more. ParryWindow is
// the number of parries one window admits. RegenAmount is the posture restored
// per recovery tick and RecoverTicks is the number of ticks a broken guard
// needs before the window reopens. MaxLog is the number of parry entries kept
// per combatant and SweepBudget is the number of broken guards one sweep pass
// may advance.
type GuardConfig struct {
	MaxCombatants int
	MaxPosture    int
	ParryCost     int
	CostStep      int
	ParryWindow   int
	RegenAmount   int
	RecoverTicks  int
	MaxLog        int
	SweepBudget   int
}

// validConfig reports whether every bound is usable. All bounds are positive;
// a zero or negative bound is an invalid configuration.
func validConfig(cfg GuardConfig) bool {
	return cfg.MaxCombatants > 0 &&
		cfg.MaxPosture > 0 &&
		cfg.ParryCost > 0 &&
		cfg.CostStep > 0 &&
		cfg.ParryWindow > 0 &&
		cfg.RegenAmount > 0 &&
		cfg.RecoverTicks > 0 &&
		cfg.MaxLog > 0 &&
		cfg.SweepBudget > 0
}

// GuardView reports the visible guard picture of one combatant.
type GuardView struct {
	CombatantID string
	Posture     int
	MaxPosture  int
	Broken      bool
	Streak      int
	WindowLeft  int
	NextCost    int
	Parries     int
	Revision    uint64
}

// ParryTicket is the reservation returned by the first half of a parry and
// consumed by the second half. GuardGeneration records the guard generation
// the reservation was taken against.
type ParryTicket struct {
	TicketID        string
	CombatantID     string
	AttackID        string
	Cost            int
	GuardGeneration uint64
}

// ParryReceipt is the outcome of one accepted parry.
type ParryReceipt struct {
	TicketID    string
	CombatantID string
	AttackID    string
	Cost        int
	Posture     int
	Streak      int
	Broken      bool
	Generation  uint64
	Revision    uint64
}

// ParryEntry is one accepted parry kept in the combatant log.
type ParryEntry struct {
	CombatantID string
	AttackID    string
	Sequence    uint64
	Cost        int
	Posture     int
	Generation  uint64
}

// GuardSweepReport is the outcome of one bounded recovery sweep.
type GuardSweepReport struct {
	Examined   int // broken guards advanced by one tick
	Recovered  int // guards that left the broken state
	Remaining  int // guards still broken after the pass
	BudgetLeft int // guards the pass was allowed to advance but did not
	Generation uint64
}

// GuardStats counts the activity of one parry guard board.
type GuardStats struct {
	Combatants   int
	Ready        int
	Broken       int
	Parries      int64
	Breaks       int64
	Recoveries   int64
	PostureSpent int64
	Truncated    int64 // parry entries dropped by the per-combatant log budget
	Rejected     int64
	Generation   uint64
	Revision     uint64
}

// parryRing is the bounded per-combatant parry log. It keeps at most budget
// newest entries in ascending sequence order and every add is O(1); no
// judgment path scans the retained entries.
type parryRing struct {
	entries []ParryEntry
	head    int
	count   int
}

func newParryRing(budget int) *parryRing {
	if budget < 1 {
		budget = 1
	}
	return &parryRing{entries: make([]ParryEntry, budget)}
}

// ordered returns the retained entries in ascending sequence order.
func (r *parryRing) ordered() []ParryEntry {
	out := make([]ParryEntry, 0, r.count)
	for i := 0; i < r.count; i++ {
		out = append(out, r.entries[(r.head+i)%len(r.entries)])
	}
	return out
}

// resize adapts the ring to a new log budget while preserving the newest
// entries. It returns how many oldest entries the shrink discarded.
func (r *parryRing) resize(budget int) int {
	old := r.ordered()
	dropped := 0
	keep := old
	if len(keep) > budget {
		dropped = len(keep) - budget
		keep = keep[dropped:]
	}
	r.entries = make([]ParryEntry, budget)
	r.head = 0
	r.count = len(keep)
	copy(r.entries, keep)
	return dropped
}

// add appends one entry and keeps at most budget newest entries. It returns
// the number of entries dropped by this append (ring overwrite or budget
// shrink).
func (r *parryRing) add(entry ParryEntry, budget int) int {
	if budget < 1 {
		budget = 1
	}
	evicted := 0
	if len(r.entries) != budget {
		evicted += r.resize(budget)
	}
	if r.count == budget {
		r.entries[r.head] = entry
		r.head = (r.head + 1) % budget
		return evicted + 1
	}
	r.entries[(r.head+r.count)%budget] = entry
	r.count++
	return evicted
}

// guardState is one tracked combatant plus its per-window parry state.
type guardState struct {
	id          string
	posture     int
	maxPosture  int
	broken      bool
	streak      int
	window      int
	windowCap   int
	guardGen    uint64
	recoverTick int
	seen        map[string]struct{}
	log         *parryRing
	seq         uint64
	parries     int
}

// parryTicket is one reservation taken by BeginParry.
type parryTicket struct {
	ticketID  string
	combatant string
	attack    string
	cost      int
	guardGen  uint64
}

// snapshotGuard is the opaque-payload projection of one combatant.
type snapshotGuard struct {
	ID          string       `json:"id"`
	Posture     int          `json:"posture"`
	MaxPosture  int          `json:"max_posture"`
	Broken      bool         `json:"broken"`
	Streak      int          `json:"streak"`
	Window      int          `json:"window"`
	WindowCap   int          `json:"window_cap"`
	GuardGen    uint64       `json:"guard_gen"`
	RecoverTick int          `json:"recover_tick"`
	Seq         uint64       `json:"seq"`
	Parries     int          `json:"parries"`
	Seen        []string     `json:"seen"`
	Log         []ParryEntry `json:"log"`
}

// snapshotDocument is the versioned, self-describing board payload.
type snapshotDocument struct {
	Magic      string          `json:"magic"`
	Version    int             `json:"version"`
	Config     GuardConfig     `json:"config"`
	Generation uint64          `json:"generation"`
	Revision   uint64          `json:"revision"`
	Seq        uint64          `json:"seq"`
	Cursor     int             `json:"cursor"`
	Order      []string        `json:"order"`
	Ready      []string        `json:"ready"`
	Broken     []string        `json:"broken"`
	Stats      GuardStats      `json:"stats"`
	Guards     []snapshotGuard `json:"guards"`
}

const (
	snapshotMagic   = "GSB-PARRY-GUARD-POSTURE"
	snapshotVersion = 1
)

// ParryGuardBoard arbitrates guard posture, the two-phase parry reservation,
// the per-combatant parry log, the consecutive parry curve and the ready /
// broken indexes shared by the parry and recovery paths.
type ParryGuardBoard struct {
	cfg GuardConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	combatants map[string]*guardState
	ready      map[string]struct{}
	broken     map[string]struct{}
	tickets    map[string]*parryTicket
	seq        uint64
	cursor     int
	order      []string
	stats      GuardStats
}

// NewParryGuardBoard builds a usable, empty board with the given bounds. The
// board starts at generation 1 and revision 0.
func NewParryGuardBoard(cfg GuardConfig) *ParryGuardBoard {
	return &ParryGuardBoard{
		cfg:        cfg,
		generation: 1,
		combatants: make(map[string]*guardState),
		ready:      make(map[string]struct{}),
		broken:     make(map[string]struct{}),
		tickets:    make(map[string]*parryTicket),
		stats:      GuardStats{Generation: 1},
	}
}

// Config returns the bounds the board was built with.
func (b *ParryGuardBoard) Config() GuardConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds without touching combatants, posture, logs or
// pending tickets. Every bound must be positive and a successful configuration
// advances the generation. A bound may be narrowed below the current
// population; existing combatants are preserved and later registrations are
// rejected until the population fits again.
func (b *ParryGuardBoard) Configure(cfg GuardConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validConfig(cfg) {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	b.cfg = cfg
	b.generation++
	b.stats.Generation = b.generation
	return nil
}

// Generation reports the current index generation of the board.
func (b *ParryGuardBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current revision of the board. Only accepted changes to
// posture, windows, logs and indexes advance the revision.
func (b *ParryGuardBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the board.
func (b *ParryGuardBoard) Stats() GuardStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// rejectLocked counts one rejected attempt. The caller must hold b.mu.
func (b *ParryGuardBoard) rejectLocked(err error) error {
	b.stats.Rejected++
	return err
}

// syncIndexStatsLocked copies the index sizes and counters into Stats. The
// caller must hold b.mu.
func (b *ParryGuardBoard) syncIndexStatsLocked() {
	b.stats.Combatants = len(b.combatants)
	b.stats.Ready = len(b.ready)
	b.stats.Broken = len(b.broken)
	b.stats.Generation = b.generation
	b.stats.Revision = b.revision
}

// viewLocked builds the visible picture of one combatant. The caller must hold
// b.mu.
func (b *ParryGuardBoard) viewLocked(st *guardState) GuardView {
	return GuardView{
		CombatantID: st.id,
		Posture:     st.posture,
		MaxPosture:  st.maxPosture,
		Broken:      st.broken,
		Streak:      st.streak,
		WindowLeft:  st.window,
		NextCost:    b.cfg.ParryCost + b.cfg.CostStep*st.streak,
		Parries:     st.parries,
		Revision:    b.revision,
	}
}

// applyBreakLocked zeroes the posture and moves the guard into recovery: the
// window and streak are cleared, the guard generation advances so every
// pending reservation becomes stale, the per-window attack set is dropped and
// the ready / broken indexes are updated together with the break counter. The
// caller must hold b.mu.
func (b *ParryGuardBoard) applyBreakLocked(st *guardState) {
	st.posture = 0
	st.broken = true
	st.window = 0
	st.windowCap = 0
	st.streak = 0
	st.recoverTick = 0
	st.guardGen++
	st.seen = make(map[string]struct{})
	delete(b.ready, st.id)
	b.broken[st.id] = struct{}{}
	b.stats.Breaks++
}

// advanceRecoveryTickLocked applies exactly one recovery tick to a broken
// guard. It returns true when the guard just finished recovery and reopened
// its window. The caller must hold b.mu.
func (b *ParryGuardBoard) advanceRecoveryTickLocked(st *guardState) bool {
	st.recoverTick++
	st.posture += b.cfg.RegenAmount
	if st.posture > b.cfg.MaxPosture {
		st.posture = b.cfg.MaxPosture
	}
	st.maxPosture = b.cfg.MaxPosture
	if st.recoverTick < b.cfg.RecoverTicks {
		return false
	}
	st.broken = false
	st.recoverTick = 0
	st.window = b.cfg.ParryWindow
	st.windowCap = b.cfg.ParryWindow
	st.streak = 0
	st.seen = make(map[string]struct{})
	delete(b.broken, st.id)
	b.ready[st.id] = struct{}{}
	b.stats.Recoveries++
	return true
}

// Raise registers one combatant or raises an already tracked combatant to at
// least the given posture, capped at the posture ceiling. The identifier must
// not be empty, the posture must be positive and a new combatant must fit
// MaxCombatants. A raise refills the parry window, clears the consecutive
// streak and starts a new guard generation, so reservations taken before the
// raise no longer settle. A broken combatant must recover first. An accepted
// raise advances the revision.
func (b *ParryGuardBoard) Raise(combatantID string, posture int) (GuardView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if combatantID == "" || posture <= 0 {
		return GuardView{}, b.rejectLocked(ErrInvalidArgument)
	}
	st, exists := b.combatants[combatantID]
	if !exists {
		if len(b.combatants) >= b.cfg.MaxCombatants {
			return GuardView{}, b.rejectLocked(ErrCombatantLimit)
		}
		st = &guardState{
			id:         combatantID,
			maxPosture: b.cfg.MaxPosture,
			seen:       make(map[string]struct{}),
		}
		b.combatants[combatantID] = st
		b.order = append(b.order, combatantID)
	} else if st.broken {
		return GuardView{}, b.rejectLocked(ErrGuardBroken)
	}

	target := posture
	if target > b.cfg.MaxPosture {
		target = b.cfg.MaxPosture
	}
	if target > st.posture {
		st.posture = target
	}
	if st.posture > b.cfg.MaxPosture {
		st.posture = b.cfg.MaxPosture
	}
	st.maxPosture = b.cfg.MaxPosture

	st.window = b.cfg.ParryWindow
	st.windowCap = b.cfg.ParryWindow
	st.streak = 0
	st.guardGen++
	st.seen = make(map[string]struct{})
	delete(b.broken, combatantID)
	b.ready[combatantID] = struct{}{}

	b.revision++
	b.syncIndexStatsLocked()
	return b.viewLocked(st), nil
}

// Guard reports one tracked combatant.
func (b *ParryGuardBoard) Guard(combatantID string) (GuardView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.combatants[combatantID]
	if !ok {
		return GuardView{}, false
	}
	return b.viewLocked(st), true
}

// Guards reports every tracked combatant in ascending identifier order.
func (b *ParryGuardBoard) Guards() []GuardView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.order))
	for _, id := range b.order {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]GuardView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.viewLocked(b.combatants[id]))
	}
	return views
}

// Posture reports the current posture of one combatant.
func (b *ParryGuardBoard) Posture(combatantID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.combatants[combatantID]
	if !ok {
		return 0, false
	}
	return st.posture, true
}

// WindowLeft reports how many parries the current window of one combatant
// still admits.
func (b *ParryGuardBoard) WindowLeft(combatantID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.combatants[combatantID]
	if !ok {
		return 0, false
	}
	return st.window, true
}

// Streak reports how many parries one combatant has already landed in the
// current window.
func (b *ParryGuardBoard) Streak(combatantID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.combatants[combatantID]
	if !ok {
		return 0, false
	}
	return st.streak, true
}

// BeginParry reserves one parry against the current guard generation and
// returns its ticket without touching the posture account. The combatant must
// exist, its guard must be standing, the window must still admit a parry, the
// attack must not already be parried in this window and the posture must
// cover the next consecutive cost. The reserved cost is the first cost of the
// window plus one step per parry already landed in it.
func (b *ParryGuardBoard) BeginParry(combatantID, attackID string) (ParryTicket, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if combatantID == "" || attackID == "" {
		return ParryTicket{}, b.rejectLocked(ErrInvalidArgument)
	}
	st, ok := b.combatants[combatantID]
	if !ok {
		return ParryTicket{}, b.rejectLocked(ErrCombatantUnknown)
	}
	if st.broken {
		return ParryTicket{}, b.rejectLocked(ErrGuardBroken)
	}
	if st.window <= 0 || st.streak >= b.cfg.ParryWindow {
		return ParryTicket{}, b.rejectLocked(ErrWindowClosed)
	}
	if _, duplicated := st.seen[attackID]; duplicated {
		return ParryTicket{}, b.rejectLocked(ErrParryExists)
	}
	cost := b.cfg.ParryCost + b.cfg.CostStep*st.streak
	if st.posture < cost {
		return ParryTicket{}, b.rejectLocked(ErrPostureLow)
	}

	b.seq++
	ticketID := fmt.Sprintf("ticket-%d", b.seq)
	ticket := &parryTicket{
		ticketID:  ticketID,
		combatant: combatantID,
		attack:    attackID,
		cost:      cost,
		guardGen:  st.guardGen,
	}
	b.tickets[ticketID] = ticket
	// Claim the attack for the current window immediately so a second
	// registration of the same attack is rejected even before commit.
	st.seen[attackID] = struct{}{}

	return ParryTicket{
		TicketID:        ticketID,
		CombatantID:     combatantID,
		AttackID:        attackID,
		Cost:            cost,
		GuardGeneration: st.guardGen,
	}, nil
}

// CommitParry settles the reservation behind one ticket. The ticket must still
// be pending and must belong to the current guard generation, the guard must
// still be standing and the window must still admit a parry; otherwise the
// commit is rejected and the posture account, the log, the streak and the
// window are left untouched. An accepted commit spends the reserved posture,
// records one log entry and extends the consecutive streak; a commit that
// leaves no posture breaks the guard.
func (b *ParryGuardBoard) CommitParry(ticketID string) (ParryReceipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if ticketID == "" {
		return ParryReceipt{}, b.rejectLocked(ErrTicketUnknown)
	}
	ticket, ok := b.tickets[ticketID]
	if !ok {
		return ParryReceipt{}, b.rejectLocked(ErrTicketUnknown)
	}
	st := b.combatants[ticket.combatant]
	if st == nil {
		delete(b.tickets, ticketID)
		return ParryReceipt{}, b.rejectLocked(ErrTicketUnknown)
	}

	// Generation fence: a Raise or Break between registration and commit
	// invalidates the reservation. This check plus the ledger mutation run in
	// the same critical section, so check-and-commit is atomic.
	if ticket.guardGen != st.guardGen {
		return ParryReceipt{}, b.rejectLocked(ErrTicketStale)
	}
	if st.broken {
		return ParryReceipt{}, b.rejectLocked(ErrGuardBroken)
	}
	if st.window <= 0 || st.streak >= b.cfg.ParryWindow {
		return ParryReceipt{}, b.rejectLocked(ErrWindowClosed)
	}
	if st.posture < ticket.cost {
		return ParryReceipt{}, b.rejectLocked(ErrPostureLow)
	}

	settledGeneration := ticket.guardGen

	// ---- single atomic commit point: every check above passed ----
	st.posture -= ticket.cost
	st.streak++
	st.window--
	st.parries++
	st.seq++
	landedStreak := st.streak

	entry := ParryEntry{
		CombatantID: st.id,
		AttackID:    ticket.attack,
		Sequence:    st.seq,
		Cost:        ticket.cost,
		Posture:     st.posture,
		Generation:  settledGeneration,
	}
	if st.log == nil {
		st.log = newParryRing(b.cfg.MaxLog)
	}
	b.stats.Truncated += int64(st.log.add(entry, b.cfg.MaxLog))
	b.stats.Parries++
	b.stats.PostureSpent += int64(ticket.cost)
	delete(b.tickets, ticketID)
	// The attack stays in st.seen: it is a landed parry of this window.

	broke := false
	if st.posture <= 0 {
		// A parry that drains the last posture breaks the guard through the
		// same shared transition as BreakGuard.
		b.applyBreakLocked(st)
		broke = true
	} else if st.window <= 0 {
		// The window quota is fully used; the combatant leaves the ready
		// index until a Raise or a completed recovery reopens it.
		delete(b.ready, st.id)
	}

	b.revision++
	b.syncIndexStatsLocked()

	return ParryReceipt{
		TicketID:    ticketID,
		CombatantID: st.id,
		AttackID:    ticket.attack,
		Cost:        ticket.cost,
		Posture:     st.posture,
		Streak:      landedStreak,
		Broken:      broke,
		Generation:  settledGeneration,
		Revision:    b.revision,
	}, nil
}

// AbortParry drops one pending reservation without touching the posture
// account. The attack claim made at registration is released only while the
// ticket belongs to the current guard generation; aborting a stale ticket
// removes the reservation but does not clear an attack claim reused by a
// later window. A ticket that is not pending reports an unknown ticket.
func (b *ParryGuardBoard) AbortParry(ticketID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if ticketID == "" {
		return b.rejectLocked(ErrTicketUnknown)
	}
	ticket, ok := b.tickets[ticketID]
	if !ok {
		return b.rejectLocked(ErrTicketUnknown)
	}
	delete(b.tickets, ticketID)
	if st := b.combatants[ticket.combatant]; st != nil && ticket.guardGen == st.guardGen {
		delete(st.seen, ticket.attack)
	}
	return nil
}

// BreakGuard breaks one standing guard: posture is zeroed, the window closes,
// the consecutive streak is cleared and the combatant enters recovery. The
// guard generation advances, so every reservation taken before the break is
// stale. Breaking an already broken guard is rejected. An accepted break
// advances the revision.
func (b *ParryGuardBoard) BreakGuard(combatantID string) (GuardView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if combatantID == "" {
		return GuardView{}, b.rejectLocked(ErrInvalidArgument)
	}
	st, ok := b.combatants[combatantID]
	if !ok {
		return GuardView{}, b.rejectLocked(ErrCombatantUnknown)
	}
	if st.broken {
		return GuardView{}, b.rejectLocked(ErrAlreadyBroken)
	}

	b.applyBreakLocked(st)
	b.revision++
	b.syncIndexStatsLocked()
	return b.viewLocked(st), nil
}

// Recover advances the recovery of one broken guard by a number of ticks. The
// tick count must be positive and the guard must be broken. Every tick
// restores RegenAmount posture up to the ceiling; once RecoverTicks ticks have
// been spent the guard is standing again and its window reopens. An accepted
// recovery advances the revision.
func (b *ParryGuardBoard) Recover(combatantID string, ticks int) (GuardView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if combatantID == "" || ticks <= 0 {
		return GuardView{}, b.rejectLocked(ErrInvalidArgument)
	}
	st, ok := b.combatants[combatantID]
	if !ok {
		return GuardView{}, b.rejectLocked(ErrCombatantUnknown)
	}
	if !st.broken {
		return GuardView{}, b.rejectLocked(ErrGuardStanding)
	}

	for tick := 0; tick < ticks; tick++ {
		if b.advanceRecoveryTickLocked(st) {
			break
		}
	}
	b.revision++
	b.syncIndexStatsLocked()
	return b.viewLocked(st), nil
}

// Sweep advances at most SweepBudget broken guards by one recovery tick,
// oldest first. The pass continues where the previous pass stopped and wraps
// around at the end of the combatant table. A pass that changes a guard
// advances the generation once.
func (b *ParryGuardBoard) Sweep() (GuardSweepReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	report := GuardSweepReport{
		Generation: b.generation,
		BudgetLeft: b.cfg.SweepBudget,
	}
	n := len(b.order)
	if n == 0 {
		b.cursor = 0
		return report, nil
	}
	budget := b.cfg.SweepBudget
	if budget <= 0 {
		report.BudgetLeft = 0
		return report, nil
	}

	start := b.cursor
	if start < 0 || start >= n {
		start = 0
	}
	slots := budget
	if remaining := n - start; slots > remaining {
		slots = remaining
	}

	advanced := 0
	recovered := 0
	for offset := 0; offset < slots; offset++ {
		st := b.combatants[b.order[start+offset]]
		if st == nil || !st.broken {
			continue
		}
		advanced++
		if b.advanceRecoveryTickLocked(st) {
			recovered++
		}
	}

	b.cursor = start + slots
	if b.cursor >= n {
		b.cursor = 0
	}

	report.Examined = advanced
	report.Recovered = recovered
	report.Remaining = len(b.broken)
	report.BudgetLeft = budget - advanced
	if advanced > 0 {
		b.generation++
		report.Generation = b.generation
	}
	b.syncIndexStatsLocked()
	return report, nil
}

// ParryLog reports the parry entries kept for one combatant in ascending
// sequence order. At most MaxLog entries are kept; the oldest entries are
// dropped first.
func (b *ParryGuardBoard) ParryLog(combatantID string) []ParryEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.combatants[combatantID]
	if !ok || st.log == nil {
		return nil
	}
	return st.log.ordered()
}

// Ready reports, in ascending identifier order, every combatant whose guard is
// standing and whose window still admits a parry.
func (b *ParryGuardBoard) Ready() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.ready))
	for id := range b.ready {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// BrokenList reports, in ascending identifier order, every combatant whose
// guard is broken.
func (b *ParryGuardBoard) BrokenList() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.broken))
	for id := range b.broken {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// IsBroken reports whether the guard of one combatant is broken.
func (b *ParryGuardBoard) IsBroken(combatantID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.combatants[combatantID]
	return ok && st.broken
}

// ParryCount reports how many parries one combatant has landed since it was
// registered or last raised.
func (b *ParryGuardBoard) ParryCount(combatantID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.combatants[combatantID]
	if !ok {
		return 0
	}
	return st.parries
}

// Validate checks that every posture, window, streak, log, ready entry,
// broken entry, pending ticket and counter agrees with the tracked combatants.
func (b *ParryGuardBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.stats.Generation != b.generation || b.stats.Revision != b.revision {
		return fmt.Errorf("%w: board counters do not mirror the revision/generation", ErrInvariant)
	}
	if b.stats.Combatants != len(b.combatants) ||
		b.stats.Ready != len(b.ready) ||
		b.stats.Broken != len(b.broken) {
		return fmt.Errorf("%w: stats index counts disagree with the maps", ErrInvariant)
	}
	if len(b.order) != len(b.combatants) {
		return fmt.Errorf("%w: registration order length disagrees with combatants", ErrInvariant)
	}

	orderSeen := make(map[string]struct{}, len(b.order))
	var parryTotal int64
	for _, id := range b.order {
		if id == "" {
			return fmt.Errorf("%w: empty combatant id in order", ErrInvariant)
		}
		if _, dup := orderSeen[id]; dup {
			return fmt.Errorf("%w: duplicate combatant %q in order", ErrInvariant, id)
		}
		orderSeen[id] = struct{}{}
		st := b.combatants[id]
		if st == nil {
			return fmt.Errorf("%w: order references untracked combatant %q", ErrInvariant, id)
		}
		if st.id != id {
			return fmt.Errorf("%w: state id mismatch for %q", ErrInvariant, id)
		}
		if st.posture < 0 || st.posture > st.maxPosture {
			return fmt.Errorf("%w: posture %d out of range for %q", ErrInvariant, st.posture, id)
		}
		parryTotal += int64(st.parries)

		_, inReady := b.ready[id]
		_, inBroken := b.broken[id]
		if st.broken {
			if !inBroken || inReady {
				return fmt.Errorf("%w: broken combatant %q has wrong indexes", ErrInvariant, id)
			}
			if st.window != 0 || st.streak != 0 || st.recoverTick < 0 {
				return fmt.Errorf("%w: broken combatant %q keeps window/streak state", ErrInvariant, id)
			}
		} else {
			if inBroken {
				return fmt.Errorf("%w: standing combatant %q is in the broken index", ErrInvariant, id)
			}
			wantReady := st.window > 0
			if inReady != wantReady {
				return fmt.Errorf("%w: ready index for %q does not match window %d", ErrInvariant, id, st.window)
			}
			if st.window < 0 || st.window > st.windowCap || st.streak < 0 {
				return fmt.Errorf("%w: window/streak out of range for %q", ErrInvariant, id)
			}
			if st.window+st.streak != st.windowCap {
				return fmt.Errorf("%w: window %d + streak %d != cap %d for %q",
					ErrInvariant, st.window, st.streak, st.windowCap, id)
			}
		}

		if st.log != nil {
			entries := st.log.ordered()
			var previous uint64
			for index, entry := range entries {
				if entry.Sequence <= previous {
					return fmt.Errorf("%w: log for %q is not ascending at %d", ErrInvariant, id, index)
				}
				previous = entry.Sequence
				if entry.CombatantID != id {
					return fmt.Errorf("%w: log entry combatant mismatch for %q", ErrInvariant, id)
				}
			}
			if len(entries) != st.log.count || st.log.count > len(st.log.entries) {
				return fmt.Errorf("%w: ring count mismatch for %q", ErrInvariant, id)
			}
			if len(entries) > 0 && entries[len(entries)-1].Sequence != st.seq {
				return fmt.Errorf("%w: newest log sequence %d != sequence counter %d for %q",
					ErrInvariant, entries[len(entries)-1].Sequence, st.seq, id)
			}
		}
	}
	if parryTotal != b.stats.Parries {
		return fmt.Errorf("%w: per-combatant parry total %d != stats %d", ErrInvariant, parryTotal, b.stats.Parries)
	}
	for id := range b.ready {
		st := b.combatants[id]
		if st == nil || st.broken || st.window <= 0 {
			return fmt.Errorf("%w: ready index contains invalid combatant %q", ErrInvariant, id)
		}
	}
	for id := range b.broken {
		st := b.combatants[id]
		if st == nil || !st.broken {
			return fmt.Errorf("%w: broken index contains invalid combatant %q", ErrInvariant, id)
		}
	}
	for ticketID, ticket := range b.tickets {
		if ticket.ticketID != ticketID {
			return fmt.Errorf("%w: ticket map key/id mismatch", ErrInvariant)
		}
		st := b.combatants[ticket.combatant]
		if st == nil {
			return fmt.Errorf("%w: pending ticket %s references unknown combatant", ErrInvariant, ticketID)
		}
		if ticket.guardGen == st.guardGen {
			if _, claimed := st.seen[ticket.attack]; !claimed {
				return fmt.Errorf("%w: current ticket %s attack is not claimed", ErrInvariant, ticketID)
			}
			if st.broken {
				return fmt.Errorf("%w: current ticket %s belongs to a broken guard", ErrInvariant, ticketID)
			}
		}
		// Tickets from an older guard generation are expected after a break
		// or raise: they stay pending until Commit reports ErrTicketStale or
		// Abort drops them.
	}
	return nil
}

// buildSnapshotLocked projects the whole board into the versioned document.
// The caller must hold b.mu.
func (b *ParryGuardBoard) buildSnapshotLocked() snapshotDocument {
	doc := snapshotDocument{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     b.cfg,
		Generation: b.generation,
		Revision:   b.revision,
		Seq:        b.seq,
		Cursor:     b.cursor,
		Order:      append([]string(nil), b.order...),
		Stats:      b.stats,
		Guards:     make([]snapshotGuard, 0, len(b.order)),
	}
	doc.Ready = sortedKeyList(b.ready)
	doc.Broken = sortedKeyList(b.broken)
	for _, id := range b.order {
		st := b.combatants[id]
		guard := snapshotGuard{
			ID:          st.id,
			Posture:     st.posture,
			MaxPosture:  st.maxPosture,
			Broken:      st.broken,
			Streak:      st.streak,
			Window:      st.window,
			WindowCap:   st.windowCap,
			GuardGen:    st.guardGen,
			RecoverTick: st.recoverTick,
			Seq:         st.seq,
			Parries:     st.parries,
			Seen:        make([]string, 0, len(st.seen)),
		}
		for attack := range st.seen {
			guard.Seen = append(guard.Seen, attack)
		}
		sort.Strings(guard.Seen)
		if st.log != nil {
			guard.Log = st.log.ordered()
		}
		doc.Guards = append(doc.Guards, guard)
	}
	return doc
}

// Snapshot exports the board as opaque bytes. The payload carries the bounds,
// the tracked combatants, their posture, windows, streaks, logs and guard
// generations, the ready and broken indexes and the counters.
func (b *ParryGuardBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	doc := b.buildSnapshotLocked()
	b.mu.Unlock()

	data, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: encode snapshot: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// validateSnapshotDocument checks a decoded payload before it is allowed to
// replace the live board. It returns an ErrBadSnapshot-wrapped error for any
// structural inconsistency.
func validateSnapshotDocument(doc *snapshotDocument) error {
	if doc.Magic != snapshotMagic || doc.Version != snapshotVersion {
		return fmt.Errorf("%w: unknown snapshot format", ErrBadSnapshot)
	}
	if !validConfig(doc.Config) {
		return fmt.Errorf("%w: snapshot bounds are invalid", ErrBadSnapshot)
	}
	if doc.Generation == 0 {
		return fmt.Errorf("%w: snapshot generation is zero", ErrBadSnapshot)
	}
	if doc.Stats.Generation != doc.Generation || doc.Stats.Revision != doc.Revision {
		return fmt.Errorf("%w: snapshot counters disagree", ErrBadSnapshot)
	}
	if len(doc.Order) != len(doc.Guards) {
		return fmt.Errorf("%w: snapshot order/guard length mismatch", ErrBadSnapshot)
	}
	seenIDs := make(map[string]struct{}, len(doc.Guards))
	readySet := make(map[string]struct{}, len(doc.Ready))
	brokenSet := make(map[string]struct{}, len(doc.Broken))
	for _, id := range doc.Ready {
		if id == "" {
			return fmt.Errorf("%w: empty ready id", ErrBadSnapshot)
		}
		readySet[id] = struct{}{}
	}
	for _, id := range doc.Broken {
		if id == "" {
			return fmt.Errorf("%w: empty broken id", ErrBadSnapshot)
		}
		if _, overlap := readySet[id]; overlap {
			return fmt.Errorf("%w: %q in both indexes", ErrBadSnapshot, id)
		}
		brokenSet[id] = struct{}{}
	}
	for index, guard := range doc.Guards {
		if guard.ID == "" || doc.Order[index] != guard.ID {
			return fmt.Errorf("%w: guard/order mismatch at %d", ErrBadSnapshot, index)
		}
		if _, dup := seenIDs[guard.ID]; dup {
			return fmt.Errorf("%w: duplicate guard %q", ErrBadSnapshot, guard.ID)
		}
		seenIDs[guard.ID] = struct{}{}
		if guard.Posture < 0 || guard.Posture > guard.MaxPosture {
			return fmt.Errorf("%w: guard %q posture out of range", ErrBadSnapshot, guard.ID)
		}
		if len(guard.Log) > doc.Config.MaxLog {
			return fmt.Errorf("%w: guard %q log exceeds budget", ErrBadSnapshot, guard.ID)
		}
		var previous uint64
		for _, entry := range guard.Log {
			if entry.Sequence <= previous {
				return fmt.Errorf("%w: guard %q log order broken", ErrBadSnapshot, guard.ID)
			}
			previous = entry.Sequence
			if entry.CombatantID != guard.ID {
				return fmt.Errorf("%w: guard %q log ownership mismatch", ErrBadSnapshot, guard.ID)
			}
		}
		if guard.Broken {
			if _, ok := brokenSet[guard.ID]; !ok {
				return fmt.Errorf("%w: broken guard %q missing from broken index", ErrBadSnapshot, guard.ID)
			}
			if guard.Window != 0 || guard.Streak != 0 {
				return fmt.Errorf("%w: broken guard %q keeps window state", ErrBadSnapshot, guard.ID)
			}
		} else if guard.Window > 0 {
			if _, ok := readySet[guard.ID]; !ok {
				return fmt.Errorf("%w: standing guard %q missing from ready index", ErrBadSnapshot, guard.ID)
			}
			if guard.Window < 0 || guard.Streak < 0 || guard.Window+guard.Streak != guard.WindowCap {
				return fmt.Errorf("%w: guard %q window/streak inconsistent", ErrBadSnapshot, guard.ID)
			}
		} else {
			if _, ok := readySet[guard.ID]; ok {
				return fmt.Errorf("%w: exhausted-window guard %q is in ready index", ErrBadSnapshot, guard.ID)
			}
			if guard.Streak < 0 || guard.Window != 0 || guard.Streak != guard.WindowCap {
				return fmt.Errorf("%w: exhausted-window guard %q window/streak inconsistent", ErrBadSnapshot, guard.ID)
			}
		}
	}
	for _, id := range doc.Ready {
		if _, ok := seenIDs[id]; !ok {
			return fmt.Errorf("%w: ready index references unknown %q", ErrBadSnapshot, id)
		}
	}
	for _, id := range doc.Broken {
		if _, ok := seenIDs[id]; !ok {
			return fmt.Errorf("%w: broken index references unknown %q", ErrBadSnapshot, id)
		}
	}
	return nil
}

// Restore replaces the whole board state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
// Reservations taken before the restore are not part of the board afterwards.
func (b *ParryGuardBoard) Restore(data []byte) error {
	var doc snapshotDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%w: decode snapshot: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshotDocument(&doc); err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.cfg = doc.Config
	b.generation = doc.Generation
	b.revision = doc.Revision
	b.seq = doc.Seq
	b.cursor = doc.Cursor
	b.order = append([]string(nil), doc.Order...)
	b.combatants = make(map[string]*guardState, len(doc.Guards))
	b.ready = make(map[string]struct{}, len(doc.Ready))
	b.broken = make(map[string]struct{}, len(doc.Broken))
	b.tickets = make(map[string]*parryTicket)

	for _, guard := range doc.Guards {
		st := &guardState{
			id:          guard.ID,
			posture:     guard.Posture,
			maxPosture:  guard.MaxPosture,
			broken:      guard.Broken,
			streak:      guard.Streak,
			window:      guard.Window,
			windowCap:   guard.WindowCap,
			guardGen:    guard.GuardGen,
			recoverTick: guard.RecoverTick,
			seq:         guard.Seq,
			parries:     guard.Parries,
			seen:        make(map[string]struct{}, len(guard.Seen)),
			log:         newParryRing(doc.Config.MaxLog),
		}
		for _, attack := range guard.Seen {
			st.seen[attack] = struct{}{}
		}
		st.log.count = len(guard.Log)
		copy(st.log.entries, guard.Log)
		b.combatants[guard.ID] = st
	}
	for _, id := range doc.Ready {
		b.ready[id] = struct{}{}
	}
	for _, id := range doc.Broken {
		b.broken[id] = struct{}{}
	}

	b.stats = doc.Stats
	b.syncIndexStatsLocked()
	return nil
}

// sortedKeyList returns the map keys in ascending order.
func sortedKeyList(index map[string]struct{}) []string {
	keys := make([]string, 0, len(index))
	for key := range index {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
