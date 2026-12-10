package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while purchasing, paying, delivering and refunding battle
// pass orders.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrOrderExists     = errors.New("order already registered")
	ErrOrderMissing    = errors.New("order not found")
	ErrOrderLimit      = errors.New("order limit reached")
	ErrPlayerLimit     = errors.New("player order limit reached")
	ErrOrderState      = errors.New("order is not in the required state")
	ErrOrderGranted    = errors.New("order already delivered")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Order statuses kept by the ledger.
const (
	OrderPending  = "pending"
	OrderPaid     = "paid"
	OrderGranted  = "granted"
	OrderRefunded = "refunded"
)

// BattlePassPurchaseConfig bounds one battle pass purchase season.
type BattlePassPurchaseConfig struct {
	MaxOrders    int // orders the ledger may hold
	MaxPerPlayer int // orders one player may hold
	MaxQuantity  int // units one order may carry
	MaxPrice     int // price one order may carry
	AuditBudget  int // player index entries inspected by one audit pass
}

// OrderSpec asks to purchase one battle pass order.
type OrderSpec struct {
	OrderID   string
	PlayerID  string
	SeasonID  string
	ProductID string
	Quantity  int
	Price     int
}

// Order is the visible state of one purchase order.
type Order struct {
	OrderID    string
	PlayerID   string
	SeasonID   string
	ProductID  string
	Quantity   int
	Price      int
	Status     string
	Sequence   uint64
	Generation uint64
}

// PurchaseReport is the outcome of a purchase.
type PurchaseReport struct {
	OrderID      string
	PlayerID     string
	SeasonID     string
	Quantity     int
	Price        int
	Status       string
	PlayerOrders int // orders the player holds after this purchase
	Generation   uint64
}

// Grant is the visible record of one delivered order.
type Grant struct {
	GrantID    string
	OrderID    string
	PlayerID   string
	SeasonID   string
	Units      int
	Sequence   uint64
	Generation uint64
}

// GrantReport is the outcome of delivering one order.
type GrantReport struct {
	GrantID     string
	OrderID     string
	PlayerID    string
	SeasonID    string
	Units       int
	SeasonUnits int // units the player received in the season after this grant
	Generation  uint64
}

// Refund is the visible record of one refunded order.
type Refund struct {
	RefundID   string
	OrderID    string
	PlayerID   string
	Amount     int
	Sequence   uint64
	Generation uint64
}

// RefundReport is the outcome of refunding one order.
type RefundReport struct {
	RefundID   string
	OrderID    string
	PlayerID   string
	Amount     int
	Status     string
	Generation uint64
}

// SeasonSummary aggregates the orders of one season.
type SeasonSummary struct {
	SeasonID   string
	Orders     int
	Paid       int // orders waiting for delivery
	Granted    int // orders delivered so far
	Refunded   int // orders refunded so far
	Units      int // units delivered for the season
	Generation uint64
}

// AuditReport is the outcome of one bounded player index pass.
type AuditReport struct {
	Examined   int
	Repaired   int
	Retained   int
	BudgetLeft int
	Generation uint64
}

// PurchaseStats counts the activity of one purchase season.
type PurchaseStats struct {
	Orders       int
	Pending      int
	Paid         int
	Granted      int
	Refunded     int
	GrantUnits   int
	RefundAmount int
	Purchased    int64
	Payments     int64
	Grants       int64
	Refunds      int64
	Rotations    int64
	Repaired     int64
	Rejected     int64
	Generation   uint64
}

// orderRecord is one order plus the private identifier of its delivery.
type orderRecord struct {
	order   Order
	grantID string
}

// playerEntry is the private order index of one player.
type playerEntry struct {
	orderIDs  []string
	grantIDs  []string
	paid      int
	granted   int
	units     int
	seasons   []playerSeasonUnits
	seasonMap map[string]int
	gen       uint64
}

type playerSeasonUnits struct {
	seasonID string
	units    int
}

// seasonEntry is the private order index of one season.
type seasonEntry struct {
	orderIDs []string
	paid     int
	granted  int
	refunded int
	units    int
	gen      uint64
}

// BattlePassPurchaseLedger arbitrates battle pass orders, deliveries and
// refunds together with the player and season order indexes over one shared
// generation and audit budget.
type BattlePassPurchaseLedger struct {
	cfg BattlePassPurchaseConfig

	mu           sync.RWMutex
	generation   uint64
	sequence     uint64
	cursor       int
	orders       map[string]*orderRecord
	orderIDs     []string
	players      map[string]*playerEntry
	playerIDs    []string
	seasons      map[string]*seasonEntry
	seasonIDs    []string
	grants       map[string]*Grant
	grantOrder   []string
	refunds      map[string]*Refund
	refundOrder  []string
	statusCounts map[string]int
	lastAudit    AuditReport
	stats        PurchaseStats
}

