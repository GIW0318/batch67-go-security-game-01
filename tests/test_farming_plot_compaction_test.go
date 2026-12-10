package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-farming-plot-compaction"
)

func farmTestConfig() impl.FarmConfig {
	return impl.FarmConfig{
		MaxPlots:         8,
		MaxHarvests:      8,
		MaxBatch:         3,
		GrowSteps:        3,
		MaxYield:         1000,
		MaxTop:           3,
		HarvestRetention: 1,
		PlotRetention:    1,
	}
}

func mustAddFarmPlot(t *testing.T, f *impl.Farm, plotID string) {
	t.Helper()
	if err := f.AddPlot(plotID); err != nil {
		t.Fatalf("AddPlot(%q): %v", plotID, err)
	}
}

func mustSowCrop(t *testing.T, f *impl.Farm, plotID, crop string, yield int64) impl.PlotReport {
	t.Helper()
	report, err := f.Sow(impl.Seed{PlotID: plotID, Crop: crop, Yield: yield})
	if err != nil {
		t.Fatalf("Sow(%q, %q, %d): %v", plotID, crop, yield, err)
	}
	return report
}

func mustGrowCrop(t *testing.T, f *impl.Farm, plotID string) impl.PlotReport {
	t.Helper()
	report, err := f.Grow(plotID)
	if err != nil {
		t.Fatalf("Grow(%q): %v", plotID, err)
	}
	return report
}

func mustHarvestPlot(t *testing.T, f *impl.Farm, plotID, farmerID string) impl.HarvestRecord {
	t.Helper()
	record, err := f.Harvest(plotID, farmerID)
	if err != nil {
		t.Fatalf("Harvest(%q, %q): %v", plotID, farmerID, err)
	}
	return record
}

func mustMatureCrop(t *testing.T, f *impl.Farm, plotID, crop string, yield int64) {
	t.Helper()
	mustSowCrop(t, f, plotID, crop, yield)
	for stage := 1; stage < farmTestConfig().GrowSteps; stage++ {
		mustGrowCrop(t, f, plotID)
	}
}

