package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-cache-slot-migration"
)

func testCacheConfig() impl.CacheConfig {
	return impl.CacheConfig{
		MaxSlots:     8,
		MaxEntries:   8,
		MigrateBatch: 2,
	}
}

func newCache(t *testing.T, slots int, cfg impl.CacheConfig) *impl.ShardCache {
	t.Helper()
	cache := impl.NewShardCache(slots, cfg)
	if cache == nil {
		t.Fatal("NewShardCache returned nil")
	}
	return cache
}

func mustSet(t *testing.T, cache *impl.ShardCache, key, value string) impl.EntryReceipt {
	t.Helper()
	receipt, err := cache.Set(key, value)
	if err != nil {
		t.Fatalf("Set(%s): %v", key, err)
	}
	return receipt
}

func mustSlotSet(t *testing.T, cache *impl.ShardCache, slot int, key, value string) impl.EntryReceipt {
	t.Helper()
	receipt, err := cache.SlotSet(slot, key, value, cache.Generation())
	if err != nil {
		t.Fatalf("SlotSet(%d, %s): %v", slot, key, err)
	}
	return receipt
}

func mustDelete(t *testing.T, cache *impl.ShardCache, key string) bool {
	t.Helper()
	deleted, err := cache.Delete(key)
	if err != nil {
		t.Fatalf("Delete(%s): %v", key, err)
	}
	return deleted
}

func mustMove(t *testing.T, cache *impl.ShardCache, from, to int) impl.MoveReport {
	t.Helper()
	report, err := cache.MoveSlot(from, to)
	if err != nil {
		t.Fatalf("MoveSlot(%d, %d): %v", from, to, err)
	}
	return report
}

func mustBeginMigration(t *testing.T, cache *impl.ShardCache, from, to int) impl.MigrationState {
	t.Helper()
	state, err := cache.BeginMigration(from, to)
	if err != nil {
		t.Fatalf("BeginMigration(%d, %d): %v", from, to, err)
	}
	return state
}

func mustStep(t *testing.T, cache *impl.ShardCache) impl.StepReport {
	t.Helper()
	report, err := cache.StepMigration()
	if err != nil {
		t.Fatalf("StepMigration: %v", err)
	}
	return report
}

func mustFinish(t *testing.T, cache *impl.ShardCache) impl.MoveReport {
	t.Helper()
	report, err := cache.FinishMigration()
	if err != nil {
		t.Fatalf("FinishMigration: %v", err)
	}
	return report
}

func mustCompact(t *testing.T, cache *impl.ShardCache) impl.CompactReport {
	t.Helper()
	report, err := cache.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	return report
}

