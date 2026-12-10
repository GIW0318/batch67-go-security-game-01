package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the aura field board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSourceUnknown   = errors.New("aura source is not registered")
	ErrSourceExists    = errors.New("aura source is already registered")
	ErrSourceLimit     = errors.New("aura source capacity reached")
	ErrEntityUnknown   = errors.New("entity is not tracked")
	ErrEntityExists    = errors.New("entity is already tracked")
	ErrEntityLimit     = errors.New("entity capacity reached")
	ErrOutOfRange      = errors.New("entity is outside the source radius")
	ErrAlreadyApplied  = errors.New("source already affects the entity")
	ErrNotApplied      = errors.New("source does not affect the entity")
	ErrStaleSource     = errors.New("source generation is stale")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("board invariant violated")
)

// AuraConfig bounds one aura field board. StackCap is the number of effects
// one entity may carry at once; effects beyond the cap are trimmed by radius,
// strongest first. SweepBudget is the number of sources one reconcile pass may
// examine.
type AuraConfig struct {
	MaxSources  int
	MaxEntities int
	StackCap    int
	SweepBudget int
}

// SourceView reports the visible state of one aura source. Generation is the
// per-source generation, advanced by every accepted change of centre, radius
// or registration, and used to reject stale propagation requests.
type SourceView struct {
	SourceID   string
	Center     int
	Radius     int
	Effect     string
	Generation uint64
	Covered    int
	Revision   uint64
}

// EntityView reports the visible aura picture of one entity.
type EntityView struct {
	EntityID string
	Position int
	Effects  int
	Trimmed  int
	Revision uint64
}

// AuraEffect is one effect carried by an entity.
type AuraEffect struct {
	SourceID  string
	Effect    string
	SourceGen uint64
	Center    int
	Radius    int
}

// AuraReceipt is the outcome of one accepted propagation.
type AuraReceipt struct {
	SourceID  string
	EntityID  string
	Effect    string
	SourceGen uint64
	Position  int
	Effects   int
	Trimmed   bool // the propagated effect itself fell outside the stack cap
	Revision  uint64
}

// AuraSweepReport is the outcome of one bounded reconcile pass.
type AuraSweepReport struct {
	Examined   int
	Retracted  int
	BudgetLeft int
	Cursor     int // source index the next pass starts at
	Generation uint64
}

// AuraStats counts the activity of one aura field board.
type AuraStats struct {
	Sources    int
	Entities   int
	Effects    int // effect rows currently carried by tracked entities
	Propagated int64
	Retracted  int64
	Trimmed    int64
	Dropped    int64 // sources removed
	Rejected   int64
	Revision   uint64
	Generation uint64
}

// auraSource is one registered aura source plus the entities it currently
// affects.
type auraSource struct {
	id      string
	center  int
	radius  int
	effect  string
	gen     uint64
	applied map[string]struct{}
}

// auraEntity is one tracked entity plus its effect stack in rank order.
type auraEntity struct {
	id       string
	position int
	effects  []AuraEffect
	trimmed  int
	revision uint64
}

// AuraFieldBoard arbitrates aura sources, entity positions, the materialised
// effect stacks, the affected index shared by both directions and the bounded
// reconcile pass.
type AuraFieldBoard struct {
	cfg AuraConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sources    map[string]*auraSource
	entities   map[string]*auraEntity
	cursor     int
	order      []string
	tombstones map[string]uint64
	stats      AuraStats
}

// NewAuraFieldBoard builds a usable, empty board with the given bounds. The
// board starts at generation 1 and revision 0.
func NewAuraFieldBoard(cfg AuraConfig) *AuraFieldBoard {
	return &AuraFieldBoard{
		cfg:        cfg,
		generation: 1,
		sources:    make(map[string]*auraSource),
		entities:   make(map[string]*auraEntity),
		tombstones: make(map[string]uint64),
		stats:      AuraStats{Generation: 1},
	}
}

