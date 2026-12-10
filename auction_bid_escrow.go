package task

import (
	"bytes"
	"container/heap"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"io"
	"math"
	"sort"
	"sync"
)

// Errors reported by the bid escrow ledger.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrBidderUndefined   = errors.New("bidder account is not defined")
	ErrBidderLimit       = errors.New("bidder capacity reached")
	ErrLotUndefined      = errors.New("lot is not defined")
	ErrLotExists         = errors.New("lot already exists")
	ErrLotLimit          = errors.New("lot capacity reached")
	ErrLotNotOpen        = errors.New("lot is not open")
	ErrAlreadySettled    = errors.New("lot has already been closed")
	ErrBidUndefined      = errors.New("bid is not defined")
	ErrBidExists         = errors.New("bid already exists")
	ErrBidLimit          = errors.New("bid capacity reached")
	ErrBidState          = errors.New("bid is not in a usable state")
	ErrAlreadyLeading    = errors.New("bidder is already the highest bid")
	ErrLowBid            = errors.New("bid amount is below the required minimum")
	ErrInsufficientFunds = errors.New("available funds are below the bid amount")
	ErrNoBids            = errors.New("lot has no bids")
	ErrSettlementLimit   = errors.New("settlement capacity reached")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Lot states kept by the ledger.
const (
	LotOpen      = "open"
	LotSettled   = "settled"
	LotCancelled = "cancelled"
)

// Bid states kept by the ledger.
const (
	BidActive    = "active"
	BidOutbid    = "outbid"
	BidWithdrawn = "withdrawn"
	BidReleased  = "released"
	BidWon       = "won"
)

// Escrow states kept by the ledger.
const (
	EscrowFrozen   = "frozen"
	EscrowReleased = "released"
	EscrowCaptured = "captured"
)

const (
	snapshotMagic       = "AUCTBID1"
	snapshotChecksumLen = sha256.Size
	snapshotVersion     = 1
	maxReconcileWork    = 32
)

// Config bounds one bid escrow ledger.
type Config struct {
	MaxLots        int // lots that may be opened
	MaxBids        int // live bid records
	MaxBidders     int // bidder accounts
	MaxSettlements int // settlement records
	EscrowBudget   int // lots one stale-lot pass may inspect
}

// LotRecord is the visible state of one auction lot.
type LotRecord struct {
	LotID     string
	SellerID  string
	Reserve   int64
	Increment int64
	Status    string
	TopBidID  string
	TopAmount int64
	Bids      int
	Cycle     uint64
}

// BidRecord is the visible state of one bid.
type BidRecord struct {
	BidID    string
	LotID    string
	BidderID string
	Amount   int64
	Status   string
	Cycle    uint64
	Sequence uint64
}

// BidReceipt is the outcome of one accepted bid.
type BidReceipt struct {
	BidID    string
	LotID    string
	BidderID string
	Amount   int64
	Status   string
	Cycle    uint64
	Sequence uint64
}

// BalanceSheet is the visible funds state of one bidder account.
type BalanceSheet struct {
	BidderID  string
	Deposited int64 // funds held by the ledger
	Frozen    int64 // funds locked by active bids
	Available int64 // funds a new bid may use
}

// EscrowRecord is the visible state of one bid escrow.
type EscrowRecord struct {
	BidID    string
	BidderID string
	Amount   int64
	Status   string
	Cycle    uint64
}

// Settlement is the outcome of one accepted settlement.
type Settlement struct {
	LotID    string
	BidID    string
	WinnerID string
	SellerID string
	Amount   int64
	Cycle    uint64
	Sequence uint64
}

// EscrowStats counts the activity of one ledger.
type EscrowStats struct {
	Lots        int
	OpenLots    int
	Bids        int
	ActiveBids  int
	Bidders     int
	Settlements int
	Frozen      int64
	Rejected    int64
	Generation  uint64
}

// ReconcileReport is the outcome of one bounded stale-lot pass.
type ReconcileReport struct {
	Cycle      uint64
	Examined   int   // stale open lots inspected by this pass
	Cancelled  int   // inspected lots cancelled by this pass
	Released   int64 // frozen funds released by the cancellations
	Retained   int   // stale open lots still open after the pass
	BudgetLeft int
	Generation uint64
}

// CompactionReport is the outcome of one compaction pass.
type CompactionReport struct {
	LotsBefore  int
	LotsAfter   int
	BidsDropped int
	Generation  uint64
}

// bidderBook is the internal account of one bidder: funds, frozen amount and
// the bids the bidder currently holds.
type bidderBook struct {
	deposited int64
	frozen    int64
	bids      []string
}

// lotEntry is one lot together with its bid order and creation sequence.
type lotEntry struct {
	record    LotRecord
	sequence  uint64
	bids      []string
	heapIndex int
	inHeap    bool
}

