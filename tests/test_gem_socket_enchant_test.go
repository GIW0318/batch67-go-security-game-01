package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-gem-socket-enchant"
)

func testSocketConfig() impl.SocketConfig {
	return impl.SocketConfig{
		MaxItems:    8,
		MaxSockets:  3,
		MaxGemTier:  5,
		MaxEnchants: 3,
	}
}

func addTestItem(t *testing.T, l *impl.SocketEnchantLedger, id string, sockets int) impl.SocketItem {
	t.Helper()
	item, err := l.AddItem(id, "alice", sockets)
	if err != nil {
		t.Fatalf("AddItem(%q) failed: %v", id, err)
	}
	return item
}

func addTestGem(t *testing.T, l *impl.SocketEnchantLedger, id, kind string, tier int) impl.Gem {
	t.Helper()
	gem, err := l.AddGem(id, kind, tier)
	if err != nil {
		t.Fatalf("AddGem(%q) failed: %v", id, err)
	}
	return gem
}

func TestAddItemStartsEmpty(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	item := addTestItem(t, l, "blade", 2)
	if item.ID != "blade" || item.Owner != "alice" || item.Sockets != 2 ||
		item.Filled != 0 || item.Enchant != "" {
		t.Fatalf("item = %+v, want a two-socket empty item", item)
	}
	stored, ok := l.Item("blade")
	if !ok || stored.Sockets != 2 || stored.Filled != 0 {
		t.Fatalf("stored item = %+v/%v, want the empty blade", stored, ok)
	}
	if slots := l.Slots("blade"); len(slots) != 0 {
		t.Fatalf("slots = %+v, want no filled sockets", slots)
	}
	if stats := l.Stats(); stats.Items != 1 || stats.Socketed != 0 {
		t.Fatalf("stats = %+v, want one item without gems", stats)
	}
}

func TestConfigureReplacesSocketBounds(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	cfg := impl.SocketConfig{
		MaxItems:    12,
		MaxSockets:  4,
		MaxGemTier:  8,
		MaxEnchants: 6,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		addTestItem(t, l, fmt.Sprintf("item-cfg-%02d", i), 4)
	}
	if stats := l.Stats(); stats.Items != 12 {
		t.Fatalf("stats = %+v, want twelve items under the new bound", stats)
	}
}

func TestAddItemRejectsEmptyAndBadSocketCount(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	if _, err := l.AddItem("", "alice", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AddItem("blade", "", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty owner error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AddItem("blade", "alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero sockets error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AddItem("blade", "alice", 4); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("too many sockets error = %v, want ErrInvalidArgument", err)
	}
	addTestItem(t, l, "blade", 2)
	if _, err := l.AddItem("blade", "bob", 1); !errors.Is(err, impl.ErrItemExists) {
		t.Fatalf("duplicate item error = %v, want ErrItemExists", err)
	}
	if stats := l.Stats(); stats.Items != 1 {
		t.Fatalf("stats = %+v, want one item after rejected additions", stats)
	}
}

func TestAddGemAndSocketFillsSlot(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 2)
	addTestGem(t, l, "ruby", "fire", 3)
	result, err := l.Socket("blade", 0, "ruby")
	if err != nil {
		t.Fatalf("Socket failed: %v", err)
	}
	if result.ItemID != "blade" || result.Index != 0 || result.Gem != "ruby" || result.Kind != "fire" || result.Action != "socket" {
		t.Fatalf("result = %+v, want ruby socketed at index zero", result)
	}
	item, ok := l.Item("blade")
	if !ok || item.Filled != 1 {
		t.Fatalf("item = %+v/%v, want one filled socket", item, ok)
	}
	gem, ok := l.Gem("ruby")
	if !ok || !gem.Socketed {
		t.Fatalf("gem = %+v/%v, want ruby socketed", gem, ok)
	}
	slot, ok := l.Slot("blade", 0)
	if !ok || slot.Gem != "ruby" || slot.Kind != "fire" || slot.Tier != 3 {
		t.Fatalf("slot = %+v/%v, want the ruby slot", slot, ok)
	}
	if count := l.KindCount("blade", "fire"); count != 1 {
		t.Fatalf("kind count = %d, want 1", count)
	}
	if bonus := l.TierBonus("blade"); bonus != 3 {
		t.Fatalf("tier bonus = %d, want 3", bonus)
	}
	if stats := l.Stats(); stats.Socketed != 1 {
		t.Fatalf("stats = %+v, want one socketing", stats)
	}
}

func TestUnsocketReturnsGem(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 2)
	addTestGem(t, l, "ruby", "fire", 3)
	if _, err := l.Socket("blade", 0, "ruby"); err != nil {
		t.Fatalf("Socket failed: %v", err)
	}
	result, err := l.Unsocket("blade", 0)
	if err != nil {
		t.Fatalf("Unsocket failed: %v", err)
	}
	if result.Gem != "ruby" || result.Action != "unsocket" {
		t.Fatalf("result = %+v, want ruby unsocketed", result)
	}
	item, ok := l.Item("blade")
	if !ok || item.Filled != 0 {
		t.Fatalf("item = %+v/%v, want no filled sockets", item, ok)
	}
	gem, ok := l.Gem("ruby")
	if !ok || gem.Socketed {
		t.Fatalf("gem = %+v/%v, want ruby free", gem, ok)
	}
	if _, ok := l.Slot("blade", 0); ok {
		t.Fatalf("slot zero must be empty after unsocket")
	}
	if stats := l.Stats(); stats.Unsocketed != 1 || stats.Socketed != 1 {
		t.Fatalf("stats = %+v, want one socket and one unsocket", stats)
	}
}

