package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-fishing-catch-log"
)

func fishingTestConfig() impl.FishingConfig {
	return impl.FishingConfig{
		MaxSpots:      8,
		MaxCatches:    8,
		MaxBatch:      3,
		MaxWeight:     1000,
		MaxTop:        3,
		TripRetention: 1,
	}
}

func mustAddFishingSpot(t *testing.T, f *impl.FishingLog, spotID string) {
	t.Helper()
	if err := f.AddSpot(spotID); err != nil {
		t.Fatalf("AddSpot(%q): %v", spotID, err)
	}
}

func mustCastAtSpot(t *testing.T, f *impl.FishingLog, spotID, species string, weight int64) impl.SpotReport {
	t.Helper()
	report, err := f.Cast(impl.Cast{SpotID: spotID, Species: species, Weight: weight})
	if err != nil {
		t.Fatalf("Cast(%q, %q, %d): %v", spotID, species, weight, err)
	}
	return report
}

func mustReelAtSpot(t *testing.T, f *impl.FishingLog, spotID, anglerID string) impl.CatchRecord {
	t.Helper()
	record, err := f.Reel(spotID, anglerID)
	if err != nil {
		t.Fatalf("Reel(%q, %q): %v", spotID, anglerID, err)
	}
	return record
}

func TestConfigureRejectsDegenerateFishingBounds(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	if err := f.Configure(impl.FishingConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	badTop := fishingTestConfig()
	badTop.MaxTop = 9
	if err := f.Configure(badTop); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(top above spots) error = %v, want ErrInvalidArgument", err)
	}
	badWeight := fishingTestConfig()
	badWeight.MaxWeight = 0
	if err := f.Configure(badWeight); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(zero weight) error = %v, want ErrInvalidArgument", err)
	}
	got := f.Config()
	if got.MaxSpots != 8 || got.MaxCatches != 8 || got.MaxBatch != 3 || got.MaxWeight != 1000 || got.MaxTop != 3 || got.TripRetention != 1 {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterBoundsAndKeepsCatches(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	mustAddFishingSpot(t, f, "spot-a")
	mustCastAtSpot(t, f, "spot-a", "carp", 800)
	first := mustReelAtSpot(t, f, "spot-a", "angler-a")
	if first.Weight != 800 || first.Trip != 1 || first.State != impl.CatchActive {
		t.Fatalf("first catch = %+v, want an active 800", first)
	}
	tight := impl.FishingConfig{
		MaxSpots:      8,
		MaxCatches:    8,
		MaxBatch:      2,
		MaxWeight:     500,
		MaxTop:        2,
		TripRetention: 2,
	}
	if err := f.Configure(tight); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	got := f.Config()
	if got.MaxWeight != 500 || got.MaxBatch != 2 || got.MaxTop != 2 || got.TripRetention != 2 {
		t.Fatalf("Config after configure = %+v, want the tight bounds", got)
	}
	kept, ok := f.AnglerTotals("angler-a")
	if !ok || kept.Catches != 1 || kept.TotalWeight != 800 || kept.Heaviest != 800 {
		t.Fatalf("angler-a after configure = %+v/%v, want the catch untouched", kept, ok)
	}
	if _, err := f.Cast(impl.Cast{SpotID: "spot-a", Species: "carp", Weight: 600}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("cast above the new maximum error = %v, want ErrInvalidArgument", err)
	}
	mustCastAtSpot(t, f, "spot-a", "carp", 400)
	second := mustReelAtSpot(t, f, "spot-a", "angler-a")
	if second.Weight != 400 || second.Trip != 1 {
		t.Fatalf("second catch = %+v, want an active 400", second)
	}
}

func TestAddSpotRejectsEmptyAndDuplicateIdentities(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	if err := f.AddSpot(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty spot error = %v, want ErrInvalidArgument", err)
	}
	mustAddFishingSpot(t, f, "spot-a")
	if err := f.AddSpot("spot-a"); !errors.Is(err, impl.ErrSpotExists) {
		t.Fatalf("duplicate spot error = %v, want ErrSpotExists", err)
	}
	if got := f.SpotCount(); got != 1 {
		t.Fatalf("SpotCount = %d, want 1", got)
	}
	report, ok := f.SpotState("spot-a")
	if !ok || report.SpotID != "spot-a" || report.Pending || report.Casts != 0 || report.Trip != 1 {
		t.Fatalf("SpotState(spot-a) = %+v/%v, want an idle spot in trip 1", report, ok)
	}
	stats := f.Stats()
	if stats.Spots != 1 || stats.Catches != 0 || stats.Casts != 0 || stats.Reels != 0 {
		t.Fatalf("stats = %+v, want one idle spot", stats)
	}
}

func TestCastRequiresIdleKnownSpot(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	if _, err := f.Cast(impl.Cast{SpotID: "spot-ghost", Species: "carp", Weight: 100}); !errors.Is(err, impl.ErrSpotNotFound) {
		t.Fatalf("unknown spot cast error = %v, want ErrSpotNotFound", err)
	}
	mustAddFishingSpot(t, f, "spot-a")
	if _, err := f.Cast(impl.Cast{SpotID: "spot-a", Species: "", Weight: 100}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty species error = %v, want ErrInvalidArgument", err)
	}
	if _, err := f.Cast(impl.Cast{SpotID: "spot-a", Species: "carp", Weight: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero weight error = %v, want ErrInvalidArgument", err)
	}
	if _, err := f.Cast(impl.Cast{SpotID: "spot-a", Species: "carp", Weight: 1001}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("oversized weight error = %v, want ErrInvalidArgument", err)
	}
	report := mustCastAtSpot(t, f, "spot-a", "carp", 500)
	if !report.Pending || report.Species != "carp" || report.Weight != 500 || report.Casts != 1 || report.Trip != 1 {
		t.Fatalf("cast report = %+v, want a pending 500 carp", report)
	}
	if _, err := f.Cast(impl.Cast{SpotID: "spot-a", Species: "bass", Weight: 200}); !errors.Is(err, impl.ErrSpotBusy) {
		t.Fatalf("busy spot cast error = %v, want ErrSpotBusy", err)
	}
	stats := f.Stats()
	if stats.Casts != 1 || stats.Rejections != 4 || stats.Catches != 0 {
		t.Fatalf("stats = %+v, want one cast and four rejections", stats)
	}
}

func TestReelRecordsCatchAndClearsSpot(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	mustAddFishingSpot(t, f, "spot-a")
	mustCastAtSpot(t, f, "spot-a", "carp", 500)
	record := mustReelAtSpot(t, f, "spot-a", "angler-a")
	if record.CatchID != 1 || record.SpotID != "spot-a" || record.AnglerID != "angler-a" || record.Species != "carp" || record.Weight != 500 || record.Trip != 1 || record.State != impl.CatchActive {
		t.Fatalf("catch record = %+v, want the first active carp", record)
	}
	report, ok := f.SpotState("spot-a")
	if !ok || report.Pending || report.Casts != 1 {
		t.Fatalf("spot after reel = %+v/%v, want an idle spot with one cast", report, ok)
	}
	stats := f.Stats()
	if stats.Casts != 1 || stats.Reels != 1 || stats.Catches != 1 || stats.Anglers != 1 || stats.Pending != 0 || stats.Heaviest != 500 {
		t.Fatalf("stats = %+v, want one recorded catch", stats)
	}
	if got := f.CatchCount(); got != 1 {
		t.Fatalf("CatchCount = %d, want 1", got)
	}
}

func TestReelRejectsEmptyAnglerAndMissingCatch(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	mustAddFishingSpot(t, f, "spot-a")
	if _, err := f.Reel("spot-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty angler error = %v, want ErrInvalidArgument", err)
	}
	if _, err := f.Reel("spot-a", "angler-a"); !errors.Is(err, impl.ErrNoCatch) {
		t.Fatalf("idle spot reel error = %v, want ErrNoCatch", err)
	}
	if _, err := f.Reel("spot-ghost", "angler-a"); !errors.Is(err, impl.ErrSpotNotFound) {
		t.Fatalf("unknown spot reel error = %v, want ErrSpotNotFound", err)
	}
	if _, err := f.Reel("", "angler-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty spot reel error = %v, want ErrInvalidArgument", err)
	}
	stats := f.Stats()
	if stats.Reels != 0 || stats.Catches != 0 || stats.Rejections != 4 {
		t.Fatalf("stats = %+v, want no reels and four rejections", stats)
	}
}

