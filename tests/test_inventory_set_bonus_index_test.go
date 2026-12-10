package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-inventory-set-bonus-index"
)

func testSetConfig() impl.Config {
	return impl.Config{
		MaxSets:     4,
		MaxItems:    8,
		MaxPlayers:  8,
		MaxWorn:     16,
		MaxPieces:   4,
		PurgeBudget: 8,
	}
}

func newSetIndex(t *testing.T) *impl.InventorySetBonusIndex {
	t.Helper()
	return impl.NewInventorySetBonusIndex(testSetConfig())
}

func defineSet(t *testing.T, index *impl.InventorySetBonusIndex, setID string, bonuses ...impl.SetBonus) {
	t.Helper()
	if err := index.DefineSet(impl.SetDef{SetID: setID, Bonuses: bonuses}); err != nil {
		t.Fatalf("DefineSet(%s): %v", setID, err)
	}
}

func defineItem(t *testing.T, index *impl.InventorySetBonusIndex, itemID, setID, slot string) {
	t.Helper()
	if err := index.DefineItem(impl.Item{ItemID: itemID, SetID: setID, Slot: slot}); err != nil {
		t.Fatalf("DefineItem(%s, %s, %s): %v", itemID, setID, slot, err)
	}
}

func equipItem(t *testing.T, index *impl.InventorySetBonusIndex, playerID, itemID string) impl.EquippedItem {
	t.Helper()
	worn, err := index.Equip(playerID, itemID)
	if err != nil {
		t.Fatalf("Equip(%s, %s): %v", playerID, itemID, err)
	}
	return worn
}

func activateSet(t *testing.T, index *impl.InventorySetBonusIndex, playerID, setID string) impl.ActivationReceipt {
	t.Helper()
	receipt, err := index.Activate(playerID, setID)
	if err != nil {
		t.Fatalf("Activate(%s, %s): %v", playerID, setID, err)
	}
	return receipt
}

func defineFullSet(t *testing.T, index *impl.InventorySetBonusIndex, setID string, prefix string) {
	t.Helper()
	defineSet(t, index, setID,
		impl.SetBonus{Required: 2, Attack: 10, Defense: 5},
		impl.SetBonus{Required: 4, Attack: 20, Defense: 10},
	)
	defineItem(t, index, prefix+"-chest", setID, impl.SlotChest)
	defineItem(t, index, prefix+"-feet", setID, impl.SlotFeet)
	defineItem(t, index, prefix+"-head", setID, impl.SlotHead)
	defineItem(t, index, prefix+"-legs", setID, impl.SlotLegs)
}

func TestNewSetBonusIndexStartsEmpty(t *testing.T) {
	cfg := testSetConfig()
	index := impl.NewInventorySetBonusIndex(cfg)
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", got)
	}
	if got := index.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 for a fresh index", got)
	}
	if got := index.Sets(); len(got) != 0 {
		t.Fatalf("Sets() = %+v, want no sets", got)
	}
	if got := index.Items(); len(got) != 0 {
		t.Fatalf("Items() = %+v, want no items", got)
	}
	if _, ok := index.Set("set-a"); ok {
		t.Fatal("Set reported a set that was never registered")
	}
	if _, ok := index.Item("item-a"); ok {
		t.Fatal("Item reported an item that was never registered")
	}
	if got := index.Worn("alice"); len(got) != 0 {
		t.Fatalf("Worn(alice) = %+v, want no worn items", got)
	}
	if _, ok := index.WornInSlot("alice", impl.SlotHead); ok {
		t.Fatal("WornInSlot reported an item that was never equipped")
	}
	if got := index.PieceCount("alice", "set-a"); got != 0 {
		t.Fatalf("PieceCount(alice, set-a) = %d, want 0", got)
	}
	if _, ok := index.Activation("alice", "set-a"); ok {
		t.Fatal("Activation reported a bonus that was never activated")
	}
	if _, ok := index.PlayerBonus("alice"); ok {
		t.Fatal("PlayerBonus reported a bonus that was never activated")
	}
	if got := index.SetActivationCount("set-a"); got != 0 {
		t.Fatalf("SetActivationCount(set-a) = %d, want 0", got)
	}
	if got := index.SlotOccupancy(impl.SlotHead); got != 0 {
		t.Fatalf("SlotOccupancy(head) = %d, want 0", got)
	}
	summary := index.SlotSummary(impl.SlotHead)
	if summary.Slot != impl.SlotHead || summary.Occupied != 0 || summary.Sets != 0 {
		t.Fatalf("SlotSummary(head) = %+v, want an empty slot", summary)
	}
	if got := index.ItemSlots(impl.SlotHead); len(got) != 0 {
		t.Fatalf("ItemSlots(head) = %+v, want no items", got)
	}
	if got := index.ItemsInSet("set-a"); len(got) != 0 {
		t.Fatalf("ItemsInSet(set-a) = %+v, want no items", got)
	}
	stats := index.Stats()
	if stats.Sets != 0 || stats.Items != 0 || stats.Players != 0 || stats.Worn != 0 || stats.Activations != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty index at generation 1", stats)
	}
	defineFullSet(t, index, "set-a", "a")
	set, ok := index.Set("set-a")
	if !ok || len(set.Bonuses) != 2 || set.Bonuses[1].Required != 4 || set.Bonuses[1].Attack != 20 {
		t.Fatalf("Set(set-a) = %+v/%v, want two ascending thresholds", set, ok)
	}
	items := index.ItemsInSet("set-a")
	if len(items) != 4 || items[0].ItemID != "a-chest" || items[3].ItemID != "a-legs" {
		t.Fatalf("ItemsInSet(set-a) = %+v, want four items in identifier order", items)
	}
}

