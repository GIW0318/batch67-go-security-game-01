package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-auction-bid-escrow"
)

func testEscrowConfig() impl.Config {
	return impl.Config{
		MaxLots:        4,
		MaxBids:        12,
		MaxBidders:     6,
		MaxSettlements: 4,
		EscrowBudget:   8,
	}
}

func newEscrowLedger(t *testing.T) *impl.AuctionBidEscrow {
	t.Helper()
	return impl.NewAuctionBidEscrow(testEscrowConfig())
}

func depositFunds(t *testing.T, ledger *impl.AuctionBidEscrow, bidderID string, amount int64) impl.BalanceSheet {
	t.Helper()
	sheet, err := ledger.Deposit(bidderID, amount)
	if err != nil {
		t.Fatalf("Deposit(%s, %d): %v", bidderID, amount, err)
	}
	return sheet
}

func openLot(t *testing.T, ledger *impl.AuctionBidEscrow, lotID, sellerID string, reserve, increment int64) impl.LotRecord {
	t.Helper()
	lot, err := ledger.OpenLot(lotID, sellerID, reserve, increment)
	if err != nil {
		t.Fatalf("OpenLot(%s, %s, %d, %d): %v", lotID, sellerID, reserve, increment, err)
	}
	return lot
}

func placeBid(t *testing.T, ledger *impl.AuctionBidEscrow, lotID, bidID, bidderID string, amount int64) impl.BidReceipt {
	t.Helper()
	receipt, err := ledger.Bid(lotID, bidID, bidderID, amount)
	if err != nil {
		t.Fatalf("Bid(%s, %s, %s, %d): %v", lotID, bidID, bidderID, amount, err)
	}
	return receipt
}

func TestNewEscrowLedgerStartsEmpty(t *testing.T) {
	cfg := testEscrowConfig()
	ledger := impl.NewAuctionBidEscrow(cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.Lots(); len(got) != 0 {
		t.Fatalf("Lots() = %+v, want no lots", got)
	}
	if _, ok := ledger.Lot("lot-a"); ok {
		t.Fatal("Lot reported a lot that was never opened")
	}
	if got := ledger.OpenLots(); got != 0 {
		t.Fatalf("OpenLots() = %d, want 0", got)
	}
	if _, ok := ledger.BidRecord("bid-a"); ok {
		t.Fatal("BidRecord reported a bid that was never placed")
	}
	if got := ledger.BidsForLot("lot-a"); len(got) != 0 {
		t.Fatalf("BidsForLot(lot-a) = %+v, want no bids", got)
	}
	if got := ledger.BidsForBidder("alice"); len(got) != 0 {
		t.Fatalf("BidsForBidder(alice) = %+v, want no bids", got)
	}
	if _, ok := ledger.Escrow("bid-a"); ok {
		t.Fatal("Escrow reported escrow that was never frozen")
	}
	if _, ok := ledger.Balance("alice"); ok {
		t.Fatal("Balance reported an account that was never funded")
	}
	if got := ledger.Frozen("alice"); got != 0 {
		t.Fatalf("Frozen(alice) = %d, want 0", got)
	}
	if got := ledger.Deposited("alice"); got != 0 {
		t.Fatalf("Deposited(alice) = %d, want 0", got)
	}
	if got := ledger.FrozenTotal(); got != 0 {
		t.Fatalf("FrozenTotal() = %d, want 0", got)
	}
	if _, ok := ledger.SettlementFor("lot-a"); ok {
		t.Fatal("SettlementFor reported a settlement that was never made")
	}
	stats := ledger.Stats()
	if stats.Lots != 0 || stats.Bids != 0 || stats.Bidders != 0 || stats.Settlements != 0 || stats.Frozen != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	sheet := depositFunds(t, ledger, "alice", 1000)
	if sheet.BidderID != "alice" || sheet.Deposited != 1000 || sheet.Frozen != 0 || sheet.Available != 1000 {
		t.Fatalf("Deposit = %+v, want 1000 available", sheet)
	}
	lot := openLot(t, ledger, "lot-a", "alice", 100, 10)
	if lot.LotID != "lot-a" || lot.SellerID != "alice" || lot.Reserve != 100 || lot.Increment != 10 {
		t.Fatalf("OpenLot = %+v, want a 100/10 lot", lot)
	}
	if lot.Status != impl.LotOpen || lot.TopBidID != "" || lot.TopAmount != 0 || lot.Bids != 0 || lot.Cycle != 0 {
		t.Fatalf("OpenLot = %+v, want an open lot with no bids", lot)
	}
	if stats := ledger.Stats(); stats.Bidders != 1 || stats.Lots != 1 || stats.OpenLots != 1 {
		t.Fatalf("Stats() = %+v, want one bidder and one open lot", stats)
	}
}

func TestConfigureBoundsLotAndBidderGrowth(t *testing.T) {
	cfg := testEscrowConfig()
	cfg.MaxLots = 2
	cfg.MaxBidders = 2
	ledger := impl.NewAuctionBidEscrow(cfg)
	narrow := cfg
	narrow.MaxLots = 1
	narrow.MaxBidders = 1
	if err := ledger.Configure(narrow); err != nil {
		t.Fatalf("Configure(narrow): %v", err)
	}
	if got := ledger.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	depositFunds(t, ledger, "alice", 500)
	if _, err := ledger.Deposit("bob", 500); !errors.Is(err, impl.ErrBidderLimit) {
		t.Fatalf("Deposit beyond the narrowed bidder bound = %v, want ErrBidderLimit", err)
	}
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	if _, err := ledger.OpenLot("lot-b", "alice", 100, 10); !errors.Is(err, impl.ErrLotLimit) {
		t.Fatalf("OpenLot beyond the narrowed lot bound = %v, want ErrLotLimit", err)
	}
	if err := ledger.Configure(cfg); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	depositFunds(t, ledger, "bob", 500)
	openLot(t, ledger, "lot-b", "alice", 100, 10)
	if _, err := ledger.OpenLot("lot-c", "alice", 100, 10); !errors.Is(err, impl.ErrLotLimit) {
		t.Fatalf("OpenLot beyond the widened lot bound = %v, want ErrLotLimit", err)
	}
	if _, err := ledger.Deposit("carol", 500); !errors.Is(err, impl.ErrBidderLimit) {
		t.Fatalf("Deposit beyond the widened bidder bound = %v, want ErrBidderLimit", err)
	}
	if err := ledger.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with empty bounds = %v, want ErrInvalidArgument", err)
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after a rejected Configure = %+v, want %+v", got, cfg)
	}
	if err := ledger.Configure(narrow); err != nil {
		t.Fatalf("Configure(narrow again): %v", err)
	}
	if _, ok := ledger.Lot("lot-b"); !ok {
		t.Fatal("narrowing the bounds dropped an existing lot")
	}
	if _, ok := ledger.Balance("bob"); !ok {
		t.Fatal("narrowing the bounds dropped an existing account")
	}
	stats := ledger.Stats()
	if stats.Bidders != 2 || stats.Lots != 2 {
		t.Fatalf("Stats() = %+v, want two bidders and two lots", stats)
	}
}

