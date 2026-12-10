package task

import (
	"container/heap"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the visitor badge pool.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrVisitorExists   = errors.New("visitor is already registered")
	ErrVisitorUnknown  = errors.New("visitor is not registered")
	ErrVisitorInactive = errors.New("visitor is no longer active")
	ErrVisitorHolding  = errors.New("visitor already holds a badge")
	ErrHostLimit       = errors.New("host visitor capacity reached")
	ErrBadgeUnknown    = errors.New("badge is not known")
	ErrBadgeLimit      = errors.New("badge capacity reached")
	ErrBadgeCheckedOut = errors.New("badge is already checked out")
	ErrBadgeNotHeld    = errors.New("badge is not held by that visitor")
	ErrTicketUnknown   = errors.New("checkout ticket is not open")
	ErrTicketStale     = errors.New("checkout ticket no longer matches")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Visitor and badge states kept by the pool.
const (
	VisitorActive  = "active"
	VisitorClosed  = "closed"
	BadgeAvailable = "available"
	BadgeIssued    = "checked-out"
)

const (
	snapshotMagic   = "VBP1"
	snapshotVersion = 1
	snapshotPrefix  = 8
	snapshotCRC     = 4
)

// PoolConfig bounds one badge pool. MaxBadges is how many distinct badges the
// pool may issue, VisitRounds how many rounds a visit may last, HostCap how
// many active visitors one host may hold and SealBudget how many expired
// visits one sealing pass may inspect.
type PoolConfig struct {
	MaxBadges   int
	VisitRounds int
	HostCap     int
	SealBudget  int
}

// Visitor is one registered visitor. The visitor registry stays live across a
// restore.
type Visitor struct {
	VisitorID  string
	HostID     string
	State      string
	Round      uint64
	Generation uint64
}

// VisitorBadge is one badge and the visitor currently holding it.
type VisitorBadge struct {
	BadgeID     string
	VisitorID   string
	HostID      string
	State       string
	IssuedRound uint64
	Revision    uint64
	Generation  uint64
}

// CheckoutTicket is the first phase of a two-phase checkout. It captures the
// generation the caller observed and writes nothing until committed.
type CheckoutTicket struct {
	TicketID   string
	VisitorID  string
	BadgeID    string
	Generation uint64
}

// RetireReport is the outcome of retiring one visitor.
type RetireReport struct {
	VisitorID  string
	Badges     int
	Revision   uint64
	Generation uint64
}

// ReturnReport is the outcome of returning every badge of one visitor.
type ReturnReport struct {
	VisitorID  string
	Badges     int
	Revision   uint64
	Generation uint64
}

// SealReport is the outcome of one bounded sealing pass over expired visits.
type SealReport struct {
	Examined   int
	Closed     int
	Returned   int
	BudgetLeft int
	Round      uint64
	Generation uint64
	Revision   uint64
}

// PoolAudit is a consistency read of the pool.
type PoolAudit struct {
	Badges         int
	Visitors       int
	ActiveVisitors int
	CheckedOut     int
	Available      int
	Orphans        int
	Inconsistent   int
	Generation     uint64
}

// PoolStats counts the activity of one pool.
type PoolStats struct {
	Badges         int
	Visitors       int
	ActiveVisitors int
	CheckedOut     int
	Available      int
	Checkouts      int64
	Returns        int64
	Retires        int64
	Sealed         int64
	Rejected       int64
	Round          uint64
	Generation     uint64
}

type snapshotData struct {
	Magic      string                  `json:"magic"`
	Version    int                     `json:"version"`
	Config     PoolConfig              `json:"config"`
	Generation uint64                  `json:"generation"`
	Revision   uint64                  `json:"revision"`
	Round      uint64                  `json:"round"`
	Sequence   uint64                  `json:"sequence"`
	Stats      PoolStats               `json:"stats"`
	Badges     map[string]VisitorBadge `json:"badges"`
}

type visitorHeapItem struct {
	visitorID string
	round     uint64
	index     int
}

type visitorHeap []*visitorHeapItem

func (h visitorHeap) Len() int { return len(h) }

func (h visitorHeap) Less(i, j int) bool {
	if h[i].round != h[j].round {
		return h[i].round < h[j].round
	}
	return h[i].visitorID < h[j].visitorID
}

func (h visitorHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *visitorHeap) Push(value any) {
	item := value.(*visitorHeapItem)
	item.index = len(*h)
	*h = append(*h, item)
}

func (h *visitorHeap) Pop() any {
	old := *h
	last := len(old) - 1
	item := old[last]
	old[last] = nil
	item.index = -1
	*h = old[:last]
	return item
}

// VisitorBadgePool arbitrates visitors, the badge table, the per-visitor badge
// index, the host index and the bounded sealing pass that share one generation.
type VisitorBadgePool struct {
	cfg PoolConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	round      uint64
	sequence   uint64

	badges       map[string]VisitorBadge
	visitors     map[string]Visitor
	byVisitor    map[string]string
	hostBadges   map[string]map[string]struct{}
	hostActive   map[string]int
	visitorHeap  visitorHeap
	visitorItems map[string]*visitorHeapItem
	tickets      map[string]CheckoutTicket
	stats        PoolStats
}

// NewVisitorBadgePool builds a usable, empty pool at round 1 and generation 1.
func NewVisitorBadgePool(cfg PoolConfig) *VisitorBadgePool {
	return &VisitorBadgePool{
		cfg:          cfg,
		generation:   1,
		round:        1,
		badges:       make(map[string]VisitorBadge),
		visitors:     make(map[string]Visitor),
		byVisitor:    make(map[string]string),
		hostBadges:   make(map[string]map[string]struct{}),
		hostActive:   make(map[string]int),
		visitorItems: make(map[string]*visitorHeapItem),
		tickets:      make(map[string]CheckoutTicket),
		stats: PoolStats{
			Round:      1,
			Generation: 1,
		},
	}
}

func validPoolConfig(cfg PoolConfig) bool {
	return cfg.MaxBadges > 0 && cfg.VisitRounds > 0 && cfg.HostCap > 0 && cfg.SealBudget > 0
}

func (p *VisitorBadgePool) rejectLocked(err error) error {
	p.stats.Rejected++
	return err
}

func (p *VisitorBadgePool) syncVersionStatsLocked() {
	p.stats.Round = p.round
	p.stats.Generation = p.generation
}

func (p *VisitorBadgePool) advanceGenerationLocked() {
	p.generation++
	p.syncVersionStatsLocked()
}

func (p *VisitorBadgePool) advanceRevisionAndGenerationLocked() {
	p.revision++
	p.generation++
	p.syncVersionStatsLocked()
}

func (p *VisitorBadgePool) stampBadgeVersionLocked(badgeID string) {
	badge := p.badges[badgeID]
	badge.Revision = p.revision
	badge.Generation = p.generation
	p.badges[badgeID] = badge
}

func sortedStrings(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

// Config returns the bounds the pool was built with.
func (p *VisitorBadgePool) Config() PoolConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

// Generation reports the current badge index generation.
func (p *VisitorBadgePool) Generation() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation
}

// Revision reports the current badge revision.
func (p *VisitorBadgePool) Revision() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.revision
}

