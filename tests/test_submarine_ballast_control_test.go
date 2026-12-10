package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-submarine-ballast-control"
)

func testBallastConfig() impl.BallastConfig {
	return impl.BallastConfig{
		MaxSubs:         8,
		MaxTanks:        4,
		TankCapacity:    400,
		InitialWater:    100,
		InitialAir:      100,
		MaxDepth:        1000,
		ReconcileBudget: 4,
	}
}

func newBallastBoard(t *testing.T, cfg impl.BallastConfig) *impl.SubmarineBallastBoard {
	t.Helper()
	return impl.NewSubmarineBallastBoard(cfg)
}

func addBallastSub(t *testing.T, board *impl.SubmarineBallastBoard, subID string, tanks []string, displacement, dryMass int) impl.SubView {
	t.Helper()
	view, err := board.AddSub(subID, tanks, displacement, dryMass)
	if err != nil {
		t.Fatalf("AddSub(%s, %v, %d, %d): %v", subID, tanks, displacement, dryMass, err)
	}
	return view
}

func floodBallastTank(t *testing.T, board *impl.SubmarineBallastBoard, subID string, generation uint64, tankID string, amount int) impl.TankView {
	t.Helper()
	tank, err := board.Flood(subID, generation, tankID, amount)
	if err != nil {
		t.Fatalf("Flood(%s, %d, %s, %d): %v", subID, generation, tankID, amount, err)
	}
	return tank
}

func blowBallastTank(t *testing.T, board *impl.SubmarineBallastBoard, subID string, generation uint64, tankID string, amount int) impl.TankView {
	t.Helper()
	tank, err := board.Blow(subID, generation, tankID, amount)
	if err != nil {
		t.Fatalf("Blow(%s, %d, %s, %d): %v", subID, generation, tankID, amount, err)
	}
	return tank
}

func trimBallastSub(t *testing.T, board *impl.SubmarineBallastBoard, subID string, generation uint64) impl.TrimReport {
	t.Helper()
	report, err := board.Trim(subID, generation)
	if err != nil {
		t.Fatalf("Trim(%s, %d): %v", subID, generation, err)
	}
	return report
}

func lookupBallastSub(t *testing.T, board *impl.SubmarineBallastBoard, subID string) impl.SubView {
	t.Helper()
	view, ok, err := board.Sub(subID)
	if err != nil {
		t.Fatalf("Sub(%s): %v", subID, err)
	}
	if !ok {
		t.Fatalf("Sub(%s) is not registered", subID)
	}
	return view
}