// Config returns the bounds the board was built with.
func (b *AuraFieldBoard) Config() AuraConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds without touching sources, entities or already
// propagated effects. Every bound must be positive and a successful
// configuration advances the generation. A bound may be narrowed below the
// current population; existing records are preserved and later registrations
// are rejected until the population fits again.
func (b *AuraFieldBoard) Configure(cfg AuraConfig) error {
	if cfg.MaxSources <= 0 || cfg.MaxEntities <= 0 || cfg.StackCap <= 0 || cfg.SweepBudget <= 0 {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = cfg
	b.generation++
	b.stats.Generation = b.generation
	return nil
}

// Generation reports the current coverage generation of the board.
func (b *AuraFieldBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current revision of the board.
func (b *AuraFieldBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the board.
func (b *AuraFieldBoard) Stats() AuraStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// AddSource registers one aura source with a centre, a radius and an effect
// name. The identifiers must not be empty, the radius must be positive, the
// identifier must be unused and the source must fit MaxSources. A new source
// starts at generation 1 and covers no entity. An accepted registration
// advances the revision and the coverage generation.
func (b *AuraFieldBoard) AddSource(sourceID string, center, radius int, effect string) (SourceView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sourceID == "" || radius <= 0 || effect == "" {
		b.stats.Rejected++
		return SourceView{}, ErrInvalidArgument
	}
	if _, exists := b.sources[sourceID]; exists {
		b.stats.Rejected++
		return SourceView{}, ErrSourceExists
	}
	if len(b.sources) >= b.cfg.MaxSources {
		b.stats.Rejected++
		return SourceView{}, ErrSourceLimit
	}

	gen := uint64(1)
	if previous, removed := b.tombstones[sourceID]; removed && previous > 0 {
		gen = previous + 1
	}
	source := &auraSource{
		id:      sourceID,
		center:  center,
		radius:  radius,
		effect:  effect,
		gen:     gen,
		applied: make(map[string]struct{}),
	}
	b.sources[sourceID] = source
	b.order = append(b.order, sourceID)
	delete(b.tombstones, sourceID)
	b.revision++
	b.generation++
	b.stats.Sources = len(b.sources)
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return b.sourceView(source), nil
}

// RemoveSource unregisters one aura source and retracts its effect from every
// entity that still carries it. The source generation is not reused. An
// accepted removal advances the revision and the coverage generation.
func (b *AuraFieldBoard) RemoveSource(sourceID string) (SourceView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sourceID == "" {
		b.stats.Rejected++
		return SourceView{}, ErrInvalidArgument
	}
	source, exists := b.sources[sourceID]
	if !exists {
		b.stats.Rejected++
		return SourceView{}, ErrSourceUnknown
	}

	for entityID := range source.applied {
		entity := b.entities[entityID]
		if entity == nil {
			delete(source.applied, entityID)
			continue
		}
		if index := effectIndex(entity, sourceID); index >= 0 {
			b.removeEffectAt(entity, index, true)
		}
		delete(source.applied, entityID)
	}
	delete(b.sources, sourceID)
	b.tombstones[sourceID] = source.gen
	b.removeOrderValue(sourceID)
	b.revision++
	b.generation++
	b.stats.Sources = len(b.sources)
	b.stats.Dropped++
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation

	view := SourceView{
		SourceID:   source.id,
		Center:     source.center,
		Radius:     source.radius,
		Effect:     source.effect,
		Generation: source.gen,
		Covered:    0,
		Revision:   b.revision,
	}
	return view, nil
}

// MoveSource moves one source to a new centre and advances its generation.
// Effects the source had applied to entities that fall outside the new range
// are retracted; effects on entities that stay in range keep their place and
// carry the new generation. An accepted move advances the revision.
func (b *AuraFieldBoard) MoveSource(sourceID string, center int) (SourceView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sourceID == "" {
		b.stats.Rejected++
		return SourceView{}, ErrInvalidArgument
	}
	source, exists := b.sources[sourceID]
	if !exists {
		b.stats.Rejected++
		return SourceView{}, ErrSourceUnknown
	}

	source.center = center
	source.gen++
	b.applySourceGeometry(source)
	b.revision++
	b.generation++
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return b.sourceView(source), nil
}

// SetRadius changes the radius of one source and advances its generation.
// Effects the source had applied to entities that fall outside the new radius
// are retracted; effects on entities that stay in range are kept. The radius
// must be positive. An accepted change advances the revision.
func (b *AuraFieldBoard) SetRadius(sourceID string, radius int) (SourceView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sourceID == "" || radius <= 0 {
		b.stats.Rejected++
		return SourceView{}, ErrInvalidArgument
	}
	source, exists := b.sources[sourceID]
	if !exists {
		b.stats.Rejected++
		return SourceView{}, ErrSourceUnknown
	}

	source.radius = radius
	source.gen++
	b.applySourceGeometry(source)
	b.revision++
	b.generation++
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return b.sourceView(source), nil
}

// Source reports one registered source.
func (b *AuraFieldBoard) Source(sourceID string) (SourceView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	source, exists := b.sources[sourceID]
	if !exists {
		return SourceView{}, false
	}
	return b.sourceView(source), true
}

// Sources reports every registered source in ascending identifier order.
func (b *AuraFieldBoard) Sources() []SourceView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.sources))
	for id := range b.sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]SourceView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.sourceView(b.sources[id]))
	}
	return views
}

