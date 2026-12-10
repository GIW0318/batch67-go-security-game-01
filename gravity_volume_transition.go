package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the gravity volume ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrZoneUnknown     = errors.New("zone is not registered")
	ErrZoneExists      = errors.New("zone is already registered")
	ErrZoneDisabled    = errors.New("zone is disabled")
	ErrZoneOverlap     = errors.New("zone overlaps an active zone")
	ErrZoneLimit       = errors.New("zone capacity reached")
	ErrEntityUnknown   = errors.New("entity is not tracked")
	ErrEntityExists    = errors.New("entity is already tracked")
	ErrEntityDetached  = errors.New("entity has no zone")
	ErrEntityLimit     = errors.New("entity capacity reached")
	ErrNoZone          = errors.New("no active zone covers the position")
	ErrOutsideZone     = errors.New("position is outside the target zone")
	ErrAlreadyInZone   = errors.New("entity already belongs to the zone")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("ledger invariant violated")
)

// Gravity directions accepted by a zone.
const (
	GravityDown = "down"
	GravityUp   = "up"
)

const (
	snapshotFormat  = "gravity-volume-ledger"
	snapshotVersion = 1
)

// GravityConfig bounds one gravity volume ledger.
type GravityConfig struct {
	MaxZones        int // zone records the ledger may hold, disabled records included
	MaxEntities     int // entities the ledger may track at once
	RebalanceBudget int // orphans one rebalance pass may inspect
}

// GravityZone is one registered vertical gravity volume. The half open
// interval [Low, High) is the band the zone owns.
type GravityZone struct {
	ID         string
	Low        int
	High       int
	Dir        string
	Strength   int
	Active     bool
	Generation uint64
	Members    int
}

// GravityEntity is one tracked body. Velocity is kept as a two component
// vector; the vertical component follows the field the body currently sits in.
type GravityEntity struct {
	ID             string
	Y              int
	VX             int
	VY             int
	ZoneID         string
	ZoneGeneration uint64
	Assigned       bool
	Revision       uint64
}

// GravityTransition is the outcome of one accepted zone to zone migration.
type GravityTransition struct {
	EntityID string
	FromZone string
	ToZone   string
	FromGen  uint64
	ToGen    uint64
	VX       int
	VY       int
	Revision uint64
}

// GravityDisableReport is the outcome of one accepted zone retirement.
type GravityDisableReport struct {
	ZoneID     string
	Orphaned   int // members that lost their zone in this retirement
	Generation uint64
	Revision   uint64
}

// GravityRebalanceReport is the outcome of one bounded rebalance pass.
type GravityRebalanceReport struct {
	Examined   int // orphans inspected in this pass
	Rehomed    int // orphans that found a zone
	Remaining  int // orphans still without a zone after the pass
	BudgetLeft int // orphans the pass was allowed to inspect but did not
	Generation uint64
}

// GravityStats counts the activity of one gravity volume ledger.
type GravityStats struct {
	Zones       int
	ActiveZones int
	Entities    int
	Assigned    int
	Orphans     int
	Transitions int64
	Rejected    int64
	Revision    uint64
	Generation  uint64
}

type gravityZoneState struct {
	zone      GravityZone
	members   map[string]struct{}
	lifecycle uint64
	retiredAt uint64
}

type gravityEntityState struct {
	entity GravityEntity
	seq    uint64
	prev   string
	next   string
}

type snapshotZoneRecord struct {
	Zone      GravityZone `json:"zone"`
	Members   []string    `json:"members"`
	Lifecycle uint64      `json:"lifecycle"`
	RetiredAt uint64      `json:"retired_at"`
}

type snapshotEntityRecord struct {
	Entity GravityEntity `json:"entity"`
	Seq    uint64        `json:"seq"`
}

type snapshotFile struct {
	Format     string                 `json:"format"`
	Version    int                    `json:"version"`
	Config     GravityConfig          `json:"config"`
	Generation uint64                 `json:"generation"`
	Revision   uint64                 `json:"revision"`
	Sequence   uint64                 `json:"sequence"`
	Stats      GravityStats           `json:"stats"`
	Zones      []snapshotZoneRecord   `json:"zones"`
	Entities   []snapshotEntityRecord `json:"entities"`
	Orphans    []string               `json:"orphans"`
	Checksum   string                 `json:"checksum"`
}

// GravityVolumeLedger arbitrates gravity zones, the entity assignments that
// follow them, the zone lookup index and the orphan queue shared by the
// migration and rebalance paths.
type GravityVolumeLedger struct {
	cfg GravityConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	zones      map[string]*gravityZoneState
	entities   map[string]*gravityEntityState
	active     []*gravityZoneState
	orphanHead string
	orphanTail string
	stats      GravityStats
}

// NewGravityVolumeLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at generation 1 and revision 0.
func NewGravityVolumeLedger(cfg GravityConfig) *GravityVolumeLedger {
	return &GravityVolumeLedger{
		cfg:        cfg,
		generation: 1,
		zones:      make(map[string]*gravityZoneState),
		entities:   make(map[string]*gravityEntityState),
		stats:      GravityStats{Generation: 1},
	}
}

