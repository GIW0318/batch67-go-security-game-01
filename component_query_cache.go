package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported by the component world.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrEntityUnknown    = errors.New("entity is not registered")
	ErrEntityExists     = errors.New("entity is already registered")
	ErrEntityLimit      = errors.New("entity capacity reached")
	ErrComponentExists  = errors.New("component is already attached")
	ErrComponentMissing = errors.New("component is not attached")
	ErrComponentLimit   = errors.New("component type capacity reached")
	ErrArchetypeLimit   = errors.New("archetype capacity reached")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// WorldConfig bounds one component world. MaxEntities, MaxArchetypes and
// MaxComponents may become smaller than the current world after a configuration
// change; existing entities, archetypes and component types are never dropped
// by a configuration or by a restore.
type WorldConfig struct {
	MaxEntities   int // entities the world admits when spawning new ones
	MaxArchetypes int // archetype records the world admits when a new signature appears
	MaxComponents int // distinct component types the world admits
	CompactBudget int // archetype records one compaction pass may inspect
}

// Entity reports the visible state of one spawned entity. Components is the
// ascending component signature and is a detached copy.
type Entity struct {
	EntityID   string
	Components []string
	Generation uint64
	Revision   uint64
}

// Archetype reports one component signature and how many live entities carry
// it. Signature is ascending and is a detached copy. An archetype whose Count
// dropped to zero stays in the world until a compaction pass removes it.
type Archetype struct {
	Label      string
	Signature  []string
	Count      int
	Generation uint64
}

// QueryResult reports the entities whose component signature exactly matches
// the queried signature. Signature and Entities are ascending detached copies.
type QueryResult struct {
	Signature  []string
	Entities   []string
	Count      int
	Generation uint64
	Revision   uint64
}

// CompactReport is the outcome of one bounded archetype compaction pass.
type CompactReport struct {
	Examined      int // archetype records inspected in this pass
	EntriesBefore int // archetype records held before the pass
	EntriesAfter  int // archetype records held after the pass
	Dropped       int // empty archetype records removed by the pass
	Remaining     int // empty archetype records still waiting for a pass
	BudgetLeft    int // records the pass was allowed to inspect but did not
	Generation    uint64
	Revision      uint64
}

// WorldStats counts the activity of one component world.
type WorldStats struct {
	Entities         int
	Archetypes       int
	Components       int
	Cached           int
	Queries          int64
	Spawns           int64
	Despawns         int64
	ComponentAdds    int64
	ComponentRemoves int64
	Compacts         int64
	Rejected         int64
	Generation       uint64
	Revision         uint64
}

// archetypeRecord is one signature record plus its live members. sequence is
// the creation order used by snapshots; emptyOrder is the FIFO compaction
// order. The intrusive links make entering and leaving the compaction queue
// constant time.
type archetypeRecord struct {
	archetype      Archetype
	members        map[string]struct{}
	componentNodes []*componentNode
	sequence       uint64
	emptyOrder     uint64
	emptyQueued    bool
	emptyPrev      *archetypeRecord
	emptyNext      *archetypeRecord
}

// componentNode is one entry in the archetype adjacency list for a component.
// The list makes a query proportional to the smallest candidate set rather
// than to the total number of archetypes.
type componentNode struct {
	componentID string
	record      *archetypeRecord
	prev        *componentNode
	next        *componentNode
}

type componentIndexList struct {
	head  *componentNode
	tail  *componentNode
	count int
}

// entityRecord is one live entity.
type entityRecord struct {
	entity       Entity
	sequence     uint64
	archetypeKey string
}

// ComponentWorld arbitrates entity spawning, component attachment, archetype
// membership, the exact-signature query cache and the compaction queue shared
// by the query and mutation paths.
type ComponentWorld struct {
	cfg WorldConfig

	mu              sync.Mutex
	generation      uint64
	revision        uint64
	sequence        uint64
	compactSequence uint64
	entities        map[string]*entityRecord
	// archetypes is keyed by the canonical, escaped signature label.
	archetypes     map[string]*archetypeRecord
	components     map[string]int
	componentIndex map[string]*componentIndexList
	cache          map[string]QueryResult
	stats          WorldStats

	emptyHead *archetypeRecord
	emptyTail *archetypeRecord
	pending   int
}

// NewComponentWorld builds a usable, empty world with the given bounds. The
// world starts at generation 1 and revision 0.
func NewComponentWorld(cfg WorldConfig) *ComponentWorld {
	return &ComponentWorld{
		cfg:            cfg,
		generation:     1,
		entities:       make(map[string]*entityRecord),
		archetypes:     make(map[string]*archetypeRecord),
		components:     make(map[string]int),
		componentIndex: make(map[string]*componentIndexList),
		cache:          make(map[string]QueryResult),
		stats:          WorldStats{Generation: 1},
	}
}

