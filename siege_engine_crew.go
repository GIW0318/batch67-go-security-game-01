package task

import (
	"container/heap"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the siege workshop.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrEngineUnknown   = errors.New("engine is not registered")
	ErrEngineExists    = errors.New("engine is already registered")
	ErrEngineLimit     = errors.New("engine capacity reached")
	ErrEngineIntact    = errors.New("engine is not destroyed")
	ErrEngineDestroyed = errors.New("engine is destroyed")
	ErrCrewExists      = errors.New("player already crews this engine")
	ErrCrewUnknown     = errors.New("player does not crew this engine")
	ErrCrewLimit       = errors.New("crew capacity reached")
	ErrPlayerBusy      = errors.New("player already crews another engine")
	ErrNoCrew          = errors.New("the engine has too few crew")
	ErrLoadLimit       = errors.New("engine load capacity reached")
	ErrNoLoad          = errors.New("the engine does not hold that much load")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Engine states kept by the workshop.
const (
	EngineIdle      = "idle"
	EngineDestroyed = "destroyed"
)

// EngineMaxIntegrity is the integrity an engine is built with and the ceiling a
// repair may reach.
const EngineMaxIntegrity = 100

// SiegeConfig bounds one workshop. MaxEngines and MaxCrew may become smaller
// than the current workshop after a configuration change; existing engines and
// crew are never dropped by a configuration or by a restore.
type SiegeConfig struct {
	MaxEngines  int // engines the workshop admits when adding new ones
	MaxCrew     int // crew members one engine admits when assigning new ones
	EvictBudget int // destroyed engines one eviction pass may inspect
}

// Engine reports the visible state of one siege engine.
type Engine struct {
	EngineID     string
	CrewRequired int
	LoadCapacity int
	Load         int
	Integrity    int
	CrewCount    int
	State        string
	Generation   uint64
	Revision     uint64
}

// CrewMember reports one operator seated in one engine slot.
type CrewMember struct {
	EngineID string
	PlayerID string
	Slot     int
}

// FireReport is the outcome of one accepted shot.
type FireReport struct {
	EngineID  string
	Crew      int
	Consumed  int
	Remaining int
	Revision  uint64
}

// EvictReport is the outcome of one bounded destruction cleanup pass.
type EvictReport struct {
	Examined   int // destroyed engines inspected in this pass
	Evicted    int // destroyed engines removed in this pass
	Remaining  int // destroyed engines still waiting for an eviction
	BudgetLeft int // engines the pass was allowed to inspect but did not
	Generation uint64
	Revision   uint64
}

// SiegeStats counts the activity of one workshop.
type SiegeStats struct {
	Engines      int
	Crew         int
	Destroyed    int
	Assigned     int64
	Released     int64
	Loads        int64
	Unloads      int64
	Shots        int64
	LoadConsumed int64
	Damaged      int64
	Repaired     int64
	Removed      int64
	Evicted      int64
	Evicts       int64
	Rejected     int64
	Generation   uint64
	Revision     uint64
}

// engineRecord is the single mutable fact for one engine. Its ordered crew
// slice is the slot roster; the workshop-level player index is the only global
// operator occupancy table.
type engineRecord struct {
	engine        Engine
	crew          []CrewMember
	sequence      uint64
	slotHighWater int
	heapIndex     int
}

type crewLocation struct {
	engineID string
	slot     int
}

// evictionHeap orders waiting wrecks by registration sequence, which is the
// required registration order for a bounded eviction pass.
type evictionHeap []*engineRecord

func (h evictionHeap) Len() int { return len(h) }

func (h evictionHeap) Less(i, j int) bool { return h[i].sequence < h[j].sequence }

func (h evictionHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}

func (h *evictionHeap) Push(value any) {
	record := value.(*engineRecord)
	record.heapIndex = len(*h)
	*h = append(*h, record)
}

func (h *evictionHeap) Pop() any {
	old := *h
	count := len(old)
	record := old[count-1]
	old[count-1] = nil
	record.heapIndex = -1
	*h = old[:count-1]
	return record
}

// SiegeWorkshop arbitrates engine registration, crew slots, coordinated
// loading and firing, damage, repair and the eviction queue shared by the
// engine and crew paths.
type SiegeWorkshop struct {
	cfg        SiegeConfig
	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	engines    map[string]*engineRecord
	players    map[string]crewLocation
	eviction   evictionHeap
	stats      SiegeStats
}

// NewSiegeWorkshop builds a usable, empty workshop with the given bounds. The
// workshop starts at generation 1 and revision 0.
func NewSiegeWorkshop(cfg SiegeConfig) *SiegeWorkshop {
	return &SiegeWorkshop{
		cfg:        cfg,
		generation: 1,
		engines:    make(map[string]*engineRecord),
		players:    make(map[string]crewLocation),
		eviction:   make(evictionHeap, 0),
		stats:      SiegeStats{Generation: 1},
	}
}

func validConfig(cfg SiegeConfig) bool {
	return cfg.MaxEngines > 0 && cfg.MaxCrew > 0 && cfg.EvictBudget > 0
}

func (w *SiegeWorkshop) bumpRevisionLocked() uint64 {
	w.revision++
	w.stats.Revision = w.revision
	return w.revision
}

// Config returns the bounds the workshop was built with.
func (w *SiegeWorkshop) Config() SiegeConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Generation reports the current workshop generation. It advances on every
// accepted configuration.
func (w *SiegeWorkshop) Generation() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.generation
}

