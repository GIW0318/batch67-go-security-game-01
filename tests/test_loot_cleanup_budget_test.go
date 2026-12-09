package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-loot-cleanup-budget"
)

func testLootCleanupConfig() impl.LootCleanupConfig {
	return impl.LootCleanupConfig{
		MaxTables:        8,
		MaxStagedDrops:   64,
		MaxSlotsPerTable: 16,
		CleanupBudget:    32,
		DefaultShelfLife: 2,
	}
}

func newLootCleanupBook(t *testing.T) *impl.LootCleanupBook {
	t.Helper()
	return impl.NewLootCleanupBook(testLootCleanupConfig())
}

func dungeonSpec() impl.LootTableSpec {
	return impl.LootTableSpec{
		TableID: "dungeon",
		Slots: []impl.LootSlot{
			{ItemID: "ore", Weight: 50},
			{ItemID: "herb", Weight: 30},
			{ItemID: "gem", Weight: 20},
		},
	}
}

func singleSlotSpec(tableID, itemID string) impl.LootTableSpec {
	return impl.LootTableSpec{
		TableID: tableID,
		Slots:   []impl.LootSlot{{ItemID: itemID, Weight: 1}},
	}
}

func registerDungeonTable(t *testing.T, book *impl.LootCleanupBook) {
	t.Helper()
	if err := book.RegisterTable(dungeonSpec()); err != nil {
		t.Fatalf("RegisterTable(dungeon): %v", err)
	}
}

func stageDrop(t *testing.T, book *impl.LootCleanupBook, tableID, itemID string, qty int64) impl.StagedDrop {
	t.Helper()
	drop, err := book.StageDrop(tableID, itemID, qty)
	if err != nil {
		t.Fatalf("StageDrop(%s, %s, %d): %v", tableID, itemID, qty, err)
	}
	return drop
}

func TestNewLootCleanupBookStartsEmpty(t *testing.T) {
	book := newLootCleanupBook(t)
	if got := book.Config(); got != testLootCleanupConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testLootCleanupConfig())
	}
	if got := book.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 before any advance", got)
	}
	if got := book.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh book", got)
	}
	if _, ok := book.Table("dungeon"); ok {
		t.Fatal("Table reported a table that was never registered")
	}
	if got := book.Tables(); len(got) != 0 {
		t.Fatalf("Tables() = %+v, want no tables", got)
	}
	if got := book.Pending("dungeon"); got != 0 {
		t.Fatalf("Pending(dungeon) = %d, want 0", got)
	}
	if _, ok := book.InspectDrop("drop-1"); ok {
		t.Fatal("InspectDrop reported a drop that was never staged")
	}
	stats := book.Stats()
	if stats.Tables != 0 || stats.Staged != 0 || stats.StagedTotal != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty book at generation 1", stats)
	}
	drop, err := book.StageDrop("dungeon", "ore", 1)
	if err != nil {
		t.Fatalf("StageDrop on an unknown table: %v", err)
	}
	if drop.DropID != "drop-1" || drop.State != impl.DropStaged {
		t.Fatalf("StageDrop = %+v, want drop-1 staged", drop)
	}
}

func TestConfigureShrinksStagedHeadroom(t *testing.T) {
	book := newLootCleanupBook(t)
	tight := testLootCleanupConfig()
	tight.MaxStagedDrops = 2
	if err := book.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := book.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	registerDungeonTable(t, book)
	stageDrop(t, book, "dungeon", "ore", 1)
	stageDrop(t, book, "dungeon", "herb", 2)
	if _, err := book.StageDrop("dungeon", "gem", 3); !errors.Is(err, impl.ErrDropLimit) {
		t.Fatalf("StageDrop past the configured headroom = %v, want ErrDropLimit", err)
	}
	if got := book.Pending("dungeon"); got != 2 {
		t.Fatalf("Pending(dungeon) = %d, want the two accepted drops", got)
	}
	stats := book.Stats()
	if stats.Staged != 2 || stats.StagedTotal != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two staged drops and one rejection", stats)
	}
}