// Round reports the current visit round.
func (p *VisitorBadgePool) Round() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.round
}

// Stats returns the counters of the pool.
func (p *VisitorBadgePool) Stats() PoolStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// BadgeCount reports how many distinct badges the pool has issued.
func (p *VisitorBadgePool) BadgeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.badges)
}

// VisitorCount reports how many visitors were ever registered.
func (p *VisitorBadgePool) VisitorCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.visitors)
}

// ActiveVisitors reports how many registered visitors are still active.
func (p *VisitorBadgePool) ActiveVisitors() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats.ActiveVisitors
}

// CheckedOutCount reports how many badges are currently checked out.
func (p *VisitorBadgePool) CheckedOutCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats.CheckedOut
}

// AvailableCount reports how many badges are currently available.
func (p *VisitorBadgePool) AvailableCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats.Available
}

// PendingTickets reports how many checkout tickets are open.
func (p *VisitorBadgePool) PendingTickets() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.tickets)
}

// ResidentBytes reports a conservative retained size of the badge, visitor and
// index tables. String payloads are counted once through their primary record,
// while map and index headers use fixed per-entry footprint estimates.
func (p *VisitorBadgePool) ResidentBytes() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	total := 0
	for visitorID, visitor := range p.visitors {
		total += 128 + len(visitorID) + len(visitor.HostID)
	}
	for badgeID, badge := range p.badges {
		total += 176 + len(badgeID) + len(badge.VisitorID) + len(badge.HostID)
	}
	for visitorID, badgeID := range p.byVisitor {
		total += 48 + len(visitorID) + len(badgeID)
	}
	for hostID, badgeIDs := range p.hostBadges {
		total += 96 + len(hostID)
		for badgeID := range badgeIDs {
			total += 40 + len(badgeID)
		}
	}
	for hostID := range p.hostActive {
		total += 48 + len(hostID)
	}
	for visitorID, item := range p.visitorItems {
		total += 64 + len(visitorID)
		if item != nil {
			total += 32
		}
	}
	total += cap(p.visitorHeap) * 8
	for ticketID, ticket := range p.tickets {
		total += 128 + len(ticketID) + len(ticket.VisitorID) + len(ticket.BadgeID)
	}
	return total
}

