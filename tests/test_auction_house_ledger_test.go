package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-auction-house-ledger"
)

func testAuctionConfig() impl.AuctionConfig {
	return impl.AuctionConfig{
		MaxLots:       64,
		MaxBidsPerLot: 8,
		MinIncrement:  5,
		ReclaimBudget: 16,
		LotTTL:        3,
	}
}

func newAuctionLedger(t *testing.T) *impl.AuctionHouseLedger {
	t.Helper()
	return impl.NewAuctionHouseLedger(testAuctionConfig())
}

func openLot(t *testing.T, ledger *impl.AuctionHouseLedger, lotID, sellerID, itemID string, reserve int64, cycle uint64) impl.Lot {
	t.Helper()
	lot, err := ledger.OpenLot(impl.LotRequest{
		LotID:        lotID,
		SellerID:     sellerID,
		ItemID:       itemID,
		ReservePrice: reserve,
		Cycle:        cycle,
	})
	if err != nil {
		t.Fatalf("OpenLot(%s, %s, %d, %d): %v", lotID, sellerID, reserve, cycle, err)
	}
	return lot
}

func placeBid(t *testing.T, ledger *impl.AuctionHouseLedger, bidID, lotID, bidderID string, amount int64, cycle uint64) impl.Bid {
	t.Helper()
	bid, err := ledger.Bid(impl.BidRequest{
		BidID:    bidID,
		LotID:    lotID,
		BidderID: bidderID,
		Amount:   amount,
		Cycle:    cycle,
	})
	if err != nil {
		t.Fatalf("Bid(%s, %s, %s, %d, %d): %v", bidID, lotID, bidderID, amount, cycle, err)
	}
	return bid
}

func settleLot(t *testing.T, ledger *impl.AuctionHouseLedger, lotID string, cycle uint64) impl.Settlement {
	t.Helper()
	settlement, err := ledger.Settle(lotID, cycle)
	if err != nil {
		t.Fatalf("Settle(%s, %d): %v", lotID, cycle, err)
	}
	return settlement
}

func TestNewAuctionHouseReportsEmptyState(t *testing.T) {
	ledger := newAuctionLedger(t)
	if got := ledger.Config(); got != testAuctionConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testAuctionConfig())
	}
	if got := ledger.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 before any advance", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if _, ok := ledger.Lot("lot-1"); ok {
		t.Fatal("Lot reported a lot that was never opened")
	}
	if got := ledger.Lots(); len(got) != 0 {
		t.Fatalf("Lots() = %+v, want no lots", got)
	}
	if _, ok := ledger.HighestBid("lot-1"); ok {
		t.Fatal("HighestBid reported a bid on an unknown lot")
	}
	if _, ok := ledger.BidderBid("lot-1", "alice"); ok {
		t.Fatal("BidderBid reported a bid on an unknown lot")
	}
	if got := ledger.BidCount("lot-1"); got != 0 {
		t.Fatalf("BidCount(lot-1) = %d, want 0", got)
	}
	if _, ok := ledger.Settlement("entry-1"); ok {
		t.Fatal("Settlement reported an entry that was never written")
	}
	if got := ledger.Settlements("lot-1"); len(got) != 0 {
		t.Fatalf("Settlements(lot-1) = %+v, want no entries", got)
	}
	if got := ledger.Balance("alice"); got != 0 {
		t.Fatalf("Balance(alice) = %d, want 0", got)
	}
	if got := ledger.Pending("seller-1"); got != 0 {
		t.Fatalf("Pending(seller-1) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Lots != 0 || stats.Bids != 0 || stats.Entries != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Opened != 0 || stats.BidPlaced != 0 || stats.Outbid != 0 || stats.Withdrawn != 0 {
		t.Fatalf("Stats() = %+v, want zero activity counters", stats)
	}
	if stats.Settled != 0 || stats.Voided != 0 || stats.Reclaimed != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero closing counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	if first.LotID != "lot-1" || first.SellerID != "seller-1" || first.ItemID != "sword" {
		t.Fatalf("first lot = %+v, want lot-1 of seller-1", first)
	}
	if first.State != impl.LotOpen || first.Sequence != 1 || first.Bids != 0 || first.Highest != 0 || first.CloseCycle != 3 {
		t.Fatalf("first lot = %+v, want an open lot closing at cycle 3", first)
	}
}