func TestNewBallastBoardStartsEmpty(t *testing.T) {
	cfg := testBallastConfig()
	board := newBallastBoard(t, cfg)
	got, err := board.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	generation, err := board.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", generation)
	}
	revision, err := board.Revision()
	if err != nil {
		t.Fatalf("Revision(): %v", err)
	}
	if revision != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", revision)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Subs != 0 || stats.Tanks != 0 || stats.Water != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	subs, err := board.Subs()
	if err != nil {
		t.Fatalf("Subs(): %v", err)
	}
	if len(subs) != 0 {
		t.Fatalf("Subs() = %+v, want none", subs)
	}
	if _, ok, err := board.Sub("sub-a"); err != nil || ok {
		t.Fatalf("Sub(sub-a) = %v/%v, want an unregistered hull", ok, err)
	}
	view := addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	if view.Generation != 1 || view.Depth != 0 || view.Tanks != 3 || view.Water != 300 || view.Air != 300 {
		t.Fatalf("AddSub = %+v, want a first generation hull with three tanks at the initial fill", view)
	}
	if view.Displacement != 1000 || view.DryMass != 700 || view.Buoyancy != 0 || view.Revision != 1 {
		t.Fatalf("AddSub = %+v, want neutral buoyancy at revision 1", view)
	}
	if generation, err = board.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d/%v, want 2 after one hull", generation, err)
	}
	tanks, err := board.Tanks("sub-a")
	if err != nil {
		t.Fatalf("Tanks: %v", err)
	}
	if len(tanks) != 3 || tanks[0].TankID != "t1" || tanks[1].TankID != "t2" || tanks[2].TankID != "t3" {
		t.Fatalf("Tanks(sub-a) = %+v, want t1, t2 and t3", tanks)
	}
	for _, tank := range tanks {
		if tank.Capacity != 400 || tank.Water != 100 || tank.Air != 100 || tank.Sealed || tank.Generation != 1 {
			t.Fatalf("tank %+v, want an open first generation tank at the initial fill", tank)
		}
	}
	stored, ok, err := board.Tank("sub-a", "t1")
	if err != nil || !ok || stored.Water != 100 || stored.Capacity != 400 {
		t.Fatalf("Tank(t1) = %+v/%v/%v, want the initial tank", stored, ok, err)
	}
	ballast, err := board.Ballast("sub-a")
	if err != nil {
		t.Fatalf("Ballast: %v", err)
	}
	if ballast.TotalWater != 300 || ballast.TrimmableWater != 300 || ballast.SealedWater != 0 || ballast.OpenTanks != 3 || ballast.Buoyancy != 0 || ballast.Depth != 0 {
		t.Fatalf("Ballast = %+v, want three open tanks and neutral buoyancy", ballast)
	}
	if subGeneration, err := board.SubGeneration("sub-a"); err != nil || subGeneration != 1 {
		t.Fatalf("SubGeneration() = %d/%v, want 1", subGeneration, err)
	}
	if depth, err := board.Depth("sub-a"); err != nil || depth != 0 {
		t.Fatalf("Depth() = %d/%v, want 0", depth, err)
	}
	if buoyancy, err := board.Buoyancy("sub-a"); err != nil || buoyancy != 0 {
		t.Fatalf("Buoyancy() = %d/%v, want 0", buoyancy, err)
	}
	stats, err = board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Subs != 1 || stats.Tanks != 3 || stats.Water != 300 || stats.Air != 300 || stats.Sealed != 0 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one hull with three tanks", stats)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	cfg := testBallastConfig()
	board := newBallastBoard(t, cfg)
	tight := impl.BallastConfig{
		MaxSubs:         4,
		MaxTanks:        3,
		TankCapacity:    300,
		InitialWater:    80,
		InitialAir:      60,
		MaxDepth:        500,
		ReconcileBudget: 2,
	}
	if err := board.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	got, err := board.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if generation, err := board.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d/%v, want 2 after one configuration", generation, err)
	}
	if revision, err := board.Revision(); err != nil || revision != 1 {
		t.Fatalf("Revision() = %d/%v, want 1 after one configuration", revision, err)
	}
	invalid := []impl.BallastConfig{
		{MaxSubs: 0, MaxTanks: 3, TankCapacity: 300, InitialWater: 80, InitialAir: 60, MaxDepth: 500, ReconcileBudget: 2},
		{MaxSubs: 4, MaxTanks: 0, TankCapacity: 300, InitialWater: 80, InitialAir: 60, MaxDepth: 500, ReconcileBudget: 2},
		{MaxSubs: 4, MaxTanks: 3, TankCapacity: 0, InitialWater: 0, InitialAir: 0, MaxDepth: 500, ReconcileBudget: 2},
		{MaxSubs: 4, MaxTanks: 3, TankCapacity: 300, InitialWater: 301, InitialAir: 60, MaxDepth: 500, ReconcileBudget: 2},
		{MaxSubs: 4, MaxTanks: 3, TankCapacity: 300, InitialWater: 80, InitialAir: -1, MaxDepth: 500, ReconcileBudget: 2},
		{MaxSubs: 4, MaxTanks: 3, TankCapacity: 300, InitialWater: 80, InitialAir: 60, MaxDepth: 0, ReconcileBudget: 2},
		{MaxSubs: 4, MaxTanks: 3, TankCapacity: 300, InitialWater: 80, InitialAir: 60, MaxDepth: 500, ReconcileBudget: 0},
	}
	for index, bad := range invalid {
		if err := board.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", index, err)
		}
	}
	if got, err = board.Config(); err != nil || got != tight {
		t.Fatalf("Config() after rejected bounds = %+v/%v, want %+v", got, err, tight)
	}
	if revision, err := board.Revision(); err != nil || revision != 1 {
		t.Fatalf("Revision() after rejected bounds = %d/%v, want 1", revision, err)
	}
	wider := impl.BallastConfig{
		MaxSubs:         6,
		MaxTanks:        4,
		TankCapacity:    400,
		InitialWater:    100,
		InitialAir:      100,
		MaxDepth:        800,
		ReconcileBudget: 3,
	}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if generation, err := board.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() = %d/%v, want 3", generation, err)
	}
	if revision, err := board.Revision(); err != nil || revision != 2 {
		t.Fatalf("Revision() = %d/%v, want 2", revision, err)
	}
}