// NewBattlePassPurchaseLedger builds a usable, empty season with the given
// bounds. The ledger starts at generation 1.
func NewBattlePassPurchaseLedger(cfg BattlePassPurchaseConfig) *BattlePassPurchaseLedger {
	return &BattlePassPurchaseLedger{
		cfg:          cfg,
		generation:   1,
		orders:       make(map[string]*orderRecord),
		players:      make(map[string]*playerEntry),
		seasons:      make(map[string]*seasonEntry),
		grants:       make(map[string]*Grant),
		refunds:      make(map[string]*Refund),
		statusCounts: make(map[string]int),
		stats:        PurchaseStats{Generation: 1},
	}
}

// Config returns the bounds the season was built with.
func (l *BattlePassPurchaseLedger) Config() BattlePassPurchaseConfig {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// order, delivery and refund in place. Invalid bounds are rejected unchanged.
func (l *BattlePassPurchaseLedger) Configure(cfg BattlePassPurchaseConfig) error {
	if !validBattlePassPurchaseConfig(cfg) {
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	l.advanceGenerationLocked()
	return nil
}

// Generation reports the current ledger generation.
func (l *BattlePassPurchaseLedger) Generation() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.generation
}

// RotateGeneration advances the generation and reports the new one. Every
// index entry written before the rotation is rebuilt by later audit passes.
func (l *BattlePassPurchaseLedger) RotateGeneration() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advanceGenerationLocked()
	return l.generation
}

