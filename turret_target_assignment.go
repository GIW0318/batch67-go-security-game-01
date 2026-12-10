package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the turret target board.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrTurretUnknown     = errors.New("turret is not registered")
	ErrTurretExists      = errors.New("turret is already registered")
	ErrTurretLimit       = errors.New("turret capacity reached")
	ErrTargetUnknown     = errors.New("target is not registered")
	ErrTargetExists      = errors.New("target is already registered")
	ErrTargetLimit       = errors.New("target capacity reached")
	ErrTargetDead        = errors.New("target is already dead")
	ErrTargetOutOfSector = errors.New("target is outside the turret sector")
	ErrTargetAssigned    = errors.New("target is already assigned")
	ErrNoTarget          = errors.New("no target is available in the sector")
	ErrNotAssigned       = errors.New("turret has no assigned target")
	ErrBadSnapshot       = errors.New("malformed snapshot")
	ErrInvariant         = errors.New("board invariant violated")
)

const (
	snapshotMagic   = "gsb-batch67-go-game-turret-target-assignment/1"
	snapshotVersion = 1
)

// TurretConfig bounds one turret target board.
type TurretConfig struct {
	MaxTurrets  int
	MaxTargets  int
	EvictBudget int
}

// TurretView reports one registered turret. Generation starts at 1 and advances
// when the turret is rebuilt.
type TurretView struct {
	TurretID   string
	Sector     string
	TargetID   string
	Generation uint64
	Revision   uint64
}

// TargetView reports one registered target. Dead targets stay in the table
// until an eviction pass removes them.
type TargetView struct {
	TargetID   string
	Sector     string
	Priority   int
	Alive      bool
	AssignedTo string
	Revision   uint64
}

// Assignment is the outcome of one accepted target assignment.
type Assignment struct {
	TurretID         string
	TargetID         string
	Sector           string
	Priority         int
	TurretGeneration uint64
	Revision         uint64
}

// EvictReport is the outcome of one bounded eviction pass.
type EvictReport struct {
	Examined   int
	Evicted    int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// TurretStats counts the activity of one board.
type TurretStats struct {
	Turrets     int
	Targets     int
	Alive       int
	Assigned    int
	Assigns     int64
	AutoAssigns int64
	Releases    int64
	Moves       int64
	Kills       int64
	Rebuilds    int64
	Evictions   int64
	Rejected    int64
	Generation  uint64
	Revision    uint64
}

type turretRecord struct {
	id               string
	sector           string
	generation       uint64
	targetID         string
	revision         uint64
	autoTierPriority int
	autoLastID       string
}

type targetRecord struct {
	id         string
	sector     string
	priority   int
	alive      bool
	assignedTo string
	revision   uint64
}

type sectorIndex struct {
	ids        []string
	candidates []string
}

type snapshotData struct {
	Magic       string       `json:"magic"`
	Version     int          `json:"version"`
	Config      TurretConfig `json:"config"`
	Generation  uint64       `json:"generation"`
	Revision    uint64       `json:"revision"`
	EvictCursor int          `json:"evict_cursor"`
	Stats       TurretStats  `json:"stats"`
	Turrets     []TurretView `json:"turrets"`
	Targets     []TargetView `json:"targets"`
}

// TurretTargetBoard is the single arbitrator for turrets, targets, sectors,
// priorities, assignments, indexes, generations and revisions.
type TurretTargetBoard struct {
	cfg TurretConfig

	mu          sync.Mutex
	generation  uint64
	revision    uint64
	turrets     map[string]*turretRecord
	targets     map[string]*targetRecord
	targetOrder []string
	aliveOrder  []string
	sectors     map[string]*sectorIndex
	evictAt     int
	stats       TurretStats
}

// NewTurretTargetBoard builds an empty board. Generation starts at 1 and
// revision starts at 0.
func NewTurretTargetBoard(cfg TurretConfig) *TurretTargetBoard {
	return &TurretTargetBoard{
		cfg:        cfg,
		generation: 1,
		turrets:    make(map[string]*turretRecord),
		targets:    make(map[string]*targetRecord),
		sectors:    make(map[string]*sectorIndex),
		stats:      TurretStats{Generation: 1},
	}
}

func validConfig(cfg TurretConfig) bool {
	return cfg.MaxTurrets > 0 && cfg.MaxTargets > 0 && cfg.EvictBudget > 0
}

func insertStringAt(values []string, index int, value string) []string {
	values = append(values, "")
	copy(values[index+1:], values[index:])
	values[index] = value
	return values
}

func insertSortedString(values []string, value string) []string {
	return insertStringAt(values, sort.SearchStrings(values, value), value)
}

func removeStringAt(values []string, index int) []string {
	return append(values[:index], values[index+1:]...)
}

func removeSortedString(values []string, value string) []string {
	index := sort.SearchStrings(values, value)
	if index == len(values) || values[index] != value {
		return values
	}
	return removeStringAt(values, index)
}

func equalStringSlices(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func sortedUniqueStrings(values []string) bool {
	for index := 1; index < len(values); index++ {
		if values[index-1] >= values[index] {
			return false
		}
	}
	return true
}

func (t *turretRecord) view() TurretView {
	return TurretView{TurretID: t.id, Sector: t.sector, TargetID: t.targetID, Generation: t.generation, Revision: t.revision}
}

func (t *targetRecord) view() TargetView {
	return TargetView{TargetID: t.id, Sector: t.sector, Priority: t.priority, Alive: t.alive, AssignedTo: t.assignedTo, Revision: t.revision}
}

func (b *TurretTargetBoard) syncStatsLocked() {
	b.stats.Generation = b.generation
	b.stats.Revision = b.revision
}

func (b *TurretTargetBoard) advanceRevisionLocked() uint64 {
	b.revision++
	b.syncStatsLocked()
	return b.revision
}

// Config returns the active bounds.
func (b *TurretTargetBoard) Config() TurretConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation returns the board-wide rebuild generation.
func (b *TurretTargetBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision returns the current shared revision.
func (b *TurretTargetBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the activity and gauge counters.
func (b *TurretTargetBoard) Stats() TurretStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.syncStatsLocked()
	return b.stats
}

// Turret returns one registered turret.
func (b *TurretTargetBoard) Turret(turretID string) (TurretView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	turret := b.turrets[turretID]
	if turret == nil {
		return TurretView{}, false
	}
	return turret.view(), true
}

// Turrets returns all turrets in ascending identifier order.
func (b *TurretTargetBoard) Turrets() []TurretView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.turrets))
	for turretID := range b.turrets {
		ids = append(ids, turretID)
	}
	sort.Strings(ids)
	views := make([]TurretView, 0, len(ids))
	for _, turretID := range ids {
		views = append(views, b.turrets[turretID].view())
	}
	return views
}