func TestConfigureShrinksLotHeadroom(t *testing.T) {
	ledger := newAuctionLedger(t)
	tight := testAuctionConfig()
	tight.MaxLots = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	openLot(t, ledger, "lot-2", "seller-1", "shield", 100, 0)
	if _, err := ledger.OpenLot(impl.LotRequest{LotID: "lot-3", SellerID: "seller-1", ItemID: "helm", ReservePrice: 100, Cycle: 0}); !errors.Is(err, impl.ErrLotLimit) {
		t.Fatalf("OpenLot past the configured headroom = %v, want ErrLotLimit", err)
	}
	if stats := ledger.Stats(); stats.Lots != 2 || stats.Opened != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two open lots and one rejection", stats)
	}
	if err := ledger.VoidLot("lot-1"); err != nil {
		t.Fatalf("VoidLot: %v", err)
	}
	third := openLot(t, ledger, "lot-3", "seller-1", "helm", 100, 0)
	if third.LotID != "lot-3" || third.Sequence != 3 {
		t.Fatalf("third lot = %+v, want lot-3 at sequence 3", third)
	}
	if got := ledger.Pending("seller-1"); got != 2 {
		t.Fatalf("Pending(seller-1) = %d, want the freed slot reused", got)
	}
	if stats := ledger.Stats(); stats.Lots != 2 || stats.Voided != 1 {
		t.Fatalf("Stats() = %+v, want two open lots after one void", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	ledger := newAuctionLedger(t)
	base := ledger.Config()
	invalid := []impl.AuctionConfig{
		{MaxLots: 0, MaxBidsPerLot: 8, MinIncrement: 5, ReclaimBudget: 16, LotTTL: 3},
		{MaxLots: 64, MaxBidsPerLot: 0, MinIncrement: 5, ReclaimBudget: 16, LotTTL: 3},
		{MaxLots: 64, MaxBidsPerLot: 8, MinIncrement: 0, ReclaimBudget: 16, LotTTL: 3},
		{MaxLots: 64, MaxBidsPerLot: 8, MinIncrement: 5, ReclaimBudget: 0, LotTTL: 3},
		{MaxLots: 64, MaxBidsPerLot: 8, MinIncrement: 5, ReclaimBudget: 16, LotTTL: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	if err := ledger.AdvanceTo(0); !errors.Is(err, impl.ErrCycleBackwards) {
		t.Fatalf("AdvanceTo(0) = %v, want ErrCycleBackwards", err)
	}
	if got := ledger.Cycle(); got != 1 {
		t.Fatalf("Cycle() after backwards advance = %d, want 1", got)
	}
	if err := ledger.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if got := ledger.Cycle(); got != 2 {
		t.Fatalf("Cycle() = %d, want 2", got)
	}
}

func TestBidOutbidsPreviousBidder(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	first := placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	if first.BidID != "bid-1" || first.State != impl.BidActive || first.Sequence != 1 || first.Amount != 100 {
		t.Fatalf("first bid = %+v, want an active bid-1 at sequence 1", first)
	}
	if stored, ok := ledger.HighestBid("lot-1"); !ok || stored.BidID != "bid-1" {
		t.Fatalf("HighestBid(lot-1) = %+v/%v, want bid-1", stored, ok)
	}
	if stored, ok := ledger.BidderBid("lot-1", "alice"); !ok || stored.BidID != "bid-1" {
		t.Fatalf("BidderBid(alice) = %+v/%v, want bid-1", stored, ok)
	}
	if got := ledger.BidCount("lot-1"); got != 1 {
		t.Fatalf("BidCount(lot-1) = %d, want 1", got)
	}
	lot, ok := ledger.Lot("lot-1")
	if !ok || lot.Bids != 1 || lot.Highest != 100 {
		t.Fatalf("Lot(lot-1) = %+v/%v, want one bid at 100", lot, ok)
	}
	second := placeBid(t, ledger, "bid-2", "lot-1", "bob", 120, 0)
	if second.State != impl.BidActive || second.Sequence != 2 || second.Amount != 120 {
		t.Fatalf("second bid = %+v, want an active bid-2 at 120", second)
	}
	outbid, ok := ledger.BidRecord("bid-1")
	if !ok || outbid.State != impl.BidOutbid {
		t.Fatalf("BidRecord(bid-1) = %+v/%v, want the outbid record", outbid, ok)
	}
	if _, ok := ledger.BidderBid("lot-1", "alice"); ok {
		t.Fatal("BidderBid(alice) still reports the outbid bidder")
	}
	if stored, ok := ledger.HighestBid("lot-1"); !ok || stored.BidID != "bid-2" {
		t.Fatalf("HighestBid(lot-1) = %+v/%v, want bid-2", stored, ok)
	}
	if got := ledger.BidCount("lot-1"); got != 2 {
		t.Fatalf("BidCount(lot-1) = %d, want 2 retained records", got)
	}
	stats := ledger.Stats()
	if stats.Lots != 1 || stats.Bids != 2 || stats.Opened != 1 || stats.BidPlaced != 2 || stats.Outbid != 1 {
		t.Fatalf("Stats() = %+v, want one lot, two bids and one outbid", stats)
	}
}

func TestBidEnforcesReserveAndIncrement(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-0", LotID: "lot-1", BidderID: "alice", Amount: 99, Cycle: 0}); !errors.Is(err, impl.ErrBidTooLow) {
		t.Fatalf("bid below the reserve = %v, want ErrBidTooLow", err)
	}
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-2", LotID: "lot-1", BidderID: "alice", Amount: 105, Cycle: 0}); !errors.Is(err, impl.ErrBidderHoldsBid) {
		t.Fatalf("bid while holding the active bid = %v, want ErrBidderHoldsBid", err)
	}
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-3", LotID: "lot-1", BidderID: "bob", Amount: 104, Cycle: 0}); !errors.Is(err, impl.ErrBidTooLow) {
		t.Fatalf("bid below reserve plus increment = %v, want ErrBidTooLow", err)
	}
	placeBid(t, ledger, "bid-3", "lot-1", "bob", 105, 0)
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-4", LotID: "lot-1", BidderID: "alice", Amount: 108, Cycle: 0}); !errors.Is(err, impl.ErrBidTooLow) {
		t.Fatalf("raise below the configured increment = %v, want ErrBidTooLow", err)
	}
	last := placeBid(t, ledger, "bid-4", "lot-1", "alice", 110, 0)
	if last.Sequence != 3 || last.Amount != 110 || last.State != impl.BidActive {
		t.Fatalf("last bid = %+v, want active bid-4 at 110", last)
	}
	if got := ledger.BidCount("lot-1"); got != 3 {
		t.Fatalf("BidCount(lot-1) = %d, want 3 retained accepted records", got)
	}
	stats := ledger.Stats()
	if stats.BidPlaced != 3 || stats.Rejected != 4 || stats.Outbid != 2 {
		t.Fatalf("Stats() = %+v, want three placed, four rejected and two outbid", stats)
	}
	if stats.Bids != 3 {
		t.Fatalf("Stats().Bids = %d, want 3 retained accepted records", stats.Bids)
	}
}

