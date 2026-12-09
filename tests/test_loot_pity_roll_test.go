package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-loot-pity-roll"
)

func testLootConfig() impl.LootConfig {
	return impl.LootConfig{
		MaxTables:     16,
		PityThreshold: 3,
		Seed:          0x5EED1234,
	}
}

func newLootRoller(t *testing.T) *impl.LootPityRoller {
	t.Helper()
	return impl.NewLootPityRoller(testLootConfig())
}

func mustRegisterLootTable(t *testing.T, r *impl.LootPityRoller, table impl.LootTable) {
	t.Helper()
	if err := r.RegisterTable(table); err != nil {
		t.Fatalf("RegisterTable(%+v): %v", table, err)
	}
}

func wolfLootTable(threshold int) impl.LootTable {
	return impl.LootTable{
		TableID:       "wolf",
		PityThreshold: threshold,
		Entries: []impl.LootEntry{
			{ItemID: "fang", Weight: 3, Rare: false},
			{ItemID: "pelt", Weight: 1, Rare: true},
		},
	}
}

func TestLootTableRegistrationExposesEntries(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, wolfLootTable(3))

	table, ok := r.Lookup("wolf")
	if !ok {
		t.Fatal("Lookup(wolf) = false, want the registered table")
	}
	if table.TableID != "wolf" || table.PityThreshold != 3 || len(table.Entries) != 2 {
		t.Fatalf("table = %+v, want two entries at threshold 3", table)
	}
	if table.Entries[0] != (impl.LootEntry{ItemID: "fang", Weight: 3, Rare: false}) {
		t.Fatalf("first entry = %+v, want the registered common entry", table.Entries[0])
	}
	if table.Entries[1] != (impl.LootEntry{ItemID: "pelt", Weight: 1, Rare: true}) {
		t.Fatalf("second entry = %+v, want the registered rare entry", table.Entries[1])
	}
	pity, err := r.Pity("wolf")
	if err != nil {
		t.Fatalf("Pity(wolf): %v", err)
	}
	if pity.TableID != "wolf" || pity.Counter != 0 || pity.Threshold != 3 || pity.RollsUntilGuarantee != 3 {
		t.Fatalf("pity = %+v, want an untouched counter at threshold 3", pity)
	}
	if stats := r.Stats(); stats.Tables != 1 || stats.Rolls != 0 {
		t.Fatalf("stats = %+v, want one table and no rolls", stats)
	}
}

func TestLootConfigureReplacesRollerBounds(t *testing.T) {
	r := newLootRoller(t)
	next := impl.LootConfig{MaxTables: 32, PityThreshold: 4, Seed: 7}
	if err := r.Configure(next); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := r.Config(); got != next {
		t.Fatalf("Config() = %+v, want %+v", got, next)
	}
	if err := r.Configure(impl.LootConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := r.Config(); got != next {
		t.Fatalf("Config() after rejected configure = %+v, want %+v", got, next)
	}
}

func TestLootTableUsesConfiguredDefaultPity(t *testing.T) {
	cfg := testLootConfig()
	cfg.PityThreshold = 4
	r := impl.NewLootPityRoller(cfg)
	mustRegisterLootTable(t, r, wolfLootTable(0))

	table, ok := r.Lookup("wolf")
	if !ok || table.PityThreshold != 4 || len(table.Entries) != 2 {
		t.Fatalf("table = %+v/%v, want the configured default threshold", table, ok)
	}
	pity, err := r.Pity("wolf")
	if err != nil {
		t.Fatalf("Pity(wolf): %v", err)
	}
	if pity.Counter != 0 || pity.Threshold != 4 || pity.RollsUntilGuarantee != 4 {
		t.Fatalf("pity = %+v, want an untouched counter at the configured threshold", pity)
	}
	result, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("Roll(wolf): %v", err)
	}
	if result.ItemID != "fang" || result.Guaranteed || result.PityAfter != 1 {
		t.Fatalf("result = %+v, want one common miss under the configured threshold", result)
	}
	if stats := r.Stats(); stats.Tables != 1 || stats.Rolls != 1 {
		t.Fatalf("stats = %+v, want one table and one roll", stats)
	}
}