func validConfig(cfg GravityConfig) bool {
	return cfg.MaxZones > 0 && cfg.MaxEntities > 0 && cfg.RebalanceBudget > 0
}

func validZoneShape(zone GravityZone) bool {
	return zone.ID != "" && zone.Low < zone.High &&
		(zone.Dir == GravityDown || zone.Dir == GravityUp) &&
		zone.Strength > 0
}

func coverZone(zone GravityZone, y int) bool {
	return zone.Low <= y && y < zone.High
}

func zoneView(state *gravityZoneState) GravityZone {
	zone := state.zone
	zone.Members = len(state.members)
	return zone
}

func (g *GravityVolumeLedger) rejectLocked(err error) error {
	g.stats.Rejected++
	return err
}

// Config returns the bounds the ledger was built with.
func (g *GravityVolumeLedger) Config() (GravityConfig, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg, nil
}

// Configure replaces the bounds without touching zones, entity assignments or
// the current position of the ledger. Every bound must be positive. A
// successful configuration advances the generation and the revision; existing
// records are preserved even when a new bound is smaller than the current
// population, and the new bounds govern later registrations only.
func (g *GravityVolumeLedger) Configure(cfg GravityConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validConfig(cfg) {
		return g.rejectLocked(ErrInvalidArgument)
	}
	g.cfg = cfg
	g.generation++
	g.revision++
	g.stats.Generation = g.generation
	g.stats.Revision = g.revision
	return nil
}

// Generation reports the current zone index generation.
func (g *GravityVolumeLedger) Generation() (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation, nil
}

// Revision reports the current revision of the ledger.
func (g *GravityVolumeLedger) Revision() (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.revision, nil
}

// Stats returns the counters of the ledger.
func (g *GravityVolumeLedger) Stats() (GravityStats, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats, nil
}

func (g *GravityVolumeLedger) activeAtLocked(y int) *gravityZoneState {
	low, high := 0, len(g.active)
	for low < high {
		mid := (low + high) / 2
		if g.active[mid].zone.Low <= y {
			low = mid + 1
		} else {
			high = mid
		}
	}
	if low == 0 {
		return nil
	}
	state := g.active[low-1]
	if coverZone(state.zone, y) {
		return state
	}
	return nil
}

func (g *GravityVolumeLedger) overlapsActiveLocked(low, high int) bool {
	position := sort.Search(len(g.active), func(i int) bool {
		return g.active[i].zone.Low >= low
	})
	if position < len(g.active) {
		zone := g.active[position].zone
		if low < zone.High && zone.Low < high {
			return true
		}
	}
	if position > 0 {
		zone := g.active[position-1].zone
		if zone.Low < high && low < zone.High {
			return true
		}
	}
	return false
}

func (g *GravityVolumeLedger) insertActiveLocked(state *gravityZoneState) {
	position := sort.Search(len(g.active), func(i int) bool {
		return g.active[i].zone.Low >= state.zone.Low
	})
	g.active = append(g.active, nil)
	copy(g.active[position+1:], g.active[position:])
	g.active[position] = state
}

func (g *GravityVolumeLedger) removeActiveLocked(zoneID string) {
	for index, state := range g.active {
		if state.zone.ID == zoneID {
			g.active = append(g.active[:index], g.active[index+1:]...)
			return
		}
	}
}

func addMemberLocked(state *gravityZoneState, entityID string) {
	if _, exists := state.members[entityID]; !exists {
		state.members[entityID] = struct{}{}
		state.zone.Members++
	}
}

func removeMemberLocked(state *gravityZoneState, entityID string) {
	if _, exists := state.members[entityID]; exists {
		delete(state.members, entityID)
		state.zone.Members--
	}
}

func (g *GravityVolumeLedger) enqueueOrphanLocked(entity *gravityEntityState) {
	id := entity.entity.ID
	entity.prev = g.orphanTail
	entity.next = ""
	if g.orphanTail != "" {
		g.entities[g.orphanTail].next = id
	} else {
		g.orphanHead = id
	}
	g.orphanTail = id
}

func (g *GravityVolumeLedger) removeOrphanLocked(entity *gravityEntityState) {
	if entity.prev != "" {
		if previous := g.entities[entity.prev]; previous != nil {
			previous.next = entity.next
		}
	} else {
		g.orphanHead = entity.next
	}
	if entity.next != "" {
		if next := g.entities[entity.next]; next != nil {
			next.prev = entity.prev
		}
	} else {
		g.orphanTail = entity.prev
	}
	entity.prev = ""
	entity.next = ""
}

func (g *GravityVolumeLedger) bumpRevisionLocked(entity *gravityEntityState) {
	g.revision++
	entity.entity.Revision = g.revision
	g.stats.Revision = g.revision
}

func reprojectVelocity(vertical int, from, target GravityZone) int {
	magnitude := vertical
	if magnitude < 0 {
		magnitude = -magnitude
	}
	scaled := magnitude * target.Strength / from.Strength
	if target.Dir == GravityDown {
		return -scaled
	}
	return scaled
}

