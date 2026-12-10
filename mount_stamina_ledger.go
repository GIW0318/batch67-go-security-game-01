package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
)

const (
	snapshotVersion = 1
	sweepHardLimit  = 64
)

// Errors reported while registering mounts, sprinting, regenerating stamina
// and sweeping expired cooldowns.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrMountExists        = errors.New("mount already exists")
	ErrMountMissing       = errors.New("mount not found")
	ErrMountRetired       = errors.New("mount is retired")
	ErrMountLimit         = errors.New("mount limit reached")
	ErrOwnerLimit         = errors.New("mount budget exhausted for this owner")
	ErrStamina            = errors.New("not enough stamina")
	ErrCoolingDown        = errors.New("mount is still cooling down")
	ErrGenerationBackward = errors.New("generation does not move forward")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Mount statuses kept by the ledger.
const (
	MountActive  = "active"
	MountRetired = "retired"
)

// MountConfig bounds one mount stamina ledger.
type MountConfig struct {
	MaxMounts         int    // live mounts, retired mounts excluded
	MaxStamina        int    // stamina one mount may hold
	SprintCost        int    // stamina consumed by one sprint
	SprintCooldown    uint64 // generations a mount stays cooling after a sprint
	RegenPerTick      int    // stamina restored by one regeneration tick
	MaxMountsPerOwner int    // default live mounts one owner may hold
	SweepBudget       int    // cooldown records inspected by one sweep pass
}

// MountRequest asks to register one mount.
type MountRequest struct {
	MountID   string
	OwnerID   string
	SpeciesID string
}

// Mount is the visible record of one registered mount.
type Mount struct {
	MountID       string
	OwnerID       string
	SpeciesID     string
	Stamina       int
	Status        string
	Sequence      uint64
	Generation    uint64
	CooldownUntil uint64
}

// Sprint is the visible record of one accepted sprint.
type Sprint struct {
	SprintID      string
	MountID       string
	OwnerID       string
	Cost          int
	StaminaAfter  int
	Sequence      uint64
	Generation    uint64
	CooldownUntil uint64
}

// CooldownRecord is the visible record of one pending cooldown.
type CooldownRecord struct {
	MountID    string
	ReadyAt    uint64
	Generation uint64
}

