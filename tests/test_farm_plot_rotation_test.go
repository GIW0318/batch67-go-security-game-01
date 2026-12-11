package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-farm-plot-rotation"
)

func testFarmConfig() impl.FarmConfig {
	return impl.FarmConfig{
		MaxPlots:    8,
		MaxCrops:    8,
		GrowthTicks: 10,
		MaxWater:    20,
	}
}

func addTestPlot(t *testing.T, f *impl.FarmPlotCycle, id string) impl.Plot {
	t.Helper()
	plot, err := f.AddPlot(id)
	if err != nil {
		t.Fatalf("AddPlot(%q) failed: %v", id, err)
	}
	return plot
}

func registerTestCrop(t *testing.T, f *impl.FarmPlotCycle, id string) impl.CropSpec {
	t.Helper()
	crop, err := f.RegisterCrop(id, "wheat", 10, 5, 1)
	if err != nil {
		t.Fatalf("RegisterCrop(%q) failed: %v", id, err)
	}
	return crop
}

func TestAddPlotStartsEmpty(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	plot := addTestPlot(t, f, "plot-1")
	if plot.ID != "plot-1" || plot.Stage != impl.StageEmpty || plot.Crop != "" ||
		plot.Growth != 0 || plot.Water != 0 || plot.Rotation != 0 {
		t.Fatalf("plot = %+v, want an empty unrotated plot", plot)
	}
	stored, ok := f.Plot("plot-1")
	if !ok || stored.Stage != impl.StageEmpty {
		t.Fatalf("stored plot = %+v/%v, want the empty plot", stored, ok)
	}
	if plots := f.Plots(); len(plots) != 1 || plots[0] != "plot-1" {
		t.Fatalf("plots = %v, want only plot-1", plots)
	}
	if stats := f.Stats(); stats.Plots != 1 || stats.Growing != 0 {
		t.Fatalf("stats = %+v, want one empty plot", stats)
	}
}

func TestConfigureReplacesFarmBounds(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	cfg := impl.FarmConfig{
		MaxPlots:    12,
		MaxCrops:    12,
		GrowthTicks: 20,
		MaxWater:    40,
	}
	if err := f.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := f.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		addTestPlot(t, f, fmt.Sprintf("plot-cfg-%02d", i))
	}
	if stats := f.Stats(); stats.Plots != 12 {
		t.Fatalf("stats = %+v, want twelve plots under the new bound", stats)
	}
}

func TestAddPlotRejectsEmptyAndDuplicate(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	if _, err := f.AddPlot(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty plot error = %v, want ErrInvalidArgument", err)
	}
	addTestPlot(t, f, "plot-1")
	if _, err := f.AddPlot("plot-1"); !errors.Is(err, impl.ErrPlotExists) {
		t.Fatalf("duplicate plot error = %v, want ErrPlotExists", err)
	}
	if stats := f.Stats(); stats.Plots != 1 {
		t.Fatalf("stats = %+v, want one plot after rejected additions", stats)
	}
}

func TestRegisterCropAndPlant(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	crop := registerTestCrop(t, f, "wheat")
	if crop.ID != "wheat" || crop.Output != "wheat" || crop.GrowTicks != 10 || crop.Yield != 5 || crop.WaterPerTick != 1 {
		t.Fatalf("crop = %+v, want the ten-tick five-yield wheat", crop)
	}
	stored, ok := f.Crop("wheat")
	if !ok || stored.GrowTicks != 10 {
		t.Fatalf("stored crop = %+v/%v, want the registered crop", stored, ok)
	}
	addTestPlot(t, f, "plot-1")
	plot, err := f.Plant("plot-1", "wheat")
	if err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if plot.Stage != impl.StageGrowing || plot.Crop != "wheat" || plot.Growth != 0 {
		t.Fatalf("plot = %+v, want a freshly planted wheat plot", plot)
	}
	if stats := f.Stats(); stats.Growing != 1 || stats.Ripe != 0 {
		t.Fatalf("stats = %+v, want one growing plot", stats)
	}
}

func TestWaterAndAdvanceToRipe(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	plot, err := f.Water("plot-1", 10)
	if err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if plot.Water != 10 || plot.Stage != impl.StageGrowing {
		t.Fatalf("plot = %+v, want ten water while growing", plot)
	}
	if _, err := f.Advance(9); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if stage := f.Stage("plot-1"); stage != impl.StageGrowing {
		t.Fatalf("stage at tick 9 = %q, want growing", stage)
	}
	if _, err := f.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	stored, ok := f.Plot("plot-1")
	if !ok || stored.Stage != impl.StageRipe || stored.Growth != 10 || stored.Water != 0 {
		t.Fatalf("plot at tick 10 = %+v/%v, want ripe with no water left", stored, ok)
	}
	if stats := f.Stats(); stats.Ripe != 1 || stats.Growing != 0 {
		t.Fatalf("stats = %+v, want one ripe plot", stats)
	}
}