// Revision reports the current revision of the workshop. It advances on every
// accepted mutation.
func (w *SiegeWorkshop) Revision() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.revision
}

// Stats returns the counters of the workshop.
func (w *SiegeWorkshop) Stats() SiegeStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// EvictPending reports how many destroyed engines are still waiting for an
// eviction pass.
func (w *SiegeWorkshop) EvictPending() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.eviction)
}

// Engine reports one registered engine.
func (w *SiegeWorkshop) Engine(engineID string) (Engine, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.engines[engineID]
	if !ok {
		return Engine{}, false
	}
	return record.engine, true
}

// Engines reports every registered engine in ascending identifier order.
func (w *SiegeWorkshop) Engines() []Engine {
	w.mu.Lock()
	defer w.mu.Unlock()
	ids := make([]string, 0, len(w.engines))
	for engineID := range w.engines {
		ids = append(ids, engineID)
	}
	sort.Strings(ids)
	engines := make([]Engine, 0, len(ids))
	for _, engineID := range ids {
		engines = append(engines, w.engines[engineID].engine)
	}
	return engines
}

// EnginesInState reports, in ascending identifier order, every engine in the
// given state. Engines awaiting eviction are still reported in the destroyed
// state.
func (w *SiegeWorkshop) EnginesInState(state string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	ids := make([]string, 0)
	for engineID, record := range w.engines {
		if record.engine.State == state {
			ids = append(ids, engineID)
		}
	}
	sort.Strings(ids)
	return ids
}

// Crew reports the roster of one engine in ascending slot order. The returned
// members are a detached copy: changing them must not change the engine.
func (w *SiegeWorkshop) Crew(engineID string) []CrewMember {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.engines[engineID]
	if !ok {
		return []CrewMember{}
	}
	roster := make([]CrewMember, len(record.crew))
	copy(roster, record.crew)
	return roster
}

// CrewCount reports how many operators currently crew one engine.
func (w *SiegeWorkshop) CrewCount(engineID string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.engines[engineID]
	if !ok {
		return 0
	}
	return record.engine.CrewCount
}

// PlayerAssignment reports the engine one player currently crews.
func (w *SiegeWorkshop) PlayerAssignment(playerID string) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	location, ok := w.players[playerID]
	if !ok {
		return "", false
	}
	return location.engineID, true
}