func TestLootRollReturnsEligibleItem(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, wolfLootTable(3))

	result, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("Roll(wolf): %v", err)
	}
	if result.TableID != "wolf" || result.ItemID != "fang" || result.Rare || result.Guaranteed {
		t.Fatalf("result = %+v, want the common fang without a guarantee", result)
	}
	if result.PityAfter != 1 || result.Sequence != 1 {
		t.Fatalf("result = %+v, want pity 1 and sequence 1", result)
	}
	if stats := r.Stats(); stats.Rolls != 1 || stats.RareDrops != 0 || stats.GuaranteedDrops != 0 {
		t.Fatalf("stats = %+v, want one common roll and no rare drop", stats)
	}
	if stats := r.Stats(); stats.RNGCalls > 1 || stats.LastRollDraws > 1 {
		t.Fatalf("stats = %+v, want at most one draw for one roll", stats)
	}
	pity, err := r.Pity("wolf")
	if err != nil {
		t.Fatalf("Pity(wolf): %v", err)
	}
	if pity.Counter != 1 || pity.RollsUntilGuarantee != 2 {
		t.Fatalf("pity = %+v, want one miss and two rolls until the guarantee", pity)
	}
}

func TestLootPityGuaranteesRareAfterThreshold(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, wolfLootTable(3))

	for i := 1; i <= 3; i++ {
		result, err := r.Roll("wolf")
		if err != nil {
			t.Fatalf("Roll(wolf) %d: %v", i, err)
		}
		if result.ItemID != "fang" || result.Rare || result.Guaranteed || result.PityAfter != i {
			t.Fatalf("roll %d = %+v, want the common fang with pity %d", i, result, i)
		}
		if result.Sequence != uint64(i) {
			t.Fatalf("roll %d sequence = %d, want %d", i, result.Sequence, i)
		}
	}
	result, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("guaranteed Roll(wolf): %v", err)
	}
	if result.ItemID != "pelt" || !result.Rare || !result.Guaranteed {
		t.Fatalf("guaranteed result = %+v, want the rare pelt", result)
	}
	if result.PityAfter != 0 || result.Sequence != 4 {
		t.Fatalf("guaranteed result = %+v, want pity 0 and sequence 4", result)
	}
	pity, err := r.Pity("wolf")
	if err != nil {
		t.Fatalf("Pity(wolf): %v", err)
	}
	if pity.Counter != 0 || pity.Threshold != 3 || pity.RollsUntilGuarantee != 3 {
		t.Fatalf("pity = %+v, want a reset counter after the guarantee", pity)
	}
	if stats := r.Stats(); stats.Rolls != 4 || stats.RareDrops != 1 || stats.GuaranteedDrops != 1 || stats.PityTriggers != 1 {
		t.Fatalf("stats = %+v, want one guarantee among four rolls", stats)
	}
}

func TestLootPityCycleBeginsAgain(t *testing.T) {
	cfg := testLootConfig()
	cfg.PityThreshold = 1
	r := impl.NewLootPityRoller(cfg)
	mustRegisterLootTable(t, r, wolfLootTable(0))

	first, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("first Roll: %v", err)
	}
	if first.ItemID != "fang" || first.Guaranteed || first.PityAfter != 1 {
		t.Fatalf("first roll = %+v, want one common miss", first)
	}
	second, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("second Roll: %v", err)
	}
	if second.ItemID != "pelt" || !second.Rare || !second.Guaranteed || second.PityAfter != 0 {
		t.Fatalf("second roll = %+v, want the guaranteed rare", second)
	}
	third, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("third Roll: %v", err)
	}
	if third.ItemID != "fang" || third.Guaranteed || third.PityAfter != 1 {
		t.Fatalf("third roll = %+v, want a fresh common miss", third)
	}
	fourth, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("fourth Roll: %v", err)
	}
	if fourth.ItemID != "pelt" || !fourth.Guaranteed || fourth.PityAfter != 0 {
		t.Fatalf("fourth roll = %+v, want the next guaranteed rare", fourth)
	}
	table, ok := r.Lookup("wolf")
	if !ok || table.PityThreshold != 1 {
		t.Fatalf("table = %+v/%v, want the configured default threshold", table, ok)
	}
	if stats := r.Stats(); stats.PityTriggers != 2 || stats.RareDrops != 2 || stats.GuaranteedDrops != 2 {
		t.Fatalf("stats = %+v, want two guarantees in two cycles", stats)
	}
}

