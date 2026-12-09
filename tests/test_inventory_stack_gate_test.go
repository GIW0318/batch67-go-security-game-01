package task

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-12"
)

// opResult is one concurrent operation's outcome. Each goroutine writes only
// its own index, so the slice needs no additional synchronization.
type opResult struct {
	err     error
	slot    int
	elapsed time.Duration
}

func testConfig(slots int) impl.InventoryConfig {
	return impl.InventoryConfig{SlotCount: slots}
}

func itemSpec(id string, maxStack int) impl.ItemSpec {
	return impl.ItemSpec{ID: id, MaxStack: maxStack}
}

func stackOf(itemID string, count int, owner string, expireTick uint64) impl.Stack {
	return impl.Stack{ItemID: itemID, Count: count, BindOwner: owner, ExpireTick: expireTick}
}

func newGate(t *testing.T, slots int) *impl.InventoryStackGate {
	t.Helper()
	gate, err := impl.NewInventoryStackGate(testConfig(slots))
	if err != nil {
		t.Fatalf("NewInventoryStackGate(SlotCount=%d) failed: %v", slots, err)
	}
	if gate == nil {
		t.Fatal("NewInventoryStackGate returned nil without an error")
	}
	return gate
}

func mustRegister(t *testing.T, gate *impl.InventoryStackGate, id string, maxStack int) {
	t.Helper()
	if err := gate.RegisterItem(itemSpec(id, maxStack)); err != nil {
		t.Fatalf("RegisterItem(%q, MaxStack=%d) failed: %v", id, maxStack, err)
	}
}

func mustPut(t *testing.T, gate *impl.InventoryStackGate, slot int, stack impl.Stack) {
	t.Helper()
	if err := gate.PutStack(slot, stack); err != nil {
		t.Fatalf("PutStack(slot=%d, stack=%+v) failed: %v", slot, stack, err)
	}
}

func mustAdd(t *testing.T, gate *impl.InventoryStackGate, itemID string, count int, owner string, expireTick, tick uint64) []int {
	t.Helper()
	slots, err := gate.AddItem(itemID, count, owner, expireTick, tick)
	if err != nil {
		t.Fatalf("AddItem(%q, count=%d, owner=%q, expire=%d, tick=%d) failed: %v", itemID, count, owner, expireTick, tick, err)
	}
	return slots
}

func mustSplit(t *testing.T, gate *impl.InventoryStackGate, slot, count int) int {
	t.Helper()
	newSlot, err := gate.SplitStack(slot, count)
	if err != nil {
		t.Fatalf("SplitStack(slot=%d, count=%d) failed: %v", slot, count, err)
	}
	return newSlot
}

func mustMerge(t *testing.T, gate *impl.InventoryStackGate, fromSlot, toSlot int, tick uint64) {
	t.Helper()
	if err := gate.MergeStacks(fromSlot, toSlot, tick); err != nil {
		t.Fatalf("MergeStacks(from=%d, to=%d, tick=%d) failed: %v", fromSlot, toSlot, tick, err)
	}
}

func mustMergeItem(t *testing.T, gate *impl.InventoryStackGate, itemID string, tick uint64) int {
	t.Helper()
	freed, err := gate.MergeItem(itemID, tick)
	if err != nil {
		t.Fatalf("MergeItem(%q, tick=%d) failed: %v", itemID, tick, err)
	}
	return freed
}

func mustStackAt(t *testing.T, gate *impl.InventoryStackGate, slot int) impl.Stack {
	t.Helper()
	stack, err := gate.StackAt(slot)
	if err != nil {
		t.Fatalf("StackAt(%d) failed: %v", slot, err)
	}
	return stack
}

func assertStack(t *testing.T, gate *impl.InventoryStackGate, slot int, want impl.Stack) {
	t.Helper()
	got := mustStackAt(t, gate, slot)
	if got != want {
		t.Fatalf("StackAt(%d) = %+v, want %+v", slot, got, want)
	}
}

func assertSlotEmpty(t *testing.T, gate *impl.InventoryStackGate, slot int) {
	t.Helper()
	if _, err := gate.StackAt(slot); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("StackAt(%d) error = %v, want %v", slot, err, impl.ErrSlotEmpty)
	}
}

func sumStacks(t *testing.T, gate *impl.InventoryStackGate) int {
	t.Helper()
	total := 0
	for _, view := range gate.Slots() {
		if view.Occupied {
			total += view.Stack.Count
		}
	}
	return total
}

func p99Of(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := len(sorted) * 99 / 100
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

// TestConfigDefaultsAndLimits covers constructor normalization only: a zero
// slot count picks the documented default and the hard ceiling is accepted
// unchanged. It is independent of the item registry and the slot table.
func TestConfigDefaultsAndLimits(t *testing.T) {
	gate := newGate(t, 0)
	if got := gate.Config().SlotCount; got != impl.DefaultSlotCount {
		t.Fatalf("default SlotCount = %d, want %d", got, impl.DefaultSlotCount)
	}
	maxed, err := impl.NewInventoryStackGate(testConfig(impl.MaxSlotCount))
	if err != nil {
		t.Fatalf("NewInventoryStackGate(MaxSlotCount) failed: %v", err)
	}
	if maxed == nil {
		t.Fatal("NewInventoryStackGate(MaxSlotCount) returned nil without an error")
	}
	if got := maxed.Config().SlotCount; got != impl.MaxSlotCount {
		t.Fatalf("max SlotCount = %d, want %d", got, impl.MaxSlotCount)
	}
}

// TestConfigRejectsInvalidSlotCount covers the negative and above-ceiling
// constructor branches plus the smallest legal backpack.
func TestConfigRejectsInvalidSlotCount(t *testing.T) {
	for _, slots := range []int{-1, impl.MaxSlotCount + 1} {
		if _, err := impl.NewInventoryStackGate(testConfig(slots)); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("SlotCount=%d error = %v, want %v", slots, err, impl.ErrInvalidConfig)
		}
	}
	one, err := impl.NewInventoryStackGate(testConfig(1))
	if err != nil {
		t.Fatalf("NewInventoryStackGate(SlotCount=1) failed: %v", err)
	}
	if one == nil || one.Config().SlotCount != 1 {
		t.Fatalf("one-slot gate = %+v, want SlotCount 1", one)
	}
}