// Target returns one registered target, including dead targets.
func (b *TurretTargetBoard) Target(targetID string) (TargetView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.targets[targetID]
	if target == nil {
		return TargetView{}, false
	}
	return target.view(), true
}

// Targets returns all registered targets in ascending identifier order.
func (b *TurretTargetBoard) Targets() []TargetView {
	b.mu.Lock()
	defer b.mu.Unlock()
	views := make([]TargetView, 0, len(b.targetOrder))
	for _, targetID := range b.targetOrder {
		if target := b.targets[targetID]; target != nil {
			views = append(views, target.view())
		}
	}
	return views
}

// Alive returns all live target IDs in ascending order.
func (b *TurretTargetBoard) Alive() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]string, len(b.aliveOrder))
	copy(result, b.aliveOrder)
	return result
}

// TargetsInSector returns all live targets in a sector by ascending ID.
func (b *TurretTargetBoard) TargetsInSector(sector string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	index := b.sectors[sector]
	if index == nil {
		return []string{}
	}
	result := make([]string, len(index.ids))
	copy(result, index.ids)
	return result
}

// TargetOf returns the valid current target of a turret.
func (b *TurretTargetBoard) TargetOf(turretID string) (TargetView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	turret := b.turrets[turretID]
	if turret == nil || turret.targetID == "" {
		return TargetView{}, false
	}
	target := b.targets[turret.targetID]
	if target == nil || !target.alive || target.sector != turret.sector || target.assignedTo != turret.id {
		return TargetView{}, false
	}
	return target.view(), true
}

// AssignedCount returns the number of turrets currently holding a target.
func (b *TurretTargetBoard) AssignedCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats.Assigned
}

// EvictPending returns the number of dead records still in the table.
func (b *TurretTargetBoard) EvictPending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats.Targets - b.stats.Alive
}

func (b *TurretTargetBoard) sectorIndexLocked(sector string) *sectorIndex {
	index := b.sectors[sector]
	if index == nil {
		index = &sectorIndex{}
		b.sectors[sector] = index
	}
	return index
}