func TestCatchCapacityKeepsPendingCast(t *testing.T) {
	cfg := fishingTestConfig()
	cfg.MaxCatches = 2
	f := impl.NewFishingLog(cfg)
	for _, spotID := range []string{"spot-a", "spot-b", "spot-c"} {
		mustAddFishingSpot(t, f, spotID)
	}
	mustCastAtSpot(t, f, "spot-a", "carp", 100)
	mustReelAtSpot(t, f, "spot-a", "angler-a")
	mustCastAtSpot(t, f, "spot-b", "carp", 200)
	mustReelAtSpot(t, f, "spot-b", "angler-b")
	mustCastAtSpot(t, f, "spot-c", "carp", 300)
	if _, err := f.Reel("spot-c", "angler-c"); !errors.Is(err, impl.ErrCatchCapacity) {
		t.Fatalf("full catch log error = %v, want ErrCatchCapacity", err)
	}
	report, ok := f.SpotState("spot-c")
	if !ok || !report.Pending || report.Weight != 300 {
		t.Fatalf("spot-c after rejected reel = %+v/%v, want the pending cast retained", report, ok)
	}
	if got := f.CatchCount(); got != 2 {
		t.Fatalf("CatchCount = %d, want 2", got)
	}
	stats := f.Stats()
	if stats.Reels != 2 || stats.Rejections != 1 || stats.Catches != 2 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want two recorded catches and one pending cast", stats)
	}
}