func TestNewCacheStartsEmpty(t *testing.T) {
	cfg := testCacheConfig()
	cache := newCache(t, 4, cfg)
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh cache", got)
	}
	if got := cache.SlotCount(); got != 4 {
		t.Fatalf("SlotCount() = %d, want 4", got)
	}
	slots := cache.SlotStats()
	if len(slots) != 4 {
		t.Fatalf("SlotStats() = %+v, want four slot records", slots)
	}
	for _, slot := range slots {
		if slot.State != impl.CacheSlotOpen || slot.Entries != 0 || slot.Version != 0 || slot.Generation != 1 {
			t.Fatalf("SlotStat(%d) = %+v, want an empty open slot", slot.Slot, slot)
		}
	}
	if _, ok := cache.SlotStat(9); ok {
		t.Fatal("SlotStat reported a slot that was never created")
	}
	if _, ok := cache.Get("missing"); ok {
		t.Fatal("Get reported a key that was never stored")
	}
	if _, ok := cache.Entry("missing"); ok {
		t.Fatal("Entry reported a key that was never stored")
	}
	if got := cache.Keys(); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want none", got)
	}
	if got := cache.Migration(); got.Active {
		t.Fatalf("Migration() = %+v, want no running migration", got)
	}
	stats := cache.Stats()
	if stats.Entries != 0 || stats.Slots != 4 || stats.Open != 4 || stats.Closed != 0 || stats.Sets != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty cache at generation 1", stats)
	}
	audit, err := cache.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Slots != 4 || audit.Open != 4 || audit.Entries != 0 || audit.Indexed != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty cache", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testCacheConfig()
	cache := newCache(t, 3, cfg)
	wider := impl.CacheConfig{MaxSlots: 16, MaxEntries: 12, MigrateBatch: 4}
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := cache.SlotCount(); got != 3 {
		t.Fatalf("SlotCount() = %d, want the three existing slots", got)
	}
	slot, ok := cache.SlotStat(0)
	if !ok || slot.State != impl.CacheSlotOpen || slot.Entries != 0 {
		t.Fatalf("SlotStat(0) = %+v/%v, want an empty open slot", slot, ok)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCacheConfig()
	cache := newCache(t, 4, cfg)
	cases := []struct {
		name string
		cfg  impl.CacheConfig
	}{
		{"zero slots", impl.CacheConfig{MaxSlots: 0, MaxEntries: 8, MigrateBatch: 2}},
		{"zero entries", impl.CacheConfig{MaxSlots: 8, MaxEntries: 0, MigrateBatch: 2}},
		{"zero batch", impl.CacheConfig{MaxSlots: 8, MaxEntries: 8, MigrateBatch: 0}},
		{"negative entries", impl.CacheConfig{MaxSlots: 8, MaxEntries: -2, MigrateBatch: 2}},
	}
	for _, testCase := range cases {
		if err := cache.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if err := cache.Configure(impl.CacheConfig{MaxSlots: 2, MaxEntries: 8, MigrateBatch: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the retained slot records = %v, want ErrInvalidArgument", err)
	}
	mustSet(t, cache, "key-1", "value-1")
	mustSet(t, cache, "key-2", "value-2")
	if err := cache.Configure(impl.CacheConfig{MaxSlots: 8, MaxEntries: 1, MigrateBatch: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the indexed entries = %v, want ErrInvalidArgument", err)
	}
	if got := cache.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := impl.CacheConfig{MaxSlots: 9, MaxEntries: 9, MigrateBatch: 3}
	if err := cache.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestSetGetAndVersioning(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	first := mustSet(t, cache, "alpha", "one")
	if first.Key != "alpha" || first.Slot != 0 || first.Version != 1 || first.Generation != 1 {
		t.Fatalf("first Set = %+v, want slot 0 at version 1", first)
	}
	second := mustSet(t, cache, "beta", "two")
	if second.Slot != 1 || second.Version != 2 || second.Generation != 1 {
		t.Fatalf("second Set = %+v, want slot 1 at version 2", second)
	}
	if value, ok := cache.Get("alpha"); !ok || value != "one" {
		t.Fatalf("Get(alpha) = %q/%v, want one", value, ok)
	}
	info, ok := cache.Entry("alpha")
	if !ok || info.Value != "one" || info.Slot != 0 || info.Version != 1 {
		t.Fatalf("Entry(alpha) = %+v/%v, want slot 0 at version 1", info, ok)
	}
	if got := cache.Keys(); len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("Keys() = %+v, want alpha and beta", got)
	}
	if slot, ok := cache.SlotStat(0); !ok || slot.Entries != 1 || slot.Version != 1 {
		t.Fatalf("SlotStat(0) = %+v/%v, want one entry at version 1", slot, ok)
	}
	if slot, ok := cache.SlotStat(1); !ok || slot.Entries != 1 {
		t.Fatalf("SlotStat(1) = %+v/%v, want one entry", slot, ok)
	}
	if _, ok := cache.Get("missing"); ok {
		t.Fatal("Get reported a key that was never stored")
	}
	stats := cache.Stats()
	if stats.Entries != 2 || stats.Sets != 2 || stats.Gets != 2 || stats.Hits != 1 || stats.Misses != 1 || stats.Version != 2 {
		t.Fatalf("Stats() = %+v, want two entries, two writes and one hit", stats)
	}
}

func TestOverwriteKeepsSlotAndVersion(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	first := mustSet(t, cache, "alpha", "one")
	if first.Slot != 0 || first.Version != 1 {
		t.Fatalf("first Set = %+v, want slot 0 at version 1", first)
	}
	second := mustSet(t, cache, "alpha", "two")
	if second.Slot != 0 || second.Version != 2 {
		t.Fatalf("overwrite = %+v, want the same slot at version 2", second)
	}
	if value, ok := cache.Get("alpha"); !ok || value != "two" {
		t.Fatalf("Get(alpha) = %q/%v, want two", value, ok)
	}
	info, ok := cache.Entry("alpha")
	if !ok || info.Slot != 0 || info.Version != 2 || info.Value != "two" {
		t.Fatalf("Entry(alpha) = %+v/%v, want version 2", info, ok)
	}
	if got := cache.Keys(); len(got) != 1 {
		t.Fatalf("Keys() = %+v, want one key", got)
	}
	stats := cache.Stats()
	if stats.Entries != 1 || stats.Sets != 2 || stats.Version != 2 {
		t.Fatalf("Stats() = %+v, want one entry at version 2", stats)
	}
}

func TestMoveSlotMovesEntries(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	mustSet(t, cache, "alpha", "one")
	mustSet(t, cache, "beta", "two")
	report := mustMove(t, cache, 0, 4)
	if report.From != 0 || report.To != 4 || report.Moved != 1 || report.Generation != 2 {
		t.Fatalf("MoveSlot = %+v, want one entry moved at generation 2", report)
	}
	if value, ok := cache.Get("alpha"); !ok || value != "one" {
		t.Fatalf("Get(alpha) after the move = %q/%v, want one", value, ok)
	}
	info, ok := cache.Entry("alpha")
	if !ok || info.Slot != 4 {
		t.Fatalf("Entry(alpha) after the move = %+v/%v, want slot 4", info, ok)
	}
	dest, ok := cache.SlotStat(4)
	if !ok || dest.State != impl.CacheSlotOpen || dest.Entries != 1 {
		t.Fatalf("SlotStat(4) = %+v/%v, want an open slot with one entry", dest, ok)
	}
	source, ok := cache.SlotStat(0)
	if !ok || source.State != impl.CacheSlotClosed || source.Entries != 0 {
		t.Fatalf("SlotStat(0) = %+v/%v, want an empty closed slot", source, ok)
	}
	if got := cache.SlotCount(); got != 4 {
		t.Fatalf("SlotCount() = %d, want four open slots", got)
	}
	if got := cache.SlotStats(); len(got) != 5 {
		t.Fatalf("SlotStats() = %+v, want five slot records", got)
	}
	audit, err := cache.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Slots != 5 || audit.Open != 4 || audit.Entries != 2 || audit.Indexed != 2 {
		t.Fatalf("Audit() = %+v, want two indexed entries over four open slots", audit)
	}
}

func TestMoveSlotBackAndCompact(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	mustSet(t, cache, "alpha", "one")
	mustMove(t, cache, 0, 4)
	report := mustMove(t, cache, 4, 0)
	if report.From != 4 || report.To != 0 || report.Moved != 1 || report.Generation != 3 {
		t.Fatalf("MoveSlot back = %+v, want one entry moved at generation 3", report)
	}
	if value, ok := cache.Get("alpha"); !ok || value != "one" {
		t.Fatalf("Get(alpha) after moving back = %q/%v, want one", value, ok)
	}
	info, ok := cache.Entry("alpha")
	if !ok || info.Slot != 0 {
		t.Fatalf("Entry(alpha) after moving back = %+v/%v, want slot 0", info, ok)
	}
	if slot, ok := cache.SlotStat(0); !ok || slot.State != impl.CacheSlotOpen || slot.Entries != 1 {
		t.Fatalf("SlotStat(0) = %+v/%v, want one entry back in slot 0", slot, ok)
	}
	if slot, ok := cache.SlotStat(4); !ok || slot.State != impl.CacheSlotClosed || slot.Entries != 0 {
		t.Fatalf("SlotStat(4) = %+v/%v, want an empty closed slot", slot, ok)
	}
	compacted := mustCompact(t, cache)
	if compacted.SlotsBefore != 5 || compacted.SlotsAfter != 4 || compacted.Removed != 1 || compacted.Generation != 4 {
		t.Fatalf("Compact = %+v, want the closed record removed at generation 4", compacted)
	}
	if got := cache.SlotStats(); len(got) != 4 {
		t.Fatalf("SlotStats() after compact = %+v, want four records", got)
	}
	if got := cache.SlotCount(); got != 4 {
		t.Fatalf("SlotCount() after compact = %d, want 4", got)
	}
}

func TestMigrationStepsStayWithinBudget(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	for i := 0; i < 5; i++ {
		mustSlotSet(t, cache, 0, fmt.Sprintf("key-%d", i), fmt.Sprintf("value-%d", i))
	}
	state := mustBeginMigration(t, cache, 0, 4)
	if !state.Active || state.From != 0 || state.To != 4 || state.Copied != 0 || state.Remaining != 5 || state.Generation != 2 {
		t.Fatalf("BeginMigration = %+v, want five keys pending at generation 2", state)
	}
	if got := cache.Migration(); !got.Active || got.From != 0 || got.To != 4 || got.Remaining != 5 {
		t.Fatalf("Migration() = %+v, want the running migration", got)
	}
	first := mustStep(t, cache)
	if first.Copied != 2 || first.Remaining != 3 || first.Done || first.Generation != 2 {
		t.Fatalf("first StepMigration = %+v, want two of five keys moved", first)
	}
	second := mustStep(t, cache)
	if second.Copied != 2 || second.Remaining != 1 || second.Done {
		t.Fatalf("second StepMigration = %+v, want two more keys moved", second)
	}
	third := mustStep(t, cache)
	if third.Copied != 1 || third.Remaining != 0 || !third.Done {
		t.Fatalf("third StepMigration = %+v, want the last key moved", third)
	}
	report := mustFinish(t, cache)
	if report.From != 0 || report.To != 4 || report.Moved != 5 || report.Generation != 3 {
		t.Fatalf("FinishMigration = %+v, want five keys moved at generation 3", report)
	}
	if got := cache.Migration(); got.Active {
		t.Fatalf("Migration() = %+v, want no running migration", got)
	}
	if slot, ok := cache.SlotStat(0); !ok || slot.State != impl.CacheSlotClosed || slot.Entries != 0 {
		t.Fatalf("SlotStat(0) = %+v/%v, want an empty closed slot", slot, ok)
	}
	if slot, ok := cache.SlotStat(4); !ok || slot.State != impl.CacheSlotOpen || slot.Entries != 5 {
		t.Fatalf("SlotStat(4) = %+v/%v, want five entries", slot, ok)
	}
	for i := 0; i < 5; i++ {
		value, ok := cache.Get(fmt.Sprintf("key-%d", i))
		if !ok || value != fmt.Sprintf("value-%d", i) {
			t.Fatalf("Get(key-%d) = %q/%v, want the migrated value", i, value, ok)
		}
	}
}

func TestSlotScopedWriteAndDelete(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	receipt := mustSlotSet(t, cache, 0, "kx", "vx")
	if receipt.Key != "kx" || receipt.Slot != 0 || receipt.Version != 1 || receipt.Generation != 1 {
		t.Fatalf("SlotSet = %+v, want slot 0 at version 1", receipt)
	}
	if value, ok := cache.SlotGet(0, "kx"); !ok || value != "vx" {
		t.Fatalf("SlotGet(0, kx) = %q/%v, want vx", value, ok)
	}
	if value, ok := cache.Get("kx"); !ok || value != "vx" {
		t.Fatalf("Get(kx) = %q/%v, want vx", value, ok)
	}
	deleted, err := cache.SlotDelete(0, "kx", cache.Generation())
	if err != nil {
		t.Fatalf("SlotDelete: %v", err)
	}
	if !deleted {
		t.Fatal("SlotDelete reported the key as absent")
	}
	if _, ok := cache.Get("kx"); ok {
		t.Fatal("Get reported a key after an accepted delete")
	}
	again, err := cache.SlotDelete(0, "kx", cache.Generation())
	if err != nil {
		t.Fatalf("repeated SlotDelete: %v", err)
	}
	if again {
		t.Fatal("repeated SlotDelete reported a second delete")
	}
	if _, ok := cache.SlotGet(0, "kx"); ok {
		t.Fatal("SlotGet reported a key after an accepted delete")
	}
	stats := cache.Stats()
	if stats.Deletes != 1 || stats.Entries != 0 {
		t.Fatalf("Stats() = %+v, want one delete and no entries", stats)
	}
}

func TestSetRejectsInvalidInput(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	if _, err := cache.Set("", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Set with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Set("key", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Set with an empty value = %v, want ErrInvalidArgument", err)
	}
	deleted, err := cache.Delete("missing")
	if err != nil || deleted {
		t.Fatalf("Delete(missing) = %v/%v, want false without an error", deleted, err)
	}
	if _, err := cache.SlotSet(9, "key", "value", cache.Generation()); !errors.Is(err, impl.ErrSlotMissing) {
		t.Fatalf("SlotSet on an unknown slot = %v, want ErrSlotMissing", err)
	}
	mustMove(t, cache, 0, 4)
	if _, err := cache.SlotSet(0, "key", "value", cache.Generation()); !errors.Is(err, impl.ErrSlotClosed) {
		t.Fatalf("SlotSet on a closed slot = %v, want ErrSlotClosed", err)
	}
	if _, ok := cache.SlotGet(9, "key"); ok {
		t.Fatal("SlotGet on an unknown slot reported a value")
	}
	if _, err := cache.SlotDelete(9, "key", cache.Generation()); !errors.Is(err, impl.ErrSlotMissing) {
		t.Fatalf("SlotDelete on an unknown slot = %v, want ErrSlotMissing", err)
	}
	stats := cache.Stats()
	if stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections", stats)
	}
}

func TestMoveSlotRejectsInvalidSlots(t *testing.T) {
	cfg := impl.CacheConfig{MaxSlots: 6, MaxEntries: 8, MigrateBatch: 2}
	cache := newCache(t, 4, cfg)
	if _, err := cache.MoveSlot(0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MoveSlot onto itself = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.MoveSlot(9, 4); !errors.Is(err, impl.ErrSlotMissing) {
		t.Fatalf("MoveSlot from an unknown slot = %v, want ErrSlotMissing", err)
	}
	if _, err := cache.MoveSlot(0, 1); !errors.Is(err, impl.ErrSlotExists) {
		t.Fatalf("MoveSlot onto an open slot = %v, want ErrSlotExists", err)
	}
	if _, err := cache.MoveSlot(0, 4); err != nil {
		t.Fatalf("MoveSlot: %v", err)
	}
	if _, err := cache.MoveSlot(0, 5); !errors.Is(err, impl.ErrSlotClosed) {
		t.Fatalf("MoveSlot from a closed slot = %v, want ErrSlotClosed", err)
	}
	if _, err := cache.MoveSlot(1, 6); err != nil {
		t.Fatalf("MoveSlot at the slot record ceiling: %v", err)
	}
	if _, err := cache.MoveSlot(2, 7); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("MoveSlot beyond the slot record ceiling = %v, want ErrSlotLimit", err)
	}
	if got := cache.SlotCount(); got != 4 {
		t.Fatalf("SlotCount() = %d, want four open slots", got)
	}
	if got := cache.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want only the accepted moves to advance it", got)
	}
	stats := cache.Stats()
	if stats.Rejected != 5 || stats.Moves != 2 {
		t.Fatalf("Stats() = %+v, want five rejections and two moves", stats)
	}
}

func TestEntryCapacityEnforced(t *testing.T) {
	cfg := impl.CacheConfig{MaxSlots: 8, MaxEntries: 3, MigrateBatch: 2}
	cache := newCache(t, 4, cfg)
	mustSet(t, cache, "key-1", "value-1")
	mustSet(t, cache, "key-2", "value-2")
	mustSet(t, cache, "key-3", "value-3")
	if _, err := cache.Set("key-4", "value-4"); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("Set beyond the entry ceiling = %v, want ErrCapacity", err)
	}
	overwrite := mustSet(t, cache, "key-1", "value-1b")
	if overwrite.Version != 4 {
		t.Fatalf("overwrite at the ceiling = %+v, want version 4", overwrite)
	}
	if !mustDelete(t, cache, "key-2") {
		t.Fatal("Delete(key-2) reported the key as absent")
	}
	fourth := mustSet(t, cache, "key-4", "value-4")
	if fourth.Version != 5 || fourth.Slot < 0 || fourth.Slot > 3 {
		t.Fatalf("Set after a delete = %+v, want version 5", fourth)
	}
	stats := cache.Stats()
	if stats.Entries != 3 || stats.Sets != 4 || stats.Deletes != 1 || stats.Rejected != 1 || stats.Version != 5 {
		t.Fatalf("Stats() = %+v, want three entries after the delete", stats)
	}
}

func TestSnapshotRoundTripKeepsCache(t *testing.T) {
	cfg := testCacheConfig()
	cache := newCache(t, 4, cfg)
	mustSlotSet(t, cache, 0, "ka", "va")
	mustSlotSet(t, cache, 0, "kb", "vb")
	mustSet(t, cache, "kc", "vc")
	mustMove(t, cache, 0, 4)
	generation := cache.Generation()
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewShardCache(8, impl.CacheConfig{MaxSlots: 4, MaxEntries: 2, MigrateBatch: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != generation {
		t.Fatalf("Generation() after restore = %d, want %d", got, generation)
	}
	if got := fresh.SlotCount(); got != 4 {
		t.Fatalf("SlotCount() after restore = %d, want 4", got)
	}
	dest, ok := fresh.SlotStat(4)
	if !ok || dest.State != impl.CacheSlotOpen || dest.Entries != 2 {
		t.Fatalf("SlotStat(4) after restore = %+v/%v, want two entries", dest, ok)
	}
	source, ok := fresh.SlotStat(0)
	if !ok || source.State != impl.CacheSlotClosed || source.Entries != 0 {
		t.Fatalf("SlotStat(0) after restore = %+v/%v, want a closed slot", source, ok)
	}
	for key, want := range map[string]string{"ka": "va", "kb": "vb", "kc": "vc"} {
		if value, ok := fresh.Get(key); !ok || value != want {
			t.Fatalf("Get(%s) after restore = %q/%v, want %q", key, value, ok, want)
		}
	}
	info, ok := fresh.Entry("ka")
	if !ok || info.Slot != 4 {
		t.Fatalf("Entry(ka) after restore = %+v/%v, want slot 4", info, ok)
	}
	receipt := mustSlotSet(t, fresh, 4, "kd", "vd")
	if receipt.Slot != 4 || receipt.Generation != generation {
		t.Fatalf("SlotSet after restore = %+v, want slot 4 at generation %d", receipt, generation)
	}
	mustSet(t, fresh, "ke", "ve")
	if got := fresh.Keys(); len(got) != 5 {
		t.Fatalf("Keys() after restore = %+v, want five keys", got)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	cache := newCache(t, 4, testCacheConfig())
	mustSet(t, cache, "ka", "va")
	good, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-cache-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := cache.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		info, ok := cache.Entry("ka")
		if !ok || info.Value != "va" {
			t.Fatalf("Entry(ka) after rejected payload %d = %+v/%v, want the live entry", i, info, ok)
		}
		if got := cache.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	next := mustSet(t, cache, "kb", "vb")
	if next.Version != 2 {
		t.Fatalf("Set after rejected payloads = %+v, want version 2", next)
	}
}

func TestParallelSetsSeparateKeys(t *testing.T) {
	cfg := impl.CacheConfig{MaxSlots: 16, MaxEntries: 32, MigrateBatch: 2}
	cache := newCache(t, 4, cfg)
	const workers = 8
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", index)
			if _, err := cache.Set(key, fmt.Sprintf("value-%d", index)); err != nil {
				failures <- fmt.Errorf("Set(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel set: %v", err)
	}
	if got := cache.Keys(); len(got) != workers {
		t.Fatalf("Keys() = %+v, want %d keys", got, workers)
	}
	stats := cache.Stats()
	if stats.Entries != workers || stats.Sets != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d accepted writes", stats, workers)
	}
	indexed := 0
	for _, slot := range cache.SlotStats() {
		indexed += slot.Entries
	}
	if indexed != workers {
		t.Fatalf("slot entries total %d, want %d", indexed, workers)
	}
}
