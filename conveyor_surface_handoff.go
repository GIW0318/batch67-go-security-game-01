package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the conveyor surface ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBeltUnknown     = errors.New("belt is not registered")
	ErrBeltExists      = errors.New("belt is already registered")
	ErrBeltInactive    = errors.New("belt is stopped")
	ErrBeltLimit       = errors.New("belt capacity reached")
	ErrEntityUnknown   = errors.New("entity is not carried")
	ErrEntityExists    = errors.New("entity is already carried")
	ErrEntityLimit     = errors.New("entity capacity reached")
	ErrDirection       = errors.New("direction is not usable")
	ErrHandoffUnknown  = errors.New("handoff is not pending")
	ErrHandoffPending  = errors.New("another handoff is already pending")
	ErrHandoffLimit    = errors.New("handoff capacity reached")
	ErrHandoffStale    = errors.New("handoff ticket belongs to an older surface")
	ErrSurfaceEmpty    = errors.New("surface is empty")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Directions accepted by a conveyor belt.
const (
	DirectionForward = "forward"
	DirectionReverse = "reverse"
)

// ConveyorConfig bounds one conveyor surface ledger.
type ConveyorConfig struct {
	MaxBelts    int // belt records the ledger may hold, stopped records included
	MaxEntities int // entities the ledger may carry at once
	MaxHandoffs int // handoff tickets that may be pending at once
	ScanBudget  int // belts one surface scan may inspect
}

// ConveyorBelt is one registered belt on one surface.
type ConveyorBelt struct {
	ID         string
	Surface    string
	Direction  string
	Speed      int
	Active     bool
	Generation uint64
	Holders    int
}

// ConveyorHolder is one entity carried by one belt.
type ConveyorHolder struct {
	EntityID   string
	BeltID     string
	Surface    string
	Generation uint64
	Revision   uint64
}

// HandoffTicket is the outcome of the first phase of one handoff.
type HandoffTicket struct {
	EntityID       string
	FromBelt       string
	ToBelt         string
	FromGeneration uint64
	ToGeneration   uint64
	Token          uint64
	Revision       uint64
}

// HandoffReceipt is the outcome of one accepted handoff.
type HandoffReceipt struct {
	EntityID   string
	FromBelt   string
	ToBelt     string
	Surface    string
	Generation uint64
	Token      uint64
	Revision   uint64
}

// ConveyorSweepReport is the outcome of one bounded surface scan.
type ConveyorSweepReport struct {
	Examined   int // belts inspected in this pass
	Repaired   int // belts whose holder count or surface entry was repaired
	Remaining  int // belts still waiting in the current scan
	BudgetLeft int // belts the pass was allowed to inspect but did not
	Generation uint64
}

// ConveyorStats counts the activity of one conveyor ledger.
type ConveyorStats struct {
	Belts      int
	Active     int
	Entities   int
	Handoffs   int64 // accepted handoffs
	Detaches   int64 // entities released outside a handoff
	Sweeps     int64 // surface scan passes performed
	Rejected   int64
	Revision   uint64
	Generation uint64
}

// conveyorBeltState is one stored belt.
type conveyorBeltState struct {
	belt ConveyorBelt
}

// conveyorHolderState is one stored holder.
type conveyorHolderState struct {
	holder ConveyorHolder
}

// conveyorTicket is one pending handoff plus the sequence that keeps the
// commit order deterministic.
type conveyorTicket struct {
	ticket  HandoffTicket
	seq     uint64
	invalid bool
}

const (
	conveyorSnapshotMagic   = "conveyor-surface-ledger-v1\n"
	conveyorSnapshotVersion = 1
)

type conveyorSnapshotTicket struct {
	Ticket  HandoffTicket
	Seq     uint64
	Invalid bool
}

type conveyorSnapshotState struct {
	Version      int
	Config       ConveyorConfig
	Generation   uint64
	Revision     uint64
	Sequence     uint64
	ScanPosition int
	Belts        []ConveyorBelt
	Holders      []ConveyorHolder
	Tickets      []conveyorSnapshotTicket
	Stats        ConveyorStats
}

// ConveyorSurfaceLedger arbitrates belts, surface membership, carried
// entities and the two phase handoff shared by the attach and commit paths.
type ConveyorSurfaceLedger struct {
	cfg ConveyorConfig

	mu           sync.Mutex
	generation   uint64
	revision     uint64
	sequence     uint64
	pendingCount int
	scanPosition int
	belts        map[string]*conveyorBeltState
	holders      map[string]*conveyorHolderState
	tickets      map[string]*conveyorTicket
	surfaces     map[string]map[string]struct{}
	beltHolders  map[string]map[string]struct{}
	order        []string
	orderDirty   bool
	stats        ConveyorStats
}