// SweepReport is the outcome of one bounded cooldown clearing pass.
type SweepReport struct {
	Examined   int
	Cleared    int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// MountStats counts the activity of one mount stamina ledger.
type MountStats struct {
	Mounts          int
	Sprints         int
	Cooldowns       int
	Registered      int64
	Sprinted        int64
	Regenerated     int64
	Retired         int64
	Swept           int64
	StaminaRestored int64
	Rejected        int64
	Generation      uint64
}

// cooldownState is the intrusive cursor-index entry for one mount. Mount row
// indices are stable because retired mounts remain in the registration table.
type cooldownState struct {
	ReadyAt    uint64
	Generation uint64
	Prev       int
	Next       int
}

// mountLinkState keeps the per-mount sprint order as a linked sequence of
// global sprint rows, avoiding one growing slice per mount.
type mountLinkState struct {
	SprintHead uint64
	SprintTail uint64
}

// MountStaminaLedger couples a stamina account table with a cooldown index
// over one shared generation, owner budget and sweep cursor.
type MountStaminaLedger struct {
	cfg        MountConfig
	mu         sync.Mutex
	generation uint64
	mountSeq   uint64
	sprintSeq  uint64

	mountRows  []Mount
	mountLinks []mountLinkState
	mountByID  map[string]int
	liveCount  int

	sprintRows         []Sprint
	sprintByID         map[string]int
	sprintNextForMount []uint64

	cooldowns []cooldownState
	cdHead    int
	cdTail    int
	cdCursor  int
	cdCount   int

	ownerLimit map[string]int
	ownerUsage map[string]int

	lastSweep SweepReport
	stats     MountStats
}

// NewMountStaminaLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at generation 1.
func NewMountStaminaLedger(cfg MountConfig) *MountStaminaLedger {
	return &MountStaminaLedger{
		cfg:        cfg,
		generation: 1,
		mountByID:  make(map[string]int),
		sprintByID: make(map[string]int),
		cdHead:     -1,
		cdTail:     -1,
		cdCursor:   -1,
		ownerLimit: make(map[string]int),
		ownerUsage: make(map[string]int),
		stats:      MountStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *MountStaminaLedger) Config() MountConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds and advances the generation. Invalid bounds
// are rejected unchanged. Existing mounts, sprint records and cooldowns stay
// in place; a bound below the current usage never retires a record.
func (l *MountStaminaLedger) Configure(cfg MountConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validMountConfig(cfg) {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Generation reports the current ledger generation.
func (l *MountStaminaLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// AdvanceTo moves the ledger to a generation that is not earlier than the
// current one.
func (l *MountStaminaLedger) AdvanceTo(generation uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if generation < l.generation {
		l.stats.Rejected++
		return ErrGenerationBackward
	}
	l.generation = generation
	l.stats.Generation = generation
	return nil
}

// RotateGeneration advances the generation and returns the new value.
func (l *MountStaminaLedger) RotateGeneration() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.stats.Generation = l.generation
	return l.generation
}

// RegisterMount registers one mount at full stamina. Empty identifiers, a
// duplicate identifier, a full live mount table and an exhausted owner
// budget are rejected and change nothing.
func (l *MountStaminaLedger) RegisterMount(req MountRequest) (Mount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.MountID == "" || req.OwnerID == "" || req.SpeciesID == "" {
		l.stats.Rejected++
		return Mount{}, ErrInvalidArgument
	}
	if _, exists := l.mountByID[req.MountID]; exists {
		l.stats.Rejected++
		return Mount{}, ErrMountExists
	}
	if l.liveCount >= l.cfg.MaxMounts {
		l.stats.Rejected++
		return Mount{}, ErrMountLimit
	}
	limit := l.cfg.MaxMountsPerOwner
	if override, ok := l.ownerLimit[req.OwnerID]; ok {
		limit = override
	}
	if l.ownerUsage[req.OwnerID] >= limit {
		l.stats.Rejected++
		return Mount{}, ErrOwnerLimit
	}

	l.mountSeq++
	index := len(l.mountRows)
	mount := Mount{
		MountID:       req.MountID,
		OwnerID:       req.OwnerID,
		SpeciesID:     req.SpeciesID,
		Stamina:       l.cfg.MaxStamina,
		Status:        MountActive,
		Sequence:      l.mountSeq,
		Generation:    l.generation,
		CooldownUntil: 0,
	}

	l.mountRows = append(l.mountRows, mount)
	l.mountLinks = append(l.mountLinks, mountLinkState{})
	l.cooldowns = append(l.cooldowns, cooldownState{Prev: -1, Next: -1})
	l.mountByID[req.MountID] = index
	l.ownerUsage[req.OwnerID]++
	l.liveCount++
	l.stats.Registered++
	l.stats.Mounts = l.liveCount
	return mount, nil
}

// Mount reports one retained mount, including a retired mount.
func (l *MountStaminaLedger) Mount(mountID string) (Mount, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	index, ok := l.mountByID[mountID]
	if !ok {
		return Mount{}, false
	}
	return l.mountRows[index], true
}

// Mounts reports every retained mount in registration order.
func (l *MountStaminaLedger) Mounts() []Mount {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Mount(nil), l.mountRows...)
}

// MountCount reports how many live mounts the ledger retains.
func (l *MountStaminaLedger) MountCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.liveCount
}

// Sprint consumes stamina from one live mount and starts its cooldown. The
// stamina check, the stamina deduction, the cooldown write and the sprint
// record are one atomic step under the ledger lock.
func (l *MountStaminaLedger) Sprint(mountID string) (Sprint, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if mountID == "" {
		l.stats.Rejected++
		return Sprint{}, ErrInvalidArgument
	}
	index, ok := l.mountByID[mountID]
	if !ok {
		l.stats.Rejected++
		return Sprint{}, ErrMountMissing
	}
	mount := &l.mountRows[index]
	if mount.Status == MountRetired {
		l.stats.Rejected++
		return Sprint{}, ErrMountRetired
	}
	if mount.CooldownUntil > l.generation {
		l.stats.Rejected++
		return Sprint{}, ErrCoolingDown
	}
	if mount.Stamina < l.cfg.SprintCost {
		l.stats.Rejected++
		return Sprint{}, ErrStamina
	}

	// An expired index node may still be waiting for a bounded sweep. Replace
	// it only now that every validation has succeeded.
	if l.cooldowns[index].ReadyAt != 0 {
		l.removeCooldownLocked(index)
	}

	l.sprintSeq++
	sequence := l.sprintSeq
	staminaAfter := mount.Stamina - l.cfg.SprintCost
	readyAt := l.generation + l.cfg.SprintCooldown
	sprint := Sprint{
		SprintID:      fmt.Sprintf("sprint-%d", sequence),
		MountID:       mount.MountID,
		OwnerID:       mount.OwnerID,
		Cost:          l.cfg.SprintCost,
		StaminaAfter:  staminaAfter,
		Sequence:      sequence,
		Generation:    l.generation,
		CooldownUntil: readyAt,
	}

	mount.Stamina = staminaAfter
	mount.CooldownUntil = readyAt

	l.sprintRows = append(l.sprintRows, sprint)
	l.sprintByID[sprint.SprintID] = len(l.sprintRows) - 1
	l.sprintNextForMount = append(l.sprintNextForMount, 0)
	links := &l.mountLinks[index]
	if links.SprintTail == 0 {
		links.SprintHead = sequence
		links.SprintTail = sequence
	} else {
		l.sprintNextForMount[links.SprintTail-1] = sequence
		links.SprintTail = sequence
	}

	l.addCooldownLocked(index, readyAt, l.generation)

	l.stats.Sprinted++
	l.stats.Sprints = len(l.sprintRows)
	l.stats.Cooldowns = l.cdCount
	return sprint, nil
}

// SprintRecord reports one retained sprint.
func (l *MountStaminaLedger) SprintRecord(sprintID string) (Sprint, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	index, ok := l.sprintByID[sprintID]
	if !ok {
		return Sprint{}, false
	}
	return l.sprintRows[index], true
}

// Sprints reports every retained sprint of one mount in sequence order.
func (l *MountStaminaLedger) Sprints(mountID string) []Sprint {
	l.mu.Lock()
	defer l.mu.Unlock()
	index, ok := l.mountByID[mountID]
	if !ok {
		return nil
	}
	links := l.mountLinks[index]
	sprints := make([]Sprint, 0)
	for sequence := links.SprintHead; sequence != 0; sequence = l.sprintNextForMount[sequence-1] {
		if int(sequence) > len(l.sprintRows) {
			break
		}
		sprints = append(sprints, l.sprintRows[sequence-1])
	}
	return sprints
}

// Stamina reports the current stamina of one mount.
func (l *MountStaminaLedger) Stamina(mountID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	index, ok := l.mountByID[mountID]
	if !ok {
		return 0
	}
	return l.mountRows[index].Stamina
}

// Regenerate restores stamina from the given number of ticks without passing
// the configured cap. Unknown, retired and non-positive requests are rejected
// and change nothing.
func (l *MountStaminaLedger) Regenerate(mountID string, ticks int) (Mount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if mountID == "" || ticks <= 0 {
		l.stats.Rejected++
		return Mount{}, ErrInvalidArgument
	}
	index, ok := l.mountByID[mountID]
	if !ok {
		l.stats.Rejected++
		return Mount{}, ErrMountMissing
	}
	mount := &l.mountRows[index]
	if mount.Status == MountRetired {
		l.stats.Rejected++
		return Mount{}, ErrMountRetired
	}

	restored := 0
	if mount.Stamina < l.cfg.MaxStamina && l.cfg.RegenPerTick > 0 {
		room := l.cfg.MaxStamina - mount.Stamina
		if ticks > room/l.cfg.RegenPerTick {
			restored = room
		} else {
			restored = ticks * l.cfg.RegenPerTick
		}
	}
	mount.Stamina += restored

	l.stats.Regenerated++
	l.stats.StaminaRestored += int64(restored)
	return *mount, nil
}

// Cooldown reports the pending cooldown of one mount. A mount whose cooldown
// already ran out is not reported.
func (l *MountStaminaLedger) Cooldown(mountID string) (CooldownRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	index, ok := l.mountByID[mountID]
	if !ok {
		return CooldownRecord{}, false
	}
	state := l.cooldowns[index]
	if state.ReadyAt == 0 || state.ReadyAt <= l.generation {
		return CooldownRecord{}, false
	}
	return CooldownRecord{
		MountID:    l.mountRows[index].MountID,
		ReadyAt:    state.ReadyAt,
		Generation: state.Generation,
	}, true
}

// Cooling reports every pending cooldown ordered by readiness and identifier.
func (l *MountStaminaLedger) Cooling() []CooldownRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	records := make([]CooldownRecord, 0, l.cdCount)
	for index := l.cdHead; index >= 0; index = l.cooldowns[index].Next {
		state := l.cooldowns[index]
		if state.ReadyAt <= l.generation {
			continue
		}
		records = append(records, CooldownRecord{
			MountID:    l.mountRows[index].MountID,
			ReadyAt:    state.ReadyAt,
			Generation: state.Generation,
		})
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].ReadyAt != records[j].ReadyAt {
			return records[i].ReadyAt < records[j].ReadyAt
		}
		return records[i].MountID < records[j].MountID
	})
	return records
}