func TestConfigureRejectsDegenerateFarmBounds(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	if err := f.Configure(impl.FarmConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	badTop := farmTestConfig()
	badTop.MaxTop = 9
	if err := f.Configure(badTop); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(top above plots) error = %v, want ErrInvalidArgument", err)
	}
	badSteps := farmTestConfig()
	badSteps.GrowSteps = 0
	if err := f.Configure(badSteps); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(zero growth steps) error = %v, want ErrInvalidArgument", err)
	}
	got := f.Config()
	if got.MaxPlots != 8 || got.MaxHarvests != 8 || got.MaxBatch != 3 || got.GrowSteps != 3 || got.MaxYield != 1000 || got.MaxTop != 3 {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterBoundsAndKeepsPlots(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	mustAddFarmPlot(t, f, "plot-a")
	mustMatureCrop(t, f, "plot-a", "wheat", 800)
	first := mustHarvestPlot(t, f, "plot-a", "farmer-a")
	if first.Yield != 800 || first.Cycle != 1 || first.State != impl.HarvestActive {
		t.Fatalf("first harvest = %+v, want an active 800", first)
	}
	tight := impl.FarmConfig{
		MaxPlots:         8,
		MaxHarvests:      8,
		MaxBatch:         2,
		GrowSteps:        3,
		MaxYield:         500,
		MaxTop:           2,
		HarvestRetention: 2,
		PlotRetention:    2,
	}
	if err := f.Configure(tight); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	got := f.Config()
	if got.MaxYield != 500 || got.MaxBatch != 2 || got.MaxTop != 2 || got.HarvestRetention != 2 || got.PlotRetention != 2 {
		t.Fatalf("Config after configure = %+v, want the tight bounds", got)
	}
	total, ok := f.CropTotal("wheat")
	if !ok || total.Harvests != 1 || total.Yield != 800 {
		t.Fatalf("wheat after configure = %+v/%v, want the harvest untouched", total, ok)
	}
	if _, err := f.Sow(impl.Seed{PlotID: "plot-a", Crop: "wheat", Yield: 600}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("sowing above the new maximum error = %v, want ErrInvalidArgument", err)
	}
	mustSowCrop(t, f, "plot-a", "wheat", 400)
	report, ok := f.PlotState("plot-a")
	if !ok || report.State != impl.PlotGrowing || report.Yield != 400 || report.Stage != 1 {
		t.Fatalf("plot-a after sowing = %+v/%v, want a growing 400", report, ok)
	}
}

func TestAddPlotRejectsEmptyAndDuplicateIdentities(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	if err := f.AddPlot(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty plot error = %v, want ErrInvalidArgument", err)
	}
	mustAddFarmPlot(t, f, "plot-a")
	if err := f.AddPlot("plot-a"); !errors.Is(err, impl.ErrPlotExists) {
		t.Fatalf("duplicate plot error = %v, want ErrPlotExists", err)
	}
	if got := f.PlotCount(); got != 1 {
		t.Fatalf("PlotCount = %d, want 1", got)
	}
	report, ok := f.PlotState("plot-a")
	if !ok || report.PlotID != "plot-a" || report.State != impl.PlotEmpty || report.Stage != 0 || report.Crop != "" || report.Cycle != 1 {
		t.Fatalf("PlotState(plot-a) = %+v/%v, want an empty plot in cycle 1", report, ok)
	}
	stats := f.Stats()
	if stats.Plots != 1 || stats.Empty != 1 || stats.Growing != 0 || stats.Mature != 0 || stats.HarvestRecords != 0 {
		t.Fatalf("stats = %+v, want one empty plot", stats)
	}
}

func TestSowPlacesCropOnEmptyPlot(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	if _, err := f.Sow(impl.Seed{PlotID: "plot-ghost", Crop: "wheat", Yield: 100}); !errors.Is(err, impl.ErrPlotNotFound) {
		t.Fatalf("unknown plot sowing error = %v, want ErrPlotNotFound", err)
	}
	mustAddFarmPlot(t, f, "plot-a")
	if _, err := f.Sow(impl.Seed{PlotID: "plot-a", Crop: "", Yield: 100}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty crop error = %v, want ErrInvalidArgument", err)
	}
	if _, err := f.Sow(impl.Seed{PlotID: "plot-a", Crop: "wheat", Yield: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero yield error = %v, want ErrInvalidArgument", err)
	}
	if _, err := f.Sow(impl.Seed{PlotID: "plot-a", Crop: "wheat", Yield: 1001}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("oversized yield error = %v, want ErrInvalidArgument", err)
	}
	report := mustSowCrop(t, f, "plot-a", "wheat", 300)
	if report.State != impl.PlotGrowing || report.Crop != "wheat" || report.Stage != 1 || report.Mature || report.Yield != 300 || report.Cycle != 1 || report.Sequence != 1 {
		t.Fatalf("sowing report = %+v, want a growing wheat at stage 1", report)
	}
	if _, err := f.Sow(impl.Seed{PlotID: "plot-a", Crop: "corn", Yield: 200}); !errors.Is(err, impl.ErrPlotBusy) {
		t.Fatalf("busy plot sowing error = %v, want ErrPlotBusy", err)
	}
	stats := f.Stats()
	if stats.Sowns != 1 || stats.Growing != 1 || stats.Empty != 0 || stats.Rejections != 4 {
		t.Fatalf("stats = %+v, want one sowing and four rejections", stats)
	}
}

func TestGrowAdvancesStageToMaturity(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	mustAddFarmPlot(t, f, "plot-a")
	mustSowCrop(t, f, "plot-a", "wheat", 300)
	first := mustGrowCrop(t, f, "plot-a")
	if first.Stage != 2 || first.State != impl.PlotGrowing || first.Mature {
		t.Fatalf("first growth = %+v, want stage 2 still growing", first)
	}
	second := mustGrowCrop(t, f, "plot-a")
	if second.Stage != 3 || second.State != impl.PlotMature || !second.Mature {
		t.Fatalf("second growth = %+v, want stage 3 mature", second)
	}
	if _, err := f.Grow("plot-a"); !errors.Is(err, impl.ErrAlreadyMature) {
		t.Fatalf("growth past maturity error = %v, want ErrAlreadyMature", err)
	}
	if got := f.MatureCount(); got != 1 {
		t.Fatalf("MatureCount = %d, want 1", got)
	}
	stats := f.Stats()
	if stats.Growths != 2 || stats.Rejections != 1 || stats.Mature != 1 {
		t.Fatalf("stats = %+v, want two growths and one rejection", stats)
	}
}

func TestHarvestMaturePlotRecordsYield(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	mustAddFarmPlot(t, f, "plot-a")
	mustMatureCrop(t, f, "plot-a", "wheat", 300)
	record := mustHarvestPlot(t, f, "plot-a", "farmer-a")
	if record.HarvestID != 1 || record.PlotID != "plot-a" || record.FarmerID != "farmer-a" || record.Crop != "wheat" || record.Yield != 300 || record.Cycle != 1 || record.State != impl.HarvestActive {
		t.Fatalf("harvest record = %+v, want the first active wheat harvest", record)
	}
	report, ok := f.PlotState("plot-a")
	if !ok || report.State != impl.PlotEmpty || report.Crop != "" || report.Stage != 0 || report.Yield != 0 || report.Cycle != 1 {
		t.Fatalf("plot after harvest = %+v/%v, want an empty plot", report, ok)
	}
	total, ok := f.CropTotal("wheat")
	if !ok || total.Harvests != 1 || total.Yield != 300 {
		t.Fatalf("CropTotal(wheat) = %+v/%v, want one harvest of 300", total, ok)
	}
	summary, ok := f.FarmerYield("farmer-a")
	if !ok || summary.Harvests != 1 || summary.TotalYield != 300 || summary.Plots != 1 {
		t.Fatalf("FarmerYield(farmer-a) = %+v/%v, want one harvest of 300", summary, ok)
	}
	stats := f.Stats()
	if stats.Harvests != 1 || stats.HarvestRecords != 1 || stats.Empty != 1 || stats.Mature != 0 || stats.TopYield != 300 {
		t.Fatalf("stats = %+v, want one harvest and one empty plot", stats)
	}
}

func TestHarvestRejectsEmptyImmatureAndUnknownPlots(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	mustAddFarmPlot(t, f, "plot-a")
	if _, err := f.Harvest("plot-a", "farmer-a"); !errors.Is(err, impl.ErrPlotNotSown) {
		t.Fatalf("empty plot harvest error = %v, want ErrPlotNotSown", err)
	}
	mustAddFarmPlot(t, f, "plot-b")
	mustSowCrop(t, f, "plot-b", "wheat", 300)
	if _, err := f.Harvest("plot-b", "farmer-a"); !errors.Is(err, impl.ErrNotMature) {
		t.Fatalf("immature harvest error = %v, want ErrNotMature", err)
	}
	if _, err := f.Harvest("plot-ghost", "farmer-a"); !errors.Is(err, impl.ErrPlotNotFound) {
		t.Fatalf("unknown plot harvest error = %v, want ErrPlotNotFound", err)
	}
	if _, err := f.Harvest("", "farmer-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty plot harvest error = %v, want ErrInvalidArgument", err)
	}
	if got := f.PlotCount(); got != 2 {
		t.Fatalf("PlotCount after rejected harvests = %d, want 2", got)
	}
	stats := f.Stats()
	if stats.Harvests != 0 || stats.HarvestRecords != 0 || stats.Rejections != 4 {
		t.Fatalf("stats = %+v, want no harvest and four rejections", stats)
	}
}

func TestAddPlotsRejectsDuplicateAndOverBatch(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	if _, err := f.AddPlots(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch error = %v, want ErrInvalidArgument", err)
	}
	over := []string{"plot-a", "plot-b", "plot-c", "plot-d"}
	if _, err := f.AddPlots(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("over batch limit error = %v, want ErrBatchBudget", err)
	}
	if _, err := f.AddPlots([]string{"plot-a", "plot-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate plot batch error = %v, want ErrInvalidArgument", err)
	}
	mustAddFarmPlot(t, f, "plot-a")
	if _, err := f.AddPlots([]string{"plot-b", "plot-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with an existing plot error = %v, want ErrInvalidArgument", err)
	}
	if got := f.PlotCount(); got != 1 {
		t.Fatalf("PlotCount after rejected batches = %d, want 1", got)
	}
	result, err := f.AddPlots([]string{"plot-b", "plot-c"})
	if err != nil {
		t.Fatalf("AddPlots(valid): %v", err)
	}
	if result.Accepted != 2 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want two accepted", result)
	}
	if got := f.PlotCount(); got != 3 {
		t.Fatalf("PlotCount after batch = %d, want 3", got)
	}
}