// TestRegisterItemValidatesSpecAndDuplicates covers every registry validation
// branch (empty identity, zero and oversized stack limits, duplicate IDs) and
// the successful lookup path.
func TestRegisterItemValidatesSpecAndDuplicates(t *testing.T) {
	gate := newGate(t, 8)
	cases := []struct {
		name string
		spec impl.ItemSpec
		want error
	}{
		{"empty id", itemSpec("", 16), impl.ErrInvalidItem},
		{"zero stack", itemSpec("ore", 0), impl.ErrInvalidItem},
		{"negative stack", itemSpec("ore", -1), impl.ErrInvalidItem},
		{"stack above ceiling", itemSpec("ore", impl.MaxStackCap+1), impl.ErrInvalidItem},
	}
	for _, tc := range cases {
		if err := gate.RegisterItem(tc.spec); !errors.Is(err, tc.want) {
			t.Fatalf("%s: error = %v, want %v", tc.name, err, tc.want)
		}
	}
	mustRegister(t, gate, "ore", 64)
	if err := gate.RegisterItem(itemSpec("ore", 128)); !errors.Is(err, impl.ErrDuplicateItem) {
		t.Fatalf("duplicate error = %v, want %v", err, impl.ErrDuplicateItem)
	}
	spec, ok := gate.Item("ore")
	if !ok || spec != itemSpec("ore", 64) {
		t.Fatalf("Item(ore) = %+v, %v, want the first registration", spec, ok)
	}
	if _, ok := gate.Item("missing"); ok {
		t.Fatal("Item(missing) reported a definition")
	}
	if got := gate.ItemCount(); got != 1 {
		t.Fatalf("ItemCount() = %d, want 1", got)
	}
}

// TestRegisterItemEnforcesKindCap covers registry exhaustion at the hard kind
// ceiling and the single rejected overflow without touching slots.
func TestRegisterItemEnforcesKindCap(t *testing.T) {
	gate := newGate(t, 8)
	for i := 0; i < impl.MaxItemKinds; i++ {
		mustRegister(t, gate, fmt.Sprintf("kind-%03d", i), 1)
	}
	if err := gate.RegisterItem(itemSpec("kind-overflow", 1)); !errors.Is(err, impl.ErrItemLimit) {
		t.Fatalf("overflow registration error = %v, want %v", err, impl.ErrItemLimit)
	}
	if got := gate.ItemCount(); got != impl.MaxItemKinds {
		t.Fatalf("ItemCount() = %d, want %d", got, impl.MaxItemKinds)
	}
	stats := gate.Stats()
	if stats.ItemsRegistered != impl.MaxItemKinds || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want %d registered and one rejection", stats, impl.MaxItemKinds)
	}
}

// TestAddItemRejectsUnknownItemAndBadQuantity covers the identifier and
// quantity guards before any slot is inspected.
func TestAddItemRejectsUnknownItemAndBadQuantity(t *testing.T) {
	gate := newGate(t, 4)
	mustRegister(t, gate, "ore", 64)
	if _, err := gate.AddItem("ghost", 1, "", 0, 0); !errors.Is(err, impl.ErrUnknownItem) {
		t.Fatalf("unknown item error = %v, want %v", err, impl.ErrUnknownItem)
	}
	if _, err := gate.AddItem("ore", 0, "", 0, 0); !errors.Is(err, impl.ErrInvalidQuantity) {
		t.Fatalf("zero quantity error = %v, want %v", err, impl.ErrInvalidQuantity)
	}
	if _, err := gate.AddItem("ore", -3, "", 0, 0); !errors.Is(err, impl.ErrInvalidQuantity) {
		t.Fatalf("negative quantity error = %v, want %v", err, impl.ErrInvalidQuantity)
	}
	if got := gate.TotalCount("ore"); got != 0 {
		t.Fatalf("TotalCount(ore) = %d, want 0", got)
	}
	if got := gate.OccupiedSlots(); got != 0 {
		t.Fatalf("OccupiedSlots() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Rejected != 3 || stats.Accepted != 1 {
		t.Fatalf("stats = %+v, want three rejections after one registration", stats)
	}
}

// TestAddItemCreatesStacksWithinLimitAndReportsSlots covers chunking one add
// into multiple stacks at the item limit and the sorted touched-slot report.
func TestAddItemCreatesStacksWithinLimitAndReportsSlots(t *testing.T) {
	gate := newGate(t, 8)
	mustRegister(t, gate, "ore", 64)
	slots := mustAdd(t, gate, "ore", 100, "", 0, 0)
	if !reflect.DeepEqual(slots, []int{0, 1}) {
		t.Fatalf("touched slots = %v, want [0 1]", slots)
	}
	assertStack(t, gate, 0, stackOf("ore", 64, "", 0))
	assertStack(t, gate, 1, stackOf("ore", 36, "", 0))
	if got := gate.TotalCount("ore"); got != 100 {
		t.Fatalf("TotalCount(ore) = %d, want 100", got)
	}
	if occupied, free := gate.OccupiedSlots(), gate.FreeSlots(); occupied != 2 || free != 6 {
		t.Fatalf("occupancy = %d/%d, want 2 occupied and 6 free", occupied, free)
	}

	slots = mustAdd(t, gate, "ore", 30, "", 0, 0)
	if !reflect.DeepEqual(slots, []int{1, 2}) {
		t.Fatalf("second touched slots = %v, want [1 2]", slots)
	}
	assertStack(t, gate, 1, stackOf("ore", 64, "", 0))
	assertStack(t, gate, 2, stackOf("ore", 2, "", 0))
	if got := gate.TotalCount("ore"); got != 130 {
		t.Fatalf("TotalCount(ore) = %d, want 130", got)
	}
}

// TestAddItemFillsCompatibleStacksInSlotOrder covers the deterministic fill
// order: partial stacks are topped up by ascending slot before any new slot is
// opened, and new stacks use the lowest free slot.
func TestAddItemFillsCompatibleStacksInSlotOrder(t *testing.T) {
	gate := newGate(t, 6)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 50, "", 0))
	mustPut(t, gate, 3, stackOf("ore", 40, "", 0))

	slots := mustAdd(t, gate, "ore", 20, "", 0, 0)
	if !reflect.DeepEqual(slots, []int{0, 3}) {
		t.Fatalf("touched slots = %v, want the two existing stacks in order [0 3]", slots)
	}
	assertStack(t, gate, 0, stackOf("ore", 64, "", 0))
	assertStack(t, gate, 3, stackOf("ore", 46, "", 0))
	assertSlotEmpty(t, gate, 1)

	slots = mustAdd(t, gate, "ore", 30, "", 0, 0)
	if !reflect.DeepEqual(slots, []int{1, 3}) {
		t.Fatalf("second touched slots = %v, want [1 3]", slots)
	}
	assertStack(t, gate, 3, stackOf("ore", 64, "", 0))
	assertStack(t, gate, 1, stackOf("ore", 12, "", 0))
	assertSlotEmpty(t, gate, 2)
}