func migrateEntityLocked(g *GravityVolumeLedger, entity *gravityEntityState, from *gravityZoneState, target *gravityZoneState, y int) GravityEntity {
	id := entity.entity.ID
	removeMemberLocked(from, id)
	entity.entity.VY = reprojectVelocity(entity.entity.VY, from.zone, target.zone)
	entity.entity.Y = y
	entity.entity.ZoneID = target.zone.ID
	entity.entity.ZoneGeneration = target.zone.Generation
	entity.entity.Assigned = true
	g.bumpRevisionLocked(entity)
	addMemberLocked(target, id)
	g.stats.Transitions++
	return entity.entity
}

func rehomeOrphanLocked(g *GravityVolumeLedger, entity *gravityEntityState, zone *gravityZoneState) GravityEntity {
	g.removeOrphanLocked(entity)
	entity.entity.Assigned = true
	entity.entity.ZoneID = zone.zone.ID
	entity.entity.ZoneGeneration = zone.zone.Generation
	g.bumpRevisionLocked(entity)
	addMemberLocked(zone, entity.entity.ID)
	g.stats.Assigned++
	g.stats.Orphans--
	return entity.entity
}

// AddZone registers one gravity volume.
func (g *GravityVolumeLedger) AddZone(zone GravityZone) (GravityZone, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validZoneShape(zone) {
		return GravityZone{}, g.rejectLocked(ErrInvalidArgument)
	}
	existing := g.zones[zone.ID]
	if existing != nil && existing.zone.Active {
		return GravityZone{}, g.rejectLocked(ErrZoneExists)
	}
	if existing == nil && len(g.zones) >= g.cfg.MaxZones {
		return GravityZone{}, g.rejectLocked(ErrZoneLimit)
	}
	if g.overlapsActiveLocked(zone.Low, zone.High) {
		return GravityZone{}, g.rejectLocked(ErrZoneOverlap)
	}

	g.generation++
	g.revision++
	newGeneration := g.generation
	newRevision := g.revision

	state := &gravityZoneState{
		zone: GravityZone{
			ID:         zone.ID,
			Low:        zone.Low,
			High:       zone.High,
			Dir:        zone.Dir,
			Strength:   zone.Strength,
			Active:     true,
			Generation: 1,
			Members:    0,
		},
		members:   make(map[string]struct{}),
		lifecycle: newGeneration,
	}
	if existing != nil {
		state.zone.Generation = existing.zone.Generation + 1
	}
	g.zones[zone.ID] = state
	g.insertActiveLocked(state)
	g.stats.Zones = len(g.zones)
	g.stats.ActiveZones++
	g.stats.Generation = newGeneration
	g.stats.Revision = newRevision
	return zoneView(state), nil
}

// Zone reports one registered zone, active or retired.
func (g *GravityVolumeLedger) Zone(zoneID string) (GravityZone, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.zones[zoneID]
	if !ok {
		return GravityZone{}, false, nil
	}
	return zoneView(state), true, nil
}