// Enter registers one entity at a position. The identifier must not be empty,
// the identifier must be unused and the entity must fit MaxEntities. Entering
// does not by itself apply any aura. An accepted registration advances the
// revision and the coverage generation.
func (b *AuraFieldBoard) Enter(entityID string, position int) (EntityView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entityID == "" {
		b.stats.Rejected++
		return EntityView{}, ErrInvalidArgument
	}
	if _, exists := b.entities[entityID]; exists {
		b.stats.Rejected++
		return EntityView{}, ErrEntityExists
	}
	if len(b.entities) >= b.cfg.MaxEntities {
		b.stats.Rejected++
		return EntityView{}, ErrEntityLimit
	}

	entity := &auraEntity{id: entityID, position: position}
	b.entities[entityID] = entity
	b.revision++
	b.generation++
	entity.revision = b.revision
	b.stats.Entities = len(b.entities)
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return b.entityView(entity), nil
}

// Leave removes one entity together with every effect it carries and clears it
// from the affected sets of the sources. An accepted removal advances the
// revision and the coverage generation.
func (b *AuraFieldBoard) Leave(entityID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entityID == "" {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	entity, exists := b.entities[entityID]
	if !exists {
		b.stats.Rejected++
		return ErrEntityUnknown
	}

	for _, effect := range entity.effects {
		if source := b.sources[effect.SourceID]; source != nil {
			delete(source.applied, entityID)
		}
		b.stats.Effects--
		b.stats.Retracted++
	}
	delete(b.entities, entityID)
	b.revision++
	b.generation++
	b.stats.Entities = len(b.entities)
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return nil
}

// Move moves one entity to a new position and retracts every effect whose
// source no longer covers the entity. Effects whose source still covers the
// new position are kept. An accepted move advances the revision.
func (b *AuraFieldBoard) Move(entityID string, position int) (EntityView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if entityID == "" {
		b.stats.Rejected++
		return EntityView{}, ErrInvalidArgument
	}
	entity, exists := b.entities[entityID]
	if !exists {
		b.stats.Rejected++
		return EntityView{}, ErrEntityUnknown
	}

	entity.position = position
	b.retractUncoveredEntityEffects(entity)
	b.revision++
	b.generation++
	entity.revision = b.revision
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return b.entityView(entity), nil
}

// Entity reports one tracked entity.
func (b *AuraFieldBoard) Entity(entityID string) (EntityView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entity, exists := b.entities[entityID]
	if !exists {
		return EntityView{}, false
	}
	return b.entityView(entity), true
}

// Entities reports every tracked entity in ascending identifier order.
func (b *AuraFieldBoard) Entities() []EntityView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.entities))
	for id := range b.entities {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]EntityView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.entityView(b.entities[id]))
	}
	return views
}