// NewConveyorSurfaceLedger builds a usable, empty ledger with the given
// bounds. The ledger starts at generation 1 and revision 0.
func NewConveyorSurfaceLedger(cfg ConveyorConfig) *ConveyorSurfaceLedger {
	return &ConveyorSurfaceLedger{
		cfg:         cfg,
		generation:  1,
		belts:       make(map[string]*conveyorBeltState),
		holders:     make(map[string]*conveyorHolderState),
		tickets:     make(map[string]*conveyorTicket),
		surfaces:    make(map[string]map[string]struct{}),
		beltHolders: make(map[string]map[string]struct{}),
		stats:       ConveyorStats{Generation: 1},
	}
}

func (c *ConveyorSurfaceLedger) advanceRevision() {
	c.revision++
	c.stats.Revision = c.revision
}

func (c *ConveyorSurfaceLedger) advanceGeneration() {
	c.generation++
	c.stats.Generation = c.generation
}

func (c *ConveyorSurfaceLedger) reject() {
	c.stats.Rejected++
}

func (c *ConveyorSurfaceLedger) addBeltHolderLocked(beltID, entityID string) {
	set := c.beltHolders[beltID]
	if set == nil {
		set = make(map[string]struct{})
		c.beltHolders[beltID] = set
	}
	set[entityID] = struct{}{}
}

func (c *ConveyorSurfaceLedger) removeBeltHolderLocked(beltID, entityID string) {
	set := c.beltHolders[beltID]
	if set == nil {
		return
	}
	delete(set, entityID)
	if len(set) == 0 {
		delete(c.beltHolders, beltID)
	}
}

func (c *ConveyorSurfaceLedger) addSurfaceHolderLocked(surface, entityID string) {
	set := c.surfaces[surface]
	if set == nil {
		set = make(map[string]struct{})
		c.surfaces[surface] = set
	}
	set[entityID] = struct{}{}
}

func (c *ConveyorSurfaceLedger) removeSurfaceHolderLocked(surface, entityID string) {
	set := c.surfaces[surface]
	if set == nil {
		return
	}
	delete(set, entityID)
	if len(set) == 0 {
		delete(c.surfaces, surface)
	}
}

func (c *ConveyorSurfaceLedger) deleteTicketLocked(entityID string) {
	if pending, ok := c.tickets[entityID]; ok && !pending.invalid {
		c.pendingCount--
	}
	delete(c.tickets, entityID)
}

func (c *ConveyorSurfaceLedger) deleteTicketsFromBeltLocked(beltID string) {
	for entityID, pending := range c.tickets {
		if pending.ticket.FromBelt == beltID {
			c.deleteTicketLocked(entityID)
		}
	}
}

func (c *ConveyorSurfaceLedger) deleteTicketsForBeltLocked(beltID string) {
	for entityID, pending := range c.tickets {
		if pending.ticket.FromBelt == beltID {
			c.deleteTicketLocked(entityID)
			continue
		}
		if pending.ticket.ToBelt == beltID && !pending.invalid {
			c.pendingCount--
			pending.invalid = true
		}
	}
}