func TestLootResetPityClearsProgress(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, wolfLootTable(3))
	for i := 0; i < 2; i++ {
		if _, err := r.Roll("wolf"); err != nil {
			t.Fatalf("Roll(%d): %v", i, err)
		}
	}
	if err := r.ResetPity("wolf"); err != nil {
		t.Fatalf("ResetPity(wolf): %v", err)
	}
	pity, err := r.Pity("wolf")
	if err != nil {
		t.Fatalf("Pity(wolf): %v", err)
	}
	if pity.Counter != 0 || pity.RollsUntilGuarantee != 3 {
		t.Fatalf("pity after reset = %+v, want the counter cleared", pity)
	}
	result, err := r.Roll("wolf")
	if err != nil {
		t.Fatalf("Roll after reset: %v", err)
	}
	if result.ItemID != "fang" || result.Guaranteed || result.PityAfter != 1 {
		t.Fatalf("roll after reset = %+v, want a common miss rather than a guarantee", result)
	}
	if stats := r.Stats(); stats.PityTriggers != 0 {
		t.Fatalf("pity triggers = %d, want 0", stats.PityTriggers)
	}
}

func TestLootRejectsUnknownTable(t *testing.T) {
	r := newLootRoller(t)
	if _, err := r.Roll("ghost"); !errors.Is(err, impl.ErrTableNotFound) {
		t.Fatalf("Roll(ghost) error = %v, want ErrTableNotFound", err)
	}
	if _, err := r.Pity("ghost"); !errors.Is(err, impl.ErrTableNotFound) {
		t.Fatalf("Pity(ghost) error = %v, want ErrTableNotFound", err)
	}
	if err := r.ResetPity("ghost"); !errors.Is(err, impl.ErrTableNotFound) {
		t.Fatalf("ResetPity(ghost) error = %v, want ErrTableNotFound", err)
	}
	if stats := r.Stats(); stats.Tables != 0 || stats.Rolls != 0 {
		t.Fatalf("stats = %+v, want no tables and no rolls", stats)
	}
}

func TestLootRejectsDuplicateTable(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, wolfLootTable(3))
	if err := r.RegisterTable(wolfLootTable(5)); !errors.Is(err, impl.ErrTableExists) {
		t.Fatalf("duplicate RegisterTable error = %v, want ErrTableExists", err)
	}
	if stats := r.Stats(); stats.Tables != 1 {
		t.Fatalf("table count = %d, want 1", stats.Tables)
	}
	table, ok := r.Lookup("wolf")
	if !ok || table.PityThreshold != 3 {
		t.Fatalf("table = %+v/%v, want the original threshold", table, ok)
	}
}

func TestLootRejectsInvalidTableSpec(t *testing.T) {
	r := newLootRoller(t)
	cases := []impl.LootTable{
		{TableID: "", Entries: []impl.LootEntry{{ItemID: "fang", Weight: 1, Rare: false}, {ItemID: "pelt", Weight: 1, Rare: true}}},
		{TableID: "no-entries"},
		{TableID: "zero-weight", Entries: []impl.LootEntry{{ItemID: "fang", Weight: 0, Rare: false}, {ItemID: "pelt", Weight: 1, Rare: true}}},
		{TableID: "negative-weight", Entries: []impl.LootEntry{{ItemID: "fang", Weight: -1, Rare: false}, {ItemID: "pelt", Weight: 1, Rare: true}}},
		{TableID: "duplicate-item", Entries: []impl.LootEntry{{ItemID: "fang", Weight: 1, Rare: false}, {ItemID: "fang", Weight: 1, Rare: true}}},
		{TableID: "no-common", Entries: []impl.LootEntry{{ItemID: "pelt", Weight: 1, Rare: true}}},
		{TableID: "no-rare", PityThreshold: 2, Entries: []impl.LootEntry{{ItemID: "fang", Weight: 1, Rare: false}}},
	}
	for _, table := range cases {
		if err := r.RegisterTable(table); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterTable(%+v) error = %v, want ErrInvalidArgument", table, err)
		}
	}
	if stats := r.Stats(); stats.Tables != 0 {
		t.Fatalf("table count = %d, want no table after rejected registrations", stats.Tables)
	}
}

