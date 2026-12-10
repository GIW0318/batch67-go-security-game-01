package task

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	impl "gsb/batch67-go-game-train-rail-block-reservation"
)

func zzRailP99(samples []time.Duration) time.Duration {
	ordered := append([]time.Duration(nil), samples...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	index := int(float64(len(ordered)-1) * 0.99)
	if index < 0 {
		index = 0
	}
	return ordered[index]
}

func zzRailMax(samples []time.Duration) time.Duration {
	maximum := time.Duration(0)
	for _, sample := range samples {
		if sample > maximum {
			maximum = sample
		}
	}
	return maximum
}

func zzRailRSSKiB() uint64 {
	payload, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(payload), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "VmRSS:" {
			value, _ := strconv.ParseUint(fields[1], 10, 64)
			return value
		}
	}
	return 0
}

func TestZZRailGoalStaleConsistDoesNotOccupy(t *testing.T) {
	cfg := impl.RailConfig{MaxTrains: 8, MaxBlocks: 8, MaxRoutes: 4, SealBudget: 4}
	ledger := impl.NewTrainBlockLedger(cfg)
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 1)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 1)
	addRailTrain(t, ledger, "train-old", "consist-1")
	ticket := beginRailRoute(t, ledger, "train-old", "block-a", "block-b")
	if ticket.ConsistGeneration != 1 || ticket.Token == 0 {
		t.Fatalf("unexpected ticket: %+v", ticket)
	}
	if _, err := ledger.Snapshot(); err != nil {
		t.Fatalf("Snapshot between begin and reconsist: %v", err)
	}
	if _, err := ledger.Reconsist("train-old", "consist-2"); err != nil {
		t.Fatalf("Reconsist: %v", err)
	}
	if _, err := ledger.CommitRoute("train-old"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("stale CommitRoute error = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate after stale commit: %v", err)
	}
	for _, blockID := range []string{"block-a", "block-b"} {
		if got := ledger.Occupants(blockID); len(got) != 0 {
			t.Fatalf("%s occupied after rejected stale commit: %v", blockID, got)
		}
		block, _ := ledger.Block(blockID)
		if block.Occupied != 0 {
			t.Fatalf("%s Occupied = %d, want 0", blockID, block.Occupied)
		}
	}
	stats := ledger.Stats()
	if stats.Occupied != 0 || stats.Routes != 0 || stats.Reservations != 0 || stats.Rejected != 1 {
		t.Fatalf("stats after stale rejection = %+v", stats)
	}
	if _, ok := ledger.Pending("train-old"); !ok {
		t.Fatal("stale ticket must remain pending for bounded sealing")
	}

	addRailTrain(t, ledger, "train-new", "consist-new")
	beginRailRoute(t, ledger, "train-new", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-new")
	if got := ledger.Occupants("block-a"); !reflect.DeepEqual(got, []string{"train-new"}) {
		t.Fatalf("new train occupants = %v", got)
	}

	report, err := ledger.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.Examined != 1 || report.Sealed != 1 || report.Remaining != 0 || report.BudgetLeft != cfg.SealBudget-1 {
		t.Fatalf("Seal report = %+v", report)
	}
	if _, ok := ledger.Pending("train-old"); ok {
		t.Fatal("stale ticket survived Seal")
	}
	if _, err := ledger.BeginRoute("train-old", []string{"block-a", "block-b"}); !errors.Is(err, impl.ErrBlockOccupied) {
		t.Fatalf("Begin on genuinely occupied blocks = %v, want ErrBlockOccupied", err)
	}
	if _, err := ledger.Release("train-new"); err != nil {
		t.Fatalf("Release train-new: %v", err)
	}
	currentTicket := beginRailRoute(t, ledger, "train-old", "block-a", "block-b")
	if currentTicket.ConsistGeneration != 2 {
		t.Fatalf("new ticket generation = %d, want 2", currentTicket.ConsistGeneration)
	}
	receipt := commitRailRoute(t, ledger, "train-old")
	if receipt.ConsistGeneration != 2 {
		t.Fatalf("receipt generation = %d, want 2", receipt.ConsistGeneration)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("final Validate: %v", err)
	}
}