// TestAddItemSeparatesIncompatibleBindingAndExpiry covers the rule that adding
// never reuses a stack with a different owner or expiry, and that an already
// expired request is rejected without mutation.
func TestAddItemSeparatesIncompatibleBindingAndExpiry(t *testing.T) {
	gate := newGate(t, 8)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 10, "", 10))

	slots := mustAdd(t, gate, "ore", 5, "alice", 10, 1)
	if !reflect.DeepEqual(slots, []int{1}) {
		t.Fatalf("bound add slots = %v, want [1]", slots)
	}
	assertStack(t, gate, 1, stackOf("ore", 5, "alice", 10))

	slots = mustAdd(t, gate, "ore", 5, "", 20, 1)
	if !reflect.DeepEqual(slots, []int{2}) {
		t.Fatalf("different-expiry add slots = %v, want [2]", slots)
	}
	assertStack(t, gate, 2, stackOf("ore", 5, "", 20))

	if _, err := gate.AddItem("ore", 5, "", 10, 10); !errors.Is(err, impl.ErrExpiredStack) {
		t.Fatalf("expired add error = %v, want %v", err, impl.ErrExpiredStack)
	}
	if got := gate.TotalCount("ore"); got != 20 {
		t.Fatalf("TotalCount(ore) = %d, want 20 after the rejected expired add", got)
	}

	slots = mustAdd(t, gate, "ore", 5, "", 10, 9)
	if !reflect.DeepEqual(slots, []int{0}) {
		t.Fatalf("pre-expiry add slots = %v, want [0]", slots)
	}
	assertStack(t, gate, 0, stackOf("ore", 15, "", 10))
}

// TestAddItemRejectsAtomicallyWhenBagFull covers all-or-nothing placement when
// the remaining capacity is short even though individual stacks have room.
func TestAddItemRejectsAtomicallyWhenBagFull(t *testing.T) {
	gate := newGate(t, 2)
	mustRegister(t, gate, "ore", 10)
	mustPut(t, gate, 0, stackOf("ore", 8, "", 0))
	mustPut(t, gate, 1, stackOf("ore", 7, "", 0))

	if _, err := gate.AddItem("ore", 10, "", 0, 0); !errors.Is(err, impl.ErrBagFull) {
		t.Fatalf("oversized add error = %v, want %v", err, impl.ErrBagFull)
	}
	assertStack(t, gate, 0, stackOf("ore", 8, "", 0))
	assertStack(t, gate, 1, stackOf("ore", 7, "", 0))
	if got := gate.TotalCount("ore"); got != 15 {
		t.Fatalf("TotalCount(ore) = %d, want 15 after the rejected add", got)
	}

	slots := mustAdd(t, gate, "ore", 5, "", 0, 0)
	if !reflect.DeepEqual(slots, []int{0, 1}) {
		t.Fatalf("exact-fit add slots = %v, want [0 1]", slots)
	}
	assertStack(t, gate, 0, stackOf("ore", 10, "", 0))
	assertStack(t, gate, 1, stackOf("ore", 10, "", 0))

	if _, err := gate.AddItem("ore", 1, "", 0, 0); !errors.Is(err, impl.ErrBagFull) {
		t.Fatalf("full-bag add error = %v, want %v", err, impl.ErrBagFull)
	}
	if got := gate.Stats().Rejected; got != 2 {
		t.Fatalf("Rejected = %d, want 2", got)
	}
}

