package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-inventory-slot-compaction"
)

func testInventoryConfig() impl.InventoryConfig {
	return impl.InventoryConfig{
		MaxSlots:      64,
		MaxStack:      9,
		MaxPlayers:    8,
		MoveBudget:    16,
		CompactBudget: 16,
	}
}

func newInventoryCompactor(t *testing.T, cfg impl.InventoryConfig) *impl.InventorySlotCompactor {
	t.Helper()
	return impl.NewInventorySlotCompactor(cfg)
}

func openInventory(t *testing.T, compactor *impl.InventorySlotCompactor, playerID string) {
	t.Helper()
	if err := compactor.Open(playerID); err != nil {
		t.Fatalf("Open(%s): %v", playerID, err)
	}
}

func putItem(t *testing.T, compactor *impl.InventorySlotCompactor, playerID, itemID string, count int) impl.SlotState {
	t.Helper()
	slot, err := compactor.Put(playerID, itemID, count)
	if err != nil {
		t.Fatalf("Put(%s, %s, %d): %v", playerID, itemID, count, err)
	}
	return slot
}

func TestNewInventoryCompactorStartsEmpty(t *testing.T) {
	cfg := testInventoryConfig()
	compactor := newInventoryCompactor(t, cfg)
	if got := compactor.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := compactor.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh compactor", got)
	}
	if got := compactor.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh compactor", got)
	}
	if got := compactor.Slots("alice"); len(got) != 0 {
		t.Fatalf("Slots(alice) = %+v, want no slots", got)
	}
	if got := compactor.Items("alice"); len(got) != 0 {
		t.Fatalf("Items(alice) = %+v, want no items", got)
	}
	if _, ok := compactor.Lookup("alice", "item-a"); ok {
		t.Fatal("Lookup reported an item that was never placed")
	}
	if _, ok := compactor.SlotAt("alice", 0); ok {
		t.Fatal("SlotAt reported a slot in a closed inventory")
	}
	if got := compactor.Occupied("alice"); got != 0 {
		t.Fatalf("Occupied(alice) = %d, want 0", got)
	}
	if got := compactor.FreeSlots("alice"); got != 0 {
		t.Fatalf("FreeSlots(alice) = %d, want 0 before the inventory is open", got)
	}
	stats := compactor.Stats()
	if stats.Players != 0 || stats.Slots != 0 || stats.Items != 0 || stats.Free != 0 || stats.Puts != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty compactor at generation 1", stats)
	}
	openInventory(t, compactor, "alice")
	if got := compactor.Slots("alice"); len(got) != 0 {
		t.Fatalf("Slots(alice) after open = %+v, want no occupied slots", got)
	}
	if got := compactor.FreeSlots("alice"); got != cfg.MaxSlots {
		t.Fatalf("FreeSlots(alice) after open = %d, want %d", got, cfg.MaxSlots)
	}
	first := putItem(t, compactor, "alice", "item-a", 2)
	if first.PlayerID != "alice" || first.Slot != 0 || first.ItemID != "item-a" || first.Count != 2 || first.Revision != 1 {
		t.Fatalf("Put = %+v, want item-a in slot 0 at revision 1", first)
	}
	stored, ok := compactor.Lookup("alice", "item-a")
	if !ok || stored.Slot != 0 || stored.Count != 2 {
		t.Fatalf("Lookup(alice, item-a) = %+v/%v, want slot 0 with two units", stored, ok)
	}
	stats = compactor.Stats()
	if stats.Players != 1 || stats.Slots != 1 || stats.Items != 1 || stats.Free != cfg.MaxSlots-1 || stats.Puts != 1 {
		t.Fatalf("Stats() = %+v, want one occupied slot and one item", stats)
	}
}