func TestConfigureBoundsSetAndItemGrowth(t *testing.T) {
	cfg := testSetConfig()
	cfg.MaxSets = 2
	cfg.MaxItems = 2
	index := impl.NewInventorySetBonusIndex(cfg)
	narrow := cfg
	narrow.MaxSets = 1
	narrow.MaxItems = 1
	if err := index.Configure(narrow); err != nil {
		t.Fatalf("Configure(narrow): %v", err)
	}
	if got := index.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	defineSet(t, index, "set-a", impl.SetBonus{Required: 1, Attack: 5})
	if err := index.DefineSet(impl.SetDef{SetID: "set-b", Bonuses: []impl.SetBonus{{Required: 1, Attack: 5}}}); !errors.Is(err, impl.ErrSetLimit) {
		t.Fatalf("DefineSet beyond the narrowed bound = %v, want ErrSetLimit", err)
	}
	defineItem(t, index, "item-a", "set-a", impl.SlotHead)
	if err := index.DefineItem(impl.Item{ItemID: "item-b", SetID: "set-a", Slot: impl.SlotHead}); !errors.Is(err, impl.ErrItemLimit) {
		t.Fatalf("DefineItem beyond the narrowed bound = %v, want ErrItemLimit", err)
	}
	if err := index.Configure(cfg); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	defineSet(t, index, "set-b", impl.SetBonus{Required: 1, Attack: 7})
	defineItem(t, index, "item-b", "set-b", impl.SlotChest)
	if _, ok := index.Set("set-b"); !ok {
		t.Fatal("widening the bounds dropped a set definition")
	}
	if _, ok := index.Item("item-b"); !ok {
		t.Fatal("widening the bounds dropped an item definition")
	}
	if err := index.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with empty bounds = %v, want ErrInvalidArgument", err)
	}
	if got := index.Config(); got != cfg {
		t.Fatalf("Config() after a rejected Configure = %+v, want %+v", got, cfg)
	}
	if err := index.Configure(narrow); err != nil {
		t.Fatalf("Configure(narrow again): %v", err)
	}
	if _, ok := index.Set("set-b"); !ok {
		t.Fatal("narrowing the bounds dropped an existing set")
	}
	stats := index.Stats()
	if stats.Sets != 2 || stats.Items != 2 {
		t.Fatalf("Stats() = %+v, want two sets and two items", stats)
	}
}

func TestDefineSetRejectsInvalidBonuses(t *testing.T) {
	index := newSetIndex(t)
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"empty set", index.DefineSet(impl.SetDef{SetID: "", Bonuses: []impl.SetBonus{{Required: 1, Attack: 5}}}), impl.ErrInvalidArgument},
		{"no bonuses", index.DefineSet(impl.SetDef{SetID: "set-x"}), impl.ErrInvalidArgument},
		{"zero threshold", index.DefineSet(impl.SetDef{SetID: "set-x", Bonuses: []impl.SetBonus{{Required: 0, Attack: 5}}}), impl.ErrInvalidArgument},
		{"descending thresholds", index.DefineSet(impl.SetDef{SetID: "set-x", Bonuses: []impl.SetBonus{{Required: 3, Attack: 5}, {Required: 2, Attack: 5}}}), impl.ErrInvalidArgument},
		{"threshold above ceiling", index.DefineSet(impl.SetDef{SetID: "set-x", Bonuses: []impl.SetBonus{{Required: 5, Attack: 5}}}), impl.ErrInvalidArgument},
		{"negative attack", index.DefineSet(impl.SetDef{SetID: "set-x", Bonuses: []impl.SetBonus{{Required: 1, Attack: -1}}}), impl.ErrInvalidArgument},
	}
	for _, testCase := range cases {
		if !errors.Is(testCase.err, testCase.want) {
			t.Fatalf("%s = %v, want %v", testCase.name, testCase.err, testCase.want)
		}
	}
	defineSet(t, index, "set-a", impl.SetBonus{Required: 1, Attack: 5})
	if err := index.DefineSet(impl.SetDef{SetID: "set-a", Bonuses: []impl.SetBonus{{Required: 1, Attack: 5}}}); !errors.Is(err, impl.ErrSetExists) {
		t.Fatalf("duplicate DefineSet = %v, want ErrSetExists", err)
	}
	stats := index.Stats()
	if stats.Sets != 1 || stats.Rejected != 7 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want one set and seven rejections", stats)
	}
}