func TestAddSubAndRefitShapeTheHull(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	bad := []struct {
		subID        string
		tanks        []string
		displacement int
		dryMass      int
	}{
		{"", []string{"t1"}, 1000, 700},
		{"sub-x", nil, 1000, 700},
		{"sub-x", []string{"t1", ""}, 1000, 700},
		{"sub-x", []string{"t1", "t1"}, 1000, 700},
		{"sub-x", []string{"t1", "t2", "t3", "t4", "t5"}, 1000, 700},
		{"sub-x", []string{"t1"}, 0, 0},
		{"sub-x", []string{"t1"}, 1000, 1000},
		{"sub-x", []string{"t1"}, 1000, -1},
	}
	for index, candidate := range bad {
		if _, err := board.AddSub(candidate.subID, candidate.tanks, candidate.displacement, candidate.dryMass); err == nil {
			t.Fatalf("AddSub(invalid %d) succeeded, want a rejection", index)
		}
	}
	first := addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	if first.Generation != 1 || first.Tanks != 3 || first.Revision != 1 {
		t.Fatalf("AddSub = %+v, want the first generation at revision 1", first)
	}
	if _, err := board.AddSub("sub-a", []string{"t9"}, 1000, 700); !errors.Is(err, impl.ErrSubExists) {
		t.Fatalf("duplicate AddSub = %v, want ErrSubExists", err)
	}
	refitted, err := board.Refit("sub-a", []string{"t4", "t5"})
	if err != nil {
		t.Fatalf("Refit: %v", err)
	}
	if refitted.Generation != 2 || refitted.Tanks != 2 || refitted.Water != 200 || refitted.Air != 200 || refitted.Depth != 0 || refitted.Revision != 2 {
		t.Fatalf("Refit = %+v, want a second generation hull with two fresh tanks at revision 2", refitted)
	}
	if _, ok, err := board.Tank("sub-a", "t1"); err != nil || ok {
		t.Fatalf("Tank(t1) after Refit = %v/%v, want the old tank gone", ok, err)
	}
	tanks, err := board.Tanks("sub-a")
	if err != nil {
		t.Fatalf("Tanks after Refit: %v", err)
	}
	if len(tanks) != 2 || tanks[0].TankID != "t4" || tanks[0].Generation != 2 || tanks[1].TankID != "t5" {
		t.Fatalf("Tanks after Refit = %+v, want t4 and t5 at generation 2", tanks)
	}
	if _, err := board.Refit("sub-x", []string{"t1"}); !errors.Is(err, impl.ErrSubUnknown) {
		t.Fatalf("Refit of an unknown hull = %v, want ErrSubUnknown", err)
	}
	if _, err := board.Refit("sub-a", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Refit with no tanks = %v, want ErrInvalidArgument", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 11 || stats.Subs != 1 || stats.Tanks != 2 || stats.Refits != 1 || stats.Revision != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one refitted hull and eleven rejections", stats)
	}
}

func TestFloodAndBlowChangeBuoyancy(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	flooded := floodBallastTank(t, board, "sub-a", 1, "t1", 100)
	if flooded.Water != 200 || flooded.Air != 100 || flooded.Sealed {
		t.Fatalf("Flood = %+v, want t1 at 200 water", flooded)
	}
	ballast, err := board.Ballast("sub-a")
	if err != nil {
		t.Fatalf("Ballast: %v", err)
	}
	if ballast.TotalWater != 400 || ballast.Buoyancy != -100 || ballast.TrimmableWater != 400 {
		t.Fatalf("Ballast after Flood = %+v, want 400 water and negative buoyancy", ballast)
	}
	blown := blowBallastTank(t, board, "sub-a", 1, "t2", 80)
	if blown.Water != 20 || blown.Air != 20 {
		t.Fatalf("Blow = %+v, want t2 at 20 water and 20 air", blown)
	}
	ballast, err = board.Ballast("sub-a")
	if err != nil {
		t.Fatalf("Ballast: %v", err)
	}
	if ballast.TotalWater != 320 || ballast.Buoyancy != -20 {
		t.Fatalf("Ballast after Blow = %+v, want 320 water and buoyancy -20", ballast)
	}
	view := lookupBallastSub(t, board, "sub-a")
	if view.Water != 320 || view.Air != 220 || view.Depth != 0 || view.Revision != 3 {
		t.Fatalf("Sub = %+v, want 320 water, 220 air and revision 3", view)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Flooded != 200 || stats.Blown != 80 || stats.Water != 320 || stats.Air != 220 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want 200 flooded and 80 blown at revision 3", stats)
	}
}