// TestPutStackValidatesSlotAndStack covers the deterministic layout loader's
// range, occupancy, item, and quantity guards plus a successful placement.
func TestPutStackValidatesSlotAndStack(t *testing.T) {
	gate := newGate(t, 4)
	mustRegister(t, gate, "ore", 10)

	if err := gate.PutStack(-1, stackOf("ore", 1, "", 0)); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("negative slot error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
	if err := gate.PutStack(4, stackOf("ore", 1, "", 0)); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("large slot error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
	if err := gate.PutStack(0, stackOf("ghost", 1, "", 0)); !errors.Is(err, impl.ErrUnknownItem) {
		t.Fatalf("unknown item error = %v, want %v", err, impl.ErrUnknownItem)
	}
	if err := gate.PutStack(0, stackOf("ore", 0, "", 0)); !errors.Is(err, impl.ErrInvalidStack) {
		t.Fatalf("zero count error = %v, want %v", err, impl.ErrInvalidStack)
	}
	if err := gate.PutStack(0, stackOf("ore", 11, "", 0)); !errors.Is(err, impl.ErrInvalidStack) {
		t.Fatalf("over-limit count error = %v, want %v", err, impl.ErrInvalidStack)
	}

	want := stackOf("ore", 10, "bob", 5)
	mustPut(t, gate, 0, want)
	assertStack(t, gate, 0, want)
	if err := gate.PutStack(0, stackOf("ore", 1, "", 0)); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("occupied slot error = %v, want %v", err, impl.ErrSlotOccupied)
	}
}

// TestStackAtValidatesRangeAndEmpty covers the read accessor's range and empty
// branches independently of any mutation.
func TestStackAtValidatesRangeAndEmpty(t *testing.T) {
	gate := newGate(t, 3)
	mustRegister(t, gate, "ore", 10)
	if _, err := gate.StackAt(-1); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("negative slot error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
	if _, err := gate.StackAt(3); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("large slot error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
	if _, err := gate.StackAt(1); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("empty slot error = %v, want %v", err, impl.ErrSlotEmpty)
	}
	want := stackOf("ore", 4, "bob", 9)
	mustPut(t, gate, 1, want)
	if got := mustStackAt(t, gate, 1); got != want {
		t.Fatalf("StackAt(1) = %+v, want %+v", got, want)
	}
}

// TestSplitStackRejectsBadQuantityAndWholeStack covers the quantity guards:
// zero, negative, oversized, and a split that would empty the source stack.
func TestSplitStackRejectsBadQuantityAndWholeStack(t *testing.T) {
	gate := newGate(t, 8)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 10, "", 0))

	for _, count := range []int{0, -2, 10, 11} {
		if _, err := gate.SplitStack(0, count); !errors.Is(err, impl.ErrInvalidQuantity) {
			t.Fatalf("split count=%d error = %v, want %v", count, err, impl.ErrInvalidQuantity)
		}
	}
	first := mustSplit(t, gate, 0, 3)
	if first != 1 {
		t.Fatalf("first split slot = %d, want lowest free slot 1", first)
	}
	assertStack(t, gate, 0, stackOf("ore", 7, "", 0))
	assertStack(t, gate, 1, stackOf("ore", 3, "", 0))

	second := mustSplit(t, gate, 0, 6)
	if second != 2 {
		t.Fatalf("second split slot = %d, want lowest free slot 2", second)
	}
	assertStack(t, gate, 0, stackOf("ore", 1, "", 0))
	assertStack(t, gate, 2, stackOf("ore", 6, "", 0))

	if _, err := gate.SplitStack(0, 1); !errors.Is(err, impl.ErrInvalidQuantity) {
		t.Fatalf("whole remainder split error = %v, want %v", err, impl.ErrInvalidQuantity)
	}
	if got := gate.TotalCount("ore"); got != 10 {
		t.Fatalf("TotalCount(ore) = %d, want 10", got)
	}
}

// TestSplitStackRequiresFreeSlot covers capacity pressure: a split needs one
// empty slot and must not shrink the source when the backpack is full.
func TestSplitStackRequiresFreeSlot(t *testing.T) {
	gate := newGate(t, 1)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 10, "", 0))
	if _, err := gate.SplitStack(0, 3); !errors.Is(err, impl.ErrBagFull) {
		t.Fatalf("split without a free slot error = %v, want %v", err, impl.ErrBagFull)
	}
	assertStack(t, gate, 0, stackOf("ore", 10, "", 0))
	if occupied, free := gate.OccupiedSlots(), gate.FreeSlots(); occupied != 1 || free != 0 {
		t.Fatalf("occupancy = %d/%d, want 1 occupied and 0 free", occupied, free)
	}
}

// TestSplitStackUsesLowestFreeSlotAndPreservesFields covers slot allocation and
// the binding/expiry carry-over of the split-off stack.
func TestSplitStackUsesLowestFreeSlotAndPreservesFields(t *testing.T) {
	gate := newGate(t, 8)
	mustRegister(t, gate, "ore", 64)
	mustRegister(t, gate, "gem", 1)
	mustPut(t, gate, 0, stackOf("ore", 20, "bob", 50))
	mustPut(t, gate, 2, stackOf("gem", 1, "", 0))

	first := mustSplit(t, gate, 0, 7)
	if first != 1 {
		t.Fatalf("split slot = %d, want lowest free slot 1", first)
	}
	assertStack(t, gate, 0, stackOf("ore", 13, "bob", 50))
	assertStack(t, gate, 1, stackOf("ore", 7, "bob", 50))

	second := mustSplit(t, gate, 0, 5)
	if second != 3 {
		t.Fatalf("second split slot = %d, want lowest free slot 3", second)
	}
	assertStack(t, gate, 0, stackOf("ore", 8, "bob", 50))
	assertStack(t, gate, 3, stackOf("ore", 5, "bob", 50))
	assertStack(t, gate, 2, stackOf("gem", 1, "", 0))
	if got := gate.TotalCount("ore"); got != 20 {
		t.Fatalf("TotalCount(ore) = %d, want 20", got)
	}
}

// TestSplitStackRejectsOutOfRangeAndEmpty covers the range and occupancy guards
// in precedence order.
func TestSplitStackRejectsOutOfRangeAndEmpty(t *testing.T) {
	gate := newGate(t, 3)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 5, "", 0))

	if _, err := gate.SplitStack(1, 1); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("empty source error = %v, want %v", err, impl.ErrSlotEmpty)
	}
	if _, err := gate.SplitStack(-1, 1); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("negative slot error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
	if _, err := gate.SplitStack(3, 1); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("large slot error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
}

// TestMergeStacksRejectsInvalidSlots covers same-slot, range, and empty-slot
// rejections before any compatibility work.
func TestMergeStacksRejectsInvalidSlots(t *testing.T) {
	gate := newGate(t, 4)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 5, "", 0))
	mustPut(t, gate, 1, stackOf("ore", 5, "", 0))

	if err := gate.MergeStacks(0, 0, 0); !errors.Is(err, impl.ErrSameSlot) {
		t.Fatalf("same slot error = %v, want %v", err, impl.ErrSameSlot)
	}
	if err := gate.MergeStacks(-1, 0, 0); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("negative source error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
	if err := gate.MergeStacks(0, 4, 0); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("large target error = %v, want %v", err, impl.ErrSlotOutOfRange)
	}
	if err := gate.MergeStacks(2, 0, 0); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("empty source error = %v, want %v", err, impl.ErrSlotEmpty)
	}
	if err := gate.MergeStacks(0, 3, 0); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("empty target error = %v, want %v", err, impl.ErrSlotEmpty)
	}
	assertStack(t, gate, 0, stackOf("ore", 5, "", 0))
	assertStack(t, gate, 1, stackOf("ore", 5, "", 0))
}