// Purchase registers one pending order, indexes it under its player and its
// season, and rejects duplicate identifiers and orders beyond the configured
// bounds.
func (l *BattlePassPurchaseLedger) Purchase(spec OrderSpec) (PurchaseReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validBattlePassPurchaseConfig(l.cfg) || !validOrderSpec(spec, l.cfg) {
		return PurchaseReport{}, l.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := l.orders[spec.OrderID]; exists {
		return PurchaseReport{}, l.rejectLocked(ErrOrderExists)
	}
	if len(l.orders) >= l.cfg.MaxOrders {
		return PurchaseReport{}, l.rejectLocked(ErrOrderLimit)
	}
	if entry, ok := l.players[spec.PlayerID]; ok && len(entry.orderIDs) >= l.cfg.MaxPerPlayer {
		return PurchaseReport{}, l.rejectLocked(ErrPlayerLimit)
	}

	l.sequence++
	nextSequence := l.sequence
	rec := &orderRecord{order: Order{
		OrderID:    spec.OrderID,
		PlayerID:   spec.PlayerID,
		SeasonID:   spec.SeasonID,
		ProductID:  spec.ProductID,
		Quantity:   spec.Quantity,
		Price:      spec.Price,
		Status:     OrderPending,
		Sequence:   nextSequence,
		Generation: l.generation,
	}}
	l.orders[spec.OrderID] = rec
	l.orderIDs = append(l.orderIDs, spec.OrderID)

	player := l.players[spec.PlayerID]
	if player == nil {
		player = &playerEntry{gen: l.generation}
		l.players[spec.PlayerID] = player
		l.playerIDs = append(l.playerIDs, spec.PlayerID)
	}
	player.orderIDs = append(player.orderIDs, spec.OrderID)
	player.gen = l.generation

	season := l.seasons[spec.SeasonID]
	if season == nil {
		season = &seasonEntry{gen: l.generation}
		l.seasons[spec.SeasonID] = season
		l.seasonIDs = append(l.seasonIDs, spec.SeasonID)
	}
	season.orderIDs = append(season.orderIDs, spec.OrderID)
	season.gen = l.generation

	l.statusCounts[OrderPending]++
	l.stats.Orders++
	l.stats.Pending++
	l.stats.Purchased++
	l.stats.Generation = l.generation

	return PurchaseReport{
		OrderID:      spec.OrderID,
		PlayerID:     spec.PlayerID,
		SeasonID:     spec.SeasonID,
		Quantity:     spec.Quantity,
		Price:        spec.Price,
		Status:       OrderPending,
		PlayerOrders: len(player.orderIDs),
		Generation:   l.generation,
	}, nil
}

// Pay marks one pending order as paid. The amount must match the order price.
func (l *BattlePassPurchaseLedger) Pay(orderID string, amount int) (Order, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if orderID == "" || amount <= 0 {
		return Order{}, l.rejectLocked(ErrInvalidArgument)
	}
	rec, ok := l.orders[orderID]
	if !ok {
		return Order{}, l.rejectLocked(ErrOrderMissing)
	}
	if rec.order.Status != OrderPending {
		return Order{}, l.rejectLocked(ErrOrderState)
	}
	if amount != rec.order.Price {
		return Order{}, l.rejectLocked(ErrInvalidArgument)
	}

	l.sequence++
	rec.order.Status = OrderPaid
	rec.order.Sequence = l.sequence
	rec.order.Generation = l.generation

	player := l.players[rec.order.PlayerID]
	player.paid++
	player.gen = l.generation
	season := l.seasons[rec.order.SeasonID]
	season.paid++
	season.gen = l.generation

	l.statusCounts[OrderPending]--
	l.statusCounts[OrderPaid]++
	l.stats.Pending--
	l.stats.Paid++
	l.stats.Payments++
	l.stats.Generation = l.generation

	return rec.order, nil
}

// Grant delivers one paid order exactly once. The check for an earlier
// delivery and the delivery write are one atomic step: when several callers
// race with the same order exactly one may succeed.
func (l *BattlePassPurchaseLedger) Grant(orderID string) (GrantReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if orderID == "" {
		return GrantReport{}, l.rejectLocked(ErrInvalidArgument)
	}
	rec, ok := l.orders[orderID]
	if !ok {
		return GrantReport{}, l.rejectLocked(ErrOrderMissing)
	}
	if rec.order.Status == OrderGranted {
		return GrantReport{}, l.rejectLocked(ErrOrderGranted)
	}
	if rec.order.Status != OrderPaid {
		return GrantReport{}, l.rejectLocked(ErrOrderState)
	}

	l.sequence++
	grantID := "grant-" + strconv.FormatUint(l.sequence, 10)
	grant := &Grant{
		GrantID:    grantID,
		OrderID:    rec.order.OrderID,
		PlayerID:   rec.order.PlayerID,
		SeasonID:   rec.order.SeasonID,
		Units:      rec.order.Quantity,
		Sequence:   l.sequence,
		Generation: l.generation,
	}
	l.grants[grantID] = grant
	l.grantOrder = append(l.grantOrder, grantID)
	rec.grantID = grantID
	rec.order.Status = OrderGranted
	rec.order.Sequence = l.sequence
	rec.order.Generation = l.generation

	player := l.players[rec.order.PlayerID]
	player.paid--
	player.granted++
	player.units += rec.order.Quantity
	player.grantIDs = append(player.grantIDs, grantID)
	player.addSeasonUnits(rec.order.SeasonID, rec.order.Quantity)
	player.gen = l.generation

	season := l.seasons[rec.order.SeasonID]
	season.paid--
	season.granted++
	season.units += rec.order.Quantity
	season.gen = l.generation

	l.statusCounts[OrderPaid]--
	l.statusCounts[OrderGranted]++
	l.stats.Paid--
	l.stats.Granted++
	l.stats.Grants++
	l.stats.GrantUnits += rec.order.Quantity
	l.stats.Generation = l.generation

	return GrantReport{
		GrantID:     grantID,
		OrderID:     rec.order.OrderID,
		PlayerID:    rec.order.PlayerID,
		SeasonID:    rec.order.SeasonID,
		Units:       rec.order.Quantity,
		SeasonUnits: player.unitsForSeason(rec.order.SeasonID),
		Generation:  l.generation,
	}, nil
}

// Refund refunds one paid order. Delivered and already refunded orders are
// rejected.
func (l *BattlePassPurchaseLedger) Refund(orderID string) (RefundReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if orderID == "" {
		return RefundReport{}, l.rejectLocked(ErrInvalidArgument)
	}
	rec, ok := l.orders[orderID]
	if !ok {
		return RefundReport{}, l.rejectLocked(ErrOrderMissing)
	}
	if rec.order.Status != OrderPaid {
		return RefundReport{}, l.rejectLocked(ErrOrderState)
	}

	l.sequence++
	refundID := "refund-" + strconv.FormatUint(l.sequence, 10)
	refund := &Refund{
		RefundID:   refundID,
		OrderID:    rec.order.OrderID,
		PlayerID:   rec.order.PlayerID,
		Amount:     rec.order.Price,
		Sequence:   l.sequence,
		Generation: l.generation,
	}
	l.refunds[refundID] = refund
	l.refundOrder = append(l.refundOrder, refundID)
	rec.order.Status = OrderRefunded
	rec.order.Sequence = l.sequence
	rec.order.Generation = l.generation

	player := l.players[rec.order.PlayerID]
	player.paid--
	player.gen = l.generation
	season := l.seasons[rec.order.SeasonID]
	season.paid--
	season.refunded++
	season.gen = l.generation

	l.statusCounts[OrderPaid]--
	l.statusCounts[OrderRefunded]++
	l.stats.Paid--
	l.stats.Refunded++
	l.stats.Refunds++
	l.stats.RefundAmount += rec.order.Price
	l.stats.Generation = l.generation

	return RefundReport{
		RefundID:   refundID,
		OrderID:    rec.order.OrderID,
		PlayerID:   rec.order.PlayerID,
		Amount:     rec.order.Price,
		Status:     OrderRefunded,
		Generation: l.generation,
	}, nil
}

// Order reports one order.
func (l *BattlePassPurchaseLedger) Order(orderID string) (Order, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if rec, ok := l.orders[orderID]; ok {
		return rec.order, true
	}
	return Order{}, false
}

// Orders reports every order in purchase order.
func (l *BattlePassPurchaseLedger) Orders() []Order {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.orderIDs) == 0 {
		return nil
	}
	out := make([]Order, 0, len(l.orderIDs))
	for _, orderID := range l.orderIDs {
		if rec, ok := l.orders[orderID]; ok {
			out = append(out, rec.order)
		}
	}
	return out
}