func TestDefineItemRejectsUnknownSetAndSlot(t *testing.T) {
	index := newSetIndex(t)
	defineSet(t, index, "set-a", impl.SetBonus{Required: 1, Attack: 5})
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"empty item", index.DefineItem(impl.Item{ItemID: "", SetID: "set-a", Slot: impl.SlotHead}), impl.ErrInvalidArgument},
		{"unknown set", index.DefineItem(impl.Item{ItemID: "item-x", SetID: "set-z", Slot: impl.SlotHead}), impl.ErrSetUndefined},
		{"empty slot", index.DefineItem(impl.Item{ItemID: "item-x", SetID: "set-a", Slot: ""}), impl.ErrInvalidArgument},
		{"unknown slot", index.DefineItem(impl.Item{ItemID: "item-x", SetID: "set-a", Slot: "tail"}), impl.ErrInvalidArgument},
	}
	for _, testCase := range cases {
		if !errors.Is(testCase.err, testCase.want) {
			t.Fatalf("%s = %v, want %v", testCase.name, testCase.err, testCase.want)
		}
	}
	defineItem(t, index, "item-a", "set-a", impl.SlotHead)
	if err := index.DefineItem(impl.Item{ItemID: "item-a", SetID: "set-a", Slot: impl.SlotHead}); !errors.Is(err, impl.ErrItemExists) {
		t.Fatalf("duplicate DefineItem = %v, want ErrItemExists", err)
	}
	stats := index.Stats()
	if stats.Items != 1 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want one item and five rejections", stats)
	}
}

func TestEquipReplacesSlotAndKeepsCounts(t *testing.T) {
	index := newSetIndex(t)
	defineSet(t, index, "set-a", impl.SetBonus{Required: 2, Attack: 10})
	defineSet(t, index, "set-b", impl.SetBonus{Required: 1, Attack: 5})
	defineItem(t, index, "a-head", "set-a", impl.SlotHead)
	defineItem(t, index, "a-chest", "set-a", impl.SlotChest)
	defineItem(t, index, "b-head", "set-b", impl.SlotHead)
	first := equipItem(t, index, "alice", "a-head")
	if first.PlayerID != "alice" || first.ItemID != "a-head" || first.Slot != impl.SlotHead || first.Revision != 1 {
		t.Fatalf("first Equip = %+v, want a-head in head at revision 1", first)
	}
	second := equipItem(t, index, "alice", "a-chest")
	if second.Revision != 2 || second.Slot != impl.SlotChest {
		t.Fatalf("second Equip = %+v, want a-chest at revision 2", second)
	}
	if got := index.PieceCount("alice", "set-a"); got != 2 {
		t.Fatalf("PieceCount(alice, set-a) = %d, want 2", got)
	}
	replaced := equipItem(t, index, "alice", "b-head")
	if replaced.Revision != 3 || replaced.ItemID != "b-head" {
		t.Fatalf("replacement Equip = %+v, want b-head at revision 3", replaced)
	}
	worn := index.Worn("alice")
	if len(worn) != 2 || worn[0].ItemID != "a-chest" || worn[1].ItemID != "b-head" {
		t.Fatalf("Worn(alice) = %+v, want a-chest then b-head", worn)
	}
	if got := index.PieceCount("alice", "set-a"); got != 1 {
		t.Fatalf("PieceCount(alice, set-a) after replacement = %d, want 1", got)
	}
	if got := index.PieceCount("alice", "set-b"); got != 1 {
		t.Fatalf("PieceCount(alice, set-b) after replacement = %d, want 1", got)
	}
	stored, ok := index.WornInSlot("alice", impl.SlotHead)
	if !ok || stored.ItemID != "b-head" {
		t.Fatalf("WornInSlot(alice, head) = %+v/%v, want b-head", stored, ok)
	}
	if got := index.SlotOccupancy(impl.SlotHead); got != 1 {
		t.Fatalf("SlotOccupancy(head) = %d, want 1", got)
	}
	summary := index.SlotSummary(impl.SlotHead)
	if summary.Occupied != 1 || summary.Sets != 1 {
		t.Fatalf("SlotSummary(head) = %+v, want one player and one set", summary)
	}
	stats := index.Stats()
	if stats.Worn != 2 || stats.Players != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two worn items on one player", stats)
	}
}