// Propagate applies the effect of one source to one entity. The source must
// exist, the expected generation must match the current source generation, the
// entity must exist and its position must lie within the source radius, and
// the source must not already affect the entity. The effect is inserted into
// the entity stack and the stack is trimmed to StackCap by radius, strongest
// first; the receipt reports whether the propagated effect itself was trimmed.
// An accepted propagation advances the revision and the coverage generation.
func (b *AuraFieldBoard) Propagate(sourceID, entityID string, expectedGen uint64) (AuraReceipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sourceID == "" || entityID == "" {
		b.stats.Rejected++
		return AuraReceipt{}, ErrInvalidArgument
	}
	source, exists := b.sources[sourceID]
	if !exists {
		b.stats.Rejected++
		return AuraReceipt{}, ErrSourceUnknown
	}
	entity, exists := b.entities[entityID]
	if !exists {
		b.stats.Rejected++
		return AuraReceipt{}, ErrEntityUnknown
	}
	if expectedGen != source.gen {
		b.stats.Rejected++
		return AuraReceipt{}, ErrStaleSource
	}
	if _, applied := source.applied[entityID]; applied {
		b.stats.Rejected++
		return AuraReceipt{}, ErrAlreadyApplied
	}
	if !withinRadius(source.center, source.radius, entity.position) {
		b.stats.Rejected++
		return AuraReceipt{}, ErrOutOfRange
	}

	effect := AuraEffect{
		SourceID:  sourceID,
		Effect:    source.effect,
		SourceGen: source.gen,
		Center:    source.center,
		Radius:    source.radius,
	}
	entity.effects = append(entity.effects, effect)
	source.applied[entityID] = struct{}{}
	b.stats.Effects++
	b.stats.Propagated++
	b.sortStack(entity)
	trimmedAway := b.trimStack(entity, sourceID)
	entity.revision = b.revision
	b.revision++
	b.generation++
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation

	return AuraReceipt{
		SourceID:  sourceID,
		EntityID:  entityID,
		Effect:    effect.Effect,
		SourceGen: effect.SourceGen,
		Position:  entity.position,
		Effects:   len(entity.effects),
		Trimmed:   trimmedAway,
		Revision:  b.revision,
	}, nil
}