func TestConfigureShrinksSlotCapacity(t *testing.T) {
	cfg := testInventoryConfig()
	compactor := newInventoryCompactor(t, cfg)
	openInventory(t, compactor, "alice")
	putItem(t, compactor, "alice", "item-a", 1)
	putItem(t, compactor, "alice", "item-b", 1)
	putItem(t, compactor, "alice", "item-c", 1)
	tight := cfg
	tight.MaxSlots = 2
	if err := compactor.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := compactor.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if _, err := compactor.Put("alice", "item-d", 1); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("Put beyond the configured capacity = %v, want ErrSlotLimit", err)
	}
	if got := compactor.Occupied("alice"); got != 3 {
		t.Fatalf("Occupied(alice) = %d, want the three accepted stacks", got)
	}
	if got := compactor.Slots("alice"); len(got) != 3 {
		t.Fatalf("Slots(alice) = %+v, want three live slots", got)
	}
	if stats := compactor.Stats(); stats.Slots != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three slots and one rejection", stats)
	}
}

func TestConfigureWidensSlotCapacity(t *testing.T) {
	cfg := testInventoryConfig()
	cfg.MaxSlots = 1
	compactor := newInventoryCompactor(t, cfg)
	openInventory(t, compactor, "alice")
	first := putItem(t, compactor, "alice", "item-a", 1)
	if first.Slot != 0 {
		t.Fatalf("first slot = %d, want 0", first.Slot)
	}
	if _, err := compactor.Put("alice", "item-b", 1); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("Put beyond the single slot = %v, want ErrSlotLimit", err)
	}
	wider := cfg
	wider.MaxSlots = 4
	if err := compactor.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := compactor.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	second := putItem(t, compactor, "alice", "item-b", 1)
	if second.Slot != 1 || second.Revision != 2 {
		t.Fatalf("Put after widening = %+v, want slot 1 at revision 2", second)
	}
	if got := compactor.FreeSlots("alice"); got != 2 {
		t.Fatalf("FreeSlots(alice) = %d, want 2 after widening", got)
	}
	stats := compactor.Stats()
	if stats.Slots != 2 || stats.Items != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two items and one rejection", stats)
	}
}

func TestPutStacksAndFillsLowestSlot(t *testing.T) {
	cfg := testInventoryConfig()
	compactor := newInventoryCompactor(t, cfg)
	openInventory(t, compactor, "alice")
	first := putItem(t, compactor, "alice", "item-a", 4)
	second := putItem(t, compactor, "alice", "item-a", 5)
	third := putItem(t, compactor, "alice", "item-a", 1)
	fourth := putItem(t, compactor, "alice", "item-b", 3)
	if first.Slot != 0 || first.Count != 4 || first.Revision != 1 {
		t.Fatalf("first Put = %+v, want slot 0 with four units at revision 1", first)
	}
	if second.Slot != 0 || second.Count != cfg.MaxStack || second.Revision != 2 {
		t.Fatalf("stacking Put = %+v, want slot 0 filled to %d at revision 2", second, cfg.MaxStack)
	}
	if third.Slot != 1 || third.Count != 1 || third.Revision != 3 {
		t.Fatalf("overflow Put = %+v, want a new stack in slot 1", third)
	}
	if fourth.Slot != 2 || fourth.Count != 3 || fourth.Revision != 4 {
		t.Fatalf("second item Put = %+v, want slot 2 with three units", fourth)
	}
	stored, ok := compactor.Lookup("alice", "item-a")
	if !ok || stored.Slot != 0 || stored.Count != cfg.MaxStack {
		t.Fatalf("Lookup(item-a) = %+v/%v, want nine units in slot 0", stored, ok)
	}
	slots := compactor.Slots("alice")
	if len(slots) != 3 || slots[0].Slot != 0 || slots[0].Count != cfg.MaxStack || slots[1].Slot != 1 || slots[1].Count != 1 || slots[2].Slot != 2 {
		t.Fatalf("Slots(alice) = %+v, want slots 0/1/2 in order", slots)
	}
	items := compactor.Items("alice")
	if len(items) != 2 || items[0].ItemID != "item-a" || items[1].ItemID != "item-b" {
		t.Fatalf("Items(alice) = %+v, want item-a then item-b", items)
	}
	if got := compactor.Occupied("alice"); got != 3 {
		t.Fatalf("Occupied(alice) = %d, want 3", got)
	}
	if got := compactor.FreeSlots("alice"); got != cfg.MaxSlots-3 {
		t.Fatalf("FreeSlots(alice) = %d, want %d", got, cfg.MaxSlots-3)
	}
	stats := compactor.Stats()
	if stats.Players != 1 || stats.Slots != 3 || stats.Items != 2 || stats.Puts != 4 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want three stacks of two items", stats)
	}
}