func TestWithdrawBidRestoresPreviousBid(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	placeBid(t, ledger, "bid-2", "lot-1", "bob", 120, 0)
	if err := ledger.WithdrawBid("bid-2"); err != nil {
		t.Fatalf("WithdrawBid: %v", err)
	}
	withdrawn, ok := ledger.BidRecord("bid-2")
	if !ok || withdrawn.State != impl.BidWithdrawn {
		t.Fatalf("BidRecord(bid-2) = %+v/%v, want a withdrawn record", withdrawn, ok)
	}
	restored, ok := ledger.BidRecord("bid-1")
	if !ok || restored.State != impl.BidActive {
		t.Fatalf("BidRecord(bid-1) = %+v/%v, want the previous bid active again", restored, ok)
	}
	if stored, ok := ledger.HighestBid("lot-1"); !ok || stored.BidID != "bid-1" {
		t.Fatalf("HighestBid(lot-1) = %+v/%v, want bid-1", stored, ok)
	}
	if err := ledger.WithdrawBid("bid-2"); !errors.Is(err, impl.ErrBidState) {
		t.Fatalf("repeated WithdrawBid = %v, want ErrBidState", err)
	}
	if err := ledger.WithdrawBid("bid-9"); !errors.Is(err, impl.ErrBidMissing) {
		t.Fatalf("WithdrawBid of an unknown bid = %v, want ErrBidMissing", err)
	}
	raise := placeBid(t, ledger, "bid-3", "lot-1", "carol", 105, 0)
	if raise.State != impl.BidActive || raise.Amount != 105 {
		t.Fatalf("bid after withdrawal = %+v, want an active bid at 105", raise)
	}
	stats := ledger.Stats()
	if stats.Withdrawn != 1 || stats.Outbid != 2 || stats.BidPlaced != 3 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one withdrawal and two outbid records", stats)
	}
}