// Badge reports one badge by identifier.
func (p *VisitorBadgePool) Badge(badgeID string) (VisitorBadge, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	badge, ok := p.badges[badgeID]
	return badge, ok
}

// Badges reports every badge in ascending identifier order.
func (p *VisitorBadgePool) Badges() []VisitorBadge {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]string, 0, len(p.badges))
	for badgeID := range p.badges {
		ids = append(ids, badgeID)
	}
	sort.Strings(ids)
	result := make([]VisitorBadge, 0, len(ids))
	for _, badgeID := range ids {
		result = append(result, p.badges[badgeID])
	}
	return result
}

// Visitor reports one registered visitor, including a retired one.
func (p *VisitorBadgePool) Visitor(visitorID string) (Visitor, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	visitor, ok := p.visitors[visitorID]
	return visitor, ok
}

// Visitors reports every registered visitor in ascending identifier order.
func (p *VisitorBadgePool) Visitors() []Visitor {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]string, 0, len(p.visitors))
	for visitorID := range p.visitors {
		ids = append(ids, visitorID)
	}
	sort.Strings(ids)
	result := make([]Visitor, 0, len(ids))
	for _, visitorID := range ids {
		result = append(result, p.visitors[visitorID])
	}
	return result
}

// BadgesFor reports every badge currently held by one visitor in ascending
// identifier order. The borrow invariant allows at most one badge per visitor;
// the per-visitor index is a direct lookup rather than a table scan.
func (p *VisitorBadgePool) BadgesFor(visitorID string) []VisitorBadge {
	p.mu.Lock()
	defer p.mu.Unlock()
	result := make([]VisitorBadge, 0, 1)
	badgeID, ok := p.byVisitor[visitorID]
	if !ok {
		return result
	}
	badge, ok := p.badges[badgeID]
	if !ok || badge.State != BadgeIssued || badge.VisitorID != visitorID {
		return result
	}
	return append(result, badge)
}

// Holder reports the visitor currently holding one badge.
func (p *VisitorBadgePool) Holder(badgeID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	badge, ok := p.badges[badgeID]
	if !ok || badge.State != BadgeIssued || badge.VisitorID == "" {
		return "", false
	}
	return badge.VisitorID, true
}

// HostBadges reports every badge a host is associated with in ascending
// identifier order.
func (p *VisitorBadgePool) HostBadges(hostID string) []VisitorBadge {
	p.mu.Lock()
	defer p.mu.Unlock()
	badgeIDs := p.hostBadges[hostID]
	ids := sortedStrings(badgeIDs)
	result := make([]VisitorBadge, 0, len(ids))
	for _, badgeID := range ids {
		badge, ok := p.badges[badgeID]
		if !ok || badge.State != BadgeIssued || badge.HostID != hostID {
			continue
		}
		result = append(result, badge)
	}
	return result
}

// Ticket reports one open checkout ticket.
func (p *VisitorBadgePool) Ticket(ticketID string) (CheckoutTicket, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ticket, ok := p.tickets[ticketID]
	return ticket, ok
}

// Configure replaces the bounds without touching visitors, badges or the
// current round. Every bound must be positive. A badge or host limit below the
// current count is accepted and only limits later checkouts or registrations.
// A successful configuration advances the generation and leaves the revision
// unchanged.
func (p *VisitorBadgePool) Configure(cfg PoolConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !validPoolConfig(cfg) {
		return p.rejectLocked(ErrInvalidArgument)
	}
	p.cfg = cfg
	p.advanceGenerationLocked()
	return nil
}

