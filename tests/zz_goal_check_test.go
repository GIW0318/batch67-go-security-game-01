package task

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-auction-house-ledger"
)

func zzGoalConfig() impl.AuctionConfig {
	return impl.AuctionConfig{
		MaxLots:       128,
		MaxBidsPerLot: 50000,
		MinIncrement:  5,
		ReclaimBudget: 32,
		LotTTL:        3,
	}
}

func zzPercentile(durations []time.Duration, q float64) time.Duration {
	sorted := append([]time.Duration(nil), durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(q*float64(len(sorted))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

var zzRaceEnabled bool

func zzReadRSSKB() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if len(line) > 6 && line[:6] == "VmRSS:" {
			var kb uint64
			fmt.Sscanf(line[6:], " %d kB", &kb)
			return kb
		}
	}
	return 0
}

func TestZZGoalConcurrentSameSettleExactlyOne(t *testing.T) {
	ledger := impl.NewAuctionHouseLedger(zzGoalConfig())
	openLot(t, ledger, "same", "seller", "item", 100, 0)
	placeBid(t, ledger, "bid-win", "same", "buyer", 100, 0)

	const workers = 64
	start := make(chan struct{})
	var successes, stateRejections, other int64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			settlement, err := ledger.Settle("same", 1)
			switch {
			case err == nil && settlement.EntryID == "entry-1" && settlement.Amount == 100:
				atomic.AddInt64(&successes, 1)
			case errors.Is(err, impl.ErrLotState):
				atomic.AddInt64(&stateRejections, 1)
			default:
				atomic.AddInt64(&other, 1)
				t.Errorf("unexpected settle result %+v %v", settlement, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if successes != 1 || stateRejections != workers-1 || other != 0 {
		t.Fatalf("settle fanout success=%d state=%d other=%d", successes, stateRejections, other)
	}
	if entries := ledger.Settlements("same"); len(entries) != 1 || entries[0].EntryID != "entry-1" {
		t.Fatalf("entries=%+v", entries)
	}
	if got := ledger.Balance("seller"); got != 100 {
		t.Fatalf("seller balance=%d", got)
	}
	if got := ledger.Balance("buyer"); got != -100 {
		t.Fatalf("buyer balance=%d", got)
	}
	stats := ledger.Stats()
	if stats.Entries != 1 || stats.Settled != 1 || stats.Rejected != int64(workers-1) {
		t.Fatalf("stats=%+v", stats)
	}
}

func TestZZGoalConcurrentDuplicateBidIDExactlyOne(t *testing.T) {
	ledger := impl.NewAuctionHouseLedger(zzGoalConfig())
	openLot(t, ledger, "lot", "seller", "item", 100, 0)

	const workers = 64
	start := make(chan struct{})
	var successes, duplicate, other int64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			bid, err := ledger.Bid(impl.BidRequest{
				BidID: "same-bid", LotID: "lot", BidderID: fmt.Sprintf("bidder-%d", i),
				Amount: 100, Cycle: 0,
			})
			switch {
			case err == nil && bid.BidID == "same-bid":
				atomic.AddInt64(&successes, 1)
			case errors.Is(err, impl.ErrBidExists):
				atomic.AddInt64(&duplicate, 1)
			default:
				atomic.AddInt64(&other, 1)
				t.Errorf("unexpected bid result %+v %v", bid, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if successes != 1 || duplicate != workers-1 || other != 0 {
		t.Fatalf("bid fanout success=%d duplicate=%d other=%d", successes, duplicate, other)
	}
	if got := ledger.BidCount("lot"); got != 1 {
		t.Fatalf("BidCount=%d want 1", got)
	}
	highest, ok := ledger.HighestBid("lot")
	if !ok || highest.BidID != "same-bid" {
		t.Fatalf("highest=%+v ok=%v", highest, ok)
	}
}

func TestZZGoalWithdrawChainOrderAndCompact(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.MinIncrement = 5
	ledger := impl.NewAuctionHouseLedger(cfg)
	openLot(t, ledger, "chain", "seller", "item", 100, 0)
	placeBid(t, ledger, "b1", "chain", "alice", 100, 0)
	placeBid(t, ledger, "b2", "chain", "bob", 120, 0)
	placeBid(t, ledger, "b3", "chain", "carol", 130, 0)

	if err := ledger.WithdrawBid("b3"); err != nil {
		t.Fatal(err)
	}
	if got, ok := ledger.HighestBid("chain"); !ok || got.BidID != "b2" || got.State != impl.BidActive {
		t.Fatalf("after withdraw b3 highest=%+v ok=%v", got, ok)
	}
	if record, _ := ledger.BidRecord("b3"); record.State != impl.BidWithdrawn {
		t.Fatalf("b3=%+v", record)
	}
	if err := ledger.WithdrawBid("b2"); err != nil {
		t.Fatal(err)
	}
	if got, ok := ledger.HighestBid("chain"); !ok || got.BidID != "b1" || got.Amount != 100 {
		t.Fatalf("after withdraw b2 highest=%+v ok=%v", got, ok)
	}
	placeBid(t, ledger, "b4", "chain", "dave", 105, 0)
	if err := ledger.WithdrawBid("b4"); err != nil {
		t.Fatal(err)
	}
	if got, ok := ledger.HighestBid("chain"); !ok || got.BidID != "b1" || got.State != impl.BidActive {
		t.Fatalf("after rebid withdraw highest=%+v ok=%v", got, ok)
	}
	placeBid(t, ledger, "b5", "chain", "eve", 105, 0)
	settlement := settleLot(t, ledger, "chain", 1)
	if settlement.BuyerID != "eve" || settlement.Amount != 105 || settlement.EntryID != "entry-1" {
		t.Fatalf("settlement=%+v", settlement)
	}
	if got := ledger.Balance("seller"); got != 105 {
		t.Fatalf("seller=%d", got)
	}
	if got := ledger.Balance("eve"); got != -105 {
		t.Fatalf("eve=%d", got)
	}
	report, err := ledger.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if report.LotsDropped != 1 || report.BidsDropped != 5 || report.EntriesKept != 1 {
		t.Fatalf("compact=%+v", report)
	}
	if _, ok := ledger.Lot("chain"); ok {
		t.Fatal("lot still present")
	}
	if _, ok := ledger.BidRecord("b5"); ok {
		t.Fatal("winner bid still present after compact")
	}
	if entry, ok := ledger.Settlement("entry-1"); !ok || entry.Amount != 105 {
		t.Fatalf("entry=%+v ok=%v", entry, ok)
	}
	if got := ledger.Balance("seller"); got != 105 {
		t.Fatalf("balance changed after compact: %d", got)
	}
}

func TestZZGoalReclaimCursorBudgetAndWrap(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.MaxLots = 100
	cfg.ReclaimBudget = 8
	cfg.LotTTL = 3
	ledger := impl.NewAuctionHouseLedger(cfg)
	for i := 0; i < 25; i++ {
		openLot(t, ledger, fmt.Sprintf("lot-%02d", i), "seller", "item", 100, 0)
	}
	if _, err := ledger.Reclaim(1); err != nil {
		t.Fatal(err)
	}
	if report, err := ledger.Reclaim(2); err != nil || report.Examined != 8 || report.Reclaimed != 0 {
		t.Fatalf("cycle2 report=%+v err=%v", report, err)
	}
	totalVoid := 0
	for round := 0; round < 20; round++ {
		report, err := ledger.Reclaim(3)
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > 8 || report.BudgetLeft != 8-report.Examined {
			t.Fatalf("round %d bad report=%+v", round, report)
		}
		if report.Reclaimed != report.Voided || report.Settled != 0 {
			t.Fatalf("round %d report=%+v", round, report)
		}
		totalVoid += report.Voided
		if ledger.Stats().Voided == 25 {
			break
		}
	}
	if totalVoid != 25 || ledger.Stats().Voided != 25 || len(ledger.Lots()) != 0 {
		t.Fatalf("totalVoid=%d stats=%+v lots=%d", totalVoid, ledger.Stats(), len(ledger.Lots()))
	}
}

func TestZZGoalFiftyKBidSettleReclaimAndMemory(t *testing.T) {
	cfg := zzGoalConfig()
	cfg.MaxLots = 64
	cfg.MaxBidsPerLot = 50000
	cfg.MinIncrement = 1
	cfg.ReclaimBudget = 32
	cfg.LotTTL = 1
	ledger := impl.NewAuctionHouseLedger(cfg)
	openLot(t, ledger, "hot", "seller", "item", 1, 0)

	const n = 50000
	samples := make([]time.Duration, n)
	for i := 1; i <= n; i++ {
		start := time.Now()
		bid, err := ledger.Bid(impl.BidRequest{
			BidID:    fmt.Sprintf("bid-%06d", i),
			LotID:    "hot",
			BidderID: fmt.Sprintf("bidder-%06d", i),
			Amount:   int64(i),
			Cycle:    0,
		})
		samples[i-1] = time.Since(start)
		if err != nil {
			t.Fatalf("bid %d: %v", i, err)
		}
		if bid.Sequence != uint64(i) {
			t.Fatalf("bid %d sequence=%d", i, bid.Sequence)
		}
	}
	if got := ledger.BidCount("hot"); got != n {
		t.Fatalf("BidCount=%d want %d", got, n)
	}
	if highest, ok := ledger.HighestBid("hot"); !ok || highest.Amount != n || highest.BidID != "bid-050000" {
		t.Fatalf("highest=%+v ok=%v", highest, ok)
	}

	runtime.GC()
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	rssKB := zzReadRSSKB()
	p99 := zzPercentile(samples, 0.99)
	t.Logf("bid latency p50=%v p99=%v max=%v; HeapAlloc=%.2fMiB Sys=%.2fMiB RSS=%.2fMiB",
		zzPercentile(samples, 0.5), p99, samples[n-1],
		float64(mem.HeapAlloc)/(1<<20), float64(mem.Sys)/(1<<20), float64(rssKB)/1024)
	if p99 > 5*time.Millisecond {
		t.Fatalf("bid p99=%v exceeds 5ms", p99)
	}
	if zzRaceEnabled {
		t.Logf("race detector enabled; skip the ordinary-build RSS gate because race runtime inflates RSS")
	} else if rssKB > 64*1024 {
		t.Fatalf("RSS=%dKB exceeds 64MiB", rssKB)
	}

	for i := 0; i < 31; i++ {
		openLot(t, ledger, fmt.Sprintf("empty-%02d", i), "seller", "item", 100, 0)
	}

	startSettle := time.Now()
	settlement, err := ledger.Settle("hot", 1)
	settleDuration := time.Since(startSettle)
	if err != nil {
		t.Fatal(err)
	}
	if settlement.Amount != n || settlement.BuyerID != "bidder-050000" {
		t.Fatalf("settlement=%+v", settlement)
	}
	t.Logf("settle 50k-bid lot duration=%v", settleDuration)
	if settleDuration > 5*time.Millisecond {
		t.Fatalf("settle duration=%v exceeds 5ms", settleDuration)
	}

	startReclaim := time.Now()
	report, err := ledger.Reclaim(1)
	reclaimDuration := time.Since(startReclaim)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("reclaim after 50k bids duration=%v report=%+v", reclaimDuration, report)
	if reclaimDuration > 5*time.Millisecond {
		t.Fatalf("reclaim duration=%v exceeds 5ms", reclaimDuration)
	}
	if report.Examined > 32 || report.Examined != 31 || report.Settled != 0 || report.Voided != 31 || report.BudgetLeft != 1 {
		t.Fatalf("reclaim report=%+v", report)
	}
}

func TestZZGoalSnapshotPreservesOpeningOrderAndCursor(t *testing.T) {
	cfg := impl.AuctionConfig{MaxLots: 16, MaxBidsPerLot: 8, MinIncrement: 5, ReclaimBudget: 2, LotTTL: 10}
	ledger := impl.NewAuctionHouseLedger(cfg)
	for _, id := range []string{"lot-c", "lot-a", "lot-b"} {
		openLot(t, ledger, id, "seller", "item", 100, 0)
	}
	placeBid(t, ledger, "bid-c", "lot-c", "carol", 100, 0)
	if report, err := ledger.Reclaim(0); err != nil || report.Examined != 2 || report.Retained != 2 {
		t.Fatalf("first reclaim=%+v err=%v", report, err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewAuctionHouseLedger(impl.AuctionConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	lots := restored.Lots()
	if len(lots) != 3 || lots[0].LotID != "lot-c" || lots[1].LotID != "lot-a" || lots[2].LotID != "lot-b" {
		t.Fatalf("restored opening order=%+v", lots)
	}
	if got, ok := restored.HighestBid("lot-c"); !ok || got.BidID != "bid-c" || got.State != impl.BidActive {
		t.Fatalf("restored highest lot-c=%+v ok=%v", got, ok)
	}
	report, err := restored.Reclaim(0)
	if err != nil || report.Examined != 1 || report.Retained != 1 || report.BudgetLeft != 1 {
		t.Fatalf("restored reclaim=%+v err=%v", report, err)
	}
	report, err = restored.Reclaim(0)
	if err != nil || report.Examined != 2 || report.Retained != 2 || report.BudgetLeft != 0 {
		t.Fatalf("wrapped reclaim=%+v err=%v", report, err)
	}
}

func TestZZGoalScatteredFiftyKBids(t *testing.T) {
	cfg := impl.AuctionConfig{
		MaxLots:       10000,
		MaxBidsPerLot: 16,
		MinIncrement:  5,
		ReclaimBudget: 32,
		LotTTL:        1,
	}
	ledger := impl.NewAuctionHouseLedger(cfg)
	const lots = 5000
	const bidsPerLot = 10
	const total = lots * bidsPerLot
	samples := make([]time.Duration, total)
	index := 0
	for lot := 0; lot < lots; lot++ {
		lotID := fmt.Sprintf("lot-%05d", lot)
		sellerID := fmt.Sprintf("seller-%05d", lot)
		if _, err := ledger.OpenLot(impl.LotRequest{LotID: lotID, SellerID: sellerID, ItemID: "item", ReservePrice: 100, Cycle: 0}); err != nil {
			t.Fatal(err)
		}
		for bid := 0; bid < bidsPerLot; bid++ {
			start := time.Now()
			_, err := ledger.Bid(impl.BidRequest{
				BidID:    fmt.Sprintf("bid-%05d-%02d", lot, bid),
				LotID:    lotID,
				BidderID: fmt.Sprintf("user-%05d-%02d", lot, bid),
				Amount:   100 + int64(bid)*5,
				Cycle:    0,
			})
			samples[index] = time.Since(start)
			index++
			if err != nil {
				t.Fatalf("lot %d bid %d: %v", lot, bid, err)
			}
		}
		highest, ok := ledger.HighestBid(lotID)
		if !ok || highest.Amount != 145 || highest.BidID != fmt.Sprintf("bid-%05d-09", lot) {
			t.Fatalf("lot %d highest=%+v ok=%v", lot, highest, ok)
		}
	}

	runtime.GC()
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	rssKB := zzReadRSSKB()
	p99 := zzPercentile(samples, 0.99)
	t.Logf("scattered p99=%v HeapAlloc=%.2fMiB Sys=%.2fMiB RSS=%.2fMiB", p99, float64(mem.HeapAlloc)/(1<<20), float64(mem.Sys)/(1<<20), float64(rssKB)/1024)
	if p99 > 5*time.Millisecond {
		t.Fatalf("scattered bid p99=%v", p99)
	}
	if zzRaceEnabled {
		t.Logf("race detector enabled; skip scattered RSS gate")
	} else if rssKB > 64*1024 {
		t.Fatalf("scattered RSS=%dKB", rssKB)
	}

	start := time.Now()
	report, err := ledger.Reclaim(1)
	duration := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("scattered reclaim duration=%v report=%+v", duration, report)
	if duration > 5*time.Millisecond {
		t.Fatalf("reclaim p operation=%v", duration)
	}
	if report.Examined != 32 || report.Settled != 32 || report.Voided != 0 {
		t.Fatalf("report=%+v", report)
	}
	if stats := ledger.Stats(); stats.Settled != 32 || stats.Entries != 32 || stats.Reclaimed != 32 {
		t.Fatalf("stats=%+v", stats)
	}
}