func TestPlotCapacityAndHarvestCapacity(t *testing.T) {
	cfg := farmTestConfig()
	cfg.MaxPlots = 3
	cfg.MaxHarvests = 2
	f := impl.NewFarm(cfg)
	for _, plotID := range []string{"plot-a", "plot-b", "plot-c"} {
		mustAddFarmPlot(t, f, plotID)
		mustMatureCrop(t, f, plotID, "wheat", 100)
	}
	if err := f.AddPlot("plot-d"); !errors.Is(err, impl.ErrPlotCapacity) {
		t.Fatalf("over plot capacity error = %v, want ErrPlotCapacity", err)
	}
	if _, err := f.Harvest("plot-a", "farmer-a"); err != nil {
		t.Fatalf("harvest plot-a: %v", err)
	}
	if _, err := f.Harvest("plot-b", "farmer-b"); err != nil {
		t.Fatalf("harvest plot-b: %v", err)
	}
	if _, err := f.Harvest("plot-c", "farmer-c"); !errors.Is(err, impl.ErrHarvestCapacity) {
		t.Fatalf("full harvest ledger error = %v, want ErrHarvestCapacity", err)
	}
	report, ok := f.PlotState("plot-c")
	if !ok || !report.Mature || report.State != impl.PlotMature || report.Yield != 100 {
		t.Fatalf("plot-c after rejected harvest = %+v/%v, want the mature crop retained", report, ok)
	}
	if err := f.RemovePlot("plot-a"); err != nil {
		t.Fatalf("RemovePlot(plot-a): %v", err)
	}
	mustAddFarmPlot(t, f, "plot-d")
	if got := f.PlotCount(); got != 3 {
		t.Fatalf("PlotCount after refill = %d, want 3", got)
	}
	stats := f.Stats()
	if stats.Harvests != 2 || stats.HarvestRecords != 2 || stats.Rejections != 1 || stats.Removals != 1 {
		t.Fatalf("stats = %+v, want two harvests and one removal", stats)
	}
}