func TestSwapReplacesGemAndFreesOld(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 1)
	addTestGem(t, l, "ruby", "fire", 3)
	addTestGem(t, l, "emerald", "nature", 4)
	if _, err := l.Socket("blade", 0, "ruby"); err != nil {
		t.Fatalf("Socket failed: %v", err)
	}
	result, err := l.Swap("blade", 0, "emerald")
	if err != nil {
		t.Fatalf("Swap failed: %v", err)
	}
	if result.Gem != "emerald" || result.Kind != "nature" || result.Action != "swap" {
		t.Fatalf("result = %+v, want emerald swapped in", result)
	}
	oldGem, ok := l.Gem("ruby")
	if !ok || oldGem.Socketed {
		t.Fatalf("old gem = %+v/%v, want ruby freed", oldGem, ok)
	}
	newGem, ok := l.Gem("emerald")
	if !ok || !newGem.Socketed {
		t.Fatalf("new gem = %+v/%v, want emerald socketed", newGem, ok)
	}
	if bonus := l.TierBonus("blade"); bonus != 4 {
		t.Fatalf("tier bonus = %d, want the emerald tier 4", bonus)
	}
	if stats := l.Stats(); stats.Reforges != 1 {
		t.Fatalf("stats = %+v, want one reforge", stats)
	}
}

func TestEnchantAppliesAndClears(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 2)
	item, err := l.Enchant("blade", "fire")
	if err != nil {
		t.Fatalf("Enchant failed: %v", err)
	}
	if item.Enchant != "fire" {
		t.Fatalf("item = %+v, want the fire enchant", item)
	}
	if enchant := l.EnchantOf("blade"); enchant != "fire" {
		t.Fatalf("enchant = %q, want fire", enchant)
	}
	item, err = l.ClearEnchant("blade")
	if err != nil {
		t.Fatalf("ClearEnchant failed: %v", err)
	}
	if item.Enchant != "" {
		t.Fatalf("item after clear = %+v, want no enchant", item)
	}
	if enchant := l.EnchantOf("blade"); enchant != "" {
		t.Fatalf("enchant after clear = %q, want empty", enchant)
	}
}

func TestSocketRejectsOccupiedSlot(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 2)
	addTestGem(t, l, "ruby", "fire", 3)
	addTestGem(t, l, "emerald", "nature", 4)
	if _, err := l.Socket("blade", 0, "ruby"); err != nil {
		t.Fatalf("first socket failed: %v", err)
	}
	if _, err := l.Socket("blade", 0, "emerald"); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("occupied slot error = %v, want ErrSlotOccupied", err)
	}
	gem, ok := l.Gem("emerald")
	if !ok || gem.Socketed {
		t.Fatalf("gem = %+v/%v, want emerald still free", gem, ok)
	}
	slot, ok := l.Slot("blade", 0)
	if !ok || slot.Gem != "ruby" {
		t.Fatalf("slot = %+v/%v, want the original ruby", slot, ok)
	}
}

func TestSocketRejectsUnknownItemGemAndIndex(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 1)
	addTestGem(t, l, "ruby", "fire", 3)
	if _, err := l.Socket("missing", 0, "ruby"); !errors.Is(err, impl.ErrItemNotFound) {
		t.Fatalf("unknown item error = %v, want ErrItemNotFound", err)
	}
	if _, err := l.Socket("blade", 0, "missing"); !errors.Is(err, impl.ErrGemNotFound) {
		t.Fatalf("unknown gem error = %v, want ErrGemNotFound", err)
	}
	if _, err := l.Socket("blade", 1, "ruby"); !errors.Is(err, impl.ErrSlotRange) {
		t.Fatalf("slot range error = %v, want ErrSlotRange", err)
	}
	if item, ok := l.Item("blade"); !ok || item.Filled != 0 {
		t.Fatalf("item = %+v/%v, want no socketed gems", item, ok)
	}
}

func TestSocketRejectsReusedGem(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 1)
	addTestItem(t, l, "helm", 1)
	addTestGem(t, l, "ruby", "fire", 3)
	if _, err := l.Socket("blade", 0, "ruby"); err != nil {
		t.Fatalf("first socket failed: %v", err)
	}
	if _, err := l.Socket("helm", 0, "ruby"); !errors.Is(err, impl.ErrGemSocketed) {
		t.Fatalf("reused gem error = %v, want ErrGemSocketed", err)
	}
	if item, ok := l.Item("helm"); !ok || item.Filled != 0 {
		t.Fatalf("helm = %+v/%v, want no socketed gem", item, ok)
	}
	if stats := l.Stats(); stats.Socketed != 1 {
		t.Fatalf("stats = %+v, want one socketing", stats)
	}
}