// TestMergeStacksRejectsItemBindingOrExpiryMismatch covers all three
// compatibility dimensions and confirms rejected merges do not mutate either
// stack.
func TestMergeStacksRejectsItemBindingOrExpiryMismatch(t *testing.T) {
	gate := newGate(t, 6)
	mustRegister(t, gate, "ore", 128)
	mustRegister(t, gate, "gem", 128)
	mustPut(t, gate, 0, stackOf("ore", 5, "", 0))
	mustPut(t, gate, 1, stackOf("ore", 5, "alice", 0))
	mustPut(t, gate, 2, stackOf("ore", 5, "", 10))
	mustPut(t, gate, 3, stackOf("gem", 5, "", 0))

	for _, from := range []int{1, 2, 3} {
		if err := gate.MergeStacks(from, 0, 0); !errors.Is(err, impl.ErrIncompatibleStack) {
			t.Fatalf("merge from slot %d error = %v, want %v", from, err, impl.ErrIncompatibleStack)
		}
	}
	assertStack(t, gate, 0, stackOf("ore", 5, "", 0))
	assertStack(t, gate, 1, stackOf("ore", 5, "alice", 0))
	assertStack(t, gate, 2, stackOf("ore", 5, "", 10))
	assertStack(t, gate, 3, stackOf("gem", 5, "", 0))
	if got := gate.TotalCount("ore"); got != 15 {
		t.Fatalf("TotalCount(ore) = %d, want 15", got)
	}
}

// TestMergeStacksRejectsExpiredAtBoundary covers the expiry comparison at the
// exact boundary and the never-expiring zero sentinel.
func TestMergeStacksRejectsExpiredAtBoundary(t *testing.T) {
	gate := newGate(t, 6)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 5, "", 10))
	mustPut(t, gate, 1, stackOf("ore", 5, "", 10))
	mustMerge(t, gate, 1, 0, 9)
	assertStack(t, gate, 0, stackOf("ore", 10, "", 10))

	mustPut(t, gate, 2, stackOf("ore", 5, "", 20))
	mustPut(t, gate, 3, stackOf("ore", 5, "", 20))
	if err := gate.MergeStacks(3, 2, 20); !errors.Is(err, impl.ErrExpiredStack) {
		t.Fatalf("boundary expiry error = %v, want %v", err, impl.ErrExpiredStack)
	}
	assertStack(t, gate, 2, stackOf("ore", 5, "", 20))
	assertStack(t, gate, 3, stackOf("ore", 5, "", 20))

	mustPut(t, gate, 4, stackOf("ore", 5, "", 0))
	mustPut(t, gate, 5, stackOf("ore", 5, "", 0))
	mustMerge(t, gate, 5, 4, 1<<62)
	assertStack(t, gate, 4, stackOf("ore", 10, "", 0))
}

// TestMergeStacksRespectsStackCap covers the exact cap and one-over cases. The
// cap belongs to the item definition and may not be raised for any reason.
func TestMergeStacksRespectsStackCap(t *testing.T) {
	gate := newGate(t, 6)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 100, "", 0))
	mustPut(t, gate, 1, stackOf("ore", 28, "", 0))
	mustMerge(t, gate, 1, 0, 0)
	assertStack(t, gate, 0, stackOf("ore", 128, "", 0))
	assertSlotEmpty(t, gate, 1)

	mustPut(t, gate, 2, stackOf("ore", 128, "", 0))
	mustPut(t, gate, 3, stackOf("ore", 1, "", 0))
	if err := gate.MergeStacks(3, 2, 0); !errors.Is(err, impl.ErrStackLimit) {
		t.Fatalf("overflow merge error = %v, want %v", err, impl.ErrStackLimit)
	}
	assertStack(t, gate, 2, stackOf("ore", 128, "", 0))
	assertStack(t, gate, 3, stackOf("ore", 1, "", 0))
}

// TestMergeStacksFreesSourceAndUpdatesStats covers the successful commit and
// the merge counter without touching binding or expiry.
func TestMergeStacksFreesSourceAndUpdatesStats(t *testing.T) {
	gate := newGate(t, 4)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 10, "", 0))
	mustPut(t, gate, 1, stackOf("ore", 20, "", 0))
	mustMerge(t, gate, 1, 0, 0)
	assertStack(t, gate, 0, stackOf("ore", 30, "", 0))
	assertSlotEmpty(t, gate, 1)
	if got := gate.OccupiedSlots(); got != 1 {
		t.Fatalf("OccupiedSlots() = %d, want 1", got)
	}
	if got := gate.TotalCount("ore"); got != 30 {
		t.Fatalf("TotalCount(ore) = %d, want 30", got)
	}
	stats := gate.Stats()
	if stats.Merges != 1 || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want one merge and no rejection", stats)
	}
}

// TestMergeItemCompactsInSlotOrder covers deterministic compaction: ascending
// source order, lowest earlier compatible target with room, and whole-stack
// only merges that leave overflow and incompatible stacks in place.
func TestMergeItemCompactsInSlotOrder(t *testing.T) {
	gate := newGate(t, 10)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 1, stackOf("ore", 100, "", 0))
	mustPut(t, gate, 2, stackOf("ore", 20, "", 0))
	mustPut(t, gate, 3, stackOf("ore", 20, "", 0))
	mustPut(t, gate, 4, stackOf("ore", 10, "alice", 0))
	mustPut(t, gate, 5, stackOf("ore", 10, "", 5))

	freed := mustMergeItem(t, gate, "ore", 0)
	if freed != 1 {
		t.Fatalf("first compaction freed = %d, want 1", freed)
	}
	assertStack(t, gate, 1, stackOf("ore", 120, "", 0))
	assertSlotEmpty(t, gate, 2)
	assertStack(t, gate, 3, stackOf("ore", 20, "", 0))
	assertStack(t, gate, 4, stackOf("ore", 10, "alice", 0))
	assertStack(t, gate, 5, stackOf("ore", 10, "", 5))

	freed = mustMergeItem(t, gate, "ore", 10)
	if freed != 0 {
		t.Fatalf("second compaction freed = %d, want 0", freed)
	}
	assertStack(t, gate, 1, stackOf("ore", 120, "", 0))
	assertStack(t, gate, 3, stackOf("ore", 20, "", 0))
	if _, err := gate.MergeItem("ghost", 0); !errors.Is(err, impl.ErrUnknownItem) {
		t.Fatalf("unknown item compaction error = %v, want %v", err, impl.ErrUnknownItem)
	}
}