// Configure replaces the bounds without touching engines, crew, load or
// integrity. Every bound must be positive. MaxEngines and MaxCrew may become
// smaller than the current workshop: existing engines and crew are preserved
// and only new registrations and assignments are bounded.
func (w *SiegeWorkshop) Configure(cfg SiegeConfig) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !validConfig(cfg) {
		w.stats.Rejected++
		return ErrInvalidArgument
	}
	w.cfg = cfg
	w.generation++
	w.stats.Generation = w.generation
	w.bumpRevisionLocked()
	return nil
}

// AddEngine registers one siege engine.
func (w *SiegeWorkshop) AddEngine(engineID string, crewRequired, loadCapacity int) (Engine, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || crewRequired <= 0 || loadCapacity <= 0 {
		w.stats.Rejected++
		return Engine{}, ErrInvalidArgument
	}
	if _, exists := w.engines[engineID]; exists {
		w.stats.Rejected++
		return Engine{}, ErrEngineExists
	}
	if len(w.engines) >= w.cfg.MaxEngines {
		w.stats.Rejected++
		return Engine{}, ErrEngineLimit
	}

	w.sequence++
	revision := w.bumpRevisionLocked()
	record := &engineRecord{
		engine: Engine{
			EngineID:     engineID,
			CrewRequired: crewRequired,
			LoadCapacity: loadCapacity,
			Integrity:    EngineMaxIntegrity,
			State:        EngineIdle,
			Generation:   w.generation,
			Revision:     revision,
		},
		sequence:  w.sequence,
		heapIndex: -1,
	}
	w.engines[engineID] = record
	w.stats.Engines++
	return record.engine, nil
}

// RemoveEngine removes one destroyed engine from the workshop.
func (w *SiegeWorkshop) RemoveEngine(engineID string) (Engine, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" {
		w.stats.Rejected++
		return Engine{}, ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return Engine{}, ErrEngineUnknown
	}
	if record.engine.State != EngineDestroyed {
		w.stats.Rejected++
		return Engine{}, ErrEngineIntact
	}

	if record.heapIndex >= 0 {
		heap.Remove(&w.eviction, record.heapIndex)
	}
	delete(w.engines, engineID)
	w.stats.Engines--
	w.stats.Destroyed--
	w.stats.Removed++

	revision := w.bumpRevisionLocked()
	record.engine.Revision = revision
	return record.engine, nil
}

// lowestFreeSlot returns the first positive slot not present in an ascending
// roster. Released slots remain available and existing slot numbers are never
// compacted.
func lowestFreeSlot(roster []CrewMember) int {
	slot := 1
	for _, member := range roster {
		switch {
		case member.Slot == slot:
			slot++
		case member.Slot > slot:
			return slot
		}
	}
	return slot
}

// AssignCrew seats one operator in the lowest free slot of one engine.
func (w *SiegeWorkshop) AssignCrew(engineID, playerID string) (CrewMember, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || playerID == "" {
		w.stats.Rejected++
		return CrewMember{}, ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return CrewMember{}, ErrEngineUnknown
	}
	if record.engine.State == EngineDestroyed {
		w.stats.Rejected++
		return CrewMember{}, ErrEngineDestroyed
	}

	if location, occupied := w.players[playerID]; occupied {
		w.stats.Rejected++
		if location.engineID == engineID {
			return CrewMember{}, ErrCrewExists
		}
		return CrewMember{}, ErrPlayerBusy
	}

	slot := lowestFreeSlot(record.crew)
	// A narrowed bound applies to new slot positions. Slots already present in
	// the engine's preserved slot ledger may be reused after a release.
	if slot > w.cfg.MaxCrew && slot > record.slotHighWater {
		w.stats.Rejected++
		return CrewMember{}, ErrCrewLimit
	}

	member := CrewMember{EngineID: engineID, PlayerID: playerID, Slot: slot}
	insertAt := sort.Search(len(record.crew), func(index int) bool {
		return record.crew[index].Slot > slot
	})
	record.crew = append(record.crew, CrewMember{})
	copy(record.crew[insertAt+1:], record.crew[insertAt:])
	record.crew[insertAt] = member
	if slot > record.slotHighWater {
		record.slotHighWater = slot
	}

	w.players[playerID] = crewLocation{engineID: engineID, slot: slot}
	record.engine.CrewCount = len(record.crew)
	w.stats.Crew++
	w.stats.Assigned++
	record.engine.Revision = w.bumpRevisionLocked()
	return member, nil
}