func TestMoveTransfersStackAndClearsSource(t *testing.T) {
	cfg := testInventoryConfig()
	compactor := newInventoryCompactor(t, cfg)
	openInventory(t, compactor, "alice")
	putItem(t, compactor, "alice", "item-a", 5)
	putItem(t, compactor, "alice", "item-b", 2)
	move, err := compactor.Move("alice", 0, 9)
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if move.PlayerID != "alice" || move.From != 0 || move.To != 9 || move.ItemID != "item-a" || move.Count != 5 || move.Merged || move.Revision != 3 {
		t.Fatalf("Move = %+v, want item-a moved to slot 9 at revision 3", move)
	}
	if _, ok := compactor.SlotAt("alice", 0); ok {
		t.Fatal("SlotAt(0) still reports the moved stack")
	}
	destination, ok := compactor.SlotAt("alice", 9)
	if !ok || destination.ItemID != "item-a" || destination.Count != 5 {
		t.Fatalf("SlotAt(9) = %+v/%v, want the moved stack", destination, ok)
	}
	stored, ok := compactor.Lookup("alice", "item-a")
	if !ok || stored.Slot != 9 || stored.Count != 5 {
		t.Fatalf("Lookup(item-a) = %+v/%v, want slot 9", stored, ok)
	}
	slots := compactor.Slots("alice")
	if len(slots) != 2 || slots[0].Slot != 1 || slots[1].Slot != 9 {
		t.Fatalf("Slots(alice) = %+v, want the remaining stacks in slot order", slots)
	}
	if got := compactor.Occupied("alice"); got != 2 {
		t.Fatalf("Occupied(alice) = %d, want 2", got)
	}
	if got := compactor.FreeSlots("alice"); got != cfg.MaxSlots-2 {
		t.Fatalf("FreeSlots(alice) = %d, want %d", got, cfg.MaxSlots-2)
	}
	stats := compactor.Stats()
	if stats.Moves != 1 || stats.Merges != 0 || stats.Slots != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one plain move", stats)
	}
}

