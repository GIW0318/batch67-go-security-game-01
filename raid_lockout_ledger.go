package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// errNotImplemented is retained for compatibility with the original stub. All
// public operations below are implemented.
var errNotImplemented = errors.New("not implemented")

// Errors reported while reserving, locking and indexing raid lockouts.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrLockoutExists   = errors.New("lockout already exists")
	ErrLockoutMissing  = errors.New("lockout not found")
	ErrLockoutState    = errors.New("lockout is not in a usable state")
	ErrLockoutExpired  = errors.New("lockout has expired")
	ErrLockoutLimit    = errors.New("lockout limit reached")
	ErrRosterExists    = errors.New("roster already exists")
	ErrRosterMissing   = errors.New("roster not found")
	ErrRosterFull      = errors.New("roster is full")
	ErrRosterLimit     = errors.New("roster limit reached")
	ErrRosterState     = errors.New("roster is not open")
	ErrPlayerBusy      = errors.New("player already holds a lockout or roster seat")
	ErrMemberMissing   = errors.New("roster member not found")
	ErrCycleBackwards  = errors.New("cycle does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Lockout states kept by the ledger.
const (
	LockoutReserved = "reserved"
	LockoutLocked   = "locked"
	LockoutReleased = "released"
	LockoutExpired  = "expired"
)

// Roster states kept by the roster index.
const (
	RosterOpen   = "open"
	RosterSealed = "sealed"
	RosterClosed = "closed"
)

const (
	reclaimHardLimit = 32
	snapshotVersion  = 1
)

// LockoutConfig bounds one ledger.
type LockoutConfig struct {
	MaxLockouts     int // live lockouts, reserved or locked
	MaxRosters      int // live rosters, open or sealed
	RosterCapacity  int // seats in every roster
	MaxDifficulties int // difficulties 0..MaxDifficulties-1 are accepted
	ReclaimBudget   int // records inspected by one reclaim pass
	LockoutTTL      int // cycles a reservation stays usable
}

// LockoutRequest asks to reserve one lockout for a player in a raid.
type LockoutRequest struct {
	PlayerID   string
	RaidID     string
	Difficulty int
	Cycle      uint64
}

// Lockout is the visible record of one raid cooldown.
type Lockout struct {
	LockoutID  string
	PlayerID   string
	RaidID     string
	Difficulty int
	RosterID   string
	State      string
	Sequence   uint64
	Reserved   uint64
	Expires    uint64
}

// RosterRequest asks to create one raid roster.
type RosterRequest struct {
	RosterID   string
	RaidID     string
	Difficulty int
}

// Roster is the visible record of one raid roster. Members is a count; the
// seat index behind it stays inside the ledger.
type Roster struct {
	RosterID   string
	RaidID     string
	Difficulty int
	Capacity   int
	Members    int
	State      string
	Sequence   uint64
	Generation uint64
}

// SealReport is the outcome of locking every seat of one roster.
type SealReport struct {
	RosterID   string
	Locked     int
	Generation uint64
}

// ReclaimReport is the outcome of one bounded expiry pass.
type ReclaimReport struct {
	Cycle      uint64
	Examined   int // lockout records inspected in this pass
	Reclaimed  int // records moved to the expired state
	Retained   int // inspected records that stayed live
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one ledger and roster-index compaction.
type CompactionReport struct {
	LockoutsBefore  int
	LockoutsAfter   int
	RostersBefore   int
	RostersAfter    int
	LockoutsDropped int // terminal lockout records removed
	RostersDropped  int // closed roster records removed
	Generation      uint64
}

// LockoutStats counts the activity of one ledger.
type LockoutStats struct {
	Live       int // reserved plus locked
	Reserved   int
	Locked     int
	Rosters    int
	Members    int // live roster seats
	Created    int64
	Committed  int64
	Released   int64
	Expired    int64
	Rejected   int64
	Generation uint64
}

// lockoutKey is the direct index for the one live lockout allowed for a
// player in a raid and difficulty. Using a comparable struct avoids building
// another concatenated string for every lookup.
type lockoutKey struct {
	PlayerID   string
	RaidID     string
	Difficulty int
}

// lockoutRecord is one lockout plus the bookkeeping that keeps terminal
// records out of the live index and gives the expiry heap a stable position.
type lockoutRecord struct {
	lockout   Lockout
	order     uint64
	closed    bool
	heapIndex int
}

// rosterRecord is one roster plus its internal seat index. The seat index is
// never returned to callers.
type rosterRecord struct {
	roster    Roster
	seats     map[string]string
	seatOrder []string
	closed    bool
}

// lockoutQueue is an expiry-ordered min-heap. Sequence is a stable tie-breaker
// so reclaim never reorders equal-expiry records.
type lockoutQueue []*lockoutRecord

func (q lockoutQueue) Len() int { return len(q) }

func (q lockoutQueue) Less(i, j int) bool {
	a, b := q[i], q[j]
	if a.lockout.Expires != b.lockout.Expires {
		return a.lockout.Expires < b.lockout.Expires
	}
	if a.order != b.order {
		return a.order < b.order
	}
	return a.lockout.LockoutID < b.lockout.LockoutID
}

func (q lockoutQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].heapIndex = i
	q[j].heapIndex = j
}

func (q *lockoutQueue) Push(value any) {
	record := value.(*lockoutRecord)
	record.heapIndex = len(*q)
	*q = append(*q, record)
}

func (q *lockoutQueue) Pop() any {
	old := *q
	last := len(old) - 1
	record := old[last]
	old[last] = nil
	record.heapIndex = -1
	*q = old[:last]
	return record
}

// RaidLockoutLedger arbitrates lockout reservations, roster seats, expiry
// passes and index compaction over one shared book.
type RaidLockoutLedger struct {
	cfg LockoutConfig

	mu         sync.Mutex
	cycle      uint64
	generation uint64
	sequence   uint64
	rosterSeq  uint64
	cursor     uint64
	lockouts   map[string]*lockoutRecord
	byPlayer   map[lockoutKey]string
	rosters    map[string]*rosterRecord
	lockoutLog map[string][]string
	rosterLog  map[string][]string
	liveByRaid map[string]int
	expiry     lockoutQueue
	stats      LockoutStats
}

// NewRaidLockoutLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at cycle 0 and generation 1.
func NewRaidLockoutLedger(cfg LockoutConfig) *RaidLockoutLedger {
	return &RaidLockoutLedger{
		cfg:        cfg,
		generation: 1,
		lockouts:   make(map[string]*lockoutRecord),
		byPlayer:   make(map[lockoutKey]string),
		rosters:    make(map[string]*rosterRecord),
		lockoutLog: make(map[string][]string),
		rosterLog:  make(map[string][]string),
		liveByRaid: make(map[string]int),
		stats:      LockoutStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *RaidLockoutLedger) Config() LockoutConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// live lockout and roster in place. Invalid bounds are rejected unchanged.
func (l *RaidLockoutLedger) Configure(cfg LockoutConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validLockoutConfig(cfg) {
		return l.reject(ErrInvalidArgument)
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Cycle reports the current raid cycle.
func (l *RaidLockoutLedger) Cycle() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cycle
}

// AdvanceTo moves the ledger to a cycle that is not earlier than the current
// one.
func (l *RaidLockoutLedger) AdvanceTo(cycle uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cycle < l.cycle {
		return l.reject(ErrCycleBackwards)
	}
	l.cycle = cycle
	return nil
}

// Generation reports the current book generation. Configure advances it.
func (l *RaidLockoutLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Reserve creates one reserved lockout for a player, raid and difficulty. A
// player may hold only one live lockout per raid and difficulty. The request
// cycle must not be earlier than the ledger cycle and the expiry is that
// cycle plus the time to live. An accepted reservation consumes one live slot
// and advances the ledger sequence.
func (l *RaidLockoutLedger) Reserve(req LockoutRequest) (Lockout, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.PlayerID == "" || req.RaidID == "" {
		return Lockout{}, l.reject(ErrInvalidArgument)
	}
	if req.Difficulty < 0 || req.Difficulty >= l.cfg.MaxDifficulties || l.cfg.MaxDifficulties <= 0 {
		return Lockout{}, l.reject(ErrInvalidArgument)
	}
	if req.Cycle < l.cycle {
		return Lockout{}, l.reject(ErrCycleBackwards)
	}
	if l.cfg.LockoutTTL <= 0 || req.Cycle > ^uint64(0)-uint64(l.cfg.LockoutTTL) {
		return Lockout{}, l.reject(ErrInvalidArgument)
	}

	key := lockoutKey{PlayerID: req.PlayerID, RaidID: req.RaidID, Difficulty: req.Difficulty}
	if _, exists := l.byPlayer[key]; exists {
		return Lockout{}, l.reject(ErrLockoutExists)
	}
	if l.cfg.MaxLockouts <= 0 || l.stats.Live >= l.cfg.MaxLockouts {
		return Lockout{}, l.reject(ErrLockoutLimit)
	}

	l.sequence++
	lockout := Lockout{
		LockoutID:  fmt.Sprintf("lockout-%d", l.sequence),
		PlayerID:   req.PlayerID,
		RaidID:     req.RaidID,
		Difficulty: req.Difficulty,
		State:      LockoutReserved,
		Sequence:   l.sequence,
		Reserved:   req.Cycle,
		Expires:    req.Cycle + uint64(l.cfg.LockoutTTL),
	}
	record := l.insertLockout(lockout)
	return record.lockout, nil
}

// Commit turns one reserved lockout into a locked cooldown. A reservation
// whose expiry is at or before the given cycle is rejected.
func (l *RaidLockoutLedger) Commit(lockoutID string, cycle uint64) (Lockout, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if lockoutID == "" {
		return Lockout{}, l.reject(ErrInvalidArgument)
	}
	if cycle < l.cycle {
		return Lockout{}, l.reject(ErrCycleBackwards)
	}
	record, ok := l.lockouts[lockoutID]
	if !ok {
		return Lockout{}, l.reject(ErrLockoutMissing)
	}
	if record.lockout.State != LockoutReserved {
		return Lockout{}, l.reject(ErrLockoutState)
	}
	if record.lockout.Expires <= cycle {
		return Lockout{}, l.reject(ErrLockoutExpired)
	}

	record.lockout.State = LockoutLocked
	l.stats.Reserved--
	l.stats.Locked++
	l.stats.Committed++
	return record.lockout, nil
}

// Release drops one reserved lockout and frees its player and, when the
// lockout came from a roster, its seat. A locked lockout cannot be released.
func (l *RaidLockoutLedger) Release(lockoutID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if lockoutID == "" {
		return l.reject(ErrInvalidArgument)
	}
	record, ok := l.lockouts[lockoutID]
	if !ok {
		return l.reject(ErrLockoutMissing)
	}
	if record.lockout.State != LockoutReserved {
		return l.reject(ErrLockoutState)
	}

	l.moveToTerminal(record, LockoutReleased)
	l.stats.Released++
	return nil
}

// Extend moves the expiry of one reserved lockout to the given cycle plus the
// configured time to live.
func (l *RaidLockoutLedger) Extend(lockoutID string, cycle uint64) (Lockout, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if lockoutID == "" {
		return Lockout{}, l.reject(ErrInvalidArgument)
	}
	if cycle < l.cycle {
		return Lockout{}, l.reject(ErrCycleBackwards)
	}
	if l.cfg.LockoutTTL <= 0 || cycle > ^uint64(0)-uint64(l.cfg.LockoutTTL) {
		return Lockout{}, l.reject(ErrInvalidArgument)
	}
	record, ok := l.lockouts[lockoutID]
	if !ok {
		return Lockout{}, l.reject(ErrLockoutMissing)
	}
	if record.lockout.State != LockoutReserved {
		return Lockout{}, l.reject(ErrLockoutState)
	}
	if record.lockout.Expires <= cycle {
		return Lockout{}, l.reject(ErrLockoutExpired)
	}

	record.lockout.Expires = cycle + uint64(l.cfg.LockoutTTL)
	heap.Fix(&l.expiry, record.heapIndex)
	return record.lockout, nil
}

// Lookup reports one lockout, including terminal records that have not been
// compacted yet.
func (l *RaidLockoutLedger) Lookup(lockoutID string) (Lockout, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if lockoutID == "" {
		return Lockout{}, false
	}
	record, ok := l.lockouts[lockoutID]
	if !ok {
		return Lockout{}, false
	}
	return record.lockout, true
}

// PlayerLockout reports the live lockout of one player in a raid and
// difficulty.
func (l *RaidLockoutLedger) PlayerLockout(playerID, raidID string, difficulty int) (Lockout, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if playerID == "" || raidID == "" {
		return Lockout{}, false
	}
	id, ok := l.byPlayer[lockoutKey{PlayerID: playerID, RaidID: raidID, Difficulty: difficulty}]
	if !ok {
		return Lockout{}, false
	}
	record, ok := l.lockouts[id]
	if !ok || !isLiveLockout(record.lockout.State) {
		return Lockout{}, false
	}
	return record.lockout, true
}

// Lockouts reports every lockout record of one raid in reservation order,
// including terminal records that have not been compacted yet.
func (l *RaidLockoutLedger) Lockouts(raidID string) []Lockout {
	l.mu.Lock()
	defer l.mu.Unlock()
	if raidID == "" {
		return nil
	}
	ids := l.lockoutLog[raidID]
	records := make([]Lockout, 0, len(ids))
	for _, id := range ids {
		if record, ok := l.lockouts[id]; ok {
			records = append(records, record.lockout)
		}
	}
	return records
}

// Reclaim advances the cycle and moves lockouts whose expiry is at or before
// it to the expired state. One pass inspects at most ReclaimBudget records
// and resumes from where the previous pass stopped. Expired roster seats are
// released.
func (l *RaidLockoutLedger) Reclaim(cycle uint64) (ReclaimReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if cycle < l.cycle {
		return ReclaimReport{}, l.reject(ErrCycleBackwards)
	}
	if l.cfg.ReclaimBudget <= 0 {
		return ReclaimReport{}, l.reject(ErrInvalidArgument)
	}
	l.cycle = cycle
	budget := l.cfg.ReclaimBudget
	if budget > reclaimHardLimit {
		budget = reclaimHardLimit
	}

	report := ReclaimReport{Cycle: cycle, Generation: l.generation}
	for report.Examined < budget && l.expiry.Len() > 0 {
		record := l.expiry[0]
		if record.lockout.Expires > cycle {
			report.Examined++
			report.Retained++
			break
		}
		heap.Pop(&l.expiry)
		l.moveToTerminal(record, LockoutExpired)
		l.stats.Expired++
		report.Examined++
		report.Reclaimed++
	}
	report.BudgetLeft = budget - report.Examined
	return report, nil
}

// Compact drops terminal lockout records and closed roster records. Live
// lockouts, open or sealed rosters, seat counts and reservation order must be
// preserved.
func (l *RaidLockoutLedger) Compact() (CompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	report := CompactionReport{
		LockoutsBefore: len(l.lockouts),
		RostersBefore:  len(l.rosters),
		Generation:     l.generation,
	}

	newLockouts := make(map[string]*lockoutRecord, l.stats.Live)
	for id, record := range l.lockouts {
		if record == nil || record.closed || !isLiveLockout(record.lockout.State) {
			continue
		}
		newLockouts[id] = record
	}

	newLockoutLog := make(map[string][]string)
	for raidID, ids := range l.lockoutLog {
		kept := make([]string, 0, len(ids))
		for _, id := range ids {
			record := l.lockouts[id]
			if record != nil && !record.closed && isLiveLockout(record.lockout.State) {
				kept = append(kept, id)
			}
		}
		if len(kept) > 0 {
			newLockoutLog[raidID] = kept
		}
	}

	newRosters := make(map[string]*rosterRecord, l.stats.Rosters)
	for id, record := range l.rosters {
		if record == nil || record.closed || record.roster.State == RosterClosed {
			continue
		}
		newRosters[id] = record
	}

	newRosterLog := make(map[string][]string)
	for raidID, ids := range l.rosterLog {
		kept := make([]string, 0, len(ids))
		for _, id := range ids {
			record := l.rosters[id]
			if record != nil && !record.closed && record.roster.State != RosterClosed {
				kept = append(kept, id)
			}
		}
		if len(kept) > 0 {
			newRosterLog[raidID] = kept
		}
	}

	newExpiry := make(lockoutQueue, 0, len(newLockouts))
	for _, record := range newLockouts {
		record.heapIndex = -1
		heap.Push(&newExpiry, record)
	}

	l.lockouts = newLockouts
	l.lockoutLog = newLockoutLog
	l.rosters = newRosters
	l.rosterLog = newRosterLog
	l.expiry = newExpiry

	report.LockoutsAfter = len(l.lockouts)
	report.RostersAfter = len(l.rosters)
	report.LockoutsDropped = report.LockoutsBefore - report.LockoutsAfter
	report.RostersDropped = report.RostersBefore - report.RostersAfter
	return report, nil
}

// CreateRoster creates one open roster for a raid and difficulty. Every
// roster has the configured capacity.
func (l *RaidLockoutLedger) CreateRoster(req RosterRequest) (Roster, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.RosterID == "" || req.RaidID == "" {
		return Roster{}, l.reject(ErrInvalidArgument)
	}
	if req.Difficulty < 0 || req.Difficulty >= l.cfg.MaxDifficulties || l.cfg.MaxDifficulties <= 0 {
		return Roster{}, l.reject(ErrInvalidArgument)
	}
	if l.cfg.RosterCapacity <= 0 {
		return Roster{}, l.reject(ErrInvalidArgument)
	}
	if _, exists := l.rosters[req.RosterID]; exists {
		return Roster{}, l.reject(ErrRosterExists)
	}
	if l.cfg.MaxRosters <= 0 || l.stats.Rosters >= l.cfg.MaxRosters {
		return Roster{}, l.reject(ErrRosterLimit)
	}

	l.rosterSeq++
	record := &rosterRecord{
		roster: Roster{
			RosterID:   req.RosterID,
			RaidID:     req.RaidID,
			Difficulty: req.Difficulty,
			Capacity:   l.cfg.RosterCapacity,
			State:      RosterOpen,
			Sequence:   l.rosterSeq,
			Generation: l.generation,
		},
		seats: make(map[string]string),
	}
	l.rosters[req.RosterID] = record
	l.rosterLog[req.RaidID] = append(l.rosterLog[req.RaidID], req.RosterID)
	l.stats.Rosters++
	return record.roster, nil
}

// JoinRoster reserves one lockout and one seat for a player. Joining is
// rejected when the roster is not open, full, or the player already holds a
// live lockout or seat for the same raid and difficulty. The join cycle must
// not be earlier than the ledger cycle.
func (l *RaidLockoutLedger) JoinRoster(rosterID, playerID string, cycle uint64) (Roster, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if rosterID == "" || playerID == "" {
		return Roster{}, l.reject(ErrInvalidArgument)
	}
	if cycle < l.cycle {
		return Roster{}, l.reject(ErrCycleBackwards)
	}
	if l.cfg.LockoutTTL <= 0 || cycle > ^uint64(0)-uint64(l.cfg.LockoutTTL) {
		return Roster{}, l.reject(ErrInvalidArgument)
	}
	record, ok := l.rosters[rosterID]
	if !ok {
		return Roster{}, l.reject(ErrRosterMissing)
	}
	if record.closed || record.roster.State != RosterOpen {
		return Roster{}, l.reject(ErrRosterState)
	}

	key := lockoutKey{PlayerID: playerID, RaidID: record.roster.RaidID, Difficulty: record.roster.Difficulty}
	if _, exists := l.byPlayer[key]; exists {
		return Roster{}, l.reject(ErrPlayerBusy)
	}
	if len(record.seats) >= record.roster.Capacity {
		return Roster{}, l.reject(ErrRosterFull)
	}
	if l.cfg.MaxLockouts <= 0 || l.stats.Live >= l.cfg.MaxLockouts {
		return Roster{}, l.reject(ErrLockoutLimit)
	}

	l.sequence++
	lockout := Lockout{
		LockoutID:  fmt.Sprintf("lockout-%d", l.sequence),
		PlayerID:   playerID,
		RaidID:     record.roster.RaidID,
		Difficulty: record.roster.Difficulty,
		RosterID:   rosterID,
		State:      LockoutReserved,
		Sequence:   l.sequence,
		Reserved:   cycle,
		Expires:    cycle + uint64(l.cfg.LockoutTTL),
	}
	l.insertLockout(lockout)
	record.seats[playerID] = lockout.LockoutID
	record.seatOrder = append(record.seatOrder, playerID)
	record.roster.Members++
	l.stats.Members++
	return record.roster, nil
}

// LeaveRoster releases one reserved seat and its lockout. A sealed roster
// accepts no departures.
func (l *RaidLockoutLedger) LeaveRoster(rosterID, playerID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if rosterID == "" || playerID == "" {
		return l.reject(ErrInvalidArgument)
	}
	record, ok := l.rosters[rosterID]
	if !ok {
		return l.reject(ErrRosterMissing)
	}
	if record.closed || record.roster.State != RosterOpen {
		return l.reject(ErrRosterState)
	}
	lockoutID, ok := record.seats[playerID]
	if !ok {
		return l.reject(ErrMemberMissing)
	}
	lockout, ok := l.lockouts[lockoutID]
	if !ok {
		return l.reject(ErrLockoutMissing)
	}
	if lockout.lockout.State != LockoutReserved {
		return l.reject(ErrLockoutState)
	}

	l.moveToTerminal(lockout, LockoutReleased)
	l.stats.Released++
	return nil
}

// SealRoster locks every reserved seat of one open roster. A roster without
// seats cannot be sealed.
func (l *RaidLockoutLedger) SealRoster(rosterID string) (SealReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if rosterID == "" {
		return SealReport{}, l.reject(ErrInvalidArgument)
	}
	record, ok := l.rosters[rosterID]
	if !ok {
		return SealReport{}, l.reject(ErrRosterMissing)
	}
	if record.closed || record.roster.State != RosterOpen {
		return SealReport{}, l.reject(ErrRosterState)
	}
	if len(record.seats) == 0 {
		return SealReport{}, l.reject(ErrRosterState)
	}

	for _, playerID := range record.seatOrder {
		lockoutID, seated := record.seats[playerID]
		if !seated {
			continue
		}
		lockout, exists := l.lockouts[lockoutID]
		if !exists {
			return SealReport{}, l.reject(ErrLockoutMissing)
		}
		if lockout.lockout.State != LockoutReserved && lockout.lockout.State != LockoutLocked {
			return SealReport{}, l.reject(ErrLockoutState)
		}
	}

	report := SealReport{RosterID: rosterID, Generation: l.generation}
	for _, playerID := range record.seatOrder {
		lockoutID, seated := record.seats[playerID]
		if !seated {
			continue
		}
		lockout := l.lockouts[lockoutID]
		if lockout.lockout.State == LockoutLocked {
			continue
		}
		lockout.lockout.State = LockoutLocked
		l.stats.Reserved--
		l.stats.Locked++
		l.stats.Committed++
		report.Locked++
	}
	record.roster.State = RosterSealed
	return report, nil
}

// CloseRoster closes one sealed roster and drops its seat links. Closing an
// open roster is rejected.
func (l *RaidLockoutLedger) CloseRoster(rosterID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if rosterID == "" {
		return l.reject(ErrInvalidArgument)
	}
	record, ok := l.rosters[rosterID]
	if !ok {
		return l.reject(ErrRosterMissing)
	}
	if record.closed || record.roster.State != RosterSealed {
		return l.reject(ErrRosterState)
	}

	l.stats.Members -= record.roster.Members
	record.roster.Members = 0
	record.seats = nil
	record.seatOrder = nil
	record.roster.State = RosterClosed
	record.closed = true
	l.stats.Rosters--
	return nil
}

// Roster reports one roster, including closed records that have not been
// compacted yet.
func (l *RaidLockoutLedger) Roster(rosterID string) (Roster, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if rosterID == "" {
		return Roster{}, false
	}
	record, ok := l.rosters[rosterID]
	if !ok {
		return Roster{}, false
	}
	return record.roster, true
}

// Rosters reports every roster record of one raid in creation order,
// including closed records that have not been compacted yet.
func (l *RaidLockoutLedger) Rosters(raidID string) []Roster {
	l.mu.Lock()
	defer l.mu.Unlock()
	if raidID == "" {
		return nil
	}
	ids := l.rosterLog[raidID]
	records := make([]Roster, 0, len(ids))
	for _, id := range ids {
		if record, ok := l.rosters[id]; ok {
			records = append(records, record.roster)
		}
	}
	return records
}

// Pending reports how many live lockouts one raid holds.
func (l *RaidLockoutLedger) Pending(raidID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if raidID == "" {
		return 0
	}
	return l.liveByRaid[raidID]
}

// Stats reports the counters of the ledger.
func (l *RaidLockoutLedger) Stats() LockoutStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Snapshot exports the ledger as opaque bytes.
func (l *RaidLockoutLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	lockouts := make([]Lockout, 0, len(l.lockouts))
	for _, record := range l.lockouts {
		lockouts = append(lockouts, record.lockout)
	}
	sort.Slice(lockouts, func(i, j int) bool {
		return lockouts[i].Sequence < lockouts[j].Sequence
	})

	rosters := make([]Roster, 0, len(l.rosters))
	for _, record := range l.rosters {
		rosters = append(rosters, record.roster)
	}
	sort.Slice(rosters, func(i, j int) bool {
		return rosters[i].Sequence < rosters[j].Sequence
	})

	seats := make(map[string]map[string]string)
	for id, record := range l.rosters {
		if len(record.seats) == 0 {
			continue
		}
		copied := make(map[string]string, len(record.seats))
		for playerID, lockoutID := range record.seats {
			copied[playerID] = lockoutID
		}
		seats[id] = copied
	}

	snapshot := raidLockoutSnapshot{
		Version:    snapshotVersion,
		Config:     l.cfg,
		Cycle:      l.cycle,
		Generation: l.generation,
		Sequence:   l.sequence,
		RosterSeq:  l.rosterSeq,
		Cursor:     l.cursor,
		Lockouts:   lockouts,
		Rosters:    rosters,
		Seats:      seats,
		Stats:      l.stats,
	}
	return marshalRaidLockoutSnapshot(snapshot)
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries its own bounds.
func (l *RaidLockoutLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot raidLockoutSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	restored, err := buildLedgerFromSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.cycle = restored.cycle
	l.generation = restored.generation
	l.sequence = restored.sequence
	l.rosterSeq = restored.rosterSeq
	l.cursor = restored.cursor
	l.lockouts = restored.lockouts
	l.byPlayer = restored.byPlayer
	l.rosters = restored.rosters
	l.lockoutLog = restored.lockoutLog
	l.rosterLog = restored.rosterLog
	l.liveByRaid = restored.liveByRaid
	l.expiry = restored.expiry
	l.stats = restored.stats
	return nil
}

// raidLockoutSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal records directly.
type raidLockoutSnapshot struct {
	Version    int
	Config     LockoutConfig
	Cycle      uint64
	Generation uint64
	Sequence   uint64
	RosterSeq  uint64
	Cursor     uint64
	Lockouts   []Lockout
	Rosters    []Roster
	Seats      map[string]map[string]string
	Stats      LockoutStats
}

func (l *RaidLockoutLedger) reject(err error) error {
	l.stats.Rejected++
	return err
}

func (l *RaidLockoutLedger) insertLockout(lockout Lockout) *lockoutRecord {
	record := &lockoutRecord{
		lockout:   lockout,
		order:     lockout.Sequence,
		heapIndex: -1,
	}
	l.lockouts[lockout.LockoutID] = record
	l.byPlayer[lockoutKey{PlayerID: lockout.PlayerID, RaidID: lockout.RaidID, Difficulty: lockout.Difficulty}] = lockout.LockoutID
	l.lockoutLog[lockout.RaidID] = append(l.lockoutLog[lockout.RaidID], lockout.LockoutID)
	l.liveByRaid[lockout.RaidID]++
	l.stats.Created++
	l.stats.Live++
	l.stats.Reserved++
	heap.Push(&l.expiry, record)
	return record
}

func (l *RaidLockoutLedger) moveToTerminal(record *lockoutRecord, state string) {
	if record.heapIndex >= 0 {
		heap.Remove(&l.expiry, record.heapIndex)
	}
	switch record.lockout.State {
	case LockoutReserved:
		l.stats.Reserved--
	case LockoutLocked:
		l.stats.Locked--
	}
	l.stats.Live--
	l.liveByRaid[record.lockout.RaidID]--
	if l.liveByRaid[record.lockout.RaidID] <= 0 {
		delete(l.liveByRaid, record.lockout.RaidID)
	}

	key := lockoutKey{PlayerID: record.lockout.PlayerID, RaidID: record.lockout.RaidID, Difficulty: record.lockout.Difficulty}
	if id, ok := l.byPlayer[key]; ok && id == record.lockout.LockoutID {
		delete(l.byPlayer, key)
	}
	l.removeSeat(record)
	record.lockout.State = state
	record.closed = true
}

func (l *RaidLockoutLedger) removeSeat(record *lockoutRecord) {
	if record.lockout.RosterID == "" {
		return
	}
	roster := l.rosters[record.lockout.RosterID]
	if roster == nil || roster.closed {
		return
	}
	lockoutID, ok := roster.seats[record.lockout.PlayerID]
	if !ok || lockoutID != record.lockout.LockoutID {
		return
	}
	delete(roster.seats, record.lockout.PlayerID)
	for i, playerID := range roster.seatOrder {
		if playerID == record.lockout.PlayerID {
			roster.seatOrder = append(roster.seatOrder[:i], roster.seatOrder[i+1:]...)
			break
		}
	}
	roster.roster.Members = len(roster.seats)
	l.stats.Members--
}

func isLiveLockout(state string) bool {
	return state == LockoutReserved || state == LockoutLocked
}

// validLockoutConfig reports whether the bounds are usable.
func validLockoutConfig(cfg LockoutConfig) bool {
	return cfg.MaxLockouts > 0 &&
		cfg.MaxRosters > 0 &&
		cfg.RosterCapacity > 0 &&
		cfg.MaxDifficulties > 0 &&
		cfg.ReclaimBudget > 0 &&
		cfg.LockoutTTL > 0
}

// marshalRaidLockoutSnapshot encodes a snapshot.
func marshalRaidLockoutSnapshot(snap raidLockoutSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func buildLedgerFromSnapshot(snapshot raidLockoutSnapshot) (*RaidLockoutLedger, error) {
	if !validLockoutConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Generation != snapshot.Generation {
		return nil, ErrBadSnapshot
	}

	ledger := &RaidLockoutLedger{
		cfg:        snapshot.Config,
		cycle:      snapshot.Cycle,
		generation: snapshot.Generation,
		sequence:   snapshot.Sequence,
		rosterSeq:  snapshot.RosterSeq,
		cursor:     snapshot.Cursor,
		lockouts:   make(map[string]*lockoutRecord, len(snapshot.Lockouts)),
		byPlayer:   make(map[lockoutKey]string),
		rosters:    make(map[string]*rosterRecord, len(snapshot.Rosters)),
		lockoutLog: make(map[string][]string),
		rosterLog:  make(map[string][]string),
		liveByRaid: make(map[string]int),
	}

	lockouts := append([]Lockout(nil), snapshot.Lockouts...)
	sort.Slice(lockouts, func(i, j int) bool {
		return lockouts[i].Sequence < lockouts[j].Sequence
	})
	for _, lockout := range lockouts {
		if lockout.Sequence == 0 || lockout.Sequence > snapshot.Sequence {
			return nil, ErrBadSnapshot
		}
		if lockout.LockoutID != fmt.Sprintf("lockout-%d", lockout.Sequence) {
			return nil, ErrBadSnapshot
		}
		if _, exists := ledger.lockouts[lockout.LockoutID]; exists {
			return nil, ErrBadSnapshot
		}
		if lockout.PlayerID == "" || lockout.RaidID == "" || lockout.Difficulty < 0 {
			return nil, ErrBadSnapshot
		}
		switch lockout.State {
		case LockoutReserved, LockoutLocked, LockoutReleased, LockoutExpired:
		default:
			return nil, ErrBadSnapshot
		}
		if lockout.Reserved > snapshot.Cycle || lockout.Expires < lockout.Reserved {
			return nil, ErrBadSnapshot
		}
		if lockout.State == LockoutExpired && lockout.Expires > snapshot.Cycle {
			return nil, ErrBadSnapshot
		}

		record := &lockoutRecord{
			lockout:   lockout,
			order:     lockout.Sequence,
			closed:    !isLiveLockout(lockout.State),
			heapIndex: -1,
		}
		ledger.lockouts[lockout.LockoutID] = record
		ledger.lockoutLog[lockout.RaidID] = append(ledger.lockoutLog[lockout.RaidID], lockout.LockoutID)
		if isLiveLockout(lockout.State) {
			key := lockoutKey{PlayerID: lockout.PlayerID, RaidID: lockout.RaidID, Difficulty: lockout.Difficulty}
			if _, exists := ledger.byPlayer[key]; exists {
				return nil, ErrBadSnapshot
			}
			ledger.byPlayer[key] = lockout.LockoutID
			ledger.liveByRaid[lockout.RaidID]++
		}
	}

	rosters := append([]Roster(nil), snapshot.Rosters...)
	sort.Slice(rosters, func(i, j int) bool {
		return rosters[i].Sequence < rosters[j].Sequence
	})
	for _, roster := range rosters {
		if roster.Sequence == 0 || roster.Sequence > snapshot.RosterSeq {
			return nil, ErrBadSnapshot
		}
		if roster.RosterID == "" || roster.RaidID == "" || roster.Difficulty < 0 {
			return nil, ErrBadSnapshot
		}
		if roster.Capacity <= 0 || roster.Members < 0 || roster.Members > roster.Capacity {
			return nil, ErrBadSnapshot
		}
		if roster.Generation == 0 || roster.Generation > snapshot.Generation {
			return nil, ErrBadSnapshot
		}
		switch roster.State {
		case RosterOpen, RosterSealed, RosterClosed:
		default:
			return nil, ErrBadSnapshot
		}
		if roster.State == RosterClosed && roster.Members != 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := ledger.rosters[roster.RosterID]; exists {
			return nil, ErrBadSnapshot
		}
		record := &rosterRecord{
			roster: roster,
			seats:  make(map[string]string),
			closed: roster.State == RosterClosed,
		}
		ledger.rosters[roster.RosterID] = record
		ledger.rosterLog[roster.RaidID] = append(ledger.rosterLog[roster.RaidID], roster.RosterID)
	}

	type seatEntry struct {
		playerID string
		sequence uint64
	}
	seatedLockouts := make(map[string]string)
	totalSeats := 0
	for rosterID, players := range snapshot.Seats {
		roster := ledger.rosters[rosterID]
		if roster == nil || roster.closed {
			return nil, ErrBadSnapshot
		}
		if len(players) != roster.roster.Members || len(players) > roster.roster.Capacity {
			return nil, ErrBadSnapshot
		}
		entries := make([]seatEntry, 0, len(players))
		for playerID, lockoutID := range players {
			if playerID == "" || lockoutID == "" {
				return nil, ErrBadSnapshot
			}
			lockout := ledger.lockouts[lockoutID]
			if lockout == nil || !isLiveLockout(lockout.lockout.State) {
				return nil, ErrBadSnapshot
			}
			if lockout.lockout.PlayerID != playerID || lockout.lockout.RosterID != rosterID {
				return nil, ErrBadSnapshot
			}
			if lockout.lockout.RaidID != roster.roster.RaidID || lockout.lockout.Difficulty != roster.roster.Difficulty {
				return nil, ErrBadSnapshot
			}
			if roster.roster.State == RosterSealed && lockout.lockout.State != LockoutLocked {
				return nil, ErrBadSnapshot
			}
			if _, exists := seatedLockouts[lockoutID]; exists {
				return nil, ErrBadSnapshot
			}
			seatedLockouts[lockoutID] = rosterID
			roster.seats[playerID] = lockoutID
			entries = append(entries, seatEntry{playerID: playerID, sequence: lockout.lockout.Sequence})
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].sequence < entries[j].sequence
		})
		roster.seatOrder = make([]string, 0, len(entries))
		for _, entry := range entries {
			roster.seatOrder = append(roster.seatOrder, entry.playerID)
		}
		totalSeats += len(players)
	}

	for _, roster := range ledger.rosters {
		if !roster.closed && len(roster.seats) != roster.roster.Members {
			return nil, ErrBadSnapshot
		}
	}
	for _, lockout := range ledger.lockouts {
		if !isLiveLockout(lockout.lockout.State) || lockout.lockout.RosterID == "" {
			continue
		}
		roster := ledger.rosters[lockout.lockout.RosterID]
		if roster != nil && !roster.closed {
			if roster.seats[lockout.lockout.PlayerID] != lockout.lockout.LockoutID {
				return nil, ErrBadSnapshot
			}
		}
	}

	live := 0
	reserved := 0
	locked := 0
	for _, record := range ledger.lockouts {
		switch record.lockout.State {
		case LockoutReserved:
			live++
			reserved++
		case LockoutLocked:
			live++
			locked++
		}
	}
	liveRosters := 0
	for _, roster := range ledger.rosters {
		if !roster.closed {
			liveRosters++
		}
	}
	stats := snapshot.Stats
	if stats.Live != live || stats.Reserved != reserved || stats.Locked != locked ||
		stats.Rosters != liveRosters || stats.Members != totalSeats {
		return nil, ErrBadSnapshot
	}
	if stats.Created < 0 || stats.Committed < 0 || stats.Released < 0 || stats.Expired < 0 || stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}
	if stats.Created != int64(live)+stats.Released+stats.Expired || stats.Committed > stats.Created {
		return nil, ErrBadSnapshot
	}
	ledger.stats = stats

	for _, record := range ledger.lockouts {
		if !isLiveLockout(record.lockout.State) {
			continue
		}
		record.heapIndex = -1
		heap.Push(&ledger.expiry, record)
	}
	return ledger, nil
}