// bidEntry is one bid together with its escrow record.
type bidEntry struct {
	record BidRecord
	escrow EscrowRecord
}

// settlementEntry is the immutable record of one settled lot.
type settlementEntry struct {
	record Settlement
}

// openLotHeap orders open lots by creation sequence, so reconciliation always
// starts with the oldest lot without scanning the whole ledger.
type openLotHeap []*lotEntry

func (h openLotHeap) Len() int { return len(h) }

func (h openLotHeap) Less(i, j int) bool { return h[i].sequence < h[j].sequence }

func (h openLotHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}

func (h *openLotHeap) Push(value any) {
	lot := value.(*lotEntry)
	lot.heapIndex = len(*h)
	lot.inHeap = true
	*h = append(*h, lot)
}

func (h *openLotHeap) Pop() any {
	old := *h
	n := len(old)
	lot := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	lot.heapIndex = -1
	lot.inHeap = false
	return lot
}

// AuctionBidEscrow arbitrates bidder funds, auction lots, bids that freeze an
// escrow, the frozen-fund ledger and the settlement receipts that release or
// capture escrow.
type AuctionBidEscrow struct {
	cfg Config

	mu            sync.Mutex
	generation    uint64
	cycle         uint64
	sequence      uint64
	lotSequence   uint64
	settlements   uint64
	lots          map[string]*lotEntry
	bids          map[string]*bidEntry
	bidders       map[string]*bidderBook
	settled       map[string]*settlementEntry
	openLotOrder  openLotHeap
	staleOpenLots int
	stats         EscrowStats
}

// NewAuctionBidEscrow builds a usable, empty ledger with the given bounds. The
// ledger starts at generation 1, cycle 0, bid sequence 0 and settlement
// sequence 0.
func NewAuctionBidEscrow(cfg Config) *AuctionBidEscrow {
	return &AuctionBidEscrow{
		cfg:        cfg,
		generation: 1,
		lots:       make(map[string]*lotEntry),
		bids:       make(map[string]*bidEntry),
		bidders:    make(map[string]*bidderBook),
		settled:    make(map[string]*settlementEntry),
		stats:      EscrowStats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxLots > 0 &&
		cfg.MaxBids > 0 &&
		cfg.MaxBidders > 0 &&
		cfg.MaxSettlements > 0 &&
		cfg.EscrowBudget > 0
}

func (e *AuctionBidEscrow) reject(err error) error {
	e.stats.Rejected++
	return err
}

func (e *AuctionBidEscrow) bumpGeneration() {
	e.generation++
	e.stats.Generation = e.generation
}

func (e *AuctionBidEscrow) removeOpenLot(lot *lotEntry) {
	if lot.inHeap {
		heap.Remove(&e.openLotOrder, lot.heapIndex)
	}
}

func (e *AuctionBidEscrow) releaseBid(bid *bidEntry, status string) int64 {
	released := int64(0)
	if bid.escrow.Status == EscrowFrozen {
		if account := e.bidders[bid.record.BidderID]; account != nil {
			amount := bid.escrow.Amount
			if amount > account.frozen {
				amount = account.frozen
			}
			account.frozen -= amount
			e.stats.Frozen -= amount
			released = amount
		}
		bid.escrow.Status = EscrowReleased
	}
	if bid.record.Status == BidActive {
		e.stats.ActiveBids--
	}
	bid.record.Status = status
	return released
}

// Config returns the bounds the ledger was built with.
func (e *AuctionBidEscrow) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// Configure replaces the bounds without touching lots, bids, escrow, balances
// or settlements. A bound that is not positive is rejected and leaves the
// configuration unchanged. Existing state above a narrowed bound is retained;
// only new growth is blocked.
func (e *AuctionBidEscrow) Configure(cfg Config) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !validConfig(cfg) {
		return e.reject(ErrInvalidArgument)
	}
	e.cfg = cfg
	return nil
}

// Generation reports the current index generation.
func (e *AuctionBidEscrow) Generation() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.generation
}

// Cycle reports the current auction cycle.
func (e *AuctionBidEscrow) Cycle() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cycle
}

// AdvanceCycle moves the ledger to the next auction cycle and returns it.
func (e *AuctionBidEscrow) AdvanceCycle() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cycle++
	e.staleOpenLots = e.stats.OpenLots
	return e.cycle
}

// Stats returns the counters of the ledger.
func (e *AuctionBidEscrow) Stats() EscrowStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	stats := e.stats
	stats.Generation = e.generation
	return stats
}