func TestAddItemEnforcesItemCap(t *testing.T) {
	cfg := testSocketConfig()
	cfg.MaxItems = 2
	l := impl.NewSocketEnchantLedger(cfg)
	addTestItem(t, l, "blade", 2)
	addTestItem(t, l, "helm", 2)
	if _, err := l.AddItem("boots", "alice", 2); !errors.Is(err, impl.ErrItemCap) {
		t.Fatalf("item cap error = %v, want ErrItemCap", err)
	}
	if stats := l.Stats(); stats.Items != 2 {
		t.Fatalf("stats = %+v, want two items", stats)
	}
	if _, err := l.RemoveItem("blade"); err != nil {
		t.Fatalf("RemoveItem failed: %v", err)
	}
	addTestItem(t, l, "boots", 2)
	if stats := l.Stats(); stats.Items != 2 {
		t.Fatalf("stats after capacity was released = %+v, want two items", stats)
	}
}

func TestEnchantEnforcesVarietyCap(t *testing.T) {
	cfg := testSocketConfig()
	cfg.MaxEnchants = 2
	l := impl.NewSocketEnchantLedger(cfg)
	addTestItem(t, l, "blade", 1)
	addTestItem(t, l, "helm", 1)
	addTestItem(t, l, "boots", 1)
	if _, err := l.Enchant("blade", "fire"); err != nil {
		t.Fatalf("first enchant failed: %v", err)
	}
	if _, err := l.Enchant("helm", "ice"); err != nil {
		t.Fatalf("second enchant failed: %v", err)
	}
	if _, err := l.Enchant("boots", "holy"); !errors.Is(err, impl.ErrEnchantCap) {
		t.Fatalf("enchant cap error = %v, want ErrEnchantCap", err)
	}
	if enchant := l.EnchantOf("boots"); enchant != "" {
		t.Fatalf("boots enchant = %q, want empty", enchant)
	}
	if _, err := l.Enchant("boots", "fire"); err != nil {
		t.Fatalf("reusing an existing enchant should succeed: %v", err)
	}
}

func TestSnapshotRestoresSocketsAndEnchant(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 2)
	addTestGem(t, l, "ruby", "fire", 3)
	addTestGem(t, l, "emerald", "nature", 4)
	if _, err := l.Socket("blade", 0, "ruby"); err != nil {
		t.Fatalf("Socket failed: %v", err)
	}
	if _, err := l.Enchant("blade", "fire"); err != nil {
		t.Fatalf("Enchant failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSocketEnchantLedger(testSocketConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	item, ok := restored.Item("blade")
	if !ok || item.Filled != 1 || item.Enchant != "fire" || item.Sockets != 2 {
		t.Fatalf("restored item = %+v/%v, want one gem and the fire enchant", item, ok)
	}
	slot, ok := restored.Slot("blade", 0)
	if !ok || slot.Gem != "ruby" || slot.Tier != 3 {
		t.Fatalf("restored slot = %+v/%v, want the ruby", slot, ok)
	}
	if bonus := restored.TierBonus("blade"); bonus != 3 {
		t.Fatalf("restored tier bonus = %d, want 3", bonus)
	}
	if _, err := restored.Socket("blade", 1, "emerald"); err != nil {
		t.Fatalf("Socket after restore failed: %v", err)
	}
	if item, ok := restored.Item("blade"); !ok || item.Filled != 2 {
		t.Fatalf("item after restore and socket = %+v/%v, want two gems", item, ok)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := impl.NewSocketEnchantLedger(testSocketConfig())
	addTestItem(t, l, "blade", 2)
	addTestGem(t, l, "ruby", "fire", 3)
	if _, err := l.Socket("blade", 0, "ruby"); err != nil {
		t.Fatalf("Socket failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	item, ok := l.Item("blade")
	if !ok || item.Filled != 1 {
		t.Fatalf("item after rejected restore = %+v/%v, want the untouched socket", item, ok)
	}
	if slot, ok := l.Slot("blade", 0); !ok || slot.Gem != "ruby" {
		t.Fatalf("slot after rejected restore = %+v/%v, want the ruby", slot, ok)
	}
}

func TestConcurrentDistinctItemsAreIsolated(t *testing.T) {
	cfg := testSocketConfig()
	cfg.MaxItems = 16
	l := impl.NewSocketEnchantLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		addTestItem(t, l, fmt.Sprintf("item-%02d", i), 1)
		addTestGem(t, l, fmt.Sprintf("gem-%02d", i), fmt.Sprintf("kind-%02d", i), 1)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Socket(fmt.Sprintf("item-%02d", i), 0, fmt.Sprintf("gem-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("item %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		if filled := l.Filled(fmt.Sprintf("item-%02d", i)); filled != 1 {
			t.Fatalf("item %d filled = %d, want 1", i, filled)
		}
	}
	if stats := l.Stats(); stats.Socketed != workers {
		t.Fatalf("stats = %+v, want %d socketings", stats, workers)
	}
}