func TestSpeciesIndexTracksCountsAndWeights(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	mustAddFishingSpot(t, f, "spot-a")
	for _, cast := range []impl.Cast{
		{SpotID: "spot-a", Species: "carp", Weight: 300},
		{SpotID: "spot-a", Species: "carp", Weight: 500},
		{SpotID: "spot-a", Species: "bass", Weight: 200},
	} {
		mustCastAtSpot(t, f, cast.SpotID, cast.Species, cast.Weight)
		mustReelAtSpot(t, f, cast.SpotID, "angler-a")
	}
	if got := f.SpeciesCount("carp"); got != 2 {
		t.Fatalf("SpeciesCount(carp) = %d, want 2", got)
	}
	if got := f.SpeciesCount("bass"); got != 1 {
		t.Fatalf("SpeciesCount(bass) = %d, want 1", got)
	}
	if got := f.SpeciesCount("eel"); got != 0 {
		t.Fatalf("SpeciesCount(eel) = %d, want 0", got)
	}
	index := f.SpeciesIndex()
	if len(index) != 2 || index[0].Species != "carp" || index[0].Catches != 2 || index[0].TotalWeight != 800 || index[0].Heaviest != 500 {
		t.Fatalf("SpeciesIndex carp entry = %+v, want 2 catches of 800 with heaviest 500", index)
	}
	if index[1].Species != "bass" || index[1].Catches != 1 || index[1].TotalWeight != 200 || index[1].Heaviest != 200 {
		t.Fatalf("SpeciesIndex bass entry = %+v, want 1 catch of 200", index[1])
	}
	heaviest, ok := f.HeaviestCatch("carp")
	if !ok || heaviest.Weight != 500 || heaviest.Species != "carp" {
		t.Fatalf("HeaviestCatch(carp) = %+v/%v, want 500", heaviest, ok)
	}
	if _, ok := f.HeaviestCatch("eel"); ok {
		t.Fatal("HeaviestCatch returned a catch for an unrecorded species")
	}
	report, err := f.RefreshSpeciesIndex()
	if err != nil {
		t.Fatalf("RefreshSpeciesIndex: %v", err)
	}
	if report.Trip != 1 || report.Species != 2 || report.Catches != 3 || !report.Refreshed || report.Stale {
		t.Fatalf("species report = %+v, want two species and three catches", report)
	}
	status := f.SpeciesIndexStatus()
	if status.Species != 2 || status.Catches != 3 || !status.Refreshed || status.Stale {
		t.Fatalf("species status = %+v, want the refreshed index", status)
	}
	if got := f.Stats().Refreshes; got != 1 {
		t.Fatalf("Refreshes = %d, want 1", got)
	}
}