func (p *VisitorBadgePool) addVisitorCandidateLocked(visitor Visitor) {
	item := &visitorHeapItem{visitorID: visitor.VisitorID, round: visitor.Round}
	heap.Push(&p.visitorHeap, item)
	p.visitorItems[visitor.VisitorID] = item
}

func (p *VisitorBadgePool) removeVisitorCandidateLocked(visitorID string) {
	item, ok := p.visitorItems[visitorID]
	if !ok {
		return
	}
	heap.Remove(&p.visitorHeap, item.index)
	delete(p.visitorItems, visitorID)
}

// RegisterVisitor registers one visitor for one host. Both identifiers must not
// be empty, the visitor must not already be registered and the host must hold
// fewer than HostCap active visitors. A successful registration advances the
// generation and leaves the revision unchanged.
func (p *VisitorBadgePool) RegisterVisitor(visitorID, hostID string) (Visitor, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if visitorID == "" || hostID == "" {
		return Visitor{}, p.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := p.visitors[visitorID]; exists {
		return Visitor{}, p.rejectLocked(ErrVisitorExists)
	}
	if p.hostActive[hostID] >= p.cfg.HostCap {
		return Visitor{}, p.rejectLocked(ErrHostLimit)
	}

	visitor := Visitor{
		VisitorID:  visitorID,
		HostID:     hostID,
		State:      VisitorActive,
		Round:      p.round,
		Generation: p.generation + 1,
	}
	p.generation++
	p.visitors[visitorID] = visitor
	p.hostActive[hostID]++
	p.stats.Visitors = len(p.visitors)
	p.stats.ActiveVisitors++
	p.addVisitorCandidateLocked(visitor)
	p.syncVersionStatsLocked()
	return visitor, nil
}

// releaseHeldBadgesLocked returns the at-most-one badge held by a visitor and
// removes every derived holder and host index entry. It returns the number of
// released badges.
func (p *VisitorBadgePool) releaseHeldBadgesLocked(visitorID string) int {
	badgeID, ok := p.byVisitor[visitorID]
	if !ok {
		return 0
	}
	badge := p.badges[badgeID]
	hostID := badge.HostID
	badge.State = BadgeAvailable
	badge.VisitorID = ""
	badge.HostID = ""
	p.badges[badgeID] = badge
	delete(p.byVisitor, visitorID)

	if hostSet := p.hostBadges[hostID]; hostSet != nil {
		delete(hostSet, badgeID)
		if len(hostSet) == 0 {
			delete(p.hostBadges, hostID)
		}
	}
	p.stats.CheckedOut--
	p.stats.Available++
	return 1
}

func (p *VisitorBadgePool) closeVisitorLocked(visitorID string) int {
	visitor := p.visitors[visitorID]
	visitor.State = VisitorClosed
	p.visitors[visitorID] = visitor
	p.stats.ActiveVisitors--
	if p.hostActive[visitor.HostID] > 0 {
		p.hostActive[visitor.HostID]--
		if p.hostActive[visitor.HostID] == 0 {
			delete(p.hostActive, visitor.HostID)
		}
	}
	p.removeVisitorCandidateLocked(visitorID)
	return p.releaseHeldBadgesLocked(visitorID)
}

// RetireVisitor closes one active visitor and returns every badge that visitor
// holds. Retiring an unknown or already closed visitor is rejected. A
// successful retirement advances the revision and the generation.
func (p *VisitorBadgePool) RetireVisitor(visitorID string) (RetireReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if visitorID == "" {
		return RetireReport{}, p.rejectLocked(ErrInvalidArgument)
	}
	visitor, ok := p.visitors[visitorID]
	if !ok {
		return RetireReport{}, p.rejectLocked(ErrVisitorUnknown)
	}
	if visitor.State != VisitorActive {
		return RetireReport{}, p.rejectLocked(ErrVisitorInactive)
	}

	releasedBadgeID := p.byVisitor[visitorID]
	released := p.closeVisitorLocked(visitorID)
	p.stats.Retires++
	p.advanceRevisionAndGenerationLocked()
	if releasedBadgeID != "" {
		p.stampBadgeVersionLocked(releasedBadgeID)
	}
	return RetireReport{
		VisitorID:  visitorID,
		Badges:     released,
		Revision:   p.revision,
		Generation: p.generation,
	}, nil
}

// validateCheckoutLocked performs all non-mutating checkout rules. The returned
// badge is the existing available record when the badge identifier is reused.
func (p *VisitorBadgePool) validateCheckoutLocked(visitorID, badgeID string) (VisitorBadge, bool, error) {
	if visitorID == "" || badgeID == "" {
		return VisitorBadge{}, false, p.rejectLocked(ErrInvalidArgument)
	}
	visitor, ok := p.visitors[visitorID]
	if !ok {
		return VisitorBadge{}, false, p.rejectLocked(ErrVisitorUnknown)
	}
	if visitor.State != VisitorActive {
		return VisitorBadge{}, false, p.rejectLocked(ErrVisitorInactive)
	}
	if _, holdsBadge := p.byVisitor[visitorID]; holdsBadge {
		return VisitorBadge{}, false, p.rejectLocked(ErrVisitorHolding)
	}

	badge, exists := p.badges[badgeID]
	if exists {
		if badge.State == BadgeIssued {
			return VisitorBadge{}, false, p.rejectLocked(ErrBadgeCheckedOut)
		}
		return badge, true, nil
	}
	if len(p.badges) >= p.cfg.MaxBadges {
		return VisitorBadge{}, false, p.rejectLocked(ErrBadgeLimit)
	}
	return VisitorBadge{}, false, nil
}

func (p *VisitorBadgePool) applyCheckoutLocked(visitorID, badgeID string) (VisitorBadge, error) {
	existingBadge, exists, err := p.validateCheckoutLocked(visitorID, badgeID)
	if err != nil {
		return VisitorBadge{}, err
	}
	visitor := p.visitors[visitorID]

	p.advanceRevisionAndGenerationLocked()
	if !exists {
		existingBadge = VisitorBadge{BadgeID: badgeID}
		p.stats.Badges = len(p.badges) + 1
		p.stats.CheckedOut++
	} else {
		p.stats.Available--
		p.stats.CheckedOut++
	}

	badge := existingBadge
	badge.VisitorID = visitorID
	badge.HostID = visitor.HostID
	badge.State = BadgeIssued
	badge.IssuedRound = p.round
	badge.Revision = p.revision
	badge.Generation = p.generation
	p.badges[badgeID] = badge

	p.byVisitor[visitorID] = badgeID
	hostSet := p.hostBadges[visitor.HostID]
	if hostSet == nil {
		hostSet = make(map[string]struct{})
		p.hostBadges[visitor.HostID] = hostSet
	}
	hostSet[badgeID] = struct{}{}

	p.stats.Checkouts++
	p.stats.Badges = len(p.badges)
	p.syncVersionStatsLocked()
	return badge, nil
}

// Checkout issues one badge to one active visitor. The visitor must exist and
// be active, must not already hold a badge, the badge must not be held by
// another visitor and a new badge may only be issued while the pool holds
// fewer than MaxBadges badges. An accepted checkout records the current round,
// advances the revision and the generation and writes the visitor index.
func (p *VisitorBadgePool) Checkout(visitorID, badgeID string) (VisitorBadge, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.applyCheckoutLocked(visitorID, badgeID)
}

// BeginCheckout opens a checkout ticket after performing the same checks as
// Checkout and records the generation the caller observed. It writes nothing.
func (p *VisitorBadgePool) BeginCheckout(visitorID, badgeID string) (CheckoutTicket, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, _, err := p.validateCheckoutLocked(visitorID, badgeID); err != nil {
		return CheckoutTicket{}, err
	}
	p.sequence++
	ticket := CheckoutTicket{
		TicketID:   "ticket-" + strconv.FormatUint(p.sequence, 10),
		VisitorID:  visitorID,
		BadgeID:    badgeID,
		Generation: p.generation,
	}
	p.tickets[ticket.TicketID] = ticket
	return ticket, nil
}

// CommitCheckout applies one open ticket. The visitor must still be active and
// hold no badge, the badge must still be available and the pool must still
// carry the generation the ticket recorded; otherwise the ticket is stale and
// no badge is issued.
func (p *VisitorBadgePool) CommitCheckout(ticketID string) (VisitorBadge, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	ticket, ok := p.tickets[ticketID]
	if !ok {
		return VisitorBadge{}, p.rejectLocked(ErrTicketUnknown)
	}
	delete(p.tickets, ticketID)

	if ticket.Generation != p.generation {
		return VisitorBadge{}, p.rejectLocked(ErrTicketStale)
	}
	return p.applyCheckoutLocked(ticket.VisitorID, ticket.BadgeID)
}

// AbortCheckout closes one open ticket without issuing a badge.
func (p *VisitorBadgePool) AbortCheckout(ticketID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.tickets[ticketID]; !ok {
		return p.rejectLocked(ErrTicketUnknown)
	}
	delete(p.tickets, ticketID)
	return nil
}

// Return takes one badge back from the visitor that holds it. The visitor must
// be registered and the badge must be checked out to that visitor. An accepted
// return makes the badge available, advances the revision and the generation
// and removes the visitor index entry.
func (p *VisitorBadgePool) Return(visitorID, badgeID string) (VisitorBadge, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if visitorID == "" || badgeID == "" {
		return VisitorBadge{}, p.rejectLocked(ErrInvalidArgument)
	}
	if _, ok := p.visitors[visitorID]; !ok {
		return VisitorBadge{}, p.rejectLocked(ErrVisitorUnknown)
	}
	badge, ok := p.badges[badgeID]
	if !ok {
		return VisitorBadge{}, p.rejectLocked(ErrBadgeUnknown)
	}
	if badge.State != BadgeIssued || badge.VisitorID != visitorID {
		return VisitorBadge{}, p.rejectLocked(ErrBadgeNotHeld)
	}

	p.releaseHeldBadgesLocked(visitorID)
	p.stats.Returns++
	p.advanceRevisionAndGenerationLocked()

	badge = p.badges[badgeID]
	badge.Revision = p.revision
	badge.Generation = p.generation
	p.badges[badgeID] = badge
	return badge, nil
}

// ReturnAll returns every badge one visitor holds. A visitor holding no badge
// changes nothing. A non-empty return advances the revision and the generation.
func (p *VisitorBadgePool) ReturnAll(visitorID string) (ReturnReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if visitorID == "" {
		return ReturnReport{}, p.rejectLocked(ErrInvalidArgument)
	}
	if _, ok := p.visitors[visitorID]; !ok {
		return ReturnReport{}, p.rejectLocked(ErrVisitorUnknown)
	}
	if _, ok := p.byVisitor[visitorID]; !ok {
		return ReturnReport{
			VisitorID:  visitorID,
			Badges:     0,
			Revision:   p.revision,
			Generation: p.generation,
		}, nil
	}

	released := p.releaseHeldBadgesLocked(visitorID)
	p.stats.Returns++
	p.advanceRevisionAndGenerationLocked()
	return ReturnReport{
		VisitorID:  visitorID,
		Badges:     released,
		Revision:   p.revision,
		Generation: p.generation,
	}, nil
}

// AdvanceRound moves the pool to the next visit round, advances the generation
// and reports the new round.
func (p *VisitorBadgePool) AdvanceRound() (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.round++
	p.advanceGenerationLocked()
	return p.round, nil
}

// Seal closes at most SealBudget active visitors whose visit is no longer
// current, oldest registration round first and visitor identifier as the tie
// breaker, and returns their badges. The heap makes each pass examine only its
// budget; it does not scan the full visitor registry. One non-empty pass is one
// atomic batch revision/generation advance.
func (p *VisitorBadgePool) Seal() (SealReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	budget := p.cfg.SealBudget
	report := SealReport{
		Round:      p.round,
		Generation: p.generation,
		Revision:   p.revision,
		BudgetLeft: budget,
	}
	if budget <= 0 {
		return report, nil
	}

	examined := 0
	closed := 0
	returned := 0
	releasedBadgeIDs := make([]string, 0, budget)
	for examined < budget && p.visitorHeap.Len() > 0 {
		item := p.visitorHeap[0]
		visitor, ok := p.visitors[item.visitorID]
		if !ok || visitor.State != VisitorActive {
			heap.Pop(&p.visitorHeap)
			delete(p.visitorItems, item.visitorID)
			continue
		}
		if visitor.Round > p.round || p.round-visitor.Round < uint64(p.cfg.VisitRounds) {
			break
		}

		heap.Pop(&p.visitorHeap)
		delete(p.visitorItems, item.visitorID)
		examined++
		releasedBadgeID := p.byVisitor[item.visitorID]
		returned += p.closeVisitorLocked(item.visitorID)
		if releasedBadgeID != "" {
			releasedBadgeIDs = append(releasedBadgeIDs, releasedBadgeID)
		}
		closed++
	}

	report.Examined = examined
	report.Closed = closed
	report.Returned = returned
	report.BudgetLeft = budget - examined
	if closed > 0 {
		p.stats.Sealed += int64(closed)
		p.advanceRevisionAndGenerationLocked()
		for _, badgeID := range releasedBadgeIDs {
			p.stampBadgeVersionLocked(badgeID)
		}
	}
	report.Revision = p.revision
	report.Generation = p.generation
	report.Round = p.round
	return report, nil
}

// Audit reports whether the badge table, visitor registry, visitor index, host
// index, bounded recovery heap and counters agree.
func (p *VisitorBadgePool) Audit() (PoolAudit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	audit := PoolAudit{Badges: len(p.badges), Visitors: len(p.visitors), Generation: p.generation}
	activeVisitors := 0
	checkedOut := 0
	available := 0
	actualHostActive := make(map[string]int)
	for _, visitor := range p.visitors {
		if visitor.State == VisitorActive {
			activeVisitors++
			actualHostActive[visitor.HostID]++
		}
	}

	for badgeID, badge := range p.badges {
		switch badge.State {
		case BadgeAvailable:
			available++
			if badge.VisitorID != "" || badge.HostID != "" {
				audit.Inconsistent++
			}
		case BadgeIssued:
			checkedOut++
			visitor, ok := p.visitors[badge.VisitorID]
			if badge.VisitorID == "" || !ok || visitor.State != VisitorActive {
				audit.Orphans++
				audit.Inconsistent++
				continue
			}
			if badge.HostID != visitor.HostID {
				audit.Inconsistent++
			}
			if holderBadge, ok := p.byVisitor[badge.VisitorID]; !ok || holderBadge != badgeID {
				audit.Inconsistent++
			}
			hostSet := p.hostBadges[badge.HostID]
			if hostSet == nil {
				audit.Inconsistent++
			} else if _, ok := hostSet[badgeID]; !ok {
				audit.Inconsistent++
			}
		default:
			audit.Inconsistent++
		}
	}

	for visitorID, badgeID := range p.byVisitor {
		badge, ok := p.badges[badgeID]
		visitor, visitorOK := p.visitors[visitorID]
		if !ok || badge.State != BadgeIssued || badge.VisitorID != visitorID ||
			!visitorOK || visitor.State != VisitorActive {
			audit.Inconsistent++
		}
	}
	for hostID, badgeIDs := range p.hostBadges {
		if hostID == "" {
			audit.Inconsistent++
		}
		for badgeID := range badgeIDs {
			badge, ok := p.badges[badgeID]
			if !ok || badge.State != BadgeIssued || badge.HostID != hostID {
				audit.Inconsistent++
			}
		}
	}
	for hostID, count := range p.hostActive {
		if actualHostActive[hostID] != count {
			audit.Inconsistent++
		}
	}
	for hostID, count := range actualHostActive {
		if p.hostActive[hostID] != count {
			audit.Inconsistent++
		}
	}
	if len(p.visitorHeap) != activeVisitors || len(p.visitorItems) != activeVisitors {
		audit.Inconsistent++
	}
	if p.stats.Badges != audit.Badges || p.stats.Visitors != audit.Visitors ||
		p.stats.ActiveVisitors != activeVisitors || p.stats.CheckedOut != checkedOut ||
		p.stats.Available != available {
		audit.Inconsistent++
	}

	audit.ActiveVisitors = activeVisitors
	audit.CheckedOut = checkedOut
	audit.Available = available
	return audit, nil
}

func decodeSnapshot(data []byte) (snapshotData, error) {
	if len(data) < snapshotPrefix+snapshotCRC || string(data[:4]) != snapshotMagic {
		return snapshotData{}, ErrBadSnapshot
	}
	payloadSize := int(binary.LittleEndian.Uint32(data[4:8]))
	if len(data) != snapshotPrefix+payloadSize+snapshotCRC {
		return snapshotData{}, ErrBadSnapshot
	}
	payload := data[snapshotPrefix : snapshotPrefix+payloadSize]
	expectedChecksum := binary.LittleEndian.Uint32(data[snapshotPrefix+payloadSize:])
	if crc32.ChecksumIEEE(payload) != expectedChecksum {
		return snapshotData{}, ErrBadSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return snapshotData{}, ErrBadSnapshot
	}
	if snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion ||
		!validPoolConfig(snapshot.Config) || snapshot.Generation == 0 || snapshot.Round == 0 {
		return snapshotData{}, ErrBadSnapshot
	}
	if snapshot.Badges == nil {
		snapshot.Badges = make(map[string]VisitorBadge)
	}
	return snapshot, nil
}

// Snapshot exports badges, the round, the revision, the generation, config and
// counters as an authenticated framed JSON payload. The visitor registry and
// open checkout tickets are not part of the payload.
func (p *VisitorBadgePool) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	snapshot := snapshotData{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     p.cfg,
		Generation: p.generation,
		Revision:   p.revision,
		Round:      p.round,
		Sequence:   p.sequence,
		Stats:      p.stats,
		Badges:     make(map[string]VisitorBadge, len(p.badges)),
	}
	for badgeID, badge := range p.badges {
		snapshot.Badges[badgeID] = badge
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}

	frame := make([]byte, snapshotPrefix+len(payload)+snapshotCRC)
	copy(frame[:4], snapshotMagic)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(payload)))
	copy(frame[snapshotPrefix:], payload)
	binary.LittleEndian.PutUint32(frame[snapshotPrefix+len(payload):], crc32.ChecksumIEEE(payload))
	return frame, nil
}