// Deposit credits one bidder account and creates the account when needed. The
// identifier must not be empty, the amount must be positive and the bidder
// capacity must not be exceeded by a new account.
func (e *AuctionBidEscrow) Deposit(bidderID string, amount int64) (BalanceSheet, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if bidderID == "" || amount <= 0 {
		return BalanceSheet{}, e.reject(ErrInvalidArgument)
	}
	account := e.bidders[bidderID]
	if account == nil && len(e.bidders) >= e.cfg.MaxBidders {
		return BalanceSheet{}, e.reject(ErrBidderLimit)
	}
	current := int64(0)
	if account != nil {
		current = account.deposited
	}
	if amount > math.MaxInt64-current {
		return BalanceSheet{}, e.reject(ErrInvalidArgument)
	}
	if account == nil {
		account = &bidderBook{}
		e.bidders[bidderID] = account
		e.stats.Bidders++
	}
	account.deposited += amount
	return BalanceSheet{
		BidderID:  bidderID,
		Deposited: account.deposited,
		Frozen:    account.frozen,
		Available: account.deposited - account.frozen,
	}, nil
}

// Balance reports the funds state of one bidder account.
func (e *AuctionBidEscrow) Balance(bidderID string) (BalanceSheet, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	account, ok := e.bidders[bidderID]
	if !ok {
		return BalanceSheet{}, false
	}
	return BalanceSheet{
		BidderID:  bidderID,
		Deposited: account.deposited,
		Frozen:    account.frozen,
		Available: account.deposited - account.frozen,
	}, true
}

// Frozen reports how much one bidder has locked in active escrow.
func (e *AuctionBidEscrow) Frozen(bidderID string) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if account, ok := e.bidders[bidderID]; ok {
		return account.frozen
	}
	return 0
}

// Deposited reports how much one bidder holds in the ledger.
func (e *AuctionBidEscrow) Deposited(bidderID string) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if account, ok := e.bidders[bidderID]; ok {
		return account.deposited
	}
	return 0
}

// FrozenTotal reports how much all bidders have locked in active escrow.
func (e *AuctionBidEscrow) FrozenTotal() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats.Frozen
}

// OpenLot opens one auction lot. The lot and seller identifiers must not be
// empty, the seller must already hold an account, the reserve must not be
// negative, the increment must be positive, the lot must not already exist and
// the lot capacity must not be exceeded. An accepted lot captures the current
// cycle.
func (e *AuctionBidEscrow) OpenLot(lotID, sellerID string, reserve, increment int64) (LotRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if lotID == "" || sellerID == "" || reserve < 0 || increment <= 0 {
		return LotRecord{}, e.reject(ErrInvalidArgument)
	}
	if _, ok := e.bidders[sellerID]; !ok {
		return LotRecord{}, e.reject(ErrBidderUndefined)
	}
	if _, ok := e.lots[lotID]; ok {
		return LotRecord{}, e.reject(ErrLotExists)
	}
	if _, ok := e.settled[lotID]; ok {
		return LotRecord{}, e.reject(ErrLotExists)
	}
	if len(e.lots) >= e.cfg.MaxLots {
		return LotRecord{}, e.reject(ErrLotLimit)
	}

	e.lotSequence++
	lot := &lotEntry{
		record: LotRecord{
			LotID:     lotID,
			SellerID:  sellerID,
			Reserve:   reserve,
			Increment: increment,
			Status:    LotOpen,
			Cycle:     e.cycle,
		},
		sequence:  e.lotSequence,
		heapIndex: -1,
	}
	e.lots[lotID] = lot
	heap.Push(&e.openLotOrder, lot)
	e.stats.Lots++
	e.stats.OpenLots++
	return lot.record, nil
}

// Lot reports one lot record.
func (e *AuctionBidEscrow) Lot(lotID string) (LotRecord, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	lot, ok := e.lots[lotID]
	if !ok {
		return LotRecord{}, false
	}
	return lot.record, true
}

// Lots reports every lot record in ascending identifier order.
func (e *AuctionBidEscrow) Lots() []LotRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	records := make([]LotRecord, 0, len(e.lots))
	for _, lot := range e.lots {
		records = append(records, lot.record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].LotID < records[j].LotID })
	return records
}

// OpenLots reports how many lots are still open.
func (e *AuctionBidEscrow) OpenLots() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats.OpenLots
}