// OrderCount reports how many orders the ledger holds.
func (l *BattlePassPurchaseLedger) OrderCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.orders)
}

// PlayerOrders reports every order of one player in purchase order.
func (l *BattlePassPurchaseLedger) PlayerOrders(playerID string) []Order {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entry, ok := l.players[playerID]
	if !ok || len(entry.orderIDs) == 0 {
		return nil
	}
	out := make([]Order, 0, len(entry.orderIDs))
	for _, orderID := range entry.orderIDs {
		if rec, ok := l.orders[orderID]; ok {
			out = append(out, rec.order)
		}
	}
	return out
}

// PlayerOrderCount reports how many orders one player holds.
func (l *BattlePassPurchaseLedger) PlayerOrderCount(playerID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if entry, ok := l.players[playerID]; ok {
		return len(entry.orderIDs)
	}
	return 0
}

// SeasonSummary reports the season aggregate.
func (l *BattlePassPurchaseLedger) SeasonSummary(seasonID string) (SeasonSummary, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entry, ok := l.seasons[seasonID]
	if !ok {
		return SeasonSummary{}, false
	}
	return SeasonSummary{
		SeasonID:   seasonID,
		Orders:     len(entry.orderIDs),
		Paid:       entry.paid,
		Granted:    entry.granted,
		Refunded:   entry.refunded,
		Units:      entry.units,
		Generation: l.generation,
	}, true
}

// SeasonOrders reports the first limit orders of one season in purchase order.
// A non-positive limit reports no order.
func (l *BattlePassPurchaseLedger) SeasonOrders(seasonID string, limit int) []Order {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if limit <= 0 {
		return nil
	}
	entry, ok := l.seasons[seasonID]
	if !ok || len(entry.orderIDs) == 0 {
		return nil
	}
	if limit > len(entry.orderIDs) {
		limit = len(entry.orderIDs)
	}
	out := make([]Order, 0, limit)
	for _, orderID := range entry.orderIDs[:limit] {
		if rec, ok := l.orders[orderID]; ok {
			out = append(out, rec.order)
		}
	}
	return out
}

// StatusCount reports how many orders currently carry one status.
func (l *BattlePassPurchaseLedger) StatusCount(status string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.statusCounts[status]
}

// GrantRecord reports the delivery of one order.
func (l *BattlePassPurchaseLedger) GrantRecord(orderID string) (Grant, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	rec, ok := l.orders[orderID]
	if !ok || rec.grantID == "" {
		return Grant{}, false
	}
	if grant, ok := l.grants[rec.grantID]; ok {
		return *grant, true
	}
	return Grant{}, false
}