// Config returns the bounds the world was built with.
func (w *ComponentWorld) Config() WorldConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Generation reports the current world generation. It advances on every
// accepted configuration.
func (w *ComponentWorld) Generation() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.generation
}

// Revision reports the current revision of the world. It advances on every
// accepted entity or component mutation.
func (w *ComponentWorld) Revision() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.revision
}

// Stats returns the counters of the world.
func (w *ComponentWorld) Stats() WorldStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// CompactPending reports how many empty archetype records are still waiting for
// a compaction pass.
func (w *ComponentWorld) CompactPending() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pending
}

// Entity reports one live entity. The returned component signature is a
// detached copy.
func (w *ComponentWorld) Entity(entityID string) (Entity, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.entities[entityID]
	if !ok {
		return Entity{}, false
	}
	return cloneEntity(record.entity), true
}

// Entities reports every live entity in ascending identifier order.
func (w *ComponentWorld) Entities() []Entity {
	w.mu.Lock()
	defer w.mu.Unlock()
	result := make([]Entity, 0, len(w.entities))
	for _, record := range w.entities {
		result = append(result, cloneEntity(record.entity))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].EntityID < result[j].EntityID })
	return result
}

// EntitiesWith reports, in ascending entity order, every live entity carrying
// one component.
func (w *ComponentWorld) EntitiesWith(componentID string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if componentID == "" {
		return nil
	}
	result := make([]string, 0)
	for _, record := range w.archetypes {
		if !containsSorted(record.archetype.Signature, componentID) {
			continue
		}
		for entityID := range record.members {
			result = append(result, entityID)
		}
	}
	sort.Strings(result)
	return result
}

// Archetype reports one archetype record by label.
func (w *ComponentWorld) Archetype(label string) (Archetype, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.archetypes[label]
	if !ok {
		return Archetype{}, false
	}
	return cloneArchetype(record.archetype), true
}

// ArchetypeOf reports the archetype record of one live entity. An entity with
// no components has no archetype.
func (w *ComponentWorld) ArchetypeOf(entityID string) (Archetype, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.entities[entityID]
	if !ok || len(record.entity.Components) == 0 {
		return Archetype{}, false
	}
	archetype, ok := w.archetypes[record.archetypeKey]
	if !ok {
		return Archetype{}, false
	}
	return cloneArchetype(archetype.archetype), true
}

// Archetypes reports every archetype record in ascending label order,
// including empty records that have not been compacted yet.
func (w *ComponentWorld) Archetypes() []Archetype {
	w.mu.Lock()
	defer w.mu.Unlock()
	result := make([]Archetype, 0, len(w.archetypes))
	for _, record := range w.archetypes {
		result = append(result, cloneArchetype(record.archetype))
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Label != result[j].Label {
			return result[i].Label < result[j].Label
		}
		return lessSignature(result[i].Signature, result[j].Signature)
	})
	return result
}

// Signatures reports every archetype label in ascending order, including empty
// records that have not been compacted yet.
func (w *ComponentWorld) Signatures() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	result := make([]string, 0, len(w.archetypes))
	for _, record := range w.archetypes {
		result = append(result, record.archetype.Label)
	}
	sort.Strings(result)
	return result
}

// Query reports the live entities whose component signature exactly matches
// the queried signature, in ascending identifier order. The signature is
// canonicalised; empty identifiers and duplicate components are rejected. The
// answer is cached by signature and must never be served from a result produced
// before a component or entity change. The returned views are detached copies.
func (w *ComponentWorld) Query(components []string) (QueryResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	signature, err := canonicalSignature(components)
	if err != nil {
		w.stats.Rejected++
		return QueryResult{}, err
	}
	key := signatureLabel(signature)

	if cached, ok := w.cache[key]; ok && cached.Revision == w.revision {
		w.stats.Queries++
		return cloneQueryResult(cached), nil
	}

	result := QueryResult{
		Signature:  cloneStrings(signature),
		Generation: w.generation,
		Revision:   w.revision,
	}
	var candidates *componentIndexList
	for _, componentID := range signature {
		list := w.componentIndex[componentID]
		if list == nil {
			candidates = nil
			break
		}
		if candidates == nil || list.count < candidates.count {
			candidates = list
		}
	}
	if candidates == nil {
		candidates = &componentIndexList{}
	}
	for node := candidates.head; node != nil; node = node.next {
		record := node.record
		if record == nil || !signatureContains(record.archetype.Signature, signature) {
			continue
		}
		for entityID := range record.members {
			result.Entities = append(result.Entities, entityID)
		}
	}
	if len(result.Entities) > 0 {
		result.Count = len(result.Entities)
		sort.Strings(result.Entities)
	}

	w.cache[key] = cloneQueryResult(result)
	w.stats.Cached = len(w.cache)
	w.stats.Queries++
	return cloneQueryResult(result), nil
}