// Bid places one bid on one open lot and freezes the bid amount in escrow. The
// identifiers must not be empty, the lot must be open, the bid identifier must
// be unique, the bidder must hold an account, the amount must meet the reserve
// and the minimum increment, the bidder must not already be the highest bidder
// and the available funds must cover the amount. An accepted bid releases the
// escrow of the previous highest bid, becomes the highest bid, advances the bid
// sequence and captures the current cycle.
func (e *AuctionBidEscrow) Bid(lotID, bidID, bidderID string, amount int64) (BidReceipt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if lotID == "" || bidID == "" || bidderID == "" {
		return BidReceipt{}, e.reject(ErrInvalidArgument)
	}
	lot, ok := e.lots[lotID]
	if !ok {
		return BidReceipt{}, e.reject(ErrLotUndefined)
	}
	if lot.record.Status != LotOpen {
		return BidReceipt{}, e.reject(ErrLotNotOpen)
	}
	if _, ok := e.bids[bidID]; ok {
		return BidReceipt{}, e.reject(ErrBidExists)
	}
	account, ok := e.bidders[bidderID]
	if !ok {
		return BidReceipt{}, e.reject(ErrBidderUndefined)
	}
	if e.stats.Bids >= e.cfg.MaxBids {
		return BidReceipt{}, e.reject(ErrBidLimit)
	}
	if amount <= 0 {
		return BidReceipt{}, e.reject(ErrLowBid)
	}

	required := lot.record.Reserve
	if required <= 0 {
		required = 1
	}
	var previous *bidEntry
	if lot.record.TopBidID != "" {
		previous = e.bids[lot.record.TopBidID]
		if previous != nil {
			if previous.record.BidderID == bidderID {
				return BidReceipt{}, e.reject(ErrAlreadyLeading)
			}
			if previous.record.Amount > math.MaxInt64-lot.record.Increment {
				return BidReceipt{}, e.reject(ErrLowBid)
			}
			min := previous.record.Amount + lot.record.Increment
			if min > required {
				required = min
			}
		}
	}
	if amount < required {
		return BidReceipt{}, e.reject(ErrLowBid)
	}
	if account.deposited-account.frozen < amount {
		return BidReceipt{}, e.reject(ErrInsufficientFunds)
	}
	if e.stats.Frozen > math.MaxInt64-amount {
		return BidReceipt{}, e.reject(ErrInvalidArgument)
	}

	if previous != nil {
		e.releaseBid(previous, BidOutbid)
	}
	e.sequence++
	bid := &bidEntry{
		record: BidRecord{
			BidID:    bidID,
			LotID:    lotID,
			BidderID: bidderID,
			Amount:   amount,
			Status:   BidActive,
			Cycle:    e.cycle,
			Sequence: e.sequence,
		},
		escrow: EscrowRecord{
			BidID:    bidID,
			BidderID: bidderID,
			Amount:   amount,
			Status:   EscrowFrozen,
			Cycle:    e.cycle,
		},
	}
	e.bids[bidID] = bid
	account.frozen += amount
	e.stats.Frozen += amount
	lot.bids = append(lot.bids, bidID)
	lot.record.Bids++
	lot.record.TopBidID = bidID
	lot.record.TopAmount = amount
	account.bids = append(account.bids, bidID)
	e.stats.Bids++
	e.stats.ActiveBids++

	return BidReceipt{
		BidID:    bidID,
		LotID:    lotID,
		BidderID: bidderID,
		Amount:   amount,
		Status:   BidActive,
		Cycle:    e.cycle,
		Sequence: e.sequence,
	}, nil
}

// BidRecord reports one bid record.
func (e *AuctionBidEscrow) BidRecord(bidID string) (BidRecord, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	bid, ok := e.bids[bidID]
	if !ok {
		return BidRecord{}, false
	}
	return bid.record, true
}

// BidsForLot reports the bids of one lot in bid sequence order.
func (e *AuctionBidEscrow) BidsForLot(lotID string) []BidRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	lot, ok := e.lots[lotID]
	if !ok {
		return []BidRecord{}
	}
	records := make([]BidRecord, 0, len(lot.bids))
	for _, bidID := range lot.bids {
		if bid, ok := e.bids[bidID]; ok {
			records = append(records, bid.record)
		}
	}
	return records
}

// BidsForBidder reports the bids of one bidder in bid sequence order.
func (e *AuctionBidEscrow) BidsForBidder(bidderID string) []BidRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	account, ok := e.bidders[bidderID]
	if !ok {
		return []BidRecord{}
	}
	records := make([]BidRecord, 0, len(account.bids))
	for _, bidID := range account.bids {
		if bid, ok := e.bids[bidID]; ok {
			records = append(records, bid.record)
		}
	}
	return records
}

// Escrow reports the escrow record of one bid.
func (e *AuctionBidEscrow) Escrow(bidID string) (EscrowRecord, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	bid, ok := e.bids[bidID]
	if !ok {
		return EscrowRecord{}, false
	}
	return bid.escrow, true
}