func TestLootRollStaysWithinDrawBudget(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, impl.LootTable{
		TableID:       "mixed",
		PityThreshold: 5,
		Entries: []impl.LootEntry{
			{ItemID: "fang", Weight: 2, Rare: false},
			{ItemID: "claw", Weight: 1, Rare: false},
			{ItemID: "pelt", Weight: 1, Rare: true},
		},
	})
	for i := 0; i < 16; i++ {
		result, err := r.Roll("mixed")
		if err != nil {
			t.Fatalf("Roll(%d): %v", i, err)
		}
		if result.Sequence != uint64(i+1) {
			t.Fatalf("roll %d sequence = %d, want %d", i, result.Sequence, i+1)
		}
		switch result.ItemID {
		case "fang", "claw":
			if result.Rare {
				t.Fatalf("roll %d = %+v, want a common item", i, result)
			}
		case "pelt":
			if !result.Rare || !result.Guaranteed {
				t.Fatalf("roll %d = %+v, want the guaranteed rare item", i, result)
			}
		default:
			t.Fatalf("roll %d returned item %q, want an item from the table", i, result.ItemID)
		}
		stats := r.Stats()
		if stats.LastRollDraws > 1 {
			t.Fatalf("roll %d used %d draws, want at most 1", i, stats.LastRollDraws)
		}
		if stats.Rolls != i+1 || stats.RNGCalls > i+1 {
			t.Fatalf("stats after roll %d = %+v, want one roll and at most one draw per roll", i, stats)
		}
	}
}

func TestLootRejectsTableOverflow(t *testing.T) {
	cfg := testLootConfig()
	cfg.MaxTables = 2
	r := impl.NewLootPityRoller(cfg)
	mustRegisterLootTable(t, r, impl.LootTable{
		TableID: "alpha",
		Entries: []impl.LootEntry{{ItemID: "ore", Weight: 1, Rare: false}, {ItemID: "gem", Weight: 1, Rare: true}},
	})
	mustRegisterLootTable(t, r, impl.LootTable{
		TableID: "beta",
		Entries: []impl.LootEntry{{ItemID: "ore", Weight: 1, Rare: false}, {ItemID: "gem", Weight: 1, Rare: true}},
	})
	if err := r.RegisterTable(impl.LootTable{
		TableID: "gamma",
		Entries: []impl.LootEntry{{ItemID: "ore", Weight: 1, Rare: false}, {ItemID: "gem", Weight: 1, Rare: true}},
	}); !errors.Is(err, impl.ErrTableFull) {
		t.Fatalf("over-capacity RegisterTable error = %v, want ErrTableFull", err)
	}
	if stats := r.Stats(); stats.Tables != 2 {
		t.Fatalf("table count = %d, want 2", stats.Tables)
	}
}