func (b *TurretTargetBoard) candidateLess(leftID, rightID string) bool {
	left := b.targets[leftID]
	right := b.targets[rightID]
	if left == nil || right == nil {
		return leftID < rightID
	}
	if left.priority != right.priority {
		return left.priority > right.priority
	}
	return leftID < rightID
}

// selectAutoTargetLocked returns the turret's deterministic automatic choice.
// The ranked head is always the highest priority tier and, inside that tier,
// the smallest identifier. Once a released automatic choice has established
// a tier position, the next sweep step uses the highest lower priority tier;
// when no lower tier exists, the sequence wraps to the ranked head.
func (b *TurretTargetBoard) selectAutoTargetLocked(turret *turretRecord) *targetRecord {
	index := b.sectors[turret.sector]
	if index == nil || len(index.candidates) == 0 {
		return nil
	}

	best := b.targets[index.candidates[0]]
	if best == nil || !best.alive || best.assignedTo != "" || best.sector != turret.sector {
		return nil
	}

	if turret.autoTierPriority <= 0 || turret.autoLastID == "" {
		return best
	}
	cursor := b.targets[turret.autoLastID]
	if cursor == nil || !cursor.alive || cursor.sector != turret.sector || cursor.assignedTo != "" {
		return best
	}

	position := sort.Search(len(index.candidates), func(position int) bool {
		candidate := b.targets[index.candidates[position]]
		return candidate == nil || candidate.priority < turret.autoTierPriority
	})
	if position >= len(index.candidates) {
		return best
	}
	selected := b.targets[index.candidates[position]]
	if selected == nil || !selected.alive || selected.assignedTo != "" || selected.sector != turret.sector {
		return best
	}
	return selected
}

func (b *TurretTargetBoard) insertCandidateLocked(index *sectorIndex, targetID string) {
	if index == nil {
		return
	}
	position := sort.Search(len(index.candidates), func(position int) bool {
		return !b.candidateLess(index.candidates[position], targetID)
	})
	index.candidates = insertStringAt(index.candidates, position, targetID)
}

func (b *TurretTargetBoard) removeCandidateLocked(index *sectorIndex, targetID string) {
	if index == nil {
		return
	}
	position := sort.Search(len(index.candidates), func(position int) bool {
		return !b.candidateLess(index.candidates[position], targetID)
	})
	if position < len(index.candidates) && index.candidates[position] == targetID {
		index.candidates = removeStringAt(index.candidates, position)
	}
}

func (b *TurretTargetBoard) clearTurretAssignmentLocked(turret *turretRecord, revision uint64) *targetRecord {
	targetID := turret.targetID
	turret.targetID = ""
	turret.revision = revision
	if targetID == "" {
		return nil
	}
	target := b.targets[targetID]
	if target != nil {
		target.assignedTo = ""
		target.revision = revision
	}
	b.stats.Assigned--
	return target
}

func (b *TurretTargetBoard) attachTargetLocked(turret *turretRecord, target *targetRecord, revision uint64) {
	target.assignedTo = turret.id
	target.revision = revision
	turret.targetID = target.id
	turret.revision = revision
	b.removeCandidateLocked(b.sectors[target.sector], target.id)
	b.stats.Assigned++
}