func TestMoveMergesIntoMatchingStack(t *testing.T) {
	cfg := testInventoryConfig()
	compactor := newInventoryCompactor(t, cfg)
	openInventory(t, compactor, "alice")
	putItem(t, compactor, "alice", "item-a", 4)
	putItem(t, compactor, "alice", "item-a", 3)
	putItem(t, compactor, "alice", "item-a", 3)
	removed, err := compactor.Remove("alice", "item-a", 1)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if removed.Slot != 0 || removed.Count != 6 || removed.Revision != 4 {
		t.Fatalf("partial Remove = %+v, want six units in slot 0 at revision 4", removed)
	}
	merged, err := compactor.Move("alice", 1, 0)
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if !merged.Merged || merged.From != 1 || merged.To != 0 || merged.Count != cfg.MaxStack || merged.Revision != 5 {
		t.Fatalf("merge Move = %+v, want %d units in slot 0 at revision 5", merged, cfg.MaxStack)
	}
	if _, ok := compactor.SlotAt("alice", 1); ok {
		t.Fatal("SlotAt(1) still reports the merged source")
	}
	if destination, ok := compactor.SlotAt("alice", 0); !ok || destination.ItemID != "item-a" || destination.Count != cfg.MaxStack {
		t.Fatalf("SlotAt(0) after merge = %+v/%v, want a full stack", destination, ok)
	}
	if stored, ok := compactor.Lookup("alice", "item-a"); !ok || stored.Slot != 0 || stored.Count != cfg.MaxStack {
		t.Fatalf("Lookup(item-a) = %+v/%v, want %d units in slot 0", stored, ok, cfg.MaxStack)
	}
	if got := compactor.Items("alice"); len(got) != 1 {
		t.Fatalf("Items(alice) = %+v, want one item after the merge", got)
	}
	overflow := putItem(t, compactor, "alice", "item-a", 1)
	if overflow.Slot != 1 || overflow.Count != 1 || overflow.Revision != 6 {
		t.Fatalf("Put after merge = %+v, want one unit in slot 1 at revision 6", overflow)
	}
	if _, err := compactor.Move("alice", 1, 0); !errors.Is(err, impl.ErrStackLimit) {
		t.Fatalf("Move beyond the stack limit = %v, want ErrStackLimit", err)
	}
	if source, ok := compactor.SlotAt("alice", 1); !ok || source.Count != 1 {
		t.Fatalf("SlotAt(1) after the rejected move = %+v/%v, want the source unit kept", source, ok)
	}
	if destination, ok := compactor.SlotAt("alice", 0); !ok || destination.Count != cfg.MaxStack {
		t.Fatalf("SlotAt(0) after the rejected move = %+v/%v, want the unchanged full stack", destination, ok)
	}
	stats := compactor.Stats()
	if stats.Moves != 1 || stats.Merges != 1 || stats.Puts != 4 || stats.Removed != 1 || stats.Rejected != 1 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want one legal merge, one partial removal and one rejection", stats)
	}
}

func TestSwapExchangesTwoStacks(t *testing.T) {
	compactor := newInventoryCompactor(t, testInventoryConfig())
	openInventory(t, compactor, "alice")
	putItem(t, compactor, "alice", "item-a", 2)
	putItem(t, compactor, "alice", "item-b", 5)
	swap, err := compactor.Swap("alice", 0, 1)
	if err != nil {
		t.Fatalf("Swap: %v", err)
	}
	if swap.PlayerID != "alice" || swap.Revision != 3 {
		t.Fatalf("Swap = %+v, want revision 3", swap)
	}
	if swap.First.Slot != 0 || swap.First.ItemID != "item-b" || swap.First.Count != 5 {
		t.Fatalf("Swap first slot = %+v, want item-b in slot 0", swap.First)
	}
	if swap.Second.Slot != 1 || swap.Second.ItemID != "item-a" || swap.Second.Count != 2 {
		t.Fatalf("Swap second slot = %+v, want item-a in slot 1", swap.Second)
	}
	stored, ok := compactor.Lookup("alice", "item-a")
	if !ok || stored.Slot != 1 || stored.Count != 2 {
		t.Fatalf("Lookup(item-a) after swap = %+v/%v, want slot 1", stored, ok)
	}
	stored, ok = compactor.Lookup("alice", "item-b")
	if !ok || stored.Slot != 0 || stored.Count != 5 {
		t.Fatalf("Lookup(item-b) after swap = %+v/%v, want slot 0", stored, ok)
	}
	slots := compactor.Slots("alice")
	if len(slots) != 2 || slots[0].ItemID != "item-b" || slots[1].ItemID != "item-a" {
		t.Fatalf("Slots(alice) after swap = %+v, want item-b then item-a", slots)
	}
	if stats := compactor.Stats(); stats.Swaps != 1 || stats.Slots != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one swap", stats)
	}
}