func TestTopSpeciesEnforcesCeilingBudget(t *testing.T) {
	cfg := fishingTestConfig()
	cfg.MaxTop = 2
	f := impl.NewFishingLog(cfg)
	mustAddFishingSpot(t, f, "spot-a")
	for _, cast := range []impl.Cast{
		{SpotID: "spot-a", Species: "carp", Weight: 100},
		{SpotID: "spot-a", Species: "carp", Weight: 200},
		{SpotID: "spot-a", Species: "carp", Weight: 300},
		{SpotID: "spot-a", Species: "bass", Weight: 400},
		{SpotID: "spot-a", Species: "bass", Weight: 500},
		{SpotID: "spot-a", Species: "eel", Weight: 600},
	} {
		mustCastAtSpot(t, f, cast.SpotID, cast.Species, cast.Weight)
		mustReelAtSpot(t, f, cast.SpotID, "angler-a")
	}
	for _, limit := range []int{0, -1} {
		if _, err := f.TopSpecies(limit); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("TopSpecies(%d) error = %v, want ErrInvalidArgument", limit, err)
		}
	}
	if _, err := f.TopSpecies(3); !errors.Is(err, impl.ErrIndexBudget) {
		t.Fatalf("TopSpecies(3) error = %v, want ErrIndexBudget", err)
	}
	top, err := f.TopSpecies(2)
	if err != nil {
		t.Fatalf("TopSpecies(2): %v", err)
	}
	if len(top) != 2 || top[0].Species != "carp" || top[0].Catches != 3 || top[1].Species != "bass" || top[1].Catches != 2 {
		t.Fatalf("TopSpecies(2) = %+v, want carp then bass", top)
	}
}

func TestAddSpotsRejectsDuplicateAndOverBatch(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	if _, err := f.AddSpots(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch error = %v, want ErrInvalidArgument", err)
	}
	over := []string{"spot-a", "spot-b", "spot-c", "spot-d"}
	if _, err := f.AddSpots(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("over batch limit error = %v, want ErrBatchBudget", err)
	}
	if _, err := f.AddSpots([]string{"spot-a", "spot-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate spot batch error = %v, want ErrInvalidArgument", err)
	}
	mustAddFishingSpot(t, f, "spot-a")
	if _, err := f.AddSpots([]string{"spot-b", "spot-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with an existing spot error = %v, want ErrInvalidArgument", err)
	}
	if got := f.SpotCount(); got != 1 {
		t.Fatalf("SpotCount after rejected batches = %d, want 1", got)
	}
	result, err := f.AddSpots([]string{"spot-b", "spot-c"})
	if err != nil {
		t.Fatalf("AddSpots(valid): %v", err)
	}
	if result.Accepted != 2 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want two accepted", result)
	}
	if got := f.SpotCount(); got != 3 {
		t.Fatalf("SpotCount after batch = %d, want 3", got)
	}
}

func TestSpotCapacityBlocksAdditionalSpots(t *testing.T) {
	cfg := fishingTestConfig()
	cfg.MaxSpots = 3
	f := impl.NewFishingLog(cfg)
	for _, spotID := range []string{"spot-a", "spot-b", "spot-c"} {
		mustAddFishingSpot(t, f, spotID)
	}
	if err := f.AddSpot("spot-d"); !errors.Is(err, impl.ErrSpotCapacity) {
		t.Fatalf("over spot capacity error = %v, want ErrSpotCapacity", err)
	}
	if got := f.SpotCount(); got != 3 {
		t.Fatalf("SpotCount at capacity = %d, want 3", got)
	}
	if err := f.RemoveSpot("spot-b"); err != nil {
		t.Fatalf("RemoveSpot(spot-b): %v", err)
	}
	if got := f.SpotCount(); got != 2 {
		t.Fatalf("SpotCount after removal = %d, want 2", got)
	}
	if err := f.RemoveSpot("spot-b"); !errors.Is(err, impl.ErrSpotNotFound) {
		t.Fatalf("second removal error = %v, want ErrSpotNotFound", err)
	}
	mustAddFishingSpot(t, f, "spot-d")
	if got := f.SpotCount(); got != 3 {
		t.Fatalf("SpotCount after refill = %d, want 3", got)
	}
	if got := f.Stats().Removals; got != 1 {
		t.Fatalf("Removals = %d, want 1", got)
	}
}