// Results reports the cached answer for one signature without recomputing it.
// It reports false when no fresh answer is cached. The returned views are
// detached copies.
func (w *ComponentWorld) Results(components []string) (QueryResult, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	signature, err := canonicalSignature(components)
	if err != nil {
		return QueryResult{}, false
	}
	key := signatureLabel(signature)
	cached, ok := w.cache[key]
	if !ok || cached.Revision != w.revision {
		return QueryResult{}, false
	}
	return cloneQueryResult(cached), true
}

// Configure replaces the bounds without touching entities, components,
// archetypes or cached answers. Every bound must be positive. MaxEntities,
// MaxArchetypes and MaxComponents may become smaller than the current world:
// existing records are preserved and only new entities, archetypes and
// component types are bounded. A successful configuration advances the
// generation and the revision.
func (w *ComponentWorld) Configure(cfg WorldConfig) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !validConfig(cfg) {
		w.stats.Rejected++
		return ErrInvalidArgument
	}
	w.cfg = cfg
	w.generation++
	w.revision++
	w.resetCacheLocked()
	w.stats.Generation = w.generation
	w.stats.Revision = w.revision
	return nil
}

// Spawn registers one live entity with no components. The identifier must not
// be empty and must be unused and the world must stay within MaxEntities. The
// errors are ErrInvalidArgument, ErrEntityExists and ErrEntityLimit. A fresh
// entity records the current generation. An accepted spawn advances the
// revision, clears every cached answer and leaves the generation unchanged.
func (w *ComponentWorld) Spawn(entityID string) (Entity, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entityID == "" {
		w.stats.Rejected++
		return Entity{}, ErrInvalidArgument
	}
	if _, ok := w.entities[entityID]; ok {
		w.stats.Rejected++
		return Entity{}, ErrEntityExists
	}
	if len(w.entities) >= w.cfg.MaxEntities {
		w.stats.Rejected++
		return Entity{}, ErrEntityLimit
	}

	w.revision++
	w.sequence++
	entity := Entity{
		EntityID:   entityID,
		Components: nil,
		Generation: w.generation,
		Revision:   w.revision,
	}
	w.entities[entityID] = &entityRecord{entity: entity, sequence: w.sequence}
	w.stats.Entities = len(w.entities)
	w.stats.Spawns++
	w.stats.Revision = w.revision
	w.resetCacheLocked()
	return cloneEntity(entity), nil
}

// Despawn removes one live entity from its archetype and from the component
// index. The identifier must exist; the errors are ErrInvalidArgument and
// ErrEntityUnknown. An accepted despawn advances the revision, clears every
// cached answer and leaves the generation unchanged. The archetype record stays
// until a compaction pass removes it.
func (w *ComponentWorld) Despawn(entityID string) (Entity, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entityID == "" {
		w.stats.Rejected++
		return Entity{}, ErrInvalidArgument
	}
	record, ok := w.entities[entityID]
	if !ok {
		w.stats.Rejected++
		return Entity{}, ErrEntityUnknown
	}

	if len(record.entity.Components) > 0 {
		archetype := w.archetypes[record.archetypeKey]
		if archetype != nil {
			delete(archetype.members, entityID)
			archetype.archetype.Count = len(archetype.members)
			if archetype.archetype.Count == 0 {
				w.enqueueEmptyLocked(archetype)
			}
		}
	}
	for _, componentID := range record.entity.Components {
		w.components[componentID]--
	}
	delete(w.entities, entityID)

	w.revision++
	removed := cloneEntity(record.entity)
	removed.Revision = w.revision
	w.stats.Entities = len(w.entities)
	w.stats.Despawns++
	w.stats.Revision = w.revision
	w.resetCacheLocked()
	return removed, nil
}