func sortedEntityIDs(set map[string]struct{}) []string {
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func validDirection(direction string) bool {
	return direction == DirectionForward || direction == DirectionReverse
}

// Config returns the bounds the ledger was built with.
func (c *ConveyorSurfaceLedger) Config() ConveyorConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds without touching belts, holders or pending
// handoffs. Every bound must be positive. A successful configuration advances
// the generation; existing records are preserved even when a new bound is
// smaller than the current population, and the new bounds govern later
// registrations only.
func (c *ConveyorSurfaceLedger) Configure(cfg ConveyorConfig) error {
	if cfg.MaxBelts <= 0 || cfg.MaxEntities <= 0 || cfg.MaxHandoffs <= 0 || cfg.ScanBudget <= 0 {
		c.mu.Lock()
		c.reject()
		c.mu.Unlock()
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	c.advanceGeneration()
	return nil
}

// Generation reports the current belt index generation.
func (c *ConveyorSurfaceLedger) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Revision reports the current revision of the ledger.
func (c *ConveyorSurfaceLedger) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Stats returns the counters of the ledger.
func (c *ConveyorSurfaceLedger) Stats() ConveyorStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Belt reports one registered belt, stopped belts included.
func (c *ConveyorSurfaceLedger) Belt(beltID string) (ConveyorBelt, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.belts[beltID]
	if !ok {
		return ConveyorBelt{}, false
	}
	return stored.belt, true
}

// Belts reports every registered belt in ascending identifier order, stopped
// belts included.
func (c *ConveyorSurfaceLedger) Belts() []ConveyorBelt {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := c.sortedBeltIDsLocked()
	belts := make([]ConveyorBelt, 0, len(ids))
	for _, id := range ids {
		belts = append(belts, c.belts[id].belt)
	}
	return belts
}

// Direction reports the direction currently served on one surface. A surface
// that was reversed serves its new direction; a surface that is not known
// reports nothing.
func (c *ConveyorSurfaceLedger) Direction(beltID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.belts[beltID]
	if !ok || !stored.belt.Active {
		return "", false
	}
	return stored.belt.Direction, true
}

// Speed reports the speed currently served on one surface.
func (c *ConveyorSurfaceLedger) Speed(beltID string) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.belts[beltID]
	if !ok || !stored.belt.Active {
		return 0, false
	}
	return stored.belt.Speed, true
}

// Holder reports one carried entity.
func (c *ConveyorSurfaceLedger) Holder(entityID string) (ConveyorHolder, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.holders[entityID]
	if !ok {
		return ConveyorHolder{}, false
	}
	return stored.holder, true
}

// Holders reports, in ascending entity order, every entity carried by one
// belt. The result is a copy: changing it must not change the holder table
// kept by the ledger.
func (c *ConveyorSurfaceLedger) Holders(beltID string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedEntityIDs(c.beltHolders[beltID])
}

// SurfaceHolders reports, in ascending entity order, every entity carried on
// one surface.
func (c *ConveyorSurfaceLedger) SurfaceHolders(surface string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedEntityIDs(c.surfaces[surface])
}

// Pending reports the handoff ticket waiting for one entity.
func (c *ConveyorSurfaceLedger) Pending(entityID string) (HandoffTicket, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pending, ok := c.tickets[entityID]
	if !ok || pending.invalid {
		return HandoffTicket{}, false
	}
	return pending.ticket, true
}

func (c *ConveyorSurfaceLedger) sortedBeltIDsLocked() []string {
	if !c.orderDirty {
		return c.order
	}
	ids := make([]string, 0, len(c.belts))
	for id := range c.belts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	c.order = ids
	c.orderDirty = false
	return c.order
}

// AddBelt registers one belt on one surface. The identifier and the surface
// must not be empty, the direction must be forward or reverse, the speed must
// be positive, the identifier must not already be registered and the number of
// belts must stay below MaxBelts. A new belt starts at generation 1 and is
// active. An accepted registration advances the revision and the generation.
func (c *ConveyorSurfaceLedger) AddBelt(belt ConveyorBelt) (ConveyorBelt, error) {
	if belt.ID == "" || belt.Surface == "" || belt.Speed <= 0 {
		c.mu.Lock()
		c.reject()
		c.mu.Unlock()
		return ConveyorBelt{}, ErrInvalidArgument
	}
	if !validDirection(belt.Direction) {
		c.mu.Lock()
		c.reject()
		c.mu.Unlock()
		return ConveyorBelt{}, ErrDirection
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.belts[belt.ID]; ok {
		c.reject()
		return ConveyorBelt{}, ErrBeltExists
	}
	if len(c.belts) >= c.cfg.MaxBelts {
		c.reject()
		return ConveyorBelt{}, ErrBeltLimit
	}
	belt.Active = true
	belt.Generation = 1
	belt.Holders = 0
	c.belts[belt.ID] = &conveyorBeltState{belt: belt}
	c.orderDirty = true
	c.stats.Belts++
	c.stats.Active++
	c.advanceRevision()
	c.advanceGeneration()
	return belt, nil
}

// SetDirection changes the direction of one active belt. The direction must be
// forward or reverse. The belt generation is pushed up in the same step and
// every pending handoff leaving that belt stops matching. An accepted change
// advances the revision and the generation; entities already carried stay
// carried and record the new belt generation.
func (c *ConveyorSurfaceLedger) SetDirection(beltID, direction string) (ConveyorBelt, error) {
	if !validDirection(direction) {
		c.mu.Lock()
		c.reject()
		c.mu.Unlock()
		return ConveyorBelt{}, ErrDirection
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.belts[beltID]
	if !ok {
		c.reject()
		return ConveyorBelt{}, ErrBeltUnknown
	}
	if !stored.belt.Active {
		c.reject()
		return ConveyorBelt{}, ErrBeltInactive
	}
	c.advanceRevision()
	c.advanceGeneration()
	stored.belt.Direction = direction
	stored.belt.Generation++
	for entityID := range c.beltHolders[beltID] {
		storedHolder := c.holders[entityID]
		if storedHolder != nil {
			storedHolder.holder.Generation = stored.belt.Generation
			storedHolder.holder.Revision = c.revision
		}
	}
	return stored.belt, nil
}

// Reverse flips the direction of one active belt in one step. The belt
// generation is pushed up and entities already carried stay carried with the
// new generation recorded. An accepted reversal advances the revision and the
// generation.
func (c *ConveyorSurfaceLedger) Reverse(beltID string) (ConveyorBelt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.belts[beltID]
	if !ok {
		c.reject()
		return ConveyorBelt{}, ErrBeltUnknown
	}
	if !stored.belt.Active {
		c.reject()
		return ConveyorBelt{}, ErrBeltInactive
	}
	c.advanceRevision()
	c.advanceGeneration()
	if stored.belt.Direction == DirectionForward {
		stored.belt.Direction = DirectionReverse
	} else {
		stored.belt.Direction = DirectionForward
	}
	stored.belt.Generation++
	for entityID := range c.beltHolders[beltID] {
		storedHolder := c.holders[entityID]
		if storedHolder != nil {
			storedHolder.holder.Generation = stored.belt.Generation
			storedHolder.holder.Revision = c.revision
		}
	}
	return stored.belt, nil
}

// Stop stops one active belt and detaches every entity it carries in the same
// step. The belt stays visible as a stopped record, leaves the active set and
// records no holders. Stopping an unknown belt or a belt that is already
// stopped is rejected. An accepted stop advances the revision and the
// generation.
func (c *ConveyorSurfaceLedger) Stop(beltID string) (ConveyorBelt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.belts[beltID]
	if !ok {
		c.reject()
		return ConveyorBelt{}, ErrBeltUnknown
	}
	if !stored.belt.Active {
		c.reject()
		return ConveyorBelt{}, ErrBeltInactive
	}
	c.advanceRevision()
	c.advanceGeneration()
	for entityID := range c.beltHolders[beltID] {
		storedHolder := c.holders[entityID]
		if storedHolder == nil {
			continue
		}
		delete(c.holders, entityID)
		c.removeSurfaceHolderLocked(storedHolder.holder.Surface, entityID)
		c.stats.Entities--
		c.stats.Detaches++
	}
	delete(c.beltHolders, beltID)
	stored.belt.Active = false
	stored.belt.Holders = 0
	stored.belt.Generation++
	c.stats.Active--
	c.deleteTicketsFromBeltLocked(beltID)
	return stored.belt, nil
}

// Remove retires one belt and detaches every entity it carries. The belt
// leaves the belt table and the surface index. Removing an unknown belt or a
// belt that is already removed is rejected. An accepted removal advances the
// revision and the generation.
func (c *ConveyorSurfaceLedger) Remove(beltID string) (ConveyorBelt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.belts[beltID]
	if !ok {
		c.reject()
		return ConveyorBelt{}, ErrBeltUnknown
	}
	c.advanceRevision()
	c.advanceGeneration()
	for entityID := range c.beltHolders[beltID] {
		storedHolder := c.holders[entityID]
		if storedHolder == nil {
			continue
		}
		delete(c.holders, entityID)
		c.removeSurfaceHolderLocked(storedHolder.holder.Surface, entityID)
		c.stats.Entities--
		c.stats.Detaches++
	}
	delete(c.beltHolders, beltID)
	delete(c.belts, beltID)
	wasActive := stored.belt.Active
	removed := stored.belt
	removed.Holders = 0
	removed.Generation++
	removed.Active = false
	if wasActive {
		c.stats.Active--
	}
	c.stats.Belts--
	c.orderDirty = true
	c.deleteTicketsForBeltLocked(beltID)
	return removed, nil
}

// Attach places one entity on one active belt. Both identifiers must not be
// empty, the belt must be active, the entity must not already be carried and
// the number of carried entities must stay below MaxEntities. The holder
// records the belt generation. An accepted attach advances the revision.
func (c *ConveyorSurfaceLedger) Attach(entityID, beltID string) (ConveyorHolder, error) {
	if entityID == "" || beltID == "" {
		c.mu.Lock()
		c.reject()
		c.mu.Unlock()
		return ConveyorHolder{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	storedBelt, ok := c.belts[beltID]
	if !ok {
		c.reject()
		return ConveyorHolder{}, ErrBeltUnknown
	}
	if !storedBelt.belt.Active {
		c.reject()
		return ConveyorHolder{}, ErrBeltInactive
	}
	if _, ok := c.holders[entityID]; ok {
		c.reject()
		return ConveyorHolder{}, ErrEntityExists
	}
	if len(c.holders) >= c.cfg.MaxEntities {
		c.reject()
		return ConveyorHolder{}, ErrEntityLimit
	}
	c.advanceRevision()
	holder := ConveyorHolder{
		EntityID:   entityID,
		BeltID:     beltID,
		Surface:    storedBelt.belt.Surface,
		Generation: storedBelt.belt.Generation,
		Revision:   c.revision,
	}
	c.holders[entityID] = &conveyorHolderState{holder: holder}
	c.addBeltHolderLocked(beltID, entityID)
	c.addSurfaceHolderLocked(holder.Surface, entityID)
	storedBelt.belt.Holders++
	c.stats.Entities++
	return holder, nil
}

// Detach releases one carried entity. Detaching an unknown entity is rejected.
// An accepted release advances the revision.
func (c *ConveyorSurfaceLedger) Detach(entityID string) (ConveyorHolder, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	storedHolder, ok := c.holders[entityID]
	if !ok {
		c.reject()
		return ConveyorHolder{}, ErrEntityUnknown
	}
	c.advanceRevision()
	holder := storedHolder.holder
	delete(c.holders, entityID)
	c.removeBeltHolderLocked(holder.BeltID, entityID)
	c.removeSurfaceHolderLocked(holder.Surface, entityID)
	if storedBelt := c.belts[holder.BeltID]; storedBelt != nil && storedBelt.belt.Holders > 0 {
		storedBelt.belt.Holders--
	}
	c.deleteTicketLocked(entityID)
	c.stats.Entities--
	c.stats.Detaches++
	return holder, nil
}

// BeginHandoff starts the first phase of handing one carried entity from one
// belt to another. Both belts must be registered, distinct and active and must
// serve the same direction; the entity must be carried by the departure belt;
// no other handoff may be pending for the entity and pending handoffs must stay
// below MaxHandoffs. The ticket records both belt generations. An accepted
// begin advances the revision.
func (c *ConveyorSurfaceLedger) BeginHandoff(entityID, fromBelt, toBelt string) (HandoffTicket, error) {
	if entityID == "" || fromBelt == "" || toBelt == "" || fromBelt == toBelt {
		c.mu.Lock()
		c.reject()
		c.mu.Unlock()
		return HandoffTicket{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	from, ok := c.belts[fromBelt]
	if !ok {
		c.reject()
		return HandoffTicket{}, ErrBeltUnknown
	}
	to, ok := c.belts[toBelt]
	if !ok {
		c.reject()
		return HandoffTicket{}, ErrBeltUnknown
	}
	if !from.belt.Active || !to.belt.Active {
		c.reject()
		return HandoffTicket{}, ErrBeltInactive
	}
	if from.belt.Direction != to.belt.Direction {
		c.reject()
		return HandoffTicket{}, ErrDirection
	}
	storedHolder, ok := c.holders[entityID]
	if !ok || storedHolder.holder.BeltID != fromBelt {
		c.reject()
		return HandoffTicket{}, ErrEntityUnknown
	}
	if pending, ok := c.tickets[entityID]; ok {
		if !pending.invalid {
			c.reject()
			return HandoffTicket{}, ErrHandoffPending
		}
		delete(c.tickets, entityID)
	}
	if c.pendingCount >= c.cfg.MaxHandoffs {
		c.reject()
		return HandoffTicket{}, ErrHandoffLimit
	}
	c.advanceRevision()
	c.sequence++
	ticket := HandoffTicket{
		EntityID:       entityID,
		FromBelt:       fromBelt,
		ToBelt:         toBelt,
		FromGeneration: from.belt.Generation,
		ToGeneration:   to.belt.Generation,
		Token:          c.sequence,
		Revision:       c.revision,
	}
	c.tickets[entityID] = &conveyorTicket{ticket: ticket, seq: c.sequence}
	c.pendingCount++
	return ticket, nil
}

// CommitHandoff finishes the second phase of one pending handoff atomically.
// The ticket must still be pending, the departure belt must still be active
// with the generation recorded on the ticket, the arrival belt must still be
// active with its recorded generation and the entity must still be carried by
// the departure belt with the recorded generation. A handoff that no longer
// matches the surfaces it was started on is rejected and the entity stays on
// the departure belt. An accepted commit moves the entity, releases the
// ticket, counts one handoff and advances the revision.
func (c *ConveyorSurfaceLedger) CommitHandoff(entityID string) (HandoffReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pending, ok := c.tickets[entityID]
	if !ok {
		c.reject()
		return HandoffReceipt{}, ErrHandoffUnknown
	}
	ticket := pending.ticket
	from, fromOK := c.belts[ticket.FromBelt]
	if !fromOK {
		c.deleteTicketLocked(entityID)
		c.reject()
		return HandoffReceipt{}, ErrHandoffStale
	}
	to, toOK := c.belts[ticket.ToBelt]
	if !toOK {
		c.deleteTicketLocked(entityID)
		c.reject()
		return HandoffReceipt{}, ErrHandoffStale
	}
	storedHolder, holderOK := c.holders[entityID]
	if pending.invalid || !holderOK ||
		!from.belt.Active || !to.belt.Active ||
		from.belt.Generation != ticket.FromGeneration ||
		to.belt.Generation != ticket.ToGeneration ||
		storedHolder.holder.BeltID != ticket.FromBelt ||
		storedHolder.holder.Generation != ticket.FromGeneration {
		c.deleteTicketLocked(entityID)
		c.reject()
		return HandoffReceipt{}, ErrHandoffStale
	}
	c.advanceRevision()
	holder := storedHolder.holder
	if from.belt.Holders > 0 {
		from.belt.Holders--
	}
	to.belt.Holders++
	holder.BeltID = ticket.ToBelt
	holder.Surface = to.belt.Surface
	holder.Generation = to.belt.Generation
	holder.Revision = c.revision
	storedHolder.holder = holder
	c.removeBeltHolderLocked(ticket.FromBelt, entityID)
	c.addBeltHolderLocked(ticket.ToBelt, entityID)
	c.removeSurfaceHolderLocked(from.belt.Surface, entityID)
	c.addSurfaceHolderLocked(to.belt.Surface, entityID)
	c.deleteTicketLocked(entityID)
	c.stats.Handoffs++
	receipt := HandoffReceipt{
		EntityID:   entityID,
		FromBelt:   ticket.FromBelt,
		ToBelt:     ticket.ToBelt,
		Surface:    to.belt.Surface,
		Generation: to.belt.Generation,
		Token:      ticket.Token,
		Revision:   c.revision,
	}
	return receipt, nil
}

// AbortHandoff drops one pending handoff ticket and leaves the entity on the
// departure belt. Aborting an unknown ticket is rejected. An accepted abort
// advances the revision.
func (c *ConveyorSurfaceLedger) AbortHandoff(entityID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	pending, ok := c.tickets[entityID]
	if !ok || pending.invalid {
		if ok {
			c.deleteTicketLocked(entityID)
		}
		c.reject()
		return ErrHandoffUnknown
	}
	c.advanceRevision()
	c.deleteTicketLocked(entityID)
	return nil
}

// Sweep inspects at most ScanBudget belts in ascending identifier order,
// starting where the previous pass stopped, and repairs a belt whose holder
// count or surface entry disagrees with the carried entities. A pass that
// repairs anything advances the generation; a pass that examines nothing
// leaves the generation and the revision unchanged. After the last belt the
// next pass starts again at the first one.
func (c *ConveyorSurfaceLedger) Sweep() (ConveyorSweepReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Sweeps++
	ids := c.sortedBeltIDsLocked()
	budget := c.cfg.ScanBudget
	if budget > 32 {
		budget = 32
	}
	if budget < 0 {
		budget = 0
	}
	if len(ids) == 0 {
		c.scanPosition = 0
		return ConveyorSweepReport{BudgetLeft: budget, Generation: c.generation}, nil
	}
	if c.scanPosition < 0 || c.scanPosition >= len(ids) {
		c.scanPosition = 0
	}
	start := c.scanPosition
	count := budget
	if remaining := len(ids) - start; count > remaining {
		count = remaining
	}
	repaired := 0
	for offset := 0; offset < count; offset++ {
		beltID := ids[start+offset]
		storedBelt := c.belts[beltID]
		if storedBelt == nil {
			continue
		}
		beltChanged := false
		expected := len(c.beltHolders[beltID])
		if storedBelt.belt.Holders != expected {
			storedBelt.belt.Holders = expected
			beltChanged = true
		}
		for entityID := range c.beltHolders[beltID] {
			storedHolder := c.holders[entityID]
			if storedHolder == nil || storedHolder.holder.BeltID != beltID {
				delete(c.beltHolders[beltID], entityID)
				beltChanged = true
				continue
			}
			_, ok := c.surfaces[storedBelt.belt.Surface][entityID]
			if !ok {
				c.addSurfaceHolderLocked(storedBelt.belt.Surface, entityID)
				beltChanged = true
			}
		}
		if storedBelt.belt.Holders != len(c.beltHolders[beltID]) {
			storedBelt.belt.Holders = len(c.beltHolders[beltID])
			beltChanged = true
		}
		if beltChanged {
			repaired++
		}
	}
	c.scanPosition = start + count
	if c.scanPosition >= len(ids) {
		c.scanPosition = 0
	}
	remaining := len(ids) - (start + count)
	if remaining < 0 {
		remaining = 0
	}
	if repaired > 0 {
		c.advanceRevision()
		c.advanceGeneration()
	}
	return ConveyorSweepReport{
		Examined:   count,
		Repaired:   repaired,
		Remaining:  remaining,
		BudgetLeft: budget - count,
		Generation: c.generation,
	}, nil
}

// Validate checks that every belt, holder, pending handoff, surface entry and
// counter agrees with the stored state.
func (c *ConveyorSurfaceLedger) Validate() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.generation == 0 {
		return fmt.Errorf("%w: generation is zero", ErrInvalidArgument)
	}
	if c.cfg.MaxBelts <= 0 || c.cfg.MaxEntities <= 0 || c.cfg.MaxHandoffs <= 0 || c.cfg.ScanBudget <= 0 {
		return fmt.Errorf("%w: bounds are not positive", ErrInvalidArgument)
	}
	if c.stats.Revision != c.revision || c.stats.Generation != c.generation {
		return fmt.Errorf("%w: revision or generation counters disagree", ErrInvalidArgument)
	}
	if c.stats.Belts != len(c.belts) || c.stats.Entities != len(c.holders) {
		return fmt.Errorf("%w: population counters disagree", ErrInvalidArgument)
	}
	if c.scanPosition < 0 || c.scanPosition > len(c.belts) {
		return fmt.Errorf("%w: scan position is out of range", ErrInvalidArgument)
	}

	active := 0
	for key, storedBelt := range c.belts {
		if storedBelt == nil || key == "" || storedBelt.belt.ID != key {
			return fmt.Errorf("%w: belt table key disagrees with record", ErrInvalidArgument)
		}
		if storedBelt.belt.Surface == "" || !validDirection(storedBelt.belt.Direction) || storedBelt.belt.Speed <= 0 || storedBelt.belt.Generation == 0 {
			return fmt.Errorf("%w: belt %q has invalid fields", ErrInvalidArgument, key)
		}
		if storedBelt.belt.Holders != len(c.beltHolders[key]) {
			return fmt.Errorf("%w: belt %q holder count disagrees", ErrInvalidArgument, key)
		}
		if !storedBelt.belt.Active && storedBelt.belt.Holders != 0 {
			return fmt.Errorf("%w: stopped belt %q still has holders", ErrInvalidArgument, key)
		}
		if storedBelt.belt.Active {
			active++
		}
	}
	if c.stats.Active != active {
		return fmt.Errorf("%w: active belt counter disagrees", ErrInvalidArgument)
	}

	beltCounts := make(map[string]int, len(c.beltHolders))
	surfaceCounts := make(map[string]int, len(c.surfaces))
	for key, storedHolder := range c.holders {
		if storedHolder == nil || key == "" || storedHolder.holder.EntityID != key {
			return fmt.Errorf("%w: holder table key disagrees with record", ErrInvalidArgument)
		}
		holder := storedHolder.holder
		storedBelt := c.belts[holder.BeltID]
		if storedBelt == nil || !storedBelt.belt.Active {
			return fmt.Errorf("%w: holder %q has no active belt", ErrInvalidArgument, key)
		}
		if holder.Surface != storedBelt.belt.Surface || holder.Generation != storedBelt.belt.Generation {
			return fmt.Errorf("%w: holder %q disagrees with its belt", ErrInvalidArgument, key)
		}
		beltCounts[holder.BeltID]++
		surfaceCounts[holder.Surface]++
		if _, ok := c.beltHolders[holder.BeltID][key]; !ok {
			return fmt.Errorf("%w: holder %q is missing from the belt index", ErrInvalidArgument, key)
		}
		if _, ok := c.surfaces[holder.Surface][key]; !ok {
			return fmt.Errorf("%w: holder %q is missing from the surface index", ErrInvalidArgument, key)
		}
	}
	for beltID, set := range c.beltHolders {
		storedBelt := c.belts[beltID]
		if storedBelt == nil || len(set) != beltCounts[beltID] || storedBelt.belt.Holders != beltCounts[beltID] {
			return fmt.Errorf("%w: belt index for %q disagrees", ErrInvalidArgument, beltID)
		}
		for entityID := range set {
			if storedHolder := c.holders[entityID]; storedHolder == nil || storedHolder.holder.BeltID != beltID {
				return fmt.Errorf("%w: belt index entry %q disagrees", ErrInvalidArgument, entityID)
			}
		}
	}
	for surface, set := range c.surfaces {
		if len(set) != surfaceCounts[surface] {
			return fmt.Errorf("%w: surface index for %q disagrees", ErrInvalidArgument, surface)
		}
		for entityID := range set {
			if storedHolder := c.holders[entityID]; storedHolder == nil || storedHolder.holder.Surface != surface {
				return fmt.Errorf("%w: surface index entry %q disagrees", ErrInvalidArgument, entityID)
			}
		}
	}

	seenTokens := make(map[uint64]struct{}, len(c.tickets))
	pendingCount := 0
	for key, pending := range c.tickets {
		if pending == nil {
			return fmt.Errorf("%w: nil pending handoff", ErrInvalidArgument)
		}
		ticket := pending.ticket
		if key == "" || ticket.EntityID != key || ticket.Token == 0 || ticket.FromBelt == ticket.ToBelt ||
			ticket.FromGeneration == 0 || ticket.ToGeneration == 0 || ticket.Revision > c.revision {
			return fmt.Errorf("%w: pending handoff %q has invalid fields", ErrInvalidArgument, key)
		}
		if _, ok := seenTokens[ticket.Token]; ok || ticket.Token > c.sequence {
			return fmt.Errorf("%w: pending handoff %q has a bad token", ErrInvalidArgument, key)
		}
		seenTokens[ticket.Token] = struct{}{}
		if !pending.invalid {
			pendingCount++
		}
		if c.belts[ticket.FromBelt] == nil {
			return fmt.Errorf("%w: pending handoff %q has no departure belt", ErrInvalidArgument, key)
		}
		if !pending.invalid && c.belts[ticket.ToBelt] == nil {
			return fmt.Errorf("%w: pending handoff %q has no arrival belt", ErrInvalidArgument, key)
		}
		storedHolder := c.holders[key]
		if storedHolder == nil || storedHolder.holder.BeltID != ticket.FromBelt {
			return fmt.Errorf("%w: pending handoff %q has no carried departure entity", ErrInvalidArgument, key)
		}
	}
	if pendingCount != c.pendingCount {
		return fmt.Errorf("%w: pending handoff counter disagrees", ErrInvalidArgument)
	}
	return nil
}

// Snapshot exports the ledger as opaque bytes.
func (c *ConveyorSurfaceLedger) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	ids := c.sortedBeltIDsLocked()
	belts := make([]ConveyorBelt, 0, len(ids))
	for _, id := range ids {
		belts = append(belts, c.belts[id].belt)
	}
	entityIDs := make([]string, 0, len(c.holders))
	for id := range c.holders {
		entityIDs = append(entityIDs, id)
	}
	sort.Strings(entityIDs)
	holders := make([]ConveyorHolder, 0, len(entityIDs))
	for _, id := range entityIDs {
		holders = append(holders, c.holders[id].holder)
	}
	ticketIDs := make([]string, 0, len(c.tickets))
	for id := range c.tickets {
		ticketIDs = append(ticketIDs, id)
	}
	sort.Strings(ticketIDs)
	tickets := make([]conveyorSnapshotTicket, 0, len(ticketIDs))
	for _, id := range ticketIDs {
		pending := c.tickets[id]
		tickets = append(tickets, conveyorSnapshotTicket{Ticket: pending.ticket, Seq: pending.seq, Invalid: pending.invalid})
	}
	state := conveyorSnapshotState{
		Version:      conveyorSnapshotVersion,
		Config:       c.cfg,
		Generation:   c.generation,
		Revision:     c.revision,
		Sequence:     c.sequence,
		ScanPosition: c.scanPosition,
		Belts:        belts,
		Holders:      holders,
		Tickets:      tickets,
		Stats:        c.stats,
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	data := make([]byte, 0, len(conveyorSnapshotMagic)+sha256.Size+len(payload))
	data = append(data, conveyorSnapshotMagic...)
	data = append(data, sum[:]...)
	data = append(data, payload...)
	return data, nil
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// bounds carried by the snapshot are restored as they were, even when a bound
// is smaller than the population recorded in that same snapshot.
func (c *ConveyorSurfaceLedger) Restore(data []byte) error {
	if len(data) < len(conveyorSnapshotMagic)+sha256.Size || string(data[:len(conveyorSnapshotMagic)]) != conveyorSnapshotMagic {
		return ErrBadSnapshot
	}
	expected := data[len(conveyorSnapshotMagic) : len(conveyorSnapshotMagic)+sha256.Size]
	payload := data[len(conveyorSnapshotMagic)+sha256.Size:]
	sum := sha256.Sum256(payload)
	for i := range expected {
		if expected[i] != sum[i] {
			return ErrBadSnapshot
		}
	}
	var state conveyorSnapshotState
	if err := json.Unmarshal(payload, &state); err != nil || state.Version != conveyorSnapshotVersion {
		return ErrBadSnapshot
	}
	candidate := NewConveyorSurfaceLedger(state.Config)
	candidate.generation = state.Generation
	candidate.revision = state.Revision
	candidate.sequence = state.Sequence
	candidate.scanPosition = state.ScanPosition
	candidate.stats = state.Stats
	candidate.belts = make(map[string]*conveyorBeltState, len(state.Belts))
	candidate.holders = make(map[string]*conveyorHolderState, len(state.Holders))
	candidate.tickets = make(map[string]*conveyorTicket, len(state.Tickets))
	candidate.surfaces = make(map[string]map[string]struct{})
	candidate.beltHolders = make(map[string]map[string]struct{})
	candidate.orderDirty = true
	for i := range state.Belts {
		belt := state.Belts[i]
		if _, ok := candidate.belts[belt.ID]; ok || belt.ID == "" {
			return ErrBadSnapshot
		}
		candidate.belts[belt.ID] = &conveyorBeltState{belt: belt}
	}
	for i := range state.Holders {
		holder := state.Holders[i]
		if _, ok := candidate.holders[holder.EntityID]; ok || holder.EntityID == "" {
			return ErrBadSnapshot
		}
		candidate.holders[holder.EntityID] = &conveyorHolderState{holder: holder}
		candidate.addBeltHolderLocked(holder.BeltID, holder.EntityID)
		candidate.addSurfaceHolderLocked(holder.Surface, holder.EntityID)
	}
	for i := range state.Tickets {
		stored := state.Tickets[i]
		if _, ok := candidate.tickets[stored.Ticket.EntityID]; ok || stored.Ticket.EntityID == "" {
			return ErrBadSnapshot
		}
		candidate.tickets[stored.Ticket.EntityID] = &conveyorTicket{ticket: stored.Ticket, seq: stored.Seq, invalid: stored.Invalid}
		if !stored.Invalid {
			candidate.pendingCount++
		}
	}
	if err := candidate.Validate(); err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = candidate.cfg
	c.generation = candidate.generation
	c.revision = candidate.revision
	c.sequence = candidate.sequence
	c.pendingCount = candidate.pendingCount
	c.scanPosition = candidate.scanPosition
	c.belts = candidate.belts
	c.holders = candidate.holders
	c.tickets = candidate.tickets
	c.surfaces = candidate.surfaces
	c.beltHolders = candidate.beltHolders
	c.order = nil
	c.orderDirty = true
	c.stats = candidate.stats
	return nil
}
