package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-inventory-enchant-ledger"
)

func testEnchantConfig() impl.EnchantConfig {
	return impl.EnchantConfig{
		MaxItems:      8,
		MaxMaterials:  4,
		MaxLevel:      3,
		MaxAttributes: 3,
		CompactBudget: 16,
	}
}

func newEnchantLedger(t *testing.T, cfg impl.EnchantConfig) *impl.InventoryEnchantLedger {
	t.Helper()
	return impl.NewInventoryEnchantLedger(cfg)
}

func defineEnchantMaterial(t *testing.T, ledger *impl.InventoryEnchantLedger, materialID, attribute string, value, cost int) {
	t.Helper()
	if err := ledger.DefineMaterial(impl.EnchantMaterial{MaterialID: materialID, Attribute: attribute, Value: value, Cost: cost}); err != nil {
		t.Fatalf("DefineMaterial(%s, %s, %d, %d): %v", materialID, attribute, value, cost, err)
	}
}

func grantEnchantMaterial(t *testing.T, ledger *impl.InventoryEnchantLedger, playerID, materialID string, units int) {
	t.Helper()
	if err := ledger.GrantMaterial(playerID, materialID, units); err != nil {
		t.Fatalf("GrantMaterial(%s, %s, %d): %v", playerID, materialID, units, err)
	}
}

func registerEnchantItem(t *testing.T, ledger *impl.InventoryEnchantLedger, itemID, playerID string, base []impl.AttributeValue) impl.EnchantedItem {
	t.Helper()
	item, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: itemID, PlayerID: playerID, BaseAttributes: base})
	if err != nil {
		t.Fatalf("RegisterItem(%s, %s): %v", itemID, playerID, err)
	}
	return item
}

func enchantItem(t *testing.T, ledger *impl.InventoryEnchantLedger, itemID, materialID string) impl.EnchantReceipt {
	t.Helper()
	receipt, err := ledger.Enchant(itemID, materialID)
	if err != nil {
		t.Fatalf("Enchant(%s, %s): %v", itemID, materialID, err)
	}
	return receipt
}

func TestNewEnchantLedgerStartsEmpty(t *testing.T) {
	cfg := testEnchantConfig()
	ledger := newEnchantLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Materials(); len(got) != 0 {
		t.Fatalf("Materials() = %+v, want no definitions", got)
	}
	if _, ok := ledger.Material("ore"); ok {
		t.Fatal("Material reported a material that was never registered")
	}
	if _, ok := ledger.Item("item-a"); ok {
		t.Fatal("Item reported an item that was never registered")
	}
	if got := ledger.PlayerItems("alice"); len(got) != 0 {
		t.Fatalf("PlayerItems(alice) = %+v, want no items", got)
	}
	if got := ledger.ItemCount("alice"); got != 0 {
		t.Fatalf("ItemCount(alice) = %d, want 0", got)
	}
	if got := ledger.MaterialBalance("alice", "ore"); got != 0 {
		t.Fatalf("MaterialBalance(alice, ore) = %d, want 0", got)
	}
	if got := ledger.PlayerMaterials("alice"); len(got) != 0 {
		t.Fatalf("PlayerMaterials(alice) = %+v, want no balances", got)
	}
	if got := ledger.ItemsByAttribute("power", 1); len(got) != 0 {
		t.Fatalf("ItemsByAttribute(power) = %+v, want no items", got)
	}
	if got := ledger.AttributeCount("power"); got != 0 {
		t.Fatalf("AttributeCount(power) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Items != 0 || stats.Players != 0 || stats.Materials != 0 || stats.Enchants != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	defineEnchantMaterial(t, ledger, "ore", "power", 3, 2)
	material, ok := ledger.Material("ore")
	if !ok || material.Attribute != "power" || material.Value != 3 || material.Cost != 2 {
		t.Fatalf("Material(ore) = %+v/%v, want power 3 at cost 2", material, ok)
	}
	if got := ledger.Materials(); len(got) != 1 || got[0].MaterialID != "ore" {
		t.Fatalf("Materials() = %+v, want ore only", got)
	}
	grantEnchantMaterial(t, ledger, "alice", "ore", 5)
	if got := ledger.MaterialBalance("alice", "ore"); got != 5 {
		t.Fatalf("MaterialBalance(alice, ore) = %d, want 5", got)
	}
	item := registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 2}, {Name: "stamina", Value: 1}})
	if item.Level != 0 || item.Revision != 1 || len(item.Attributes) != 2 {
		t.Fatalf("RegisterItem = %+v, want a level 0 item at revision 1 with two attributes", item)
	}
	if got := ledger.ItemCount("alice"); got != 1 {
		t.Fatalf("ItemCount(alice) = %d, want 1", got)
	}
	if got := ledger.ItemsByAttribute("power", 2); len(got) != 1 || got[0] != "item-a" {
		t.Fatalf("ItemsByAttribute(power, 2) = %+v, want item-a", got)
	}
	if got := ledger.AttributeCount("power"); got != 1 {
		t.Fatalf("AttributeCount(power) = %d, want 1", got)
	}
	stats = ledger.Stats()
	if stats.Items != 1 || stats.Players != 1 || stats.Materials != 1 || stats.Attributes != 2 || stats.Grants != 5 || stats.Enchants != 0 {
		t.Fatalf("Stats() = %+v, want one item and the granted material", stats)
	}
}

