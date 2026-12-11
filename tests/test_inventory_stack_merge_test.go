package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-inventory-stack-merge"
)

func testStackConfig() impl.StackConfig {
	return impl.StackConfig{
		MaxSlots:     8,
		MaxStack:     100,
		MaxItemKinds: 8,
		MaxTotal:     10000,
	}
}

func addInventoryItems(t *testing.T, s *impl.StackInventory, item string, quantity int64) impl.StackResult {
	t.Helper()
	result, err := s.Add(item, quantity)
	if err != nil {
		t.Fatalf("Add(%q, %d) failed: %v", item, quantity, err)
	}
	return result
}

func TestAddCreatesStack(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	result := addInventoryItems(t, s, "ore", 10)
	if result.Item != "ore" || result.Moved != 10 || result.From != -1 || result.To != 0 {
		t.Fatalf("result = %+v, want ten ore moved into slot zero", result)
	}
	slot, ok := s.Slot(0)
	if !ok || slot.Index != 0 || slot.Item != "ore" || slot.Quantity != 10 || slot.Capacity != 100 {
		t.Fatalf("slot = %+v/%v, want ten ore with capacity 100", slot, ok)
	}
	if used := s.Used(); used != 1 {
		t.Fatalf("used = %d, want 1", used)
	}
	if count := s.Count("ore"); count != 10 {
		t.Fatalf("count = %d, want 10", count)
	}
	if total := s.Total(); total != 10 {
		t.Fatalf("total = %d, want 10", total)
	}
	if index, ok := s.Find("ore"); !ok || index != 0 {
		t.Fatalf("find = %d/%v, want slot zero", index, ok)
	}
	if kinds := s.ItemKinds(); len(kinds) != 1 || kinds[0] != "ore" {
		t.Fatalf("kinds = %v, want only ore", kinds)
	}
	if stats := s.Stats(); stats.Used != 1 || stats.Total != 10 {
		t.Fatalf("stats = %+v, want one slot holding ten", stats)
	}
}

func TestConfigureReplacesInventoryBounds(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	cfg := impl.StackConfig{
		MaxSlots:     12,
		MaxStack:     200,
		MaxItemKinds: 12,
		MaxTotal:     20000,
	}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		addInventoryItems(t, s, fmt.Sprintf("item-%02d", i), 1)
	}
	if used := s.Used(); used != 12 {
		t.Fatalf("used = %d, want 12 under the new bounds", used)
	}
	if capacity := s.Capacity(0); capacity != 200 {
		t.Fatalf("capacity = %d, want 200", capacity)
	}
}

func TestAddRejectsInvalidQuantity(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	if _, err := s.Add("", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty item error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.Add("ore", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero quantity error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.Add("ore", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative quantity error = %v, want ErrInvalidArgument", err)
	}
	if used := s.Used(); used != 0 {
		t.Fatalf("used = %d, want no occupied slots", used)
	}
	if stats := s.Stats(); stats.Total != 0 || stats.Rejections != 3 {
		t.Fatalf("stats = %+v, want three rejections and no items", stats)
	}
}

func TestAddFillsExistingStackFirst(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 60)
	result := addInventoryItems(t, s, "ore", 50)
	if result.Moved != 50 || result.To != 1 {
		t.Fatalf("result = %+v, want fifty more ore ending in slot one", result)
	}
	first, _ := s.Slot(0)
	second, ok := s.Slot(1)
	if first.Quantity != 100 || !ok || second.Quantity != 10 {
		t.Fatalf("slots = %+v / %+v, want 100 then 10", first, second)
	}
	if count := s.Count("ore"); count != 110 {
		t.Fatalf("count = %d, want 110", count)
	}
	if used := s.Used(); used != 2 {
		t.Fatalf("used = %d, want 2", used)
	}
}

func TestSplitCreatesNewStack(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 50)
	result, err := s.Split(0, 20)
	if err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	if result.Item != "ore" || result.Moved != 20 || result.From != 0 || result.To != 1 {
		t.Fatalf("result = %+v, want twenty ore moved to slot one", result)
	}
	first, _ := s.Slot(0)
	second, ok := s.Slot(1)
	if first.Quantity != 30 || !ok || second.Quantity != 20 {
		t.Fatalf("slots = %+v / %+v, want 30 then 20", first, second)
	}
	if total := s.Total(); total != 50 {
		t.Fatalf("total = %d, want the original 50", total)
	}
	if stats := s.Stats(); stats.Splits != 1 {
		t.Fatalf("stats = %+v, want one split", stats)
	}
}