// TestStatsTrackAcceptedRejectedAndOccupancy covers the counter contract with
// one example of every successful mutation and one rejection.
func TestStatsTrackAcceptedRejectedAndOccupancy(t *testing.T) {
	gate := newGate(t, 4)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 10, "", 0))
	mustAdd(t, gate, "ore", 5, "", 0, 0)
	mustSplit(t, gate, 0, 3)
	mustMerge(t, gate, 1, 0, 0)
	if _, err := gate.AddItem("ghost", 1, "", 0, 0); !errors.Is(err, impl.ErrUnknownItem) {
		t.Fatalf("unknown item error = %v, want %v", err, impl.ErrUnknownItem)
	}
	stats := gate.Stats()
	if stats.Accepted != 5 || stats.Rejected != 1 {
		t.Fatalf("accepted/rejected = %d/%d, want 5/1", stats.Accepted, stats.Rejected)
	}
	if stats.Additions != 1 || stats.Splits != 1 || stats.Merges != 1 || stats.ItemsRegistered != 1 {
		t.Fatalf("operation counters = %+v, want one of each", stats)
	}
	if stats.OccupiedSlots != 1 || stats.FreeSlots != 3 {
		t.Fatalf("occupancy = %d/%d, want 1 occupied and 3 free", stats.OccupiedSlots, stats.FreeSlots)
	}
	assertStack(t, gate, 0, stackOf("ore", 15, "", 0))
}

// TestSnapshotRoundTripRestoresRegistryLayoutAndStats covers a full snapshot,
// unrelated mutations, and a restore that rewinds the registry and slots. A
// second gate registers the same items in reverse order to prove the
// fingerprint is order-independent.
func TestSnapshotRoundTripRestoresRegistryLayoutAndStats(t *testing.T) {
	gate := newGate(t, 8)
	mustRegister(t, gate, "ore", 64)
	mustRegister(t, gate, "gem", 32)
	mustPut(t, gate, 0, stackOf("ore", 10, "alice", 7))
	mustPut(t, gate, 3, stackOf("gem", 5, "", 0))
	mustAdd(t, gate, "ore", 3, "", 0, 0)

	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	if len(snapshot) == 0 {
		t.Fatal("Snapshot() returned an empty payload")
	}
	if got := gate.SnapshotGeneration(); got != 1 {
		t.Fatalf("SnapshotGeneration() = %d, want 1", got)
	}
	beforeSlots := gate.Slots()

	mustAdd(t, gate, "gem", 5, "", 0, 0)
	mustSplit(t, gate, 0, 2)
	mustRegister(t, gate, "dust", 4)
	if gate.ItemCount() != 3 {
		t.Fatalf("ItemCount() = %d before restore, want 3", gate.ItemCount())
	}

	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if !reflect.DeepEqual(gate.Slots(), beforeSlots) {
		t.Fatalf("restored slots = %+v, want %+v", gate.Slots(), beforeSlots)
	}
	if got := gate.ItemCount(); got != 2 {
		t.Fatalf("ItemCount() after restore = %d, want 2", got)
	}
	if _, ok := gate.Item("dust"); ok {
		t.Fatal("restore kept an item registered after the snapshot")
	}
	if got := gate.TotalCount("ore"); got != 13 {
		t.Fatalf("TotalCount(ore) after restore = %d, want 13", got)
	}
	if got := gate.TotalCount("gem"); got != 5 {
		t.Fatalf("TotalCount(gem) after restore = %d, want 5", got)
	}
	if got := gate.SnapshotGeneration(); got < 2 {
		t.Fatalf("SnapshotGeneration() after restore = %d, want at least 2", got)
	}
	if got := gate.Stats().SnapshotRestores; got != 1 {
		t.Fatalf("SnapshotRestores = %d, want 1", got)
	}

	fresh := newGate(t, 8)
	mustRegister(t, fresh, "gem", 32)
	mustRegister(t, fresh, "ore", 64)
	if err := fresh.Restore(snapshot); err != nil {
		t.Fatalf("Restore() into a fresh gate with the same registry failed: %v", err)
	}
	if !reflect.DeepEqual(fresh.Slots(), beforeSlots) {
		t.Fatalf("fresh restored slots = %+v, want %+v", fresh.Slots(), beforeSlots)
	}
}

// TestSnapshotRejectsCorruptionAtomically covers malformed, truncated, and
// checksum-damaged payloads. Every failure must leave the mutated layout,
// item registry, and snapshot generation untouched.
func TestSnapshotRejectsCorruptionAtomically(t *testing.T) {
	gate := newGate(t, 8)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 10, "", 0))
	mustAdd(t, gate, "ore", 5, "", 0, 0)
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	if len(snapshot) < 2 {
		t.Fatalf("snapshot is too short to corrupt: %d bytes", len(snapshot))
	}

	mustSplit(t, gate, 0, 5)
	mustAdd(t, gate, "ore", 3, "", 0, 0)
	mutatedSlots := gate.Slots()
	mutatedTotal := gate.TotalCount("ore")
	mutatedGeneration := gate.SnapshotGeneration()

	flipped := append([]byte(nil), snapshot...)
	flipped[len(flipped)-1] ^= 0xff
	badPayloads := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		snapshot[:len(snapshot)/2],
		flipped,
	}
	for i, payload := range badPayloads {
		err := gate.Restore(payload)
		if !errors.Is(err, impl.ErrBadSnapshot) && !errors.Is(err, impl.ErrSnapshotChecksum) {
			t.Fatalf("payload %d error = %v, want bad snapshot or checksum", i, err)
		}
		if !reflect.DeepEqual(gate.Slots(), mutatedSlots) {
			t.Fatalf("payload %d changed slots after a failed restore", i)
		}
		if got := gate.TotalCount("ore"); got != mutatedTotal {
			t.Fatalf("payload %d total = %d, want %d", i, got, mutatedTotal)
		}
		if got := gate.SnapshotGeneration(); got != mutatedGeneration {
			t.Fatalf("payload %d generation = %d, want %d", i, got, mutatedGeneration)
		}
	}
	if got := gate.Stats().SnapshotFailures; got != uint64(len(badPayloads)) {
		t.Fatalf("SnapshotFailures = %d, want %d", got, len(badPayloads))
	}
}