func TestZZRailGoalSuspendedRouteCannotUseRewiredOrder(t *testing.T) {
	ledger := impl.NewTrainBlockLedger(impl.RailConfig{MaxTrains: 4, MaxBlocks: 4, MaxRoutes: 2, SealBudget: 2})
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 1)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 1)
	addRailTrain(t, ledger, "train-suspend", "consist-a")
	beginRailRoute(t, ledger, "train-suspend", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-suspend")
	if _, err := ledger.Suspend("train-suspend"); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if _, err := ledger.RelinkBlock("block-b", "anchor-changed", "anchor-c"); err != nil {
		t.Fatalf("RelinkBlock: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		_, err := ledger.Resume("train-suspend")
		if !errors.Is(err, impl.ErrBlockOrder) {
			t.Fatalf("Resume attempt %d error = %v, want ErrBlockOrder", attempt, err)
		}
	}
	for _, blockID := range []string{"block-a", "block-b"} {
		if got := ledger.Occupants(blockID); len(got) != 0 {
			t.Fatalf("block %s occupied after failed resume: %v", blockID, got)
		}
	}
	if got := ledger.Order("train-suspend"); len(got) != 0 {
		t.Fatalf("Order after failed resume = %v, want no committed order", got)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate with rejected saved route: %v", err)
	}
	if _, err := ledger.RelinkBlock("block-b", "anchor-b", "anchor-c"); err != nil {
		t.Fatalf("restore anchors: %v", err)
	}
	receipt, err := ledger.Resume("train-suspend")
	if err != nil {
		t.Fatalf("Resume after restoring topology: %v", err)
	}
	if receipt.From != "anchor-a" || receipt.To != "anchor-c" || receipt.Blocks != 2 {
		t.Fatalf("restored resume receipt = %+v", receipt)
	}
	if got := ledger.Order("train-suspend"); !reflect.DeepEqual(got, []string{"block-a", "block-b"}) {
		t.Fatalf("Order = %v", got)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("final Validate: %v", err)
	}
}

func TestZZRailGoalReturnedListsAreCopies(t *testing.T) {
	ledger := impl.NewTrainBlockLedger(impl.RailConfig{MaxTrains: 4, MaxBlocks: 4, MaxRoutes: 2, SealBudget: 2})
	addRailBlock(t, ledger, "block-z", "anchor-a", "anchor-b", 1)
	addRailBlock(t, ledger, "block-a", "anchor-b", "anchor-c", 1)
	addRailTrain(t, ledger, "train-copy", "consist-a")
	input := []string{"block-z", "block-a"}
	ticket, err := ledger.BeginRoute("train-copy", input)
	if err != nil {
		t.Fatalf("BeginRoute: %v", err)
	}
	input[0] = "block-tampered-input"
	input = append(input, "block-extra")
	if ticket.Blocks != 2 {
		t.Fatalf("ticket blocks = %d, want 2", ticket.Blocks)
	}
	if _, err := ledger.CommitRoute("train-copy"); err != nil {
		t.Fatalf("CommitRoute: %v", err)
	}
	if got := ledger.Order("train-copy"); !reflect.DeepEqual(got, []string{"block-z", "block-a"}) {
		t.Fatalf("Order after mutated input = %v", got)
	}

	ordered := ledger.Order("train-copy")
	ascending := ledger.Blocks("train-copy")
	if !reflect.DeepEqual(ordered, []string{"block-z", "block-a"}) {
		t.Fatalf("ordered list = %v", ordered)
	}
	if !reflect.DeepEqual(ascending, []string{"block-a", "block-z"}) {
		t.Fatalf("ascending Blocks = %v, want [block-a block-z]", ascending)
	}
	ordered[0] = "tampered-order"
	ascending[0] = "tampered-blocks"
	occupants := ledger.Occupants("block-z")
	occupants[0] = "tampered-occupant"

	if _, err := ledger.Release("train-copy"); err != nil {
		t.Fatalf("Release after mutating returned lists: %v", err)
	}
	for _, blockID := range []string{"block-z", "block-a"} {
		if got := ledger.Occupants(blockID); len(got) != 0 {
			t.Fatalf("block %s still occupied after release: %v", blockID, got)
		}
		block, _ := ledger.Block(blockID)
		if block.Occupied != 0 {
			t.Fatalf("block %s Occupied = %d", blockID, block.Occupied)
		}
	}
	if got := ledger.Blocks("train-copy"); len(got) != 0 || len(ledger.Order("train-copy")) != 0 {
		t.Fatal("train route lists were not cleared")
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate after copy attack and release: %v", err)
	}
}

func TestZZRailGoalSnapshotRestoresEveryFactAndContinues(t *testing.T) {
	cfg := impl.RailConfig{MaxTrains: 16, MaxBlocks: 16, MaxRoutes: 8, SealBudget: 4}
	ledger := impl.NewTrainBlockLedger(cfg)
	for i := 0; i < 6; i++ {
		addRailBlock(t, ledger, fmt.Sprintf("block-%d", i), fmt.Sprintf("anchor-%d", i), fmt.Sprintf("anchor-%d", i+1), 2)
	}
	addRailTrain(t, ledger, "committed", "consist-1")
	addRailTrain(t, ledger, "pending", "consist-pending")
	addRailTrain(t, ledger, "reconsisted", "consist-old")
	addRailTrain(t, ledger, "suspended", "consist-suspend")
	beginRailRoute(t, ledger, "committed", "block-0", "block-1")
	commitRailRoute(t, ledger, "committed")
	pendingTicket := beginRailRoute(t, ledger, "pending", "block-2", "block-3")
	if _, err := ledger.Reconsist("reconsisted", "consist-new-generation"); err != nil {
		t.Fatalf("Reconsist: %v", err)
	}
	beginRailRoute(t, ledger, "suspended", "block-4", "block-5")
	commitRailRoute(t, ledger, "suspended")
	if _, err := ledger.Suspend("suspended"); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	fresh := impl.NewTrainBlockLedger(impl.RailConfig{MaxTrains: 1, MaxBlocks: 1, MaxRoutes: 1, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); !reflect.DeepEqual(got, cfg) {
		t.Fatalf("restored config = %+v, want %+v", got, cfg)
	}
	if err := fresh.Validate(); err != nil {
		t.Fatalf("Validate after restore: %v", err)
	}
	reconsisted, ok := fresh.Train("reconsisted")
	if !ok || reconsisted.Consist != "consist-new-generation" || reconsisted.ConsistGeneration != 2 {
		t.Fatalf("reconsisted train = %+v/%v", reconsisted, ok)
	}
	pending, ok := fresh.Pending("pending")
	if !ok || pending.Token != pendingTicket.Token || pending.ConsistGeneration != 1 || pending.Blocks != 2 {
		t.Fatalf("restored pending = %+v/%v, ticket=%+v", pending, ok, pendingTicket)
	}
	if got := fresh.Order("committed"); !reflect.DeepEqual(got, []string{"block-0", "block-1"}) {
		t.Fatalf("restored committed order = %v", got)
	}
	for _, blockID := range []string{"block-0", "block-1"} {
		if got := fresh.Occupants(blockID); !reflect.DeepEqual(got, []string{"committed"}) {
			t.Fatalf("restored occupants(%s) = %v", blockID, got)
		}
	}
	stats := fresh.Stats()
	if stats.Trains != 4 || stats.Blocks != 6 || stats.Routes != 1 || stats.Occupied != 2 || stats.Reservations != 2 || stats.Releases != 1 {
		t.Fatalf("restored stats = %+v", stats)
	}

	if receipt, err := fresh.CommitRoute("pending"); err != nil || receipt.ConsistGeneration != 1 {
		t.Fatalf("commit restored pending: receipt=%+v err=%v", receipt, err)
	}
	if _, err := fresh.Resume("suspended"); err != nil {
		t.Fatalf("resume restored suspended route: %v", err)
	}
	for blockIndex, trainID := range []string{"committed", "committed", "pending", "pending", "suspended", "suspended"} {
		blockID := fmt.Sprintf("block-%d", blockIndex)
		if got := fresh.Occupants(blockID); !reflect.DeepEqual(got, []string{trainID}) {
			t.Fatalf("after continuation occupants(%s) = %v, want [%s]", blockID, got, trainID)
		}
	}
	stats = fresh.Stats()
	if stats.Routes != 3 || stats.Occupied != 6 || stats.Reservations != 4 || stats.Releases != 1 {
		t.Fatalf("final continued stats = %+v", stats)
	}
	if err := fresh.Validate(); err != nil {
		t.Fatalf("final Validate after restore continuation: %v", err)
	}
}

func TestZZRailGoalScaleFiftyThousand(t *testing.T) {
	if os.Getenv("RAIL_RUN_SCALE") == "" {
		t.Skip("set RAIL_RUN_SCALE=1 to run the 50k acceptance workload")
	}
	const trainCount = 50000
	const blockCount = 50000
	cfg := impl.RailConfig{MaxTrains: trainCount + 16, MaxBlocks: blockCount + 16, MaxRoutes: trainCount + 16, SealBudget: 32}
	ledger := impl.NewTrainBlockLedger(cfg)
	for blockID := 0; blockID < blockCount; blockID++ {
		addRailBlock(t, ledger,
			fmt.Sprintf("block-%05d", blockID),
			fmt.Sprintf("anchor-%05d", blockID),
			fmt.Sprintf("anchor-%05d", blockID+1),
			1,
		)
	}
	for trainID := 0; trainID < trainCount; trainID++ {
		addRailTrain(t, ledger, fmt.Sprintf("train-%05d", trainID), fmt.Sprintf("consist-%05d", trainID))
	}
	routeCount := (blockCount - 32) / 2
	for routeIndex := 0; routeIndex < routeCount; routeIndex++ {
		trainID := fmt.Sprintf("train-%05d", routeIndex)
		first := fmt.Sprintf("block-%05d", 2*routeIndex)
		second := fmt.Sprintf("block-%05d", 2*routeIndex+1)
		beginRailRoute(t, ledger, trainID, first, second)
		commitRailRoute(t, ledger, trainID)
	}
	runtime.GC()
	runtime.GC()
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	rssKiB := zzRailRSSKiB()
	t.Logf("setup memory HeapAlloc=%.2fMiB HeapSys=%.2fMiB Sys=%.2fMiB RSS=%.2fMiB",
		float64(memory.HeapAlloc)/(1<<20), float64(memory.HeapSys)/(1<<20), float64(memory.Sys)/(1<<20), float64(rssKiB)/1024)
	if memory.HeapAlloc > 64<<20 {
		t.Fatalf("HeapAlloc %.2f MiB exceeds 64 MiB", float64(memory.HeapAlloc)/(1<<20))
	}
	if rssKiB > 64*1024 {
		t.Fatalf("VmRSS %.2f MiB exceeds 64 MiB", float64(rssKiB)/1024)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate scale state: %v", err)
	}

	for warm := 0; warm < 100; warm++ {
		_ = ledger.Occupants(fmt.Sprintf("block-%05d", warm%blockCount))
	}
	querySamples := make([]time.Duration, 0, 2000)
	for sample := 0; sample < 2000; sample++ {
		blockID := fmt.Sprintf("block-%05d", sample%blockCount)
		start := time.Now()
		occupants := ledger.Occupants(blockID)
		_ = occupants
		querySamples = append(querySamples, time.Since(start))
	}
	queryP99 := zzRailP99(querySamples)
	t.Logf("Occupants p99=%s max=%s", queryP99, zzRailMax(querySamples))
	if queryP99 > 5*time.Millisecond {
		t.Fatalf("Occupants p99 %s exceeds 5ms", queryP99)
	}
	if got := ledger.Occupants("block-00000"); !reflect.DeepEqual(got, []string{"train-00000"}) {
		t.Fatalf("Occupants block-00000 = %v", got)
	}
	if got := ledger.Occupants("block-49967"); !reflect.DeepEqual(got, []string{"train-24983"}) {
		t.Fatalf("Occupants block-49967 = %v, want train-24983", got)
	}
	if got := ledger.Occupants("block-49968"); len(got) != 0 || len(ledger.Occupants("block-49999")) != 0 {
		t.Fatalf("measurement tail blocks must be free: %v / %v", ledger.Occupants("block-49968"), ledger.Occupants("block-49999"))
	}

	routeSamples := make([]time.Duration, 0, 2000)
	measuredTrainID := "train-49999"
	for warm := 0; warm < 100; warm++ {
		route := []string{
			fmt.Sprintf("block-%05d", blockCount-32),
			fmt.Sprintf("block-%05d", blockCount-31),
			fmt.Sprintf("block-%05d", blockCount-30),
			fmt.Sprintf("block-%05d", blockCount-29),
			fmt.Sprintf("block-%05d", blockCount-28),
			fmt.Sprintf("block-%05d", blockCount-27),
			fmt.Sprintf("block-%05d", blockCount-26),
			fmt.Sprintf("block-%05d", blockCount-25),
			fmt.Sprintf("block-%05d", blockCount-24),
			fmt.Sprintf("block-%05d", blockCount-23),
			fmt.Sprintf("block-%05d", blockCount-22),
			fmt.Sprintf("block-%05d", blockCount-21),
			fmt.Sprintf("block-%05d", blockCount-20),
			fmt.Sprintf("block-%05d", blockCount-19),
			fmt.Sprintf("block-%05d", blockCount-18),
			fmt.Sprintf("block-%05d", blockCount-17),
			fmt.Sprintf("block-%05d", blockCount-16),
			fmt.Sprintf("block-%05d", blockCount-15),
			fmt.Sprintf("block-%05d", blockCount-14),
			fmt.Sprintf("block-%05d", blockCount-13),
			fmt.Sprintf("block-%05d", blockCount-12),
			fmt.Sprintf("block-%05d", blockCount-11),
			fmt.Sprintf("block-%05d", blockCount-10),
			fmt.Sprintf("block-%05d", blockCount-9),
			fmt.Sprintf("block-%05d", blockCount-8),
			fmt.Sprintf("block-%05d", blockCount-7),
			fmt.Sprintf("block-%05d", blockCount-6),
			fmt.Sprintf("block-%05d", blockCount-5),
			fmt.Sprintf("block-%05d", blockCount-4),
			fmt.Sprintf("block-%05d", blockCount-3),
			fmt.Sprintf("block-%05d", blockCount-2),
			fmt.Sprintf("block-%05d", blockCount-1),
		}
		if _, err := ledger.BeginRoute(measuredTrainID, route); err != nil {
			t.Fatalf("warm BeginRoute: %v", err)
		}
		if err := ledger.AbortRoute(measuredTrainID); err != nil {
			t.Fatal(err)
		}
	}
	for sample := 0; sample < 2000; sample++ {
		route := make([]string, 32)
		for offset := 0; offset < 32; offset++ {
			route[offset] = fmt.Sprintf("block-%05d", blockCount-32+offset)
		}
		start := time.Now()
		ticket, err := ledger.BeginRoute(measuredTrainID, route)
		routeSamples = append(routeSamples, time.Since(start))
		if err != nil || ticket.Blocks != 32 {
			t.Fatalf("measured BeginRoute %s: ticket=%+v err=%v", measuredTrainID, ticket, err)
		}
		if err := ledger.AbortRoute(measuredTrainID); err != nil {
			t.Fatal(err)
		}
	}
	routeP99 := zzRailP99(routeSamples)
	t.Logf("BeginRoute(32 blocks) p99=%s max=%s", routeP99, zzRailMax(routeSamples))
	if routeP99 > 5*time.Millisecond {
		t.Fatalf("BeginRoute p99 %s exceeds 5ms", routeP99)
	}

	runtime.GC()
	runtime.ReadMemStats(&memory)
	rssKiB = zzRailRSSKiB()
	t.Logf("final memory HeapAlloc=%.2fMiB HeapSys=%.2fMiB Sys=%.2fMiB RSS=%.2fMiB",
		float64(memory.HeapAlloc)/(1<<20), float64(memory.HeapSys)/(1<<20), float64(memory.Sys)/(1<<20), float64(rssKiB)/1024)
	if memory.HeapAlloc > 64<<20 {
		t.Fatalf("final HeapAlloc %.2f MiB exceeds 64 MiB", float64(memory.HeapAlloc)/(1<<20))
	}
	if rssKiB > 64*1024 {
		t.Fatalf("final VmRSS %.2f MiB exceeds 64 MiB", float64(rssKiB)/1024)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("final Validate: %v", err)
	}
}