// ReadyMounts reports every live mount whose cooldown already ran out,
// ordered by identifier.
func (l *MountStaminaLedger) ReadyMounts() []Mount {
	l.mu.Lock()
	defer l.mu.Unlock()
	ready := make([]Mount, 0, l.liveCount)
	for _, mount := range l.mountRows {
		if mount.Status == MountActive && mount.CooldownUntil <= l.generation {
			ready = append(ready, mount)
		}
	}
	sort.Slice(ready, func(i, j int) bool {
		return ready[i].MountID < ready[j].MountID
	})
	return ready
}

// Sweep clears cooldown records whose readiness is at or before the current
// generation. One pass inspects at most the configured budget (hard-capped at
// 64 records) and resumes from the previous cursor position.
func (l *MountStaminaLedger) Sweep() (SweepReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	configuredBudget := l.cfg.SweepBudget
	if configuredBudget <= 0 {
		l.stats.Rejected++
		return SweepReport{}, ErrInvalidArgument
	}
	scanBudget := configuredBudget
	if scanBudget > sweepHardLimit {
		scanBudget = sweepHardLimit
	}

	report := SweepReport{
		BudgetLeft: configuredBudget,
		Generation: l.generation,
	}
	cursor := l.cdCursor
	if cursor < 0 {
		cursor = l.cdHead
	}

	for report.Examined < scanBudget && cursor >= 0 {
		mountIndex := cursor
		next := l.cooldowns[mountIndex].Next
		report.Examined++

		if l.cooldowns[mountIndex].ReadyAt <= l.generation {
			l.removeCooldownLocked(mountIndex)
			l.mountRows[mountIndex].CooldownUntil = 0
			report.Cleared++
		}
		cursor = next
	}

	if cursor >= 0 {
		l.cdCursor = cursor
	} else {
		l.cdCursor = -1
	}

	report.Remaining = l.cdCount
	report.BudgetLeft = configuredBudget - report.Examined
	report.Generation = l.generation
	l.lastSweep = report
	l.stats.Swept++
	l.stats.Cooldowns = l.cdCount
	return report, nil
}

