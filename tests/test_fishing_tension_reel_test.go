package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-fishing-tension-reel"
)

func testReelConfig() impl.ReelConfig {
	return impl.ReelConfig{
		MaxRods:     8,
		MaxTension:  120,
		MaxProgress: 100,
		MaxCatchLog: 8,
	}
}

func addTestRod(t *testing.T, l *impl.FishingReelLedger, id, owner string) impl.Rod {
	t.Helper()
	rod, err := l.AddRod(id, owner)
	if err != nil {
		t.Fatalf("AddRod(%q) failed: %v", id, err)
	}
	return rod
}

func reelToReady(t *testing.T, l *impl.FishingReelLedger, rodID string) {
	t.Helper()
	for i := 0; i < 3; i++ {
		if _, err := l.Reel(rodID, 40); err != nil {
			t.Fatalf("Reel(%q) failed: %v", rodID, err)
		}
	}
}

func TestAddRodStartsIdle(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	rod := addTestRod(t, l, "rod-1", "alice")
	if rod.ID != "rod-1" || rod.Owner != "alice" || rod.Tension != 0 || rod.Progress != 0 ||
		rod.State != impl.RodIdle || rod.Fish != "" {
		t.Fatalf("rod = %+v, want a fresh idle rod owned by alice", rod)
	}
	stored, ok := l.Rod("rod-1")
	if !ok || stored.State != impl.RodIdle || stored.Owner != "alice" {
		t.Fatalf("stored rod = %+v/%v, want the idle rod", stored, ok)
	}
	if rods := l.RodsOf("alice"); len(rods) != 1 || rods[0] != "rod-1" {
		t.Fatalf("alice rods = %v, want only rod-1", rods)
	}
	if stats := l.Stats(); stats.Rods != 1 || stats.Casts != 0 {
		t.Fatalf("stats = %+v, want one rod and no casts", stats)
	}
}

func TestConfigureReplacesReelBounds(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	cfg := impl.ReelConfig{
		MaxRods:     12,
		MaxTension:  200,
		MaxProgress: 150,
		MaxCatchLog: 12,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		addTestRod(t, l, fmt.Sprintf("rod-cfg-%02d", i), "alice")
	}
	if count := len(l.RodsOf("alice")); count != 12 {
		t.Fatalf("alice rods = %d, want 12 under the new bound", count)
	}
}

func TestAddRodRejectsEmptyIdentity(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	if _, err := l.AddRod("", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty rod identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AddRod("rod-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty owner error = %v, want ErrInvalidArgument", err)
	}
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.AddRod("rod-1", "bob"); !errors.Is(err, impl.ErrRodExists) {
		t.Fatalf("duplicate rod error = %v, want ErrRodExists", err)
	}
	if stats := l.Stats(); stats.Rods != 1 {
		t.Fatalf("stats = %+v, want one rod after rejected additions", stats)
	}
}

func TestCastHooksFishOnRod(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	addTestRod(t, l, "rod-1", "alice")
	result, err := l.Cast("rod-1", "carp", "lake", 5)
	if err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	if result.RodID != "rod-1" || result.Fish != "carp" || result.Zone != "lake" ||
		result.Weight != 5 || result.Tension != 0 || result.Progress != 0 {
		t.Fatalf("cast = %+v, want a fresh carp hook in the lake", result)
	}
	stored, ok := l.Rod("rod-1")
	if !ok || stored.State != impl.RodHooked || stored.Fish != "carp" || stored.Zone != "lake" || stored.Tension != 0 {
		t.Fatalf("rod = %+v/%v, want the hooked carp", stored, ok)
	}
	if fish, ok := l.Fish("rod-1"); !ok || fish != "carp" {
		t.Fatalf("Fish(rod-1) = %q/%v, want carp", fish, ok)
	}
	if stats := l.Stats(); stats.Casts != 1 {
		t.Fatalf("stats = %+v, want one cast", stats)
	}
}

func TestReelAdvancesProgressToReady(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 5); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	tick, err := l.Reel("rod-1", 40)
	if err != nil {
		t.Fatalf("first reel failed: %v", err)
	}
	if tick.Tension != 40 || tick.Progress != 40 || tick.State != impl.RodHooked {
		t.Fatalf("first tick = %+v, want 40 tension and 40 progress while hooked", tick)
	}
	if _, err := l.Reel("rod-1", 40); err != nil {
		t.Fatalf("second reel failed: %v", err)
	}
	tick, err = l.Reel("rod-1", 40)
	if err != nil {
		t.Fatalf("third reel failed: %v", err)
	}
	if tick.Progress != 120 || tick.Tension != 120 || tick.State != impl.RodReady {
		t.Fatalf("third tick = %+v, want the fish ready at 120 progress", tick)
	}
	if progress := l.Progress("rod-1"); progress != 120 {
		t.Fatalf("progress = %d, want 120", progress)
	}
}