// Withdraw withdraws one highest bid from its open lot and releases its escrow.
// Only an active highest bid can be withdrawn. The lot keeps no highest bid
// until a new one is placed.
func (e *AuctionBidEscrow) Withdraw(bidID string) (BidRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	bid, ok := e.bids[bidID]
	if !ok {
		return BidRecord{}, e.reject(ErrBidUndefined)
	}
	lot, ok := e.lots[bid.record.LotID]
	if !ok || lot.record.Status != LotOpen || lot.record.TopBidID != bidID ||
		bid.record.Status != BidActive || bid.escrow.Status != EscrowFrozen {
		return BidRecord{}, e.reject(ErrBidState)
	}
	e.releaseBid(bid, BidWithdrawn)
	lot.record.TopBidID = ""
	lot.record.TopAmount = 0
	return bid.record, nil
}

// Settle settles one open lot with at least one bid. The highest escrow is
// captured, the winning bidder pays the amount, the seller is credited and one
// immutable settlement record is written. A lot can be settled exactly once.
func (e *AuctionBidEscrow) Settle(lotID string) (Settlement, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	lot, ok := e.lots[lotID]
	if !ok {
		return Settlement{}, e.reject(ErrLotUndefined)
	}
	if lot.record.Status != LotOpen {
		return Settlement{}, e.reject(ErrAlreadySettled)
	}
	if lot.record.TopBidID == "" || lot.record.Bids == 0 {
		return Settlement{}, e.reject(ErrNoBids)
	}
	winnerBid, ok := e.bids[lot.record.TopBidID]
	if !ok || winnerBid.record.Status != BidActive || winnerBid.escrow.Status != EscrowFrozen {
		return Settlement{}, e.reject(ErrBidState)
	}
	if e.settlements >= uint64(e.cfg.MaxSettlements) {
		return Settlement{}, e.reject(ErrSettlementLimit)
	}
	winner := e.bidders[winnerBid.record.BidderID]
	seller := e.bidders[lot.record.SellerID]
	if winner == nil {
		return Settlement{}, e.reject(ErrBidderUndefined)
	}
	if seller == nil {
		return Settlement{}, e.reject(ErrBidderUndefined)
	}
	amount := winnerBid.escrow.Amount
	if winner.deposited < amount || winner.frozen < amount || e.stats.Frozen < amount {
		return Settlement{}, e.reject(ErrInsufficientFunds)
	}
	if seller != winner && seller.deposited > math.MaxInt64-amount {
		return Settlement{}, e.reject(ErrInvalidArgument)
	}

	winner.deposited -= amount
	winner.frozen -= amount
	e.stats.Frozen -= amount
	seller.deposited += amount
	winnerBid.record.Status = BidWon
	winnerBid.escrow.Status = EscrowCaptured
	e.stats.ActiveBids--
	lot.record.Status = LotSettled
	e.stats.OpenLots--
	if lot.record.Cycle < e.cycle && e.staleOpenLots > 0 {
		e.staleOpenLots--
	}
	e.removeOpenLot(lot)

	e.settlements++
	settlement := Settlement{
		LotID:    lotID,
		BidID:    winnerBid.record.BidID,
		WinnerID: winnerBid.record.BidderID,
		SellerID: lot.record.SellerID,
		Amount:   amount,
		Cycle:    e.cycle,
		Sequence: e.settlements,
	}
	e.settled[lotID] = &settlementEntry{record: settlement}
	e.stats.Settlements = int(e.settlements)
	return settlement, nil
}

// SettlementFor reports the settlement record of one lot.
func (e *AuctionBidEscrow) SettlementFor(lotID string) (Settlement, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	settlement, ok := e.settled[lotID]
	if !ok {
		return Settlement{}, false
	}
	return settlement.record, true
}

// CancelLot cancels one open lot and releases the escrow of its highest bid.
// An already settled or cancelled lot is rejected.
func (e *AuctionBidEscrow) CancelLot(lotID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	lot, ok := e.lots[lotID]
	if !ok {
		return e.reject(ErrLotUndefined)
	}
	if lot.record.Status != LotOpen {
		return e.reject(ErrAlreadySettled)
	}
	if lot.record.TopBidID != "" {
		if bid, ok := e.bids[lot.record.TopBidID]; ok {
			e.releaseBid(bid, BidReleased)
		}
		lot.record.TopBidID = ""
		lot.record.TopAmount = 0
	}
	lot.record.Status = LotCancelled
	e.stats.OpenLots--
	if lot.record.Cycle < e.cycle && e.staleOpenLots > 0 {
		e.staleOpenLots--
	}
	e.removeOpenLot(lot)
	return nil
}