// Zones reports every registered zone in ascending identifier order.
func (g *GravityVolumeLedger) Zones() ([]GravityZone, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	result := make([]GravityZone, 0, len(g.zones))
	for _, state := range g.zones {
		result = append(result, zoneView(state))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

// ZoneAt reports the single active zone that covers one position.
func (g *GravityVolumeLedger) ZoneAt(y int) (GravityZone, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	state := g.activeAtLocked(y)
	if state == nil {
		return GravityZone{}, false, nil
	}
	return zoneView(state), true, nil
}

// DisableZone retires one active zone.
func (g *GravityVolumeLedger) DisableZone(zoneID string) (GravityDisableReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if zoneID == "" {
		return GravityDisableReport{}, g.rejectLocked(ErrInvalidArgument)
	}
	state, ok := g.zones[zoneID]
	if !ok {
		return GravityDisableReport{}, g.rejectLocked(ErrZoneUnknown)
	}
	if !state.zone.Active {
		return GravityDisableReport{}, g.rejectLocked(ErrZoneDisabled)
	}

	memberIDs := make([]string, 0, len(state.members))
	for memberID := range state.members {
		if entity, exists := g.entities[memberID]; exists {
			memberIDs = append(memberIDs, memberID)
			_ = entity
		}
	}
	sort.Slice(memberIDs, func(i, j int) bool {
		return g.entities[memberIDs[i]].seq < g.entities[memberIDs[j]].seq
	})

	g.generation++
	g.revision++
	newGeneration := g.generation
	newRevision := g.revision
	orphaned := 0
	for _, memberID := range memberIDs {
		entity := g.entities[memberID]
		removeMemberLocked(state, memberID)
		entity.entity.Assigned = false
		entity.entity.ZoneID = ""
		entity.entity.ZoneGeneration = 0
		entity.entity.Revision = newRevision
		g.enqueueOrphanLocked(entity)
		g.stats.Assigned--
		g.stats.Orphans++
		orphaned++
	}

	state.zone.Active = false
	state.zone.Members = 0
	state.retiredAt = newGeneration
	state.lifecycle = newGeneration
	g.removeActiveLocked(zoneID)
	g.stats.ActiveZones--
	g.stats.Generation = newGeneration
	g.stats.Revision = newRevision
	return GravityDisableReport{
		ZoneID:     zoneID,
		Orphaned:   orphaned,
		Generation: newGeneration,
		Revision:   newRevision,
	}, nil
}

// Enter tracks one entity inside one active zone.
func (g *GravityVolumeLedger) Enter(entityID, zoneID string) (GravityEntity, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if entityID == "" || zoneID == "" {
		return GravityEntity{}, g.rejectLocked(ErrInvalidArgument)
	}
	zone, ok := g.zones[zoneID]
	if !ok {
		return GravityEntity{}, g.rejectLocked(ErrZoneUnknown)
	}
	if !zone.zone.Active {
		return GravityEntity{}, g.rejectLocked(ErrZoneDisabled)
	}
	if len(g.entities) >= g.cfg.MaxEntities {
		return GravityEntity{}, g.rejectLocked(ErrEntityLimit)
	}
	if _, exists := g.entities[entityID]; exists {
		return GravityEntity{}, g.rejectLocked(ErrEntityExists)
	}

	g.sequence++
	g.revision++
	entity := GravityEntity{
		ID:             entityID,
		Y:              zone.zone.Low,
		VX:             0,
		VY:             0,
		ZoneID:         zoneID,
		ZoneGeneration: zone.zone.Generation,
		Assigned:       true,
		Revision:       g.revision,
	}
	state := &gravityEntityState{entity: entity, seq: g.sequence}
	g.entities[entityID] = state
	addMemberLocked(zone, entityID)
	g.stats.Entities++
	g.stats.Assigned++
	g.stats.Revision = g.revision
	return entity, nil
}

// Launch replaces the velocity of one assigned entity.
func (g *GravityVolumeLedger) Launch(entityID string, vx, vy int) (GravityEntity, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if entityID == "" {
		return GravityEntity{}, g.rejectLocked(ErrInvalidArgument)
	}
	entity, ok := g.entities[entityID]
	if !ok {
		return GravityEntity{}, g.rejectLocked(ErrEntityUnknown)
	}
	if !entity.entity.Assigned {
		return GravityEntity{}, g.rejectLocked(ErrEntityDetached)
	}
	entity.entity.VX = vx
	entity.entity.VY = vy
	g.bumpRevisionLocked(entity)
	return entity.entity, nil
}

// Move sets the vertical position of one tracked entity.
func (g *GravityVolumeLedger) Move(entityID string, y int) (GravityEntity, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if entityID == "" {
		return GravityEntity{}, g.rejectLocked(ErrInvalidArgument)
	}
	entity, ok := g.entities[entityID]
	if !ok {
		return GravityEntity{}, g.rejectLocked(ErrEntityUnknown)
	}
	current := &entity.entity
	if !current.Assigned || current.ZoneID == "" {
		zone := g.activeAtLocked(y)
		if zone == nil {
			return GravityEntity{}, g.rejectLocked(ErrNoZone)
		}
		current.Y = y
		return rehomeOrphanLocked(g, entity, zone), nil
	}

	from := g.zones[current.ZoneID]
	if from == nil || !from.zone.Active || from.zone.Generation != current.ZoneGeneration {
		return GravityEntity{}, g.rejectLocked(ErrInvariant)
	}
	if coverZone(from.zone, y) {
		current.Y = y
		g.bumpRevisionLocked(entity)
		return entity.entity, nil
	}

	target := g.activeAtLocked(y)
	if target == nil {
		return GravityEntity{}, g.rejectLocked(ErrNoZone)
	}
	if target == from || target.zone.ID == from.zone.ID {
		current.Y = y
		g.bumpRevisionLocked(entity)
		return entity.entity, nil
	}
	return migrateEntityLocked(g, entity, from, target, y), nil
}

// Transition migrates one assigned entity to another active zone at y.
func (g *GravityVolumeLedger) Transition(entityID, zoneID string, y int) (GravityTransition, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if entityID == "" || zoneID == "" {
		return GravityTransition{}, g.rejectLocked(ErrInvalidArgument)
	}
	entity, ok := g.entities[entityID]
	if !ok {
		return GravityTransition{}, g.rejectLocked(ErrEntityUnknown)
	}
	current := &entity.entity
	if !current.Assigned || current.ZoneID == "" {
		return GravityTransition{}, g.rejectLocked(ErrEntityDetached)
	}
	target, ok := g.zones[zoneID]
	if !ok {
		return GravityTransition{}, g.rejectLocked(ErrZoneUnknown)
	}
	if !target.zone.Active {
		return GravityTransition{}, g.rejectLocked(ErrZoneDisabled)
	}
	if target.zone.ID == current.ZoneID {
		return GravityTransition{}, g.rejectLocked(ErrAlreadyInZone)
	}
	if !coverZone(target.zone, y) {
		return GravityTransition{}, g.rejectLocked(ErrOutsideZone)
	}
	from := g.zones[current.ZoneID]
	if from == nil || !from.zone.Active || from.zone.Generation != current.ZoneGeneration {
		return GravityTransition{}, g.rejectLocked(ErrInvariant)
	}

	fromZone := current.ZoneID
	fromGeneration := current.ZoneGeneration
	moved := migrateEntityLocked(g, entity, from, target, y)
	return GravityTransition{
		EntityID: entityID,
		FromZone: fromZone,
		ToZone:   target.zone.ID,
		FromGen:  fromGeneration,
		ToGen:    target.zone.Generation,
		VX:       moved.VX,
		VY:       moved.VY,
		Revision: moved.Revision,
	}, nil
}

// Exit stops tracking one entity and releases its slot.
func (g *GravityVolumeLedger) Exit(entityID string) (GravityEntity, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if entityID == "" {
		return GravityEntity{}, g.rejectLocked(ErrInvalidArgument)
	}
	entity, ok := g.entities[entityID]
	if !ok {
		return GravityEntity{}, g.rejectLocked(ErrEntityUnknown)
	}
	result := entity.entity
	if result.Assigned {
		if zone := g.zones[result.ZoneID]; zone != nil {
			removeMemberLocked(zone, entityID)
		}
		g.stats.Assigned--
	} else {
		g.removeOrphanLocked(entity)
		g.stats.Orphans--
	}
	delete(g.entities, entityID)
	g.stats.Entities--
	g.revision++
	g.stats.Revision = g.revision
	return result, nil
}

// Entity reports one tracked entity.
func (g *GravityVolumeLedger) Entity(entityID string) (GravityEntity, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entity, ok := g.entities[entityID]
	if !ok {
		return GravityEntity{}, false, nil
	}
	return entity.entity, true, nil
}

// Entities reports every tracked entity in ascending identifier order.
func (g *GravityVolumeLedger) Entities() ([]GravityEntity, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	result := make([]GravityEntity, 0, len(g.entities))
	for _, entity := range g.entities {
		result = append(result, entity.entity)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

// ZoneOf reports the zone one entity currently belongs to.
func (g *GravityVolumeLedger) ZoneOf(entityID string) (GravityZone, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entity, ok := g.entities[entityID]
	if !ok || !entity.entity.Assigned || entity.entity.ZoneID == "" {
		return GravityZone{}, false, nil
	}
	zone, ok := g.zones[entity.entity.ZoneID]
	if !ok || !zone.zone.Active || zone.zone.Generation != entity.entity.ZoneGeneration {
		return GravityZone{}, false, nil
	}
	return zoneView(zone), true, nil
}

// EntitiesInZone reports every entity that belongs to one registered zone.
func (g *GravityVolumeLedger) EntitiesInZone(zoneID string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	zone, ok := g.zones[zoneID]
	if !ok {
		return nil, ErrZoneUnknown
	}
	result := make([]string, 0, len(zone.members))
	for entityID := range zone.members {
		result = append(result, entityID)
	}
	sort.Strings(result)
	return result, nil
}

// Orphans reports every tracked entity without a zone in ascending ID order.
func (g *GravityVolumeLedger) Orphans() ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	result := make([]string, 0, g.stats.Orphans)
	for id, entity := range g.entities {
		if !entity.entity.Assigned {
			result = append(result, id)
		}
	}
	sort.Strings(result)
	return result, nil
}

// Rebalance inspects at most RebalanceBudget orphans, oldest first.
func (g *GravityVolumeLedger) Rebalance() (GravityRebalanceReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	budget := g.cfg.RebalanceBudget
	if budget < 0 {
		budget = 0
	}
	examined := 0
	rehomed := 0
	currentID := g.orphanHead
	for currentID != "" && examined < budget {
		entity := g.entities[currentID]
		if entity == nil {
			break
		}
		nextID := entity.next
		if entity.entity.Assigned {
			g.removeOrphanLocked(entity)
			currentID = nextID
			continue
		}
		examined++
		zone := g.activeAtLocked(entity.entity.Y)
		if zone != nil {
			rehomeOrphanLocked(g, entity, zone)
			rehomed++
		}
		currentID = nextID
	}
	if rehomed > 0 {
		g.generation++
		g.stats.Generation = g.generation
	}
	return GravityRebalanceReport{
		Examined:   examined,
		Rehomed:    rehomed,
		Remaining:  g.stats.Orphans,
		BudgetLeft: budget - examined,
		Generation: g.generation,
	}, nil
}

func (g *GravityVolumeLedger) orphanOrderLocked() []string {
	result := make([]string, 0, g.stats.Orphans)
	for current := g.orphanHead; current != ""; {
		entity := g.entities[current]
		if entity == nil {
			break
		}
		result = append(result, current)
		current = entity.next
	}
	return result
}

// Validate checks every assignment, membership listing and counter.
func (g *GravityVolumeLedger) Validate() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validConfig(g.cfg) || g.generation < 1 {
		return fmt.Errorf("%w: invalid ledger bounds or generation", ErrInvariant)
	}
	if g.stats.Revision != g.revision || g.stats.Generation != g.generation {
		return fmt.Errorf("%w: counter watermark mismatch", ErrInvariant)
	}
	if g.stats.Zones != len(g.zones) || g.stats.Entities != len(g.entities) {
		return fmt.Errorf("%w: record count mismatch", ErrInvariant)
	}

	activeSet := make(map[*gravityZoneState]struct{}, len(g.active))
	for _, indexed := range g.active {
		activeSet[indexed] = struct{}{}
	}

	activeCount := 0
	for id, zone := range g.zones {
		if zone.zone.ID != id || !validZoneShape(zone.zone) {
			return fmt.Errorf("%w: malformed zone %q", ErrInvariant, id)
		}
		if zone.zone.Members != len(zone.members) {
			return fmt.Errorf("%w: member count mismatch for %q", ErrInvariant, id)
		}
		_, inIndex := activeSet[zone]
		if zone.zone.Active {
			activeCount++
			if !inIndex {
				return fmt.Errorf("%w: active zone %q missing from index", ErrInvariant, id)
			}
		} else if inIndex || len(zone.members) != 0 {
			return fmt.Errorf("%w: retired zone %q still has index or members", ErrInvariant, id)
		}
		for memberID := range zone.members {
			entity, ok := g.entities[memberID]
			if !ok {
				return fmt.Errorf("%w: member %q is untracked", ErrInvariant, memberID)
			}
			e := entity.entity
			if !e.Assigned || e.ZoneID != id || e.ZoneGeneration != zone.zone.Generation {
				return fmt.Errorf("%w: entity %q assignment disagrees with zone %q", ErrInvariant, memberID, id)
			}
			if !coverZone(zone.zone, e.Y) {
				return fmt.Errorf("%w: entity %q position outside zone %q", ErrInvariant, memberID, id)
			}
		}
	}
	if g.stats.ActiveZones != activeCount || len(g.active) != activeCount {
		return fmt.Errorf("%w: active zone count mismatch", ErrInvariant)
	}
	for index := 1; index < len(g.active); index++ {
		previous := g.active[index-1].zone
		current := g.active[index].zone
		if previous.Low > current.Low || (previous.Low == current.Low && previous.ID > current.ID) {
			return fmt.Errorf("%w: active index is not ordered", ErrInvariant)
		}
		if previous.High > current.Low {
			return fmt.Errorf("%w: active zones %q and %q overlap", ErrInvariant, previous.ID, current.ID)
		}
	}

	assignedCount, orphanCount := 0, 0
	listedOrphans := make(map[string]struct{})
	for id, entity := range g.entities {
		e := entity.entity
		if e.ID != id || entity.seq == 0 {
			return fmt.Errorf("%w: malformed entity %q", ErrInvariant, id)
		}
		if e.Assigned {
			assignedCount++
			zone, ok := g.zones[e.ZoneID]
			if !ok || !zone.zone.Active || e.ZoneGeneration != zone.zone.Generation {
				return fmt.Errorf("%w: entity %q points to invalid zone", ErrInvariant, id)
			}
			if _, ok := zone.members[id]; !ok {
				return fmt.Errorf("%w: entity %q absent from zone member set", ErrInvariant, id)
			}
		} else {
			orphanCount++
			if e.ZoneID != "" || e.ZoneGeneration != 0 {
				return fmt.Errorf("%w: orphan %q retains a zone reference", ErrInvariant, id)
			}
		}
	}
	if g.stats.Assigned != assignedCount || g.stats.Orphans != orphanCount {
		return fmt.Errorf("%w: assignment counters mismatch", ErrInvariant)
	}

	previousID := ""
	currentID := g.orphanHead
	for currentID != "" {
		entity := g.entities[currentID]
		if entity == nil || entity.entity.Assigned {
			return fmt.Errorf("%w: orphan queue contains invalid entity", ErrInvariant)
		}
		if entity.prev != previousID {
			return fmt.Errorf("%w: orphan queue back-link mismatch", ErrInvariant)
		}
		listedOrphans[currentID] = struct{}{}
		previousID = currentID
		currentID = entity.next
	}
	if g.orphanTail != previousID {
		return fmt.Errorf("%w: orphan queue tail mismatch", ErrInvariant)
	}
	if len(listedOrphans) != orphanCount {
		return fmt.Errorf("%w: orphan queue membership mismatch", ErrInvariant)
	}
	return nil
}

func snapshotChecksum(file *snapshotFile) string {
	unsigned := *file
	unsigned.Checksum = ""
	body, err := json.Marshal(unsigned)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Snapshot exports the ledger as opaque bytes.
func (g *GravityVolumeLedger) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	file := snapshotFile{
		Format:     snapshotFormat,
		Version:    snapshotVersion,
		Config:     g.cfg,
		Generation: g.generation,
		Revision:   g.revision,
		Sequence:   g.sequence,
		Stats:      g.stats,
		Zones:      make([]snapshotZoneRecord, 0, len(g.zones)),
		Entities:   make([]snapshotEntityRecord, 0, len(g.entities)),
		Orphans:    g.orphanOrderLocked(),
	}
	for _, state := range g.zones {
		members := make([]string, 0, len(state.members))
		for memberID := range state.members {
			members = append(members, memberID)
		}
		sort.Strings(members)
		file.Zones = append(file.Zones, snapshotZoneRecord{
			Zone:      zoneView(state),
			Members:   members,
			Lifecycle: state.lifecycle,
			RetiredAt: state.retiredAt,
		})
	}
	sort.Slice(file.Zones, func(i, j int) bool { return file.Zones[i].Zone.ID < file.Zones[j].Zone.ID })
	for _, entity := range g.entities {
		file.Entities = append(file.Entities, snapshotEntityRecord{
			Entity: entity.entity,
			Seq:    entity.seq,
		})
	}
	sort.Slice(file.Entities, func(i, j int) bool { return file.Entities[i].Entity.ID < file.Entities[j].Entity.ID })

	file.Checksum = snapshotChecksum(&file)
	return json.Marshal(file)
}

func decodeSnapshot(data []byte) (*snapshotFile, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}
	var file snapshotFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data", ErrBadSnapshot)
	}
	if file.Format != snapshotFormat || file.Version != snapshotVersion {
		return nil, fmt.Errorf("%w: unsupported snapshot format", ErrBadSnapshot)
	}
	if file.Checksum != snapshotChecksum(&file) {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}
	if err := validateSnapshot(&file); err != nil {
		return nil, err
	}
	return &file, nil
}