func TestSettleWritesSingleEntry(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	placeBid(t, ledger, "bid-2", "lot-1", "bob", 120, 0)
	settlement := settleLot(t, ledger, "lot-1", 1)
	if settlement.EntryID != "entry-1" || settlement.Sequence != 1 {
		t.Fatalf("Settlement = %+v, want entry-1 at sequence 1", settlement)
	}
	if settlement.LotID != "lot-1" || settlement.SellerID != "seller-1" || settlement.BuyerID != "bob" || settlement.Amount != 120 || settlement.Cycle != 1 {
		t.Fatalf("Settlement = %+v, want the winning bid paid to the seller", settlement)
	}
	lot, ok := ledger.Lot("lot-1")
	if !ok || lot.State != impl.LotSettled || lot.Highest != 120 {
		t.Fatalf("Lot(lot-1) = %+v/%v, want a settled lot at 120", lot, ok)
	}
	winning, ok := ledger.BidRecord("bid-2")
	if !ok || winning.State != impl.BidWon {
		t.Fatalf("BidRecord(bid-2) = %+v/%v, want the winning bid", winning, ok)
	}
	if stored, ok := ledger.BidderBid("lot-1", "bob"); !ok || stored.BidID != "bid-2" {
		t.Fatalf("BidderBid(bob) = %+v/%v, want the winning bid", stored, ok)
	}
	if got := ledger.Balance("bob"); got != -120 {
		t.Fatalf("Balance(bob) = %d, want -120", got)
	}
	if got := ledger.Balance("seller-1"); got != 120 {
		t.Fatalf("Balance(seller-1) = %d, want 120", got)
	}
	if got := ledger.Balance("alice"); got != 0 {
		t.Fatalf("Balance(alice) = %d, want 0", got)
	}
	if _, err := ledger.Settle("lot-1", 1); !errors.Is(err, impl.ErrLotState) {
		t.Fatalf("repeated Settle = %v, want ErrLotState", err)
	}
	if _, err := ledger.Settle("lot-9", 1); !errors.Is(err, impl.ErrLotMissing) {
		t.Fatalf("Settle of an unknown lot = %v, want ErrLotMissing", err)
	}
	if entries := ledger.Settlements("lot-1"); len(entries) != 1 || entries[0].EntryID != "entry-1" {
		t.Fatalf("Settlements(lot-1) = %+v, want only entry-1", entries)
	}
	if stored, ok := ledger.Settlement("entry-1"); !ok || stored.Amount != 120 {
		t.Fatalf("Settlement(entry-1) = %+v/%v, want the written entry", stored, ok)
	}
	if _, ok := ledger.Settlement("entry-9"); ok {
		t.Fatal("Settlement reported an entry that was never written")
	}
	stats := ledger.Stats()
	if stats.Entries != 1 || stats.Settled != 1 || stats.Lots != 0 || stats.Bids != 0 {
		t.Fatalf("Stats() = %+v, want one entry and no open lot", stats)
	}
}

