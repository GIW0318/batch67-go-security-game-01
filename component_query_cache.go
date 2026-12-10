package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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

// archetypeRecord is one signature record plus its live members.
type archetypeRecord struct {
	archetype Archetype
	members   map[string]struct{}
	sequence  uint64
}

// entityRecord is one live entity.
type entityRecord struct {
	entity   Entity
	sequence uint64
}

// ComponentWorld arbitrates entity spawning, component attachment, archetype
// membership, the exact-signature query cache and the compaction queue shared
// by the query and mutation paths.
type ComponentWorld struct {
	cfg WorldConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	entities   map[string]*entityRecord
	archetypes map[string]*archetypeRecord
	components map[string]int
	cache      map[string]QueryResult
	stats      WorldStats
}

// NewComponentWorld builds a usable, empty world with the given bounds. The
// world starts at generation 1 and revision 0.
func NewComponentWorld(cfg WorldConfig) *ComponentWorld {
	return &ComponentWorld{
		cfg:        cfg,
		generation: 1,
		entities:   make(map[string]*entityRecord),
		archetypes: make(map[string]*archetypeRecord),
		components: make(map[string]int),
		cache:      make(map[string]QueryResult),
		stats:      WorldStats{Generation: 1},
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
	return 0
}

// Entity reports one live entity. The returned component signature is a
// detached copy.
func (w *ComponentWorld) Entity(entityID string) (Entity, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return Entity{}, false
}

// Entities reports every live entity in ascending identifier order.
func (w *ComponentWorld) Entities() []Entity {
	w.mu.Lock()
	defer w.mu.Unlock()
	return nil
}

// EntitiesWith reports, in ascending entity order, every live entity carrying
// one component.
func (w *ComponentWorld) EntitiesWith(componentID string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return nil
}

// Archetype reports one archetype record by label.
func (w *ComponentWorld) Archetype(label string) (Archetype, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return Archetype{}, false
}

// ArchetypeOf reports the archetype record of one live entity. An entity with
// no components has no archetype.
func (w *ComponentWorld) ArchetypeOf(entityID string) (Archetype, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return Archetype{}, false
}

// Archetypes reports every archetype record in ascending label order,
// including empty records that have not been compacted yet.
func (w *ComponentWorld) Archetypes() []Archetype {
	w.mu.Lock()
	defer w.mu.Unlock()
	return nil
}

// Signatures reports every archetype label in ascending order, including empty
// records that have not been compacted yet.
func (w *ComponentWorld) Signatures() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return nil
}

// Query reports the live entities whose component signature exactly matches
// the queried signature, in ascending identifier order. The signature is
// canonicalised; empty identifiers and duplicate components are rejected. The
// answer is cached by signature and must never be served from a result produced
// before a component or entity change. The returned views are detached copies.
func (w *ComponentWorld) Query(components []string) (QueryResult, error) {
	return QueryResult{}, errNotImplemented
}

// Results reports the cached answer for one signature without recomputing it.
// It reports false when no fresh answer is cached. The returned views are
// detached copies.
func (w *ComponentWorld) Results(components []string) (QueryResult, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return QueryResult{}, false
}

// Configure replaces the bounds without touching entities, components,
// archetypes or cached answers. Every bound must be positive. MaxEntities,
// MaxArchetypes and MaxComponents may become smaller than the current world:
// existing records are preserved and only new entities, archetypes and
// component types are bounded. A successful configuration advances the
// generation and the revision.
func (w *ComponentWorld) Configure(cfg WorldConfig) error {
	return errNotImplemented
}

// Spawn registers one live entity with no components. The identifier must not
// be empty and must be unused and the world must stay within MaxEntities. The
// errors are ErrInvalidArgument, ErrEntityExists and ErrEntityLimit. A fresh
// entity records the current generation. An accepted spawn advances the
// revision, clears every cached answer and leaves the generation unchanged.
func (w *ComponentWorld) Spawn(entityID string) (Entity, error) {
	return Entity{}, errNotImplemented
}

// Despawn removes one live entity from its archetype and from the component
// index. The identifier must exist; the errors are ErrInvalidArgument and
// ErrEntityUnknown. An accepted despawn advances the revision, clears every
// cached answer and leaves the generation unchanged. The archetype record stays
// until a compaction pass removes it.
func (w *ComponentWorld) Despawn(entityID string) (Entity, error) {
	return Entity{}, errNotImplemented
}

// AddComponent attaches one component to one live entity. The identifiers must
// not be empty, the entity must exist, the component must not already be
// attached, a new component type must stay within MaxComponents and a new
// archetype must stay within MaxArchetypes. The errors are ErrInvalidArgument,
// ErrEntityUnknown, ErrComponentExists, ErrComponentLimit and ErrArchetypeLimit.
// An accepted change moves the entity to its new archetype, advances the
// revision and clears every cached answer.
func (w *ComponentWorld) AddComponent(entityID, componentID string) (Entity, error) {
	return Entity{}, errNotImplemented
}

// RemoveComponent detaches one component from one live entity. The identifiers
// must not be empty, the entity must exist and the component must be attached;
// the errors are ErrInvalidArgument, ErrEntityUnknown and ErrComponentMissing.
// An accepted change moves the entity to its smaller archetype, advances the
// revision and clears every cached answer.
func (w *ComponentWorld) RemoveComponent(entityID, componentID string) (Entity, error) {
	return Entity{}, errNotImplemented
}

// Compact inspects at most CompactBudget empty archetype records and removes
// them together with their cached answers. It reports how many records the
// world held before and after the pass, how many it removed, how many empty
// records remain and how much of the budget was left. Compaction changes
// neither the generation nor the revision.
func (w *ComponentWorld) Compact() (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// Snapshot exports the world as opaque bytes. The payload carries the bounds,
// the generation, the revision, every entity, every archetype record, the
// component type counts and the operation counters.
func (w *ComponentWorld) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole world state with one snapshot atomically. Every
// archetype record and entity signature is restored exactly as recorded, even
// when the record count exceeds the configured archetype bound. The query cache
// is empty after a restore. A malformed payload is rejected with ErrBadSnapshot
// and leaves the current state untouched.
func (w *ComponentWorld) Restore(data []byte) error {
	return errNotImplemented
}