func TestTopCropsEnforcesCeilingBudget(t *testing.T) {
	cfg := farmTestConfig()
	cfg.MaxTop = 2
	f := impl.NewFarm(cfg)
	cases := []struct {
		plot  string
		crop  string
		yield int64
	}{
		{"plot-a", "wheat", 300},
		{"plot-b", "wheat", 500},
		{"plot-c", "corn", 200},
		{"plot-d", "corn", 200},
	}
	for _, c := range cases {
		mustAddFarmPlot(t, f, c.plot)
		mustMatureCrop(t, f, c.plot, c.crop, c.yield)
		mustHarvestPlot(t, f, c.plot, "farmer-a")
	}
	for _, limit := range []int{0, -1} {
		if _, err := f.TopCrops(limit); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("TopCrops(%d) error = %v, want ErrInvalidArgument", limit, err)
		}
	}
	if _, err := f.TopCrops(3); !errors.Is(err, impl.ErrTopBudget) {
		t.Fatalf("TopCrops(3) error = %v, want ErrTopBudget", err)
	}
	top, err := f.TopCrops(2)
	if err != nil {
		t.Fatalf("TopCrops(2): %v", err)
	}
	if len(top) != 2 || top[0].Crop != "wheat" || top[0].Harvests != 2 || top[0].Yield != 800 || top[1].Crop != "corn" || top[1].Harvests != 2 || top[1].Yield != 400 {
		t.Fatalf("TopCrops(2) = %+v, want wheat then corn", top)
	}
	all := f.CropTotals()
	if len(all) != 2 || all[0].Crop != "wheat" || all[1].Crop != "corn" {
		t.Fatalf("CropTotals = %+v, want wheat then corn", all)
	}
}