// TestSnapshotRejectsConfigRegistryAndStaleGeneration covers the three policy
// rejections: a different slot count, a different item registry, and an older
// generation than the gate already reached.
func TestSnapshotRejectsConfigRegistryAndStaleGeneration(t *testing.T) {
	gate := newGate(t, 8)
	mustRegister(t, gate, "ore", 64)
	mustPut(t, gate, 0, stackOf("ore", 10, "", 0))
	first, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("first Snapshot() failed: %v", err)
	}
	mustAdd(t, gate, "ore", 5, "", 0, 0)
	second, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("second Snapshot() failed: %v", err)
	}
	if len(first) == 0 || len(second) == 0 {
		t.Fatal("snapshot payloads must not be empty")
	}

	otherConfig := newGate(t, 9)
	mustRegister(t, otherConfig, "ore", 64)
	if err := otherConfig.Restore(first); !errors.Is(err, impl.ErrSnapshotConfig) {
		t.Fatalf("different config error = %v, want %v", err, impl.ErrSnapshotConfig)
	}
	if otherConfig.ItemCount() != 1 || otherConfig.OccupiedSlots() != 0 {
		t.Fatalf("failed config restore changed state: items=%d occupied=%d", otherConfig.ItemCount(), otherConfig.OccupiedSlots())
	}

	otherRegistry := newGate(t, 8)
	mustRegister(t, otherRegistry, "gem", 64)
	if err := otherRegistry.Restore(first); !errors.Is(err, impl.ErrSnapshotConfig) {
		t.Fatalf("different registry error = %v, want %v", err, impl.ErrSnapshotConfig)
	}
	if otherRegistry.ItemCount() != 1 || otherRegistry.OccupiedSlots() != 0 {
		t.Fatalf("failed registry restore changed state: items=%d occupied=%d", otherRegistry.ItemCount(), otherRegistry.OccupiedSlots())
	}

	if err := gate.Restore(first); !errors.Is(err, impl.ErrSnapshotStale) {
		t.Fatalf("stale snapshot error = %v, want %v", err, impl.ErrSnapshotStale)
	}
	assertStack(t, gate, 0, stackOf("ore", 15, "", 0))
	if got := gate.SnapshotGeneration(); got != 2 {
		t.Fatalf("generation after stale rejection = %d, want 2", got)
	}
	if err := gate.Restore(second); err != nil {
		t.Fatalf("current-generation restore failed: %v", err)
	}
	assertStack(t, gate, 0, stackOf("ore", 15, "", 0))
	if got := gate.SnapshotGeneration(); got < 3 {
		t.Fatalf("generation after successful restore = %d, want at least 3", got)
	}
}

// TestConcurrentSplit128SameSlotLinearizes covers 128 simultaneous splits of
// one source stack. Exactly 127 can leave a nonzero remainder; the last one
// must be rejected and the source must still hold one unit.
func TestConcurrentSplit128SameSlotLinearizes(t *testing.T) {
	gate := newGate(t, impl.MaxSlotCount)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 128, "", 0))

	const workers = 128
	results := make([]opResult, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			slot, err := gate.SplitStack(0, 1)
			results[index] = opResult{err: err, slot: slot, elapsed: time.Since(begin)}
		}(i)
	}
	close(start)
	wg.Wait()

	success, rejected := 0, 0
	used := make(map[int]int, workers)
	for i, result := range results {
		switch {
		case result.err == nil:
			success++
			used[result.slot]++
		case errors.Is(result.err, impl.ErrInvalidQuantity):
			rejected++
		default:
			t.Fatalf("worker %d unexpected error: %v", i, result.err)
		}
	}
	if success != 127 || rejected != 1 {
		t.Fatalf("success/rejected = %d/%d, want 127/1", success, rejected)
	}
	for slot, count := range used {
		if slot <= 0 || count != 1 {
			t.Fatalf("split slot %d appeared %d times, want one unique non-source slot", slot, count)
		}
	}
	assertStack(t, gate, 0, stackOf("ore", 1, "", 0))
	if got := gate.OccupiedSlots(); got != 128 {
		t.Fatalf("OccupiedSlots() = %d, want 128", got)
	}
	if got := gate.TotalCount("ore"); got != 128 {
		t.Fatalf("TotalCount(ore) = %d, want 128", got)
	}
}

// TestConcurrentMerge64SameSlotLinearizes covers 64 simultaneous merges of
// distinct source stacks into one target. All sources fit under the cap, so
// every merge must commit exactly once.
func TestConcurrentMerge64SameSlotLinearizes(t *testing.T) {
	gate := newGate(t, impl.MaxSlotCount)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 1, "", 0))
	for i := 1; i <= 64; i++ {
		mustPut(t, gate, i, stackOf("ore", 1, "", 0))
	}

	const workers = 64
	results := make([]opResult, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			err := gate.MergeStacks(index+1, 0, 0)
			results[index] = opResult{err: err, elapsed: time.Since(begin)}
		}(i)
	}
	close(start)
	wg.Wait()

	for i, result := range results {
		if result.err != nil {
			t.Fatalf("worker %d merge failed: %v", i, result.err)
		}
	}
	assertStack(t, gate, 0, stackOf("ore", 65, "", 0))
	if got := gate.OccupiedSlots(); got != 1 {
		t.Fatalf("OccupiedSlots() = %d, want 1", got)
	}
	if got := gate.TotalCount("ore"); got != 65 {
		t.Fatalf("TotalCount(ore) = %d, want 65", got)
	}
}