func TestRotateTripArchivesCatchesAndClearsPending(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	mustAddFishingSpot(t, f, "spot-a")
	mustCastAtSpot(t, f, "spot-a", "carp", 300)
	mustReelAtSpot(t, f, "spot-a", "angler-a")
	mustCastAtSpot(t, f, "spot-a", "bass", 400)
	mustReelAtSpot(t, f, "spot-a", "angler-b")
	mustCastAtSpot(t, f, "spot-a", "eel", 500)
	if got := f.RotateTrip(); got != 2 {
		t.Fatalf("RotateTrip = %d, want 2", got)
	}
	if got := f.Trip(); got != 2 {
		t.Fatalf("Trip = %d, want 2", got)
	}
	if got := f.CatchCount(); got != 2 {
		t.Fatalf("CatchCount = %d, want the catches retained", got)
	}
	report, ok := f.SpotState("spot-a")
	if !ok || report.Pending || report.Weight != 0 || report.Species != "" || report.Trip != 2 {
		t.Fatalf("spot after rotation = %+v/%v, want an idle spot in trip 2", report, ok)
	}
	log := f.AnglerLog("angler-a")
	if len(log) != 1 || log[0].State != impl.CatchArchived || log[0].Weight != 300 {
		t.Fatalf("angler-a log after rotation = %+v, want one archived catch", log)
	}
	if got := f.SpeciesCount("carp"); got != 1 {
		t.Fatalf("SpeciesCount(carp) after rotation = %d, want the archived catch still counted", got)
	}
	stats := f.Stats()
	if stats.Trips != 1 || stats.Pending != 0 || stats.Catches != 2 {
		t.Fatalf("stats after rotation = %+v, want the pending cast dropped", stats)
	}
	mustCastAtSpot(t, f, "spot-a", "carp", 600)
	fresh := mustReelAtSpot(t, f, "spot-a", "angler-a")
	if fresh.Trip != 2 || fresh.State != impl.CatchActive || fresh.Weight != 600 {
		t.Fatalf("catch in trip 2 = %+v, want an active 600", fresh)
	}
}

func TestCompactReclaimsArchivedCatches(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	mustAddFishingSpot(t, f, "spot-a")
	for _, weight := range []int64{300, 500} {
		mustCastAtSpot(t, f, "spot-a", "carp", weight)
		mustReelAtSpot(t, f, "spot-a", "angler-a")
	}
	if got := f.RotateTrip(); got != 2 {
		t.Fatalf("RotateTrip = %d, want 2", got)
	}
	first, err := f.Compact()
	if err != nil {
		t.Fatalf("Compact at trip 2: %v", err)
	}
	if first.Catches != 0 || first.Pending != 2 || first.Trip != 2 {
		t.Fatalf("compaction at trip 2 = %+v, want everything retained", first)
	}
	if got := f.RotateTrip(); got != 3 {
		t.Fatalf("second rotation = %d, want 3", got)
	}
	second, err := f.Compact()
	if err != nil {
		t.Fatalf("Compact at trip 3: %v", err)
	}
	if second.Catches != 2 || second.Pending != 0 || second.Trip != 3 {
		t.Fatalf("compaction at trip 3 = %+v, want two catches reclaimed", second)
	}
	if got := f.CatchCount(); got != 0 {
		t.Fatalf("CatchCount after compaction = %d, want 0", got)
	}
	if got := f.SpeciesCount("carp"); got != 0 {
		t.Fatalf("SpeciesCount(carp) after compaction = %d, want 0", got)
	}
	if _, ok := f.HeaviestCatch("carp"); ok {
		t.Fatal("HeaviestCatch returned a reclaimed catch")
	}
	last := f.Compaction()
	if last.Catches != 2 || last.Pending != 0 || last.Trip != 3 {
		t.Fatalf("Compaction = %+v, want the latest pass", last)
	}
	stats := f.Stats()
	if stats.Compactions != 2 || stats.Reclaimed != 2 || stats.Catches != 0 {
		t.Fatalf("stats after compactions = %+v, want two passes reclaiming two catches", stats)
	}
}