func TestSlackLowersTension(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 5); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	if _, err := l.Reel("rod-1", 50); err != nil {
		t.Fatalf("Reel failed: %v", err)
	}
	tick, err := l.Slack("rod-1", 30)
	if err != nil {
		t.Fatalf("Slack failed: %v", err)
	}
	if tick.Tension != 20 || tick.Progress != 50 || tick.State != impl.RodHooked {
		t.Fatalf("slack tick = %+v, want 20 tension and 50 progress", tick)
	}
	if _, err := l.Slack("rod-1", 30); err != nil {
		t.Fatalf("second slack failed: %v", err)
	}
	if tension := l.Tension("rod-1"); tension != 0 {
		t.Fatalf("tension = %d, want zero after full slack", tension)
	}
	if progress := l.Progress("rod-1"); progress != 50 {
		t.Fatalf("progress = %d, want 50 after slack", progress)
	}
}

func TestLandRecordsCatchAndWeight(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 7); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	reelToReady(t, l, "rod-1")
	record, err := l.Land("rod-1")
	if err != nil {
		t.Fatalf("Land failed: %v", err)
	}
	if record.RodID != "rod-1" || record.Owner != "alice" || record.Fish != "carp" ||
		record.Zone != "lake" || record.Weight != 7 {
		t.Fatalf("record = %+v, want alice landing the seven-weight carp", record)
	}
	if stored, ok := l.Rod("rod-1"); !ok || stored.State != impl.RodLanded || stored.Fish != "" {
		t.Fatalf("rod = %+v/%v, want the landed rod with no fish", stored, ok)
	}
	if log := l.CatchLog("alice"); len(log) != 1 || log[0].Fish != "carp" {
		t.Fatalf("catch log = %+v, want the single carp", log)
	}
	if total := l.TotalWeight("alice"); total != 7 {
		t.Fatalf("total weight = %d, want 7", total)
	}
	if stats := l.Stats(); stats.Landed != 1 || stats.TotalWeight != 7 {
		t.Fatalf("stats = %+v, want one landing of weight 7", stats)
	}
}

func TestReelSnapsWhenTensionExceedsLine(t *testing.T) {
	cfg := testReelConfig()
	cfg.MaxTension = 100
	l := impl.NewFishingReelLedger(cfg)
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 5); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	if _, err := l.Reel("rod-1", 40); err != nil {
		t.Fatalf("first reel failed: %v", err)
	}
	if _, err := l.Reel("rod-1", 40); err != nil {
		t.Fatalf("second reel failed: %v", err)
	}
	tick, err := l.Reel("rod-1", 40)
	if err != nil {
		t.Fatalf("third reel failed: %v", err)
	}
	if tick.State != impl.RodSnapped || tick.Tension != 120 {
		t.Fatalf("tick = %+v, want a snapped line at 120 tension", tick)
	}
	if _, err := l.Land("rod-1"); !errors.Is(err, impl.ErrRodState) {
		t.Fatalf("land after snap error = %v, want ErrRodState", err)
	}
	if stats := l.Stats(); stats.Snapped != 1 || stats.Landed != 0 {
		t.Fatalf("stats = %+v, want one snapped line and no landing", stats)
	}
}

func TestLandRejectsUnreadyRod(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 5); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	if _, err := l.Reel("rod-1", 40); err != nil {
		t.Fatalf("Reel failed: %v", err)
	}
	if _, err := l.Land("rod-1"); !errors.Is(err, impl.ErrRodState) {
		t.Fatalf("land before ready error = %v, want ErrRodState", err)
	}
	if stored, ok := l.Rod("rod-1"); !ok || stored.State != impl.RodHooked || stored.Progress != 40 {
		t.Fatalf("rod = %+v/%v, want the untouched hooked rod", stored, ok)
	}
	if total := l.TotalWeight("alice"); total != 0 {
		t.Fatalf("total weight = %d, want 0", total)
	}
}

func TestCastRejectsUnknownRod(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	if _, err := l.Cast("rod-missing", "carp", "lake", 5); !errors.Is(err, impl.ErrRodNotFound) {
		t.Fatalf("unknown rod cast error = %v, want ErrRodNotFound", err)
	}
	if _, err := l.Reel("rod-missing", 10); !errors.Is(err, impl.ErrRodNotFound) {
		t.Fatalf("unknown rod reel error = %v, want ErrRodNotFound", err)
	}
	if stats := l.Stats(); stats.Casts != 0 || stats.Rejections != 2 {
		t.Fatalf("stats = %+v, want two rejections and no casts", stats)
	}
}

func TestAddRodEnforcesRodCap(t *testing.T) {
	cfg := testReelConfig()
	cfg.MaxRods = 2
	l := impl.NewFishingReelLedger(cfg)
	addTestRod(t, l, "rod-1", "alice")
	addTestRod(t, l, "rod-2", "bob")
	if _, err := l.AddRod("rod-3", "carol"); !errors.Is(err, impl.ErrRodCap) {
		t.Fatalf("rod cap error = %v, want ErrRodCap", err)
	}
	if stats := l.Stats(); stats.Rods != 2 {
		t.Fatalf("stats = %+v, want two rods", stats)
	}
	if _, err := l.RemoveRod("rod-1"); err != nil {
		t.Fatalf("RemoveRod failed: %v", err)
	}
	addTestRod(t, l, "rod-3", "carol")
	if stats := l.Stats(); stats.Rods != 2 {
		t.Fatalf("stats after capacity was released = %+v, want two rods", stats)
	}
}