func TestVoidLotReleasesBids(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	if err := ledger.VoidLot("lot-1"); err != nil {
		t.Fatalf("VoidLot: %v", err)
	}
	lot, ok := ledger.Lot("lot-1")
	if !ok || lot.State != impl.LotVoided {
		t.Fatalf("Lot(lot-1) = %+v/%v, want a voided lot", lot, ok)
	}
	bid, ok := ledger.BidRecord("bid-1")
	if !ok || bid.State != impl.BidLost {
		t.Fatalf("BidRecord(bid-1) = %+v/%v, want the lost bid", bid, ok)
	}
	if _, ok := ledger.BidderBid("lot-1", "alice"); ok {
		t.Fatal("BidderBid still reports a bidder on a voided lot")
	}
	if got := ledger.Settlements("lot-1"); len(got) != 0 {
		t.Fatalf("Settlements(lot-1) = %+v, want no entry for a voided lot", got)
	}
	if got := ledger.Balance("alice"); got != 0 {
		t.Fatalf("Balance(alice) = %d, want 0", got)
	}
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-2", LotID: "lot-1", BidderID: "bob", Amount: 200, Cycle: 0}); !errors.Is(err, impl.ErrLotState) {
		t.Fatalf("bid after voiding = %v, want ErrLotState", err)
	}
	if err := ledger.VoidLot("lot-9"); !errors.Is(err, impl.ErrLotMissing) {
		t.Fatalf("VoidLot of an unknown lot = %v, want ErrLotMissing", err)
	}
	stats := ledger.Stats()
	if stats.Voided != 1 || stats.Entries != 0 || stats.Lots != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one voided lot and two rejections", stats)
	}
}