// Configure replaces bounds and advances the revision when valid. Existing
// records are preserved even when the new bounds are smaller.
func (b *TurretTargetBoard) Configure(cfg TurretConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validConfig(cfg) {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	b.cfg = cfg
	b.advanceRevisionLocked()
	return nil
}

// AddTurret registers a generation-one turret without a target.
func (b *TurretTargetBoard) AddTurret(turretID, sector string) (TurretView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if turretID == "" || sector == "" {
		b.stats.Rejected++
		return TurretView{}, ErrInvalidArgument
	}
	if _, exists := b.turrets[turretID]; exists {
		b.stats.Rejected++
		return TurretView{}, ErrTurretExists
	}
	if len(b.turrets) >= b.cfg.MaxTurrets {
		b.stats.Rejected++
		return TurretView{}, ErrTurretLimit
	}
	revision := b.advanceRevisionLocked()
	turret := &turretRecord{id: turretID, sector: sector, generation: 1, revision: revision}
	b.turrets[turretID] = turret
	b.stats.Turrets = len(b.turrets)
	return turret.view(), nil
}

// RemoveTurret removes a turret and returns its current target to the pool.
func (b *TurretTargetBoard) RemoveTurret(turretID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	turret := b.turrets[turretID]
	if turret == nil {
		b.stats.Rejected++
		return ErrTurretUnknown
	}
	revision := b.advanceRevisionLocked()
	if target := b.clearTurretAssignmentLocked(turret, revision); target != nil {
		b.insertCandidateLocked(b.sectors[target.sector], target.id)
	}
	delete(b.turrets, turretID)
	b.stats.Turrets = len(b.turrets)
	return nil
}

// RebuildTurret advances both generations and clears the old assignment.
func (b *TurretTargetBoard) RebuildTurret(turretID string) (TurretView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	turret := b.turrets[turretID]
	if turret == nil {
		b.stats.Rejected++
		return TurretView{}, ErrTurretUnknown
	}
	revision := b.advanceRevisionLocked()
	b.generation++
	b.syncStatsLocked()
	turret.generation++
	if target := b.clearTurretAssignmentLocked(turret, revision); target != nil {
		b.insertCandidateLocked(b.sectors[target.sector], target.id)
	}
	turret.autoTierPriority = 0
	turret.autoLastID = ""
	b.stats.Rebuilds++
	return turret.view(), nil
}

// AddTarget registers a live, unassigned target.
func (b *TurretTargetBoard) AddTarget(targetID, sector string, priority int) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if targetID == "" || sector == "" || priority <= 0 {
		b.stats.Rejected++
		return TargetView{}, ErrInvalidArgument
	}
	if _, exists := b.targets[targetID]; exists {
		b.stats.Rejected++
		return TargetView{}, ErrTargetExists
	}
	if len(b.targets) >= b.cfg.MaxTargets {
		b.stats.Rejected++
		return TargetView{}, ErrTargetLimit
	}
	revision := b.advanceRevisionLocked()
	target := &targetRecord{id: targetID, sector: sector, priority: priority, alive: true, revision: revision}
	b.targets[targetID] = target

	orderPosition := sort.SearchStrings(b.targetOrder, targetID)
	b.targetOrder = insertStringAt(b.targetOrder, orderPosition, targetID)
	if orderPosition < b.evictAt {
		b.evictAt++
	}
	b.aliveOrder = insertSortedString(b.aliveOrder, targetID)

	index := b.sectorIndexLocked(sector)
	index.ids = insertSortedString(index.ids, targetID)
	b.insertCandidateLocked(index, targetID)

	b.stats.Targets = len(b.targets)
	b.stats.Alive++
	return target.view(), nil
}

// Move changes a live target's sector and immediately invalidates an
// assignment to a turret in the old sector.
func (b *TurretTargetBoard) Move(targetID, sector string) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sector == "" {
		b.stats.Rejected++
		return TargetView{}, ErrInvalidArgument
	}
	target := b.targets[targetID]
	if target == nil {
		b.stats.Rejected++
		return TargetView{}, ErrTargetUnknown
	}
	if !target.alive {
		b.stats.Rejected++
		return TargetView{}, ErrTargetDead
	}

	revision := b.advanceRevisionLocked()
	oldSector := target.sector
	if sector != oldSector {
		if target.assignedTo != "" {
			if turret := b.turrets[target.assignedTo]; turret != nil {
				b.clearTurretAssignmentLocked(turret, revision)
			} else {
				target.assignedTo = ""
				b.stats.Assigned--
			}
		}

		oldIndex := b.sectors[oldSector]
		if oldIndex != nil {
			oldIndex.ids = removeSortedString(oldIndex.ids, target.id)
			b.removeCandidateLocked(oldIndex, target.id)
			if len(oldIndex.ids) == 0 {
				delete(b.sectors, oldSector)
			}
		}

		target.sector = sector
		target.revision = revision
		newIndex := b.sectorIndexLocked(sector)
		newIndex.ids = insertSortedString(newIndex.ids, target.id)
		b.insertCandidateLocked(newIndex, target.id)
	} else {
		target.revision = revision
	}
	b.stats.Moves++
	return target.view(), nil
}