// AddComponent attaches one component to one live entity. The identifiers must
// not be empty, the entity must exist, the component must not already be
// attached, a new component type must stay within MaxComponents and a new
// archetype must stay within MaxArchetypes. The errors are ErrInvalidArgument,
// ErrEntityUnknown, ErrComponentExists, ErrComponentLimit and ErrArchetypeLimit.
// An accepted change moves the entity to its new archetype, advances the
// revision and clears every cached answer.
func (w *ComponentWorld) AddComponent(entityID, componentID string) (Entity, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entityID == "" || componentID == "" {
		w.stats.Rejected++
		return Entity{}, ErrInvalidArgument
	}
	record, ok := w.entities[entityID]
	if !ok {
		w.stats.Rejected++
		return Entity{}, ErrEntityUnknown
	}
	if containsSorted(record.entity.Components, componentID) {
		w.stats.Rejected++
		return Entity{}, ErrComponentExists
	}
	if _, known := w.components[componentID]; !known && len(w.components) >= w.cfg.MaxComponents {
		w.stats.Rejected++
		return Entity{}, ErrComponentLimit
	}

	newComponents := make([]string, 0, len(record.entity.Components)+1)
	newComponents = append(newComponents, record.entity.Components...)
	newComponents = append(newComponents, componentID)
	sort.Strings(newComponents)
	newKey := signatureLabel(newComponents)

	target, targetExists := w.archetypes[newKey]
	if !targetExists && len(w.archetypes) >= w.cfg.MaxArchetypes {
		w.stats.Rejected++
		return Entity{}, ErrArchetypeLimit
	}

	oldComponents := record.entity.Components
	oldKey := record.archetypeKey
	if targetExists {
		w.dequeueEmptyLocked(target)
	} else {
		target = w.createArchetypeLocked(newComponents)
	}
	target.members[entityID] = struct{}{}
	target.archetype.Count = len(target.members)

	if len(oldComponents) > 0 {
		if old := w.archetypes[oldKey]; old != nil {
			delete(old.members, entityID)
			old.archetype.Count = len(old.members)
			if old.archetype.Count == 0 {
				w.enqueueEmptyLocked(old)
			}
		}
	}
	if _, known := w.components[componentID]; !known {
		w.components[componentID] = 0
	}
	w.components[componentID]++

	w.revision++
	record.entity.Components = newComponents
	record.entity.Revision = w.revision
	record.archetypeKey = newKey
	w.stats.ComponentAdds++
	w.stats.Components = len(w.components)
	w.stats.Revision = w.revision
	w.resetCacheLocked()
	return cloneEntity(record.entity), nil
}

// RemoveComponent detaches one component from one live entity. The identifiers
// must not be empty, the entity must exist and the component must be attached;
// the errors are ErrInvalidArgument, ErrEntityUnknown and ErrComponentMissing.
// An accepted change moves the entity to its smaller archetype, advances the
// revision and clears every cached answer.
func (w *ComponentWorld) RemoveComponent(entityID, componentID string) (Entity, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entityID == "" || componentID == "" {
		w.stats.Rejected++
		return Entity{}, ErrInvalidArgument
	}
	record, ok := w.entities[entityID]
	if !ok {
		w.stats.Rejected++
		return Entity{}, ErrEntityUnknown
	}
	index := sort.SearchStrings(record.entity.Components, componentID)
	if index == len(record.entity.Components) || record.entity.Components[index] != componentID {
		w.stats.Rejected++
		return Entity{}, ErrComponentMissing
	}

	oldKey := record.archetypeKey
	newComponents := make([]string, 0, len(record.entity.Components)-1)
	newComponents = append(newComponents, record.entity.Components[:index]...)
	newComponents = append(newComponents, record.entity.Components[index+1:]...)

	newKey := ""
	var target *archetypeRecord
	if len(newComponents) > 0 {
		newKey = signatureLabel(newComponents)
		var targetExists bool
		target, targetExists = w.archetypes[newKey]
		if !targetExists && len(w.archetypes) >= w.cfg.MaxArchetypes {
			w.stats.Rejected++
			return Entity{}, ErrArchetypeLimit
		}
		if targetExists {
			w.dequeueEmptyLocked(target)
		} else {
			target = w.createArchetypeLocked(newComponents)
		}
		target.members[entityID] = struct{}{}
		target.archetype.Count = len(target.members)
	}

	if old := w.archetypes[oldKey]; old != nil {
		delete(old.members, entityID)
		old.archetype.Count = len(old.members)
		if old.archetype.Count == 0 {
			w.enqueueEmptyLocked(old)
		}
	}
	w.components[componentID]--

	w.revision++
	record.entity.Components = newComponents
	record.entity.Revision = w.revision
	record.archetypeKey = newKey
	w.stats.ComponentRemoves++
	w.stats.Revision = w.revision
	w.resetCacheLocked()
	return cloneEntity(record.entity), nil
}