func TestMergeMovesBetweenStacks(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 50)
	if _, err := s.Split(0, 20); err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	result, err := s.Merge(1, 0)
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if result.Item != "ore" || result.Moved != 20 || result.From != 1 || result.To != 0 {
		t.Fatalf("result = %+v, want twenty ore merged into slot zero", result)
	}
	first, _ := s.Slot(0)
	if first.Quantity != 50 {
		t.Fatalf("first slot = %+v, want 50", first)
	}
	if _, ok := s.Slot(1); ok {
		t.Fatalf("slot one must be empty after the merge")
	}
	if used := s.Used(); used != 1 {
		t.Fatalf("used = %d, want 1", used)
	}
	if stats := s.Stats(); stats.Merges != 1 {
		t.Fatalf("stats = %+v, want one merge", stats)
	}
}

func TestRemoveDecreasesCount(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 50)
	result, err := s.Remove("ore", 20)
	if err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if result.Moved != 20 {
		t.Fatalf("result = %+v, want twenty removed", result)
	}
	if count := s.Count("ore"); count != 30 {
		t.Fatalf("count = %d, want 30", count)
	}
	if total := s.Total(); total != 30 {
		t.Fatalf("total = %d, want 30", total)
	}
	if _, err := s.Remove("ore", 31); !errors.Is(err, impl.ErrStackShort) {
		t.Fatalf("over remove error = %v, want ErrStackShort", err)
	}
	if count := s.Count("ore"); count != 30 {
		t.Fatalf("count after rejected remove = %d, want 30", count)
	}
}

func TestMergeRejectsDifferentItems(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 10)
	addInventoryItems(t, s, "wood", 10)
	if _, err := s.Merge(0, 1); !errors.Is(err, impl.ErrItemMismatch) {
		t.Fatalf("different item merge error = %v, want ErrItemMismatch", err)
	}
	if first, _ := s.Slot(0); first.Item != "ore" || first.Quantity != 10 {
		t.Fatalf("first = %+v, want the original ore", first)
	}
	if second, _ := s.Slot(1); second.Item != "wood" || second.Quantity != 10 {
		t.Fatalf("second = %+v, want the original wood", second)
	}
}

func TestSplitRejectsInvalidStacks(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 50)
	if _, err := s.Split(0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero split error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.Split(0, 50); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("full split error = %v, want ErrInvalidArgument", err)
	}
	if _, err := s.Split(1, 10); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("empty split error = %v, want ErrSlotEmpty", err)
	}
	if first, _ := s.Slot(0); first.Quantity != 50 {
		t.Fatalf("first = %+v, want the untouched 50", first)
	}
	if used := s.Used(); used != 1 {
		t.Fatalf("used = %d, want 1", used)
	}
}

func TestMoveRejectsOccupiedDestination(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 10)
	addInventoryItems(t, s, "wood", 10)
	if _, err := s.Move(0, 1); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("occupied destination error = %v, want ErrSlotOccupied", err)
	}
	if _, err := s.Move(2, 0); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("empty source error = %v, want ErrSlotEmpty", err)
	}
	if first, _ := s.Slot(0); first.Item != "ore" {
		t.Fatalf("first = %+v, want the untouched ore", first)
	}
	if second, _ := s.Slot(1); second.Item != "wood" {
		t.Fatalf("second = %+v, want the untouched wood", second)
	}
}