func TestOpenRejectsInvalidOrDuplicatePlayer(t *testing.T) {
	cfg := testInventoryConfig()
	cfg.MaxPlayers = 2
	compactor := newInventoryCompactor(t, cfg)
	if err := compactor.Open(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Open with an empty player = %v, want ErrInvalidArgument", err)
	}
	openInventory(t, compactor, "alice")
	if err := compactor.Open("alice"); !errors.Is(err, impl.ErrInventoryExists) {
		t.Fatalf("duplicate Open = %v, want ErrInventoryExists", err)
	}
	openInventory(t, compactor, "bob")
	if err := compactor.Open("carol"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Open beyond the player capacity = %v, want ErrPlayerLimit", err)
	}
	if err := compactor.Close("carol"); !errors.Is(err, impl.ErrInventoryUnknown) {
		t.Fatalf("Close of an unknown inventory = %v, want ErrInventoryUnknown", err)
	}
	if err := compactor.Close("bob"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	openInventory(t, compactor, "carol")
	stats := compactor.Stats()
	if stats.Players != 2 || stats.Slots != 0 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two open inventories and four rejections", stats)
	}
}

func TestPutRejectsInvalidCountOrUnknownInventory(t *testing.T) {
	compactor := newInventoryCompactor(t, testInventoryConfig())
	openInventory(t, compactor, "alice")
	cases := []struct {
		name      string
		playerID  string
		itemID    string
		count     int
		wantError error
	}{
		{"empty player", "", "item-a", 1, impl.ErrInvalidArgument},
		{"empty item", "alice", "", 1, impl.ErrInvalidArgument},
		{"zero count", "alice", "item-a", 0, impl.ErrInvalidArgument},
		{"negative count", "alice", "item-a", -2, impl.ErrInvalidArgument},
		{"unknown inventory", "bob", "item-a", 1, impl.ErrInventoryUnknown},
		{"count above the stack", "alice", "item-a", 10, impl.ErrStackLimit},
	}
	for _, testCase := range cases {
		if _, err := compactor.Put(testCase.playerID, testCase.itemID, testCase.count); !errors.Is(err, testCase.wantError) {
			t.Fatalf("%s = %v, want %v", testCase.name, err, testCase.wantError)
		}
	}
	if got := compactor.Items("alice"); len(got) != 0 {
		t.Fatalf("Items(alice) = %+v, want no items from rejected puts", got)
	}
	if got := compactor.Occupied("alice"); got != 0 {
		t.Fatalf("Occupied(alice) = %d, want 0", got)
	}
	if got := compactor.FreeSlots("alice"); got != testInventoryConfig().MaxSlots {
		t.Fatalf("FreeSlots(alice) = %d, want the whole inventory free", got)
	}
	stats := compactor.Stats()
	if stats.Items != 0 || stats.Slots != 0 || stats.Rejected != 6 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want six rejections and no change", stats)
	}
}

func TestMoveRejectsEmptySourceOrRange(t *testing.T) {
	compactor := newInventoryCompactor(t, testInventoryConfig())
	openInventory(t, compactor, "alice")
	putItem(t, compactor, "alice", "item-a", 1)
	putItem(t, compactor, "alice", "item-b", 1)
	if _, err := compactor.Move("alice", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Move onto the same slot = %v, want ErrInvalidArgument", err)
	}
	if _, err := compactor.Move("alice", -1, 0); !errors.Is(err, impl.ErrSlotRange) {
		t.Fatalf("Move from a negative slot = %v, want ErrSlotRange", err)
	}
	if _, err := compactor.Move("alice", 0, 99); !errors.Is(err, impl.ErrSlotRange) {
		t.Fatalf("Move to an out of range slot = %v, want ErrSlotRange", err)
	}
	if _, err := compactor.Move("alice", 5, 0); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("Move from an empty slot = %v, want ErrSlotEmpty", err)
	}
	if _, err := compactor.Move("alice", 0, 1); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("Move onto a different item = %v, want ErrSlotOccupied", err)
	}
	if _, err := compactor.Move("bob", 0, 1); !errors.Is(err, impl.ErrInventoryUnknown) {
		t.Fatalf("Move in an unknown inventory = %v, want ErrInventoryUnknown", err)
	}
	slots := compactor.Slots("alice")
	if len(slots) != 2 || slots[0].ItemID != "item-a" || slots[1].ItemID != "item-b" {
		t.Fatalf("Slots(alice) after rejected moves = %+v, want the original layout", slots)
	}
	stats := compactor.Stats()
	if stats.Moves != 0 || stats.Rejected != 6 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want six rejections and no move", stats)
	}
}