// Compact inspects at most CompactBudget empty archetype records and removes
// them together with their cached answers. It reports how many records the
// world held before and after the pass, how many it removed, how many empty
// records remain and how much of the budget was left. Compaction changes
// neither the generation nor the revision.
func (w *ComponentWorld) Compact() (CompactReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	before := len(w.archetypes)
	report := CompactReport{
		EntriesBefore: before,
		EntriesAfter:  before,
		Remaining:     w.pending,
		BudgetLeft:    w.cfg.CompactBudget,
		Generation:    w.generation,
		Revision:      w.revision,
	}
	if w.pending == 0 {
		return report, nil
	}

	budget := w.cfg.CompactBudget
	for report.Examined < budget && w.emptyHead != nil {
		record := w.emptyHead
		w.dequeueEmptyLocked(record)
		w.unindexArchetypeLocked(record)
		delete(w.archetypes, record.archetype.Label)
		key := record.archetype.Label
		if _, ok := w.cache[key]; ok {
			delete(w.cache, key)
		}
		w.stats.Archetypes--
		report.Examined++
		report.Dropped++
	}
	w.stats.Cached = len(w.cache)
	report.EntriesAfter = len(w.archetypes)
	report.Remaining = w.pending
	report.BudgetLeft = budget - report.Examined
	if report.Examined > 0 {
		w.stats.Compacts++
	}
	return report, nil
}

// Snapshot exports the world as opaque bytes. The payload carries the bounds,
// the generation, the revision, every entity, every archetype record, the
// component type counts and the operation counters.
func (w *ComponentWorld) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	state := snapshotState{
		Config:          w.cfg,
		Generation:      w.generation,
		Revision:        w.revision,
		Sequence:        w.sequence,
		CompactSequence: w.compactSequence,
		Stats:           w.stats,
		Entities:        make([]snapshotEntity, 0, len(w.entities)),
		Archetypes:      make([]snapshotArchetype, 0, len(w.archetypes)),
		Components:      make([]snapshotComponent, 0, len(w.components)),
	}
	state.Stats.Cached = 0

	for _, record := range w.entities {
		entity := cloneEntity(record.entity)
		state.Entities = append(state.Entities, snapshotEntity{Entity: entity, Sequence: record.sequence})
	}
	sort.Slice(state.Entities, func(i, j int) bool {
		return state.Entities[i].Entity.EntityID < state.Entities[j].Entity.EntityID
	})

	for _, record := range w.archetypes {
		members := make([]string, 0, len(record.members))
		for entityID := range record.members {
			members = append(members, entityID)
		}
		sort.Strings(members)
		state.Archetypes = append(state.Archetypes, snapshotArchetype{
			Archetype:  cloneArchetype(record.archetype),
			Members:    members,
			Sequence:   record.sequence,
			EmptyOrder: record.emptyOrder,
		})
	}
	sort.Slice(state.Archetypes, func(i, j int) bool {
		return state.Archetypes[i].Archetype.Label < state.Archetypes[j].Archetype.Label
	})

	for componentID, count := range w.components {
		state.Components = append(state.Components, snapshotComponent{ID: componentID, Count: count})
	}
	sort.Slice(state.Components, func(i, j int) bool {
		return state.Components[i].ID < state.Components[j].ID
	})

	var payload bytes.Buffer
	if err := gob.NewEncoder(&payload).Encode(state); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload.Bytes())
	result := make([]byte, snapshotHeaderSize+payload.Len()+sha256.Size)
	copy(result, snapshotMagic[:])
	binary.BigEndian.PutUint64(result[len(snapshotMagic):], uint64(payload.Len()))
	copy(result[snapshotHeaderSize:], payload.Bytes())
	copy(result[snapshotHeaderSize+payload.Len():], sum[:])
	return result, nil
}

// Restore replaces the whole world state with one snapshot atomically. Every
// archetype record and entity signature is restored exactly as recorded, even
// when the record count exceeds the configured archetype bound. The query cache
// is empty after a restore. A malformed payload is rejected with ErrBadSnapshot
// and leaves the current state untouched.
func (w *ComponentWorld) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildRestoredWorld(state)
	if err != nil {
		return ErrBadSnapshot
	}

	w.cfg = restored.cfg
	w.generation = restored.generation
	w.revision = restored.revision
	w.sequence = restored.sequence
	w.compactSequence = restored.compactSequence
	w.entities = restored.entities
	w.archetypes = restored.archetypes
	w.components = restored.components
	w.componentIndex = restored.componentIndex
	w.cache = make(map[string]QueryResult)
	w.stats = restored.stats
	w.stats.Cached = 0
	w.emptyHead = restored.emptyHead
	w.emptyTail = restored.emptyTail
	w.pending = restored.pending
	return nil
}

