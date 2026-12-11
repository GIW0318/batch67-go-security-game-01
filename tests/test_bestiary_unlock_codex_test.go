package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-bestiary-unlock-codex"
)

func testCodexConfig() impl.CodexConfig {
	return impl.CodexConfig{
		MaxCreatures:     8,
		MaxRegions:       4,
		MaxEntries:       16,
		MaxKillsPerEntry: 5,
	}
}

func newTestCodex(t *testing.T, cfg impl.CodexConfig) *impl.BestiaryCodex {
	t.Helper()
	return impl.NewBestiaryCodex(cfg)
}

func addCreature(t *testing.T, c *impl.BestiaryCodex, id, region string, threshold int) impl.Creature {
	t.Helper()
	creature, err := c.AddCreature(id, region, threshold)
	if err != nil {
		t.Fatalf("AddCreature(%q) failed: %v", id, err)
	}
	return creature
}

func TestNewCodexStartsEmpty(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := len(c.Creatures()); got != 0 {
		t.Fatalf("len(Creatures()) = %d, want 0", got)
	}
	creature := addCreature(t, c, "creature-1", "forest", 3)
	if creature.ID != "creature-1" || creature.Region != "forest" || creature.Threshold != 3 || creature.Generation == 0 {
		t.Fatalf("creature = %+v, want a forest creature with threshold 3", creature)
	}
	if stats := c.Stats(); stats.Creatures != 1 || stats.Regions != 1 || stats.Entries != 0 {
		t.Fatalf("stats = %+v, want one creature and no entries", stats)
	}
}