func TestConfigureWidensTableCapacity(t *testing.T) {
	cfg := testLootCleanupConfig()
	cfg.MaxTables = 2
	book := impl.NewLootCleanupBook(cfg)
	if err := book.RegisterTable(singleSlotSpec("attic", "linen")); err != nil {
		t.Fatalf("RegisterTable(attic): %v", err)
	}
	if err := book.RegisterTable(singleSlotSpec("cellar", "salt")); err != nil {
		t.Fatalf("RegisterTable(cellar): %v", err)
	}
	if err := book.RegisterTable(singleSlotSpec("vault", "coin")); !errors.Is(err, impl.ErrTableLimit) {
		t.Fatalf("RegisterTable past the table capacity = %v, want ErrTableLimit", err)
	}
	wider := cfg
	wider.MaxTables = 4
	if err := book.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := book.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if err := book.RegisterTable(singleSlotSpec("vault", "coin")); err != nil {
		t.Fatalf("RegisterTable(vault) after widening: %v", err)
	}
	if got := book.Tables(); len(got) != 3 {
		t.Fatalf("Tables() has %d entries, want 3", len(got))
	}
	if stats := book.Stats(); stats.Tables != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three tables and one rejection", stats)
	}
}

func TestRegisterTableAdvertisesSlots(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	view, ok := book.Table("dungeon")
	if !ok {
		t.Fatal("Table(dungeon) was not registered")
	}
	if view.TableID != "dungeon" || view.SlotCount != 3 || view.ShelfLife != 2 || view.Staged != 0 || view.Ended != 0 {
		t.Fatalf("Table(dungeon) = %+v, want three slots with no drops", view)
	}
	tables := book.Tables()
	if len(tables) != 1 || tables[0].TableID != "dungeon" {
		t.Fatalf("Tables() = %+v, want only dungeon", tables)
	}
	if err := book.RegisterTable(dungeonSpec()); !errors.Is(err, impl.ErrTableExists) {
		t.Fatalf("repeated RegisterTable = %v, want ErrTableExists", err)
	}
	if stats := book.Stats(); stats.Tables != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one table and one rejection", stats)
	}
}

func TestStageDropReservesCapacity(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	first := stageDrop(t, book, "dungeon", "ore", 5)
	if first.DropID != "drop-1" || first.TableID != "dungeon" || first.ItemID != "ore" {
		t.Fatalf("first drop identity = %+v, want drop-1/dungeon/ore", first)
	}
	if first.Quantity != 5 || first.StagedAt != 0 || first.Deadline != 2 || first.State != impl.DropStaged || first.Revision != 2 {
		t.Fatalf("first drop = %+v, want five units staged at cycle 0 with deadline 2", first)
	}
	second := stageDrop(t, book, "dungeon", "herb", 2)
	if second.DropID != "drop-2" || second.Revision != 3 {
		t.Fatalf("second drop = %+v, want drop-2 at revision 3", second)
	}
	if got := book.Pending("dungeon"); got != 2 {
		t.Fatalf("Pending(dungeon) = %d, want 2", got)
	}
	view, ok := book.Table("dungeon")
	if !ok || view.Staged != 2 || view.Ended != 0 {
		t.Fatalf("Table(dungeon) = %+v/%v, want two live drops", view, ok)
	}
	stats := book.Stats()
	if stats.Staged != 2 || stats.StagedTotal != 2 || stats.Claimed != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two staged drops and nothing else", stats)
	}
}

func TestSweepReclaimsExpiredDrops(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	stageDrop(t, book, "dungeon", "ore", 5)
	stageDrop(t, book, "dungeon", "herb", 2)
	stageDrop(t, book, "dungeon", "gem", 1)
	early, err := book.Sweep(1)
	if err != nil {
		t.Fatalf("Sweep(1): %v", err)
	}
	if early.Reclaimed != 0 || early.Cycle != 1 {
		t.Fatalf("Sweep(1) = %+v, want nothing reclaimed before the deadline", early)
	}
	if got := book.Pending("dungeon"); got != 3 {
		t.Fatalf("Pending(dungeon) after an early sweep = %d, want 3", got)
	}
	if err := book.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	report, err := book.Sweep(2)
	if err != nil {
		t.Fatalf("Sweep(2): %v", err)
	}
	if report.Reclaimed != 3 || report.Retained != 0 || report.Cycle != 2 {
		t.Fatalf("Sweep(2) = %+v, want all three drops reclaimed", report)
	}
	if report.Examined < 3 || report.Examined > testLootCleanupConfig().CleanupBudget {
		t.Fatalf("Sweep(2) examined %d candidates, want between 3 and the configured budget", report.Examined)
	}
	if got := book.Pending("dungeon"); got != 0 {
		t.Fatalf("Pending(dungeon) = %d, want nothing live after the sweep", got)
	}
	view, _ := book.Table("dungeon")
	if view.Staged != 0 || view.Ended != 3 {
		t.Fatalf("Table(dungeon) = %+v, want three ended entries", view)
	}
	stats := book.Stats()
	if stats.Reclaimed != 3 || stats.Staged != 0 || stats.StagedTotal != 3 {
		t.Fatalf("Stats() = %+v, want three reclaimed of three staged", stats)
	}
	next := stageDrop(t, book, "dungeon", "ore", 4)
	if next.DropID != "drop-4" || next.StagedAt != 2 || next.Deadline != 4 {
		t.Fatalf("next drop = %+v, want drop-4 staged at cycle 2 with deadline 4", next)
	}
}