// Kill marks a live target dead and removes it from all live indexes. The
// record remains until bounded eviction.
func (b *TurretTargetBoard) Kill(targetID string) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.targets[targetID]
	if target == nil {
		b.stats.Rejected++
		return TargetView{}, ErrTargetUnknown
	}
	if !target.alive {
		b.stats.Rejected++
		return TargetView{}, ErrTargetDead
	}

	revision := b.advanceRevisionLocked()
	target.alive = false
	target.revision = revision
	if target.assignedTo != "" {
		if turret := b.turrets[target.assignedTo]; turret != nil {
			b.clearTurretAssignmentLocked(turret, revision)
		} else {
			target.assignedTo = ""
			b.stats.Assigned--
		}
	}

	b.aliveOrder = removeSortedString(b.aliveOrder, target.id)
	index := b.sectors[target.sector]
	if index != nil {
		index.ids = removeSortedString(index.ids, target.id)
		b.removeCandidateLocked(index, target.id)
		if len(index.ids) == 0 {
			delete(b.sectors, target.sector)
		}
	}

	b.stats.Alive--
	b.stats.Kills++
	return target.view(), nil
}

// SetPriority changes the priority of a live target and reorders its
// candidate index.
func (b *TurretTargetBoard) SetPriority(targetID string, priority int) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if priority <= 0 {
		b.stats.Rejected++
		return TargetView{}, ErrInvalidArgument
	}
	target := b.targets[targetID]
	if target == nil {
		b.stats.Rejected++
		return TargetView{}, ErrTargetUnknown
	}
	if !target.alive {
		b.stats.Rejected++
		return TargetView{}, ErrTargetDead
	}

	revision := b.advanceRevisionLocked()
	if target.priority != priority && target.assignedTo == "" {
		index := b.sectors[target.sector]
		b.removeCandidateLocked(index, target.id)
		target.priority = priority
		target.revision = revision
		b.insertCandidateLocked(index, target.id)
	} else {
		target.priority = priority
		target.revision = revision
	}
	return target.view(), nil
}

// Assign validates and binds one named target. A turret's previous target is
// returned to the candidate pool only after the new assignment is valid.
func (b *TurretTargetBoard) Assign(turretID, targetID string) (Assignment, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	turret := b.turrets[turretID]
	if turret == nil {
		b.stats.Rejected++
		return Assignment{}, ErrTurretUnknown
	}
	target := b.targets[targetID]
	if target == nil {
		b.stats.Rejected++
		return Assignment{}, ErrTargetUnknown
	}
	if !target.alive {
		b.stats.Rejected++
		return Assignment{}, ErrTargetDead
	}
	if target.sector != turret.sector {
		b.stats.Rejected++
		return Assignment{}, ErrTargetOutOfSector
	}
	if target.assignedTo != "" {
		b.stats.Rejected++
		return Assignment{}, ErrTargetAssigned
	}

	revision := b.advanceRevisionLocked()
	if turret.targetID != "" {
		if previous := b.clearTurretAssignmentLocked(turret, revision); previous != nil {
			b.insertCandidateLocked(b.sectors[previous.sector], previous.id)
		}
	}
	b.attachTargetLocked(turret, target, revision)
	turret.autoTierPriority = 0
	turret.autoLastID = ""
	b.stats.Assigns++
	return Assignment{TurretID: turret.id, TargetID: target.id, Sector: target.sector, Priority: target.priority, TurretGeneration: turret.generation, Revision: revision}, nil
}

// AssignNext advances one turret through its deterministic priority sequence.
// Each choice takes the highest available priority tier and the smallest ID
// in that tier. Releasing an automatic choice allows the next call to move to
// the next lower tier; after the lowest tier the sequence wraps. Explicit
// assignment and turret rebuild restart the sequence at the ranked head.
func (b *TurretTargetBoard) AssignNext(turretID string) (Assignment, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	turret := b.turrets[turretID]
	if turret == nil {
		b.stats.Rejected++
		return Assignment{}, ErrTurretUnknown
	}
	target := b.selectAutoTargetLocked(turret)
	if target == nil {
		b.stats.Rejected++
		return Assignment{}, ErrNoTarget
	}
	if target == nil || !target.alive || target.assignedTo != "" || target.sector != turret.sector {
		b.stats.Rejected++
		return Assignment{}, ErrNoTarget
	}

	revision := b.advanceRevisionLocked()
	if turret.targetID != "" {
		if previous := b.clearTurretAssignmentLocked(turret, revision); previous != nil {
			b.insertCandidateLocked(b.sectors[previous.sector], previous.id)
		}
	}
	b.attachTargetLocked(turret, target, revision)
	turret.autoTierPriority = target.priority
	turret.autoLastID = target.id
	b.stats.AutoAssigns++
	return Assignment{TurretID: turret.id, TargetID: target.id, Sector: target.sector, Priority: target.priority, TurretGeneration: turret.generation, Revision: revision}, nil
}