func TestConfigureReplacesCodexLimits(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	cfg := impl.CodexConfig{MaxCreatures: 12, MaxRegions: 6, MaxEntries: 30, MaxKillsPerEntry: 8}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		addCreature(t, c, fmt.Sprintf("creature-cfg-%d", i), "forest", 2)
	}
	if got := len(c.Creatures()); got != 10 {
		t.Fatalf("len(Creatures()) = %d, want 10", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	cases := []impl.CodexConfig{
		{MaxCreatures: 0, MaxRegions: 4, MaxEntries: 16, MaxKillsPerEntry: 5},
		{MaxCreatures: 8, MaxRegions: 0, MaxEntries: 16, MaxKillsPerEntry: 5},
		{MaxCreatures: 8, MaxRegions: 4, MaxEntries: 0, MaxKillsPerEntry: 5},
		{MaxCreatures: 8, MaxRegions: 4, MaxEntries: 16, MaxKillsPerEntry: 0},
	}
	for i, cfg := range cases {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := c.Config(); got != testCodexConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAddCreatureRecordsRegionAndThreshold(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	creature := addCreature(t, c, "creature-a", "forest", 4)
	if creature.Region != "forest" || creature.Threshold != 4 || creature.Generation == 0 {
		t.Fatalf("creature = %+v, want the forest creature", creature)
	}
	if got := c.Threshold("creature-a"); got != 4 {
		t.Fatalf("Threshold() = %d, want 4", got)
	}
	if creatures := c.CreaturesInRegion("forest"); len(creatures) != 1 || creatures[0] != "creature-a" {
		t.Fatalf("CreaturesInRegion() = %v, want [creature-a]", creatures)
	}
	if got := c.RegionUsage("forest"); got != 1 {
		t.Fatalf("RegionUsage() = %d, want 1", got)
	}
}

func TestRecordKillCountsToThreshold(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	addCreature(t, c, "creature-a", "forest", 2)
	entry, err := c.RecordKill("alice", "creature-a")
	if err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	if entry.Kills != 1 || entry.Unlocked || entry.Generation == 0 {
		t.Fatalf("entry = %+v, want one kill and no unlock yet", entry)
	}
	entry, err = c.RecordKill("alice", "creature-a")
	if err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	if entry.Kills != 2 || entry.Unlocked {
		t.Fatalf("entry = %+v, want two kills but no unlock before the explicit unlock", entry)
	}
	if c.Unlocked("alice", "creature-a") {
		t.Fatalf("Unlocked() = true, want false before the explicit unlock")
	}
	if stats := c.Stats(); stats.Kills != 2 || stats.Unlocked != 0 || stats.Entries != 1 {
		t.Fatalf("stats = %+v, want two kills and no unlock", stats)
	}
}

func TestUnlockManuallyUnlocksEntry(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	addCreature(t, c, "creature-a", "forest", 3)
	for i := 0; i < 3; i++ {
		if _, err := c.RecordKill("alice", "creature-a"); err != nil {
			t.Fatalf("RecordKill failed: %v", err)
		}
	}
	entry, ok := c.EntryOf("alice", "creature-a")
	if !ok || entry.Unlocked || entry.Kills != 3 {
		t.Fatalf("entry = %+v/%v, want three kills and no unlock yet", entry, ok)
	}
	unlocked, err := c.Unlock("alice", "creature-a")
	if err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	if !unlocked.Unlocked {
		t.Fatalf("entry = %+v, want the unlocked state", unlocked)
	}
	if got := c.UnlockedCount("alice"); got != 1 {
		t.Fatalf("UnlockedCount() = %d, want 1", got)
	}
	addCreature(t, c, "creature-b", "forest", 4)
	if _, err := c.Unlock("alice", "creature-b"); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("unlock without entry error = %v, want ErrEntryNotFound", err)
	}
	if _, err := c.RecordKill("alice", "creature-b"); err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	if _, err := c.Unlock("alice", "creature-b"); !errors.Is(err, impl.ErrThresholdNotMet) {
		t.Fatalf("unlock before threshold error = %v, want ErrThresholdNotMet", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := c.RecordKill("alice", "creature-b"); err != nil {
			t.Fatalf("RecordKill failed: %v", err)
		}
	}
	if _, err := c.Unlock("alice", "creature-b"); err != nil {
		t.Fatalf("Unlock at threshold failed: %v", err)
	}
	if _, err := c.Unlock("alice", "creature-b"); !errors.Is(err, impl.ErrAlreadyUnlocked) {
		t.Fatalf("repeat unlock error = %v, want ErrAlreadyUnlocked", err)
	}
}

func TestRegionProgressCountsUnlocks(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	addCreature(t, c, "creature-a", "forest", 1)
	addCreature(t, c, "creature-b", "forest", 1)
	addCreature(t, c, "creature-c", "cave", 1)
	for _, id := range []string{"creature-a", "creature-b", "creature-c"} {
		if _, err := c.RecordKill("alice", id); err != nil {
			t.Fatalf("RecordKill(%q) failed: %v", id, err)
		}
		if _, err := c.Unlock("alice", id); err != nil {
			t.Fatalf("Unlock(%q) failed: %v", id, err)
		}
	}
	if got := c.RegionProgress("alice", "forest"); got != 2 {
		t.Fatalf("RegionProgress(forest) = %d, want 2", got)
	}
	if got := c.RegionProgress("alice", "cave"); got != 1 {
		t.Fatalf("RegionProgress(cave) = %d, want 1", got)
	}
	if got := c.UnlockedCount("alice"); got != 3 {
		t.Fatalf("UnlockedCount() = %d, want 3", got)
	}
}

func TestAddCreatureRejectsDuplicateID(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	addCreature(t, c, "creature-a", "forest", 2)
	if _, err := c.AddCreature("creature-a", "cave", 3); !errors.Is(err, impl.ErrCreatureExists) {
		t.Fatalf("duplicate creature error = %v, want ErrCreatureExists", err)
	}
	creature, ok := c.Creature("creature-a")
	if !ok || creature.Region != "forest" || creature.Threshold != 2 {
		t.Fatalf("creature = %+v/%v, want the original creature", creature, ok)
	}
}

func TestRecordKillRejectsUnknownCreature(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	if _, err := c.RecordKill("alice", "creature-missing"); !errors.Is(err, impl.ErrCreatureNotFound) {
		t.Fatalf("unknown creature error = %v, want ErrCreatureNotFound", err)
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestUnlockRejectsBeforeThresholdAndRepeat(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	addCreature(t, c, "creature-a", "forest", 2)
	if _, err := c.Unlock("alice", "creature-a"); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("unlock without entry error = %v, want ErrEntryNotFound", err)
	}
	if _, err := c.RecordKill("alice", "creature-a"); err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	if _, err := c.Unlock("alice", "creature-a"); !errors.Is(err, impl.ErrThresholdNotMet) {
		t.Fatalf("unlock before threshold error = %v, want ErrThresholdNotMet", err)
	}
	if _, err := c.RecordKill("alice", "creature-a"); err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	if _, err := c.Unlock("alice", "creature-a"); !errors.Is(err, impl.ErrAlreadyUnlocked) {
		t.Fatalf("repeat unlock error = %v, want ErrAlreadyUnlocked", err)
	}
	if got := c.Kills("alice", "creature-a"); got != 2 {
		t.Fatalf("Kills() = %d, want 2", got)
	}
}

func TestCreatureCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testCodexConfig()
	cfg.MaxCreatures = 2
	c := newTestCodex(t, cfg)
	addCreature(t, c, "creature-a", "forest", 1)
	addCreature(t, c, "creature-b", "forest", 1)
	if _, err := c.AddCreature("creature-c", "forest", 1); !errors.Is(err, impl.ErrCreatureCap) {
		t.Fatalf("creature over capacity error = %v, want ErrCreatureCap", err)
	}
	if err := c.RemoveCreature("creature-a"); err != nil {
		t.Fatalf("RemoveCreature failed: %v", err)
	}
	addCreature(t, c, "creature-c", "forest", 1)
	if got := len(c.Creatures()); got != 2 {
		t.Fatalf("len(Creatures()) = %d, want 2", got)
	}
}

func TestRegionCapacityEnforced(t *testing.T) {
	cfg := testCodexConfig()
	cfg.MaxRegions = 2
	c := newTestCodex(t, cfg)
	addCreature(t, c, "creature-a", "forest", 1)
	addCreature(t, c, "creature-b", "cave", 1)
	if _, err := c.AddCreature("creature-c", "desert", 1); !errors.Is(err, impl.ErrRegionCap) {
		t.Fatalf("region over capacity error = %v, want ErrRegionCap", err)
	}
	addCreature(t, c, "creature-c", "forest", 1)
	if got := c.RegionUsage("forest"); got != 2 {
		t.Fatalf("RegionUsage(forest) = %d, want 2", got)
	}
}

func TestSnapshotRestoresKillsAndUnlocks(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	addCreature(t, c, "creature-a", "forest", 2)
	addCreature(t, c, "creature-b", "cave", 3)
	if _, err := c.RecordKill("alice", "creature-a"); err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	if _, err := c.RecordKill("alice", "creature-a"); err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	if _, err := c.Unlock("alice", "creature-a"); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	if _, err := c.RecordKill("bob", "creature-b"); err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewBestiaryCodex(testCodexConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !restored.Unlocked("alice", "creature-a") {
		t.Fatalf("restored alice unlock missing")
	}
	if got := restored.Kills("bob", "creature-b"); got != 1 {
		t.Fatalf("restored bob kills = %d, want 1", got)
	}
	if got := restored.RegionProgress("alice", "forest"); got != 1 {
		t.Fatalf("restored region progress = %d, want 1", got)
	}
	if _, err := restored.RecordKill("bob", "creature-b"); err != nil {
		t.Fatalf("RecordKill after restore failed: %v", err)
	}
	if got := restored.Kills("bob", "creature-b"); got != 2 {
		t.Fatalf("bob kills = %d, want 2", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := newTestCodex(t, testCodexConfig())
	addCreature(t, c, "creature-a", "forest", 2)
	if _, err := c.RecordKill("alice", "creature-a"); err != nil {
		t.Fatalf("RecordKill failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte("{not-codex")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := c.Kills("alice", "creature-a"); got != 1 {
		t.Fatalf("kills after rejected restore = %d, want 1", got)
	}
}

func TestConcurrentRecordKillDifferentPlayers(t *testing.T) {
	cfg := testCodexConfig()
	cfg.MaxEntries = 32
	c := newTestCodex(t, cfg)
	addCreature(t, c, "creature-a", "forest", 2)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = c.RecordKill(fmt.Sprintf("player-%02d", i), "creature-a")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("kill %d failed: %v", i, err)
		}
	}
	if got := c.Stats().Kills; got != int64(workers) {
		t.Fatalf("Stats().Kills = %d, want %d", got, workers)
	}
	if got := c.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if got := c.Kills(fmt.Sprintf("player-%02d", i), "creature-a"); got != 1 {
			t.Fatalf("player %d kills = %d, want 1", i, got)
		}
	}
}