// TestConcurrentMerge128EnforcesCapAndBinding is the trade-off guard: under
// 128-way contention the gate must still reject the one merge that would push
// the target past the stack cap, the bound source, and the expired source.
// Relaxing any of those checks to shave latency changes the success count or
// the final stack count and fails this test.
func TestConcurrentMerge128EnforcesCapAndBinding(t *testing.T) {
	gate := newGate(t, impl.MaxSlotCount)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 3, "", 0))
	for i := 1; i <= 126; i++ {
		mustPut(t, gate, i, stackOf("ore", 1, "", 0))
	}
	mustPut(t, gate, 127, stackOf("ore", 1, "alice", 0))
	mustPut(t, gate, 128, stackOf("ore", 1, "", 10))

	const workers = 128
	results := make([]opResult, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			slot := index + 1
			tick := uint64(0)
			if slot == 128 {
				tick = 10
			}
			begin := time.Now()
			err := gate.MergeStacks(slot, 0, tick)
			results[index] = opResult{err: err, elapsed: time.Since(begin)}
		}(i)
	}
	close(start)
	wg.Wait()

	success, overflow, incompatible, expired := 0, 0, 0, 0
	latencies := make([]time.Duration, 0, workers)
	for i, result := range results {
		latencies = append(latencies, result.elapsed)
		switch {
		case result.err == nil:
			success++
		case errors.Is(result.err, impl.ErrStackLimit):
			overflow++
		case errors.Is(result.err, impl.ErrIncompatibleStack):
			incompatible++
		case errors.Is(result.err, impl.ErrExpiredStack):
			expired++
		default:
			t.Fatalf("worker %d unexpected error: %v", i, result.err)
		}
	}
	if success != 125 || overflow != 1 || incompatible != 1 || expired != 1 {
		t.Fatalf("outcomes = success %d overflow %d incompatible %d expired %d, want 125/1/1/1", success, overflow, incompatible, expired)
	}
	assertStack(t, gate, 0, stackOf("ore", 128, "", 0))
	assertStack(t, gate, 127, stackOf("ore", 1, "alice", 0))
	assertStack(t, gate, 128, stackOf("ore", 1, "", 10))
	for _, view := range gate.Slots() {
		if view.Occupied && view.Stack.Count > impl.MaxStackCap {
			t.Fatalf("slot %d holds %d units, above the hard cap %d", view.Index, view.Stack.Count, impl.MaxStackCap)
		}
	}
	if got := gate.TotalCount("ore"); got != 131 {
		t.Fatalf("TotalCount(ore) = %d, want 131", got)
	}
	if p99 := p99Of(latencies); p99 > impl.OpP99Budget {
		t.Fatalf("merge p99 = %v, want at most %v", p99, impl.OpP99Budget)
	}
}

// TestConcurrentSplitMergeConservesTotalCount interleaves 64 splits and 64
// merges against one slot. Every call is atomic, every allowed rejection is
// clean, and the total quantity must be conserved with no invalid stack.
func TestConcurrentSplitMergeConservesTotalCount(t *testing.T) {
	gate := newGate(t, impl.MaxSlotCount)
	mustRegister(t, gate, "ore", 128)
	mustPut(t, gate, 0, stackOf("ore", 64, "", 0))
	for i := 1; i <= 64; i++ {
		mustPut(t, gate, i, stackOf("ore", 1, "", 0))
	}

	const workers = 128
	results := make([]opResult, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			_, err := gate.SplitStack(0, 1)
			results[index] = opResult{err: err, elapsed: time.Since(begin)}
		}(i)
	}
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			err := gate.MergeStacks(index+1, 0, 0)
			results[64+index] = opResult{err: err, elapsed: time.Since(begin)}
		}(i)
	}
	close(start)
	wg.Wait()

	accepted, rejected := 0, 0
	for i, result := range results {
		switch {
		case result.err == nil:
			accepted++
		case errors.Is(result.err, impl.ErrInvalidQuantity),
			errors.Is(result.err, impl.ErrStackLimit):
			rejected++
		default:
			t.Fatalf("worker %d unexpected error: %v", i, result.err)
		}
	}
	if accepted+rejected != workers {
		t.Fatalf("accepted+rejected = %d, want %d", accepted+rejected, workers)
	}
	if got := sumStacks(t, gate); got != 128 {
		t.Fatalf("sum of occupied stacks = %d, want the conserved total 128", got)
	}
	if got := gate.TotalCount("ore"); got != 128 {
		t.Fatalf("TotalCount(ore) = %d, want 128", got)
	}
	for _, view := range gate.Slots() {
		if !view.Occupied {
			continue
		}
		if view.Stack.Count < 1 || view.Stack.Count > impl.MaxStackCap {
			t.Fatalf("slot %d has invalid count %d", view.Index, view.Stack.Count)
		}
	}
	stats := gate.Stats()
	if stats.Accepted+stats.Rejected < workers {
		t.Fatalf("stats accepted+rejected = %d, want at least %d", stats.Accepted+stats.Rejected, workers)
	}
}

// TestOperationP99WithinBudget covers the sustained-latency goal: 128
// concurrent single-unit additions must all fit in one capped stack and keep
// the operation p99 within the configured budget while never exceeding the cap.
func TestOperationP99WithinBudget(t *testing.T) {
	gate := newGate(t, impl.MaxSlotCount)
	mustRegister(t, gate, "ore", 128)

	const workers = 128
	results := make([]opResult, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			_, err := gate.AddItem("ore", 1, "", 0, 0)
			results[index] = opResult{err: err, elapsed: time.Since(begin)}
		}(i)
	}
	close(start)
	wg.Wait()

	latencies := make([]time.Duration, 0, workers)
	for i, result := range results {
		if result.err != nil {
			t.Fatalf("worker %d add failed: %v", i, result.err)
		}
		latencies = append(latencies, result.elapsed)
	}
	if got := gate.TotalCount("ore"); got != 128 {
		t.Fatalf("TotalCount(ore) = %d, want 128", got)
	}
	if got := gate.OccupiedSlots(); got != 1 {
		t.Fatalf("OccupiedSlots() = %d, want 1 stack at the cap", got)
	}
	assertStack(t, gate, 0, stackOf("ore", 128, "", 0))
	if p99 := p99Of(latencies); p99 > impl.OpP99Budget {
		t.Fatalf("add p99 = %v, want at most %v", p99, impl.OpP99Budget)
	}
}