func TestClaimDropGrantsOnce(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	stageDrop(t, book, "dungeon", "ore", 4)
	claimed, err := book.ClaimDrop("drop-1")
	if err != nil {
		t.Fatalf("ClaimDrop: %v", err)
	}
	if claimed.State != impl.DropClaimed || claimed.Quantity != 4 || claimed.Revision != 3 {
		t.Fatalf("ClaimDrop = %+v, want four units claimed at revision 3", claimed)
	}
	if got := book.Pending("dungeon"); got != 0 {
		t.Fatalf("Pending(dungeon) = %d, want nothing live after the claim", got)
	}
	if _, err := book.ClaimDrop("drop-1"); !errors.Is(err, impl.ErrDropClosed) {
		t.Fatalf("repeated ClaimDrop = %v, want ErrDropClosed", err)
	}
	inspected, ok := book.InspectDrop("drop-1")
	if !ok || inspected.State != impl.DropClaimed {
		t.Fatalf("InspectDrop(drop-1) = %+v/%v, want the claimed entry", inspected, ok)
	}
	stats := book.Stats()
	if stats.Claimed != 1 || stats.Staged != 0 || stats.StagedTotal != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one claim and one rejection", stats)
	}
}

func TestRegisterTableRejectsInvalidSpec(t *testing.T) {
	book := newLootCleanupBook(t)
	specs := []impl.LootTableSpec{
		{TableID: "", Slots: []impl.LootSlot{{ItemID: "ore", Weight: 1}}},
		{TableID: "empty", Slots: nil},
		{TableID: "blank-item", Slots: []impl.LootSlot{{ItemID: "", Weight: 1}}},
		{TableID: "zero-weight", Slots: []impl.LootSlot{{ItemID: "ore", Weight: 0}}},
		{TableID: "negative-weight", Slots: []impl.LootSlot{{ItemID: "ore", Weight: -1}}},
		{TableID: "duplicate-item", Slots: []impl.LootSlot{{ItemID: "ore", Weight: 1}, {ItemID: "ore", Weight: 2}}},
	}
	for _, spec := range specs {
		if err := book.RegisterTable(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterTable(%q) = %v, want ErrInvalidArgument", spec.TableID, err)
		}
	}
	oversized := impl.LootTableSpec{TableID: "oversized"}
	for i := 0; i < testLootCleanupConfig().MaxSlotsPerTable+1; i++ {
		oversized.Slots = append(oversized.Slots, impl.LootSlot{ItemID: fmt.Sprintf("relic-%02d", i), Weight: 1})
	}
	if err := book.RegisterTable(oversized); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("RegisterTable with too many slots = %v, want ErrSlotLimit", err)
	}
	registerDungeonTable(t, book)
	if err := book.RegisterTable(dungeonSpec()); !errors.Is(err, impl.ErrTableExists) {
		t.Fatalf("repeated RegisterTable = %v, want ErrTableExists", err)
	}
	if got := book.Tables(); len(got) != 1 {
		t.Fatalf("Tables() has %d entries, want only the valid table", len(got))
	}
	if stats := book.Stats(); stats.Rejected != 8 {
		t.Fatalf("Stats() = %+v, want eight rejections", stats)
	}
}

func TestStageRejectsUnknownTableOrSlot(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	if _, err := book.StageDrop("crypt", "ore", 1); !errors.Is(err, impl.ErrTableMissing) {
		t.Fatalf("StageDrop on an unknown table = %v, want ErrTableMissing", err)
	}
	if _, err := book.StageDrop("dungeon", "sword", 1); !errors.Is(err, impl.ErrSlotUnknown) {
		t.Fatalf("StageDrop on an unknown slot = %v, want ErrSlotUnknown", err)
	}
	if _, err := book.StageDrop("dungeon", "ore", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("StageDrop with zero quantity = %v, want ErrInvalidArgument", err)
	}
	if _, err := book.StageDrop("dungeon", "ore", -3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("StageDrop with a negative quantity = %v, want ErrInvalidArgument", err)
	}
	if got := book.Pending("dungeon"); got != 0 {
		t.Fatalf("Pending(dungeon) = %d, want no staged drops from rejected calls", got)
	}
	if stats := book.Stats(); stats.Rejected != 4 || stats.StagedTotal != 0 || stats.Staged != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no staged drops", stats)
	}
}