func TestSlotCapacityStopsNewStacks(t *testing.T) {
	cfg := testInventoryConfig()
	cfg.MaxSlots = 3
	cfg.MaxStack = 5
	compactor := newInventoryCompactor(t, cfg)
	openInventory(t, compactor, "alice")
	putItem(t, compactor, "alice", "item-a", 2)
	putItem(t, compactor, "alice", "item-b", 1)
	putItem(t, compactor, "alice", "item-c", 1)
	if _, err := compactor.Put("alice", "item-d", 1); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("Put with no free slot = %v, want ErrSlotLimit", err)
	}
	removed, err := compactor.Remove("alice", "item-b", 1)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if removed.Slot != 1 || removed.Count != 0 || removed.Revision != 4 {
		t.Fatalf("Remove = %+v, want slot 1 emptied at revision 4", removed)
	}
	replacement := putItem(t, compactor, "alice", "item-d", 1)
	if replacement.Slot != 1 || replacement.Revision != 5 {
		t.Fatalf("Put after Remove = %+v, want the freed slot reused at revision 5", replacement)
	}
	if _, ok := compactor.Lookup("alice", "item-b"); ok {
		t.Fatal("Lookup(item-b) still reports the removed item")
	}
	if stored, ok := compactor.Lookup("alice", "item-d"); !ok || stored.Slot != 1 {
		t.Fatalf("Lookup(item-d) = %+v/%v, want slot 1", stored, ok)
	}
	if got := compactor.Occupied("alice"); got != 3 {
		t.Fatalf("Occupied(alice) = %d, want the full inventory", got)
	}
	if got := compactor.FreeSlots("alice"); got != 0 {
		t.Fatalf("FreeSlots(alice) = %d, want 0", got)
	}
	stats := compactor.Stats()
	if stats.Removed != 1 || stats.Rejected != 1 || stats.Slots != 3 {
		t.Fatalf("Stats() = %+v, want one removal and one rejection", stats)
	}
}

