package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the dispute ledger.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrSettlementExists  = errors.New("settlement already recorded")
	ErrSettlementMissing = errors.New("settlement not found")
	ErrSettlementLimit   = errors.New("settlement capacity reached")
	ErrSettlementState   = errors.New("settlement is not in a usable state")
	ErrDisputeExists     = errors.New("dispute already opened")
	ErrDisputeMissing    = errors.New("dispute not found")
	ErrDisputeLimit      = errors.New("open dispute limit reached")
	ErrDisputeState      = errors.New("dispute is not in a usable state")
	ErrDisputeNotParty   = errors.New("player is not a party to the settlement")
	ErrDisputeWindow     = errors.New("dispute window has closed")
	ErrCycleOrder        = errors.New("cycle must move forward")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Settlement states kept by the dispute ledger.
const (
	SettlementSettled  = "settled"
	SettlementDisputed = "disputed"
	SettlementRefunded = "refunded"
	SettlementReleased = "released"
)

// Dispute states kept by the dispute ledger.
const (
	DisputeOpen     = "open"
	DisputeAssigned = "assigned"
	DisputeResolved = "resolved"
	DisputeExpired  = "expired"
)

// Arbitration outcomes kept by the dispute ledger.
const (
	OutcomeUpheld   = "upheld"
	OutcomeRejected = "rejected"
)

const (
	snapshotMagic   = "gsb/batch67-go-game-auction-settlement-dispute"
	snapshotVersion = 1
	dueRNGSeed      = uint64(0x9e3779b97f4a7c15)
)

// DisputeConfig bounds one dispute ledger.
type DisputeConfig struct {
	MaxSettlements   int    // settlements the ledger may hold
	MaxDisputes      int    // disputes the ledger may hold
	MaxOpenPerPlayer int    // open or assigned disputes one player may file
	DisputeWindow    uint64 // cycles after a settlement when a dispute may open
	SweepBudget      int    // disputes one expiry sweep may process
	CompactBudget    int    // disputes one compaction pass may inspect
}

// SettlementRequest records one settled auction.
type SettlementRequest struct {
	SettlementID string
	AuctionID    string
	SellerID     string
	BuyerID      string
	Amount       int64
}

// Settlement is the visible state of one auction settlement.
type Settlement struct {
	SettlementID string
	AuctionID    string
	SellerID     string
	BuyerID      string
	Amount       int64
	Cycle        uint64
	Status       string
	Revision     uint64
}

// DisputeRequest opens one settlement dispute.
type DisputeRequest struct {
	DisputeID    string
	SettlementID string
	PlayerID     string
	Reason       string
}

// Dispute is the visible state of one settlement dispute.
type Dispute struct {
	DisputeID    string
	SettlementID string
	PlayerID     string
	ArbiterID    string
	Status       string
	Responses    int
	OpenedCycle  uint64
	Deadline     uint64
	Revision     uint64
}

// Arbitration is the visible result of one resolved dispute.
type Arbitration struct {
	DisputeID    string
	SettlementID string
	ArbiterID    string
	Outcome      string
	Amount       int64
	Cycle        uint64
	Revision     uint64
}

// DisputeSweepReport is the outcome of one bounded expiry sweep.
type DisputeSweepReport struct {
	Cycle      uint64
	Examined   int // disputes inspected in this pass
	Expired    int // disputes moved to the expired state
	Remaining  int // due disputes still waiting for a sweep
	BudgetLeft int // disputes the pass was allowed to inspect but did not
	Generation uint64
}

// DisputeCompactionReport is the outcome of one dispute compaction pass.
type DisputeCompactionReport struct {
	DisputesBefore int
	DisputesAfter  int
	Dropped        int // resolved or expired disputes removed
	Arbitrations   int // arbitration records retained
	Generation     uint64
}

// DisputeStats counts the activity of one dispute ledger.
type DisputeStats struct {
	Settlements int
	Disputes    int
	Open        int // open or assigned disputes
	Resolved    int
	Expired     int
	Upheld      int64
	Dismissed   int64
	Refunded    int64 // amount moved back to buyers by upheld disputes
	Rejected    int64
	Generation  uint64
}