// LastSweep reports the outcome of the latest clearing pass.
func (l *MountStaminaLedger) LastSweep() SweepReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastSweep
}

// SetOwnerLimit overrides the live mount budget of one owner. Existing mounts
// are never retired; the new limit applies to later registrations.
func (l *MountStaminaLedger) SetOwnerLimit(ownerID string, limit int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ownerID == "" || limit <= 0 {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	l.ownerLimit[ownerID] = limit
	return nil
}

// OwnerUsage reports how many live mounts one owner holds.
func (l *MountStaminaLedger) OwnerUsage(ownerID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ownerUsage[ownerID]
}

// RetireMount retires one live mount, releases its owner budget and drops its
// pending cooldown. Retained sprint records stay readable.
func (l *MountStaminaLedger) RetireMount(mountID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if mountID == "" {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	index, ok := l.mountByID[mountID]
	if !ok {
		l.stats.Rejected++
		return ErrMountMissing
	}
	mount := &l.mountRows[index]
	if mount.Status == MountRetired {
		l.stats.Rejected++
		return ErrMountRetired
	}

	l.removeCooldownLocked(index)
	mount.Status = MountRetired
	mount.CooldownUntil = 0

	owner := mount.OwnerID
	if usage := l.ownerUsage[owner]; usage <= 1 {
		delete(l.ownerUsage, owner)
	} else {
		l.ownerUsage[owner] = usage - 1
	}
	l.liveCount--
	l.stats.Retired++
	l.stats.Mounts = l.liveCount
	return nil
}

// Stats reports the counters of the ledger.
func (l *MountStaminaLedger) Stats() MountStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stats.Generation = l.generation
	l.stats.Mounts = l.liveCount
	l.stats.Sprints = len(l.sprintRows)
	l.stats.Cooldowns = l.cdCount
	return l.stats
}

// Snapshot exports the whole ledger as opaque bytes.
func (l *MountStaminaLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snapshot := mountSnapshot{
		Version:    snapshotVersion,
		Config:     l.cfg,
		Generation: l.generation,
		MountSeq:   l.mountSeq,
		SprintSeq:  l.sprintSeq,
		Cursor:     0,
		Mounts:     append([]Mount(nil), l.mountRows...),
		Sprints:    append([]Sprint(nil), l.sprintRows...),
		Cooldowns:  make([]CooldownRecord, 0, l.cdCount),
		OwnerLimit: make(map[string]int, len(l.ownerLimit)),
		OwnerUsage: make(map[string]int, len(l.ownerUsage)),
		Stats:      l.stats,
	}
	snapshot.Stats.Generation = l.generation
	snapshot.Stats.Mounts = l.liveCount
	snapshot.Stats.Sprints = len(l.sprintRows)
	snapshot.Stats.Cooldowns = l.cdCount

	for owner, limit := range l.ownerLimit {
		snapshot.OwnerLimit[owner] = limit
	}
	for owner, usage := range l.ownerUsage {
		snapshot.OwnerUsage[owner] = usage
	}

	cursorOrdinal := -1
	ordinal := 0
	for index := l.cdHead; index >= 0; index = l.cooldowns[index].Next {
		state := l.cooldowns[index]
		snapshot.Cooldowns = append(snapshot.Cooldowns, CooldownRecord{
			MountID:    l.mountRows[index].MountID,
			ReadyAt:    state.ReadyAt,
			Generation: state.Generation,
		})
		if index == l.cdCursor {
			cursorOrdinal = ordinal
		}
		ordinal++
	}
	if cursorOrdinal >= 0 {
		// One-based position in serialized linked-list order; zero means the
		// restored scanner starts at the head.
		snapshot.Cursor = cursorOrdinal + 1
	}

	return marshalMountSnapshot(snapshot)
}

// Restore replaces the whole ledger with one opaque snapshot atomically. A
// malformed, truncated or empty payload is rejected as a whole and leaves the
// current ledger untouched.
func (l *MountStaminaLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot mountSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return fmt.Errorf("%w: decode snapshot: %v", ErrBadSnapshot, err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}

	candidate := NewMountStaminaLedger(snapshot.Config)
	if err := candidate.loadSnapshot(snapshot); err != nil {
		return err
	}

	l.cfg = candidate.cfg
	l.generation = candidate.generation
	l.mountSeq = candidate.mountSeq
	l.sprintSeq = candidate.sprintSeq
	l.mountRows = candidate.mountRows
	l.mountLinks = candidate.mountLinks
	l.mountByID = candidate.mountByID
	l.liveCount = candidate.liveCount
	l.sprintRows = candidate.sprintRows
	l.sprintByID = candidate.sprintByID
	l.sprintNextForMount = candidate.sprintNextForMount
	l.cooldowns = candidate.cooldowns
	l.cdHead = candidate.cdHead
	l.cdTail = candidate.cdTail
	l.cdCursor = candidate.cdCursor
	l.cdCount = candidate.cdCount
	l.ownerLimit = candidate.ownerLimit
	l.ownerUsage = candidate.ownerUsage
	l.lastSweep = SweepReport{}
	l.stats = candidate.stats
	return nil
}

// addCooldownLocked inserts one current cooldown at the tail of the cursor
// scan list.
func (l *MountStaminaLedger) addCooldownLocked(mountIndex int, readyAt, startedGeneration uint64) {
	state := cooldownState{
		ReadyAt:    readyAt,
		Generation: startedGeneration,
		Prev:       l.cdTail,
		Next:       -1,
	}
	l.cooldowns[mountIndex] = state
	if l.cdTail >= 0 {
		l.cooldowns[l.cdTail].Next = mountIndex
	} else {
		l.cdHead = mountIndex
	}
	l.cdTail = mountIndex
	l.cdCount++
}

// removeCooldownLocked unlinks one current cooldown and advances a cursor that
// happens to point at the removed node.
func (l *MountStaminaLedger) removeCooldownLocked(mountIndex int) {
	state := l.cooldowns[mountIndex]
	if state.ReadyAt == 0 {
		return
	}
	if state.Prev >= 0 {
		l.cooldowns[state.Prev].Next = state.Next
	} else {
		l.cdHead = state.Next
	}
	if state.Next >= 0 {
		l.cooldowns[state.Next].Prev = state.Prev
	} else {
		l.cdTail = state.Prev
	}
	if l.cdCursor == mountIndex {
		l.cdCursor = state.Next
	}
	l.cooldowns[mountIndex] = cooldownState{Prev: -1, Next: -1}
	l.cdCount--
}

// loadSnapshot validates and builds a complete candidate ledger. It never
// touches the receiver until Restore copies the candidate into place.
func (l *MountStaminaLedger) loadSnapshot(snapshot mountSnapshot) error {
	if snapshot.Version != snapshotVersion || snapshot.Generation == 0 || !validMountConfig(snapshot.Config) {
		return ErrBadSnapshot
	}

	mountViews := append([]Mount(nil), snapshot.Mounts...)
	sort.Slice(mountViews, func(i, j int) bool {
		return mountViews[i].Sequence < mountViews[j].Sequence
	})

	l.mountRows = make([]Mount, 0, len(mountViews))
	l.mountLinks = make([]mountLinkState, 0, len(mountViews))
	l.cooldowns = make([]cooldownState, 0, len(mountViews))
	l.mountByID = make(map[string]int, len(mountViews))
	ownerCounts := make(map[string]int)
	activeCount := 0
	retiredCount := 0

	for position, mount := range mountViews {
		if mount.MountID == "" || mount.OwnerID == "" || mount.SpeciesID == "" {
			return ErrBadSnapshot
		}
		if mount.Sequence != uint64(position+1) {
			return ErrBadSnapshot
		}
		if _, exists := l.mountByID[mount.MountID]; exists {
			return ErrBadSnapshot
		}
		if mount.Stamina < 0 {
			return ErrBadSnapshot
		}
		switch mount.Status {
		case MountActive:
			activeCount++
			ownerCounts[mount.OwnerID]++
		case MountRetired:
			retiredCount++
			if mount.CooldownUntil != 0 {
				return ErrBadSnapshot
			}
		default:
			return ErrBadSnapshot
		}

		index := len(l.mountRows)
		l.mountRows = append(l.mountRows, mount)
		l.mountLinks = append(l.mountLinks, mountLinkState{})
		l.cooldowns = append(l.cooldowns, cooldownState{Prev: -1, Next: -1})
		l.mountByID[mount.MountID] = index
	}
	if snapshot.MountSeq != uint64(len(mountViews)) {
		return ErrBadSnapshot
	}

	sprintViews := append([]Sprint(nil), snapshot.Sprints...)
	sort.Slice(sprintViews, func(i, j int) bool {
		return sprintViews[i].Sequence < sprintViews[j].Sequence
	})
	l.sprintRows = make([]Sprint, 0, len(sprintViews))
	l.sprintByID = make(map[string]int, len(sprintViews))
	l.sprintNextForMount = make([]uint64, 0, len(sprintViews))

	for position, sprint := range sprintViews {
		if sprint.SprintID == "" || sprint.MountID == "" || sprint.OwnerID == "" {
			return ErrBadSnapshot
		}
		if sprint.Sequence != uint64(position+1) || sprint.SprintID != fmt.Sprintf("sprint-%d", sprint.Sequence) {
			return ErrBadSnapshot
		}
		mountIndex, exists := l.mountByID[sprint.MountID]
		if !exists || sprint.OwnerID != l.mountRows[mountIndex].OwnerID {
			return ErrBadSnapshot
		}
		if _, exists := l.sprintByID[sprint.SprintID]; exists {
			return ErrBadSnapshot
		}
		if sprint.Cost <= 0 || sprint.StaminaAfter < 0 || sprint.Generation == 0 || sprint.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}

		l.sprintRows = append(l.sprintRows, sprint)
		l.sprintByID[sprint.SprintID] = position
		l.sprintNextForMount = append(l.sprintNextForMount, 0)

		links := &l.mountLinks[mountIndex]
		sequence := sprint.Sequence
		if links.SprintTail == 0 {
			links.SprintHead = sequence
			links.SprintTail = sequence
		} else {
			l.sprintNextForMount[links.SprintTail-1] = sequence
			links.SprintTail = sequence
		}
	}
	if snapshot.SprintSeq != uint64(len(sprintViews)) {
		return ErrBadSnapshot
	}

	l.cdHead = -1
	l.cdTail = -1
	l.cdCursor = -1
	l.cdCount = 0
	cooldownNodes := make([]int, 0, len(snapshot.Cooldowns))
	seenCooldowns := make(map[string]struct{}, len(snapshot.Cooldowns))
	for _, record := range snapshot.Cooldowns {
		if record.MountID == "" || record.ReadyAt == 0 || record.Generation == 0 || record.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}
		mountIndex, exists := l.mountByID[record.MountID]
		if !exists {
			return ErrBadSnapshot
		}
		if _, duplicate := seenCooldowns[record.MountID]; duplicate {
			return ErrBadSnapshot
		}
		seenCooldowns[record.MountID] = struct{}{}
		if l.mountRows[mountIndex].Status != MountActive || l.mountRows[mountIndex].CooldownUntil != record.ReadyAt {
			return ErrBadSnapshot
		}

		previous := l.cdTail
		l.cooldowns[mountIndex] = cooldownState{
			ReadyAt:    record.ReadyAt,
			Generation: record.Generation,
			Prev:       previous,
			Next:       -1,
		}
		if previous >= 0 {
			l.cooldowns[previous].Next = mountIndex
		} else {
			l.cdHead = mountIndex
		}
		l.cdTail = mountIndex
		l.cdCount++
		cooldownNodes = append(cooldownNodes, mountIndex)
	}

	for mountIndex, mount := range l.mountRows {
		state := l.cooldowns[mountIndex]
		if mount.CooldownUntil != 0 && state.ReadyAt != mount.CooldownUntil {
			return ErrBadSnapshot
		}
		if mount.CooldownUntil == 0 && state.ReadyAt != 0 {
			return ErrBadSnapshot
		}
	}

	if snapshot.Cursor < 0 || snapshot.Cursor > len(snapshot.Cooldowns) {
		return ErrBadSnapshot
	}
	if snapshot.Cursor > 0 {
		l.cdCursor = cooldownNodes[snapshot.Cursor-1]
	}

	l.ownerLimit = make(map[string]int, len(snapshot.OwnerLimit))
	for owner, limit := range snapshot.OwnerLimit {
		if owner == "" || limit <= 0 {
			return ErrBadSnapshot
		}
		l.ownerLimit[owner] = limit
	}
	l.ownerUsage = make(map[string]int, len(ownerCounts))
	for owner, usage := range ownerCounts {
		l.ownerUsage[owner] = usage
	}
	if !sameIntMap(snapshot.OwnerUsage, l.ownerUsage) {
		return ErrBadSnapshot
	}

	stats := snapshot.Stats
	if stats.Generation != snapshot.Generation ||
		stats.Mounts != activeCount ||
		stats.Sprints != len(sprintViews) ||
		stats.Cooldowns != len(snapshot.Cooldowns) ||
		stats.Registered != int64(snapshot.MountSeq) ||
		stats.Sprinted != int64(snapshot.SprintSeq) ||
		stats.Retired != int64(retiredCount) ||
		stats.Rejected < 0 || stats.Regenerated < 0 || stats.Swept < 0 || stats.StaminaRestored < 0 {
		return ErrBadSnapshot
	}

	l.generation = snapshot.Generation
	l.mountSeq = snapshot.MountSeq
	l.sprintSeq = snapshot.SprintSeq
	l.liveCount = activeCount
	l.stats = stats
	return nil
}

func sameIntMap(left, right map[string]int) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

// mountSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the private cooldown order or cursor.
type mountSnapshot struct {
	Version    int
	Config     MountConfig
	Generation uint64
	MountSeq   uint64
	SprintSeq  uint64
	Cursor     int
	Mounts     []Mount
	Sprints    []Sprint
	Cooldowns  []CooldownRecord
	OwnerLimit map[string]int
	OwnerUsage map[string]int
	Stats      MountStats
}

// validMountConfig reports whether the bounds are usable.
func validMountConfig(cfg MountConfig) bool {
	return cfg.MaxMounts > 0 &&
		cfg.MaxStamina > 0 &&
		cfg.SprintCost > 0 &&
		cfg.SprintCooldown > 0 &&
		cfg.RegenPerTick > 0 &&
		cfg.MaxMountsPerOwner > 0 &&
		cfg.SweepBudget > 0
}

// marshalMountSnapshot encodes a snapshot.
func marshalMountSnapshot(snap mountSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