var snapshotMagic = [8]byte{'C', 'Q', 'W', 'S', 'N', 'A', 'P', '1'}

const snapshotHeaderSize = len(snapshotMagic) + 8

type snapshotState struct {
	Config          WorldConfig
	Generation      uint64
	Revision        uint64
	Sequence        uint64
	CompactSequence uint64
	Entities        []snapshotEntity
	Archetypes      []snapshotArchetype
	Components      []snapshotComponent
	Stats           WorldStats
}

type snapshotEntity struct {
	Entity   Entity
	Sequence uint64
}

type snapshotArchetype struct {
	Archetype  Archetype
	Members    []string
	Sequence   uint64
	EmptyOrder uint64
}

type snapshotComponent struct {
	ID    string
	Count int
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	var state snapshotState
	if len(data) < snapshotHeaderSize+sha256.Size {
		return state, ErrBadSnapshot
	}
	if !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic[:]) {
		return state, ErrBadSnapshot
	}
	payloadLength := binary.BigEndian.Uint64(data[len(snapshotMagic):snapshotHeaderSize])
	actualLength := len(data) - snapshotHeaderSize - sha256.Size
	if actualLength < 0 || payloadLength != uint64(actualLength) {
		return state, ErrBadSnapshot
	}
	payload := data[snapshotHeaderSize : snapshotHeaderSize+actualLength]
	sum := sha256.Sum256(payload)
	if !bytes.Equal(sum[:], data[snapshotHeaderSize+actualLength:]) {
		return state, ErrBadSnapshot
	}
	if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&state); err != nil {
		return snapshotState{}, ErrBadSnapshot
	}
	return state, nil
}