func TestUnequipReleasesSlotAndPiece(t *testing.T) {
	index := newSetIndex(t)
	defineSet(t, index, "set-a", impl.SetBonus{Required: 2, Attack: 10})
	defineItem(t, index, "a-head", "set-a", impl.SlotHead)
	defineItem(t, index, "a-chest", "set-a", impl.SlotChest)
	equipItem(t, index, "alice", "a-head")
	equipItem(t, index, "alice", "a-chest")
	if err := index.Unequip("alice", impl.SlotHead); err != nil {
		t.Fatalf("Unequip: %v", err)
	}
	worn := index.Worn("alice")
	if len(worn) != 1 || worn[0].ItemID != "a-chest" {
		t.Fatalf("Worn(alice) after unequip = %+v, want a-chest only", worn)
	}
	if got := index.PieceCount("alice", "set-a"); got != 1 {
		t.Fatalf("PieceCount(alice, set-a) = %d, want 1", got)
	}
	if _, ok := index.WornInSlot("alice", impl.SlotHead); ok {
		t.Fatal("WornInSlot reported the unequipped head item")
	}
	if err := index.Unequip("alice", impl.SlotHead); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("repeated Unequip = %v, want ErrSlotEmpty", err)
	}
	if err := index.Unequip("bob", impl.SlotHead); !errors.Is(err, impl.ErrSlotEmpty) {
		t.Fatalf("Unequip for a player without items = %v, want ErrSlotEmpty", err)
	}
	if got := index.SlotOccupancy(impl.SlotHead); got != 0 {
		t.Fatalf("SlotOccupancy(head) = %d, want 0", got)
	}
	stats := index.Stats()
	if stats.Worn != 1 || stats.Players != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one worn item and two rejections", stats)
	}
}

func TestPieceCountAndSlotIndexStayConsistent(t *testing.T) {
	index := newSetIndex(t)
	defineSet(t, index, "set-b", impl.SetBonus{Required: 1, Attack: 5}, impl.SetBonus{Required: 2, Attack: 10, Defense: 2})
	defineSet(t, index, "set-a", impl.SetBonus{Required: 2, Attack: 10}, impl.SetBonus{Required: 4, Attack: 20})
	defineItem(t, index, "a-head", "set-a", impl.SlotHead)
	defineItem(t, index, "a-chest", "set-a", impl.SlotChest)
	defineItem(t, index, "a-legs", "set-a", impl.SlotLegs)
	defineItem(t, index, "b-head", "set-b", impl.SlotHead)
	defineItem(t, index, "b-chest", "set-b", impl.SlotChest)
	sets := index.Sets()
	if len(sets) != 2 || sets[0].SetID != "set-a" || sets[1].SetID != "set-b" {
		t.Fatalf("Sets() = %+v, want set-a then set-b", sets)
	}
	inSet := index.ItemsInSet("set-a")
	if len(inSet) != 3 || inSet[0].ItemID != "a-chest" || inSet[1].ItemID != "a-head" || inSet[2].ItemID != "a-legs" {
		t.Fatalf("ItemsInSet(set-a) = %+v, want ascending identifiers", inSet)
	}
	inSlot := index.ItemSlots(impl.SlotHead)
	if len(inSlot) != 2 || inSlot[0].ItemID != "a-head" || inSlot[1].ItemID != "b-head" {
		t.Fatalf("ItemSlots(head) = %+v, want a-head then b-head", inSlot)
	}
	equipItem(t, index, "alice", "a-head")
	equipItem(t, index, "alice", "a-chest")
	equipItem(t, index, "bob", "a-chest")
	equipItem(t, index, "bob", "b-head")
	if got := index.SlotOccupancy(impl.SlotHead); got != 2 {
		t.Fatalf("SlotOccupancy(head) = %d, want 2", got)
	}
	summary := index.SlotSummary(impl.SlotHead)
	if summary.Occupied != 2 || summary.Sets != 2 {
		t.Fatalf("SlotSummary(head) = %+v, want two players and two sets", summary)
	}
	chest := index.SlotSummary(impl.SlotChest)
	if chest.Occupied != 2 || chest.Sets != 1 {
		t.Fatalf("SlotSummary(chest) = %+v, want two players on one set", chest)
	}
	if got := index.PieceCount("alice", "set-a"); got != 2 {
		t.Fatalf("PieceCount(alice, set-a) = %d, want 2", got)
	}
	if got := index.PieceCount("bob", "set-a"); got != 1 {
		t.Fatalf("PieceCount(bob, set-a) = %d, want 1", got)
	}
	if got := index.PieceCount("bob", "set-b"); got != 1 {
		t.Fatalf("PieceCount(bob, set-b) = %d, want 1", got)
	}
	stats := index.Stats()
	if stats.Worn != 4 || stats.Players != 2 || stats.Sets != 2 || stats.Items != 5 {
		t.Fatalf("Stats() = %+v, want four worn items on two players", stats)
	}
}