// Reconcile cancels at most EscrowBudget open lots, oldest first, whose cycle is
// older than the given cycle, releasing their escrows. A pass that cancels
// nothing leaves the generation unchanged.
func (e *AuctionBidEscrow) Reconcile(cycle uint64) (ReconcileReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	budget := e.cfg.EscrowBudget
	limit := budget
	if limit > maxReconcileWork {
		limit = maxReconcileWork
	}
	report := ReconcileReport{Cycle: cycle, BudgetLeft: budget, Generation: e.generation}
	for report.Examined < limit && len(e.openLotOrder) > 0 {
		lot := e.openLotOrder[0]
		if lot.record.Cycle >= cycle {
			break
		}
		report.Examined++
		report.Cancelled++
		if lot.record.TopBidID != "" {
			if bid, ok := e.bids[lot.record.TopBidID]; ok {
				report.Released += e.releaseBid(bid, BidReleased)
			}
			lot.record.TopBidID = ""
			lot.record.TopAmount = 0
		}
		lot.record.Status = LotCancelled
		e.stats.OpenLots--
		if lot.record.Cycle < e.cycle && e.staleOpenLots > 0 {
			e.staleOpenLots--
		}
		e.removeOpenLot(lot)
	}
	report.BudgetLeft = budget - report.Examined
	if report.Cancelled > 0 {
		e.bumpGeneration()
	}
	report.Generation = e.generation
	report.Retained = e.staleOpenLots
	return report, nil
}

// Compact removes settled and cancelled lots together with their bids and
// escrow records. Settlements, balances and open lots are preserved. A pass
// that removes anything advances the generation.
func (e *AuctionBidEscrow) Compact() (CompactionReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	report := CompactionReport{LotsBefore: len(e.lots), Generation: e.generation}
	for lotID, lot := range e.lots {
		if lot.record.Status == LotOpen {
			continue
		}
		for _, bidID := range lot.bids {
			if bid, ok := e.bids[bidID]; ok {
				if bid.escrow.Status == EscrowFrozen {
					e.releaseBid(bid, BidReleased)
				}
				delete(e.bids, bidID)
				report.BidsDropped++
			}
		}
		e.removeOpenLot(lot)
		delete(e.lots, lotID)
		e.stats.Lots--
	}
	if report.BidsDropped > 0 {
		e.stats.Bids -= report.BidsDropped
		for _, account := range e.bidders {
			kept := make([]string, 0, len(account.bids))
			for _, bidID := range account.bids {
				if _, ok := e.bids[bidID]; ok {
					kept = append(kept, bidID)
				}
			}
			if len(kept) == 0 {
				account.bids = nil
			} else {
				account.bids = kept
			}
		}
	}
	report.LotsAfter = len(e.lots)
	if report.LotsBefore != report.LotsAfter || report.BidsDropped > 0 {
		e.bumpGeneration()
	}
	report.Generation = e.generation
	return report, nil
}

type snapshotLot struct {
	Record   LotRecord
	Sequence uint64
}

type snapshotBid struct {
	Record BidRecord
	Escrow EscrowRecord
}

type snapshotBidder struct {
	BidderID  string
	Deposited int64
	Frozen    int64
}

type snapshotState struct {
	Version            int
	Config             Config
	Generation         uint64
	Cycle              uint64
	BidSequence        uint64
	LotSequence        uint64
	SettlementSequence uint64
	Rejected           int64
	Lots               []snapshotLot
	Bids               []snapshotBid
	Bidders            []snapshotBidder
	Settlements        []Settlement
}

// Snapshot exports the ledger as opaque bytes.
func (e *AuctionBidEscrow) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	state := snapshotState{
		Version:            snapshotVersion,
		Config:             e.cfg,
		Generation:         e.generation,
		Cycle:              e.cycle,
		BidSequence:        e.sequence,
		LotSequence:        e.lotSequence,
		SettlementSequence: e.settlements,
		Rejected:           e.stats.Rejected,
	}
	lotIDs := make([]string, 0, len(e.lots))
	for lotID := range e.lots {
		lotIDs = append(lotIDs, lotID)
	}
	sort.Strings(lotIDs)
	state.Lots = make([]snapshotLot, 0, len(lotIDs))
	for _, lotID := range lotIDs {
		lot := e.lots[lotID]
		state.Lots = append(state.Lots, snapshotLot{Record: lot.record, Sequence: lot.sequence})
	}

	bidIDs := make([]string, 0, len(e.bids))
	for bidID := range e.bids {
		bidIDs = append(bidIDs, bidID)
	}
	sort.Strings(bidIDs)
	state.Bids = make([]snapshotBid, 0, len(bidIDs))
	for _, bidID := range bidIDs {
		bid := e.bids[bidID]
		state.Bids = append(state.Bids, snapshotBid{Record: bid.record, Escrow: bid.escrow})
	}

	bidderIDs := make([]string, 0, len(e.bidders))
	for bidderID := range e.bidders {
		bidderIDs = append(bidderIDs, bidderID)
	}
	sort.Strings(bidderIDs)
	state.Bidders = make([]snapshotBidder, 0, len(bidderIDs))
	for _, bidderID := range bidderIDs {
		account := e.bidders[bidderID]
		state.Bidders = append(state.Bidders, snapshotBidder{
			BidderID:  bidderID,
			Deposited: account.deposited,
			Frozen:    account.frozen,
		})
	}

	settlementIDs := make([]string, 0, len(e.settled))
	for lotID := range e.settled {
		settlementIDs = append(settlementIDs, lotID)
	}
	sort.Strings(settlementIDs)
	state.Settlements = make([]Settlement, 0, len(settlementIDs))
	for _, lotID := range settlementIDs {
		state.Settlements = append(state.Settlements, e.settled[lotID].record)
	}

	var payload bytes.Buffer
	if err := gob.NewEncoder(&payload).Encode(state); err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(payload.Bytes())
	data := make([]byte, 0, len(snapshotMagic)+snapshotChecksumLen+payload.Len())
	data = append(data, snapshotMagic...)
	data = append(data, sum[:]...)
	data = append(data, payload.Bytes()...)
	return data, nil
}