func TestAddEnforcesItemKindCap(t *testing.T) {
	cfg := testStackConfig()
	cfg.MaxItemKinds = 2
	s := impl.NewStackInventory(cfg)
	addInventoryItems(t, s, "ore", 10)
	addInventoryItems(t, s, "wood", 10)
	if _, err := s.Add("gem", 10); !errors.Is(err, impl.ErrItemKindCap) {
		t.Fatalf("kind cap error = %v, want ErrItemKindCap", err)
	}
	if count := s.Count("gem"); count != 0 {
		t.Fatalf("gem count = %d, want 0", count)
	}
	if kinds := s.KindCount(); kinds != 2 {
		t.Fatalf("kind count = %d, want 2", kinds)
	}
}

func TestAddEnforcesSlotCapacity(t *testing.T) {
	cfg := testStackConfig()
	cfg.MaxSlots = 1
	cfg.MaxStack = 10
	s := impl.NewStackInventory(cfg)
	addInventoryItems(t, s, "ore", 10)
	if _, err := s.Add("wood", 1); !errors.Is(err, impl.ErrInventoryFull) {
		t.Fatalf("full inventory error = %v, want ErrInventoryFull", err)
	}
	if total := s.Total(); total != 10 {
		t.Fatalf("total = %d, want the original 10", total)
	}
	if count := s.Count("wood"); count != 0 {
		t.Fatalf("wood count = %d, want 0", count)
	}
	if used := s.Used(); used != 1 {
		t.Fatalf("used = %d, want 1", used)
	}
}

func TestSnapshotRestoresStacksAndCapacity(t *testing.T) {
	cfg := testStackConfig()
	cfg.MaxStack = 30
	s := impl.NewStackInventory(cfg)
	addInventoryItems(t, s, "ore", 40)
	slot, err := s.SetCapacity(0, 40)
	if err != nil {
		t.Fatalf("SetCapacity failed: %v", err)
	}
	if slot.Capacity != 40 {
		t.Fatalf("slot = %+v, want capacity 40", slot)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewStackInventory(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	first, ok := restored.Slot(0)
	if !ok || first.Item != "ore" || first.Quantity != 30 || first.Capacity != 40 {
		t.Fatalf("restored first = %+v/%v, want 30 ore with capacity 40", first, ok)
	}
	second, ok := restored.Slot(1)
	if !ok || second.Item != "ore" || second.Quantity != 10 {
		t.Fatalf("restored second = %+v/%v, want the ten ore stack", second, ok)
	}
	if count := restored.Count("ore"); count != 40 {
		t.Fatalf("restored count = %d, want 40", count)
	}
	if _, err := restored.Add("ore", 10); err != nil {
		t.Fatalf("Add after restore failed: %v", err)
	}
	if first, _ := restored.Slot(0); first.Quantity != 40 {
		t.Fatalf("first after restore and add = %+v, want 40", first)
	}
	if _, err := restored.Add("wood", 5); err != nil {
		t.Fatalf("Add of a new kind after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	s := impl.NewStackInventory(testStackConfig())
	addInventoryItems(t, s, "ore", 30)
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := s.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := s.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := s.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if count := s.Count("ore"); count != 30 {
		t.Fatalf("count after rejected restore = %d, want 30", count)
	}
	if slot, ok := s.Slot(0); !ok || slot.Quantity != 30 {
		t.Fatalf("slot after rejected restore = %+v/%v, want the untouched stack", slot, ok)
	}
}

func TestConcurrentDistinctItemsAreIsolated(t *testing.T) {
	cfg := testStackConfig()
	cfg.MaxSlots = 16
	cfg.MaxItemKinds = 16
	s := impl.NewStackInventory(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Add(fmt.Sprintf("item-%02d", i), 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("item %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		if count := s.Count(fmt.Sprintf("item-%02d", i)); count != 10 {
			t.Fatalf("item %d count = %d, want 10", i, count)
		}
	}
	if stats := s.Stats(); stats.Total != int64(workers*10) || stats.Used != workers {
		t.Fatalf("stats = %+v, want %d across %d slots", stats, workers*10, workers)
	}
}