func TestCatchLogEnforcesCap(t *testing.T) {
	cfg := testReelConfig()
	cfg.MaxCatchLog = 1
	l := impl.NewFishingReelLedger(cfg)
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 5); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	reelToReady(t, l, "rod-1")
	if _, err := l.Land("rod-1"); err != nil {
		t.Fatalf("first land failed: %v", err)
	}
	addTestRod(t, l, "rod-2", "bob")
	if _, err := l.Cast("rod-2", "bass", "river", 6); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	reelToReady(t, l, "rod-2")
	if _, err := l.Land("rod-2"); !errors.Is(err, impl.ErrCatchLogFull) {
		t.Fatalf("second land error = %v, want ErrCatchLogFull", err)
	}
	if stored, ok := l.Rod("rod-2"); !ok || stored.State != impl.RodReady {
		t.Fatalf("rod = %+v/%v, want the ready rod untouched", stored, ok)
	}
	if total := l.TotalWeight("alice") + l.TotalWeight("bob"); total != 5 {
		t.Fatalf("total weight = %d, want only the first catch", total)
	}
}

func TestSnapshotRestoresHookedFish(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 7); err != nil {
		t.Fatalf("Cast failed: %v", err)
	}
	if _, err := l.Reel("rod-1", 40); err != nil {
		t.Fatalf("Reel failed: %v", err)
	}
	if _, err := l.Reel("rod-1", 40); err != nil {
		t.Fatalf("Reel failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewFishingReelLedger(testReelConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.Rod("rod-1")
	if !ok || stored.State != impl.RodHooked || stored.Fish != "carp" || stored.Tension != 80 || stored.Progress != 80 {
		t.Fatalf("restored rod = %+v/%v, want the eighty-progress carp", stored, ok)
	}
	if _, err := restored.Reel("rod-1", 40); err != nil {
		t.Fatalf("Reel after restore failed: %v", err)
	}
	record, err := restored.Land("rod-1")
	if err != nil {
		t.Fatalf("Land after restore failed: %v", err)
	}
	if record.Fish != "carp" || record.Weight != 7 {
		t.Fatalf("record = %+v, want the restored carp", record)
	}
	if total := restored.TotalWeight("alice"); total != 7 {
		t.Fatalf("total weight after restore = %d, want 7", total)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := impl.NewFishingReelLedger(testReelConfig())
	addTestRod(t, l, "rod-1", "alice")
	if _, err := l.Cast("rod-1", "carp", "lake", 5); err != nil {
		t.Fatalf("Cast failed: %v", err)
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
	stored, ok := l.Rod("rod-1")
	if !ok || stored.State != impl.RodHooked || stored.Fish != "carp" {
		t.Fatalf("rod after rejected restore = %+v/%v, want the untouched hooked carp", stored, ok)
	}
	if stats := l.Stats(); stats.Casts != 1 || stats.Landed != 0 {
		t.Fatalf("stats after rejected restore = %+v, want the untouched counters", stats)
	}
}

func TestConcurrentDistinctRodsAreIsolated(t *testing.T) {
	cfg := testReelConfig()
	cfg.MaxRods = 16
	cfg.MaxCatchLog = 16
	l := impl.NewFishingReelLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		addTestRod(t, l, fmt.Sprintf("rod-%02d", i), fmt.Sprintf("owner-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			rodID := fmt.Sprintf("rod-%02d", i)
			if _, err := l.Cast(rodID, "carp", "lake", int64(3+i)); err != nil {
				errs[i] = err
				return
			}
			for j := 0; j < 3; j++ {
				if _, err := l.Reel(rodID, 40); err != nil {
					errs[i] = err
					return
				}
			}
			_, errs[i] = l.Land(rodID)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("rod %d failed: %v", i, err)
		}
	}
	if stats := l.Stats(); stats.Landed != workers || stats.Rods != workers {
		t.Fatalf("stats = %+v, want %d rods and %d landings", stats, workers, workers)
	}
	var wantWeight int64
	for i := 0; i < workers; i++ {
		wantWeight += int64(3 + i)
	}
	if total := l.TotalWeight("owner-00") + l.TotalWeight("owner-01"); total != 3+4 {
		t.Fatalf("first two owners total = %d, want 7", total)
	}
	if total := l.TotalWeight("owner-00") + l.TotalWeight("owner-01") + l.TotalWeight("owner-02") +
		l.TotalWeight("owner-03") + l.TotalWeight("owner-04") + l.TotalWeight("owner-05") +
		l.TotalWeight("owner-06") + l.TotalWeight("owner-07"); total != wantWeight {
		t.Fatalf("all owners total = %d, want %d", total, wantWeight)
	}
}