func TestClaimRejectsUnknownAndReleasedDrop(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	stageDrop(t, book, "dungeon", "ore", 6)
	if err := book.ReleaseDrop("drop-1"); err != nil {
		t.Fatalf("ReleaseDrop: %v", err)
	}
	if _, err := book.ClaimDrop("drop-1"); !errors.Is(err, impl.ErrDropClosed) {
		t.Fatalf("ClaimDrop after release = %v, want ErrDropClosed", err)
	}
	if _, err := book.ClaimDrop("drop-9"); !errors.Is(err, impl.ErrDropMissing) {
		t.Fatalf("ClaimDrop for an unknown drop = %v, want ErrDropMissing", err)
	}
	if err := book.ReleaseDrop("drop-1"); !errors.Is(err, impl.ErrDropClosed) {
		t.Fatalf("repeated ReleaseDrop = %v, want ErrDropClosed", err)
	}
	inspected, ok := book.InspectDrop("drop-1")
	if !ok || inspected.State != impl.DropReleased {
		t.Fatalf("InspectDrop(drop-1) = %+v/%v, want the released entry", inspected, ok)
	}
	stats := book.Stats()
	if stats.Released != 1 || stats.Staged != 0 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one release and three rejections", stats)
	}
}

func TestStagedCapacityStopsAtConfiguredLimit(t *testing.T) {
	cfg := testLootCleanupConfig()
	cfg.MaxStagedDrops = 3
	book := impl.NewLootCleanupBook(cfg)
	registerDungeonTable(t, book)
	stageDrop(t, book, "dungeon", "ore", 1)
	stageDrop(t, book, "dungeon", "herb", 2)
	stageDrop(t, book, "dungeon", "gem", 3)
	if _, err := book.StageDrop("dungeon", "ore", 4); !errors.Is(err, impl.ErrDropLimit) {
		t.Fatalf("StageDrop past the configured capacity = %v, want ErrDropLimit", err)
	}
	stats := book.Stats()
	if stats.Staged != 3 || stats.StagedTotal != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three staged drops and one rejection", stats)
	}
	if err := book.ReleaseDrop("drop-2"); err != nil {
		t.Fatalf("ReleaseDrop: %v", err)
	}
	next := stageDrop(t, book, "dungeon", "gem", 4)
	if next.DropID != "drop-4" {
		t.Fatalf("next drop ID = %q, want drop-4 after the freed slot", next.DropID)
	}
	if got := book.Pending("dungeon"); got != 3 {
		t.Fatalf("Pending(dungeon) = %d, want the freed slot reused", got)
	}
	if stats := book.Stats(); stats.Staged != 3 || stats.Released != 1 {
		t.Fatalf("Stats() = %+v, want three live drops after one release", stats)
	}
}