func TestDepositAndOpenLotRejectInvalidTerms(t *testing.T) {
	ledger := newEscrowLedger(t)
	first := depositFunds(t, ledger, "alice", 1000)
	if first.Deposited != 1000 || first.Frozen != 0 || first.Available != 1000 {
		t.Fatalf("first Deposit = %+v, want 1000 available", first)
	}
	second := depositFunds(t, ledger, "alice", 500)
	if second.Deposited != 1500 || second.Frozen != 0 || second.Available != 1500 {
		t.Fatalf("second Deposit = %+v, want 1500 available", second)
	}
	if _, err := ledger.Deposit("", 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Deposit with an empty bidder = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Deposit("alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Deposit of zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Deposit("alice", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Deposit of a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, ok := ledger.Balance("bob"); ok {
		t.Fatal("Balance reported an account that was never funded")
	}
	if got := ledger.Frozen("bob"); got != 0 {
		t.Fatalf("Frozen(bob) = %d, want 0", got)
	}
	if got := ledger.Deposited("bob"); got != 0 {
		t.Fatalf("Deposited(bob) = %d, want 0", got)
	}
	sheet, ok := ledger.Balance("alice")
	if !ok || sheet.Deposited != 1500 || sheet.Available != 1500 {
		t.Fatalf("Balance(alice) = %+v/%v, want 1500 available", sheet, ok)
	}
	if _, err := ledger.OpenLot("", "alice", 100, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenLot with an empty lot = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.OpenLot("lot-x", "", 100, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenLot with an empty seller = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.OpenLot("lot-x", "alice", -1, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenLot with a negative reserve = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.OpenLot("lot-x", "alice", 100, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenLot with a zero increment = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.OpenLot("lot-x", "bob", 100, 10); !errors.Is(err, impl.ErrBidderUndefined) {
		t.Fatalf("OpenLot for a seller without an account = %v, want ErrBidderUndefined", err)
	}
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	if _, err := ledger.OpenLot("lot-a", "alice", 200, 20); !errors.Is(err, impl.ErrLotExists) {
		t.Fatalf("duplicate OpenLot = %v, want ErrLotExists", err)
	}
	lot, ok := ledger.Lot("lot-a")
	if !ok || lot.Reserve != 100 || lot.Increment != 10 || lot.Status != impl.LotOpen {
		t.Fatalf("Lot(lot-a) = %+v/%v, want the 100/10 open lot", lot, ok)
	}
	stats := ledger.Stats()
	if stats.Bidders != 1 || stats.Lots != 1 || stats.OpenLots != 1 || stats.Rejected != 9 {
		t.Fatalf("Stats() = %+v, want one bidder, one lot and nine rejections", stats)
	}
}

func TestBidFreezesFundsAndBecomesTop(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	receipt := placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	if receipt.BidID != "bid-1" || receipt.LotID != "lot-a" || receipt.BidderID != "bob" {
		t.Fatalf("Bid = %+v, want bid-1 on lot-a by bob", receipt)
	}
	if receipt.Amount != 100 || receipt.Status != impl.BidActive || receipt.Sequence != 1 || receipt.Cycle != 0 {
		t.Fatalf("Bid = %+v, want an active 100 bid at sequence 1", receipt)
	}
	sheet, ok := ledger.Balance("bob")
	if !ok || sheet.Deposited != 1000 || sheet.Frozen != 100 || sheet.Available != 900 {
		t.Fatalf("Balance(bob) = %+v/%v, want 100 frozen and 900 available", sheet, ok)
	}
	if got := ledger.Frozen("bob"); got != 100 {
		t.Fatalf("Frozen(bob) = %d, want 100", got)
	}
	if got := ledger.Deposited("bob"); got != 1000 {
		t.Fatalf("Deposited(bob) = %d, want 1000", got)
	}
	if got := ledger.FrozenTotal(); got != 100 {
		t.Fatalf("FrozenTotal() = %d, want 100", got)
	}
	escrow, ok := ledger.Escrow("bid-1")
	if !ok || escrow.Amount != 100 || escrow.Status != impl.EscrowFrozen || escrow.BidderID != "bob" {
		t.Fatalf("Escrow(bid-1) = %+v/%v, want a 100 frozen escrow", escrow, ok)
	}
	lot, ok := ledger.Lot("lot-a")
	if !ok || lot.TopBidID != "bid-1" || lot.TopAmount != 100 || lot.Bids != 1 {
		t.Fatalf("Lot(lot-a) = %+v/%v, want bid-1 on top at 100", lot, ok)
	}
	stored, ok := ledger.BidRecord("bid-1")
	if !ok || stored.Amount != 100 || stored.Status != impl.BidActive {
		t.Fatalf("BidRecord(bid-1) = %+v/%v, want the active bid", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Bids != 1 || stats.ActiveBids != 1 || stats.Frozen != 100 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one active bid freezing 100", stats)
	}
}

func TestOutbidReleasesPreviousEscrow(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	depositFunds(t, ledger, "carol", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	second := placeBid(t, ledger, "lot-a", "bid-2", "carol", 110)
	if second.Sequence != 2 || second.Amount != 110 {
		t.Fatalf("second Bid = %+v, want 110 at sequence 2", second)
	}
	bobSheet, ok := ledger.Balance("bob")
	if !ok || bobSheet.Frozen != 0 || bobSheet.Available != 1000 {
		t.Fatalf("Balance(bob) = %+v/%v, want the escrow released", bobSheet, ok)
	}
	carolSheet, ok := ledger.Balance("carol")
	if !ok || carolSheet.Frozen != 110 || carolSheet.Available != 890 {
		t.Fatalf("Balance(carol) = %+v/%v, want 110 frozen", carolSheet, ok)
	}
	firstRecord, ok := ledger.BidRecord("bid-1")
	if !ok || firstRecord.Status != impl.BidOutbid {
		t.Fatalf("BidRecord(bid-1) = %+v/%v, want the outbid state", firstRecord, ok)
	}
	firstEscrow, ok := ledger.Escrow("bid-1")
	if !ok || firstEscrow.Status != impl.EscrowReleased {
		t.Fatalf("Escrow(bid-1) = %+v/%v, want the released state", firstEscrow, ok)
	}
	lot, ok := ledger.Lot("lot-a")
	if !ok || lot.TopBidID != "bid-2" || lot.TopAmount != 110 || lot.Bids != 2 {
		t.Fatalf("Lot(lot-a) = %+v/%v, want bid-2 on top at 110", lot, ok)
	}
	bids := ledger.BidsForLot("lot-a")
	if len(bids) != 2 || bids[0].BidID != "bid-1" || bids[1].BidID != "bid-2" {
		t.Fatalf("BidsForLot(lot-a) = %+v, want bid-1 then bid-2", bids)
	}
	stats := ledger.Stats()
	if stats.Bids != 2 || stats.ActiveBids != 1 || stats.Frozen != 110 {
		t.Fatalf("Stats() = %+v, want two bids with 110 frozen", stats)
	}
}

func TestBidRejectsLowAmountInsufficientAndLeader(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 150)
	depositFunds(t, ledger, "carol", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	if _, err := ledger.Bid("", "bid-x", "bob", 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bid with an empty lot = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Bid("lot-a", "", "bob", 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bid with an empty bid = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Bid("lot-a", "bid-x", "", 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bid with an empty bidder = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Bid("lot-z", "bid-x", "bob", 100); !errors.Is(err, impl.ErrLotUndefined) {
		t.Fatalf("Bid on an unknown lot = %v, want ErrLotUndefined", err)
	}
	if _, err := ledger.Bid("lot-a", "bid-x", "dave", 100); !errors.Is(err, impl.ErrBidderUndefined) {
		t.Fatalf("Bid by an unknown bidder = %v, want ErrBidderUndefined", err)
	}
	if _, err := ledger.Bid("lot-a", "bid-x", "bob", 99); !errors.Is(err, impl.ErrLowBid) {
		t.Fatalf("Bid below the reserve = %v, want ErrLowBid", err)
	}
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	if _, err := ledger.Bid("lot-a", "bid-2", "carol", 105); !errors.Is(err, impl.ErrLowBid) {
		t.Fatalf("Bid below the increment = %v, want ErrLowBid", err)
	}
	if _, err := ledger.Bid("lot-a", "bid-3", "bob", 200); !errors.Is(err, impl.ErrAlreadyLeading) {
		t.Fatalf("Bid by the leading bidder = %v, want ErrAlreadyLeading", err)
	}
	placeBid(t, ledger, "lot-a", "bid-4", "carol", 110)
	if _, err := ledger.Bid("lot-a", "bid-5", "dave", 120); !errors.Is(err, impl.ErrBidderUndefined) {
		t.Fatalf("Bid by an unknown bidder = %v, want ErrBidderUndefined", err)
	}
	placeBid(t, ledger, "lot-a", "bid-6", "bob", 120)
	if _, err := ledger.Bid("lot-a", "bid-1", "carol", 130); !errors.Is(err, impl.ErrBidExists) {
		t.Fatalf("Bid with a reused identifier = %v, want ErrBidExists", err)
	}
	sheet, ok := ledger.Balance("bob")
	if !ok || sheet.Frozen != 120 || sheet.Available != 30 {
		t.Fatalf("Balance(bob) = %+v/%v, want 120 frozen and 30 available", sheet, ok)
	}
	lot, ok := ledger.Lot("lot-a")
	if !ok || lot.TopBidID != "bid-6" || lot.TopAmount != 120 || lot.Bids != 3 {
		t.Fatalf("Lot(lot-a) = %+v/%v, want bid-6 on top at 120", lot, ok)
	}
	stats := ledger.Stats()
	if stats.Bids != 3 || stats.ActiveBids != 1 || stats.Rejected != 10 {
		t.Fatalf("Stats() = %+v, want three bids and ten rejections", stats)
	}
}

func TestWithdrawReleasesOnlyActiveTop(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	depositFunds(t, ledger, "carol", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	placeBid(t, ledger, "lot-a", "bid-2", "carol", 110)
	if _, err := ledger.Withdraw("bid-1"); !errors.Is(err, impl.ErrBidState) {
		t.Fatalf("Withdraw of an outbid bid = %v, want ErrBidState", err)
	}
	withdrawn, err := ledger.Withdraw("bid-2")
	if err != nil {
		t.Fatalf("Withdraw: %v", err)
	}
	if withdrawn.Status != impl.BidWithdrawn || withdrawn.BidID != "bid-2" {
		t.Fatalf("Withdraw = %+v, want the withdrawn bid-2", withdrawn)
	}
	carolSheet, ok := ledger.Balance("carol")
	if !ok || carolSheet.Frozen != 0 || carolSheet.Available != 1000 {
		t.Fatalf("Balance(carol) = %+v/%v, want the escrow released", carolSheet, ok)
	}
	lot, ok := ledger.Lot("lot-a")
	if !ok || lot.TopBidID != "" || lot.TopAmount != 0 || lot.Bids != 2 {
		t.Fatalf("Lot(lot-a) = %+v/%v, want no highest bid", lot, ok)
	}
	escrow, ok := ledger.Escrow("bid-2")
	if !ok || escrow.Status != impl.EscrowReleased {
		t.Fatalf("Escrow(bid-2) = %+v/%v, want the released state", escrow, ok)
	}
	if _, err := ledger.Withdraw("bid-2"); !errors.Is(err, impl.ErrBidState) {
		t.Fatalf("repeated Withdraw = %v, want ErrBidState", err)
	}
	if _, err := ledger.Withdraw("bid-z"); !errors.Is(err, impl.ErrBidUndefined) {
		t.Fatalf("Withdraw of an unknown bid = %v, want ErrBidUndefined", err)
	}
	placeBid(t, ledger, "lot-a", "bid-3", "carol", 200)
	carolBids := ledger.BidsForBidder("carol")
	if len(carolBids) != 2 || carolBids[0].BidID != "bid-2" || carolBids[1].BidID != "bid-3" {
		t.Fatalf("BidsForBidder(carol) = %+v, want bid-2 then bid-3", carolBids)
	}
	stats := ledger.Stats()
	if stats.Bids != 3 || stats.ActiveBids != 1 || stats.Frozen != 200 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one active bid freezing 200", stats)
	}
}

func TestSettlePaysSellerAndReleasesWinnerEscrow(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	depositFunds(t, ledger, "carol", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	placeBid(t, ledger, "lot-a", "bid-2", "carol", 150)
	settlement, err := ledger.Settle("lot-a")
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if settlement.LotID != "lot-a" || settlement.BidID != "bid-2" || settlement.WinnerID != "carol" || settlement.SellerID != "alice" {
		t.Fatalf("Settle = %+v, want carol paying alice", settlement)
	}
	if settlement.Amount != 150 || settlement.Sequence != 1 || settlement.Cycle != 0 {
		t.Fatalf("Settle = %+v, want 150 at settlement sequence 1", settlement)
	}
	carolSheet, ok := ledger.Balance("carol")
	if !ok || carolSheet.Deposited != 850 || carolSheet.Frozen != 0 || carolSheet.Available != 850 {
		t.Fatalf("Balance(carol) = %+v/%v, want 150 paid and nothing frozen", carolSheet, ok)
	}
	aliceSheet, ok := ledger.Balance("alice")
	if !ok || aliceSheet.Deposited != 1150 || aliceSheet.Frozen != 0 {
		t.Fatalf("Balance(alice) = %+v/%v, want the 150 credited", aliceSheet, ok)
	}
	bobSheet, ok := ledger.Balance("bob")
	if !ok || bobSheet.Deposited != 1000 || bobSheet.Frozen != 0 {
		t.Fatalf("Balance(bob) = %+v/%v, want Bob untouched", bobSheet, ok)
	}
	lot, ok := ledger.Lot("lot-a")
	if !ok || lot.Status != impl.LotSettled {
		t.Fatalf("Lot(lot-a) = %+v/%v, want the settled state", lot, ok)
	}
	won, ok := ledger.BidRecord("bid-2")
	if !ok || won.Status != impl.BidWon {
		t.Fatalf("BidRecord(bid-2) = %+v/%v, want the won state", won, ok)
	}
	escrow, ok := ledger.Escrow("bid-2")
	if !ok || escrow.Status != impl.EscrowCaptured {
		t.Fatalf("Escrow(bid-2) = %+v/%v, want the captured state", escrow, ok)
	}
	stored, ok := ledger.SettlementFor("lot-a")
	if !ok || stored.Amount != 150 || stored.Sequence != 1 {
		t.Fatalf("SettlementFor(lot-a) = %+v/%v, want the 150 settlement", stored, ok)
	}
	if _, err := ledger.Settle("lot-a"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("repeated Settle = %v, want ErrAlreadySettled", err)
	}
	if _, err := ledger.Bid("lot-a", "bid-3", "bob", 200); !errors.Is(err, impl.ErrLotNotOpen) {
		t.Fatalf("Bid on a settled lot = %v, want ErrLotNotOpen", err)
	}
	if err := ledger.CancelLot("lot-a"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("CancelLot on a settled lot = %v, want ErrAlreadySettled", err)
	}
	stats := ledger.Stats()
	if stats.Settlements != 1 || stats.OpenLots != 0 || stats.Frozen != 0 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one settlement and nothing frozen", stats)
	}
}

func TestCancelLotRefundsTopBid(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	if err := ledger.CancelLot("lot-a"); err != nil {
		t.Fatalf("CancelLot: %v", err)
	}
	lot, ok := ledger.Lot("lot-a")
	if !ok || lot.Status != impl.LotCancelled {
		t.Fatalf("Lot(lot-a) = %+v/%v, want the cancelled state", lot, ok)
	}
	sheet, ok := ledger.Balance("bob")
	if !ok || sheet.Frozen != 0 || sheet.Available != 1000 {
		t.Fatalf("Balance(bob) = %+v/%v, want the escrow refunded", sheet, ok)
	}
	released, ok := ledger.BidRecord("bid-1")
	if !ok || released.Status != impl.BidReleased {
		t.Fatalf("BidRecord(bid-1) = %+v/%v, want the released state", released, ok)
	}
	escrow, ok := ledger.Escrow("bid-1")
	if !ok || escrow.Status != impl.EscrowReleased {
		t.Fatalf("Escrow(bid-1) = %+v/%v, want the released state", escrow, ok)
	}
	if err := ledger.CancelLot("lot-a"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("repeated CancelLot = %v, want ErrAlreadySettled", err)
	}
	if _, err := ledger.Settle("lot-a"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("Settle on a cancelled lot = %v, want ErrAlreadySettled", err)
	}
	if _, err := ledger.Bid("lot-a", "bid-2", "bob", 200); !errors.Is(err, impl.ErrLotNotOpen) {
		t.Fatalf("Bid on a cancelled lot = %v, want ErrLotNotOpen", err)
	}
	if err := ledger.CancelLot("lot-z"); !errors.Is(err, impl.ErrLotUndefined) {
		t.Fatalf("CancelLot for an unknown lot = %v, want ErrLotUndefined", err)
	}
	stats := ledger.Stats()
	if stats.Settlements != 0 || stats.OpenLots != 0 || stats.Frozen != 0 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want no settlement and four rejections", stats)
	}
}

func TestLotBidAndSettlementLimits(t *testing.T) {
	cfg := testEscrowConfig()
	cfg.MaxLots = 2
	cfg.MaxBids = 3
	cfg.MaxBidders = 3
	cfg.MaxSettlements = 1
	ledger := impl.NewAuctionBidEscrow(cfg)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	depositFunds(t, ledger, "carol", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	openLot(t, ledger, "lot-b", "alice", 100, 10)
	if _, err := ledger.OpenLot("lot-c", "alice", 100, 10); !errors.Is(err, impl.ErrLotLimit) {
		t.Fatalf("OpenLot beyond the lot limit = %v, want ErrLotLimit", err)
	}
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	placeBid(t, ledger, "lot-a", "bid-2", "carol", 110)
	placeBid(t, ledger, "lot-b", "bid-3", "bob", 100)
	if _, err := ledger.Bid("lot-a", "bid-4", "carol", 120); !errors.Is(err, impl.ErrBidLimit) {
		t.Fatalf("Bid beyond the bid limit = %v, want ErrBidLimit", err)
	}
	if _, err := ledger.Settle("lot-a"); err != nil {
		t.Fatalf("Settle(lot-a): %v", err)
	}
	if _, err := ledger.Settle("lot-b"); !errors.Is(err, impl.ErrSettlementLimit) {
		t.Fatalf("Settle beyond the settlement limit = %v, want ErrSettlementLimit", err)
	}
	lotB, ok := ledger.Lot("lot-b")
	if !ok || lotB.Status != impl.LotOpen || lotB.TopBidID != "bid-3" {
		t.Fatalf("Lot(lot-b) = %+v/%v, want the still-open lot with bid-3", lotB, ok)
	}
	if got := ledger.FrozenTotal(); got != 100 {
		t.Fatalf("FrozenTotal() = %d, want the 100 frozen on lot-b", got)
	}
	stats := ledger.Stats()
	if stats.Lots != 2 || stats.Bids != 3 || stats.Settlements != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two lots, three bids, one settlement and three rejections", stats)
	}
}

func TestReconcileCancelsStaleLotsWithinBudget(t *testing.T) {
	cfg := testEscrowConfig()
	cfg.MaxLots = 64
	cfg.MaxBids = 128
	cfg.MaxBidders = 100
	cfg.MaxSettlements = 8
	cfg.EscrowBudget = 16
	ledger := impl.NewAuctionBidEscrow(cfg)
	depositFunds(t, ledger, "owner", 100000)
	depositFunds(t, ledger, "bidder", 100000)
	for i := 0; i < 40; i++ {
		lotID := fmt.Sprintf("lot-%02d", i)
		openLot(t, ledger, lotID, "owner", 100, 10)
		placeBid(t, ledger, lotID, fmt.Sprintf("bid-%02d", i), "bidder", 100)
	}
	if got := ledger.AdvanceCycle(); got != 1 {
		t.Fatalf("AdvanceCycle() = %d, want 1", got)
	}
	openLot(t, ledger, "lot-fresh", "owner", 100, 10)
	empty, err := ledger.Reconcile(0)
	if err != nil {
		t.Fatalf("Reconcile(0): %v", err)
	}
	if empty.Examined != 0 || empty.Cancelled != 0 || empty.Retained != 40 || empty.BudgetLeft != 16 || empty.Generation != 1 {
		t.Fatalf("Reconcile(0) = %+v, want 40 stale lots and nothing cancelled", empty)
	}
	total := 0
	rounds := 0
	for total < 40 && rounds < 6 {
		report, err := ledger.Reconcile(1)
		if err != nil {
			t.Fatalf("Reconcile round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.EscrowBudget {
			t.Fatalf("Reconcile round %d examined %d lots, want at most %d", rounds, report.Examined, cfg.EscrowBudget)
		}
		if report.Cancelled != report.Examined {
			t.Fatalf("Reconcile round %d = %+v, want every inspected lot cancelled", rounds, report)
		}
		if report.Released != int64(100*report.Cancelled) {
			t.Fatalf("Reconcile round %d released %d, want %d", rounds, report.Released, 100*report.Cancelled)
		}
		if report.BudgetLeft != cfg.EscrowBudget-report.Examined {
			t.Fatalf("Reconcile round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.EscrowBudget-report.Examined)
		}
		total += report.Cancelled
		rounds++
	}
	if total != 40 {
		t.Fatalf("cancelled %d stale lots over %d passes, want all 40", total, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 lots were cancelled in %d pass(es), want at least 3 bounded passes", rounds)
	}
	if got := ledger.FrozenTotal(); got != 0 {
		t.Fatalf("FrozenTotal() = %d, want every stale escrow released", got)
	}
	if got := ledger.OpenLots(); got != 1 {
		t.Fatalf("OpenLots() = %d, want only the fresh lot", got)
	}
	fresh, ok := ledger.Lot("lot-fresh")
	if !ok || fresh.Status != impl.LotOpen {
		t.Fatalf("Lot(lot-fresh) = %+v/%v, want the fresh lot still open", fresh, ok)
	}
	if _, err := ledger.Bid("lot-00", "bid-late", "bidder", 100); !errors.Is(err, impl.ErrLotNotOpen) {
		t.Fatalf("Bid on a cancelled lot = %v, want ErrLotNotOpen", err)
	}
	before := ledger.Generation()
	report, err := ledger.Reconcile(1)
	if err != nil {
		t.Fatalf("empty Reconcile: %v", err)
	}
	if report.Examined != 0 || report.Cancelled != 0 || report.Retained != 0 || report.Generation != before {
		t.Fatalf("empty Reconcile = %+v, want no change at generation %d", report, before)
	}
	stats := ledger.Stats()
	if stats.Lots != 41 || stats.OpenLots != 1 || stats.Frozen != 0 || stats.Bids != 40 {
		t.Fatalf("Stats() = %+v, want 41 lots with only the fresh one open", stats)
	}
}

func TestCompactRemovesClosedLots(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	depositFunds(t, ledger, "carol", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	if _, err := ledger.Settle("lot-a"); err != nil {
		t.Fatalf("Settle: %v", err)
	}
	openLot(t, ledger, "lot-b", "alice", 100, 10)
	placeBid(t, ledger, "lot-b", "bid-2", "carol", 100)
	if err := ledger.CancelLot("lot-b"); err != nil {
		t.Fatalf("CancelLot: %v", err)
	}
	openLot(t, ledger, "lot-c", "alice", 100, 10)
	placeBid(t, ledger, "lot-c", "bid-3", "bob", 100)
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.LotsBefore != 3 || report.LotsAfter != 1 || report.BidsDropped != 2 || report.Generation != 2 {
		t.Fatalf("Compact = %+v, want the settled and cancelled lots removed", report)
	}
	if _, ok := ledger.Lot("lot-a"); ok {
		t.Fatal("Lot(lot-a) survived compaction")
	}
	if _, ok := ledger.Lot("lot-b"); ok {
		t.Fatal("Lot(lot-b) survived compaction")
	}
	lotC, ok := ledger.Lot("lot-c")
	if !ok || lotC.Status != impl.LotOpen || lotC.TopBidID != "bid-3" {
		t.Fatalf("Lot(lot-c) = %+v/%v, want the open lot preserved", lotC, ok)
	}
	if _, ok := ledger.SettlementFor("lot-a"); !ok {
		t.Fatal("compaction dropped a settlement record")
	}
	aliceSheet, ok := ledger.Balance("alice")
	if !ok || aliceSheet.Deposited != 1100 {
		t.Fatalf("Balance(alice) = %+v/%v, want the sale proceeds kept", aliceSheet, ok)
	}
	bobSheet, ok := ledger.Balance("bob")
	if !ok || bobSheet.Deposited != 900 || bobSheet.Frozen != 100 {
		t.Fatalf("Balance(bob) = %+v/%v, want 900 deposited and 100 frozen", bobSheet, ok)
	}
	if got := ledger.FrozenTotal(); got != 100 {
		t.Fatalf("FrozenTotal() = %d, want the open escrow kept", got)
	}
	again, err := ledger.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if again.LotsBefore != 1 || again.LotsAfter != 1 || again.BidsDropped != 0 || again.Generation != 2 {
		t.Fatalf("second Compact = %+v, want no change at generation 2", again)
	}
	if _, err := ledger.Settle("lot-c"); err != nil {
		t.Fatalf("Settle(lot-c): %v", err)
	}
	third, err := ledger.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.LotsBefore != 1 || third.LotsAfter != 0 || third.BidsDropped != 1 || third.Generation != 3 {
		t.Fatalf("third Compact = %+v, want the settled lot removed at generation 3", third)
	}
	stats := ledger.Stats()
	if stats.Lots != 0 || stats.Bids != 0 || stats.Settlements != 2 || stats.Frozen != 0 {
		t.Fatalf("Stats() = %+v, want two settlements and no live lots", stats)
	}
	if _, ok := ledger.SettlementFor("lot-b"); ok {
		t.Fatal("SettlementFor reported a settlement for a cancelled lot")
	}
}

func TestSnapshotRoundTripKeepsBalances(t *testing.T) {
	cfg := testEscrowConfig()
	ledger := impl.NewAuctionBidEscrow(cfg)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	depositFunds(t, ledger, "carol", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	placeBid(t, ledger, "lot-a", "bid-2", "carol", 150)
	openLot(t, ledger, "lot-b", "alice", 200, 20)
	placeBid(t, ledger, "lot-b", "bid-3", "bob", 200)
	if _, err := ledger.Settle("lot-a"); err != nil {
		t.Fatalf("Settle(lot-a): %v", err)
	}
	ledger.AdvanceCycle()
	openLot(t, ledger, "lot-c", "alice", 50, 5)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAuctionBidEscrow(impl.Config{
		MaxLots:        8,
		MaxBids:        32,
		MaxBidders:     32,
		MaxSettlements: 8,
		EscrowBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Cycle(); got != 1 {
		t.Fatalf("Cycle() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Lots(); len(got) != 3 {
		t.Fatalf("Lots() after restore = %+v, want three lots", got)
	}
	if got := fresh.OpenLots(); got != 2 {
		t.Fatalf("OpenLots() after restore = %d, want two open lots", got)
	}
	if got := fresh.FrozenTotal(); got != 200 {
		t.Fatalf("FrozenTotal() after restore = %d, want the 200 escrow", got)
	}
	carolSheet, ok := fresh.Balance("carol")
	if !ok || carolSheet.Deposited != 850 || carolSheet.Frozen != 0 {
		t.Fatalf("Balance(carol) after restore = %+v/%v, want 850 with nothing frozen", carolSheet, ok)
	}
	aliceSheet, ok := fresh.Balance("alice")
	if !ok || aliceSheet.Deposited != 1150 {
		t.Fatalf("Balance(alice) after restore = %+v/%v, want the 150 proceeds", aliceSheet, ok)
	}
	bobSheet, ok := fresh.Balance("bob")
	if !ok || bobSheet.Deposited != 1000 || bobSheet.Frozen != 200 || bobSheet.Available != 800 {
		t.Fatalf("Balance(bob) after restore = %+v/%v, want 200 frozen", bobSheet, ok)
	}
	settlement, ok := fresh.SettlementFor("lot-a")
	if !ok || settlement.Amount != 150 || settlement.Sequence != 1 {
		t.Fatalf("SettlementFor(lot-a) after restore = %+v/%v, want the 150 settlement", settlement, ok)
	}
	placeBid(t, fresh, "lot-b", "bid-4", "carol", 220)
	if got := fresh.FrozenTotal(); got != 220 {
		t.Fatalf("FrozenTotal() after the new bid = %d, want 220", got)
	}
	if _, err := fresh.Settle("lot-b"); err != nil {
		t.Fatalf("Settle(lot-b): %v", err)
	}
	placeBid(t, fresh, "lot-c", "bid-5", "bob", 50)
	stats := fresh.Stats()
	if stats.Settlements != 2 || stats.Bids != 5 || stats.OpenLots != 1 || stats.Frozen != 50 {
		t.Fatalf("Stats() after restore = %+v, want two settlements and 50 frozen", stats)
	}
	bobSheet, ok = fresh.Balance("bob")
	if !ok || bobSheet.Frozen != 50 || bobSheet.Available != 950 {
		t.Fatalf("Balance(bob) after the new bid = %+v/%v, want 50 frozen", bobSheet, ok)
	}
	carolSheet, ok = fresh.Balance("carol")
	if !ok || carolSheet.Deposited != 630 {
		t.Fatalf("Balance(carol) after the second settlement = %+v/%v, want 630", carolSheet, ok)
	}
}

func TestSnapshotRejectsMalformedPayload(t *testing.T) {
	ledger := newEscrowLedger(t)
	depositFunds(t, ledger, "alice", 1000)
	depositFunds(t, ledger, "bob", 1000)
	openLot(t, ledger, "lot-a", "alice", 100, 10)
	placeBid(t, ledger, "lot-a", "bid-1", "bob", 100)
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		balance, ok := ledger.Balance("bob")
		if !ok || balance.Frozen != 100 || balance.Available != 900 {
			t.Fatalf("Balance(bob) after rejected payload %d = %+v/%v, want 100 frozen", i, balance, ok)
		}
		escrow, ok := ledger.Escrow("bid-1")
		if !ok || escrow.Status != impl.EscrowFrozen {
			t.Fatalf("Escrow(bid-1) after rejected payload %d = %+v/%v, want the live escrow", i, escrow, ok)
		}
		if got := ledger.FrozenTotal(); got != 100 {
			t.Fatalf("FrozenTotal() after rejected payload %d = %d, want 100", i, got)
		}
	}
	openLot(t, ledger, "lot-b", "alice", 100, 10)
	placeBid(t, ledger, "lot-b", "bid-2", "bob", 100)
	if got := ledger.FrozenTotal(); got != 200 {
		t.Fatalf("FrozenTotal() after the new bid = %d, want 200", got)
	}
	if _, err := ledger.Settle("lot-a"); err != nil {
		t.Fatalf("Settle after rejected payloads: %v", err)
	}
	balance, ok := ledger.Balance("bob")
	if !ok || balance.Deposited != 900 || balance.Frozen != 100 {
		t.Fatalf("Balance(bob) after the settlement = %+v/%v, want 900 deposited", balance, ok)
	}
}

func TestParallelBiddersEscrowSeparateLots(t *testing.T) {
	cfg := testEscrowConfig()
	cfg.MaxLots = 8
	cfg.MaxBids = 16
	cfg.MaxBidders = 16
	cfg.MaxSettlements = 8
	ledger := impl.NewAuctionBidEscrow(cfg)
	const workers = 6
	depositFunds(t, ledger, "seller", 1000)
	receipts := make([]impl.BidReceipt, workers)
	for i := 0; i < workers; i++ {
		depositFunds(t, ledger, fmt.Sprintf("bidder-%02d", i), 1000)
		openLot(t, ledger, fmt.Sprintf("lot-%02d", i), "seller", 100, 10)
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			lotID := fmt.Sprintf("lot-%02d", index)
			bidID := fmt.Sprintf("bid-%02d", index)
			bidderID := fmt.Sprintf("bidder-%02d", index)
			receipt, err := ledger.Bid(lotID, bidID, bidderID, 100)
			if err != nil {
				failures <- fmt.Errorf("Bid(%s): %w", bidID, err)
				return
			}
			receipts[index] = receipt
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel bid: %v", err)
	}
	sequences := make(map[uint64]bool, workers)
	for i := 0; i < workers; i++ {
		bidderID := fmt.Sprintf("bidder-%02d", i)
		if receipts[i].BidderID != bidderID || receipts[i].Amount != 100 {
			t.Fatalf("receipt %d = %+v, want a 100 bid by %s", i, receipts[i], bidderID)
		}
		if sequences[receipts[i].Sequence] {
			t.Fatalf("bid sequence %d was handed out twice", receipts[i].Sequence)
		}
		sequences[receipts[i].Sequence] = true
		sheet, ok := ledger.Balance(bidderID)
		if !ok || sheet.Frozen != 100 || sheet.Available != 900 {
			t.Fatalf("Balance(%s) = %+v/%v, want 100 frozen", bidderID, sheet, ok)
		}
	}
	if got := ledger.FrozenTotal(); got != 600 {
		t.Fatalf("FrozenTotal() = %d, want 600", got)
	}
	stats := ledger.Stats()
	if stats.Bids != workers || stats.ActiveBids != workers || stats.OpenLots != workers || stats.Frozen != 600 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent escrows worth 600", stats)
	}
}