func restoreState(state snapshotState) (*AuctionBidEscrow, error) {
	if state.Version != snapshotVersion || !validConfig(state.Config) || state.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if state.SettlementSequence != uint64(len(state.Settlements)) {
		return nil, ErrBadSnapshot
	}
	restored := NewAuctionBidEscrow(state.Config)
	restored.generation = state.Generation
	restored.stats.Generation = state.Generation
	restored.cycle = state.Cycle
	restored.sequence = state.BidSequence
	restored.lotSequence = state.LotSequence
	restored.settlements = state.SettlementSequence
	restored.stats.Rejected = state.Rejected
	restored.stats.Settlements = len(state.Settlements)

	for _, item := range state.Lots {
		record := item.Record
		if record.LotID == "" || record.SellerID == "" || record.Reserve < 0 ||
			record.Increment <= 0 || item.Sequence == 0 {
			return nil, ErrBadSnapshot
		}
		if record.Status != LotOpen && record.Status != LotSettled && record.Status != LotCancelled {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.lots[record.LotID]; exists {
			return nil, ErrBadSnapshot
		}
		lot := &lotEntry{record: record, sequence: item.Sequence, heapIndex: -1}
		lot.record.Bids = 0
		lot.record.TopBidID = record.TopBidID
		lot.record.TopAmount = record.TopAmount
		restored.lots[record.LotID] = lot
		if item.Sequence > restored.lotSequence {
			restored.lotSequence = item.Sequence
		}
	}

	bidderSeen := make(map[string]bool, len(state.Bidders))
	for _, item := range state.Bidders {
		if item.BidderID == "" || item.Deposited < 0 || item.Frozen < 0 ||
			item.Frozen > item.Deposited || bidderSeen[item.BidderID] {
			return nil, ErrBadSnapshot
		}
		bidderSeen[item.BidderID] = true
		restored.bidders[item.BidderID] = &bidderBook{
			deposited: item.Deposited,
			frozen:    item.Frozen,
		}
		restored.stats.Bidders++
		restored.stats.Frozen += item.Frozen
	}
	for _, lot := range restored.lots {
		if _, ok := restored.bidders[lot.record.SellerID]; !ok {
			return nil, ErrBadSnapshot
		}
	}

	bidSeen := make(map[string]bool, len(state.Bids))
	for _, item := range state.Bids {
		record := item.Record
		escrow := item.Escrow
		if record.BidID == "" || record.LotID == "" || record.BidderID == "" ||
			record.Amount <= 0 || record.Sequence == 0 || bidSeen[record.BidID] {
			return nil, ErrBadSnapshot
		}
		switch record.Status {
		case BidActive:
			if escrow.Status != EscrowFrozen {
				return nil, ErrBadSnapshot
			}
		case BidOutbid, BidWithdrawn, BidReleased:
			if escrow.Status != EscrowReleased {
				return nil, ErrBadSnapshot
			}
		case BidWon:
			if escrow.Status != EscrowCaptured {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		if escrow.BidID != record.BidID || escrow.BidderID != record.BidderID ||
			escrow.Amount != record.Amount || escrow.Cycle != record.Cycle {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.lots[record.LotID]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.bidders[record.BidderID]; !ok {
			return nil, ErrBadSnapshot
		}
		bidSeen[record.BidID] = true
		restored.bids[record.BidID] = &bidEntry{record: record, escrow: escrow}
		restored.stats.Bids++
		if record.Status == BidActive {
			restored.stats.ActiveBids++
		}
		if record.Sequence > restored.sequence {
			restored.sequence = record.Sequence
		}
	}

	orderedBids := make([]*bidEntry, 0, len(restored.bids))
	sequenceSeen := make(map[uint64]bool, len(restored.bids))
	for _, bid := range restored.bids {
		if sequenceSeen[bid.record.Sequence] {
			return nil, ErrBadSnapshot
		}
		sequenceSeen[bid.record.Sequence] = true
		orderedBids = append(orderedBids, bid)
	}
	sort.Slice(orderedBids, func(i, j int) bool {
		return orderedBids[i].record.Sequence < orderedBids[j].record.Sequence
	})
	for _, bid := range orderedBids {
		lot := restored.lots[bid.record.LotID]
		lot.bids = append(lot.bids, bid.record.BidID)
		lot.record.Bids++
		account := restored.bidders[bid.record.BidderID]
		account.bids = append(account.bids, bid.record.BidID)
	}

	for _, lot := range restored.lots {
		switch lot.record.Status {
		case LotOpen:
			restored.stats.OpenLots++
			if lot.record.Cycle < restored.cycle {
				restored.staleOpenLots++
			}
			heap.Push(&restored.openLotOrder, lot)
		case LotSettled:
			if lot.record.TopBidID == "" {
				return nil, ErrBadSnapshot
			}
		case LotCancelled:
			if lot.record.TopBidID != "" {
				return nil, ErrBadSnapshot
			}
		}
	}

	for _, lot := range restored.lots {
		if lot.record.TopBidID == "" {
			if lot.record.TopAmount != 0 {
				return nil, ErrBadSnapshot
			}
			continue
		}
		bid, ok := restored.bids[lot.record.TopBidID]
		if !ok || bid.record.LotID != lot.record.LotID ||
			bid.record.Amount != lot.record.TopAmount {
			return nil, ErrBadSnapshot
		}
		if lot.record.Status == LotSettled && bid.record.Status != BidWon {
			return nil, ErrBadSnapshot
		}
		if lot.record.Status == LotOpen && (bid.record.Status != BidActive || bid.escrow.Status != EscrowFrozen) {
			return nil, ErrBadSnapshot
		}
	}

	frozenSeen := make(map[string]int64, len(restored.bidders))
	for _, bid := range restored.bids {
		if bid.escrow.Status == EscrowFrozen {
			frozenSeen[bid.record.BidderID] += bid.escrow.Amount
		}
	}
	for bidderID, account := range restored.bidders {
		if frozenSeen[bidderID] != account.frozen {
			return nil, ErrBadSnapshot
		}
	}
	for _, item := range state.Settlements {
		if item.LotID == "" || item.BidID == "" || item.WinnerID == "" ||
			item.SellerID == "" || item.Amount <= 0 || item.Sequence == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.settled[item.LotID]; exists {
			return nil, ErrBadSnapshot
		}
		restored.settled[item.LotID] = &settlementEntry{record: item}
	}
	if len(restored.settled) != restored.stats.Settlements {
		return nil, ErrBadSnapshot
	}
	restored.stats.Lots = len(restored.lots)
	return restored, nil
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current ledger untouched.
func (e *AuctionBidEscrow) Restore(data []byte) error {
	if len(data) < len(snapshotMagic)+snapshotChecksumLen ||
		string(data[:len(snapshotMagic)]) != snapshotMagic {
		e.mu.Lock()
		e.stats.Rejected++
		e.mu.Unlock()
		return ErrBadSnapshot
	}
	sumStart := len(snapshotMagic)
	payloadStart := sumStart + snapshotChecksumLen
	expected := data[sumStart:payloadStart]
	payload := data[payloadStart:]
	actual := sha256.Sum256(payload)
	if !bytes.Equal(expected, actual[:]) {
		e.mu.Lock()
		e.stats.Rejected++
		e.mu.Unlock()
		return ErrBadSnapshot
	}
	var state snapshotState
	decoder := gob.NewDecoder(bytes.NewReader(payload))
	if err := decoder.Decode(&state); err != nil {
		e.mu.Lock()
		e.stats.Rejected++
		e.mu.Unlock()
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		e.mu.Lock()
		e.stats.Rejected++
		e.mu.Unlock()
		return ErrBadSnapshot
	}
	restored, err := restoreState(state)
	if err != nil {
		e.mu.Lock()
		e.stats.Rejected++
		e.mu.Unlock()
		return ErrBadSnapshot
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg = restored.cfg
	e.generation = restored.generation
	e.cycle = restored.cycle
	e.sequence = restored.sequence
	e.lotSequence = restored.lotSequence
	e.settlements = restored.settlements
	e.lots = restored.lots
	e.bids = restored.bids
	e.bidders = restored.bidders
	e.settled = restored.settled
	e.openLotOrder = restored.openLotOrder
	e.staleOpenLots = restored.staleOpenLots
	e.stats = restored.stats
	return nil
}