func buildRestoredWorld(state snapshotState) (*ComponentWorld, error) {
	if !validConfig(state.Config) || state.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if state.Stats.Generation != state.Generation || state.Stats.Revision != state.Revision {
		return nil, ErrBadSnapshot
	}
	world := NewComponentWorld(state.Config)
	world.generation = state.Generation
	world.revision = state.Revision
	world.sequence = state.Sequence
	world.compactSequence = state.CompactSequence

	registry := make(map[string]int, len(state.Components))
	seenComponents := make(map[string]struct{}, len(state.Components))
	for _, component := range state.Components {
		if component.ID == "" || component.Count < 0 {
			return nil, ErrBadSnapshot
		}
		if _, ok := seenComponents[component.ID]; ok {
			return nil, ErrBadSnapshot
		}
		seenComponents[component.ID] = struct{}{}
		registry[component.ID] = component.Count
	}

	attached := make(map[string]int, len(registry))
	for _, stored := range state.Entities {
		id := stored.Entity.EntityID
		if id == "" || stored.Entity.Generation == 0 || stored.Entity.Generation > state.Generation ||
			stored.Entity.Revision == 0 || stored.Entity.Revision > state.Revision {
			return nil, ErrBadSnapshot
		}
		if _, ok := world.entities[id]; ok {
			return nil, ErrBadSnapshot
		}
		components, err := canonicalStoredSignature(stored.Entity.Components, true)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		for _, componentID := range components {
			if _, ok := registry[componentID]; !ok {
				return nil, ErrBadSnapshot
			}
			attached[componentID]++
		}
		entity := Entity{
			EntityID:   id,
			Components: components,
			Generation: stored.Entity.Generation,
			Revision:   stored.Entity.Revision,
		}
		world.entities[id] = &entityRecord{entity: entity, sequence: stored.Sequence}
	}
	for componentID, count := range registry {
		if attached[componentID] != count {
			return nil, ErrBadSnapshot
		}
	}
	if len(world.entities) != state.Stats.Entities || len(registry) != state.Stats.Components {
		return nil, ErrBadSnapshot
	}

	assigned := make(map[string]string, len(state.Entities))
	for _, stored := range state.Archetypes {
		if stored.Archetype.Generation == 0 || stored.Archetype.Generation > state.Generation {
			return nil, ErrBadSnapshot
		}
		signature, err := canonicalStoredSignature(stored.Archetype.Signature, false)
		if err != nil || len(signature) == 0 {
			return nil, ErrBadSnapshot
		}
		for _, componentID := range signature {
			if _, ok := registry[componentID]; !ok {
				return nil, ErrBadSnapshot
			}
		}
		key := signatureLabel(signature)
		if _, ok := world.archetypes[key]; ok {
			return nil, ErrBadSnapshot
		}
		label := signatureLabel(signature)
		if stored.Archetype.Label != label {
			return nil, ErrBadSnapshot
		}
		if stored.Archetype.Count != len(stored.Members) {
			return nil, ErrBadSnapshot
		}
		record := &archetypeRecord{
			archetype: Archetype{
				Label:      label,
				Signature:  signature,
				Count:      stored.Archetype.Count,
				Generation: stored.Archetype.Generation,
			},
			members:    make(map[string]struct{}, len(stored.Members)),
			sequence:   stored.Sequence,
			emptyOrder: stored.EmptyOrder,
		}
		for _, memberID := range stored.Members {
			entity, ok := world.entities[memberID]
			if !ok {
				return nil, ErrBadSnapshot
			}
			if _, ok := record.members[memberID]; ok {
				return nil, ErrBadSnapshot
			}
			if !equalSignatures(entity.entity.Components, signature) {
				return nil, ErrBadSnapshot
			}
			if prior, ok := assigned[memberID]; ok && prior != key {
				return nil, ErrBadSnapshot
			}
			assigned[memberID] = key
			entity.archetypeKey = key
			record.members[memberID] = struct{}{}
		}
		world.archetypes[key] = record
	}
	if len(world.archetypes) != state.Stats.Archetypes {
		return nil, ErrBadSnapshot
	}
	for id, entity := range world.entities {
		if len(entity.entity.Components) == 0 {
			if _, ok := assigned[id]; ok {
				return nil, ErrBadSnapshot
			}
			continue
		}
		if _, ok := assigned[id]; !ok {
			return nil, ErrBadSnapshot
		}
	}
	if state.Stats.Cached != 0 || state.Stats.Rejected < 0 || state.Stats.Queries < 0 ||
		state.Stats.Spawns < 0 || state.Stats.Despawns < 0 ||
		state.Stats.ComponentAdds < 0 || state.Stats.ComponentRemoves < 0 ||
		state.Stats.Compacts < 0 {
		return nil, ErrBadSnapshot
	}

	world.components = registry
	world.componentIndex = make(map[string]*componentIndexList)
	for _, record := range world.archetypes {
		world.indexArchetypeLocked(record)
	}
	world.stats = state.Stats
	world.stats.Entities = len(world.entities)
	world.stats.Archetypes = len(world.archetypes)
	world.stats.Components = len(world.components)
	world.stats.Cached = 0
	world.stats.Generation = world.generation
	world.stats.Revision = world.revision

	empty := make([]*archetypeRecord, 0, len(world.archetypes))
	for _, record := range world.archetypes {
		if record.archetype.Count == 0 {
			empty = append(empty, record)
		}
	}
	sort.Slice(empty, func(i, j int) bool {
		if empty[i].emptyOrder != empty[j].emptyOrder {
			return empty[i].emptyOrder < empty[j].emptyOrder
		}
		if empty[i].sequence != empty[j].sequence {
			return empty[i].sequence < empty[j].sequence
		}
		return empty[i].archetype.Label < empty[j].archetype.Label
	})
	for _, record := range empty {
		world.enqueueEmptyLocked(record)
	}
	maxSequence := world.sequence
	maxCompactSequence := world.compactSequence
	for _, record := range world.archetypes {
		if record.sequence > maxSequence {
			maxSequence = record.sequence
		}
		if record.emptyOrder > maxCompactSequence {
			maxCompactSequence = record.emptyOrder
		}
	}
	for _, record := range world.entities {
		if record.sequence > maxSequence {
			maxSequence = record.sequence
		}
	}
	world.sequence = maxSequence
	world.compactSequence = maxCompactSequence
	return world, nil
}

func (w *ComponentWorld) createArchetypeLocked(signature []string) *archetypeRecord {
	w.sequence++
	key := signatureLabel(signature)
	label := signatureLabel(signature)
	record := &archetypeRecord{
		archetype: Archetype{
			Label:      label,
			Signature:  cloneStrings(signature),
			Generation: w.generation,
		},
		members:  make(map[string]struct{}),
		sequence: w.sequence,
	}
	w.archetypes[key] = record
	w.indexArchetypeLocked(record)
	w.stats.Archetypes = len(w.archetypes)
	return record
}

func (w *ComponentWorld) indexArchetypeLocked(record *archetypeRecord) {
	for _, componentID := range record.archetype.Signature {
		list := w.componentIndex[componentID]
		if list == nil {
			list = &componentIndexList{}
			w.componentIndex[componentID] = list
		}
		node := &componentNode{
			componentID: componentID,
			record:      record,
			prev:        list.tail,
		}
		if list.tail != nil {
			list.tail.next = node
		} else {
			list.head = node
		}
		list.tail = node
		list.count++
		record.componentNodes = append(record.componentNodes, node)
	}
}