func TestActivateGrantsFullSetBonus(t *testing.T) {
	index := newSetIndex(t)
	defineFullSet(t, index, "set-a", "a")
	for _, itemID := range []string{"a-head", "a-chest", "a-legs", "a-feet"} {
		equipItem(t, index, "alice", itemID)
	}
	receipt := activateSet(t, index, "alice", "set-a")
	if receipt.Pieces != 4 || receipt.Attack != 30 || receipt.Defense != 15 {
		t.Fatalf("Activate = %+v, want four pieces worth 30 attack and 15 defense", receipt)
	}
	if receipt.Cycle != 0 || receipt.Revision != 5 {
		t.Fatalf("Activate = %+v, want cycle 0 and revision 5", receipt)
	}
	stored, ok := index.Activation("alice", "set-a")
	if !ok || stored.Attack != 30 || stored.Defense != 15 || stored.Pieces != 4 {
		t.Fatalf("Activation(alice, set-a) = %+v/%v, want the full bonus", stored, ok)
	}
	activations := index.PlayerActivations("alice")
	if len(activations) != 1 || activations[0].SetID != "set-a" {
		t.Fatalf("PlayerActivations(alice) = %+v, want set-a only", activations)
	}
	total, ok := index.PlayerBonus("alice")
	if !ok || total.Attack != 30 || total.Defense != 15 || total.Sets != 1 {
		t.Fatalf("PlayerBonus(alice) = %+v/%v, want 30/15 across one set", total, ok)
	}
	if got := index.SetActivationCount("set-a"); got != 1 {
		t.Fatalf("SetActivationCount(set-a) = %d, want 1", got)
	}
	stats := index.Stats()
	if stats.Activations != 1 || stats.Worn != 4 || stats.Players != 1 {
		t.Fatalf("Stats() = %+v, want one activation with four worn pieces", stats)
	}
}

func TestActivateRejectsShortPiecesAndDuplicates(t *testing.T) {
	index := newSetIndex(t)
	defineFullSet(t, index, "set-a", "a")
	equipItem(t, index, "alice", "a-head")
	equipItem(t, index, "alice", "a-chest")
	equipItem(t, index, "alice", "a-legs")
	if _, err := index.Activate("alice", "set-a"); !errors.Is(err, impl.ErrPiecesShort) {
		t.Fatalf("Activate with three pieces = %v, want ErrPiecesShort", err)
	}
	equipItem(t, index, "alice", "a-feet")
	receipt := activateSet(t, index, "alice", "set-a")
	if receipt.Revision != 5 || receipt.Attack != 30 {
		t.Fatalf("Activate = %+v, want the full bonus at revision 5", receipt)
	}
	if _, err := index.Activate("alice", "set-a"); !errors.Is(err, impl.ErrAlreadyActive) {
		t.Fatalf("repeated Activate = %v, want ErrAlreadyActive", err)
	}
	if err := index.Deactivate("alice", "set-a"); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	if _, err := index.Activate("alice", "set-a"); err != nil {
		t.Fatalf("Activate after Deactivate: %v", err)
	}
	if _, err := index.Activate("", "set-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Activate with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.Activate("alice", "set-z"); !errors.Is(err, impl.ErrSetUndefined) {
		t.Fatalf("Activate for an unknown set = %v, want ErrSetUndefined", err)
	}
	if got := index.PieceCount("alice", "set-a"); got != 4 {
		t.Fatalf("PieceCount(alice, set-a) = %d, want 4", got)
	}
	stats := index.Stats()
	if stats.Activations != 1 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want one activation and four rejections", stats)
	}
}