// ReleaseCrew removes one operator from one engine.
func (w *SiegeWorkshop) ReleaseCrew(engineID, playerID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || playerID == "" {
		w.stats.Rejected++
		return ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return ErrEngineUnknown
	}
	location, ok := w.players[playerID]
	if !ok || location.engineID != engineID {
		w.stats.Rejected++
		return ErrCrewUnknown
	}

	index := -1
	for i := range record.crew {
		if record.crew[i].PlayerID == playerID {
			index = i
			break
		}
	}
	if index < 0 {
		w.stats.Rejected++
		return ErrCrewUnknown
	}

	copy(record.crew[index:], record.crew[index+1:])
	record.crew[len(record.crew)-1] = CrewMember{}
	record.crew = record.crew[:len(record.crew)-1]
	delete(w.players, playerID)
	record.engine.CrewCount = len(record.crew)
	w.stats.Crew--
	w.stats.Released++
	record.engine.Revision = w.bumpRevisionLocked()
	return nil
}

// SetRequirement changes the minimum crew one engine needs before loading.
func (w *SiegeWorkshop) SetRequirement(engineID string, required int) (Engine, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || required <= 0 {
		w.stats.Rejected++
		return Engine{}, ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return Engine{}, ErrEngineUnknown
	}
	if record.engine.State == EngineDestroyed {
		w.stats.Rejected++
		return Engine{}, ErrEngineDestroyed
	}

	record.engine.CrewRequired = required
	record.engine.Revision = w.bumpRevisionLocked()
	return record.engine, nil
}

// Load adds weight to one engine.
func (w *SiegeWorkshop) Load(engineID string, amount int) (Engine, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || amount <= 0 {
		w.stats.Rejected++
		return Engine{}, ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return Engine{}, ErrEngineUnknown
	}
	if record.engine.State == EngineDestroyed {
		w.stats.Rejected++
		return Engine{}, ErrEngineDestroyed
	}
	if record.engine.CrewCount < record.engine.CrewRequired {
		w.stats.Rejected++
		return Engine{}, ErrNoCrew
	}
	if amount > record.engine.LoadCapacity-record.engine.Load {
		w.stats.Rejected++
		return Engine{}, ErrLoadLimit
	}

	record.engine.Load += amount
	w.stats.Loads++
	record.engine.Revision = w.bumpRevisionLocked()
	return record.engine, nil
}

// Unload removes weight from one engine.
func (w *SiegeWorkshop) Unload(engineID string, amount int) (Engine, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || amount <= 0 {
		w.stats.Rejected++
		return Engine{}, ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return Engine{}, ErrEngineUnknown
	}
	if record.engine.State == EngineDestroyed {
		w.stats.Rejected++
		return Engine{}, ErrEngineDestroyed
	}
	if amount > record.engine.Load {
		w.stats.Rejected++
		return Engine{}, ErrNoLoad
	}

	record.engine.Load -= amount
	w.stats.Unloads++
	record.engine.Revision = w.bumpRevisionLocked()
	return record.engine, nil
}