// Release clears a turret's current assignment and returns the target to the
// candidate index.
func (b *TurretTargetBoard) Release(turretID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	turret := b.turrets[turretID]
	if turret == nil {
		b.stats.Rejected++
		return ErrTurretUnknown
	}
	if turret.targetID == "" {
		b.stats.Rejected++
		return ErrNotAssigned
	}
	revision := b.advanceRevisionLocked()
	if target := b.clearTurretAssignmentLocked(turret, revision); target != nil {
		b.insertCandidateLocked(b.sectors[target.sector], target.id)
	}
	b.stats.Releases++
	return nil
}

// Evict performs one bounded ascending-identifier sweep and removes dead
// records inspected in the current budget window.
func (b *TurretTargetBoard) Evict() (EvictReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.EvictBudget
	if budget < 0 {
		budget = 0
	}
	report := EvictReport{Generation: b.generation, BudgetLeft: budget}
	order := b.targetOrder
	if len(order) == 0 {
		b.evictAt = 0
		report.Remaining = b.stats.Targets - b.stats.Alive
		return report, nil
	}

	start := b.evictAt
	if start < 0 || start > len(order) {
		start = 0
		b.evictAt = 0
	}
	if start == len(order) {
		start = 0
		b.evictAt = 0
	}
	end := start + budget
	if end > len(order) {
		end = len(order)
	}

	examined := end - start
	deadIDs := make([]string, 0, examined)
	keptAlive := 0
	for position := start; position < end; position++ {
		targetID := order[position]
		target := b.targets[targetID]
		if target == nil {
			continue
		}
		if target.alive {
			order[start+keptAlive] = targetID
			keptAlive++
		} else {
			deadIDs = append(deadIDs, targetID)
		}
	}

	removed := len(deadIDs)
	if removed > 0 {
		destination := start + keptAlive
		copy(order[destination:], order[end:])
		b.targetOrder = order[:len(order)-removed]
		for _, targetID := range deadIDs {
			delete(b.targets, targetID)
			b.stats.Targets--
			b.stats.Evictions++
		}
		b.advanceRevisionLocked()
	}

	if end == len(order) {
		b.evictAt = 0
	} else {
		b.evictAt = start + keptAlive
	}

	report.Examined = examined
	report.Evicted = removed
	report.Remaining = b.stats.Targets - b.stats.Alive
	report.BudgetLeft = budget - examined
	return report, nil
}

func (b *TurretTargetBoard) rebuildIndexesLocked() error {
	b.targetOrder = make([]string, 0, len(b.targets))
	b.aliveOrder = make([]string, 0)
	b.sectors = make(map[string]*sectorIndex)

	for targetID, target := range b.targets {
		if target.id != targetID {
			return fmt.Errorf("%w: target map key %q does not match record id %q", ErrInvariant, targetID, target.id)
		}
		b.targetOrder = append(b.targetOrder, targetID)
		if !target.alive {
			continue
		}
		b.aliveOrder = append(b.aliveOrder, targetID)
		index := b.sectors[target.sector]
		if index == nil {
			index = &sectorIndex{}
			b.sectors[target.sector] = index
		}
		index.ids = append(index.ids, targetID)
		if target.assignedTo == "" {
			index.candidates = append(index.candidates, targetID)
		}
	}

	sort.Strings(b.targetOrder)
	sort.Strings(b.aliveOrder)
	for _, index := range b.sectors {
		sort.Strings(index.ids)
		sort.Slice(index.candidates, func(left, right int) bool {
			return b.candidateLess(index.candidates[left], index.candidates[right])
		})
	}
	return nil
}

// Validate cross-checks the table, assignment links, alive index, sector
// indexes, cursor and counters.
func (b *TurretTargetBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.validateLocked()
}