func TestHarvestYieldsAndRotates(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 10); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if _, err := f.Advance(10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	harvest, err := f.Harvest("plot-1")
	if err != nil {
		t.Fatalf("Harvest failed: %v", err)
	}
	if harvest.PlotID != "plot-1" || harvest.Crop != "wheat" || harvest.Yield != 5 || harvest.Rotation != 1 {
		t.Fatalf("harvest = %+v, want five wheat in the first rotation", harvest)
	}
	stored, ok := f.Plot("plot-1")
	if !ok || stored.Stage != impl.StageEmpty || stored.Crop != "" || stored.Rotation != 1 {
		t.Fatalf("plot after harvest = %+v/%v, want an empty plot with one rotation", stored, ok)
	}
	if rotation := f.Rotation("plot-1"); rotation != 1 {
		t.Fatalf("rotation = %d, want 1", rotation)
	}
	if total := f.TotalYield("wheat"); total != 5 {
		t.Fatalf("total yield = %d, want 5", total)
	}
	if log := f.HarvestLog("wheat"); len(log) != 1 || log[0].Yield != 5 {
		t.Fatalf("harvest log = %+v, want the single wheat harvest", log)
	}
	if stats := f.Stats(); stats.Harvested != 1 || stats.TotalYield != 5 {
		t.Fatalf("stats = %+v, want one harvest of five", stats)
	}
}

func TestClearWitheredPlot(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 3); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if _, err := f.Advance(10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if stage := f.Stage("plot-1"); stage != impl.StageWithered {
		t.Fatalf("stage = %q, want withered after the water ran out", stage)
	}
	plot, err := f.Clear("plot-1")
	if err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if plot.Stage != impl.StageEmpty || plot.Crop != "" || plot.Growth != 0 || plot.Water != 0 {
		t.Fatalf("plot after clear = %+v, want a clean empty plot", plot)
	}
	if stats := f.Stats(); stats.Withered != 1 || stats.Growing != 0 {
		t.Fatalf("stats = %+v, want the withered event recorded and nothing growing", stats)
	}
}

func TestPlantRejectsOccupiedAndUnknownCrop(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	registerTestCrop(t, f, "barley")
	addTestPlot(t, f, "plot-1")
	addTestPlot(t, f, "plot-2")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Plant("plot-1", "barley"); !errors.Is(err, impl.ErrPlotOccupied) {
		t.Fatalf("occupied plot error = %v, want ErrPlotOccupied", err)
	}
	if _, err := f.Plant("plot-2", "missing"); !errors.Is(err, impl.ErrCropNotFound) {
		t.Fatalf("unknown crop error = %v, want ErrCropNotFound", err)
	}
	stored, ok := f.Plot("plot-1")
	if !ok || stored.Crop != "wheat" || stored.Stage != impl.StageGrowing {
		t.Fatalf("plot = %+v/%v, want the original wheat untouched", stored, ok)
	}
	if stage := f.Stage("plot-2"); stage != impl.StageEmpty {
		t.Fatalf("plot-2 stage = %q, want empty", stage)
	}
}

func TestAdvanceWithersWithoutWater(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 4); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if _, err := f.Advance(10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	stored, ok := f.Plot("plot-1")
	if !ok || stored.Stage != impl.StageWithered || stored.Growth != 4 || stored.Water != 0 {
		t.Fatalf("plot = %+v/%v, want four growth and a withered crop", stored, ok)
	}
	if stats := f.Stats(); stats.Withered != 1 || stats.Ripe != 0 {
		t.Fatalf("stats = %+v, want one withered plot", stats)
	}
}

func TestHarvestRejectsUnripePlot(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 10); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if _, err := f.Advance(4); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if _, err := f.Harvest("plot-1"); !errors.Is(err, impl.ErrCropNotRipe) {
		t.Fatalf("harvest unripe error = %v, want ErrCropNotRipe", err)
	}
	if rotation := f.Rotation("plot-1"); rotation != 0 {
		t.Fatalf("rotation = %d, want 0 after the rejected harvest", rotation)
	}
	if total := f.TotalYield("wheat"); total != 0 {
		t.Fatalf("total yield = %d, want 0", total)
	}
}