func (w *ComponentWorld) unindexArchetypeLocked(record *archetypeRecord) {
	for _, node := range record.componentNodes {
		list := w.componentIndex[node.componentID]
		if list == nil {
			continue
		}
		if node.prev != nil {
			node.prev.next = node.next
		} else {
			list.head = node.next
		}
		if node.next != nil {
			node.next.prev = node.prev
		} else {
			list.tail = node.prev
		}
		list.count--
		if list.count == 0 {
			delete(w.componentIndex, node.componentID)
		}
	}
	record.componentNodes = nil
}

func (w *ComponentWorld) enqueueEmptyLocked(record *archetypeRecord) {
	if record.emptyQueued {
		return
	}
	record.emptyQueued = true
	record.emptyOrder = w.compactSequence
	w.compactSequence++
	record.emptyPrev = w.emptyTail
	record.emptyNext = nil
	if w.emptyTail != nil {
		w.emptyTail.emptyNext = record
	} else {
		w.emptyHead = record
	}
	w.emptyTail = record
	w.pending++
}

func (w *ComponentWorld) dequeueEmptyLocked(record *archetypeRecord) {
	if !record.emptyQueued {
		return
	}
	if record.emptyPrev != nil {
		record.emptyPrev.emptyNext = record.emptyNext
	} else {
		w.emptyHead = record.emptyNext
	}
	if record.emptyNext != nil {
		record.emptyNext.emptyPrev = record.emptyPrev
	} else {
		w.emptyTail = record.emptyPrev
	}
	record.emptyQueued = false
	record.emptyPrev = nil
	record.emptyNext = nil
	w.pending--
}

func (w *ComponentWorld) resetCacheLocked() {
	if len(w.cache) != 0 {
		w.cache = make(map[string]QueryResult)
	}
	w.stats.Cached = 0
}

func validConfig(cfg WorldConfig) bool {
	return cfg.MaxEntities > 0 && cfg.MaxArchetypes > 0 && cfg.MaxComponents > 0 && cfg.CompactBudget > 0
}

func canonicalSignature(components []string) ([]string, error) {
	if len(components) == 0 {
		return nil, ErrInvalidArgument
	}
	signature := cloneStrings(components)
	for _, componentID := range signature {
		if componentID == "" {
			return nil, ErrInvalidArgument
		}
	}
	sort.Strings(signature)
	for i := 1; i < len(signature); i++ {
		if signature[i] == signature[i-1] {
			return nil, ErrInvalidArgument
		}
	}
	return signature, nil
}

func canonicalStoredSignature(components []string, allowEmpty bool) ([]string, error) {
	if len(components) == 0 {
		if allowEmpty {
			return nil, nil
		}
		return nil, ErrBadSnapshot
	}
	signature := cloneStrings(components)
	for _, componentID := range signature {
		if componentID == "" {
			return nil, ErrBadSnapshot
		}
	}
	for i := 1; i < len(signature); i++ {
		if signature[i-1] >= signature[i] {
			return nil, ErrBadSnapshot
		}
	}
	return signature, nil
}

func signatureLabel(signature []string) string {
	needsEscaping := false
	for _, componentID := range signature {
		if strings.ContainsAny(componentID, `\+`) {
			needsEscaping = true
			break
		}
	}
	if !needsEscaping {
		return strings.Join(signature, "+")
	}
	var builder strings.Builder
	for i, componentID := range signature {
		if i > 0 {
			builder.WriteByte('+')
		}
		for j := 0; j < len(componentID); j++ {
			if componentID[j] == '\\' || componentID[j] == '+' {
				builder.WriteByte('\\')
			}
			builder.WriteByte(componentID[j])
		}
	}
	return builder.String()
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func cloneEntity(entity Entity) Entity {
	entity.Components = cloneStrings(entity.Components)
	return entity
}

func cloneArchetype(archetype Archetype) Archetype {
	archetype.Signature = cloneStrings(archetype.Signature)
	return archetype
}

func cloneQueryResult(result QueryResult) QueryResult {
	result.Signature = cloneStrings(result.Signature)
	result.Entities = cloneStrings(result.Entities)
	return result
}

func containsSorted(values []string, target string) bool {
	index := sort.SearchStrings(values, target)
	return index < len(values) && values[index] == target
}

func signatureContains(signature, query []string) bool {
	if len(query) > len(signature) {
		return false
	}
	for _, componentID := range query {
		if !containsSorted(signature, componentID) {
			return false
		}
	}
	return true
}

func lessSignature(a, b []string) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func equalSignatures(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