func TestGrowthIndexTracksStagesAndCrops(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	mustAddFarmPlot(t, f, "plot-a")
	mustAddFarmPlot(t, f, "plot-b")
	mustSowCrop(t, f, "plot-a", "wheat", 300)
	mustSowCrop(t, f, "plot-b", "corn", 200)
	mustGrowCrop(t, f, "plot-a")
	mustGrowCrop(t, f, "plot-a")
	index := f.GrowthIndex()
	if len(index) != 2 || index[0].Crop != "corn" || index[0].Growing != 1 || index[0].Mature != 0 {
		t.Fatalf("growth index = %+v, want corn growing", index)
	}
	if index[1].Crop != "wheat" || index[1].Growing != 0 || index[1].Mature != 1 {
		t.Fatalf("growth index wheat entry = %+v, want wheat mature", index[1])
	}
	report, err := f.RefreshGrowthIndex()
	if err != nil {
		t.Fatalf("RefreshGrowthIndex: %v", err)
	}
	if report.Cycle != 1 || report.Crops != 2 || report.Growing != 1 || report.Mature != 1 || report.Empty != 0 || !report.Refreshed || report.Stale {
		t.Fatalf("growth report = %+v, want two crops with one growing and one mature", report)
	}
	status := f.GrowthIndexStatus()
	if status.Crops != 2 || status.Growing != 1 || status.Mature != 1 || !status.Refreshed || status.Stale {
		t.Fatalf("growth status = %+v, want the refreshed index", status)
	}
	if got := f.Stats().Refreshes; got != 1 {
		t.Fatalf("Refreshes = %d, want 1", got)
	}
	mustHarvestPlot(t, f, "plot-a", "farmer-a")
	index = f.GrowthIndex()
	if len(index) != 1 || index[0].Crop != "corn" || index[0].Growing != 1 {
		t.Fatalf("growth index after harvest = %+v, want only corn growing", index)
	}
	if got := f.EmptyCount(); got != 1 {
		t.Fatalf("EmptyCount = %d, want 1", got)
	}
}

func TestAdvanceCycleArchivesHarvests(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	mustAddFarmPlot(t, f, "plot-a")
	mustMatureCrop(t, f, "plot-a", "wheat", 300)
	mustHarvestPlot(t, f, "plot-a", "farmer-a")
	if got := f.AdvanceCycle(); got != 2 {
		t.Fatalf("AdvanceCycle = %d, want 2", got)
	}
	if got := f.Cycle(); got != 2 {
		t.Fatalf("Cycle = %d, want 2", got)
	}
	records := f.Harvests("plot-a")
	if len(records) != 1 || records[0].State != impl.HarvestArchived || records[0].Yield != 300 {
		t.Fatalf("harvests after cycle advance = %+v, want one archived harvest", records)
	}
	summary, ok := f.FarmerYield("farmer-a")
	if !ok || summary.Harvests != 1 || summary.TotalYield != 300 {
		t.Fatalf("FarmerYield after cycle advance = %+v/%v, want the archived harvest counted", summary, ok)
	}
	if got := f.Stats().Cycles; got != 1 {
		t.Fatalf("Cycles = %d, want 1", got)
	}
	mustSowCrop(t, f, "plot-a", "wheat", 200)
	mustGrowCrop(t, f, "plot-a")
	mustGrowCrop(t, f, "plot-a")
	fresh := mustHarvestPlot(t, f, "plot-a", "farmer-a")
	if fresh.Cycle != 2 || fresh.State != impl.HarvestActive || fresh.Yield != 200 {
		t.Fatalf("harvest in cycle 2 = %+v, want an active 200", fresh)
	}
	if got := len(f.Harvests("plot-a")); got != 2 {
		t.Fatalf("harvest count = %d, want the archived and the active harvest", got)
	}
}