func TestConfigureRejectsInvalidEnchantBounds(t *testing.T) {
	cfg := testEnchantConfig()
	ledger := newEnchantLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.EnchantConfig
	}{
		{"zero items", impl.EnchantConfig{MaxItems: 0, MaxMaterials: 2, MaxLevel: 2, MaxAttributes: 2, CompactBudget: 2}},
		{"negative materials", impl.EnchantConfig{MaxItems: 2, MaxMaterials: -1, MaxLevel: 2, MaxAttributes: 2, CompactBudget: 2}},
		{"zero level", impl.EnchantConfig{MaxItems: 2, MaxMaterials: 2, MaxLevel: 0, MaxAttributes: 2, CompactBudget: 2}},
		{"zero attributes", impl.EnchantConfig{MaxItems: 2, MaxMaterials: 2, MaxLevel: 2, MaxAttributes: 0, CompactBudget: 2}},
		{"negative compact budget", impl.EnchantConfig{MaxItems: 2, MaxMaterials: 2, MaxLevel: 2, MaxAttributes: 2, CompactBudget: -3}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxItems = 12
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestDefineMaterialAndGrantValidateInput(t *testing.T) {
	cfg := testEnchantConfig()
	cfg.MaxMaterials = 4
	ledger := newEnchantLedger(t, cfg)
	defineEnchantMaterial(t, ledger, "ore", "power", 3, 2)
	if err := ledger.DefineMaterial(impl.EnchantMaterial{MaterialID: "", Attribute: "power", Value: 1, Cost: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineMaterial with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.DefineMaterial(impl.EnchantMaterial{MaterialID: "gem", Attribute: "", Value: 1, Cost: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineMaterial with an empty attribute = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.DefineMaterial(impl.EnchantMaterial{MaterialID: "gem", Attribute: "haste", Value: 0, Cost: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineMaterial with a zero value = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.DefineMaterial(impl.EnchantMaterial{MaterialID: "gem", Attribute: "haste", Value: 1, Cost: -1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineMaterial with a negative cost = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.DefineMaterial(impl.EnchantMaterial{MaterialID: "ore", Attribute: "power", Value: 3, Cost: 2}); !errors.Is(err, impl.ErrMaterialExists) {
		t.Fatalf("duplicate DefineMaterial = %v, want ErrMaterialExists", err)
	}
	if err := ledger.GrantMaterial("alice", "gem", 1); !errors.Is(err, impl.ErrMaterialUndefined) {
		t.Fatalf("GrantMaterial for an unknown material = %v, want ErrMaterialUndefined", err)
	}
	if err := ledger.GrantMaterial("", "ore", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GrantMaterial with an empty player = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.GrantMaterial("alice", "ore", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GrantMaterial with zero units = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.GrantMaterial("alice", "ore", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GrantMaterial with negative units = %v, want ErrInvalidArgument", err)
	}
	grantEnchantMaterial(t, ledger, "alice", "ore", 3)
	grantEnchantMaterial(t, ledger, "alice", "ore", 2)
	if got := ledger.MaterialBalance("alice", "ore"); got != 5 {
		t.Fatalf("MaterialBalance(alice, ore) = %d, want 5", got)
	}
	holdings := ledger.PlayerMaterials("alice")
	if len(holdings) != 1 || holdings[0].MaterialID != "ore" || holdings[0].Units != 5 {
		t.Fatalf("PlayerMaterials(alice) = %+v, want ore at 5", holdings)
	}
	stats := ledger.Stats()
	if stats.Materials != 1 || stats.Grants != 5 || stats.Rejected != 9 {
		t.Fatalf("Stats() = %+v, want one material, five granted units and nine rejections", stats)
	}
}

func TestRegisterItemIndexesBaseAttributes(t *testing.T) {
	ledger := newEnchantLedger(t, testEnchantConfig())
	first := registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 2}, {Name: "stamina", Value: 1}})
	if first.Revision != 1 || first.Level != 0 || len(first.Attributes) != 2 {
		t.Fatalf("RegisterItem(item-a) = %+v, want revision 1 at level 0", first)
	}
	second := registerEnchantItem(t, ledger, "item-b", "bob", []impl.AttributeValue{{Name: "power", Value: 5}})
	if second.Revision != 2 || second.PlayerID != "bob" {
		t.Fatalf("RegisterItem(item-b) = %+v, want revision 2 owned by bob", second)
	}
	if got := ledger.PlayerItems("alice"); len(got) != 1 || got[0].ItemID != "item-a" {
		t.Fatalf("PlayerItems(alice) = %+v, want item-a only", got)
	}
	if got := ledger.ItemCount("bob"); got != 1 {
		t.Fatalf("ItemCount(bob) = %d, want 1", got)
	}
	if got := ledger.ItemsByAttribute("power", 4); len(got) != 1 || got[0] != "item-b" {
		t.Fatalf("ItemsByAttribute(power, 4) = %+v, want item-b", got)
	}
	if got := ledger.ItemsByAttribute("power", 1); len(got) != 2 || got[0] != "item-a" || got[1] != "item-b" {
		t.Fatalf("ItemsByAttribute(power, 1) = %+v, want item-a then item-b", got)
	}
	if got := ledger.AttributeCount("power"); got != 2 {
		t.Fatalf("AttributeCount(power) = %d, want 2", got)
	}
	if got := ledger.AttributeCount("stamina"); got != 1 {
		t.Fatalf("AttributeCount(stamina) = %d, want 1", got)
	}
	if _, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: "item-a", PlayerID: "carol"}); !errors.Is(err, impl.ErrItemExists) {
		t.Fatalf("duplicate RegisterItem = %v, want ErrItemExists", err)
	}
	if _, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: "", PlayerID: "carol"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterItem with an empty item = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: "item-c", PlayerID: ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterItem with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: "item-c", PlayerID: "alice", BaseAttributes: []impl.AttributeValue{{Name: "power", Value: 1}, {Name: "power", Value: 2}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterItem with duplicate base attributes = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: "item-c", PlayerID: "alice", BaseAttributes: []impl.AttributeValue{{Name: "a", Value: 1}, {Name: "b", Value: 1}, {Name: "c", Value: 1}, {Name: "d", Value: 1}}}); !errors.Is(err, impl.ErrAttributeLimit) {
		t.Fatalf("RegisterItem beyond the attribute ceiling = %v, want ErrAttributeLimit", err)
	}
	if _, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: "item-c", PlayerID: "alice", BaseAttributes: []impl.AttributeValue{{Name: "power", Value: 0}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterItem with a non-positive attribute = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Items != 2 || stats.Players != 2 || stats.Attributes != 2 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want two indexed items and six rejections", stats)
	}
}

func TestEnchantConsumesMaterialAndRaisesAttribute(t *testing.T) {
	ledger := newEnchantLedger(t, testEnchantConfig())
	defineEnchantMaterial(t, ledger, "ore", "power", 3, 2)
	grantEnchantMaterial(t, ledger, "alice", "ore", 5)
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	first := enchantItem(t, ledger, "item-a", "ore")
	if first.Consumed != 2 || first.Level != 1 || first.Revision != 2 || len(first.Attributes) != 1 || first.Attributes[0].Value != 4 {
		t.Fatalf("Enchant = %+v, want power 4 at level 1 and revision 2", first)
	}
	if got := ledger.MaterialBalance("alice", "ore"); got != 3 {
		t.Fatalf("MaterialBalance after the first enchant = %d, want 3", got)
	}
	second := enchantItem(t, ledger, "item-a", "ore")
	if second.Level != 2 || second.Revision != 3 || second.Attributes[0].Value != 7 {
		t.Fatalf("second Enchant = %+v, want power 7 at level 2 and revision 3", second)
	}
	if got := ledger.MaterialBalance("alice", "ore"); got != 1 {
		t.Fatalf("MaterialBalance after the second enchant = %d, want 1", got)
	}
	if _, err := ledger.Enchant("item-a", "ore"); !errors.Is(err, impl.ErrMaterialShort) {
		t.Fatalf("Enchant without enough material = %v, want ErrMaterialShort", err)
	}
	stored, ok := ledger.Item("item-a")
	if !ok || stored.Level != 2 || stored.Revision != 3 || len(stored.Attributes) != 1 || stored.Attributes[0].Value != 7 {
		t.Fatalf("Item after the rejected enchant = %+v/%v, want level 2 at revision 3", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Enchants != 2 || stats.Rejected != 1 || stats.Items != 1 || stats.Attributes != 1 {
		t.Fatalf("Stats() = %+v, want two enchants and one rejection", stats)
	}
}

func TestRemoveEnchantRollsBackLastAttribute(t *testing.T) {
	ledger := newEnchantLedger(t, testEnchantConfig())
	defineEnchantMaterial(t, ledger, "ore", "power", 3, 2)
	grantEnchantMaterial(t, ledger, "alice", "ore", 10)
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	enchantItem(t, ledger, "item-a", "ore")
	enchantItem(t, ledger, "item-a", "ore")
	first, err := ledger.RemoveEnchant("item-a")
	if err != nil {
		t.Fatalf("RemoveEnchant: %v", err)
	}
	if first.Level != 1 || first.Revision != 4 || first.Attributes[0].Value != 4 {
		t.Fatalf("RemoveEnchant = %+v, want power 4 at level 1 and revision 4", first)
	}
	second, err := ledger.RemoveEnchant("item-a")
	if err != nil {
		t.Fatalf("second RemoveEnchant: %v", err)
	}
	if second.Level != 0 || second.Revision != 5 || second.Attributes[0].Value != 1 {
		t.Fatalf("second RemoveEnchant = %+v, want the base power at level 0", second)
	}
	if _, err := ledger.RemoveEnchant("item-a"); !errors.Is(err, impl.ErrItemState) {
		t.Fatalf("RemoveEnchant at level 0 = %v, want ErrItemState", err)
	}
	if got := ledger.MaterialBalance("alice", "ore"); got != 6 {
		t.Fatalf("MaterialBalance = %d, want the consumed material not refunded", got)
	}
	stats := ledger.Stats()
	if stats.Enchants != 2 || stats.Removals != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two enchants, two removals and one rejection", stats)
	}
}

func TestEnchantRejectsLevelAndAttributeLimits(t *testing.T) {
	cfg := testEnchantConfig()
	cfg.MaxLevel = 1
	cfg.MaxAttributes = 1
	ledger := newEnchantLedger(t, cfg)
	defineEnchantMaterial(t, ledger, "ore", "power", 2, 1)
	defineEnchantMaterial(t, ledger, "gem", "haste", 3, 1)
	grantEnchantMaterial(t, ledger, "alice", "ore", 10)
	grantEnchantMaterial(t, ledger, "alice", "gem", 10)
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	first := enchantItem(t, ledger, "item-a", "ore")
	if first.Level != 1 || first.Attributes[0].Value != 3 {
		t.Fatalf("Enchant at the attribute ceiling = %+v, want a merged power attribute", first)
	}
	if _, err := ledger.Enchant("item-a", "ore"); !errors.Is(err, impl.ErrLevelLimit) {
		t.Fatalf("Enchant beyond the level ceiling = %v, want ErrLevelLimit", err)
	}
	registerEnchantItem(t, ledger, "item-b", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	if _, err := ledger.Enchant("item-b", "gem"); !errors.Is(err, impl.ErrAttributeLimit) {
		t.Fatalf("Enchant with a new attribute at the ceiling = %v, want ErrAttributeLimit", err)
	}
	if got := ledger.MaterialBalance("alice", "gem"); got != 10 {
		t.Fatalf("MaterialBalance after the rejected enchant = %d, want the cost untouched", got)
	}
	rolled, err := ledger.RemoveEnchant("item-a")
	if err != nil {
		t.Fatalf("RemoveEnchant: %v", err)
	}
	if rolled.Level != 0 || rolled.Attributes[0].Value != 1 {
		t.Fatalf("RemoveEnchant after a merge = %+v, want the base power restored", rolled)
	}
	stats := ledger.Stats()
	if stats.Enchants != 1 || stats.Removals != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one enchant, one removal and two rejections", stats)
	}
}

func TestDismantleRemovesItemFromIndex(t *testing.T) {
	ledger := newEnchantLedger(t, testEnchantConfig())
	defineEnchantMaterial(t, ledger, "ore", "power", 2, 1)
	grantEnchantMaterial(t, ledger, "alice", "ore", 10)
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	enchantItem(t, ledger, "item-a", "ore")
	if got := ledger.ItemsByAttribute("power", 1); len(got) != 1 || got[0] != "item-a" {
		t.Fatalf("ItemsByAttribute before dismantle = %+v, want item-a", got)
	}
	if err := ledger.Dismantle("item-a"); err != nil {
		t.Fatalf("Dismantle: %v", err)
	}
	if _, ok := ledger.Item("item-a"); ok {
		t.Fatal("Item reported a dismantled item")
	}
	if got := ledger.PlayerItems("alice"); len(got) != 0 {
		t.Fatalf("PlayerItems after dismantle = %+v, want none", got)
	}
	if got := ledger.ItemCount("alice"); got != 0 {
		t.Fatalf("ItemCount after dismantle = %d, want 0", got)
	}
	if got := ledger.ItemsByAttribute("power", 1); len(got) != 0 {
		t.Fatalf("ItemsByAttribute after dismantle = %+v, want none", got)
	}
	if got := ledger.AttributeCount("power"); got != 0 {
		t.Fatalf("AttributeCount after dismantle = %d, want 0", got)
	}
	if got := ledger.Attributes("item-a"); len(got) != 0 {
		t.Fatalf("Attributes after dismantle = %+v, want none", got)
	}
	if err := ledger.Dismantle("item-a"); !errors.Is(err, impl.ErrItemMissing) {
		t.Fatalf("repeated Dismantle = %v, want ErrItemMissing", err)
	}
	compacted, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.EntriesBefore != 1 || compacted.EntriesAfter != 0 || compacted.Dropped != 1 || compacted.Generation != 2 {
		t.Fatalf("Compact = %+v, want the tombstone purged at generation 2", compacted)
	}
	restored := registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	if restored.Revision != 4 || restored.Level != 0 {
		t.Fatalf("RegisterItem after compaction = %+v, want a fresh item at revision 4", restored)
	}
	stats := ledger.Stats()
	if stats.Items != 1 || stats.Dismantled != 1 || stats.Enchants != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one live item and one dismantle", stats)
	}
	again, err := ledger.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if again.Dropped != 0 || again.Generation != 2 {
		t.Fatalf("empty Compact = %+v, want no change", again)
	}
}

func TestItemCapacityLimit(t *testing.T) {
	cfg := testEnchantConfig()
	cfg.MaxItems = 2
	ledger := newEnchantLedger(t, cfg)
	registerEnchantItem(t, ledger, "item-a", "alice", nil)
	registerEnchantItem(t, ledger, "item-b", "alice", nil)
	if _, err := ledger.RegisterItem(impl.EnchantItemRequest{ItemID: "item-c", PlayerID: "alice"}); !errors.Is(err, impl.ErrItemLimit) {
		t.Fatalf("RegisterItem at the item limit = %v, want ErrItemLimit", err)
	}
	if err := ledger.Dismantle("item-a"); err != nil {
		t.Fatalf("Dismantle: %v", err)
	}
	third := registerEnchantItem(t, ledger, "item-c", "alice", nil)
	if third.Revision != 4 {
		t.Fatalf("RegisterItem after dismantle = %+v, want revision 4", third)
	}
	if got := ledger.ItemCount("alice"); got != 2 {
		t.Fatalf("ItemCount(alice) = %d, want two live items", got)
	}
	if got := ledger.PlayerItems("alice"); len(got) != 2 || got[0].ItemID != "item-b" || got[1].ItemID != "item-c" {
		t.Fatalf("PlayerItems(alice) = %+v, want item-b then item-c", got)
	}
	stats := ledger.Stats()
	if stats.Items != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two live items and one rejection", stats)
	}
}

func TestMaterialCapacityLimit(t *testing.T) {
	cfg := testEnchantConfig()
	cfg.MaxMaterials = 1
	ledger := newEnchantLedger(t, cfg)
	defineEnchantMaterial(t, ledger, "ore", "power", 1, 1)
	if err := ledger.DefineMaterial(impl.EnchantMaterial{MaterialID: "gem", Attribute: "haste", Value: 1, Cost: 1}); !errors.Is(err, impl.ErrMaterialLimit) {
		t.Fatalf("DefineMaterial at the material limit = %v, want ErrMaterialLimit", err)
	}
	if got := ledger.Materials(); len(got) != 1 || got[0].MaterialID != "ore" {
		t.Fatalf("Materials() = %+v, want ore only", got)
	}
	stats := ledger.Stats()
	if stats.Materials != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one material and one rejection", stats)
	}
}

func TestCompactDropsZeroMaterialBalances(t *testing.T) {
	ledger := newEnchantLedger(t, testEnchantConfig())
	defineEnchantMaterial(t, ledger, "ore", "power", 2, 2)
	grantEnchantMaterial(t, ledger, "alice", "ore", 4)
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	enchantItem(t, ledger, "item-a", "ore")
	enchantItem(t, ledger, "item-a", "ore")
	if got := ledger.MaterialBalance("alice", "ore"); got != 0 {
		t.Fatalf("MaterialBalance = %d, want 0 after two enchants", got)
	}
	if err := ledger.Dismantle("item-a"); err != nil {
		t.Fatalf("Dismantle: %v", err)
	}
	compacted, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.EntriesBefore != 1 || compacted.EntriesAfter != 0 || compacted.Dropped != 1 || compacted.MaterialsDropped != 1 || compacted.Generation != 2 {
		t.Fatalf("Compact = %+v, want the tombstone and the zero balance purged", compacted)
	}
	if got := ledger.MaterialBalance("alice", "ore"); got != 0 {
		t.Fatalf("MaterialBalance after compaction = %d, want 0", got)
	}
	if got := ledger.PlayerMaterials("alice"); len(got) != 0 {
		t.Fatalf("PlayerMaterials after compaction = %+v, want none", got)
	}
	stats := ledger.Stats()
	if stats.Items != 0 || stats.Players != 0 || stats.Materials != 1 || stats.Enchants != 2 {
		t.Fatalf("Stats() = %+v, want no live items but the material definition kept", stats)
	}
	again, err := ledger.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if again.Dropped != 0 || again.MaterialsDropped != 0 || again.Generation != 2 {
		t.Fatalf("empty Compact = %+v, want no change", again)
	}
}

func TestSnapshotRoundTripKeepsEnchantLedger(t *testing.T) {
	cfg := testEnchantConfig()
	ledger := newEnchantLedger(t, cfg)
	defineEnchantMaterial(t, ledger, "ore", "power", 3, 2)
	grantEnchantMaterial(t, ledger, "alice", "ore", 7)
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	enchantItem(t, ledger, "item-a", "ore")
	enchantItem(t, ledger, "item-a", "ore")
	defineEnchantMaterial(t, ledger, "gem", "haste", 2, 1)
	grantEnchantMaterial(t, ledger, "bob", "gem", 2)
	registerEnchantItem(t, ledger, "item-b", "bob", []impl.AttributeValue{{Name: "haste", Value: 1}})
	enchantItem(t, ledger, "item-b", "gem")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewInventoryEnchantLedger(impl.EnchantConfig{
		MaxItems:      2,
		MaxMaterials:  1,
		MaxLevel:      1,
		MaxAttributes: 1,
		CompactBudget: 2,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Items != 2 || stats.Players != 2 || stats.Materials != 2 || stats.Attributes != 2 || stats.Grants != 9 || stats.Enchants != 3 {
		t.Fatalf("Stats() after restore = %+v, want both items and materials", stats)
	}
	item, ok := fresh.Item("item-a")
	if !ok || item.Level != 2 || item.Revision != 3 || len(item.Attributes) != 1 || item.Attributes[0].Value != 7 {
		t.Fatalf("Item(item-a) after restore = %+v/%v, want power 7 at level 2", item, ok)
	}
	if got := fresh.MaterialBalance("alice", "ore"); got != 3 {
		t.Fatalf("MaterialBalance(alice, ore) after restore = %d, want 3", got)
	}
	if got := fresh.MaterialBalance("bob", "gem"); got != 1 {
		t.Fatalf("MaterialBalance(bob, gem) after restore = %d, want 1", got)
	}
	if got := fresh.PlayerMaterials("alice"); len(got) != 1 || got[0].MaterialID != "ore" || got[0].Units != 3 {
		t.Fatalf("PlayerMaterials(alice) after restore = %+v, want ore at 3", got)
	}
	if got := fresh.ItemsByAttribute("power", 7); len(got) != 1 || got[0] != "item-a" {
		t.Fatalf("ItemsByAttribute(power, 7) after restore = %+v, want item-a", got)
	}
	if got := fresh.ItemsByAttribute("haste", 3); len(got) != 1 || got[0] != "item-b" {
		t.Fatalf("ItemsByAttribute(haste, 3) after restore = %+v, want item-b", got)
	}
	if got := fresh.Attributes("item-a"); len(got) != 1 || got[0].Name != "power" || got[0].Value != 7 {
		t.Fatalf("Attributes(item-a) after restore = %+v, want power 7", got)
	}
	third := enchantItem(t, fresh, "item-a", "ore")
	if third.Level != 3 || third.Revision != 6 || third.Attributes[0].Value != 10 {
		t.Fatalf("Enchant after restore = %+v, want power 10 at level 3 and revision 6", third)
	}
	rolled, err := fresh.RemoveEnchant("item-a")
	if err != nil {
		t.Fatalf("RemoveEnchant after restore: %v", err)
	}
	if rolled.Level != 2 || rolled.Revision != 7 || rolled.Attributes[0].Value != 7 {
		t.Fatalf("RemoveEnchant after restore = %+v, want power 7 at level 2", rolled)
	}
	added := registerEnchantItem(t, fresh, "item-c", "alice", []impl.AttributeValue{{Name: "stamina", Value: 2}})
	if added.Revision != 8 || added.Level != 0 {
		t.Fatalf("RegisterItem after restore = %+v, want revision 8", added)
	}
	if err := fresh.Dismantle("item-b"); err != nil {
		t.Fatalf("Dismantle after restore: %v", err)
	}
	compacted, err := fresh.Compact()
	if err != nil {
		t.Fatalf("Compact after restore: %v", err)
	}
	if compacted.EntriesBefore != 3 || compacted.EntriesAfter != 2 || compacted.Dropped != 1 || compacted.Generation != 2 {
		t.Fatalf("Compact after restore = %+v, want the dismantled item purged", compacted)
	}
	if got := fresh.ItemsByAttribute("haste", 1); len(got) != 0 {
		t.Fatalf("ItemsByAttribute(haste) after dismantle = %+v, want none", got)
	}
	stats = fresh.Stats()
	if stats.Items != 2 || stats.Players != 1 || stats.Enchants != 4 || stats.Removals != 1 || stats.Dismantled != 1 {
		t.Fatalf("Stats() after restore operations = %+v", stats)
	}
}

func TestRestoreRejectsUnreadableEnchantPayload(t *testing.T) {
	ledger := newEnchantLedger(t, testEnchantConfig())
	defineEnchantMaterial(t, ledger, "ore", "power", 1, 1)
	grantEnchantMaterial(t, ledger, "alice", "ore", 5)
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 1}})
	enchantItem(t, ledger, "item-a", "ore")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-enchant-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if stored, ok := ledger.Item("item-a"); !ok || stored.Level != 1 || stored.Revision != 2 {
			t.Fatalf("Item after rejected payload %d = %+v/%v, want the live enchant", i, stored, ok)
		}
		if got := ledger.MaterialBalance("alice", "ore"); got != 4 {
			t.Fatalf("MaterialBalance after rejected payload %d = %d, want 4", i, got)
		}
		if got := ledger.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	second := enchantItem(t, ledger, "item-a", "ore")
	if second.Level != 2 || second.Revision != 3 || second.Attributes[0].Value != 3 {
		t.Fatalf("Enchant after rejected payloads = %+v, want level 2 at revision 3", second)
	}
	stats := ledger.Stats()
	if stats.Enchants != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live ledger untouched", stats)
	}
}

func TestParallelEnchantsForSeparateItems(t *testing.T) {
	cfg := testEnchantConfig()
	cfg.MaxItems = 16
	ledger := newEnchantLedger(t, cfg)
	defineEnchantMaterial(t, ledger, "ore", "power", 1, 1)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		playerID := fmt.Sprintf("player-%d", i)
		itemID := fmt.Sprintf("item-%d", i)
		grantEnchantMaterial(t, ledger, playerID, "ore", 3)
		registerEnchantItem(t, ledger, itemID, playerID, []impl.AttributeValue{{Name: "power", Value: 1}})
	}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			itemID := fmt.Sprintf("item-%d", index)
			if _, err := ledger.Enchant(itemID, "ore"); err != nil {
				failures <- fmt.Errorf("Enchant(%s): %w", itemID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel enchant: %v", err)
	}
	for i := 0; i < 6; i++ {
		playerID := fmt.Sprintf("player-%d", i)
		itemID := fmt.Sprintf("item-%d", i)
		stored, ok := ledger.Item(itemID)
		if !ok || stored.Level != 1 || stored.Revision <= 6 || len(stored.Attributes) != 1 || stored.Attributes[0].Value != 2 {
			t.Fatalf("Item(%s) = %+v/%v, want power 2 at level 1", itemID, stored, ok)
		}
		if got := ledger.MaterialBalance(playerID, "ore"); got != 2 {
			t.Fatalf("MaterialBalance(%s) = %d, want 2", playerID, got)
		}
	}
	stats := ledger.Stats()
	if stats.Items != 6 || stats.Players != 6 || stats.Enchants != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent enchants", stats)
	}
}

func TestAttributeQueriesKeepOrderAndThresholds(t *testing.T) {
	ledger := newEnchantLedger(t, testEnchantConfig())
	defineEnchantMaterial(t, ledger, "ore", "power", 2, 1)
	defineEnchantMaterial(t, ledger, "gem", "haste", 1, 1)
	registerEnchantItem(t, ledger, "item-b", "alice", []impl.AttributeValue{{Name: "haste", Value: 1}})
	registerEnchantItem(t, ledger, "item-a", "alice", []impl.AttributeValue{{Name: "power", Value: 2}})
	registerEnchantItem(t, ledger, "item-c", "alice", []impl.AttributeValue{{Name: "power", Value: 5}, {Name: "haste", Value: 2}})
	if got := ledger.ItemsByAttribute("power", 1); len(got) != 2 || got[0] != "item-a" || got[1] != "item-c" {
		t.Fatalf("ItemsByAttribute(power, 1) = %+v, want item-a then item-c", got)
	}
	if got := ledger.ItemsByAttribute("power", 5); len(got) != 1 || got[0] != "item-c" {
		t.Fatalf("ItemsByAttribute(power, 5) = %+v, want item-c", got)
	}
	if got := ledger.ItemsByAttribute("power", 6); len(got) != 0 {
		t.Fatalf("ItemsByAttribute(power, 6) = %+v, want none", got)
	}
	if got := ledger.ItemsByAttribute("haste", 1); len(got) != 2 || got[0] != "item-b" || got[1] != "item-c" {
		t.Fatalf("ItemsByAttribute(haste, 1) = %+v, want item-b then item-c", got)
	}
	if got := ledger.ItemsByAttribute("haste", 2); len(got) != 1 || got[0] != "item-c" {
		t.Fatalf("ItemsByAttribute(haste, 2) = %+v, want item-c", got)
	}
	if got := ledger.AttributeCount("power"); got != 2 {
		t.Fatalf("AttributeCount(power) = %d, want 2", got)
	}
	if got := ledger.AttributeCount("haste"); got != 2 {
		t.Fatalf("AttributeCount(haste) = %d, want 2", got)
	}
	if got := ledger.AttributeCount("unknown"); got != 0 {
		t.Fatalf("AttributeCount(unknown) = %d, want 0", got)
	}
	attributes := ledger.Attributes("item-c")
	if len(attributes) != 2 || attributes[0].Name != "haste" || attributes[0].Value != 2 || attributes[1].Name != "power" || attributes[1].Value != 5 {
		t.Fatalf("Attributes(item-c) = %+v, want haste then power", attributes)
	}
	stats := ledger.Stats()
	if stats.Items != 3 || stats.Players != 1 || stats.Attributes != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three indexed items", stats)
	}
}