func TestAddPlotEnforcesPlotCap(t *testing.T) {
	cfg := testFarmConfig()
	cfg.MaxPlots = 2
	f := impl.NewFarmPlotCycle(cfg)
	addTestPlot(t, f, "plot-1")
	addTestPlot(t, f, "plot-2")
	if _, err := f.AddPlot("plot-3"); !errors.Is(err, impl.ErrPlotCap) {
		t.Fatalf("plot cap error = %v, want ErrPlotCap", err)
	}
	if stats := f.Stats(); stats.Plots != 2 {
		t.Fatalf("stats = %+v, want two plots", stats)
	}
	if _, err := f.RemovePlot("plot-1"); err != nil {
		t.Fatalf("RemovePlot failed: %v", err)
	}
	addTestPlot(t, f, "plot-3")
	if stats := f.Stats(); stats.Plots != 2 {
		t.Fatalf("stats after capacity was released = %+v, want two plots", stats)
	}
}

func TestWaterEnforcesPlotCapacity(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 15); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if _, err := f.Water("plot-1", 10); !errors.Is(err, impl.ErrWaterCap) {
		t.Fatalf("over water error = %v, want ErrWaterCap", err)
	}
	if level := f.WaterLevel("plot-1"); level != 15 {
		t.Fatalf("water level = %d, want the original 15", level)
	}
}

func TestSnapshotRestoresGrowthAndRotation(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 10); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if _, err := f.Advance(10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if _, err := f.Harvest("plot-1"); err != nil {
		t.Fatalf("first harvest failed: %v", err)
	}
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("second Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 5); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	if _, err := f.Advance(5); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	data, err := f.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewFarmPlotCycle(testFarmConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.Plot("plot-1")
	if !ok || stored.Stage != impl.StageGrowing || stored.Crop != "wheat" ||
		stored.Growth != 5 || stored.Rotation != 1 {
		t.Fatalf("restored plot = %+v/%v, want five growth on the second rotation", stored, ok)
	}
	if _, err := restored.Advance(5); err != nil {
		t.Fatalf("Advance after restore failed: %v", err)
	}
	harvest, err := restored.Harvest("plot-1")
	if err != nil {
		t.Fatalf("Harvest after restore failed: %v", err)
	}
	if harvest.Rotation != 2 || harvest.Yield != 5 {
		t.Fatalf("harvest = %+v, want the second rotation of five", harvest)
	}
	if total := restored.TotalYield("wheat"); total != 10 {
		t.Fatalf("total yield after restore = %d, want 10", total)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	f := impl.NewFarmPlotCycle(testFarmConfig())
	registerTestCrop(t, f, "wheat")
	addTestPlot(t, f, "plot-1")
	if _, err := f.Plant("plot-1", "wheat"); err != nil {
		t.Fatalf("Plant failed: %v", err)
	}
	if _, err := f.Water("plot-1", 4); err != nil {
		t.Fatalf("Water failed: %v", err)
	}
	data, err := f.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := f.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := f.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := f.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	stored, ok := f.Plot("plot-1")
	if !ok || stored.Crop != "wheat" || stored.Growth != 0 || stored.Water != 4 {
		t.Fatalf("plot after rejected restore = %+v/%v, want the untouched wheat plot", stored, ok)
	}
	if stats := f.Stats(); stats.Growing != 1 {
		t.Fatalf("stats after rejected restore = %+v, want one growing plot", stats)
	}
}

func TestConcurrentDistinctPlotsAreIsolated(t *testing.T) {
	cfg := testFarmConfig()
	cfg.MaxPlots = 16
	f := impl.NewFarmPlotCycle(cfg)
	registerTestCrop(t, f, "wheat")
	const workers = 8
	for i := 0; i < workers; i++ {
		addTestPlot(t, f, fmt.Sprintf("plot-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			plotID := fmt.Sprintf("plot-%02d", i)
			if _, err := f.Plant(plotID, "wheat"); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = f.Water(plotID, 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("plot %d failed: %v", i, err)
		}
	}
	if _, err := f.Advance(10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	for i := 0; i < workers; i++ {
		harvest, err := f.Harvest(fmt.Sprintf("plot-%02d", i))
		if err != nil {
			t.Fatalf("harvest %d failed: %v", i, err)
		}
		if harvest.Yield != 5 {
			t.Fatalf("harvest %d yield = %d, want 5", i, harvest.Yield)
		}
	}
	if stats := f.Stats(); stats.Harvested != workers || stats.TotalYield != int64(workers*5) {
		t.Fatalf("stats = %+v, want %d harvests of five", stats, workers)
	}
}