func TestCompactReclaimsIdlePlotsAndArchivedHarvests(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	for _, plotID := range []string{"plot-a", "plot-b"} {
		mustAddFarmPlot(t, f, plotID)
		mustMatureCrop(t, f, plotID, "wheat", 300)
		mustHarvestPlot(t, f, plotID, "farmer-a")
	}
	if got := f.AdvanceCycle(); got != 2 {
		t.Fatalf("AdvanceCycle = %d, want 2", got)
	}
	first, err := f.Compact()
	if err != nil {
		t.Fatalf("Compact at cycle 2: %v", err)
	}
	if first.Plots != 0 || first.Harvests != 0 || first.PendingPlots != 2 || first.PendingHarvests != 2 || first.Cycle != 2 {
		t.Fatalf("compaction at cycle 2 = %+v, want everything retained", first)
	}
	if got := f.AdvanceCycle(); got != 3 {
		t.Fatalf("second AdvanceCycle = %d, want 3", got)
	}
	second, err := f.Compact()
	if err != nil {
		t.Fatalf("Compact at cycle 3: %v", err)
	}
	if second.Plots != 2 || second.Harvests != 2 || second.PendingPlots != 0 || second.PendingHarvests != 0 || second.Cycle != 3 {
		t.Fatalf("compaction at cycle 3 = %+v, want two plots and two harvests reclaimed", second)
	}
	if got := f.PlotCount(); got != 0 {
		t.Fatalf("PlotCount after compaction = %d, want 0", got)
	}
	if got := f.Stats().HarvestRecords; got != 0 {
		t.Fatalf("HarvestRecords after compaction = %d, want 0", got)
	}
	if _, ok := f.CropTotal("wheat"); ok {
		t.Fatal("CropTotal returned a reclaimed crop")
	}
	if _, ok := f.FarmerYield("farmer-a"); ok {
		t.Fatal("FarmerYield returned a reclaimed farmer")
	}
	last := f.Compaction()
	if last.Plots != 2 || last.Harvests != 2 || last.Cycle != 3 {
		t.Fatalf("Compaction = %+v, want the latest pass", last)
	}
	stats := f.Stats()
	if stats.Compactions != 2 || stats.ReclaimedPlots != 2 || stats.ReclaimedHarvests != 2 {
		t.Fatalf("stats after compactions = %+v, want two passes reclaiming two plots and harvests", stats)
	}
}