// AuctionDisputeLedger arbitrates settlements, balances, disputes,
// arbitrations and the dispute indexes shared by the resolution and query
// paths.
//
// Every public operation holds l.mu across its whole validation-and-mutation
// critical section, so the same dispute can never be adjudicated or refunded
// twice concurrently. The expiry queue is a deterministic treap keyed by
// (deadline, dispute id), which makes oldest-due selection, the bounded sweep
// and the remaining-due count O(budget log N) instead of a full scan.
// Selector indexes keep only the ids they own; arbiter indexes are append-only
// id slices (each dispute is assigned and adjudicated once) and the
// settlement indexes are single-id maps because one settlement can have at
// most one dispute and one arbitration. A selective query therefore touches
// only its fan-out and sorts that small id list.
type AuctionDisputeLedger struct {
	cfg DisputeConfig

	mu                  sync.Mutex
	generation          uint64
	revision            uint64
	cycle               uint64
	settlements         map[string]*Settlement
	auctionSettlements  map[string]string
	disputes            map[string]*Dispute
	disputeBySettlement map[string]string
	arbitrations        map[string]*Arbitration
	balances            map[string]int64
	openByPlayer        map[string]int
	byStatus            map[string]map[string]struct{}
	byArbiter           map[string][]string
	arbByArbiter        map[string][]string
	arbBySettlement     map[string]string
	dueRoot             *dueNode
	dueRNG              uint64
	stats               DisputeStats
}

// dueKey orders the expiry queue by deadline first and dispute identifier
// second, matching the required oldest-first sweep order.
type dueKey struct {
	deadline uint64
	id       string
}

func (k dueKey) less(other dueKey) bool {
	if k.deadline != other.deadline {
		return k.deadline < other.deadline
	}
	return k.id < other.id
}

// dueNode is one deterministic-priority treap node carrying a subtree size.
type dueNode struct {
	key   dueKey
	prio  uint64
	left  *dueNode
	right *dueNode
	size  int
}

func dueNodeSize(node *dueNode) int {
	if node == nil {
		return 0
	}
	return node.size
}

func duePull(node *dueNode) {
	node.size = 1 + dueNodeSize(node.left) + dueNodeSize(node.right)
}

func dueRotateRight(node *dueNode) *dueNode {
	child := node.left
	node.left = child.right
	child.right = node
	duePull(node)
	duePull(child)
	return child
}

func dueRotateLeft(node *dueNode) *dueNode {
	child := node.right
	node.right = child.left
	child.left = node
	duePull(node)
	duePull(child)
	return child
}

func dueInsert(node *dueNode, item *dueNode) *dueNode {
	if node == nil {
		return item
	}
	if item.key.less(node.key) {
		node.left = dueInsert(node.left, item)
		if node.left.prio > node.prio {
			node = dueRotateRight(node)
		}
	} else {
		node.right = dueInsert(node.right, item)
		if node.right.prio > node.prio {
			node = dueRotateLeft(node)
		}
	}
	duePull(node)
	return node
}

func dueMerge(left, right *dueNode) *dueNode {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	if left.prio > right.prio {
		left.right = dueMerge(left.right, right)
		duePull(left)
		return left
	}
	right.left = dueMerge(left, right.left)
	duePull(right)
	return right
}

func dueDelete(node *dueNode, key dueKey) *dueNode {
	if node == nil {
		return nil
	}
	switch {
	case key.less(node.key):
		node.left = dueDelete(node.left, key)
	case node.key.less(key):
		node.right = dueDelete(node.right, key)
	default:
		return dueMerge(node.left, node.right)
	}
	duePull(node)
	return node
}

func dueMinimum(node *dueNode) *dueNode {
	if node == nil {
		return nil
	}
	for node.left != nil {
		node = node.left
	}
	return node
}

// dueCountBefore counts queued keys whose deadline is strictly below limit.
func dueCountBefore(node *dueNode, limit uint64) int {
	if node == nil {
		return 0
	}
	if node.key.deadline < limit {
		return dueNodeSize(node.left) + 1 + dueCountBefore(node.right, limit)
	}
	return dueCountBefore(node.left, limit)
}

// NewAuctionDisputeLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at cycle 0, generation 1 and revision 0.
func NewAuctionDisputeLedger(cfg DisputeConfig) *AuctionDisputeLedger {
	return &AuctionDisputeLedger{
		cfg:                 cfg,
		generation:          1,
		dueRNG:              dueRNGSeed,
		settlements:         make(map[string]*Settlement),
		auctionSettlements:  make(map[string]string),
		disputes:            make(map[string]*Dispute),
		disputeBySettlement: make(map[string]string),
		arbitrations:        make(map[string]*Arbitration),
		balances:            make(map[string]int64),
		openByPlayer:        make(map[string]int),
		byStatus:            make(map[string]map[string]struct{}),
		byArbiter:           make(map[string][]string),
		arbByArbiter:        make(map[string][]string),
		arbBySettlement:     make(map[string]string),
		stats:               DisputeStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *AuctionDisputeLedger) Config() DisputeConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds without touching settlements, disputes,
// arbitrations or balances. Every bound must be positive. A successful
// configuration advances the generation.
func (l *AuctionDisputeLedger) Configure(cfg DisputeConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validDisputeConfig(cfg) {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

func validDisputeConfig(cfg DisputeConfig) bool {
	return cfg.MaxSettlements > 0 &&
		cfg.MaxDisputes > 0 &&
		cfg.MaxOpenPerPlayer > 0 &&
		cfg.DisputeWindow > 0 &&
		cfg.SweepBudget > 0 &&
		cfg.CompactBudget > 0
}

// Cycle reports the current settlement cycle.
func (l *AuctionDisputeLedger) Cycle() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cycle
}

// AdvanceCycle moves the ledger to a later cycle. The new cycle must be
// strictly greater than the current cycle.
func (l *AuctionDisputeLedger) AdvanceCycle(cycle uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cycle <= l.cycle {
		l.stats.Rejected++
		return ErrCycleOrder
	}
	l.cycle = cycle
	return nil
}

// Generation reports the current index generation.
func (l *AuctionDisputeLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Stats returns the counters of the ledger.
func (l *AuctionDisputeLedger) Stats() DisputeStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Pending reports how many disputes are open or assigned.
func (l *AuctionDisputeLedger) Pending() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Open
}

// RecordSettlement records one auction settlement and moves the amount from
// the buyer to the seller. The identifiers must not be empty, seller and buyer
// must differ, the amount must be positive, neither the settlement nor the
// auction may already be recorded and the settlement capacity must not be
// reached. A recorded settlement starts settled at the current cycle and
// advances the revision.
func (l *AuctionDisputeLedger) RecordSettlement(req SettlementRequest) (Settlement, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.SettlementID == "" || req.AuctionID == "" || req.SellerID == "" || req.BuyerID == "" ||
		req.Amount <= 0 || req.SellerID == req.BuyerID {
		l.stats.Rejected++
		return Settlement{}, ErrInvalidArgument
	}
	if _, exists := l.settlements[req.SettlementID]; exists {
		l.stats.Rejected++
		return Settlement{}, ErrSettlementExists
	}
	if _, exists := l.auctionSettlements[req.AuctionID]; exists {
		l.stats.Rejected++
		return Settlement{}, ErrSettlementExists
	}
	if len(l.settlements) >= l.cfg.MaxSettlements {
		l.stats.Rejected++
		return Settlement{}, ErrSettlementLimit
	}

	l.revision++
	settlement := &Settlement{
		SettlementID: req.SettlementID,
		AuctionID:    req.AuctionID,
		SellerID:     req.SellerID,
		BuyerID:      req.BuyerID,
		Amount:       req.Amount,
		Cycle:        l.cycle,
		Status:       SettlementSettled,
		Revision:     l.revision,
	}
	l.settlements[settlement.SettlementID] = settlement
	l.auctionSettlements[settlement.AuctionID] = settlement.SettlementID
	l.balances[settlement.SellerID] += settlement.Amount
	l.balances[settlement.BuyerID] -= settlement.Amount
	l.stats.Settlements++
	return *settlement, nil
}

// Settlement reports one recorded settlement.
func (l *AuctionDisputeLedger) Settlement(settlementID string) (Settlement, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	settlement, ok := l.settlements[settlementID]
	if !ok {
		return Settlement{}, false
	}
	return *settlement, true
}

// Settlements reports every recorded settlement in ascending identifier order.
func (l *AuctionDisputeLedger) Settlements() []Settlement {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(l.settlements))
	for id := range l.settlements {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	result := make([]Settlement, 0, len(ids))
	for _, id := range ids {
		result = append(result, *l.settlements[id])
	}
	return result
}

// Balance reports the current balance of one player.
func (l *AuctionDisputeLedger) Balance(playerID string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.balances[playerID]
}

// OpenDispute opens one dispute against a recorded settlement. The dispute and
// settlement identifiers must not be empty, the settlement must exist and be
// settled, the filing player must be the buyer or the seller, the current
// cycle must not be later than the cycle the settlement was recorded plus the
// dispute window, the settlement must not already have a dispute and the
// player and total dispute capacities must not be reached. An opened dispute
// starts open with the settlement cycle plus the window as its deadline, marks
// the settlement disputed and advances the revision.
func (l *AuctionDisputeLedger) OpenDispute(req DisputeRequest) (Dispute, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.DisputeID == "" || req.SettlementID == "" {
		l.stats.Rejected++
		return Dispute{}, ErrInvalidArgument
	}
	if _, exists := l.disputes[req.DisputeID]; exists {
		l.stats.Rejected++
		return Dispute{}, ErrDisputeExists
	}
	settlement, ok := l.settlements[req.SettlementID]
	if !ok {
		l.stats.Rejected++
		return Dispute{}, ErrSettlementMissing
	}
	if _, exists := l.disputeBySettlement[req.SettlementID]; exists {
		l.stats.Rejected++
		return Dispute{}, ErrDisputeExists
	}
	if settlement.Status != SettlementSettled {
		l.stats.Rejected++
		return Dispute{}, ErrDisputeState
	}
	if req.PlayerID != settlement.SellerID && req.PlayerID != settlement.BuyerID {
		l.stats.Rejected++
		return Dispute{}, ErrDisputeNotParty
	}
	if l.cycle > settlement.Cycle+l.cfg.DisputeWindow {
		l.stats.Rejected++
		return Dispute{}, ErrDisputeWindow
	}
	if len(l.disputes) >= l.cfg.MaxDisputes {
		l.stats.Rejected++
		return Dispute{}, ErrDisputeLimit
	}
	if l.openByPlayer[req.PlayerID] >= l.cfg.MaxOpenPerPlayer {
		l.stats.Rejected++
		return Dispute{}, ErrDisputeLimit
	}

	l.revision++
	dispute := &Dispute{
		DisputeID:    req.DisputeID,
		SettlementID: req.SettlementID,
		PlayerID:     req.PlayerID,
		Status:       DisputeOpen,
		OpenedCycle:  l.cycle,
		Deadline:     settlement.Cycle + l.cfg.DisputeWindow,
		Revision:     l.revision,
	}
	l.disputes[dispute.DisputeID] = dispute
	l.disputeBySettlement[dispute.SettlementID] = dispute.DisputeID
	addStringSet(l.byStatus, dispute.Status, dispute.DisputeID)
	l.openByPlayer[dispute.PlayerID]++
	settlement.Status = SettlementDisputed
	l.stats.Disputes++
	l.stats.Open++
	l.insertDueLocked(dispute)
	return *dispute, nil
}

// Dispute reports one dispute.
func (l *AuctionDisputeLedger) Dispute(disputeID string) (Dispute, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	dispute, ok := l.disputes[disputeID]
	if !ok {
		return Dispute{}, false
	}
	return *dispute, true
}

// DisputeForSettlement reports the dispute opened against one settlement.
func (l *AuctionDisputeLedger) DisputeForSettlement(settlementID string) (Dispute, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	disputeID, ok := l.disputeBySettlement[settlementID]
	if !ok {
		return Dispute{}, false
	}
	dispute, ok := l.disputes[disputeID]
	if !ok {
		return Dispute{}, false
	}
	return *dispute, true
}

// Respond records one response on an open or assigned dispute. Responding to a
// resolved or expired dispute is rejected.
func (l *AuctionDisputeLedger) Respond(disputeID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	dispute, ok := l.disputes[disputeID]
	if !ok {
		l.stats.Rejected++
		return ErrDisputeMissing
	}
	if dispute.Status != DisputeOpen && dispute.Status != DisputeAssigned {
		l.stats.Rejected++
		return ErrDisputeState
	}
	dispute.Responses++
	l.revision++
	dispute.Revision = l.revision
	return nil
}

// AssignArbiter assigns one non-empty arbiter to an open dispute. Only an open
// dispute may be assigned, and the assignment advances the revision.
func (l *AuctionDisputeLedger) AssignArbiter(disputeID, arbiterID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if arbiterID == "" {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	dispute, ok := l.disputes[disputeID]
	if !ok {
		l.stats.Rejected++
		return ErrDisputeMissing
	}
	if dispute.Status != DisputeOpen {
		l.stats.Rejected++
		return ErrDisputeState
	}

	dispute.ArbiterID = arbiterID
	dispute.Status = DisputeAssigned
	l.revision++
	dispute.Revision = l.revision
	canonicalID := dispute.DisputeID
	removeStringSet(l.byStatus, DisputeOpen, canonicalID)
	addStringSet(l.byStatus, DisputeAssigned, canonicalID)
	l.byArbiter[arbiterID] = append(l.byArbiter[arbiterID], canonicalID)
	return nil
}

// Resolve decides one assigned dispute exactly once. The outcome must be
// upheld or rejected. An upheld dispute moves the settlement amount back from
// the seller to the buyer and marks the settlement refunded; a rejected
// dispute marks the settlement released without moving balances. A resolution
// moves the dispute to resolved, writes one arbitration record and advances
// the revision. Resolving twice or resolving a dispute that is not assigned is
// rejected.
func (l *AuctionDisputeLedger) Resolve(disputeID, outcome string) (Arbitration, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dispute, ok := l.disputes[disputeID]
	if !ok {
		l.stats.Rejected++
		return Arbitration{}, ErrDisputeMissing
	}
	if outcome != OutcomeUpheld && outcome != OutcomeRejected {
		l.stats.Rejected++
		return Arbitration{}, ErrInvalidArgument
	}
	if dispute.Status != DisputeAssigned {
		l.stats.Rejected++
		return Arbitration{}, ErrDisputeState
	}
	settlement, ok := l.settlements[dispute.SettlementID]
	if !ok {
		l.stats.Rejected++
		return Arbitration{}, ErrSettlementMissing
	}

	canonicalID := dispute.DisputeID
	l.revision++
	arbitration := &Arbitration{
		DisputeID:    canonicalID,
		SettlementID: dispute.SettlementID,
		ArbiterID:    dispute.ArbiterID,
		Outcome:      outcome,
		Cycle:        l.cycle,
		Revision:     l.revision,
	}

	dispute.Status = DisputeResolved
	dispute.Revision = l.revision
	removeStringSet(l.byStatus, DisputeAssigned, canonicalID)
	addStringSet(l.byStatus, DisputeResolved, canonicalID)
	l.releasePlayerSlotLocked(dispute.PlayerID)
	l.stats.Open--
	l.stats.Resolved++
	l.removeDueLocked(dispute)
	l.arbByArbiter[dispute.ArbiterID] = append(l.arbByArbiter[dispute.ArbiterID], canonicalID)
	l.arbBySettlement[dispute.SettlementID] = canonicalID
	l.arbitrations[canonicalID] = arbitration

	if outcome == OutcomeUpheld {
		arbitration.Amount = settlement.Amount
		l.balances[settlement.SellerID] -= settlement.Amount
		l.balances[settlement.BuyerID] += settlement.Amount
		settlement.Status = SettlementRefunded
		l.stats.Upheld++
		l.stats.Refunded += settlement.Amount
	} else {
		arbitration.Amount = 0
		settlement.Status = SettlementReleased
		l.stats.Dismissed++
	}
	return *arbitration, nil
}

// Arbitration reports the arbitration record of one resolved dispute.
func (l *AuctionDisputeLedger) Arbitration(disputeID string) (Arbitration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	arbitration, ok := l.arbitrations[disputeID]
	if !ok {
		return Arbitration{}, false
	}
	return *arbitration, true
}

// ArbitrationsForSettlement reports the arbitration records of one settlement.
func (l *AuctionDisputeLedger) ArbitrationsForSettlement(settlementID string) []Arbitration {
	l.mu.Lock()
	defer l.mu.Unlock()
	disputeID, ok := l.arbBySettlement[settlementID]
	if !ok {
		return []Arbitration{}
	}
	arbitration, ok := l.arbitrations[disputeID]
	if !ok {
		return []Arbitration{}
	}
	return []Arbitration{*arbitration}
}

// ArbitrationsByArbiter reports the arbitration records decided by one
// arbiter, ordered by dispute identifier.
func (l *AuctionDisputeLedger) ArbitrationsByArbiter(arbiterID string) []Arbitration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.collectArbitrations(l.arbByArbiter[arbiterID])
}

// DisputesByStatus reports every dispute in the given state in ascending
// identifier order.
func (l *AuctionDisputeLedger) DisputesByStatus(status string) []Dispute {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.collectDisputesSet(l.byStatus[status])
}

// DisputesByArbiter reports every dispute assigned to one arbiter in ascending
// identifier order.
func (l *AuctionDisputeLedger) DisputesByArbiter(arbiterID string) []Dispute {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.collectDisputesIDs(l.byArbiter[arbiterID])
}

// Sweep expires at most SweepBudget due disputes, oldest deadline first.
// Disputes whose deadline is earlier than the current cycle expire and their
// settlements are released without moving balances. The report carries the
// examined count, the expired count, the remaining due count and the unused
// budget. A pass that expires anything advances the generation.
func (l *AuctionDisputeLedger) Sweep() (DisputeSweepReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	cycle := l.cycle
	budget := l.cfg.SweepBudget
	if budget < 0 {
		budget = 0
	}
	examined := 0
	expired := 0
	for examined < budget {
		minimum := dueMinimum(l.dueRoot)
		if minimum == nil || minimum.key.deadline >= cycle {
			break
		}
		key := minimum.key
		l.dueRoot = dueDelete(l.dueRoot, key)
		examined++

		dispute := l.disputes[key.id]
		if dispute == nil {
			continue
		}
		previousStatus := dispute.Status
		dispute.Status = DisputeExpired
		canonicalID := dispute.DisputeID
		removeStringSet(l.byStatus, previousStatus, canonicalID)
		addStringSet(l.byStatus, DisputeExpired, canonicalID)
		l.releasePlayerSlotLocked(dispute.PlayerID)
		l.stats.Open--
		l.stats.Expired++
		if settlement := l.settlements[dispute.SettlementID]; settlement != nil {
			settlement.Status = SettlementReleased
		}
		expired++
	}

	remaining := dueCountBefore(l.dueRoot, cycle)
	if expired > 0 {
		l.generation++
		l.stats.Generation = l.generation
	}
	return DisputeSweepReport{
		Cycle:      cycle,
		Examined:   examined,
		Expired:    expired,
		Remaining:  remaining,
		BudgetLeft: budget - examined,
		Generation: l.generation,
	}, nil
}

// Compact removes every resolved or expired dispute along with its dispute
// index entries. Arbitration records, settlements and balances are preserved.
// A pass that removes anything advances the generation and leaves the
// revision unchanged.
func (l *AuctionDisputeLedger) Compact() (DisputeCompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	before := len(l.disputes)
	dropped := 0
	for disputeID, dispute := range l.disputes {
		if dispute.Status != DisputeResolved && dispute.Status != DisputeExpired {
			continue
		}
		removeStringSet(l.byStatus, dispute.Status, disputeID)
		delete(l.disputes, disputeID)
		l.stats.Disputes--
		if dispute.Status == DisputeResolved {
			l.stats.Resolved--
		} else {
			l.stats.Expired--
		}
		dropped++
	}

	// The arbiter dispute index is a plain id slice with no per-id deletion
	// hook; rebuild it from the disputes that survived compaction.
	rebuiltByArbiter := make(map[string][]string)
	for disputeID, dispute := range l.disputes {
		if dispute.ArbiterID != "" {
			rebuiltByArbiter[dispute.ArbiterID] = append(rebuiltByArbiter[dispute.ArbiterID], disputeID)
		}
	}
	l.byArbiter = rebuiltByArbiter

	after := len(l.disputes)
	if dropped > 0 {
		l.generation++
		l.stats.Generation = l.generation
	}
	return DisputeCompactionReport{
		DisputesBefore: before,
		DisputesAfter:  after,
		Dropped:        dropped,
		Arbitrations:   len(l.arbitrations),
		Generation:     l.generation,
	}, nil
}

// Snapshot exports the ledger as opaque bytes.
func (l *AuctionDisputeLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	data, err := json.Marshal(l.buildSnapshotLocked())
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (l *AuctionDisputeLedger) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.revision = restored.revision
	l.cycle = restored.cycle
	l.settlements = restored.settlements
	l.auctionSettlements = restored.auctionSettlements
	l.disputes = restored.disputes
	l.disputeBySettlement = restored.disputeBySettlement
	l.arbitrations = restored.arbitrations
	l.balances = restored.balances
	l.openByPlayer = restored.openByPlayer
	l.byStatus = restored.byStatus
	l.byArbiter = restored.byArbiter
	l.arbByArbiter = restored.arbByArbiter
	l.arbBySettlement = restored.arbBySettlement
	l.dueRoot = restored.dueRoot
	l.dueRNG = restored.dueRNG
	l.stats = restored.stats
	l.stats.Generation = l.generation
	return nil
}

// ---- index and queue helpers (caller holds l.mu) ----

func addStringSet(index map[string]map[string]struct{}, key, id string) {
	set := index[key]
	if set == nil {
		set = make(map[string]struct{})
		index[key] = set
	}
	set[id] = struct{}{}
}

func removeStringSet(index map[string]map[string]struct{}, key, id string) {
	set := index[key]
	if set == nil {
		return
	}
	delete(set, id)
	if len(set) == 0 {
		delete(index, key)
	}
}

// releasePlayerSlotLocked decrements the pending-per-player counter and drops
// the key once it reaches zero so the map only tracks players with pending
// disputes.
func (l *AuctionDisputeLedger) releasePlayerSlotLocked(playerID string) {
	l.openByPlayer[playerID]--
	if l.openByPlayer[playerID] <= 0 {
		delete(l.openByPlayer, playerID)
	}
}

func sortedIDs(ids []string) []string {
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	return sorted
}

func (l *AuctionDisputeLedger) collectDisputesSet(set map[string]struct{}) []Dispute {
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	return l.collectDisputesIDs(ids)
}

func (l *AuctionDisputeLedger) collectDisputesIDs(ids []string) []Dispute {
	result := make([]Dispute, 0, len(ids))
	for _, id := range sortedIDs(ids) {
		if dispute := l.disputes[id]; dispute != nil {
			result = append(result, *dispute)
		}
	}
	return result
}

func (l *AuctionDisputeLedger) collectArbitrations(ids []string) []Arbitration {
	result := make([]Arbitration, 0, len(ids))
	for _, id := range sortedIDs(ids) {
		if arbitration := l.arbitrations[id]; arbitration != nil {
			result = append(result, *arbitration)
		}
	}
	return result
}

func (l *AuctionDisputeLedger) nextDuePriorityLocked() uint64 {
	x := l.dueRNG
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	l.dueRNG = x
	if x == 0 {
		l.dueRNG = dueRNGSeed
		return dueRNGSeed
	}
	return x
}

func (l *AuctionDisputeLedger) insertDueLocked(dispute *Dispute) {
	node := &dueNode{
		key:  dueKey{deadline: dispute.Deadline, id: dispute.DisputeID},
		prio: l.nextDuePriorityLocked(),
		size: 1,
	}
	l.dueRoot = dueInsert(l.dueRoot, node)
}

func (l *AuctionDisputeLedger) removeDueLocked(dispute *Dispute) {
	l.dueRoot = dueDelete(l.dueRoot, dueKey{deadline: dispute.Deadline, id: dispute.DisputeID})
}

// ---- opaque snapshot encoding ----

type snapshotEnvelope struct {
	Magic        string           `json:"magic"`
	Version      int              `json:"version"`
	Config       DisputeConfig    `json:"config"`
	Generation   uint64           `json:"generation"`
	Revision     uint64           `json:"revision"`
	Cycle        uint64           `json:"cycle"`
	Stats        DisputeStats     `json:"stats"`
	Settlements  []Settlement     `json:"settlements"`
	Disputes     []Dispute        `json:"disputes"`
	Arbitrations []Arbitration    `json:"arbitrations"`
	Balances     map[string]int64 `json:"balances"`
}

func (l *AuctionDisputeLedger) buildSnapshotLocked() snapshotEnvelope {
	envelope := snapshotEnvelope{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     l.cfg,
		Generation: l.generation,
		Revision:   l.revision,
		Cycle:      l.cycle,
		Stats:      l.stats,
		Balances:   make(map[string]int64, len(l.balances)),
	}
	envelope.Stats.Generation = l.generation

	envelope.Settlements = make([]Settlement, 0, len(l.settlements))
	for _, settlement := range l.settlements {
		envelope.Settlements = append(envelope.Settlements, *settlement)
	}
	sort.Slice(envelope.Settlements, func(i, j int) bool {
		return envelope.Settlements[i].SettlementID < envelope.Settlements[j].SettlementID
	})

	envelope.Disputes = make([]Dispute, 0, len(l.disputes))
	for _, dispute := range l.disputes {
		envelope.Disputes = append(envelope.Disputes, *dispute)
	}
	sort.Slice(envelope.Disputes, func(i, j int) bool {
		return envelope.Disputes[i].DisputeID < envelope.Disputes[j].DisputeID
	})

	envelope.Arbitrations = make([]Arbitration, 0, len(l.arbitrations))
	for _, arbitration := range l.arbitrations {
		envelope.Arbitrations = append(envelope.Arbitrations, *arbitration)
	}
	sort.Slice(envelope.Arbitrations, func(i, j int) bool {
		return envelope.Arbitrations[i].DisputeID < envelope.Arbitrations[j].DisputeID
	})

	for playerID, balance := range l.balances {
		envelope.Balances[playerID] = balance
	}
	return envelope
}

// decodeSnapshot validates the payload and builds a fresh ledger with every
// derived index and the due treap rebuilt from the core tables. It never
// touches the live ledger.
func decodeSnapshot(data []byte) (*AuctionDisputeLedger, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validDisputeConfig(envelope.Config) {
		return nil, ErrBadSnapshot
	}

	restored := NewAuctionDisputeLedger(envelope.Config)
	restored.generation = envelope.Generation
	restored.revision = envelope.Revision
	restored.cycle = envelope.Cycle
	restored.stats = envelope.Stats
	restored.stats.Generation = envelope.Generation
	for playerID, balance := range envelope.Balances {
		restored.balances[playerID] = balance
	}

	for index := range envelope.Settlements {
		settlement := envelope.Settlements[index]
		if settlement.SettlementID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.settlements[settlement.SettlementID]; exists {
			return nil, ErrBadSnapshot
		}
		copySettlement := settlement
		restored.settlements[settlement.SettlementID] = &copySettlement
		if settlement.AuctionID != "" {
			if owner, exists := restored.auctionSettlements[settlement.AuctionID]; exists &&
				owner != settlement.SettlementID {
				return nil, ErrBadSnapshot
			}
			restored.auctionSettlements[settlement.AuctionID] = settlement.SettlementID
		}
	}

	for index := range envelope.Disputes {
		dispute := envelope.Disputes[index]
		if dispute.DisputeID == "" || dispute.SettlementID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.disputes[dispute.DisputeID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.settlements[dispute.SettlementID]; !ok {
			return nil, ErrBadSnapshot
		}
		copyDispute := dispute
		restored.disputes[dispute.DisputeID] = &copyDispute
		restored.disputeBySettlement[dispute.SettlementID] = dispute.DisputeID
		addStringSet(restored.byStatus, dispute.Status, dispute.DisputeID)
		if dispute.ArbiterID != "" {
			restored.byArbiter[dispute.ArbiterID] = append(restored.byArbiter[dispute.ArbiterID], dispute.DisputeID)
		}
		if dispute.Status == DisputeOpen || dispute.Status == DisputeAssigned {
			restored.openByPlayer[dispute.PlayerID]++
			restored.insertDueLocked(&copyDispute)
		}
	}

	for index := range envelope.Arbitrations {
		arbitration := envelope.Arbitrations[index]
		if arbitration.DisputeID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.arbitrations[arbitration.DisputeID]; exists {
			return nil, ErrBadSnapshot
		}
		if previous, exists := restored.arbBySettlement[arbitration.SettlementID]; exists && previous != arbitration.DisputeID {
			return nil, ErrBadSnapshot
		}
		copyArbitration := arbitration
		restored.arbitrations[arbitration.DisputeID] = &copyArbitration
		restored.arbByArbiter[arbitration.ArbiterID] = append(restored.arbByArbiter[arbitration.ArbiterID], arbitration.DisputeID)
		restored.arbBySettlement[arbitration.SettlementID] = arbitration.DisputeID
	}

	return restored, nil
}