func TestCompactStaysWithinReclaimBudget(t *testing.T) {
	cfg := testInventoryConfig()
	cfg.MaxSlots = 100
	cfg.CompactBudget = 16
	compactor := newInventoryCompactor(t, cfg)
	openInventory(t, compactor, "alice")
	for i := 0; i < 40; i++ {
		putItem(t, compactor, "alice", fmt.Sprintf("item-%02d", i), 1)
	}
	for i := 0; i < 40; i += 2 {
		if _, err := compactor.Remove("alice", fmt.Sprintf("item-%02d", i), 1); err != nil {
			t.Fatalf("Remove(item-%02d): %v", i, err)
		}
	}
	total := 0
	rounds := 0
	last := impl.CompactionReport{}
	for rounds < 8 {
		report, err := compactor.Compact("alice")
		if err != nil {
			t.Fatalf("Compact round %d: %v", rounds, err)
		}
		if report.PlayerID != "alice" {
			t.Fatalf("Compact round %d player = %q, want alice", rounds, report.PlayerID)
		}
		if report.Reclaimed > cfg.CompactBudget {
			t.Fatalf("Compact round %d reclaimed %d slots, want at most %d", rounds, report.Reclaimed, cfg.CompactBudget)
		}
		if report.ItemsMoved > cfg.CompactBudget {
			t.Fatalf("Compact round %d moved %d stacks, want at most %d", rounds, report.ItemsMoved, cfg.CompactBudget)
		}
		if report.BudgetLeft != cfg.CompactBudget-report.Reclaimed {
			t.Fatalf("Compact round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.CompactBudget-report.Reclaimed)
		}
		total += report.Reclaimed
		last = report
		rounds++
		if report.Done {
			break
		}
	}
	if total != 20 {
		t.Fatalf("reclaimed %d slots over %d passes, want all 20", total, rounds)
	}
	if rounds < 2 {
		t.Fatalf("20 empty slots were reclaimed in %d pass(es), want at least 2 bounded passes", rounds)
	}
	if !last.Done || last.SlotsAfter != 20 {
		t.Fatalf("final Compact = %+v, want a finished pass with 20 slots", last)
	}
	slots := compactor.Slots("alice")
	if len(slots) != 20 {
		t.Fatalf("Slots(alice) has %d entries, want 20 after compaction", len(slots))
	}
	for i, slot := range slots {
		if slot.Slot != i {
			t.Fatalf("slot %d = %+v, want contiguous slots starting at 0", i, slot)
		}
	}
	if stored, ok := compactor.Lookup("alice", "item-01"); !ok || stored.Slot != 0 {
		t.Fatalf("Lookup(item-01) after compaction = %+v/%v, want slot 0", stored, ok)
	}
	if stored, ok := compactor.Lookup("alice", "item-39"); !ok || stored.Slot != 19 {
		t.Fatalf("Lookup(item-39) after compaction = %+v/%v, want slot 19", stored, ok)
	}
	if _, ok := compactor.Lookup("alice", "item-00"); ok {
		t.Fatal("Lookup(item-00) still reports a removed item")
	}
	if got := compactor.FreeSlots("alice"); got != 80 {
		t.Fatalf("FreeSlots(alice) = %d, want 80", got)
	}
	if stats := compactor.Stats(); stats.Reclaimed != 20 || stats.Slots != 20 {
		t.Fatalf("Stats() = %+v, want 20 reclaimed slots", stats)
	}
}

func TestSnapshotRoundTripKeepsSlotsAndIndex(t *testing.T) {
	compactor := newInventoryCompactor(t, testInventoryConfig())
	openInventory(t, compactor, "alice")
	openInventory(t, compactor, "bob")
	putItem(t, compactor, "alice", "item-a", 4)
	putItem(t, compactor, "alice", "item-a", 5)
	putItem(t, compactor, "alice", "item-b", 1)
	putItem(t, compactor, "bob", "item-c", 2)
	data, err := compactor.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewInventorySlotCompactor(impl.InventoryConfig{
		MaxSlots:      8,
		MaxStack:      9,
		MaxPlayers:    4,
		MoveBudget:    4,
		CompactBudget: 2,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	if got := fresh.Generation(); got != compactor.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, compactor.Generation())
	}
	slots := fresh.Slots("alice")
	if len(slots) != 2 || slots[0].Slot != 0 || slots[0].Count != 9 || slots[1].Slot != 1 || slots[1].ItemID != "item-b" {
		t.Fatalf("Slots(alice) after restore = %+v, want the two original stacks", slots)
	}
	if stored, ok := fresh.Lookup("alice", "item-a"); !ok || stored.Slot != 0 || stored.Count != 9 {
		t.Fatalf("Lookup(alice, item-a) after restore = %+v/%v, want slot 0", stored, ok)
	}
	if stored, ok := fresh.Lookup("bob", "item-c"); !ok || stored.Slot != 0 || stored.Count != 2 {
		t.Fatalf("Lookup(bob, item-c) after restore = %+v/%v, want slot 0", stored, ok)
	}
	if got := fresh.Occupied("alice"); got != 2 {
		t.Fatalf("Occupied(alice) after restore = %d, want 2", got)
	}
	if got := fresh.FreeSlots("alice"); got != 6 {
		t.Fatalf("FreeSlots(alice) after restore = %d, want 6", got)
	}
	move, err := fresh.Move("alice", 0, 5)
	if err != nil {
		t.Fatalf("Move after restore: %v", err)
	}
	if move.To != 5 || move.Count != 9 || move.Revision != 5 {
		t.Fatalf("Move after restore = %+v, want nine units in slot 5 at revision 5", move)
	}
	added := putItem(t, fresh, "alice", "item-c", 2)
	if added.Slot != 0 || added.Count != 2 || added.Revision != 6 {
		t.Fatalf("Put after restore = %+v, want slot 0 reused at revision 6", added)
	}
	removed, err := fresh.Remove("alice", "item-b", 1)
	if err != nil {
		t.Fatalf("Remove after restore: %v", err)
	}
	if removed.Slot != 1 || removed.Count != 0 || removed.Revision != 7 {
		t.Fatalf("Remove after restore = %+v, want slot 1 emptied at revision 7", removed)
	}
	stats := fresh.Stats()
	if stats.Players != 2 || stats.Slots != 3 || stats.Items != 2 || stats.Revision != 7 {
		t.Fatalf("Stats() after restore = %+v, want two inventories and three occupied slots", stats)
	}
}

func TestSnapshotRejectsUnreadablePayload(t *testing.T) {
	compactor := newInventoryCompactor(t, testInventoryConfig())
	openInventory(t, compactor, "alice")
	putItem(t, compactor, "alice", "item-a", 3)
	good, err := compactor.Snapshot()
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
		if err := compactor.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if stored, ok := compactor.Lookup("alice", "item-a"); !ok || stored.Slot != 0 || stored.Count != 3 {
			t.Fatalf("Lookup after rejected payload %d = %+v/%v, want the live stack", i, stored, ok)
		}
		if got := compactor.Slots("alice"); len(got) != 1 {
			t.Fatalf("Slots(alice) after rejected payload %d = %+v, want one slot", i, got)
		}
	}
	stats := compactor.Stats()
	if stats.Players != 1 || stats.Slots != 1 || stats.Items != 1 || stats.Rejected != 0 || stats.Revision != 1 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live inventory untouched", stats)
	}
	added := putItem(t, compactor, "alice", "item-b", 1)
	if added.Slot != 1 || added.Revision != 2 {
		t.Fatalf("Put after rejected payloads = %+v, want slot 1 at revision 2", added)
	}
}