func TestSnapshotRestorePreservesPlotsHarvestsAndCycle(t *testing.T) {
	f := impl.NewFarm(farmTestConfig())
	mustAddFarmPlot(t, f, "plot-a")
	mustMatureCrop(t, f, "plot-a", "wheat", 300)
	mustHarvestPlot(t, f, "plot-a", "farmer-a")
	if got := f.AdvanceCycle(); got != 2 {
		t.Fatalf("AdvanceCycle = %d, want 2", got)
	}
	mustAddFarmPlot(t, f, "plot-b")
	mustSowCrop(t, f, "plot-b", "corn", 200)
	mustGrowCrop(t, f, "plot-b")
	if _, err := f.RefreshGrowthIndex(); err != nil {
		t.Fatalf("RefreshGrowthIndex: %v", err)
	}
	before := f.Stats()
	data, err := f.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewFarm(farmTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Cycle(); got != 2 {
		t.Fatalf("restored cycle = %d, want 2", got)
	}
	if got := restored.PlotCount(); got != 2 {
		t.Fatalf("restored PlotCount = %d, want 2", got)
	}
	if got := restored.EmptyCount(); got != 1 {
		t.Fatalf("restored EmptyCount = %d, want 1", got)
	}
	if got := restored.GrowingCount(); got != 1 {
		t.Fatalf("restored GrowingCount = %d, want 1", got)
	}
	empty, ok := restored.PlotState("plot-a")
	if !ok || empty.State != impl.PlotEmpty || empty.Cycle != 2 {
		t.Fatalf("restored plot-a = %+v/%v, want an empty plot", empty, ok)
	}
	growing, ok := restored.PlotState("plot-b")
	if !ok || growing.Crop != "corn" || growing.Stage != 2 || growing.State != impl.PlotGrowing || growing.Yield != 200 {
		t.Fatalf("restored plot-b = %+v/%v, want a growing corn at stage 2", growing, ok)
	}
	records := restored.Harvests("plot-a")
	if len(records) != 1 || records[0].State != impl.HarvestArchived || records[0].Yield != 300 {
		t.Fatalf("restored harvests = %+v, want one archived harvest", records)
	}
	total, ok := restored.CropTotal("wheat")
	if !ok || total.Harvests != 1 || total.Yield != 300 {
		t.Fatalf("restored CropTotal(wheat) = %+v/%v, want one harvest of 300", total, ok)
	}
	summary, ok := restored.FarmerYield("farmer-a")
	if !ok || summary.Harvests != 1 || summary.TotalYield != 300 || summary.Plots != 1 {
		t.Fatalf("restored FarmerYield = %+v/%v, want one harvest of 300", summary, ok)
	}
	index := restored.GrowthIndex()
	if len(index) != 1 || index[0].Crop != "corn" || index[0].Growing != 1 {
		t.Fatalf("restored growth index = %+v, want corn growing", index)
	}
	status := restored.GrowthIndexStatus()
	if status.Cycle != 2 || status.Crops != 1 || status.Growing != 1 || !status.Refreshed || status.Stale {
		t.Fatalf("restored growth status = %+v, want the snapshotted index", status)
	}
	mustSowCrop(t, restored, "plot-a", "wheat", 100)
	mustGrowCrop(t, restored, "plot-a")
	mustGrowCrop(t, restored, "plot-a")
	next := mustHarvestPlot(t, restored, "plot-a", "farmer-a")
	if next.HarvestID != 2 || next.Cycle != 2 || next.State != impl.HarvestActive || next.Yield != 100 {
		t.Fatalf("harvest after restore = %+v, want harvest 2 in cycle 2", next)
	}
	stats := restored.Stats()
	if stats.Harvests != before.Harvests+1 || stats.HarvestRecords != 2 {
		t.Fatalf("stats after restore = %+v, want the snapshotted counters plus one harvest", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Cycle(); got != 2 {
		t.Fatalf("Cycle after rejected restore = %d, want 2", got)
	}
	if got := restored.PlotCount(); got != 2 {
		t.Fatalf("PlotCount after rejected restore = %d, want 2", got)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentHarvestDistinctPlots(t *testing.T) {
	cfg := farmTestConfig()
	cfg.MaxPlots = 12
	cfg.MaxHarvests = 12
	cfg.MaxBatch = 8
	f := impl.NewFarm(cfg)
	const count = 12
	for i := 0; i < count; i++ {
		plotID := fmt.Sprintf("plot-%02d", i)
		mustAddFarmPlot(t, f, plotID)
		mustSowCrop(t, f, plotID, "wheat", int64(100+i))
		mustGrowCrop(t, f, plotID)
		mustGrowCrop(t, f, plotID)
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			plotID := fmt.Sprintf("plot-%02d", index)
			farmerID := fmt.Sprintf("farmer-%02d", index)
			record, err := f.Harvest(plotID, farmerID)
			if err != nil {
				failures <- fmt.Errorf("Harvest(%q): %w", plotID, err)
				return
			}
			if record.Yield != int64(100+index) || record.Cycle != 1 || record.State != impl.HarvestActive {
				failures <- fmt.Errorf("Harvest(%q) record = %+v", plotID, record)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent harvest: %v", err)
	}
	stats := f.Stats()
	if stats.Harvests != count || stats.Rejections != 0 || stats.HarvestRecords != count || stats.Empty != count || stats.Mature != 0 {
		t.Fatalf("stats = %+v, want %d harvests and every plot empty", stats, count)
	}
	if got := f.PlotCount(); got != count {
		t.Fatalf("PlotCount = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		plotID := fmt.Sprintf("plot-%02d", i)
		report, ok := f.PlotState(plotID)
		if !ok || report.State != impl.PlotEmpty || report.Stage != 0 || report.Crop != "" {
			t.Fatalf("%s = %+v/%v, want an empty plot", plotID, report, ok)
		}
	}
	total, ok := f.CropTotal("wheat")
	if !ok || total.Harvests != count || total.Yield != int64(100*count+count*(count-1)/2) {
		t.Fatalf("CropTotal(wheat) = %+v/%v, want %d harvests", total, ok, count)
	}
	top, err := f.TopCrops(3)
	if err != nil {
		t.Fatalf("TopCrops(3): %v", err)
	}
	if len(top) != 1 || top[0].Crop != "wheat" || top[0].Harvests != count {
		t.Fatalf("TopCrops(3) = %+v, want wheat alone", top)
	}
}