// PlayerGrants reports every delivery of one player in delivery order.
func (l *BattlePassPurchaseLedger) PlayerGrants(playerID string) []Grant {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entry, ok := l.players[playerID]
	if !ok || len(entry.grantIDs) == 0 {
		return nil
	}
	out := make([]Grant, 0, len(entry.grantIDs))
	for _, grantID := range entry.grantIDs {
		if grant, ok := l.grants[grantID]; ok {
			out = append(out, *grant)
		}
	}
	return out
}

// GrantCount reports how many orders were delivered.
func (l *BattlePassPurchaseLedger) GrantCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.grants)
}

// Audit rebuilds the visible counters of the next player index entries. One
// pass inspects at most AuditBudget player entries, resumes where the previous
// pass stopped and never moves orders, deliveries or refunds.
func (l *BattlePassPurchaseLedger) Audit() (AuditReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	budget := l.effectiveAuditBudgetLocked()
	if budget <= 0 {
		return AuditReport{}, ErrInvalidArgument
	}
	report := AuditReport{BudgetLeft: budget, Generation: l.generation}
	if len(l.playerIDs) == 0 {
		l.cursor = 0
		l.lastAudit = report
		return report, nil
	}
	if l.cursor < 0 || l.cursor >= len(l.playerIDs) {
		l.cursor = 0
	}

	start := l.cursor
	index := start
	for report.Examined < budget && index < len(l.playerIDs) {
		playerID := l.playerIDs[index]
		player := l.players[playerID]
		if player != nil {
			paid, granted, units, seasons := l.rebuildPlayerLocked(player)
			if player.gen != l.generation || !sameSeasonUnits(player, seasons) ||
				player.paid != paid || player.granted != granted || player.units != units {
				player.paid = paid
				player.granted = granted
				player.units = units
				player.seasons = seasons
				player.seasonMap = nil
				if len(seasons) > 8 {
					player.seasonMap = make(map[string]int, len(seasons))
					for _, item := range seasons {
						player.seasonMap[item.seasonID] = item.units
					}
				}
				player.gen = l.generation
				report.Repaired++
			} else {
				report.Retained++
			}
		}
		report.Examined++
		index++
	}

	l.cursor = index
	if l.cursor >= len(l.playerIDs) {
		l.cursor = 0
	}
	report.BudgetLeft = budget - report.Examined
	l.stats.Repaired += int64(report.Repaired)
	l.lastAudit = report
	return report, nil
}

// LastAudit reports the outcome of the most recent audit pass.
func (l *BattlePassPurchaseLedger) LastAudit() AuditReport {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.lastAudit
}

// Stats reports the counters of the season.
func (l *BattlePassPurchaseLedger) Stats() PurchaseStats {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats
}

// Snapshot exports the season as opaque bytes.
func (l *BattlePassPurchaseLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	snap := purchaseSnapshot{
		Version:    purchaseSnapshotVersion,
		Config:     l.cfg,
		Generation: l.generation,
		Sequence:   l.sequence,
		Cursor:     l.cursor,
		LastAudit:  l.lastAudit,
		Stats:      l.stats,
	}
	if len(l.orderIDs) > 0 {
		snap.Orders = make([]Order, 0, len(l.orderIDs))
		for _, orderID := range l.orderIDs {
			if rec, ok := l.orders[orderID]; ok {
				snap.Orders = append(snap.Orders, rec.order)
			}
		}
	}
	if len(l.grantOrder) > 0 {
		snap.Grants = make([]Grant, 0, len(l.grantOrder))
		for _, grantID := range l.grantOrder {
			if grant, ok := l.grants[grantID]; ok {
				snap.Grants = append(snap.Grants, *grant)
			}
		}
	}
	if len(l.refundOrder) > 0 {
		snap.Refunds = make([]Refund, 0, len(l.refundOrder))
		for _, refundID := range l.refundOrder {
			if refund, ok := l.refunds[refundID]; ok {
				snap.Refunds = append(snap.Refunds, *refund)
			}
		}
	}
	l.mu.RUnlock()

	return marshalPurchaseSnapshot(snap)
}

// Restore replaces the whole season state with one snapshot atomically. The
// snapshot carries its own bounds.
func (l *BattlePassPurchaseLedger) Restore(data []byte) error {
	snap, err := unmarshalPurchaseSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	next, err := rebuildPurchaseLedger(snap)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	l.cfg = next.cfg
	l.generation = next.generation
	l.sequence = next.sequence
	l.cursor = next.cursor
	l.orders = next.orders
	l.orderIDs = next.orderIDs
	l.players = next.players
	l.playerIDs = next.playerIDs
	l.seasons = next.seasons
	l.seasonIDs = next.seasonIDs
	l.grants = next.grants
	l.grantOrder = next.grantOrder
	l.refunds = next.refunds
	l.refundOrder = next.refundOrder
	l.statusCounts = next.statusCounts
	l.lastAudit = next.lastAudit
	l.stats = next.stats
	l.mu.Unlock()
	return nil
}

// purchaseSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal player or season indexes
// directly.
type purchaseSnapshot struct {
	Version    int
	Config     BattlePassPurchaseConfig
	Generation uint64
	Sequence   uint64
	Cursor     int
	Orders     []Order
	Grants     []Grant
	Refunds    []Refund
	LastAudit  AuditReport
	Stats      PurchaseStats
}

const (
	purchaseSnapshotVersion = 1
	maxAuditEntries         = 32
)

// advanceGenerationLocked starts a new index generation. Existing player and
// season entries remain in place and are rebuilt by later bounded audits.
func (l *BattlePassPurchaseLedger) advanceGenerationLocked() {
	l.generation++
	l.stats.Generation = l.generation
	l.stats.Rotations++
}

func (l *BattlePassPurchaseLedger) rejectLocked(err error) error {
	l.stats.Rejected++
	return err
}

func (l *BattlePassPurchaseLedger) effectiveAuditBudgetLocked() int {
	if l.cfg.AuditBudget > maxAuditEntries {
		return maxAuditEntries
	}
	return l.cfg.AuditBudget
}

func validOrderSpec(spec OrderSpec, cfg BattlePassPurchaseConfig) bool {
	return spec.OrderID != "" &&
		spec.PlayerID != "" &&
		spec.SeasonID != "" &&
		spec.ProductID != "" &&
		spec.Quantity > 0 &&
		spec.Quantity <= cfg.MaxQuantity &&
		spec.Price > 0 &&
		spec.Price <= cfg.MaxPrice
}

func (p *playerEntry) addSeasonUnits(seasonID string, units int) {
	if p.seasonMap != nil {
		p.seasonMap[seasonID] += units
		return
	}
	for i := range p.seasons {
		if p.seasons[i].seasonID == seasonID {
			p.seasons[i].units += units
			return
		}
	}
	p.seasons = append(p.seasons, playerSeasonUnits{seasonID: seasonID, units: units})
	if len(p.seasons) > 8 {
		p.seasonMap = make(map[string]int, len(p.seasons))
		for _, item := range p.seasons {
			p.seasonMap[item.seasonID] = item.units
		}
	}
}

func (p *playerEntry) unitsForSeason(seasonID string) int {
	if p.seasonMap != nil {
		return p.seasonMap[seasonID]
	}
	for i := range p.seasons {
		if p.seasons[i].seasonID == seasonID {
			return p.seasons[i].units
		}
	}
	return 0
}

func sameSeasonUnits(player *playerEntry, rebuilt []playerSeasonUnits) bool {
	if player.seasonMap != nil {
		if len(player.seasonMap) != len(rebuilt) {
			return false
		}
		for _, item := range rebuilt {
			if player.seasonMap[item.seasonID] != item.units {
				return false
			}
		}
		return true
	}
	if len(player.seasons) != len(rebuilt) {
		return false
	}
	for i := range rebuilt {
		if player.seasons[i] != rebuilt[i] {
			return false
		}
	}
	return true
}

func (l *BattlePassPurchaseLedger) rebuildPlayerLocked(player *playerEntry) (int, int, int, []playerSeasonUnits) {
	paid := 0
	granted := 0
	units := 0
	seasons := make([]playerSeasonUnits, 0, len(player.orderIDs))
	for _, orderID := range player.orderIDs {
		rec, ok := l.orders[orderID]
		if !ok {
			continue
		}
		switch rec.order.Status {
		case OrderPaid:
			paid++
		case OrderGranted:
			granted++
			units += rec.order.Quantity
			found := false
			for i := range seasons {
				if seasons[i].seasonID == rec.order.SeasonID {
					seasons[i].units += rec.order.Quantity
					found = true
					break
				}
			}
			if !found {
				seasons = append(seasons, playerSeasonUnits{
					seasonID: rec.order.SeasonID,
					units:    rec.order.Quantity,
				})
			}
		}
	}
	return paid, granted, units, seasons
}