func TestLootPityProgressContinues(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, wolfLootTable(3))
	for i := 0; i < 3; i++ {
		result, err := r.Roll("wolf")
		if err != nil {
			t.Fatalf("Roll(%d): %v", i, err)
		}
		if result.ItemID != "fang" || result.Guaranteed {
			t.Fatalf("roll %d = %+v, want a common miss before the checkpoint", i, result)
		}
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewLootPityRoller(impl.LootConfig{MaxTables: 32, PityThreshold: 7, Seed: 999})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != r.Generation()+1 {
		t.Fatalf("restored generation = %d, want %d", got, r.Generation()+1)
	}
	table, ok := restored.Lookup("wolf")
	if !ok || table.PityThreshold != 3 || len(table.Entries) != 2 {
		t.Fatalf("restored table = %+v/%v, want the original two entries at threshold 3", table, ok)
	}
	pity, err := restored.Pity("wolf")
	if err != nil {
		t.Fatalf("Pity(wolf) after restore: %v", err)
	}
	if pity.Counter != 3 || pity.Threshold != 3 || pity.RollsUntilGuarantee != 0 {
		t.Fatalf("restored pity = %+v, want the saved three misses at the threshold", pity)
	}
	if stats := restored.Stats(); stats.Tables != 1 || stats.Rolls != 3 || stats.PityTriggers != 0 {
		t.Fatalf("restored stats = %+v, want three rolls and no trigger yet", stats)
	}
	result, err := restored.Roll("wolf")
	if err != nil {
		t.Fatalf("Roll after restore: %v", err)
	}
	if result.ItemID != "pelt" || !result.Rare || !result.Guaranteed || result.PityAfter != 0 || result.Sequence != 4 {
		t.Fatalf("roll after restore = %+v, want the guaranteed rare with pity reset", result)
	}
	if stats := restored.Stats(); stats.Rolls != 4 || stats.RareDrops != 1 || stats.GuaranteedDrops != 1 || stats.PityTriggers != 1 {
		t.Fatalf("stats after restored roll = %+v, want one guarantee among four rolls", stats)
	}
}

func TestLootRejectsUnreadableArchive(t *testing.T) {
	r := newLootRoller(t)
	mustRegisterLootTable(t, r, wolfLootTable(3))
	if _, err := r.Roll("wolf"); err != nil {
		t.Fatalf("Roll(wolf): %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if err := r.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(truncated) error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore([]byte("{not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(bad json) error = %v, want ErrBadSnapshot", err)
	}
	pity, err := r.Pity("wolf")
	if err != nil {
		t.Fatalf("Pity(wolf) after rejected restores: %v", err)
	}
	if pity.Counter != 1 || pity.Threshold != 3 {
		t.Fatalf("pity after rejected restores = %+v, want the original progress", pity)
	}
	if _, ok := r.Lookup("wolf"); !ok {
		t.Fatal("rejected restore removed the registered table")
	}
	if stats := r.Stats(); stats.Tables != 1 || stats.Rolls != 1 {
		t.Fatalf("stats after rejected restores = %+v, want the original table and roll", stats)
	}
}

func TestLootRollsOnSeparateTablesStayIndependent(t *testing.T) {
	r := newLootRoller(t)
	expected := make(map[string]string, 8)
	for i := 0; i < 8; i++ {
		tableID := fmt.Sprintf("loot-%d", i)
		itemID := fmt.Sprintf("ore-%d", i)
		expected[tableID] = itemID
		mustRegisterLootTable(t, r, impl.LootTable{
			TableID:       tableID,
			PityThreshold: 50,
			Entries: []impl.LootEntry{
				{ItemID: itemID, Weight: 3, Rare: false},
				{ItemID: "gem", Weight: 1, Rare: true},
			},
		})
	}
	var wg sync.WaitGroup
	results := make(chan impl.RollResult, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			result, err := r.Roll(fmt.Sprintf("loot-%d", index))
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}(i)
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Roll: %v", err)
	}
	count := 0
	for result := range results {
		count++
		if result.Rare || result.Guaranteed {
			t.Fatalf("result = %+v, want a common item before any guarantee", result)
		}
		if want := expected[result.TableID]; result.ItemID != want {
			t.Fatalf("result = %+v, want item %q from its own table", result, want)
		}
	}
	if count != 8 {
		t.Fatalf("result count = %d, want 8", count)
	}
	if stats := r.Stats(); stats.Tables != 8 || stats.Rolls != 8 || stats.RNGCalls > 8 {
		t.Fatalf("stats = %+v, want eight tables and eight rolls within the draw budget", stats)
	}
}