func TestSweepStaysWithinConfiguredBudget(t *testing.T) {
	cfg := testLootCleanupConfig()
	cfg.MaxStagedDrops = 100
	cfg.CleanupBudget = 32
	cfg.DefaultShelfLife = 1
	book := impl.NewLootCleanupBook(cfg)
	registerDungeonTable(t, book)
	for i := 0; i < 40; i++ {
		stageDrop(t, book, "dungeon", "ore", 1)
	}
	if err := book.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	total := 0
	rounds := 0
	for total < 40 && rounds < 8 {
		report, err := book.Sweep(1)
		if err != nil {
			t.Fatalf("Sweep(1) round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.CleanupBudget {
			t.Fatalf("Sweep round %d examined %d candidates, want at most %d", rounds, report.Examined, cfg.CleanupBudget)
		}
		if report.Reclaimed > report.Examined {
			t.Fatalf("Sweep round %d reclaimed %d of %d examined", rounds, report.Reclaimed, report.Examined)
		}
		total += report.Reclaimed
		rounds++
	}
	if total != 40 {
		t.Fatalf("reclaimed %d drops over %d sweeps, want all 40", total, rounds)
	}
	if rounds < 2 {
		t.Fatalf("40 due drops were reclaimed in %d sweep(s), want at least 2 bounded sweeps", rounds)
	}
	if got := book.Pending("dungeon"); got != 0 {
		t.Fatalf("Pending(dungeon) = %d, want nothing live", got)
	}
	if stats := book.Stats(); stats.Reclaimed != 40 || stats.CleanupRuns != rounds {
		t.Fatalf("Stats() = %+v, want 40 reclaimed over %d sweeps", stats, rounds)
	}
}

func TestCheckpointKeepsStagedDropClaimable(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	stageDrop(t, book, "dungeon", "ore", 7)
	stageDrop(t, book, "dungeon", "herb", 3)
	data, err := book.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewLootCleanupBook(impl.LootCleanupConfig{
		MaxTables:        4,
		MaxStagedDrops:   8,
		MaxSlotsPerTable: 4,
		CleanupBudget:    4,
		DefaultShelfLife: 5,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Pending("dungeon"); got != 2 {
		t.Fatalf("Pending(dungeon) after restore = %d, want 2", got)
	}
	view, ok := fresh.Table("dungeon")
	if !ok || view.Staged != 2 || view.SlotCount != 3 {
		t.Fatalf("Table(dungeon) after restore = %+v/%v, want two live drops", view, ok)
	}
	kept, ok := fresh.InspectDrop("drop-1")
	if !ok || kept.Quantity != 7 || kept.Deadline != 2 || kept.State != impl.DropStaged || kept.Revision != 2 {
		t.Fatalf("InspectDrop(drop-1) after restore = %+v/%v, want the checkpointed drop", kept, ok)
	}
	claimed, err := fresh.ClaimDrop("drop-1")
	if err != nil {
		t.Fatalf("ClaimDrop after restore: %v", err)
	}
	if claimed.State != impl.DropClaimed || claimed.Quantity != 7 {
		t.Fatalf("ClaimDrop after restore = %+v, want seven units claimed", claimed)
	}
	if got := fresh.Pending("dungeon"); got != 1 {
		t.Fatalf("Pending(dungeon) after restore and claim = %d, want 1", got)
	}
	next := stageDrop(t, fresh, "dungeon", "gem", 1)
	if next.DropID != "drop-3" {
		t.Fatalf("next drop ID after restore = %q, want drop-3", next.DropID)
	}
	stats := fresh.Stats()
	if stats.Claimed != 1 || stats.Staged != 1 || stats.StagedTotal != 3 {
		t.Fatalf("Stats() after restore and new stage = %+v, want one claim and one live drop", stats)
	}
}

func TestLootCheckpointRejectsUnreadablePayload(t *testing.T) {
	book := newLootCleanupBook(t)
	registerDungeonTable(t, book)
	stageDrop(t, book, "dungeon", "ore", 9)
	good, err := book.Snapshot()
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
		if err := book.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := book.Pending("dungeon"); got != 1 {
			t.Fatalf("Pending(dungeon) after rejected payload %d = %d, want the live drop", i, got)
		}
		kept, ok := book.InspectDrop("drop-1")
		if !ok || kept.Quantity != 9 || kept.State != impl.DropStaged {
			t.Fatalf("InspectDrop(drop-1) after rejected payload %d = %+v/%v, want it unchanged", i, kept, ok)
		}
	}
	claimed, err := book.ClaimDrop("drop-1")
	if err != nil {
		t.Fatalf("ClaimDrop after rejected payloads: %v", err)
	}
	if claimed.State != impl.DropClaimed {
		t.Fatalf("ClaimDrop after rejected payloads = %+v, want the live book still usable", claimed)
	}
}

func TestParallelStagesForSeparateTables(t *testing.T) {
	cfg := testLootCleanupConfig()
	cfg.MaxTables = 8
	cfg.MaxStagedDrops = 64
	book := impl.NewLootCleanupBook(cfg)
	tables := []string{"forge", "mine", "tower", "crypt", "garden", "dock"}
	for i, tableID := range tables {
		if err := book.RegisterTable(singleSlotSpec(tableID, fmt.Sprintf("shard-%d", i))); err != nil {
			t.Fatalf("RegisterTable(%s): %v", tableID, err)
		}
	}
	var wg sync.WaitGroup
	failures := make(chan error, len(tables))
	for i, tableID := range tables {
		wg.Add(1)
		go func(index int, id string) {
			defer wg.Done()
			if _, err := book.StageDrop(id, fmt.Sprintf("shard-%d", index), 10); err != nil {
				failures <- err
			}
		}(i, tableID)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("StageDrop: %v", err)
	}
	for _, tableID := range tables {
		if got := book.Pending(tableID); got != 1 {
			t.Fatalf("Pending(%s) = %d, want one staged drop", tableID, got)
		}
	}
	stats := book.Stats()
	if stats.Staged != 6 || stats.StagedTotal != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six staged drops and no rejections", stats)
	}
}