func TestDeactivateReleasesBonusButKeepsPieces(t *testing.T) {
	index := newSetIndex(t)
	defineFullSet(t, index, "set-a", "a")
	for _, itemID := range []string{"a-head", "a-chest", "a-legs", "a-feet"} {
		equipItem(t, index, "alice", itemID)
	}
	activateSet(t, index, "alice", "set-a")
	if err := index.Deactivate("alice", "set-a"); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	if _, ok := index.Activation("alice", "set-a"); ok {
		t.Fatal("Activation survived deactivation")
	}
	if _, ok := index.PlayerBonus("alice"); ok {
		t.Fatal("PlayerBonus survived deactivation")
	}
	if got := index.SetActivationCount("set-a"); got != 0 {
		t.Fatalf("SetActivationCount(set-a) = %d, want 0", got)
	}
	if got := index.PieceCount("alice", "set-a"); got != 4 {
		t.Fatalf("PieceCount(alice, set-a) = %d, want the four worn pieces kept", got)
	}
	if err := index.Deactivate("alice", "set-a"); !errors.Is(err, impl.ErrNotActive) {
		t.Fatalf("repeated Deactivate = %v, want ErrNotActive", err)
	}
	if err := index.Unequip("alice", impl.SlotFeet); err != nil {
		t.Fatalf("Unequip: %v", err)
	}
	if _, err := index.Activate("alice", "set-a"); !errors.Is(err, impl.ErrPiecesShort) {
		t.Fatalf("Activate after losing a piece = %v, want ErrPiecesShort", err)
	}
	equipItem(t, index, "alice", "a-feet")
	receipt := activateSet(t, index, "alice", "set-a")
	if receipt.Revision != 9 || receipt.Attack != 30 {
		t.Fatalf("Activate after re-equipping = %+v, want revision 9 and 30 attack", receipt)
	}
	total, ok := index.PlayerBonus("alice")
	if !ok || total.Sets != 1 || total.Attack != 30 {
		t.Fatalf("PlayerBonus(alice) = %+v/%v, want the restored bonus", total, ok)
	}
	stats := index.Stats()
	if stats.Activations != 1 || stats.Worn != 4 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one activation and two rejections", stats)
	}
}

func TestWornLimitStopsExtraEquip(t *testing.T) {
	cfg := testSetConfig()
	cfg.MaxPlayers = 1
	cfg.MaxWorn = 2
	index := impl.NewInventorySetBonusIndex(cfg)
	defineFullSet(t, index, "set-a", "a")
	defineItem(t, index, "a-helm", "set-a", impl.SlotHead)
	equipItem(t, index, "alice", "a-head")
	equipItem(t, index, "alice", "a-chest")
	if _, err := index.Equip("alice", "a-legs"); !errors.Is(err, impl.ErrWornLimit) {
		t.Fatalf("Equip beyond the worn limit = %v, want ErrWornLimit", err)
	}
	replaced := equipItem(t, index, "alice", "a-helm")
	if replaced.Revision != 3 || replaced.ItemID != "a-helm" {
		t.Fatalf("replacement at the worn limit = %+v, want a-helm at revision 3", replaced)
	}
	if _, err := index.Equip("bob", "a-head"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Equip for a second player = %v, want ErrPlayerLimit", err)
	}
	wider := cfg
	wider.MaxPlayers = 3
	wider.MaxWorn = 3
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	equipItem(t, index, "bob", "a-head")
	if _, err := index.Equip("bob", "a-chest"); !errors.Is(err, impl.ErrWornLimit) {
		t.Fatalf("Equip at the widened worn limit = %v, want ErrWornLimit", err)
	}
	if err := index.Unequip("alice", impl.SlotHead); err != nil {
		t.Fatalf("Unequip: %v", err)
	}
	equipItem(t, index, "bob", "a-chest")
	if got := index.SlotOccupancy(impl.SlotChest); got != 2 {
		t.Fatalf("SlotOccupancy(chest) = %d, want 2", got)
	}
	stats := index.Stats()
	if stats.Worn != 3 || stats.Players != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three worn items and three rejections", stats)
	}
}

