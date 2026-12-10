package verify

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-inventory-slot-compaction"
)

func errorsIs(err, target error) bool { return errors.Is(err, target) }

func zzRSSBytes() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				value, _ := strconv.ParseUint(fields[1], 10, 64)
				return value * 1024
			}
		}
	}
	return 0
}

func zzP99(values []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(float64(len(sorted))*0.99+0.999) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

type zzModelStack struct {
	itemID string
	count  int
}

type zzModel struct {
	maxSlots int
	maxStack int
	players  map[string]map[int]zzModelStack
}

func newZZModel(maxSlots, maxStack int, players []string) *zzModel {
	m := &zzModel{maxSlots: maxSlots, maxStack: maxStack, players: make(map[string]map[int]zzModelStack)}
	for _, player := range players {
		m.players[player] = make(map[int]zzModelStack)
	}
	return m
}

func zzModelFindMerge(m *zzModel, player, item string, count int) int {
	best := -1
	for slot, stack := range m.players[player] {
		if stack.itemID == item && stack.count+count <= m.maxStack && (best < 0 || slot < best) {
			best = slot
		}
	}
	return best
}

func (m *zzModel) lowestFree(player string) int {
	for slot := 0; slot < m.maxSlots; slot++ {
		if _, ok := m.players[player][slot]; !ok {
			return slot
		}
	}
	return -1
}

func (m *zzModel) lowestItemSlot(player, item string) int {
	best := -1
	for slot, stack := range m.players[player] {
		if stack.itemID == item && (best < 0 || slot < best) {
			best = slot
		}
	}
	return best
}

func zzCheckInvariants(t *testing.T, c *impl.InventorySlotCompactor, m *zzModel, player string) {
	t.Helper()
	gotSlots := c.Slots(player)
	wantSlots := m.players[player]
	if len(gotSlots) != len(wantSlots) {
		t.Fatalf("%s Slots len=%d want %d: %+v", player, len(gotSlots), len(wantSlots), gotSlots)
	}
	seen := make(map[int]bool)
	for i, state := range gotSlots {
		if i > 0 && state.Slot <= gotSlots[i-1].Slot {
			t.Fatalf("%s Slots not ascending/unique: %+v", player, gotSlots)
		}
		if seen[state.Slot] {
			t.Fatalf("%s duplicate slot %d", player, state.Slot)
		}
		seen[state.Slot] = true
		want, ok := wantSlots[state.Slot]
		if !ok {
			t.Fatalf("%s SlotAt %d unexpected %+v", player, state.Slot, state)
		}
		if state.ItemID != want.itemID || state.Count != want.count || state.PlayerID != player {
			t.Fatalf("%s slot %d = %+v want %+v", player, state.Slot, state, want)
		}
		if state.Count <= 0 || state.Count > m.maxStack {
			t.Fatalf("%s slot %d bad count %d", player, state.Slot, state.Count)
		}
		if direct, ok := c.SlotAt(player, state.Slot); !ok || direct != state {
			t.Fatalf("%s SlotAt(%d)=%+v,%v want %+v", player, state.Slot, direct, ok, state)
		}
	}
	for slot, want := range wantSlots {
		state, ok := c.SlotAt(player, slot)
		if !ok || state.ItemID != want.itemID || state.Count != want.count {
			t.Fatalf("%s SlotAt(%d)=%+v,%v want %+v", player, slot, state, ok, want)
		}
	}
	seenItems := make(map[string]struct{})
	for _, stack := range wantSlots {
		seenItems[stack.itemID] = struct{}{}
	}
	for item := range seenItems {
		slot := m.lowestItemSlot(player, item)
		want := wantSlots[slot]
		got, ok := c.Lookup(player, item)
		if !ok || got.Slot != slot || got.Count != want.count || got.PlayerID != player || got.ItemID != item {
			t.Fatalf("%s Lookup(%s)=%+v,%v want slot %d count %d", player, item, got, ok, slot, want.count)
		}
	}
	gotItems := c.Items(player)
	if len(gotItems) != len(seenItems) {
		t.Fatalf("%s Items len=%d want %d: %+v", player, len(gotItems), len(seenItems), gotItems)
	}
	for i, view := range gotItems {
		if i > 0 && view.ItemID <= gotItems[i-1].ItemID {
			t.Fatalf("%s Items not sorted: %+v", player, gotItems)
		}
		slot := m.lowestItemSlot(player, view.ItemID)
		want := wantSlots[slot]
		if view.Slot != slot || view.Count != want.count {
			t.Fatalf("%s ItemView %+v mismatch want slot %d count %d", player, view, slot, want.count)
		}
	}
	if got := c.Occupied(player); got != len(wantSlots) {
		t.Fatalf("%s Occupied=%d want %d", player, got, len(wantSlots))
	}
	if got := c.FreeSlots(player); got != m.maxSlots-len(wantSlots) {
		t.Fatalf("%s Free=%d want %d", player, got, m.maxSlots-len(wantSlots))
	}
}

func TestZZConcurrentSameSourceExactlyOnce(t *testing.T) {
	cfg := impl.InventoryConfig{MaxSlots: 100000, MaxStack: 99, MaxPlayers: 1, MoveBudget: 32, CompactBudget: 32}
	c := impl.NewInventorySlotCompactor(cfg)
	if err := c.Open("p"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put("p", "unique", 1); err != nil {
		t.Fatal(err)
	}
	const n = 128
	start := make(chan struct{})
	var wg sync.WaitGroup
	var success atomic.Int64
	var rejected atomic.Int64
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			target := 1 + (i % 99998)
			_, err := c.Move("p", 0, target)
			if err == nil {
				success.Add(1)
			} else {
				rejected.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if success.Load() != 1 || rejected.Load() != int64(n-1) {
		t.Fatalf("success=%d rejected=%d want 1/%d", success.Load(), rejected.Load(), n-1)
	}
	slots := c.Slots("p")
	if len(slots) != 1 || slots[0].ItemID != "unique" || slots[0].Count != 1 {
		t.Fatalf("slots after fan-out = %+v", slots)
	}
	stats := c.Stats()
	if stats.Moves != 1 || stats.Rejected != int64(n-1) || stats.Slots != 1 {
		t.Fatalf("stats=%+v", stats)
	}
}

func TestZZRandomModelWalk(t *testing.T) {
	players := []string{"p0", "p1", "p2"}
	cfg := impl.InventoryConfig{MaxSlots: 24, MaxStack: 5, MaxPlayers: 4, MoveBudget: 8, CompactBudget: 4}
	c := impl.NewInventorySlotCompactor(cfg)
	for _, player := range players {
		if err := c.Open(player); err != nil {
			t.Fatal(err)
		}
	}
	model := newZZModel(cfg.MaxSlots, cfg.MaxStack, players)
	rng := rand.New(rand.NewSource(20261210))
	items := []string{"a", "b", "c"}

	for step := 0; step < 1200; step++ {
		player := players[rng.Intn(len(players))]
		switch rng.Intn(100) {
		case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20:
			item := items[rng.Intn(len(items))]
			count := rng.Intn(8) + 1
			_, err := c.Put(player, item, count)
			if count > cfg.MaxStack {
				if !strings.Contains(err.Error(), "stack limit") {
					t.Fatalf("step %d Put(%s,%s,%d) err=%v want stack limit", step, player, item, count, err)
				}
				continue
			}
			mergeSlot := zzModelFindMerge(model, player, item, count)
			if mergeSlot >= 0 {
				if err != nil {
					t.Fatalf("step %d legal merge Put: %v", step, err)
				}
				stack := model.players[player][mergeSlot]
				stack.count += count
				model.players[player][mergeSlot] = stack
			} else {
				freeSlot := model.lowestFree(player)
				if freeSlot < 0 {
					if !errorsIs(err, impl.ErrSlotLimit) {
						t.Fatalf("step %d full Put err=%v want slot limit", step, err)
					}
					continue
				}
				if err != nil {
					t.Fatalf("step %d legal new Put: %v", step, err)
				}
				model.players[player][freeSlot] = zzModelStack{itemID: item, count: count}
			}
		case 21, 22, 23, 24, 25, 26, 27, 28, 29, 30:
			item := items[rng.Intn(len(items))]
			slot := model.lowestItemSlot(player, item)
			if slot < 0 {
				_, err := c.Remove(player, item, 1)
				if err == nil {
					t.Fatalf("Remove missing %s/%s succeeded", player, item)
				}
				break
			}
			stack := model.players[player][slot]
			count := rng.Intn(stack.count + 2)
			_, err := c.Remove(player, item, count)
			if count <= 0 || count > stack.count {
				if err == nil {
					t.Fatalf("Remove over count %d from %d succeeded", count, stack.count)
				}
			} else if err != nil {
				t.Fatalf("Remove: %v", err)
			} else if count == stack.count {
				delete(model.players[player], slot)
			} else {
				stack.count -= count
				model.players[player][slot] = stack
			}
		case 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55:
			from := rng.Intn(cfg.MaxSlots+3) - 1
			to := rng.Intn(cfg.MaxSlots+3) - 1
			_, err := c.Move(player, from, to)
			if from < 0 || from >= cfg.MaxSlots || to < 0 || to >= cfg.MaxSlots {
				if err == nil {
					t.Fatalf("Move OOR %d->%d succeeded", from, to)
				}
				break
			}
			if from == to {
				if err == nil {
					t.Fatalf("Move same slot succeeded")
				}
				break
			}
			source, sourceOK := model.players[player][from]
			if !sourceOK {
				if err == nil {
					t.Fatalf("Move empty source %d succeeded", from)
				}
				break
			}
			target, targetOK := model.players[player][to]
			if targetOK && target.itemID != source.itemID {
				if err == nil {
					t.Fatalf("Move different item succeeded")
				}
				break
			}
			if targetOK && source.count+target.count > cfg.MaxStack {
				if err == nil {
					t.Fatalf("Move overflow %d+%d succeeded", source.count, target.count)
				}
				break
			}
			if err != nil {
				t.Fatalf("legal Move %d->%d: %v", from, to, err)
			}
			delete(model.players[player], from)
			if targetOK {
				target.count += source.count
				model.players[player][to] = target
			} else {
				model.players[player][to] = source
			}
		case 56, 57, 58, 59, 60, 61, 62, 63, 64, 65:
			a := rng.Intn(cfg.MaxSlots)
			b := rng.Intn(cfg.MaxSlots)
			_, err := c.Swap(player, a, b)
			if a == b || len(model.players[player]) == 0 {
				if err == nil && a == b {
					t.Fatalf("Swap same slot succeeded")
				}
				break
			}
			_, aOK := model.players[player][a]
			_, bOK := model.players[player][b]
			if !aOK || !bOK {
				if err == nil {
					t.Fatalf("Swap empty %d/%d succeeded", a, b)
				}
				break
			}
			if err != nil {
				t.Fatalf("Swap %d/%d: %v", a, b, err)
			}
			model.players[player][a], model.players[player][b] = model.players[player][b], model.players[player][a]
		case 66, 67, 68, 69, 70, 71, 72, 73, 74, 75:
			report, err := c.Compact(player)
			if err != nil {
				t.Fatalf("Compact: %v", err)
			}
			if report.Reclaimed > cfg.CompactBudget || report.ItemsMoved > cfg.CompactBudget {
				t.Fatalf("compact budget violation %+v", report)
			}
			zzModelCompact(model, player, cfg.CompactBudget)
		case 76, 77, 78, 79:
			data, err := c.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Restore(data); err != nil {
				t.Fatalf("self restore: %v", err)
			}
		}
		if step%50 == 0 {
			for _, player := range players {
				zzCheckInvariants(t, c, model, player)
			}
		}
	}
	for _, player := range players {
		for rounds := 0; rounds < 100; rounds++ {
			report, err := c.Compact(player)
			if err != nil {
				t.Fatal(err)
			}
			zzModelCompact(model, player, cfg.CompactBudget)
			if report.Done {
				break
			}
		}
		zzCheckInvariants(t, c, model, player)
	}
	if _, err := c.CompactAll(); err != nil {
		t.Fatal(err)
	}
	for _, player := range players {
		zzCheckInvariants(t, c, model, player)
	}
}

func zzModelCompact(m *zzModel, player string, budget int) {
	slots := m.players[player]
	write := 0
	reclaimed := 0
	completed := true
	for read := 0; read < m.maxSlots; read++ {
		stack, ok := slots[read]
		if !ok {
			continue
		}
		if write != read {
			delete(slots, read)
			slots[write] = stack
			reclaimed++
			write++
			if reclaimed >= budget {
				if read < m.maxSlots-1 {
					completed = false
				}
				break
			}
		} else {
			write++
		}
	}
	_ = completed
}

func zzBuildMovePerf() *impl.InventorySlotCompactor {
	cfg := impl.InventoryConfig{MaxSlots: 100000, MaxStack: 99, MaxPlayers: 1, MoveBudget: 32, CompactBudget: 32}
	c := impl.NewInventorySlotCompactor(cfg)
	if err := c.Open("p"); err != nil {
		panic(err)
	}
	for i := 0; i < 50000; i++ {
		if _, err := c.Put("p", fmt.Sprintf("item-%05d", i), 1); err != nil {
			panic(err)
		}
	}
	return c
}

func TestZZGoalPerformance100k(t *testing.T) {
	c := zzBuildMovePerf()
	runtime.GC()
	runtime.GC()
	t.Logf("move setup VmRSS=%.2fMiB", float64(zzRSSBytes())/1048576)
	if rss := zzRSSBytes(); rss > 128*1024*1024 {
		t.Fatalf("RSS=%d exceeds 128MiB", rss)
	}

	for i := 0; i < 30; i++ {
		if i%2 == 0 {
			if _, err := c.Move("p", 0, 99999); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := c.Move("p", 99999, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	times := make([]time.Duration, 0, 300)
	for i := 0; i < 300; i++ {
		start := time.Now()
		if i%2 == 0 {
			_, err := c.Move("p", 0, 99999)
			if err != nil {
				t.Fatal(err)
			}
		} else {
			_, err := c.Move("p", 99999, 0)
			if err != nil {
				t.Fatal(err)
			}
		}
		times = append(times, time.Since(start))
	}
	p99 := zzP99(times)
	t.Logf("Move 100k p99=%s max=%s", p99, times[len(times)-1])
	if p99 > 5*time.Millisecond {
		t.Fatalf("Move p99=%s exceeds 5ms", p99)
	}
	if got := c.Slots("p"); len(got) != 50000 {
		t.Fatalf("occupied after moves=%d want 50000", len(got))
	}

	ccfg := impl.InventoryConfig{MaxSlots: 100000, MaxStack: 99, MaxPlayers: 1, MoveBudget: 32, CompactBudget: 32}
	cc := impl.NewInventorySlotCompactor(ccfg)
	if err := cc.Open("p"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50000; i++ {
		if _, err := cc.Put("p", fmt.Sprintf("compact-%05d", i), 1); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 50000; i += 2 {
		if _, err := cc.Remove("p", fmt.Sprintf("compact-%05d", i), 1); err != nil {
			t.Fatal(err)
		}
	}
	compactTimes := make([]time.Duration, 0, 300)
	for i := 0; i < 300; i++ {
		start := time.Now()
		report, err := cc.Compact("p")
		elapsed := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if report.Reclaimed != 32 || report.ItemsMoved != 32 || report.BudgetLeft != 0 || report.Done {
			t.Fatalf("compact round %d report=%+v", i, report)
		}
		compactTimes = append(compactTimes, elapsed)
	}
	cp99 := zzP99(compactTimes)
	t.Logf("Compact bounded 100k p99=%s max=%s inspectedLast=%d", cp99, compactTimes[len(compactTimes)-1], cc.Stats().Examined)
	if cp99 > 5*time.Millisecond {
		t.Fatalf("Compact p99=%s exceeds 5ms", cp99)
	}

	// A full-table no-op pass must still stay far below the latency budget.
	clean := impl.NewInventorySlotCompactor(ccfg)
	if err := clean.Open("p"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 32; i++ {
		if _, err := clean.Put("p", fmt.Sprintf("far-%02d", i), 1); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 32; i++ {
		if _, err := clean.Move("p", i, 99900+i); err != nil {
			t.Fatal(err)
		}
	}
	var scanTimes []time.Duration
	for i := 0; i < 100; i++ {
		start := time.Now()
		report, err := clean.Compact("p")
		elapsed := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			t.Logf("worst-gap compact inspected=%d reclaimed=%d took=%s", report.SlotsInspected, report.Reclaimed, elapsed)
		}
		scanTimes = append(scanTimes, elapsed)
	}
	sp99 := zzP99(scanTimes)
	t.Logf("Compact full-scan 100k p99=%s max=%s", sp99, scanTimes[0])
	if sp99 > 5*time.Millisecond {
		t.Fatalf("full scan compact p99=%s exceeds 5ms", sp99)
	}
	runtime.GC()
	runtime.GC()
	t.Logf("final VmRSS=%.2fMiB", float64(zzRSSBytes())/1048576)
	if rss := zzRSSBytes(); rss > 128*1024*1024 {
		t.Fatalf("final RSS=%d exceeds 128MiB", rss)
	}
}

func BenchmarkZZMoveAlternating100k(b *testing.B) {
	c := zzBuildMovePerf()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			if _, err := c.Move("p", 0, 99999); err != nil {
				b.Fatal(err)
			}
		} else {
			if _, err := c.Move("p", 99999, 0); err != nil {
				b.Fatal(err)
			}
		}
	}
}