func validateSnapshot(file *snapshotFile) error {
	if !validConfig(file.Config) || file.Generation < 1 {
		return fmt.Errorf("%w: invalid snapshot header", ErrBadSnapshot)
	}
	zoneByID := make(map[string]snapshotZoneRecord, len(file.Zones))
	activeZones := make([]GravityZone, 0, len(file.Zones))
	for _, record := range file.Zones {
		zone := record.Zone
		if !validZoneShape(zone) {
			return fmt.Errorf("%w: invalid zone record", ErrBadSnapshot)
		}
		if _, exists := zoneByID[zone.ID]; exists {
			return fmt.Errorf("%w: duplicate zone %q", ErrBadSnapshot, zone.ID)
		}
		memberSet := make(map[string]struct{}, len(record.Members))
		for _, memberID := range record.Members {
			if memberID == "" {
				return fmt.Errorf("%w: empty zone member", ErrBadSnapshot)
			}
			if _, exists := memberSet[memberID]; exists {
				return fmt.Errorf("%w: duplicate member %q", ErrBadSnapshot, memberID)
			}
			memberSet[memberID] = struct{}{}
		}
		zoneByID[zone.ID] = record
		if zone.Active {
			activeZones = append(activeZones, zone)
		}
	}
	sort.Slice(activeZones, func(i, j int) bool { return activeZones[i].Low < activeZones[j].Low })
	for index := 1; index < len(activeZones); index++ {
		if activeZones[index-1].High > activeZones[index].Low {
			return fmt.Errorf("%w: overlapping active zones", ErrBadSnapshot)
		}
	}

	entityByID := make(map[string]snapshotEntityRecord, len(file.Entities))
	orphanSet := make(map[string]struct{}, len(file.Orphans))
	for _, record := range file.Entities {
		entity := record.Entity
		if entity.ID == "" || record.Seq == 0 {
			return fmt.Errorf("%w: invalid entity record", ErrBadSnapshot)
		}
		if _, exists := entityByID[entity.ID]; exists {
			return fmt.Errorf("%w: duplicate entity %q", ErrBadSnapshot, entity.ID)
		}
		entityByID[entity.ID] = record
		if entity.Assigned {
			zoneRecord, ok := zoneByID[entity.ZoneID]
			if !ok || !zoneRecord.Zone.Active || entity.ZoneGeneration != zoneRecord.Zone.Generation {
				return fmt.Errorf("%w: entity %q has invalid assignment", ErrBadSnapshot, entity.ID)
			}
			if !coverZone(zoneRecord.Zone, entity.Y) {
				return fmt.Errorf("%w: entity %q outside its zone", ErrBadSnapshot, entity.ID)
			}
			memberFound := false
			for _, memberID := range zoneRecord.Members {
				if memberID == entity.ID {
					memberFound = true
					break
				}
			}
			if !memberFound {
				return fmt.Errorf("%w: entity %q missing from zone members", ErrBadSnapshot, entity.ID)
			}
		}
	}
	for _, id := range file.Orphans {
		record, ok := entityByID[id]
		if !ok || record.Entity.Assigned {
			return fmt.Errorf("%w: invalid orphan queue entry", ErrBadSnapshot)
		}
		if _, exists := orphanSet[id]; exists {
			return fmt.Errorf("%w: duplicate orphan %q", ErrBadSnapshot, id)
		}
		orphanSet[id] = struct{}{}
	}
	for id, record := range entityByID {
		if !record.Entity.Assigned {
			if _, ok := orphanSet[id]; !ok {
				return fmt.Errorf("%w: orphan %q missing from queue", ErrBadSnapshot, id)
			}
		}
	}
	return nil
}