// Restore replaces badges, configuration, round, revision, generation and
// counters with one snapshot atomically and rebuilds the visitor and host
// indexes from the restored badges. A badge count above the configured limit
// is accepted because a shrunk limit only governs later checkouts. A restored
// checked-out badge is kept only while its visitor is still registered and
// active and no other badge is held by that visitor at restore time; otherwise
// the badge is made available. Open tickets are cleared. A malformed payload is
// rejected and leaves the current state untouched.
func (p *VisitorBadgePool) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	badgeIDs := make([]string, 0, len(snapshot.Badges))
	for badgeID := range snapshot.Badges {
		badgeIDs = append(badgeIDs, badgeID)
	}
	sort.Strings(badgeIDs)

	newBadges := make(map[string]VisitorBadge, len(snapshot.Badges))
	newByVisitor := make(map[string]string)
	newHostBadges := make(map[string]map[string]struct{})
	checkedOut := 0

	for _, badgeID := range badgeIDs {
		badge := snapshot.Badges[badgeID]
		if badge.BadgeID != badgeID || badgeID == "" {
			return ErrBadSnapshot
		}

		switch badge.State {
		case BadgeAvailable:
			badge.State = BadgeAvailable
			badge.VisitorID = ""
			badge.HostID = ""
		case BadgeIssued:
			visitor, registered := p.visitors[badge.VisitorID]
			keep := badge.VisitorID != "" && registered && visitor.State == VisitorActive
			if keep {
				if current, conflict := newByVisitor[badge.VisitorID]; conflict && current != badgeID {
					keep = false
				}
			}
			if !keep {
				badge.State = BadgeAvailable
				badge.VisitorID = ""
				badge.HostID = ""
			} else {
				badge.HostID = visitor.HostID
				checkedOut++
				newByVisitor[badge.VisitorID] = badgeID
				hostSet := newHostBadges[visitor.HostID]
				if hostSet == nil {
					hostSet = make(map[string]struct{})
					newHostBadges[visitor.HostID] = hostSet
				}
				hostSet[badgeID] = struct{}{}
			}
		default:
			return ErrBadSnapshot
		}
		newBadges[badgeID] = badge
	}

	activeVisitors := 0
	for _, visitor := range p.visitors {
		if visitor.State == VisitorActive {
			activeVisitors++
		}
	}

	p.badges = newBadges
	p.byVisitor = newByVisitor
	p.hostBadges = newHostBadges
	p.tickets = make(map[string]CheckoutTicket)
	p.cfg = snapshot.Config
	p.generation = snapshot.Generation
	p.revision = snapshot.Revision
	p.round = snapshot.Round
	p.sequence = snapshot.Sequence
	p.stats = snapshot.Stats
	p.stats.Badges = len(newBadges)
	p.stats.Visitors = len(p.visitors)
	p.stats.ActiveVisitors = activeVisitors
	p.stats.CheckedOut = checkedOut
	p.stats.Available = len(newBadges) - checkedOut
	p.syncVersionStatsLocked()
	return nil
}