func TestSnapshotRestorePreservesCatchesSpeciesAndTrip(t *testing.T) {
	f := impl.NewFishingLog(fishingTestConfig())
	mustAddFishingSpot(t, f, "spot-a")
	mustCastAtSpot(t, f, "spot-a", "carp", 300)
	mustReelAtSpot(t, f, "spot-a", "angler-a")
	if got := f.RotateTrip(); got != 2 {
		t.Fatalf("RotateTrip = %d, want 2", got)
	}
	mustCastAtSpot(t, f, "spot-a", "bass", 200)
	mustReelAtSpot(t, f, "spot-a", "angler-a")
	if _, err := f.RefreshSpeciesIndex(); err != nil {
		t.Fatalf("RefreshSpeciesIndex: %v", err)
	}
	before := f.Stats()
	data, err := f.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewFishingLog(fishingTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Trip(); got != 2 {
		t.Fatalf("restored trip = %d, want 2", got)
	}
	if got := restored.SpotCount(); got != 1 {
		t.Fatalf("restored SpotCount = %d, want 1", got)
	}
	if got := restored.CatchCount(); got != 2 {
		t.Fatalf("restored CatchCount = %d, want 2", got)
	}
	if got := restored.AnglerCount(); got != 1 {
		t.Fatalf("restored AnglerCount = %d, want 1", got)
	}
	summary, ok := restored.AnglerTotals("angler-a")
	if !ok || summary.Catches != 2 || summary.TotalWeight != 500 || summary.Heaviest != 300 || summary.Species != 2 {
		t.Fatalf("restored angler-a = %+v/%v, want two catches across two species", summary, ok)
	}
	if got := restored.SpeciesCount("carp"); got != 1 {
		t.Fatalf("restored SpeciesCount(carp) = %d, want 1", got)
	}
	if got := restored.SpeciesCount("bass"); got != 1 {
		t.Fatalf("restored SpeciesCount(bass) = %d, want 1", got)
	}
	index := restored.SpeciesIndex()
	if len(index) != 2 || index[0].Species != "bass" || index[1].Species != "carp" {
		t.Fatalf("restored species index = %+v, want bass then carp", index)
	}
	log := restored.AnglerLog("angler-a")
	if len(log) != 2 || log[0].Species != "carp" || log[0].State != impl.CatchArchived || log[1].Species != "bass" || log[1].State != impl.CatchActive {
		t.Fatalf("restored angler log = %+v, want an archived carp then an active bass", log)
	}
	status := restored.SpeciesIndexStatus()
	if status.Trip != 2 || status.Species != 2 || status.Catches != 2 || !status.Refreshed || status.Stale {
		t.Fatalf("restored species status = %+v, want the snapshotted index", status)
	}
	mustCastAtSpot(t, restored, "spot-a", "carp", 100)
	next := mustReelAtSpot(t, restored, "spot-a", "angler-a")
	if next.CatchID != 3 || next.Trip != 2 || next.State != impl.CatchActive {
		t.Fatalf("catch after restore = %+v, want catch 3 in trip 2", next)
	}
	stats := restored.Stats()
	if stats.Reels != before.Reels+1 || stats.Catches != 3 {
		t.Fatalf("stats after restore = %+v, want the snapshotted counters plus one catch", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Trip(); got != 2 {
		t.Fatalf("Trip after rejected restore = %d, want 2", got)
	}
	if got := restored.CatchCount(); got != 3 {
		t.Fatalf("CatchCount after rejected restore = %d, want 3", got)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentReelDistinctSpots(t *testing.T) {
	cfg := fishingTestConfig()
	cfg.MaxSpots = 12
	cfg.MaxCatches = 12
	cfg.MaxBatch = 8
	f := impl.NewFishingLog(cfg)
	const count = 12
	for i := 0; i < count; i++ {
		spotID := fmt.Sprintf("spot-%02d", i)
		mustAddFishingSpot(t, f, spotID)
		mustCastAtSpot(t, f, spotID, "carp", int64(100+i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			spotID := fmt.Sprintf("spot-%02d", index)
			anglerID := fmt.Sprintf("angler-%02d", index)
			record, err := f.Reel(spotID, anglerID)
			if err != nil {
				failures <- fmt.Errorf("Reel(%q): %w", spotID, err)
				return
			}
			if record.Weight != int64(100+index) || record.Trip != 1 || record.State != impl.CatchActive {
				failures <- fmt.Errorf("Reel(%q) record = %+v", spotID, record)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent reel: %v", err)
	}
	stats := f.Stats()
	if stats.Reels != count || stats.Rejections != 0 || stats.Catches != count || stats.Pending != 0 || stats.Anglers != count {
		t.Fatalf("stats = %+v, want %d recorded catches", stats, count)
	}
	if got := f.CatchCount(); got != count {
		t.Fatalf("CatchCount = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		spotID := fmt.Sprintf("spot-%02d", i)
		report, ok := f.SpotState(spotID)
		if !ok || report.Pending || report.Casts != 1 {
			t.Fatalf("%s = %+v/%v, want an idle spot with one cast", spotID, report, ok)
		}
	}
	if got := f.SpeciesCount("carp"); got != count {
		t.Fatalf("SpeciesCount(carp) = %d, want %d", got, count)
	}
	report, err := f.RefreshSpeciesIndex()
	if err != nil {
		t.Fatalf("RefreshSpeciesIndex: %v", err)
	}
	if report.Species != 1 || report.Catches != count {
		t.Fatalf("species report = %+v, want one species with %d catches", report, count)
	}
	index := f.SpeciesIndex()
	if len(index) != 1 || index[0].Species != "carp" || index[0].Catches != count || index[0].TotalWeight != int64(100*count+count*(count-1)/2) || index[0].Heaviest != int64(100+count-1) {
		t.Fatalf("species index = %+v, want the carp population", index)
	}
}