// Fire discharges one engine and consumes its required crew's worth of load.
func (w *SiegeWorkshop) Fire(engineID string) (FireReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" {
		w.stats.Rejected++
		return FireReport{}, ErrInvalidArgument
	}

	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return FireReport{}, ErrEngineUnknown
	}
	if record.engine.State == EngineDestroyed {
		w.stats.Rejected++
		return FireReport{}, ErrEngineDestroyed
	}
	if record.engine.CrewCount < record.engine.CrewRequired {
		w.stats.Rejected++
		return FireReport{}, ErrNoCrew
	}
	consumed := record.engine.CrewRequired
	if record.engine.Load < consumed {
		w.stats.Rejected++
		return FireReport{}, ErrNoLoad
	}

	record.engine.Load -= consumed
	w.stats.Shots++
	w.stats.LoadConsumed += int64(consumed)
	revision := w.bumpRevisionLocked()
	record.engine.Revision = revision
	return FireReport{
		EngineID:  engineID,
		Crew:      record.engine.CrewCount,
		Consumed:  consumed,
		Remaining: record.engine.Load,
		Revision:  revision,
	}, nil
}

func (w *SiegeWorkshop) destroyEngineLocked(record *engineRecord) {
	for _, member := range record.crew {
		delete(w.players, member.PlayerID)
		w.stats.Crew--
	}
	record.crew = nil
	record.engine.CrewCount = 0
	record.engine.Load = 0
	record.engine.Integrity = 0
	record.engine.State = EngineDestroyed
	heap.Push(&w.eviction, record)
	w.stats.Destroyed++
}

// Damage removes integrity from one engine and destroys it at zero.
func (w *SiegeWorkshop) Damage(engineID string, amount int) (Engine, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || amount <= 0 {
		w.stats.Rejected++
		return Engine{}, ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return Engine{}, ErrEngineUnknown
	}
	if record.engine.State == EngineDestroyed {
		w.stats.Rejected++
		return Engine{}, ErrEngineDestroyed
	}

	w.stats.Damaged++
	if amount >= record.engine.Integrity {
		w.destroyEngineLocked(record)
	} else {
		record.engine.Integrity -= amount
	}
	record.engine.Revision = w.bumpRevisionLocked()
	return record.engine, nil
}

// Repair restores integrity up to EngineMaxIntegrity.
func (w *SiegeWorkshop) Repair(engineID string, amount int) (Engine, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if engineID == "" || amount <= 0 {
		w.stats.Rejected++
		return Engine{}, ErrInvalidArgument
	}
	record, ok := w.engines[engineID]
	if !ok {
		w.stats.Rejected++
		return Engine{}, ErrEngineUnknown
	}
	if record.engine.State == EngineDestroyed {
		w.stats.Rejected++
		return Engine{}, ErrEngineDestroyed
	}

	missing := EngineMaxIntegrity - record.engine.Integrity
	if amount >= missing {
		record.engine.Integrity = EngineMaxIntegrity
	} else {
		record.engine.Integrity += amount
	}
	w.stats.Repaired++
	record.engine.Revision = w.bumpRevisionLocked()
	return record.engine, nil
}

// Evict removes at most EvictBudget destroyed engines in registration order.
func (w *SiegeWorkshop) Evict() (EvictReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(w.eviction) == 0 {
		return EvictReport{
			BudgetLeft: w.cfg.EvictBudget,
			Generation: w.generation,
			Revision:   w.revision,
		}, nil
	}

	budget := w.cfg.EvictBudget
	examined := 0
	for examined < budget && len(w.eviction) > 0 {
		record := heap.Pop(&w.eviction).(*engineRecord)
		examined++
		delete(w.engines, record.engine.EngineID)
		w.stats.Engines--
		w.stats.Destroyed--
		w.stats.Evicted++
	}

	w.stats.Evicts++
	revision := w.bumpRevisionLocked()
	return EvictReport{
		Examined:   examined,
		Evicted:    examined,
		Remaining:  len(w.eviction),
		BudgetLeft: budget - examined,
		Generation: w.generation,
		Revision:   revision,
	}, nil
}