// Retract removes the effect of one source from one entity. The source and the
// entity must exist and the source must currently affect the entity. An
// accepted retraction advances the revision and the coverage generation.
func (b *AuraFieldBoard) Retract(sourceID, entityID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sourceID == "" || entityID == "" {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	source, exists := b.sources[sourceID]
	if !exists {
		b.stats.Rejected++
		return ErrSourceUnknown
	}
	entity, exists := b.entities[entityID]
	if !exists {
		b.stats.Rejected++
		return ErrEntityUnknown
	}
	if _, applied := source.applied[entityID]; !applied {
		b.stats.Rejected++
		return ErrNotApplied
	}
	index := effectIndex(entity, sourceID)
	if index < 0 {
		delete(source.applied, entityID)
		b.stats.Rejected++
		return ErrNotApplied
	}
	b.removeEffectAt(entity, index, true)
	b.revision++
	b.generation++
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return nil
}

// Coverage reports the effect stack one entity currently carries, strongest
// first. Effects dropped by the stack cap are not part of the result.
func (b *AuraFieldBoard) Coverage(entityID string) []AuraEffect {
	b.mu.Lock()
	defer b.mu.Unlock()
	entity, exists := b.entities[entityID]
	if !exists {
		return nil
	}
	return append([]AuraEffect(nil), entity.effects...)
}

// Affected reports, in ascending identifier order, every entity one source
// currently affects.
func (b *AuraFieldBoard) Affected(sourceID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	source, exists := b.sources[sourceID]
	if !exists {
		return nil
	}
	ids := make([]string, 0, len(source.applied))
	for id := range source.applied {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// SourcesOf reports, in ascending identifier order, every source that
// currently affects one entity.
func (b *AuraFieldBoard) SourcesOf(entityID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	entity, exists := b.entities[entityID]
	if !exists {
		return nil
	}
	ids := make([]string, 0, len(entity.effects))
	for _, effect := range entity.effects {
		ids = append(ids, effect.SourceID)
	}
	sort.Strings(ids)
	return ids
}

// Trimmed reports how many effects one entity has dropped because of the
// stack cap.
func (b *AuraFieldBoard) Trimmed(entityID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	entity, exists := b.entities[entityID]
	if !exists {
		return 0
	}
	return entity.trimmed
}

// Sweep reconciles at most SweepBudget sources, oldest first. For every
// examined source it retracts effects whose entity left the radius and effects
// that carry an older source generation. The pass continues where the previous
// pass stopped and wraps around at the end of the source table. A pass that
// retracts anything advances the coverage generation.
func (b *AuraFieldBoard) Sweep() (AuraSweepReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.SweepBudget
	if len(b.order) == 0 {
		b.cursor = 0
		return AuraSweepReport{BudgetLeft: budget, Cursor: 0, Generation: b.generation}, nil
	}
	if b.cursor < 0 || b.cursor >= len(b.order) {
		b.cursor = 0
	}

	start := b.cursor
	remaining := len(b.order) - start
	take := budget
	if take > remaining {
		take = remaining
	}
	examined := 0
	retracted := 0
	for offset := 0; offset < take; offset++ {
		sourceID := b.order[start+offset]
		source := b.sources[sourceID]
		if source == nil {
			continue
		}
		examined++
		for entityID := range source.applied {
			entity := b.entities[entityID]
			if entity == nil {
				delete(source.applied, entityID)
				continue
			}
			index := effectIndex(entity, sourceID)
			if index < 0 {
				delete(source.applied, entityID)
				continue
			}
			effect := entity.effects[index]
			if effect.SourceGen == source.gen && withinRadius(source.center, source.radius, entity.position) {
				continue
			}
			b.removeEffectAt(entity, index, true)
			retracted++
		}
	}

	next := start + take
	if next >= len(b.order) {
		b.cursor = 0
	} else {
		b.cursor = next
	}
	budgetLeft := budget - take
	if budgetLeft < 0 {
		budgetLeft = 0
	}
	if retracted > 0 {
		b.revision++
		b.generation++
		b.stats.Revision = b.revision
		b.stats.Generation = b.generation
	}
	return AuraSweepReport{
		Examined:   examined,
		Retracted:  retracted,
		BudgetLeft: budgetLeft,
		Cursor:     b.cursor,
		Generation: b.generation,
	}, nil
}

// Validate checks that every source, entity, effect stack, affected set,
// generation and counter agrees with the tracked records.
func (b *AuraFieldBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := validateAuraState(b.cfg, b.generation, b.revision, b.sources, b.entities, b.order, b.cursor, b.tombstones, b.stats); err != nil {
		return ErrInvariant
	}
	return nil
}

// Snapshot exports the board as opaque bytes. The payload carries the bounds,
// the sources with their generations, the entities with their effect stacks,
// the affected index and the counters.
func (b *AuraFieldBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	state := auraSnapshotState{
		Config:     b.cfg,
		Generation: b.generation,
		Revision:   b.revision,
		Cursor:     b.cursor,
		Order:      append([]string(nil), b.order...),
		Tombstones: make(map[string]uint64, len(b.tombstones)),
		Stats:      b.stats,
	}
	for id, gen := range b.tombstones {
		state.Tombstones[id] = gen
	}

	sourceIDs := make([]string, 0, len(b.sources))
	for id := range b.sources {
		sourceIDs = append(sourceIDs, id)
	}
	sort.Strings(sourceIDs)
	state.Sources = make([]auraSnapshotSource, 0, len(sourceIDs))
	for _, id := range sourceIDs {
		source := b.sources[id]
		applied := make([]string, 0, len(source.applied))
		for entityID := range source.applied {
			applied = append(applied, entityID)
		}
		sort.Strings(applied)
		state.Sources = append(state.Sources, auraSnapshotSource{
			ID:      source.id,
			Center:  source.center,
			Radius:  source.radius,
			Effect:  source.effect,
			Gen:     source.gen,
			Applied: applied,
		})
	}

	entityIDs := make([]string, 0, len(b.entities))
	for id := range b.entities {
		entityIDs = append(entityIDs, id)
	}
	sort.Strings(entityIDs)
	state.Entities = make([]auraSnapshotEntity, 0, len(entityIDs))
	for _, id := range entityIDs {
		entity := b.entities[id]
		state.Entities = append(state.Entities, auraSnapshotEntity{
			ID:       entity.id,
			Position: entity.position,
			Effects:  append([]AuraEffect(nil), entity.effects...),
			Trimmed:  entity.trimmed,
		})
	}

	body, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	header := auraSnapshotMagic + hex.EncodeToString(sum[:]) + "\n"
	payload := make([]byte, 0, len(header)+len(body))
	payload = append(payload, header...)
	payload = append(payload, body...)
	return payload, nil
}

// Restore replaces the whole board state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (b *AuraFieldBoard) Restore(data []byte) error {
	state, err := decodeAuraSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	sources := make(map[string]*auraSource, len(state.Sources))
	for _, stored := range state.Sources {
		if stored.ID == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := sources[stored.ID]; duplicate {
			return ErrBadSnapshot
		}
		source := &auraSource{
			id:      stored.ID,
			center:  stored.Center,
			radius:  stored.Radius,
			effect:  stored.Effect,
			gen:     stored.Gen,
			applied: make(map[string]struct{}, len(stored.Applied)),
		}
		for _, entityID := range stored.Applied {
			if _, duplicate := source.applied[entityID]; duplicate {
				return ErrBadSnapshot
			}
			source.applied[entityID] = struct{}{}
		}
		sources[stored.ID] = source
	}
	entities := make(map[string]*auraEntity, len(state.Entities))
	for _, stored := range state.Entities {
		if stored.ID == "" || stored.Trimmed < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := entities[stored.ID]; duplicate {
			return ErrBadSnapshot
		}
		entities[stored.ID] = &auraEntity{
			id:       stored.ID,
			position: stored.Position,
			effects:  append([]AuraEffect(nil), stored.Effects...),
			trimmed:  stored.Trimmed,
		}
	}
	order := append([]string(nil), state.Order...)
	tombstones := make(map[string]uint64, len(state.Tombstones))
	for id, gen := range state.Tombstones {
		if id == "" {
			return ErrBadSnapshot
		}
		tombstones[id] = gen
	}
	if err := validateAuraState(state.Config, state.Generation, state.Revision, sources, entities, order, state.Cursor, tombstones, state.Stats); err != nil {
		return ErrBadSnapshot
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = state.Config
	b.generation = state.Generation
	b.revision = state.Revision
	b.sources = sources
	b.entities = entities
	b.cursor = state.Cursor
	b.order = order
	b.tombstones = tombstones
	b.stats = state.Stats
	return nil
}

const auraSnapshotMagic = "AURA-SNAP-1:"

type auraSnapshotSource struct {
	ID      string   `json:"id"`
	Center  int      `json:"center"`
	Radius  int      `json:"radius"`
	Effect  string   `json:"effect"`
	Gen     uint64   `json:"gen"`
	Applied []string `json:"applied"`
}

type auraSnapshotEntity struct {
	ID       string       `json:"id"`
	Position int          `json:"position"`
	Effects  []AuraEffect `json:"effects"`
	Trimmed  int          `json:"trimmed"`
}

type auraSnapshotState struct {
	Config     AuraConfig           `json:"config"`
	Generation uint64               `json:"generation"`
	Revision   uint64               `json:"revision"`
	Cursor     int                  `json:"cursor"`
	Order      []string             `json:"order"`
	Tombstones map[string]uint64    `json:"tombstones"`
	Sources    []auraSnapshotSource `json:"sources"`
	Entities   []auraSnapshotEntity `json:"entities"`
	Stats      AuraStats            `json:"stats"`
}

func decodeAuraSnapshot(data []byte) (*auraSnapshotState, error) {
	if !bytes.HasPrefix(data, []byte(auraSnapshotMagic)) {
		return nil, ErrBadSnapshot
	}
	rest := data[len(auraSnapshotMagic):]
	newline := bytes.IndexByte(rest, '\n')
	if newline < 0 {
		return nil, ErrBadSnapshot
	}
	sumText := string(rest[:newline])
	if len(sumText) != sha256.Size*2 {
		return nil, ErrBadSnapshot
	}
	expected, err := hex.DecodeString(sumText)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	body := rest[newline+1:]
	if len(body) == 0 {
		return nil, ErrBadSnapshot
	}
	actual := sha256.Sum256(body)
	if !bytes.Equal(expected, actual[:]) {
		return nil, ErrBadSnapshot
	}
	var state auraSnapshotState
	if err := json.Unmarshal(body, &state); err != nil {
		return nil, ErrBadSnapshot
	}
	return &state, nil
}

func (b *AuraFieldBoard) sourceView(source *auraSource) SourceView {
	return SourceView{
		SourceID:   source.id,
		Center:     source.center,
		Radius:     source.radius,
		Effect:     source.effect,
		Generation: source.gen,
		Covered:    len(source.applied),
		Revision:   b.revision,
	}
}

func (b *AuraFieldBoard) entityView(entity *auraEntity) EntityView {
	revision := entity.revision
	if revision == 0 {
		revision = b.revision
	}
	return EntityView{
		EntityID: entity.id,
		Position: entity.position,
		Effects:  len(entity.effects),
		Trimmed:  entity.trimmed,
		Revision: revision,
	}
}

func withinRadius(center, radius, position int) bool {
	distance := int64(center) - int64(position)
	if distance < 0 {
		distance = -distance
	}
	return distance <= int64(radius)
}

func effectIndex(entity *auraEntity, sourceID string) int {
	for index := range entity.effects {
		if entity.effects[index].SourceID == sourceID {
			return index
		}
	}
	return -1
}

func (b *AuraFieldBoard) sortStack(entity *auraEntity) {
	sort.Slice(entity.effects, func(i, j int) bool {
		left := entity.effects[i]
		right := entity.effects[j]
		if left.Radius != right.Radius {
			return left.Radius > right.Radius
		}
		return left.SourceID < right.SourceID
	})
}

func (b *AuraFieldBoard) removeEffectAt(entity *auraEntity, index int, countRetraction bool) AuraEffect {
	effect := entity.effects[index]
	if source := b.sources[effect.SourceID]; source != nil {
		delete(source.applied, entity.id)
	}
	copy(entity.effects[index:], entity.effects[index+1:])
	entity.effects = entity.effects[:len(entity.effects)-1]
	b.stats.Effects--
	if countRetraction {
		b.stats.Retracted++
	}
	return effect
}

func (b *AuraFieldBoard) trimStack(entity *auraEntity, propagatedSource string) bool {
	for len(entity.effects) > b.cfg.StackCap {
		index := len(entity.effects) - 1
		effect := entity.effects[index]
		if source := b.sources[effect.SourceID]; source != nil {
			delete(source.applied, entity.id)
		}
		entity.effects = entity.effects[:index]
		b.stats.Effects--
		b.stats.Trimmed++
		entity.trimmed++
	}
	index := effectIndex(entity, propagatedSource)
	return index < 0
}

func (b *AuraFieldBoard) retractUncoveredEntityEffects(entity *auraEntity) {
	for index := 0; index < len(entity.effects); {
		effect := entity.effects[index]
		source := b.sources[effect.SourceID]
		if source == nil || !withinRadius(source.center, source.radius, entity.position) {
			b.removeEffectAt(entity, index, true)
			continue
		}
		entity.effects[index].Effect = source.effect
		entity.effects[index].SourceGen = source.gen
		entity.effects[index].Center = source.center
		entity.effects[index].Radius = source.radius
		index++
	}
	b.sortStack(entity)
}

func (b *AuraFieldBoard) applySourceGeometry(source *auraSource) {
	for entityID := range source.applied {
		entity := b.entities[entityID]
		if entity == nil {
			delete(source.applied, entityID)
			continue
		}
		index := effectIndex(entity, source.id)
		if index < 0 {
			delete(source.applied, entityID)
			continue
		}
		if !withinRadius(source.center, source.radius, entity.position) {
			b.removeEffectAt(entity, index, true)
			continue
		}
		entity.effects[index].Effect = source.effect
		entity.effects[index].SourceGen = source.gen
		entity.effects[index].Center = source.center
		entity.effects[index].Radius = source.radius
		b.sortStack(entity)
	}
}

func (b *AuraFieldBoard) removeOrderValue(sourceID string) {
	index := -1
	for position, id := range b.order {
		if id == sourceID {
			index = position
			break
		}
	}
	if index < 0 {
		return
	}
	copy(b.order[index:], b.order[index+1:])
	b.order = b.order[:len(b.order)-1]
	if len(b.order) == 0 {
		b.cursor = 0
		return
	}
	if b.cursor > index {
		b.cursor--
	} else if b.cursor >= len(b.order) {
		b.cursor = 0
	}
}

func validateAuraState(cfg AuraConfig, generation, revision uint64, sources map[string]*auraSource, entities map[string]*auraEntity, order []string, cursor int, tombstones map[string]uint64, stats AuraStats) error {
	if cfg.MaxSources <= 0 || cfg.MaxEntities <= 0 || cfg.StackCap <= 0 || cfg.SweepBudget <= 0 || generation == 0 {
		return ErrInvariant
	}
	if sources == nil || entities == nil || tombstones == nil {
		return ErrInvariant
	}
	if stats.Sources != len(sources) || stats.Entities != len(entities) || stats.Revision != revision || stats.Generation != generation {
		return ErrInvariant
	}
	if stats.Effects < 0 || stats.Propagated < 0 || stats.Retracted < 0 || stats.Trimmed < 0 || stats.Dropped < 0 || stats.Rejected < 0 {
		return ErrInvariant
	}
	if len(order) != len(sources) {
		return ErrInvariant
	}
	seenOrder := make(map[string]struct{}, len(order))
	for _, id := range order {
		if _, exists := sources[id]; !exists {
			return ErrInvariant
		}
		if _, duplicate := seenOrder[id]; duplicate {
			return ErrInvariant
		}
		seenOrder[id] = struct{}{}
	}
	if len(order) == 0 {
		if cursor != 0 {
			return ErrInvariant
		}
	} else if cursor < 0 || cursor >= len(order) {
		return ErrInvariant
	}
	for id, source := range sources {
		if id == "" || source == nil || source.id != id || source.radius <= 0 || source.effect == "" || source.gen == 0 || source.applied == nil {
			return ErrInvariant
		}
		if _, active := tombstones[id]; active {
			return ErrInvariant
		}
		for entityID := range source.applied {
			entity, exists := entities[entityID]
			if !exists || effectIndex(entity, id) < 0 {
				return ErrInvariant
			}
		}
	}
	for id, gen := range tombstones {
		if id == "" || gen == 0 {
			return ErrInvariant
		}
	}

	totalEffects := 0
	totalTrimmed := 0
	for id, entity := range entities {
		if id == "" || entity == nil || entity.id != id || entity.trimmed < 0 {
			return ErrInvariant
		}
		totalTrimmed += entity.trimmed
		seenSources := make(map[string]struct{}, len(entity.effects))
		for index, effect := range entity.effects {
			source, exists := sources[effect.SourceID]
			if !exists {
				return ErrInvariant
			}
			if effect.SourceGen != source.gen || effect.Center != source.center || effect.Radius != source.radius || effect.Effect != source.effect {
				return ErrInvariant
			}
			if _, duplicate := seenSources[effect.SourceID]; duplicate {
				return ErrInvariant
			}
			seenSources[effect.SourceID] = struct{}{}
			if _, applied := source.applied[id]; !applied {
				return ErrInvariant
			}
			if index > 0 {
				previous := entity.effects[index-1]
				if previous.Radius < effect.Radius {
					return ErrInvariant
				}
				if previous.Radius == effect.Radius && previous.SourceID > effect.SourceID {
					return ErrInvariant
				}
			}
		}
		totalEffects += len(entity.effects)
	}
	if stats.Effects != totalEffects || stats.Trimmed < int64(totalTrimmed) {
		return ErrInvariant
	}
	return nil
}