func (b *TurretTargetBoard) validateLocked() error {
	if !validConfig(b.cfg) {
		return fmt.Errorf("%w: invalid configuration", ErrInvariant)
	}
	if b.generation == 0 || b.stats.Generation != b.generation || b.stats.Revision != b.revision {
		return fmt.Errorf("%w: generation or revision counters do not match", ErrInvariant)
	}
	if b.stats.Turrets != len(b.turrets) || b.stats.Targets != len(b.targets) {
		return fmt.Errorf("%w: table count counter mismatch", ErrInvariant)
	}

	turretAssigned := 0
	for turretID, turret := range b.turrets {
		if turret.id != turretID || turret.sector == "" || turret.generation == 0 || turret.revision > b.revision {
			return fmt.Errorf("%w: malformed turret record %q", ErrInvariant, turretID)
		}
		if turret.targetID == "" {
			continue
		}
		target := b.targets[turret.targetID]
		if target == nil {
			return fmt.Errorf("%w: turret %q points at missing target %q", ErrInvariant, turretID, turret.targetID)
		}
		if !target.alive || target.sector != turret.sector || target.assignedTo != turret.id {
			return fmt.Errorf("%w: turret %q target %q is not valid", ErrInvariant, turretID, turret.targetID)
		}
		turretAssigned++
	}

	aliveCount := 0
	targetAssigned := 0
	expectedSectorIDs := make(map[string][]string)
	for targetID, target := range b.targets {
		if target.id != targetID || target.sector == "" || target.priority <= 0 || target.revision > b.revision {
			return fmt.Errorf("%w: malformed target record %q", ErrInvariant, targetID)
		}
		if target.alive {
			aliveCount++
			expectedSectorIDs[target.sector] = append(expectedSectorIDs[target.sector], targetID)
		}
		if target.assignedTo != "" {
			targetAssigned++
			turret := b.turrets[target.assignedTo]
			if turret == nil || turret.targetID != target.id {
				return fmt.Errorf("%w: target %q assignment does not point back", ErrInvariant, targetID)
			}
			if !target.alive || target.sector != turret.sector {
				return fmt.Errorf("%w: target %q assignment is outside its sector", ErrInvariant, targetID)
			}
		}
	}

	if b.stats.Alive != aliveCount || b.stats.Assigned != turretAssigned || turretAssigned != targetAssigned {
		return fmt.Errorf("%w: alive or assigned counter mismatch", ErrInvariant)
	}
	if !sortedUniqueStrings(b.targetOrder) || len(b.targetOrder) != len(b.targets) {
		return fmt.Errorf("%w: global target order is invalid", ErrInvariant)
	}
	for _, targetID := range b.targetOrder {
		if _, ok := b.targets[targetID]; !ok {
			return fmt.Errorf("%w: target order contains missing target %q", ErrInvariant, targetID)
		}
	}

	expectedAlive := make([]string, 0, aliveCount)
	for targetID, target := range b.targets {
		if target.alive {
			expectedAlive = append(expectedAlive, targetID)
		}
	}
	sort.Strings(expectedAlive)
	if !equalStringSlices(b.aliveOrder, expectedAlive) {
		return fmt.Errorf("%w: alive index does not match target table", ErrInvariant)
	}

	if len(b.sectors) != len(expectedSectorIDs) {
		return fmt.Errorf("%w: sector index map size mismatch", ErrInvariant)
	}
	for sector, expectedIDs := range expectedSectorIDs {
		sort.Strings(expectedIDs)
		index := b.sectors[sector]
		if index == nil || !sortedUniqueStrings(index.ids) || !equalStringSlices(index.ids, expectedIDs) {
			return fmt.Errorf("%w: sector %q roster does not match target table", ErrInvariant, sector)
		}
		expectedCandidates := make([]string, 0, len(expectedIDs))
		for _, targetID := range expectedIDs {
			if b.targets[targetID].assignedTo == "" {
				expectedCandidates = append(expectedCandidates, targetID)
			}
		}
		sort.Slice(expectedCandidates, func(left, right int) bool {
			return b.candidateLess(expectedCandidates[left], expectedCandidates[right])
		})
		if len(index.candidates) != len(expectedCandidates) {
			return fmt.Errorf("%w: sector %q candidate count mismatch", ErrInvariant, sector)
		}
		for position, targetID := range index.candidates {
			target := b.targets[targetID]
			if target == nil || !target.alive || target.sector != sector || target.assignedTo != "" {
				return fmt.Errorf("%w: sector %q candidate %q is invalid", ErrInvariant, sector, targetID)
			}
			if position > 0 && !b.candidateLess(index.candidates[position-1], targetID) {
				return fmt.Errorf("%w: sector %q candidate order is invalid", ErrInvariant, sector)
			}
		}
		if !equalStringSlices(index.candidates, expectedCandidates) {
			return fmt.Errorf("%w: sector %q candidate index does not match facts", ErrInvariant, sector)
		}
	}
	for sector := range b.sectors {
		if _, ok := expectedSectorIDs[sector]; !ok {
			return fmt.Errorf("%w: sector index for %q has no live targets", ErrInvariant, sector)
		}
	}
	if b.evictAt < 0 || b.evictAt > len(b.targetOrder) {
		return fmt.Errorf("%w: eviction cursor is out of range", ErrInvariant)
	}
	return nil
}

