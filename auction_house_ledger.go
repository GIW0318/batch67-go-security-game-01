package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// errNotImplemented remains as a package-level compatibility marker.
var errNotImplemented = errors.New("not implemented")

// Errors reported while opening lots, bidding, settling and compacting.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrLotExists       = errors.New("lot already exists")
	ErrLotMissing      = errors.New("lot not found")
	ErrLotLimit        = errors.New("lot limit reached")
	ErrLotState        = errors.New("lot is not in a usable state")
	ErrBidExists       = errors.New("bid already exists")
	ErrBidMissing      = errors.New("bid not found")
	ErrBidLimit        = errors.New("bid limit reached for this lot")
	ErrBidTooLow       = errors.New("bid does not clear the reserve or the increment")
	ErrBidderHoldsBid  = errors.New("bidder already holds the active bid")
	ErrBidState        = errors.New("bid is not in a usable state")
	ErrNoBid           = errors.New("lot has no bid to settle")
	ErrCycleBackwards  = errors.New("cycle does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Lot states kept by the ledger.
const (
	LotOpen    = "open"
	LotSettled = "settled"
	LotVoided  = "voided"
)

// Bid states kept by the ledger.
const (
	BidActive    = "active"
	BidOutbid    = "outbid"
	BidWon       = "won"
	BidLost      = "lost"
	BidWithdrawn = "withdrawn"
)

const (
	maxInt64        = int64(^uint64(0) >> 1)
	snapshotVersion = 1
)

// AuctionConfig bounds one auction house ledger.
type AuctionConfig struct {
	MaxLots       int   // live lots, open only
	MaxBidsPerLot int   // bid records retained per lot
	MinIncrement  int64 // smallest raise above the active bid
	ReclaimBudget int   // lots inspected by one reclaim pass
	LotTTL        int   // cycles a lot stays open
}

// LotRequest asks to open one auction lot.
type LotRequest struct {
	LotID        string
	SellerID     string
	ItemID       string
	ReservePrice int64
	Cycle        uint64
}

// BidRequest asks to place one bid on an open lot.
type BidRequest struct {
	BidID    string
	LotID    string
	BidderID string
	Amount   int64
	Cycle    uint64
}

// Lot is the visible record of one auction lot.
type Lot struct {
	LotID        string
	SellerID     string
	ItemID       string
	ReservePrice int64
	State        string
	Sequence     uint64
	Bids         int // bid records retained for this lot
	Highest      int64
	CloseCycle   uint64
}

// Bid is the visible record of one auction bid.
type Bid struct {
	BidID    string
	LotID    string
	BidderID string
	Amount   int64
	State    string
	Sequence uint64
	Cycle    uint64
}

// Settlement is one immutable payment entry produced by a settled lot.
type Settlement struct {
	EntryID  string
	LotID    string
	SellerID string
	BuyerID  string
	Amount   int64
	Sequence uint64
	Cycle    uint64
}

// ReclaimReport is the outcome of one bounded closing pass.
type ReclaimReport struct {
	Cycle      uint64
	Examined   int // lots inspected in this pass
	Reclaimed  int // lots closed and moved to a terminal state
	Settled    int // reclaimed lots that produced a settlement
	Voided     int // reclaimed lots without a bid
	Retained   int // inspected lots that stayed open
	BudgetLeft int // lots the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one lot and bid index compaction.
type CompactionReport struct {
	LotsBefore  int
	LotsAfter   int
	LotsDropped int // terminal lot records removed
	BidsDropped int // bid records removed with them
	EntriesKept int // settlement entries retained
	Generation  uint64
}

// AuctionStats counts the activity of one auction house ledger.
type AuctionStats struct {
	Lots       int // open lots
	Bids       int // bid records retained on live lots
	Entries    int // settlement entries retained
	Opened     int64
	BidPlaced  int64
	Outbid     int64
	Withdrawn  int64
	Settled    int64
	Voided     int64
	Reclaimed  int64
	Rejected   int64
	Generation uint64
}

// lotState is one lot plus its bid order and direct active-bid indexes.
type lotState struct {
	lot      Lot
	order    []*bidState
	highest  *bidState
	openPrev *lotState
	openNext *lotState
}

// bidState is one retained bid and its insertion-order eligibility links.
type bidState struct {
	bid          Bid
	lot          *lotState
	prevEligible *bidState
	nextEligible *bidState
}

// settlementRecord is one retained payment entry.
type settlementRecord struct {
	settlement Settlement
}

// AuctionHouseLedger arbitrates lots, bids, settlement entries, bounded
// closing passes and index compaction over one shared book.
type AuctionHouseLedger struct {
	cfg AuctionConfig

	mu sync.Mutex

	cycle      uint64
	generation uint64
	lotSeq     uint64
	bidSeq     uint64
	entrySeq   uint64

	cursor    *lotState
	cursorSeq uint64
	openHead  *lotState
	openTail  *lotState
	openCount int

	lots             map[string]*lotState
	bids             map[string]*bidState
	settlements      map[string]*settlementRecord
	settlementsByLot map[string][]Settlement
	settlementOrder  []Settlement
	balances         map[string]int64
	pendingBySeller  map[string]int
	stats            AuctionStats
}

// NewAuctionHouseLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at cycle 0 and generation 1.
func NewAuctionHouseLedger(cfg AuctionConfig) *AuctionHouseLedger {
	return &AuctionHouseLedger{
		cfg:              cfg,
		generation:       1,
		lots:             make(map[string]*lotState),
		bids:             make(map[string]*bidState),
		settlements:      make(map[string]*settlementRecord),
		settlementsByLot: make(map[string][]Settlement),
		balances:         make(map[string]int64),
		pendingBySeller:  make(map[string]int),
		stats:            AuctionStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (a *AuctionHouseLedger) Config() AuctionConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// live lot, bid and settlement entry in place. Invalid bounds are rejected
// unchanged.
func (a *AuctionHouseLedger) Configure(cfg AuctionConfig) error {
	if !validAuctionConfig(cfg) {
		a.mu.Lock()
		a.stats.Rejected++
		a.mu.Unlock()
		return ErrInvalidArgument
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = cfg
	a.generation++
	a.stats.Generation = a.generation
	return nil
}

// Cycle reports the current auction cycle.
func (a *AuctionHouseLedger) Cycle() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cycle
}

// AdvanceTo moves the ledger to a cycle that is not earlier than the current
// one.
func (a *AuctionHouseLedger) AdvanceTo(cycle uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cycle < a.cycle {
		return a.rejectLocked(ErrCycleBackwards)
	}
	a.cycle = cycle
	return nil
}

// Generation reports the current book generation. Configure advances it.
func (a *AuctionHouseLedger) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// OpenLot opens one auction lot at the given cycle. The request cycle must
// not be earlier than the ledger cycle and the lot closes at that cycle plus
// the configured time to live. An accepted lot consumes one live slot and
// advances the lot sequence.
func (a *AuctionHouseLedger) OpenLot(req LotRequest) (Lot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if blankIdentifier(req.LotID) || blankIdentifier(req.SellerID) || blankIdentifier(req.ItemID) || req.ReservePrice <= 0 {
		return Lot{}, a.rejectLocked(ErrInvalidArgument)
	}
	if req.Cycle < a.cycle {
		return Lot{}, a.rejectLocked(ErrCycleBackwards)
	}
	if _, exists := a.lots[req.LotID]; exists {
		return Lot{}, a.rejectLocked(ErrLotExists)
	}
	if a.openCount >= a.cfg.MaxLots {
		return Lot{}, a.rejectLocked(ErrLotLimit)
	}
	closeCycle, overflow := addCycle(req.Cycle, a.cfg.LotTTL)
	if overflow {
		return Lot{}, a.rejectLocked(ErrInvalidArgument)
	}

	a.lotSeq++
	lot := &lotState{
		lot: Lot{
			LotID:        req.LotID,
			SellerID:     req.SellerID,
			ItemID:       req.ItemID,
			ReservePrice: req.ReservePrice,
			State:        LotOpen,
			Sequence:     a.lotSeq,
			CloseCycle:   closeCycle,
		},
	}
	a.lots[req.LotID] = lot
	a.appendOpenLocked(lot)
	a.changePendingLocked(req.SellerID, 1)

	a.stats.Opened++
	a.stats.Lots = a.openCount
	a.stats.Generation = a.generation
	return lot.lot, nil
}

// Bid places one bid on an open lot. The first bid must clear the reserve and
// every later bid must clear the active highest bid by the configured
// increment. A bidder may hold only one active bid per lot; a bidder who was
// outbid may bid again. The request cycle must not be earlier than the
// ledger cycle. A rejected bid leaves no record and does not consume an
// identifier. An accepted bid advances the bid sequence.
func (a *AuctionHouseLedger) Bid(req BidRequest) (Bid, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if blankIdentifier(req.BidID) || blankIdentifier(req.LotID) || blankIdentifier(req.BidderID) || req.Amount <= 0 {
		return Bid{}, a.rejectLocked(ErrInvalidArgument)
	}
	if req.Cycle < a.cycle {
		return Bid{}, a.rejectLocked(ErrCycleBackwards)
	}
	lot, exists := a.lots[req.LotID]
	if !exists {
		return Bid{}, a.rejectLocked(ErrLotMissing)
	}
	if lot.lot.State != LotOpen {
		return Bid{}, a.rejectLocked(ErrLotState)
	}
	if _, exists := a.bids[req.BidID]; exists {
		return Bid{}, a.rejectLocked(ErrBidExists)
	}
	if len(lot.order) >= a.cfg.MaxBidsPerLot {
		return Bid{}, a.rejectLocked(ErrBidLimit)
	}
	if lot.highest != nil && lot.highest.bid.State == BidActive && lot.highest.bid.BidderID == req.BidderID {
		return Bid{}, a.rejectLocked(ErrBidderHoldsBid)
	}
	if req.Amount < lot.lot.ReservePrice {
		return Bid{}, a.rejectLocked(ErrBidTooLow)
	}
	if lot.highest != nil {
		minimum, overflow := addInt64(lot.highest.bid.Amount, a.cfg.MinIncrement)
		if overflow || req.Amount < minimum {
			return Bid{}, a.rejectLocked(ErrBidTooLow)
		}
	}

	a.bidSeq++
	bidState := &bidState{
		bid: Bid{
			BidID:    req.BidID,
			LotID:    lot.lot.LotID,
			BidderID: req.BidderID,
			Amount:   req.Amount,
			State:    BidActive,
			Sequence: a.bidSeq,
			Cycle:    req.Cycle,
		},
		lot: lot,
	}

	lot.order = append(lot.order, bidState)
	a.bids[req.BidID] = bidState

	previous := lot.highest
	if previous != nil {
		previous.bid.State = BidOutbid
		previous.nextEligible = bidState
		bidState.prevEligible = previous
		a.stats.Outbid++
	}

	lot.highest = bidState
	lot.lot.Highest = req.Amount
	lot.lot.Bids = len(lot.order)

	a.stats.BidPlaced++
	a.stats.Bids++
	return bidState.bid, nil
}

// WithdrawBid withdraws one active bid. The previous eligible bid, when
// present, becomes active again.
func (a *AuctionHouseLedger) WithdrawBid(bidID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if blankIdentifier(bidID) {
		return a.rejectLocked(ErrInvalidArgument)
	}
	bidState, exists := a.bids[bidID]
	if !exists {
		return a.rejectLocked(ErrBidMissing)
	}
	lot := bidState.lot
	if lot == nil || lot.lot.State != LotOpen || bidState.bid.State != BidActive || lot.highest != bidState {
		return a.rejectLocked(ErrBidState)
	}

	previous := bidState.prevEligible
	bidState.bid.State = BidWithdrawn
	if previous != nil {
		previous.nextEligible = nil
	}
	bidState.prevEligible = nil
	bidState.nextEligible = nil

	lot.highest = previous
	if previous != nil {
		previous.bid.State = BidActive
		lot.lot.Highest = previous.bid.Amount
	} else {
		lot.lot.Highest = 0
	}

	a.stats.Withdrawn++
	return nil
}

// Lot reports one lot, including terminal records that have not been
// compacted yet.
func (a *AuctionHouseLedger) Lot(lotID string) (Lot, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	lot, exists := a.lots[lotID]
	if !exists {
		return Lot{}, false
	}
	return lot.lot, true
}

// Lots reports every open lot in opening order.
func (a *AuctionHouseLedger) Lots() []Lot {
	a.mu.Lock()
	defer a.mu.Unlock()
	result := make([]Lot, 0, a.openCount)
	for lot := a.openHead; lot != nil; lot = lot.openNext {
		result = append(result, lot.lot)
	}
	return result
}

// HighestBid reports the highest retained bid of one lot that is active,
// winning or lost. Withdrawn bids are skipped.
func (a *AuctionHouseLedger) HighestBid(lotID string) (Bid, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	lot, exists := a.lots[lotID]
	if !exists || lot.highest == nil {
		return Bid{}, false
	}
	switch lot.highest.bid.State {
	case BidActive, BidWon, BidLost:
		return lot.highest.bid, true
	default:
		return Bid{}, false
	}
}

// BidderBid reports the active or winning bid of one bidder on one lot.
// Outbid, withdrawn and lost bids are not reported.
func (a *AuctionHouseLedger) BidderBid(lotID, bidderID string) (Bid, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	lot, exists := a.lots[lotID]
	if !exists {
		return Bid{}, false
	}
	if lot.highest != nil && lot.highest.bid.BidderID == bidderID &&
		lot.highest.bid.State == BidActive && lot.lot.State == LotOpen {
		return lot.highest.bid, true
	}
	if lot.lot.State == LotSettled && lot.highest != nil &&
		lot.highest.bid.State == BidWon && lot.highest.bid.BidderID == bidderID {
		return lot.highest.bid, true
	}
	return Bid{}, false
}

// BidCount reports how many bid records one lot retains.
func (a *AuctionHouseLedger) BidCount(lotID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	lot, exists := a.lots[lotID]
	if !exists {
		return 0
	}
	return len(lot.order)
}

// BidRecord reports one retained bid, including outbid, withdrawn, winning
// and lost records.
func (a *AuctionHouseLedger) BidRecord(bidID string) (Bid, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	bid, exists := a.bids[bidID]
	if !exists {
		return Bid{}, false
	}
	return bid.bid, true
}

// Settle closes one open lot that carries an active bid, writes exactly one
// settlement entry and updates both balances. A lot settles once.
func (a *AuctionHouseLedger) Settle(lotID string, cycle uint64) (Settlement, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if blankIdentifier(lotID) {
		return Settlement{}, a.rejectLocked(ErrInvalidArgument)
	}
	if cycle < a.cycle {
		return Settlement{}, a.rejectLocked(ErrCycleBackwards)
	}
	lot, exists := a.lots[lotID]
	if !exists {
		return Settlement{}, a.rejectLocked(ErrLotMissing)
	}
	if lot.lot.State != LotOpen {
		return Settlement{}, a.rejectLocked(ErrLotState)
	}
	if lot.highest == nil || lot.highest.bid.State != BidActive {
		return Settlement{}, a.rejectLocked(ErrNoBid)
	}

	a.cycle = cycle
	return a.settleOpenLotLocked(lot, cycle), nil
}

// VoidLot closes one open lot without a payment. Every active bid becomes
// lost and no settlement entry is written.
func (a *AuctionHouseLedger) VoidLot(lotID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if blankIdentifier(lotID) {
		return a.rejectLocked(ErrInvalidArgument)
	}
	lot, exists := a.lots[lotID]
	if !exists {
		return a.rejectLocked(ErrLotMissing)
	}
	if lot.lot.State != LotOpen {
		return a.rejectLocked(ErrLotState)
	}

	a.voidOpenLotLocked(lot)
	return nil
}

// Settlement reports one retained payment entry.
func (a *AuctionHouseLedger) Settlement(entryID string) (Settlement, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	record, exists := a.settlements[entryID]
	if !exists {
		return Settlement{}, false
	}
	return record.settlement, true
}

// Settlements reports every payment entry of one lot in sequence order,
// including entries whose lot record has been compacted.
func (a *AuctionHouseLedger) Settlements(lotID string) []Settlement {
	a.mu.Lock()
	defer a.mu.Unlock()
	entries := a.settlementsByLot[lotID]
	if len(entries) == 0 {
		return nil
	}
	return append([]Settlement(nil), entries...)
}

// Balance reports the net settled amount of one player: sellers are credited
// and buyers are debited.
func (a *AuctionHouseLedger) Balance(playerID string) int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.balances[playerID]
}

// Reclaim advances the cycle and closes lots whose close cycle is at or
// before it. One pass inspects at most ReclaimBudget lots and resumes from
// where the previous pass stopped. A reclaimed lot with an active bid
// settles, one without is voided.
func (a *AuctionHouseLedger) Reclaim(cycle uint64) (ReclaimReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if cycle < a.cycle {
		return ReclaimReport{}, a.rejectLocked(ErrCycleBackwards)
	}
	a.cycle = cycle

	budget := a.cfg.ReclaimBudget
	if budget < 0 {
		budget = 0
	}
	report := ReclaimReport{Cycle: cycle, BudgetLeft: budget, Generation: a.generation}

	current := a.cursor
	if current == nil {
		current = a.openHead
	}
	for report.Examined < budget && current != nil {
		next := current.openNext
		report.Examined++

		if current.lot.CloseCycle > cycle || current.lot.State != LotOpen {
			report.Retained++
		} else if current.highest != nil && current.highest.bid.State == BidActive {
			a.settleOpenLotLocked(current, cycle)
			report.Reclaimed++
			report.Settled++
			a.stats.Reclaimed++
		} else {
			a.voidOpenLotLocked(current)
			report.Reclaimed++
			report.Voided++
			a.stats.Reclaimed++
		}

		a.cursor = next
		if next != nil {
			a.cursorSeq = next.lot.Sequence
		} else {
			a.cursor = a.openHead
			if a.cursor != nil {
				a.cursorSeq = a.cursor.lot.Sequence
			} else {
				a.cursorSeq = 0
			}
		}
		current = next
	}

	report.Retained = report.Examined - report.Reclaimed
	report.BudgetLeft = budget - report.Examined
	report.Generation = a.generation
	return report, nil
}

// Compact drops terminal lot records and the bid records they own. Settlement
// entries, balances, open lots and their bids must be preserved.
func (a *AuctionHouseLedger) Compact() (CompactionReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	report := CompactionReport{
		LotsBefore:  len(a.lots),
		EntriesKept: len(a.settlementOrder),
		Generation:  a.generation,
	}

	for lotID, lot := range a.lots {
		if lot.lot.State == LotOpen {
			continue
		}
		report.LotsDropped++
		report.BidsDropped += len(lot.order)
		for _, bidState := range lot.order {
			delete(a.bids, bidState.bid.BidID)
		}
		delete(a.lots, lotID)
	}

	report.LotsAfter = len(a.lots)
	report.EntriesKept = len(a.settlementOrder)
	report.Generation = a.generation
	return report, nil
}

// Pending reports how many open lots one seller holds.
func (a *AuctionHouseLedger) Pending(sellerID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pendingBySeller[sellerID]
}

// Stats reports the counters of the ledger.
func (a *AuctionHouseLedger) Stats() AuctionStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stats.Generation = a.generation
	return a.stats
}

// Snapshot exports the ledger as opaque bytes.
func (a *AuctionHouseLedger) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	snapshot := auctionSnapshot{
		Version:     snapshotVersion,
		Config:      a.cfg,
		Cycle:       a.cycle,
		Generation:  a.generation,
		LotSeq:      a.lotSeq,
		BidSeq:      a.bidSeq,
		EntrySeq:    a.entrySeq,
		Cursor:      a.cursorSeq,
		Lots:        make([]Lot, 0, len(a.lots)),
		Bids:        make(map[string][]Bid, len(a.lots)),
		Settlements: append([]Settlement(nil), a.settlementOrder...),
		Balances:    make(map[string]int64, len(a.balances)),
		Stats:       a.stats,
	}
	snapshot.Stats.Generation = a.generation

	orderedLots := make([]*lotState, 0, len(a.lots))
	for _, lot := range a.lots {
		orderedLots = append(orderedLots, lot)
	}
	sort.Slice(orderedLots, func(i, j int) bool {
		return orderedLots[i].lot.Sequence < orderedLots[j].lot.Sequence
	})
	for _, lot := range orderedLots {
		snapshot.Lots = append(snapshot.Lots, lot.lot)
		bids := make([]Bid, 0, len(lot.order))
		for _, bidState := range lot.order {
			bids = append(bids, bidState.bid)
		}
		snapshot.Bids[lot.lot.LotID] = bids
	}
	for player, balance := range a.balances {
		snapshot.Balances[player] = balance
	}
	return marshalAuctionSnapshot(snapshot)
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries its own bounds.
func (a *AuctionHouseLedger) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(data) == 0 {
		a.stats.Rejected++
		return ErrBadSnapshot
	}
	var snapshot auctionSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		a.stats.Rejected++
		return errors.Join(ErrBadSnapshot, err)
	}
	if err := validateAuctionSnapshot(snapshot); err != nil {
		a.stats.Rejected++
		return err
	}
	sort.Slice(snapshot.Lots, func(i, j int) bool {
		return snapshot.Lots[i].Sequence < snapshot.Lots[j].Sequence
	})

	lots := make(map[string]*lotState, len(snapshot.Lots))
	bids := make(map[string]*bidState, len(snapshot.Bids))
	pendingBySeller := make(map[string]int)
	var openHead, openTail *lotState
	openCount := 0

	for _, lotView := range snapshot.Lots {
		lot := &lotState{lot: lotView}
		if _, exists := lots[lotView.LotID]; exists {
			return ErrBadSnapshot
		}
		bidViews := snapshot.Bids[lotView.LotID]
		lot.order = make([]*bidState, 0, len(bidViews))

		var eligibleTail *bidState
		activeCount := 0
		for _, bidView := range bidViews {
			if bidView.BidID == "" || bidView.LotID != lotView.LotID {
				return ErrBadSnapshot
			}
			if _, exists := bids[bidView.BidID]; exists {
				return ErrBadSnapshot
			}
			bidState := &bidState{bid: bidView, lot: lot}
			bids[bidView.BidID] = bidState
			lot.order = append(lot.order, bidState)

			if bidView.State != BidWithdrawn {
				bidState.prevEligible = eligibleTail
				if eligibleTail != nil {
					eligibleTail.nextEligible = bidState
				}
				eligibleTail = bidState
			}
			if bidView.State == BidActive {
				activeCount++
				lot.highest = bidState
			}
		}

		if lotView.State == LotOpen {
			if activeCount > 1 {
				return ErrBadSnapshot
			}
			lot.openPrev = openTail
			if openTail != nil {
				openTail.openNext = lot
			} else {
				openHead = lot
			}
			openTail = lot
			openCount++
			pendingBySeller[lotView.SellerID]++
		} else {
			if lot.highest == nil && eligibleTail != nil {
				lot.highest = eligibleTail
			}
		}
		lots[lotView.LotID] = lot
	}

	settlements := make(map[string]*settlementRecord, len(snapshot.Settlements))
	settlementsByLot := make(map[string][]Settlement, len(snapshot.Settlements))
	settlementOrder := make([]Settlement, 0, len(snapshot.Settlements))
	for _, entry := range snapshot.Settlements {
		if entry.EntryID == "" || entry.LotID == "" {
			return ErrBadSnapshot
		}
		if _, exists := settlements[entry.EntryID]; exists {
			return ErrBadSnapshot
		}
		settlements[entry.EntryID] = &settlementRecord{settlement: entry}
		settlementOrder = append(settlementOrder, entry)
		settlementsByLot[entry.LotID] = append(settlementsByLot[entry.LotID], entry)
	}

	balances := make(map[string]int64, len(snapshot.Balances))
	for player, balance := range snapshot.Balances {
		balances[player] = balance
	}

	a.cfg = snapshot.Config
	a.cycle = snapshot.Cycle
	a.generation = snapshot.Generation
	a.lotSeq = snapshot.LotSeq
	a.bidSeq = snapshot.BidSeq
	a.entrySeq = snapshot.EntrySeq
	a.cursorSeq = snapshot.Cursor
	a.cursor = nil
	a.openHead = openHead
	a.openTail = openTail
	a.openCount = openCount
	a.lots = lots
	a.bids = bids
	a.settlements = settlements
	a.settlementsByLot = settlementsByLot
	a.settlementOrder = settlementOrder
	a.balances = balances
	a.pendingBySeller = pendingBySeller
	a.stats = snapshot.Stats
	a.stats.Generation = a.generation

	if snapshot.Cursor != 0 {
		for lot := openHead; lot != nil; lot = lot.openNext {
			if lot.lot.Sequence == snapshot.Cursor {
				a.cursor = lot
				break
			}
		}
	}
	return nil
}

// auctionSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal records directly.
type auctionSnapshot struct {
	Version     int
	Config      AuctionConfig
	Cycle       uint64
	Generation  uint64
	LotSeq      uint64
	BidSeq      uint64
	EntrySeq    uint64
	Cursor      uint64
	Lots        []Lot
	Bids        map[string][]Bid
	Settlements []Settlement
	Balances    map[string]int64
	Stats       AuctionStats
}

// validAuctionConfig reports whether the bounds are usable.
func validAuctionConfig(cfg AuctionConfig) bool {
	return cfg.MaxLots > 0 &&
		cfg.MaxBidsPerLot > 0 &&
		cfg.MinIncrement > 0 &&
		cfg.ReclaimBudget > 0 &&
		cfg.LotTTL > 0
}

// marshalAuctionSnapshot encodes a snapshot.
func marshalAuctionSnapshot(snap auctionSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func blankIdentifier(value string) bool {
	return strings.TrimSpace(value) == ""
}

func (a *AuctionHouseLedger) rejectLocked(err error) error {
	a.stats.Rejected++
	return err
}

func (a *AuctionHouseLedger) appendOpenLocked(lot *lotState) {
	lot.openPrev = a.openTail
	lot.openNext = nil
	if a.openTail != nil {
		a.openTail.openNext = lot
	} else {
		a.openHead = lot
	}
	a.openTail = lot
	a.openCount++
}

func (a *AuctionHouseLedger) unlinkOpenLocked(lot *lotState) {
	previous := lot.openPrev
	next := lot.openNext

	if previous != nil {
		previous.openNext = next
	} else {
		a.openHead = next
	}
	if next != nil {
		next.openPrev = previous
	} else {
		a.openTail = previous
	}

	if a.cursor == lot {
		a.cursor = next
		if next != nil {
			a.cursorSeq = next.lot.Sequence
		} else {
			a.cursorSeq = 0
		}
	}

	lot.openPrev = nil
	lot.openNext = nil
	a.openCount--
}

func (a *AuctionHouseLedger) changePendingLocked(sellerID string, delta int) {
	if sellerID == "" {
		return
	}
	value := a.pendingBySeller[sellerID] + delta
	if value <= 0 {
		delete(a.pendingBySeller, sellerID)
	} else {
		a.pendingBySeller[sellerID] = value
	}
}

func (a *AuctionHouseLedger) settleOpenLotLocked(lot *lotState, cycle uint64) Settlement {
	winner := lot.highest
	winner.bid.State = BidWon

	lot.lot.State = LotSettled
	lot.lot.Highest = winner.bid.Amount
	a.unlinkOpenLocked(lot)
	a.changePendingLocked(lot.lot.SellerID, -1)

	a.entrySeq++
	entryID := "entry-" + strconv.FormatUint(a.entrySeq, 10)
	settlement := Settlement{
		EntryID:  entryID,
		LotID:    lot.lot.LotID,
		SellerID: lot.lot.SellerID,
		BuyerID:  winner.bid.BidderID,
		Amount:   winner.bid.Amount,
		Sequence: a.entrySeq,
		Cycle:    cycle,
	}
	a.settlements[entryID] = &settlementRecord{settlement: settlement}
	a.settlementOrder = append(a.settlementOrder, settlement)
	a.settlementsByLot[lot.lot.LotID] = append(a.settlementsByLot[lot.lot.LotID], settlement)

	a.balances[lot.lot.SellerID] += settlement.Amount
	a.balances[winner.bid.BidderID] -= settlement.Amount

	a.stats.Entries++
	a.stats.Settled++
	a.stats.Bids -= len(lot.order)
	a.stats.Lots = a.openCount
	return settlement
}

func (a *AuctionHouseLedger) voidOpenLotLocked(lot *lotState) {
	lot.lot.State = LotVoided
	if lot.highest != nil {
		lot.highest.bid.State = BidLost
		lot.lot.Highest = lot.highest.bid.Amount
	}
	a.unlinkOpenLocked(lot)
	a.changePendingLocked(lot.lot.SellerID, -1)

	a.stats.Voided++
	a.stats.Bids -= len(lot.order)
	a.stats.Lots = a.openCount
}

func addCycle(base uint64, delta int) (uint64, bool) {
	if delta <= 0 {
		return base, false
	}
	add := uint64(delta)
	if base > ^uint64(0)-add {
		return 0, true
	}
	return base + add, false
}

func addInt64(base int64, increment int64) (int64, bool) {
	if increment < 0 || base < 0 {
		return 0, true
	}
	if base > maxInt64-increment {
		return 0, true
	}
	return base + increment, false
}

func validateAuctionSnapshot(snapshot auctionSnapshot) error {
	if snapshot.Version != snapshotVersion || !validAuctionConfig(snapshot.Config) {
		return ErrBadSnapshot
	}
	if snapshot.Generation == 0 || snapshot.Cursor > snapshot.LotSeq {
		return ErrBadSnapshot
	}

	seenLots := make(map[string]struct{}, len(snapshot.Lots))
	for _, lot := range snapshot.Lots {
		if blankIdentifier(lot.LotID) || blankIdentifier(lot.SellerID) || blankIdentifier(lot.ItemID) || lot.ReservePrice <= 0 {
			return ErrBadSnapshot
		}
		if _, exists := seenLots[lot.LotID]; exists {
			return ErrBadSnapshot
		}
		seenLots[lot.LotID] = struct{}{}
		switch lot.State {
		case LotOpen, LotSettled, LotVoided:
		default:
			return ErrBadSnapshot
		}
	}

	seenBids := make(map[string]struct{})
	for lotID, bids := range snapshot.Bids {
		if _, ok := seenLots[lotID]; !ok {
			return ErrBadSnapshot
		}
		for _, bid := range bids {
			if blankIdentifier(bid.BidID) || bid.LotID != lotID {
				return ErrBadSnapshot
			}
			if _, exists := seenBids[bid.BidID]; exists {
				return ErrBadSnapshot
			}
			seenBids[bid.BidID] = struct{}{}
			switch bid.State {
			case BidActive, BidOutbid, BidWon, BidLost, BidWithdrawn:
			default:
				return ErrBadSnapshot
			}
		}
	}

	seenEntries := make(map[string]struct{})
	for _, entry := range snapshot.Settlements {
		if blankIdentifier(entry.EntryID) || blankIdentifier(entry.LotID) ||
			blankIdentifier(entry.SellerID) || blankIdentifier(entry.BuyerID) || entry.Amount <= 0 {
			return ErrBadSnapshot
		}
		if _, exists := seenEntries[entry.EntryID]; exists {
			return ErrBadSnapshot
		}
		seenEntries[entry.EntryID] = struct{}{}
	}
	return nil
}