func (m *GravityVolumeLedger) rebuildCanonicalLocked() {
	for _, zone := range m.zones {
		zone.members = make(map[string]struct{})
		zone.zone.Members = 0
	}
	assigned := 0
	orphans := 0
	for _, entity := range m.entities {
		current := &entity.entity
		if current.Assigned && current.ZoneID != "" {
			zone := m.zones[current.ZoneID]
			if zone != nil && zone.zone.Active &&
				current.ZoneGeneration == zone.zone.Generation &&
				coverZone(zone.zone, current.Y) {
				addMemberLocked(zone, current.ID)
				assigned++
				entity.prev = ""
				entity.next = ""
				continue
			}
		}
		current.Assigned = false
		current.ZoneID = ""
		current.ZoneGeneration = 0
		orphans++
		entity.prev = ""
		entity.next = ""
	}

	m.active = make([]*gravityZoneState, 0, len(m.zones))
	for _, zone := range m.zones {
		if zone.zone.Active {
			m.active = append(m.active, zone)
		}
	}
	sort.Slice(m.active, func(i, j int) bool {
		left, right := m.active[i].zone, m.active[j].zone
		if left.Low != right.Low {
			return left.Low < right.Low
		}
		return left.ID < right.ID
	})

	orphanIDs := make([]string, 0, orphans)
	for id, entity := range m.entities {
		if !entity.entity.Assigned {
			orphanIDs = append(orphanIDs, id)
		}
	}
	sort.Slice(orphanIDs, func(i, j int) bool {
		return m.entities[orphanIDs[i]].seq < m.entities[orphanIDs[j]].seq
	})
	m.orphanHead = ""
	m.orphanTail = ""
	for _, id := range orphanIDs {
		entity := m.entities[id]
		entity.prev = m.orphanTail
		entity.next = ""
		if m.orphanTail != "" {
			m.entities[m.orphanTail].next = id
		} else {
			m.orphanHead = id
		}
		m.orphanTail = id
	}

	m.stats.Zones = len(m.zones)
	m.stats.ActiveZones = len(m.active)
	m.stats.Entities = len(m.entities)
	m.stats.Assigned = assigned
	m.stats.Orphans = orphans
	m.stats.Generation = m.generation
	m.stats.Revision = m.revision
}