func TestTrimBalancesNetBuoyancy(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	floodBallastTank(t, board, "sub-a", 1, "t1", 100)
	first := trimBallastSub(t, board, "sub-a", 1)
	if first.WaterBefore != 400 || first.WaterAfter != 300 || first.Flooded != 0 || first.Blown != 100 {
		t.Fatalf("first Trim = %+v, want 100 blown from 400 down to 300", first)
	}
	if first.Buoyancy != 0 || first.Depth != 0 || first.Generation != 2 || first.Revision != 3 {
		t.Fatalf("first Trim = %+v, want neutral buoyancy at revision 3", first)
	}
	tanks, err := board.Tanks("sub-a")
	if err != nil {
		t.Fatalf("Tanks: %v", err)
	}
	if tanks[2].TankID != "t3" || tanks[2].Water != 0 {
		t.Fatalf("Tanks after the first Trim = %+v, want the highest tank blown down first", tanks)
	}
	blowBallastTank(t, board, "sub-a", 1, "t2", 100)
	second := trimBallastSub(t, board, "sub-a", 1)
	if second.WaterBefore != 200 || second.WaterAfter != 300 || second.Flooded != 100 || second.Blown != 0 {
		t.Fatalf("second Trim = %+v, want 100 flooded from 200 up to 300", second)
	}
	if second.Buoyancy != 0 || second.Revision != 5 {
		t.Fatalf("second Trim = %+v, want neutral buoyancy at revision 5", second)
	}
	tanks, err = board.Tanks("sub-a")
	if err != nil {
		t.Fatalf("Tanks: %v", err)
	}
	if tanks[0].TankID != "t1" || tanks[0].Water != 300 {
		t.Fatalf("Tanks after the second Trim = %+v, want the lowest open tank flooded first", tanks)
	}
	steady := trimBallastSub(t, board, "sub-a", 1)
	if steady.Flooded != 0 || steady.Blown != 0 || steady.WaterAfter != 300 || steady.Revision != 5 {
		t.Fatalf("steady Trim = %+v, want no change and no revision movement", steady)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Trims != 3 || stats.Water != 300 {
		t.Fatalf("Stats() = %+v, want three trims on a neutral hull", stats)
	}
}

func TestSealTankFreezesItsWater(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	sealed, err := board.SealTank("sub-a", 1, "t1")
	if err != nil {
		t.Fatalf("SealTank: %v", err)
	}
	if !sealed.Sealed || sealed.Water != 100 || sealed.Generation != 1 {
		t.Fatalf("SealTank = %+v, want a sealed tank that keeps its water", sealed)
	}
	ballast, err := board.Ballast("sub-a")
	if err != nil {
		t.Fatalf("Ballast: %v", err)
	}
	if ballast.TotalWater != 300 || ballast.TrimmableWater != 200 || ballast.SealedWater != 100 || ballast.OpenTanks != 2 || ballast.Buoyancy != 0 {
		t.Fatalf("Ballast after SealTank = %+v, want 100 sealed and 200 trimmable", ballast)
	}
	if _, err := board.Flood("sub-a", 1, "t1", 10); !errors.Is(err, impl.ErrTankSealed) {
		t.Fatalf("Flood into a sealed tank = %v, want ErrTankSealed", err)
	}
	if _, err := board.Blow("sub-a", 1, "t1", 10); !errors.Is(err, impl.ErrTankSealed) {
		t.Fatalf("Blow from a sealed tank = %v, want ErrTankSealed", err)
	}
	steady := trimBallastSub(t, board, "sub-a", 1)
	if steady.Flooded != 0 || steady.Blown != 0 || steady.WaterAfter != 300 || steady.Revision != 2 {
		t.Fatalf("Trim with sealed ballast = %+v, want no change at revision 2", steady)
	}
	blowBallastTank(t, board, "sub-a", 1, "t2", 100)
	trimmed := trimBallastSub(t, board, "sub-a", 1)
	if trimmed.Flooded != 100 || trimmed.WaterAfter != 300 || trimmed.Revision != 4 {
		t.Fatalf("Trim after Blow = %+v, want 100 flooded into the open tank at revision 4", trimmed)
	}
	ballast, err = board.Ballast("sub-a")
	if err != nil {
		t.Fatalf("Ballast: %v", err)
	}
	if ballast.SealedWater != 100 || ballast.TrimmableWater != 200 || ballast.Buoyancy != 0 {
		t.Fatalf("Ballast after the trim = %+v, want the sealed tank untouched", ballast)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Sealed != 1 || stats.Revision != 4 || stats.Generation != 3 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one sealed tank and two rejections", stats)
	}
}

func TestDiveUsesBuoyancyMargin(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	if _, err := board.Dive("sub-a", 1, 10); !errors.Is(err, impl.ErrBuoyancy) {
		t.Fatalf("Dive at neutral buoyancy = %v, want ErrBuoyancy", err)
	}
	floodBallastTank(t, board, "sub-a", 1, "t1", 100)
	first, err := board.Dive("sub-a", 1, 40)
	if err != nil {
		t.Fatalf("Dive: %v", err)
	}
	if first.Depth != 40 || first.Revision != 3 {
		t.Fatalf("Dive = %+v, want depth 40 at revision 3", first)
	}
	second, err := board.Dive("sub-a", 1, 100)
	if err != nil {
		t.Fatalf("Dive at the margin: %v", err)
	}
	if second.Depth != 140 || second.Revision != 4 {
		t.Fatalf("Dive at the margin = %+v, want depth 140 at revision 4", second)
	}
	blowBallastTank(t, board, "sub-a", 1, "t2", 100)
	blowBallastTank(t, board, "sub-a", 1, "t3", 100)
	ascended, err := board.Dive("sub-a", 1, -20)
	if err != nil {
		t.Fatalf("Dive upward: %v", err)
	}
	if ascended.Depth != 120 || ascended.Buoyancy != 100 || ascended.Revision != 7 {
		t.Fatalf("Dive upward = %+v, want depth 120 and positive buoyancy at revision 7", ascended)
	}
	if _, err := board.Dive("sub-a", 1, 1000); !errors.Is(err, impl.ErrDepthRange) {
		t.Fatalf("Dive beyond the depth bound = %v, want ErrDepthRange", err)
	}
	if _, err := board.Dive("sub-a", 1, 200); !errors.Is(err, impl.ErrBuoyancy) {
		t.Fatalf("Dive beyond the buoyancy margin = %v, want ErrBuoyancy", err)
	}
	if _, err := board.Dive("sub-a", 1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Dive with no step = %v, want ErrInvalidArgument", err)
	}
	view := lookupBallastSub(t, board, "sub-a")
	if view.Depth != 120 || view.Revision != 7 {
		t.Fatalf("Sub after rejected dives = %+v, want depth 120 at revision 7", view)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Dives != 3 || stats.Rejected != 4 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want three dives and four rejections", stats)
	}
}

func TestFloodRejectsBadTankAndInput(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	if _, err := board.Flood("sub-x", 1, "t1", 10); !errors.Is(err, impl.ErrSubUnknown) {
		t.Fatalf("Flood on an unknown hull = %v, want ErrSubUnknown", err)
	}
	if _, err := board.Flood("sub-a", 1, "t9", 10); !errors.Is(err, impl.ErrTankUnknown) {
		t.Fatalf("Flood into an unknown tank = %v, want ErrTankUnknown", err)
	}
	if _, err := board.Flood("sub-a", 1, "t1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Flood with no water = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Flood("sub-a", 1, "t1", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Flood with negative water = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Flood("sub-a", 1, "t1", 400); !errors.Is(err, impl.ErrTankCapacity) {
		t.Fatalf("Flood beyond the tank capacity = %v, want ErrTankCapacity", err)
	}
	if _, err := board.SealTank("sub-a", 1, "t2"); err != nil {
		t.Fatalf("SealTank: %v", err)
	}
	if _, err := board.Flood("sub-a", 1, "t2", 10); !errors.Is(err, impl.ErrTankSealed) {
		t.Fatalf("Flood into a sealed tank = %v, want ErrTankSealed", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 6 || stats.Water != 300 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want six rejections and untouched ballast", stats)
	}
}

func TestBlowAndAirRejectBadInput(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	if _, err := board.Blow("sub-a", 1, "t1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Blow with no air = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Blow("sub-a", 1, "t1", 200); !errors.Is(err, impl.ErrTankWater) {
		t.Fatalf("Blow beyond the tank water = %v, want ErrTankWater", err)
	}
	if _, err := board.ChargeAir("sub-a", 1, "t1", 400); !errors.Is(err, impl.ErrTankCapacity) {
		t.Fatalf("ChargeAir beyond the tank capacity = %v, want ErrTankCapacity", err)
	}
	if _, err := board.ChargeAir("sub-a", 1, "t1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ChargeAir with negative air = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SealTank("sub-a", 1, "t2"); err != nil {
		t.Fatalf("SealTank: %v", err)
	}
	if _, err := board.ChargeAir("sub-a", 1, "t2", 10); !errors.Is(err, impl.ErrTankSealed) {
		t.Fatalf("ChargeAir into a sealed tank = %v, want ErrTankSealed", err)
	}
	charged, err := board.ChargeAir("sub-a", 1, "t3", 100)
	if err != nil {
		t.Fatalf("ChargeAir: %v", err)
	}
	if charged.Air != 200 {
		t.Fatalf("ChargeAir = %+v, want 200 air", charged)
	}
	dry := testBallastConfig()
	dry.InitialAir = 50
	dryBoard := newBallastBoard(t, dry)
	addBallastSub(t, dryBoard, "sub-b", []string{"t1", "t2"}, 1000, 700)
	if _, err := dryBoard.Blow("sub-b", 1, "t1", 60); !errors.Is(err, impl.ErrTankAir) {
		t.Fatalf("Blow without enough air = %v, want ErrTankAir", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 5 || stats.Air != 400 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want five rejections and 400 air", stats)
	}
}

func TestSealAndTrimRejectImpossibleBallast(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	if _, err := board.SealTank("sub-a", 1, "t9"); !errors.Is(err, impl.ErrTankUnknown) {
		t.Fatalf("SealTank on an unknown tank = %v, want ErrTankUnknown", err)
	}
	if _, err := board.SealTank("sub-a", 1, "t1"); err != nil {
		t.Fatalf("SealTank: %v", err)
	}
	if _, err := board.SealTank("sub-a", 1, "t1"); !errors.Is(err, impl.ErrTankSealed) {
		t.Fatalf("repeated SealTank = %v, want ErrTankSealed", err)
	}
	addBallastSub(t, board, "sub-b", []string{"t1", "t2", "t3"}, 1000, 500)
	for _, tankID := range []string{"t1", "t2", "t3"} {
		if _, err := board.SealTank("sub-b", 1, tankID); err != nil {
			t.Fatalf("SealTank(sub-b, %s): %v", tankID, err)
		}
	}
	if _, err := board.Trim("sub-b", 1); !errors.Is(err, impl.ErrTrimInfeasible) {
		t.Fatalf("Trim with all tanks sealed = %v, want ErrTrimInfeasible", err)
	}
	view := lookupBallastSub(t, board, "sub-b")
	if view.Water != 300 || view.Revision != 6 {
		t.Fatalf("Sub after rejected Trim = %+v, want the sealed ballast untouched", view)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 3 || stats.Sealed != 4 || stats.Trims != 0 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want four sealed tanks and three rejections", stats)
	}
}

func TestSubAndTankCapacity(t *testing.T) {
	cfg := testBallastConfig()
	cfg.MaxSubs = 2
	cfg.MaxTanks = 2
	board := newBallastBoard(t, cfg)
	addBallastSub(t, board, "sub-a", []string{"t1"}, 1000, 700)
	addBallastSub(t, board, "sub-b", []string{"t1", "t2"}, 1000, 700)
	if _, err := board.AddSub("sub-c", []string{"t1"}, 1000, 700); !errors.Is(err, impl.ErrSubLimit) {
		t.Fatalf("AddSub beyond the hull bound = %v, want ErrSubLimit", err)
	}
	if _, err := board.AddSub("sub-d", []string{"t1", "t2", "t3"}, 1000, 700); !errors.Is(err, impl.ErrTankLimit) {
		t.Fatalf("AddSub with too many tanks = %v, want ErrTankLimit", err)
	}
	retired, err := board.Retire("sub-a")
	if err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if retired.SubID != "sub-a" || retired.Tanks != 1 {
		t.Fatalf("Retire = %+v, want the released hull", retired)
	}
	if _, ok, err := board.Sub("sub-a"); err != nil || ok {
		t.Fatalf("Sub(sub-a) after Retire = %v/%v, want the hull gone", ok, err)
	}
	addBallastSub(t, board, "sub-c", []string{"t1"}, 1000, 700)
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Subs != 2 || stats.Tanks != 3 || stats.Rejected != 2 || stats.Revision != 4 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want two hulls after one retirement", stats)
	}
}

func TestReconcileRespectsBudget(t *testing.T) {
	cfg := testBallastConfig()
	cfg.ReconcileBudget = 3
	board := newBallastBoard(t, cfg)
	for index := 0; index < 5; index++ {
		addBallastSub(t, board, fmt.Sprintf("sub-%d", index), []string{"t1"}, 1000, 700)
	}
	first, err := board.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if first.Examined != 3 || first.Adjusted != 0 || first.Remaining != 2 || first.BudgetLeft != 0 || first.Generation != 6 {
		t.Fatalf("first Reconcile = %+v, want three of five hulls", first)
	}
	second, err := board.Reconcile()
	if err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	if second.Examined != 2 || second.Adjusted != 0 || second.Remaining != 3 || second.BudgetLeft != 1 {
		t.Fatalf("second Reconcile = %+v, want the remaining two hulls", second)
	}
	third, err := board.Reconcile()
	if err != nil {
		t.Fatalf("third Reconcile: %v", err)
	}
	if third.Examined != 3 || third.Adjusted != 0 || third.Remaining != 2 || third.BudgetLeft != 0 {
		t.Fatalf("third Reconcile = %+v, want the cycle to restart at the head", third)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Subs != 5 || stats.Revision != 5 || stats.Generation != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want five untouched hulls at revision 5", stats)
	}
}

func TestSnapshotRoundTripKeepsBallast(t *testing.T) {
	cfg := testBallastConfig()
	board := newBallastBoard(t, cfg)
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	floodBallastTank(t, board, "sub-a", 1, "t1", 100)
	if _, err := board.SealTank("sub-a", 1, "t2"); err != nil {
		t.Fatalf("SealTank: %v", err)
	}
	if _, err := board.Dive("sub-a", 1, 20); err != nil {
		t.Fatalf("Dive: %v", err)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSubmarineBallastBoard(impl.BallastConfig{
		MaxSubs:         1,
		MaxTanks:        1,
		TankCapacity:    100,
		InitialWater:    0,
		InitialAir:      0,
		MaxDepth:        100,
		ReconcileBudget: 1,
	})
	if err := fresh.Restore(payload); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	got, err := fresh.Config()
	if err != nil {
		t.Fatalf("Config() after Restore: %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() after Restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if generation, err := fresh.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() after Restore = %d/%v, want 3", generation, err)
	}
	if revision, err := fresh.Revision(); err != nil || revision != 4 {
		t.Fatalf("Revision() after Restore = %d/%v, want 4", revision, err)
	}
	view := lookupBallastSub(t, fresh, "sub-a")
	if view.Generation != 1 || view.Depth != 20 || view.Tanks != 3 || view.Water != 400 || view.Air != 300 || view.Buoyancy != -100 {
		t.Fatalf("Sub after Restore = %+v, want the saved ballast and depth", view)
	}
	ballast, err := fresh.Ballast("sub-a")
	if err != nil {
		t.Fatalf("Ballast after Restore: %v", err)
	}
	if ballast.TotalWater != 400 || ballast.TrimmableWater != 300 || ballast.SealedWater != 100 || ballast.OpenTanks != 2 || ballast.Depth != 20 {
		t.Fatalf("Ballast after Restore = %+v, want one sealed tank and the saved depth", ballast)
	}
	tanks, err := fresh.Tanks("sub-a")
	if err != nil {
		t.Fatalf("Tanks after Restore: %v", err)
	}
	if len(tanks) != 3 || tanks[1].TankID != "t2" || !tanks[1].Sealed || tanks[0].Water != 200 {
		t.Fatalf("Tanks after Restore = %+v, want t2 sealed and t1 at 200 water", tanks)
	}
	floodBallastTank(t, fresh, "sub-a", 1, "t1", 50)
	trimmed := trimBallastSub(t, fresh, "sub-a", 1)
	if trimmed.WaterBefore != 450 || trimmed.WaterAfter != 300 || trimmed.Blown != 150 || trimmed.Revision != 6 {
		t.Fatalf("Trim after Restore = %+v, want 150 blown back to neutral at revision 6", trimmed)
	}
	if _, err := fresh.SealTank("sub-a", 1, "t3"); err != nil {
		t.Fatalf("SealTank after Restore: %v", err)
	}
	stats, err := fresh.Stats()
	if err != nil {
		t.Fatalf("Stats() after Restore: %v", err)
	}
	if stats.Subs != 1 || stats.Tanks != 3 || stats.Sealed != 2 || stats.Water != 300 || stats.Trims != 1 || stats.Revision != 7 || stats.Generation != 4 {
		t.Fatalf("Stats() after Restore = %+v, want the saved ballast plus one trim and one seal", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newBallastBoard(t, testBallastConfig())
	addBallastSub(t, board, "sub-a", []string{"t1", "t2", "t3"}, 1000, 700)
	floodBallastTank(t, board, "sub-a", 1, "t1", 100)
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-ballast-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
	}
	view := lookupBallastSub(t, board, "sub-a")
	if view.Depth != 0 || view.Water != 400 || view.Revision != 2 {
		t.Fatalf("Sub after rejected payloads = %+v, want the live ballast untouched", view)
	}
	blown := blowBallastTank(t, board, "sub-a", 1, "t1", 50)
	if blown.Water != 150 || blown.Air != 50 {
		t.Fatalf("Blow after rejected payloads = %+v, want the live tank to keep working", blown)
	}
	if revision, err := board.Revision(); err != nil || revision != 3 {
		t.Fatalf("Revision() after rejected payloads = %d/%v, want 3", revision, err)
	}
}

func TestParallelSubmarinesTrimSeparateHulls(t *testing.T) {
	cfg := testBallastConfig()
	cfg.MaxSubs = 16
	board := newBallastBoard(t, cfg)
	for index := 0; index < 6; index++ {
		addBallastSub(t, board, fmt.Sprintf("sub-%d", index), []string{"t1"}, 1000, 700)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			subID := fmt.Sprintf("sub-%d", slot)
			if _, err := board.Flood(subID, 1, "t1", 100); err != nil {
				failures <- fmt.Errorf("Flood(%s): %w", subID, err)
				return
			}
			if _, err := board.Dive(subID, 1, 50); err != nil {
				failures <- fmt.Errorf("Dive(%s): %w", subID, err)
				return
			}
			if _, err := board.Trim(subID, 1); err != nil {
				failures <- fmt.Errorf("Trim(%s): %w", subID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel submarine: %v", err)
	}
	for index := 0; index < 6; index++ {
		subID := fmt.Sprintf("sub-%d", index)
		view := lookupBallastSub(t, board, subID)
		if view.Depth != 50 || view.Water != 300 || view.Buoyancy != 0 || view.Tanks != 1 {
			t.Fatalf("Sub(%s) = %+v, want a neutral hull at depth 50", subID, view)
		}
		tanks, err := board.Tanks(subID)
		if err != nil {
			t.Fatalf("Tanks(%s): %v", subID, err)
		}
		if len(tanks) != 1 || tanks[0].Water != 300 {
			t.Fatalf("Tanks(%s) = %+v, want the single tank at 300 water", subID, tanks)
		}
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Subs != 6 || stats.Tanks != 6 || stats.Water != 1800 || stats.Dives != 6 || stats.Trims != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independently trimmed hulls", stats)
	}
	if stats.Revision != 24 {
		t.Fatalf("Revision() = %d, want 24 after six hulls and eighteen hull operations", stats.Revision)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