func TestOpenLotRejectsInvalidAndDuplicate(t *testing.T) {
	ledger := newAuctionLedger(t)
	invalid := []impl.LotRequest{
		{LotID: "", SellerID: "seller-1", ItemID: "sword", ReservePrice: 100, Cycle: 0},
		{LotID: "lot-1", SellerID: "", ItemID: "sword", ReservePrice: 100, Cycle: 0},
		{LotID: "lot-1", SellerID: "seller-1", ItemID: "", ReservePrice: 100, Cycle: 0},
		{LotID: "lot-1", SellerID: "seller-1", ItemID: "sword", ReservePrice: 0, Cycle: 0},
	}
	for i, req := range invalid {
		if _, err := ledger.OpenLot(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("OpenLot(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	if _, err := ledger.OpenLot(impl.LotRequest{LotID: "lot-1", SellerID: "seller-2", ItemID: "shield", ReservePrice: 50, Cycle: 0}); !errors.Is(err, impl.ErrLotExists) {
		t.Fatalf("duplicate OpenLot = %v, want ErrLotExists", err)
	}
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-1", LotID: "lot-9", BidderID: "alice", Amount: 100, Cycle: 0}); !errors.Is(err, impl.ErrLotMissing) {
		t.Fatalf("bid on an unknown lot = %v, want ErrLotMissing", err)
	}
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-2", LotID: "lot-1", BidderID: "", Amount: 100, Cycle: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("bid without a bidder = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-3", LotID: "lot-1", BidderID: "alice", Amount: 0, Cycle: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("bid without an amount = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Opened != 1 || stats.BidPlaced != 0 || stats.Rejected != 8 || stats.Lots != 1 {
		t.Fatalf("Stats() = %+v, want one open lot and eight rejections", stats)
	}
}

func TestBidLimitStopsFurtherBids(t *testing.T) {
	cfg := testAuctionConfig()
	cfg.MaxBidsPerLot = 2
	ledger := impl.NewAuctionHouseLedger(cfg)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	placeBid(t, ledger, "bid-2", "lot-1", "bob", 105, 0)
	if _, err := ledger.Bid(impl.BidRequest{BidID: "bid-3", LotID: "lot-1", BidderID: "carol", Amount: 110, Cycle: 0}); !errors.Is(err, impl.ErrBidLimit) {
		t.Fatalf("bid past the per-lot record limit = %v, want ErrBidLimit", err)
	}
	if got := ledger.BidCount("lot-1"); got != 2 {
		t.Fatalf("BidCount(lot-1) = %d, want the two retained records", got)
	}
	if stored, ok := ledger.HighestBid("lot-1"); !ok || stored.BidID != "bid-2" {
		t.Fatalf("HighestBid(lot-1) = %+v/%v, want bid-2", stored, ok)
	}
	stats := ledger.Stats()
	if stats.BidPlaced != 2 || stats.Rejected != 1 || stats.Bids != 2 {
		t.Fatalf("Stats() = %+v, want two bids and one rejection", stats)
	}
}

func TestReclaimStaysWithinBudget(t *testing.T) {
	cfg := testAuctionConfig()
	cfg.MaxLots = 100
	cfg.ReclaimBudget = 16
	cfg.LotTTL = 1
	ledger := impl.NewAuctionHouseLedger(cfg)
	for i := 0; i < 40; i++ {
		openLot(t, ledger, fmt.Sprintf("lot-%02d", i), fmt.Sprintf("seller-%02d", i), "item", 100, 0)
		if i%2 == 0 {
			placeBid(t, ledger, fmt.Sprintf("bid-%02d", i), fmt.Sprintf("lot-%02d", i), fmt.Sprintf("buyer-%02d", i), 100, 0)
		}
	}
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	settled := 0
	voided := 0
	rounds := 0
	for settled+voided < 40 && rounds < 8 {
		report, err := ledger.Reclaim(1)
		if err != nil {
			t.Fatalf("Reclaim round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ReclaimBudget {
			t.Fatalf("Reclaim round %d examined %d lots, want at most %d", rounds, report.Examined, cfg.ReclaimBudget)
		}
		if report.Reclaimed != report.Settled+report.Voided {
			t.Fatalf("Reclaim round %d = %+v, want reclaimed to match settled plus voided", rounds, report)
		}
		if report.Retained != report.Examined-report.Reclaimed {
			t.Fatalf("Reclaim round %d = %+v, want retained to match the inspected remainder", rounds, report)
		}
		if report.BudgetLeft != cfg.ReclaimBudget-report.Examined {
			t.Fatalf("Reclaim round %d left %d lots of budget, want %d", rounds, report.BudgetLeft, cfg.ReclaimBudget-report.Examined)
		}
		settled += report.Settled
		voided += report.Voided
		rounds++
	}
	if settled != 20 || voided != 20 {
		t.Fatalf("reclaim closed %d settled and %d voided lots, want 20 and 20", settled, voided)
	}
	if rounds < 3 {
		t.Fatalf("40 closed lots were reclaimed in %d passes, want at least 3 bounded passes", rounds)
	}
	entries := ledger.Settlements("lot-00")
	if len(entries) != 1 || entries[0].Amount != 100 || entries[0].BuyerID != "buyer-00" {
		t.Fatalf("Settlements(lot-00) = %+v, want the reclaimed winner paid", entries)
	}
	if lot, ok := ledger.Lot("lot-01"); !ok || lot.State != impl.LotVoided {
		t.Fatalf("Lot(lot-01) = %+v/%v, want a voided lot without a bid", lot, ok)
	}
	if got := ledger.Balance("buyer-00"); got != -100 {
		t.Fatalf("Balance(buyer-00) = %d, want -100", got)
	}
	if got := ledger.Balance("seller-00"); got != 100 {
		t.Fatalf("Balance(seller-00) = %d, want 100", got)
	}
	stats := ledger.Stats()
	if stats.Settled != 20 || stats.Voided != 20 || stats.Reclaimed != 40 || stats.Entries != 20 {
		t.Fatalf("Stats() = %+v, want 20 settled, 20 voided and 40 reclaimed", stats)
	}
	if stats.Lots != 0 || stats.Bids != 0 {
		t.Fatalf("Stats() = %+v, want no open lots or live bids", stats)
	}
}

func TestCompactKeepsSettlementEntries(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	settleLot(t, ledger, "lot-1", 0)
	openLot(t, ledger, "lot-2", "seller-2", "shield", 50, 0)
	if err := ledger.VoidLot("lot-2"); err != nil {
		t.Fatalf("VoidLot: %v", err)
	}
	openLot(t, ledger, "lot-3", "seller-3", "helm", 100, 0)
	placeBid(t, ledger, "bid-3", "lot-3", "alice", 100, 0)
	placeBid(t, ledger, "bid-4", "lot-3", "bob", 120, 0)
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.LotsBefore != 3 || report.LotsAfter != 1 || report.LotsDropped != 2 {
		t.Fatalf("Compact = %+v, want two of three lot records dropped", report)
	}
	if report.BidsDropped != 1 || report.EntriesKept != 1 {
		t.Fatalf("Compact = %+v, want one bid dropped and one entry kept", report)
	}
	if _, ok := ledger.Lot("lot-1"); ok {
		t.Fatal("Lot still reports a settled record after compaction")
	}
	if _, ok := ledger.Lot("lot-2"); ok {
		t.Fatal("Lot still reports a voided record after compaction")
	}
	if _, ok := ledger.BidRecord("bid-1"); ok {
		t.Fatal("BidRecord still reports a bid of a compacted lot")
	}
	if stored, ok := ledger.Settlement("entry-1"); !ok || stored.Amount != 100 {
		t.Fatalf("Settlement(entry-1) = %+v/%v, want the entry preserved", stored, ok)
	}
	if got := ledger.Balance("seller-1"); got != 100 {
		t.Fatalf("Balance(seller-1) = %d, want the payment preserved", got)
	}
	if got := ledger.Balance("alice"); got != -100 {
		t.Fatalf("Balance(alice) = %d, want the charge preserved", got)
	}
	raise := placeBid(t, ledger, "bid-5", "lot-3", "alice", 130, 0)
	if raise.State != impl.BidActive || raise.Amount != 130 {
		t.Fatalf("bid after compaction = %+v, want the live lot still usable", raise)
	}
	stats := ledger.Stats()
	if stats.Lots != 1 || stats.Bids != 3 || stats.Entries != 1 {
		t.Fatalf("Stats() = %+v, want one open lot, three live bids and one entry", stats)
	}
	if stats.Opened != 3 || stats.Settled != 1 || stats.Voided != 1 || stats.BidPlaced != 4 {
		t.Fatalf("Stats() = %+v, want three opened lots, one settled and one voided", stats)
	}
	if stats.Outbid != 2 {
		t.Fatalf("Stats().Outbid = %d, want 2", stats.Outbid)
	}
}

func TestCheckpointRestoresAuctionBook(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
	placeBid(t, ledger, "bid-2", "lot-1", "bob", 120, 0)
	settleLot(t, ledger, "lot-1", 1)
	openLot(t, ledger, "lot-2", "seller-2", "shield", 50, 1)
	placeBid(t, ledger, "bid-3", "lot-2", "carol", 60, 1)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAuctionHouseLedger(impl.AuctionConfig{
		MaxLots:       4,
		MaxBidsPerLot: 2,
		MinIncrement:  1,
		ReclaimBudget: 2,
		LotTTL:        9,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testAuctionConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Cycle(); got != 1 {
		t.Fatalf("Cycle() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if lot, ok := fresh.Lot("lot-1"); !ok || lot.State != impl.LotSettled || lot.Highest != 120 {
		t.Fatalf("Lot(lot-1) after restore = %+v/%v, want the settled lot", lot, ok)
	}
	if stored, ok := fresh.HighestBid("lot-1"); !ok || stored.BidID != "bid-2" || stored.State != impl.BidWon {
		t.Fatalf("HighestBid(lot-1) after restore = %+v/%v, want the winning bid", stored, ok)
	}
	if stored, ok := fresh.Settlement("entry-1"); !ok || stored.BuyerID != "bob" || stored.Amount != 120 {
		t.Fatalf("Settlement(entry-1) after restore = %+v/%v, want the original entry", stored, ok)
	}
	if got := fresh.Balance("bob"); got != -120 {
		t.Fatalf("Balance(bob) after restore = %d, want -120", got)
	}
	if stored, ok := fresh.BidderBid("lot-2", "carol"); !ok || stored.BidID != "bid-3" {
		t.Fatalf("BidderBid(carol) after restore = %+v/%v, want bid-3", stored, ok)
	}
	settlement := settleLot(t, fresh, "lot-2", 2)
	if settlement.EntryID != "entry-2" || settlement.Sequence != 2 || settlement.Amount != 60 {
		t.Fatalf("settlement after restore = %+v, want entry-2 at sequence 2", settlement)
	}
	if got := fresh.Balance("carol"); got != -60 {
		t.Fatalf("Balance(carol) = %d, want -60", got)
	}
	if got := fresh.Balance("seller-2"); got != 60 {
		t.Fatalf("Balance(seller-2) = %d, want 60", got)
	}
	stats := fresh.Stats()
	if stats.Entries != 2 || stats.Settled != 2 || stats.Lots != 0 || stats.BidPlaced != 3 {
		t.Fatalf("Stats() after restore and settle = %+v, want two entries and no open lot", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newAuctionLedger(t)
	openLot(t, ledger, "lot-1", "seller-1", "sword", 100, 0)
	placeBid(t, ledger, "bid-1", "lot-1", "alice", 100, 0)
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
		lot, ok := ledger.Lot("lot-1")
		if !ok || lot.State != impl.LotOpen || lot.Highest != 100 {
			t.Fatalf("Lot(lot-1) after rejected payload %d = %+v/%v, want the live lot", i, lot, ok)
		}
		if stored, ok := ledger.HighestBid("lot-1"); !ok || stored.BidID != "bid-1" {
			t.Fatalf("HighestBid(lot-1) after rejected payload %d = %+v/%v, want bid-1", i, stored, ok)
		}
	}
	raise := placeBid(t, ledger, "bid-2", "lot-1", "bob", 120, 0)
	if raise.State != impl.BidActive || raise.Amount != 120 {
		t.Fatalf("bid after rejected payloads = %+v, want the ledger still usable", raise)
	}
	if stats := ledger.Stats(); stats.Lots != 1 || stats.Bids != 2 || stats.BidPlaced != 2 {
		t.Fatalf("Stats() = %+v, want one live lot with two bids", stats)
	}
}

func TestParallelBidsForSeparateLots(t *testing.T) {
	ledger := newAuctionLedger(t)
	const lots = 6
	lotIDs := make([]string, lots)
	for i := 0; i < lots; i++ {
		lotIDs[i] = fmt.Sprintf("lot-%d", i)
		openLot(t, ledger, lotIDs[i], fmt.Sprintf("seller-%d", i), "item", 100, 0)
	}
	var wg sync.WaitGroup
	failures := make(chan error, lots)
	for i := 0; i < lots; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := ledger.Bid(impl.BidRequest{
				BidID:    fmt.Sprintf("bid-%d", index),
				LotID:    fmt.Sprintf("lot-%d", index),
				BidderID: fmt.Sprintf("bidder-%d", index),
				Amount:   100,
				Cycle:    0,
			})
			if err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("Bid: %v", err)
	}
	for i := 0; i < lots; i++ {
		stored, ok := ledger.HighestBid(fmt.Sprintf("lot-%d", i))
		if !ok || stored.BidderID != fmt.Sprintf("bidder-%d", i) {
			t.Fatalf("HighestBid(lot-%d) = %+v/%v, want bidder-%d", i, stored, ok, i)
		}
		if got := ledger.BidCount(fmt.Sprintf("lot-%d", i)); got != 1 {
			t.Fatalf("BidCount(lot-%d) = %d, want 1", i, got)
		}
	}
	stats := ledger.Stats()
	if stats.Lots != lots || stats.Bids != lots || stats.Opened != lots || stats.BidPlaced != lots || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d open lots with one bid each", stats, lots)
	}
}