func TestParallelPutsForSeparateInventories(t *testing.T) {
	cfg := testInventoryConfig()
	cfg.MaxPlayers = 16
	compactor := newInventoryCompactor(t, cfg)
	for i := 0; i < 6; i++ {
		openInventory(t, compactor, fmt.Sprintf("player-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%d", index)
			if _, err := compactor.Put(playerID, fmt.Sprintf("item-%d", index), 1); err != nil {
				failures <- fmt.Errorf("Put(%s): %w", playerID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel put: %v", err)
	}
	for i := 0; i < 6; i++ {
		playerID := fmt.Sprintf("player-%d", i)
		stored, ok := compactor.Lookup(playerID, fmt.Sprintf("item-%d", i))
		if !ok || stored.Slot != 0 || stored.Count != 1 {
			t.Fatalf("Lookup(%s) = %+v/%v, want one unit in slot 0", playerID, stored, ok)
		}
		if got := compactor.Occupied(playerID); got != 1 {
			t.Fatalf("Occupied(%s) = %d, want 1", playerID, got)
		}
	}
	stats := compactor.Stats()
	if stats.Players != 6 || stats.Slots != 6 || stats.Items != 6 || stats.Puts != 6 || stats.Rejected != 0 || stats.Free != 6*(cfg.MaxSlots-1) {
		t.Fatalf("Stats() = %+v, want six independent inventories", stats)
	}
}