func unmarshalPurchaseSnapshot(data []byte) (purchaseSnapshot, error) {
	if len(data) == 0 {
		return purchaseSnapshot{}, ErrBadSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snap purchaseSnapshot
	if err := decoder.Decode(&snap); err != nil {
		return purchaseSnapshot{}, ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return purchaseSnapshot{}, ErrBadSnapshot
	}
	return snap, nil
}

func rebuildPurchaseLedger(snap purchaseSnapshot) (*BattlePassPurchaseLedger, error) {
	if snap.Version != purchaseSnapshotVersion || !validBattlePassPurchaseConfig(snap.Config) || snap.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	ledger := &BattlePassPurchaseLedger{
		cfg:          snap.Config,
		generation:   snap.Generation,
		sequence:     snap.Sequence,
		cursor:       snap.Cursor,
		orders:       make(map[string]*orderRecord, len(snap.Orders)),
		players:      make(map[string]*playerEntry, len(snap.Orders)),
		seasons:      make(map[string]*seasonEntry, len(snap.Orders)),
		grants:       make(map[string]*Grant, len(snap.Grants)),
		refunds:      make(map[string]*Refund, len(snap.Refunds)),
		statusCounts: make(map[string]int),
		lastAudit:    snap.LastAudit,
	}

	computed := PurchaseStats{Generation: snap.Generation}
	sequences := make(map[uint64]struct{}, len(snap.Orders)+len(snap.Grants)+len(snap.Refunds))
	var maxSequence uint64
	for _, order := range snap.Orders {
		if _, exists := ledger.orders[order.OrderID]; exists || !validSnapshotOrder(order) {
			return nil, ErrBadSnapshot
		}
		if _, exists := sequences[order.Sequence]; exists {
			return nil, ErrBadSnapshot
		}
		sequences[order.Sequence] = struct{}{}
		if order.Sequence > maxSequence {
			maxSequence = order.Sequence
		}

		rec := &orderRecord{order: order}
		ledger.orders[order.OrderID] = rec
		ledger.orderIDs = append(ledger.orderIDs, order.OrderID)
		ledger.statusCounts[order.Status]++
		computed.Orders++
		switch order.Status {
		case OrderPending:
			computed.Pending++
		case OrderPaid:
			computed.Paid++
		case OrderGranted:
			computed.Granted++
			computed.GrantUnits += order.Quantity
		case OrderRefunded:
			computed.Refunded++
			computed.RefundAmount += order.Price
		}

		player := ledger.players[order.PlayerID]
		if player == nil {
			player = &playerEntry{gen: snap.Generation}
			ledger.players[order.PlayerID] = player
			ledger.playerIDs = append(ledger.playerIDs, order.PlayerID)
		}
		player.orderIDs = append(player.orderIDs, order.OrderID)

		season := ledger.seasons[order.SeasonID]
		if season == nil {
			season = &seasonEntry{gen: snap.Generation}
			ledger.seasons[order.SeasonID] = season
			ledger.seasonIDs = append(ledger.seasonIDs, order.SeasonID)
		}
		season.orderIDs = append(season.orderIDs, order.OrderID)
	}

	for _, grant := range snap.Grants {
		if grant.GrantID == "" || grant.OrderID == "" || grant.PlayerID == "" || grant.SeasonID == "" ||
			grant.Units <= 0 || grant.Generation == 0 || grant.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := ledger.grants[grant.GrantID]; exists {
			return nil, ErrBadSnapshot
		}
		rec := ledger.orders[grant.OrderID]
		if rec == nil || rec.order.Status != OrderGranted || rec.grantID != "" ||
			grant.PlayerID != rec.order.PlayerID || grant.SeasonID != rec.order.SeasonID ||
			grant.Units != rec.order.Quantity || grant.Sequence != rec.order.Sequence {
			return nil, ErrBadSnapshot
		}
		stored := grant
		ledger.grants[grant.GrantID] = &stored
		ledger.grantOrder = append(ledger.grantOrder, grant.GrantID)
		rec.grantID = grant.GrantID
		player := ledger.players[grant.PlayerID]
		player.grantIDs = append(player.grantIDs, grant.GrantID)
	}

	refundedOrders := make(map[string]struct{}, len(snap.Refunds))
	for _, refund := range snap.Refunds {
		if refund.RefundID == "" || refund.OrderID == "" || refund.PlayerID == "" ||
			refund.Amount <= 0 || refund.Generation == 0 || refund.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := ledger.refunds[refund.RefundID]; exists {
			return nil, ErrBadSnapshot
		}
		rec := ledger.orders[refund.OrderID]
		if rec == nil || rec.order.Status != OrderRefunded || refund.PlayerID != rec.order.PlayerID ||
			refund.Amount != rec.order.Price || refund.Sequence != rec.order.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, exists := refundedOrders[refund.OrderID]; exists {
			return nil, ErrBadSnapshot
		}
		refundedOrders[refund.OrderID] = struct{}{}
		stored := refund
		ledger.refunds[refund.RefundID] = &stored
		ledger.refundOrder = append(ledger.refundOrder, refund.RefundID)
	}

	for _, order := range snap.Orders {
		rec := ledger.orders[order.OrderID]
		switch order.Status {
		case OrderGranted:
			if rec.grantID == "" {
				return nil, ErrBadSnapshot
			}
		case OrderRefunded:
			if _, ok := refundedOrders[order.OrderID]; !ok {
				return nil, ErrBadSnapshot
			}
		case OrderPending, OrderPaid:
			if rec.grantID != "" {
				return nil, ErrBadSnapshot
			}
			if _, ok := refundedOrders[order.OrderID]; ok {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
	}

	for _, playerID := range ledger.playerIDs {
		player := ledger.players[playerID]
		paid, granted, units, seasons := ledger.rebuildPlayerLocked(player)
		player.paid = paid
		player.granted = granted
		player.units = units
		player.seasons = seasons
		player.seasonMap = nil
		if len(seasons) > 8 {
			player.seasonMap = make(map[string]int, len(seasons))
			for _, item := range seasons {
				player.seasonMap[item.seasonID] = item.units
			}
		}
		player.gen = snap.Generation
		if player.granted != len(player.grantIDs) {
			return nil, ErrBadSnapshot
		}
	}

	for _, seasonID := range ledger.seasonIDs {
		season := ledger.seasons[seasonID]
		for _, orderID := range season.orderIDs {
			rec := ledger.orders[orderID]
			switch rec.order.Status {
			case OrderPaid:
				season.paid++
			case OrderGranted:
				season.granted++
				season.units += rec.order.Quantity
			case OrderRefunded:
				season.refunded++
			}
		}
		season.gen = snap.Generation
	}

	stats := snap.Stats
	if stats.Orders != computed.Orders || stats.Pending != computed.Pending ||
		stats.Paid != computed.Paid || stats.Granted != computed.Granted ||
		stats.Refunded != computed.Refunded || stats.GrantUnits != computed.GrantUnits ||
		stats.RefundAmount != computed.RefundAmount ||
		stats.Purchased != int64(computed.Orders) || stats.Grants != int64(computed.Granted) ||
		stats.Refunds != int64(computed.Refunded) ||
		stats.Payments != int64(computed.Paid+computed.Granted+computed.Refunded) ||
		stats.Generation != snap.Generation ||
		stats.Rotations < 0 || stats.Repaired < 0 || stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}
	if snap.Sequence < maxSequence {
		return nil, ErrBadSnapshot
	}
	if snap.Cursor < 0 || snap.Cursor > len(ledger.playerIDs) {
		return nil, ErrBadSnapshot
	}
	if snap.LastAudit.Examined < 0 || snap.LastAudit.Repaired < 0 ||
		snap.LastAudit.Repaired > snap.LastAudit.Examined ||
		snap.LastAudit.Retained != snap.LastAudit.Examined-snap.LastAudit.Repaired ||
		snap.LastAudit.BudgetLeft < 0 || snap.LastAudit.Generation > snap.Generation {
		return nil, ErrBadSnapshot
	}

	ledger.stats = stats
	return ledger, nil
}

func validSnapshotOrder(order Order) bool {
	if order.OrderID == "" || order.PlayerID == "" || order.SeasonID == "" || order.ProductID == "" ||
		order.Quantity <= 0 || order.Price <= 0 || order.Sequence == 0 || order.Generation == 0 {
		return false
	}
	switch order.Status {
	case OrderPending, OrderPaid, OrderGranted, OrderRefunded:
		return true
	default:
		return false
	}
}

// validBattlePassPurchaseConfig reports whether the bounds are usable.
func validBattlePassPurchaseConfig(cfg BattlePassPurchaseConfig) bool {
	return cfg.MaxOrders > 0 &&
		cfg.MaxPerPlayer > 0 &&
		cfg.MaxQuantity > 0 &&
		cfg.MaxPrice > 0 &&
		cfg.AuditBudget > 0
}

// marshalPurchaseSnapshot encodes a snapshot.
func marshalPurchaseSnapshot(snap purchaseSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