func ledgerFromSnapshot(file *snapshotFile) *GravityVolumeLedger {
	ledger := &GravityVolumeLedger{
		cfg:        file.Config,
		generation: file.Generation,
		revision:   file.Revision,
		sequence:   file.Sequence,
		zones:      make(map[string]*gravityZoneState, len(file.Zones)),
		entities:   make(map[string]*gravityEntityState, len(file.Entities)),
		stats:      file.Stats,
	}
	for _, record := range file.Zones {
		ledger.zones[record.Zone.ID] = &gravityZoneState{
			zone:      record.Zone,
			members:   make(map[string]struct{}),
			lifecycle: record.Lifecycle,
			retiredAt: record.RetiredAt,
		}
	}
	for _, record := range file.Entities {
		ledger.entities[record.Entity.ID] = &gravityEntityState{
			entity: record.Entity,
			seq:    record.Seq,
		}
	}
	ledger.rebuildCanonicalLocked()
	return ledger
}

func maxUint64(left, right uint64) uint64 {
	if left > right {
		return left
	}
	return right
}

func (g *GravityVolumeLedger) mergeOlderSnapshotLocked(file *snapshotFile) *GravityVolumeLedger {
	snapshot := ledgerFromSnapshot(file)
	merged := &GravityVolumeLedger{
		cfg:        snapshot.cfg,
		generation: maxUint64(g.generation, snapshot.generation),
		revision:   maxUint64(g.revision, snapshot.revision),
		sequence:   maxUint64(g.sequence, snapshot.sequence),
		zones:      make(map[string]*gravityZoneState, len(g.zones)+len(snapshot.zones)),
		entities:   make(map[string]*gravityEntityState, len(g.entities)+len(snapshot.entities)),
		stats:      g.stats,
	}
	for id, zone := range snapshot.zones {
		merged.zones[id] = zone
	}
	for id, entity := range snapshot.entities {
		merged.entities[id] = entity
	}
	for id, currentZone := range g.zones {
		snapshotZone, exists := merged.zones[id]
		if !exists || currentZone.lifecycle > snapshotZone.lifecycle {
			merged.zones[id] = currentZone
		}
	}
	for id, currentEntity := range g.entities {
		if _, exists := merged.entities[id]; !exists {
			merged.entities[id] = currentEntity
		}
	}
	merged.rebuildCanonicalLocked()
	merged.generation = maxUint64(g.generation, snapshot.generation)
	merged.revision = maxUint64(g.revision, snapshot.revision)
	merged.sequence = maxUint64(g.sequence, snapshot.sequence)
	merged.stats.Generation = merged.generation
	merged.stats.Revision = merged.revision
	return merged
}

func (g *GravityVolumeLedger) replaceStateLocked(next *GravityVolumeLedger) {
	g.cfg = next.cfg
	g.generation = next.generation
	g.revision = next.revision
	g.sequence = next.sequence
	g.zones = next.zones
	g.entities = next.entities
	g.active = next.active
	g.orphanHead = next.orphanHead
	g.orphanTail = next.orphanTail
	g.stats = next.stats
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// generation never moves backwards; an older archive is reconciled with the
// newer retirement and registry facts already present in the live ledger.
func (g *GravityVolumeLedger) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	file, err := decodeSnapshot(data)
	if err != nil {
		g.stats.Rejected++
		return err
	}
	var next *GravityVolumeLedger
	if file.Generation >= g.generation {
		next = ledgerFromSnapshot(file)
	} else {
		next = g.mergeOlderSnapshotLocked(file)
	}
	g.replaceStateLocked(next)
	return nil
}