// Snapshot exports an opaque, versioned, complete board payload.
func (b *TurretTargetBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.syncStatsLocked()

	turretIDs := make([]string, 0, len(b.turrets))
	for turretID := range b.turrets {
		turretIDs = append(turretIDs, turretID)
	}
	sort.Strings(turretIDs)
	turrets := make([]TurretView, 0, len(turretIDs))
	for _, turretID := range turretIDs {
		turrets = append(turrets, b.turrets[turretID].view())
	}

	targets := make([]TargetView, 0, len(b.targetOrder))
	for _, targetID := range b.targetOrder {
		if target := b.targets[targetID]; target != nil {
			targets = append(targets, target.view())
		}
	}

	payload := snapshotData{
		Magic:       snapshotMagic,
		Version:     snapshotVersion,
		Config:      b.cfg,
		Generation:  b.generation,
		Revision:    b.revision,
		EvictCursor: b.evictAt,
		Stats:       b.stats,
		Turrets:     turrets,
		Targets:     targets,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode turret board snapshot: %w", err)
	}
	return data, nil
}

// Restore atomically replaces the board from a snapshot. Malformed payloads
// return ErrBadSnapshot and leave the receiver unchanged. Indexes are rebuilt
// from the restored target and assignment facts.
func (b *TurretTargetBoard) Restore(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	var payload snapshotData
	if err := json.Unmarshal(data, &payload); err != nil || payload.Magic != snapshotMagic || payload.Version != snapshotVersion {
		return fmt.Errorf("%w: invalid snapshot encoding", ErrBadSnapshot)
	}
	if !validConfig(payload.Config) || payload.Generation == 0 {
		return fmt.Errorf("%w: invalid snapshot bounds or generation", ErrBadSnapshot)
	}

	restored := &TurretTargetBoard{
		cfg:        payload.Config,
		generation: payload.Generation,
		revision:   payload.Revision,
		turrets:    make(map[string]*turretRecord, len(payload.Turrets)),
		targets:    make(map[string]*targetRecord, len(payload.Targets)),
		sectors:    make(map[string]*sectorIndex),
		evictAt:    payload.EvictCursor,
		stats:      payload.Stats,
	}

	for _, view := range payload.Turrets {
		if view.TurretID == "" || view.Sector == "" || view.Generation == 0 {
			return fmt.Errorf("%w: malformed turret snapshot record", ErrBadSnapshot)
		}
		if _, exists := restored.turrets[view.TurretID]; exists {
			return fmt.Errorf("%w: duplicate turret in snapshot", ErrBadSnapshot)
		}
		restored.turrets[view.TurretID] = &turretRecord{
			id: view.TurretID, sector: view.Sector, generation: view.Generation,
			targetID: view.TargetID, revision: view.Revision,
		}
	}

	for _, view := range payload.Targets {
		if view.TargetID == "" || view.Sector == "" || view.Priority <= 0 {
			return fmt.Errorf("%w: malformed target snapshot record", ErrBadSnapshot)
		}
		if _, exists := restored.targets[view.TargetID]; exists {
			return fmt.Errorf("%w: duplicate target in snapshot", ErrBadSnapshot)
		}
		restored.targets[view.TargetID] = &targetRecord{
			id: view.TargetID, sector: view.Sector, priority: view.Priority,
			alive: view.Alive, assignedTo: view.AssignedTo, revision: view.Revision,
		}
	}

	if err := restored.rebuildIndexesLocked(); err != nil {
		return fmt.Errorf("%w: rebuilt indexes inconsistent: %v", ErrBadSnapshot, err)
	}
	if restored.evictAt < 0 || restored.evictAt > len(restored.targetOrder) {
		return fmt.Errorf("%w: invalid eviction cursor", ErrBadSnapshot)
	}
	if err := restored.validateLocked(); err != nil {
		return fmt.Errorf("%w: snapshot failed invariant check: %v", ErrBadSnapshot, err)
	}

	b.cfg = restored.cfg
	b.generation = restored.generation
	b.revision = restored.revision
	b.turrets = restored.turrets
	b.targets = restored.targets
	b.targetOrder = restored.targetOrder
	b.aliveOrder = restored.aliveOrder
	b.sectors = restored.sectors
	b.evictAt = restored.evictAt
	b.stats = restored.stats
	return nil
}