func TestPurgeExpiresOldActivationsWithinBudget(t *testing.T) {
	cfg := testSetConfig()
	cfg.MaxPlayers = 100
	cfg.MaxWorn = 64
	cfg.PurgeBudget = 2
	index := impl.NewInventorySetBonusIndex(cfg)
	defineFullSet(t, index, "set-a", "a")
	for i := 0; i < 5; i++ {
		playerID := fmt.Sprintf("player-%02d", i)
		for _, itemID := range []string{"a-head", "a-chest", "a-legs", "a-feet"} {
			equipItem(t, index, playerID, itemID)
		}
		activateSet(t, index, playerID, "set-a")
	}
	if got := index.AdvanceCycle(); got != 1 {
		t.Fatalf("AdvanceCycle() = %d, want 1", got)
	}
	if got := index.Cycle(); got != 1 {
		t.Fatalf("Cycle() = %d, want 1", got)
	}
	empty, err := index.Purge(0)
	if err != nil {
		t.Fatalf("Purge(0): %v", err)
	}
	if empty.Removed != 0 || empty.Retained != 5 || empty.BudgetLeft != 2 || empty.Generation != 1 {
		t.Fatalf("Purge(0) = %+v, want nothing removed at generation 1", empty)
	}
	total := 0
	rounds := 0
	for total < 5 && rounds < 5 {
		report, err := index.Purge(1)
		if err != nil {
			t.Fatalf("Purge round %d: %v", rounds, err)
		}
		if report.Removed < 0 || report.Removed > cfg.PurgeBudget {
			t.Fatalf("Purge round %d removed %d activations, want at most %d", rounds, report.Removed, cfg.PurgeBudget)
		}
		if report.BudgetLeft != cfg.PurgeBudget-report.Removed {
			t.Fatalf("Purge round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.PurgeBudget-report.Removed)
		}
		total += report.Removed
		rounds++
	}
	if total != 5 {
		t.Fatalf("purged %d activations over %d passes, want all 5", total, rounds)
	}
	if rounds < 3 {
		t.Fatalf("5 activations were purged in %d pass(es), want at least 3 bounded passes", rounds)
	}
	if got := index.SetActivationCount("set-a"); got != 0 {
		t.Fatalf("SetActivationCount(set-a) = %d, want 0 after the purge", got)
	}
	if _, ok := index.PlayerBonus("player-00"); ok {
		t.Fatal("PlayerBonus survived the purge")
	}
	if got := index.Stats().Worn; got != 20 {
		t.Fatalf("Stats().Worn = %d, want the 20 worn pieces kept", got)
	}
	before := index.Generation()
	report, err := index.Purge(1)
	if err != nil {
		t.Fatalf("empty Purge: %v", err)
	}
	if report.Removed != 0 || report.Retained != 0 || report.BudgetLeft != 2 || report.Generation != before {
		t.Fatalf("empty Purge = %+v, want no change at generation %d", report, before)
	}
	stats := index.Stats()
	if stats.Activations != 0 || stats.Purged != 5 {
		t.Fatalf("Stats() = %+v, want five purged activations", stats)
	}
}

func TestSnapshotRoundTripKeepsWornAndActivations(t *testing.T) {
	cfg := testSetConfig()
	index := impl.NewInventorySetBonusIndex(cfg)
	defineFullSet(t, index, "set-a", "a")
	defineSet(t, index, "set-b", impl.SetBonus{Required: 1, Attack: 5})
	defineItem(t, index, "b-head", "set-b", impl.SlotHead)
	for _, itemID := range []string{"a-head", "a-chest", "a-legs", "a-feet"} {
		equipItem(t, index, "alice", itemID)
	}
	activateSet(t, index, "alice", "set-a")
	equipItem(t, index, "bob", "b-head")
	activateSet(t, index, "bob", "set-b")
	if got := index.AdvanceCycle(); got != 1 {
		t.Fatalf("AdvanceCycle() = %d, want 1", got)
	}
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewInventorySetBonusIndex(impl.Config{
		MaxSets:     2,
		MaxItems:    4,
		MaxPlayers:  100,
		MaxWorn:     8,
		MaxPieces:   2,
		PurgeBudget: 1,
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
	worn := fresh.Worn("alice")
	if len(worn) != 4 || worn[0].ItemID != "a-chest" || worn[3].ItemID != "a-legs" {
		t.Fatalf("Worn(alice) after restore = %+v, want four items in slot order", worn)
	}
	if got := fresh.PieceCount("alice", "set-a"); got != 4 {
		t.Fatalf("PieceCount(alice, set-a) after restore = %d, want 4", got)
	}
	stored, ok := fresh.Activation("alice", "set-a")
	if !ok || stored.Pieces != 4 || stored.Attack != 30 || stored.Defense != 15 || stored.Cycle != 0 {
		t.Fatalf("Activation(alice, set-a) after restore = %+v/%v, want the full bonus", stored, ok)
	}
	total, ok := fresh.PlayerBonus("alice")
	if !ok || total.Attack != 30 || total.Sets != 1 {
		t.Fatalf("PlayerBonus(alice) after restore = %+v/%v, want 30 attack", total, ok)
	}
	bobTotal, ok := fresh.PlayerBonus("bob")
	if !ok || bobTotal.Attack != 5 {
		t.Fatalf("PlayerBonus(bob) after restore = %+v/%v, want 5 attack", bobTotal, ok)
	}
	if err := fresh.Deactivate("alice", "set-a"); err != nil {
		t.Fatalf("Deactivate after restore: %v", err)
	}
	if _, ok := fresh.PlayerBonus("alice"); ok {
		t.Fatal("PlayerBonus survived deactivation after restore")
	}
	reactivated := activateSet(t, fresh, "alice", "set-a")
	if reactivated.Revision != 9 || reactivated.Cycle != 1 {
		t.Fatalf("Activate after restore = %+v, want revision 9 in cycle 1", reactivated)
	}
	equipItem(t, fresh, "carol", "a-head")
	if _, err := fresh.Activate("carol", "set-a"); !errors.Is(err, impl.ErrPiecesShort) {
		t.Fatalf("Activate for a player with one piece = %v, want ErrPiecesShort", err)
	}
	report, err := fresh.Purge(1)
	if err != nil {
		t.Fatalf("Purge after restore: %v", err)
	}
	if report.Removed != 1 || report.Retained != 1 || report.Generation != 2 {
		t.Fatalf("Purge after restore = %+v, want Bob's cycle-0 activation removed", report)
	}
	if _, ok := fresh.PlayerBonus("bob"); ok {
		t.Fatal("Bob's old activation survived the purge")
	}
	if _, ok := fresh.PlayerBonus("alice"); !ok {
		t.Fatal("Alice's cycle-1 activation was purged")
	}
	stats := fresh.Stats()
	if stats.Worn != 6 || stats.Players != 3 || stats.Activations != 1 {
		t.Fatalf("Stats() after restore = %+v, want six worn items and one activation", stats)
	}
}

func TestSnapshotRejectsMalformedPayload(t *testing.T) {
	index := newSetIndex(t)
	defineFullSet(t, index, "set-a", "a")
	for _, itemID := range []string{"a-head", "a-chest", "a-legs", "a-feet"} {
		equipItem(t, index, "alice", itemID)
	}
	activateSet(t, index, "alice", "set-a")
	good, err := index.Snapshot()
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
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := index.PieceCount("alice", "set-a"); got != 4 {
			t.Fatalf("PieceCount after rejected payload %d = %d, want 4", i, got)
		}
		if activation, ok := index.Activation("alice", "set-a"); !ok || activation.Attack != 30 {
			t.Fatalf("Activation after rejected payload %d = %+v/%v, want the live bonus", i, activation, ok)
		}
		if got := index.Stats().Activations; got != 1 {
			t.Fatalf("Stats().Activations after rejected payload %d = %d, want 1", i, got)
		}
	}
	if err := index.Unequip("alice", impl.SlotFeet); err != nil {
		t.Fatalf("Unequip after rejected payloads: %v", err)
	}
	if got := index.PieceCount("alice", "set-a"); got != 3 {
		t.Fatalf("PieceCount after Unequip = %d, want 3", got)
	}
	restored := equipItem(t, index, "alice", "a-feet")
	if restored.Revision != 7 {
		t.Fatalf("Equip after rejected payloads = %+v, want revision 7", restored)
	}
	if _, ok := index.PlayerBonus("alice"); !ok {
		t.Fatal("the activation did not survive the unequip and re-equip")
	}
}

func TestParallelPlayersActivateSeparateSets(t *testing.T) {
	cfg := testSetConfig()
	cfg.MaxSets = 8
	cfg.MaxItems = 16
	cfg.MaxPlayers = 16
	cfg.MaxWorn = 64
	index := impl.NewInventorySetBonusIndex(cfg)
	const workers = 6
	slots := []string{impl.SlotHead, impl.SlotChest, impl.SlotHands, impl.SlotLegs, impl.SlotFeet, impl.SlotWaist}
	receipts := make([]impl.ActivationReceipt, workers)
	for i := 0; i < workers; i++ {
		setID := fmt.Sprintf("set-%02d", i)
		defineSet(t, index, setID, impl.SetBonus{Required: 1, Attack: 10 + i, Defense: 5})
		defineItem(t, index, fmt.Sprintf("item-%02d", i), setID, slots[i])
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index_ int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%02d", index_)
			itemID := fmt.Sprintf("item-%02d", index_)
			setID := fmt.Sprintf("set-%02d", index_)
			if _, err := index.Equip(playerID, itemID); err != nil {
				failures <- fmt.Errorf("Equip(%s): %w", playerID, err)
				return
			}
			receipt, err := index.Activate(playerID, setID)
			if err != nil {
				failures <- fmt.Errorf("Activate(%s): %w", playerID, err)
				return
			}
			receipts[index_] = receipt
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel activation: %v", err)
	}
	for i := 0; i < workers; i++ {
		if receipts[i].Attack != 10+i || receipts[i].Defense != 5 || receipts[i].Pieces != 1 {
			t.Fatalf("receipt %d = %+v, want the set-%02d bonus", i, receipts[i], i)
		}
		if got := index.SetActivationCount(fmt.Sprintf("set-%02d", i)); got != 1 {
			t.Fatalf("SetActivationCount(set-%02d) = %d, want 1", i, got)
		}
		if got := index.SlotOccupancy(slots[i]); got != 1 {
			t.Fatalf("SlotOccupancy(%s) = %d, want 1", slots[i], got)
		}
	}
	stats := index.Stats()
	if stats.Worn != workers || stats.Activations != workers || stats.Players != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent activated sets", stats)
	}
}
