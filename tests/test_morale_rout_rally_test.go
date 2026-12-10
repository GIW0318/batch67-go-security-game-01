package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-morale-rout-rally"
)

func testMoraleConfig() impl.MoraleConfig {
	return impl.MoraleConfig{MaxUnits: 16, MaxStandards: 4, RoutThreshold: 25, SweepBudget: 4}
}

func newMoraleBoard(t *testing.T, cfg impl.MoraleConfig) *impl.MoraleBoard {
	t.Helper()
	return impl.NewMoraleBoard(cfg)
}

func addMoraleUnit(t *testing.T, board *impl.MoraleBoard, unitID string, position, morale int) impl.UnitView {
	t.Helper()
	view, err := board.AddUnit(unitID, position, morale)
	if err != nil {
		t.Fatalf("AddUnit(%s, %d, %d): %v", unitID, position, morale, err)
	}
	return view
}

func addMoraleStandard(t *testing.T, board *impl.MoraleBoard, standardID string, position, radius, bonus int) impl.StandardView {
	t.Helper()
	view, err := board.AddStandard(standardID, position, radius, bonus)
	if err != nil {
		t.Fatalf("AddStandard(%s, %d, %d, %d): %v", standardID, position, radius, bonus, err)
	}
	return view
}

func routMoraleUnit(t *testing.T, board *impl.MoraleBoard, unitID string) impl.UnitView {
	t.Helper()
	view, err := board.Rout(unitID)
	if err != nil {
		t.Fatalf("Rout(%s): %v", unitID, err)
	}
	return view
}

func rallyMoraleUnit(t *testing.T, board *impl.MoraleBoard, unitID, standardID string) impl.UnitView {
	t.Helper()
	view, err := board.Rally(unitID, standardID)
	if err != nil {
		t.Fatalf("Rally(%s, %s): %v", unitID, standardID, err)
	}
	return view
}

func lookupMoraleUnit(t *testing.T, board *impl.MoraleBoard, unitID string) impl.UnitView {
	t.Helper()
	view, ok, err := board.Unit(unitID)
	if err != nil {
		t.Fatalf("Unit(%s): %v", unitID, err)
	}
	if !ok {
		t.Fatalf("Unit(%s) is not registered", unitID)
	}
	return view
}

func TestNewMoraleBoardStartsEmpty(t *testing.T) {
	cfg := testMoraleConfig()
	board := newMoraleBoard(t, cfg)
	got, err := board.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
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
	if stats.Units != 0 || stats.Standards != 0 || stats.Supporters != 0 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty board", stats)
	}
	units, err := board.Units()
	if err != nil {
		t.Fatalf("Units(): %v", err)
	}
	if len(units) != 0 {
		t.Fatalf("Units() = %+v, want none", units)
	}
	standards, err := board.Standards()
	if err != nil {
		t.Fatalf("Standards(): %v", err)
	}
	if len(standards) != 0 {
		t.Fatalf("Standards() = %+v, want none", standards)
	}
	if _, ok, err := board.Unit("unit-a"); err != nil || ok {
		t.Fatalf("Unit(unit-a) = %v/%v, want an unregistered unit", ok, err)
	}
	if _, ok, err := board.Standard("standard-a"); err != nil || ok {
		t.Fatalf("Standard(standard-a) = %v/%v, want an unregistered standard", ok, err)
	}
	view := addMoraleUnit(t, board, "unit-a", 0, 80)
	if view.Position != 0 || view.Base != 80 || view.Morale != 80 || view.State != impl.MoraleSteady || view.Supports != 0 || view.Revision != 1 {
		t.Fatalf("AddUnit = %+v, want a steady unit at base 80 and revision 1", view)
	}
	standard := addMoraleStandard(t, board, "standard-a", 0, 20, 20)
	if standard.Position != 0 || standard.Radius != 20 || standard.Bonus != 20 || !standard.Active || standard.Supporters != 0 || standard.Revision != 2 {
		t.Fatalf("AddStandard = %+v, want an active standard with no supporters", standard)
	}
	steady, err := board.UnitsByState(impl.MoraleSteady)
	if err != nil {
		t.Fatalf("UnitsByState(steady): %v", err)
	}
	if len(steady) != 1 || steady[0] != "unit-a" {
		t.Fatalf("UnitsByState(steady) = %+v, want unit-a", steady)
	}
	routed, err := board.UnitsByState(impl.MoraleRouted)
	if err != nil {
		t.Fatalf("UnitsByState(routed): %v", err)
	}
	if len(routed) != 0 {
		t.Fatalf("UnitsByState(routed) = %+v, want none", routed)
	}
	inRange, err := board.UnitsInRange("standard-a")
	if err != nil {
		t.Fatalf("UnitsInRange: %v", err)
	}
	if len(inRange) != 1 || inRange[0] != "unit-a" {
		t.Fatalf("UnitsInRange(standard-a) = %+v, want unit-a", inRange)
	}
	if morale, err := board.Morale("unit-a"); err != nil || morale != 80 {
		t.Fatalf("Morale() = %d/%v, want 80", morale, err)
	}
	if rallied, err := board.Rallied("unit-a"); err != nil || len(rallied) != 0 {
		t.Fatalf("Rallied() = %+v/%v, want none", rallied, err)
	}
	stats, err = board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Units != 1 || stats.Steady != 1 || stats.Routed != 0 || stats.Standards != 1 || stats.Supporters != 0 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want one unit and one standard", stats)
	}
}

func TestConfigureAppliesBoundsAndRejectsInvalid(t *testing.T) {
	cfg := testMoraleConfig()
	board := newMoraleBoard(t, cfg)
	tight := impl.MoraleConfig{MaxUnits: 8, MaxStandards: 2, RoutThreshold: 30, SweepBudget: 3}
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
	if revision, err := board.Revision(); err != nil || revision != 1 {
		t.Fatalf("Revision() = %d/%v, want 1 after one configuration", revision, err)
	}
	invalid := []impl.MoraleConfig{
		{MaxUnits: 0, MaxStandards: 2, RoutThreshold: 30, SweepBudget: 3},
		{MaxUnits: 8, MaxStandards: 0, RoutThreshold: 30, SweepBudget: 3},
		{MaxUnits: 8, MaxStandards: 2, RoutThreshold: -1, SweepBudget: 3},
		{MaxUnits: 8, MaxStandards: 2, RoutThreshold: 101, SweepBudget: 3},
		{MaxUnits: 8, MaxStandards: 2, RoutThreshold: 30, SweepBudget: 0},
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
	wider := impl.MoraleConfig{MaxUnits: 12, MaxStandards: 4, RoutThreshold: 25, SweepBudget: 4}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if revision, err := board.Revision(); err != nil || revision != 2 {
		t.Fatalf("Revision() = %d/%v, want 2", revision, err)
	}
}

func TestAddUnitAndStandardRejectInvalid(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	if _, err := board.AddUnit("", 0, 50); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddUnit with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddUnit("unit-a", -1, 50); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddUnit at a negative position = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddUnit("unit-a", 0, 101); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddUnit above the morale range = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddUnit("unit-a", 0, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddUnit below the morale range = %v, want ErrInvalidArgument", err)
	}
	addMoraleUnit(t, board, "unit-a", 0, 50)
	if _, err := board.AddUnit("unit-a", 5, 50); !errors.Is(err, impl.ErrUnitExists) {
		t.Fatalf("duplicate AddUnit = %v, want ErrUnitExists", err)
	}
	if _, err := board.AddStandard("", 0, 10, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddStandard with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddStandard("standard-a", 0, 0, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddStandard with a zero radius = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddStandard("standard-a", 0, 10, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddStandard with a zero bonus = %v, want ErrInvalidArgument", err)
	}
	addMoraleStandard(t, board, "standard-a", 0, 10, 10)
	if _, err := board.AddStandard("standard-a", 5, 10, 10); !errors.Is(err, impl.ErrStandardExists) {
		t.Fatalf("duplicate AddStandard = %v, want ErrStandardExists", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 8 || stats.Units != 1 || stats.Standards != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want one unit, one standard and eight rejections", stats)
	}
}

func TestCasualtyAndRout(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 80)
	hit, err := board.Casualty("unit-a", 30)
	if err != nil {
		t.Fatalf("Casualty: %v", err)
	}
	if hit.Base != 50 || hit.Morale != 50 || hit.State != impl.MoraleSteady || hit.Revision != 2 {
		t.Fatalf("Casualty = %+v, want base 50 and steady at revision 2", hit)
	}
	routed := routMoraleUnit(t, board, "unit-a")
	if routed.State != impl.MoraleRouted || routed.Morale != 50 || routed.Revision != 3 {
		t.Fatalf("Rout = %+v, want a routed unit at revision 3", routed)
	}
	if _, err := board.Rout("unit-a"); !errors.Is(err, impl.ErrAlreadyRouted) {
		t.Fatalf("repeated Rout = %v, want ErrAlreadyRouted", err)
	}
	second, err := board.Casualty("unit-a", 30)
	if err != nil {
		t.Fatalf("second Casualty: %v", err)
	}
	if second.Base != 20 || second.Morale != 20 || second.State != impl.MoraleRouted || second.Revision != 4 {
		t.Fatalf("second Casualty = %+v, want base 20 and routed at revision 4", second)
	}
	low := addMoraleUnit(t, board, "unit-b", 0, 20)
	if low.State != impl.MoraleRouted || low.Morale != 20 || low.Revision != 5 {
		t.Fatalf("AddUnit below the threshold = %+v, want a routed unit at revision 5", low)
	}
	if morale, err := board.Morale("unit-a"); err != nil || morale != 20 {
		t.Fatalf("Morale(unit-a) = %d/%v, want 20", morale, err)
	}
	routedIDs, err := board.UnitsByState(impl.MoraleRouted)
	if err != nil {
		t.Fatalf("UnitsByState(routed): %v", err)
	}
	if len(routedIDs) != 2 || routedIDs[0] != "unit-a" || routedIDs[1] != "unit-b" {
		t.Fatalf("UnitsByState(routed) = %+v, want unit-a and unit-b", routedIDs)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Units != 2 || stats.Steady != 0 || stats.Routed != 2 || stats.Casualties != 60 || stats.Routs != 1 || stats.Rejected != 1 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two routed units and sixty losses", stats)
	}
}

func TestRallyRaisesMoraleAndRestoresOrder(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 50)
	routMoraleUnit(t, board, "unit-a")
	addMoraleStandard(t, board, "standard-a", 10, 20, 20)
	rallied := rallyMoraleUnit(t, board, "unit-a", "standard-a")
	if rallied.State != impl.MoraleSteady || rallied.Morale != 70 || rallied.Supports != 1 || rallied.Revision != 4 {
		t.Fatalf("Rally = %+v, want a steady unit at morale 70 with one supporter", rallied)
	}
	standard, ok, err := board.Standard("standard-a")
	if err != nil || !ok || standard.Supporters != 1 {
		t.Fatalf("Standard(standard-a) = %+v/%v/%v, want one supporter", standard, ok, err)
	}
	ralliedBy, err := board.Rallied("unit-a")
	if err != nil {
		t.Fatalf("Rallied: %v", err)
	}
	if len(ralliedBy) != 1 || ralliedBy[0] != "standard-a" {
		t.Fatalf("Rallied(unit-a) = %+v, want standard-a", ralliedBy)
	}
	if _, err := board.Rally("unit-a", "standard-a"); !errors.Is(err, impl.ErrAlreadyRallied) {
		t.Fatalf("repeated Rally = %v, want ErrAlreadyRallied", err)
	}
	addMoraleStandard(t, board, "standard-b", 0, 20, 30)
	if _, err := board.Rally("unit-a", "standard-b"); !errors.Is(err, impl.ErrNotRouted) {
		t.Fatalf("Rally on a steady unit = %v, want ErrNotRouted", err)
	}
	hit, err := board.Casualty("unit-a", 50)
	if err != nil {
		t.Fatalf("Casualty: %v", err)
	}
	if hit.Morale != 50 || hit.Supports != 2 || hit.State != impl.MoraleSteady || hit.Revision != 6 {
		t.Fatalf("Casualty with two supporters = %+v, want morale 50 from two bonuses", hit)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rallies != 1 || stats.Supporters != 2 || stats.Steady != 1 || stats.Rejected != 2 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want two supporters and one rally", stats)
	}
}

func TestRemoveStandardReleasesSupport(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 50)
	routMoraleUnit(t, board, "unit-a")
	addMoraleStandard(t, board, "standard-a", 0, 10, 20)
	rallyMoraleUnit(t, board, "unit-a", "standard-a")
	report, err := board.RemoveStandard("standard-a")
	if err != nil {
		t.Fatalf("RemoveStandard: %v", err)
	}
	if report.StandardID != "standard-a" || report.Released != 1 || report.Revision != 5 {
		t.Fatalf("RemoveStandard = %+v, want one released unit at revision 5", report)
	}
	view := lookupMoraleUnit(t, board, "unit-a")
	if view.State != impl.MoraleRouted || view.Morale != 50 || view.Supports != 0 || view.Revision != 5 {
		t.Fatalf("Unit after RemoveStandard = %+v, want the unit routed again", view)
	}
	if _, ok, err := board.Standard("standard-a"); err != nil || ok {
		t.Fatalf("Standard after removal = %v/%v, want it gone", ok, err)
	}
	standards, err := board.Standards()
	if err != nil {
		t.Fatalf("Standards(): %v", err)
	}
	if len(standards) != 0 {
		t.Fatalf("Standards() = %+v, want none", standards)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Standards != 0 || stats.Supporters != 0 || stats.Releases != 1 || stats.Routed != 1 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want one release and no standards", stats)
	}
}

func TestMoveUnitBreaksOutOfRangeSupport(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 50)
	routMoraleUnit(t, board, "unit-a")
	addMoraleStandard(t, board, "standard-a", 0, 10, 20)
	rallyMoraleUnit(t, board, "unit-a", "standard-a")
	moved, err := board.MoveUnit("unit-a", 100)
	if err != nil {
		t.Fatalf("MoveUnit: %v", err)
	}
	if moved.Position != 100 || moved.State != impl.MoraleSteady || moved.Morale != 70 || moved.Supports != 1 || moved.Revision != 5 {
		t.Fatalf("MoveUnit = %+v, want the unit at 100 with the support still recorded", moved)
	}
	inRange, err := board.UnitsInRange("standard-a")
	if err != nil {
		t.Fatalf("UnitsInRange: %v", err)
	}
	if len(inRange) != 0 {
		t.Fatalf("UnitsInRange after the move = %+v, want none", inRange)
	}
	swept, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if swept.Examined != 1 || swept.Adjusted != 1 || swept.Remaining != 0 || swept.BudgetLeft != 3 {
		t.Fatalf("Sweep = %+v, want one adjusted unit", swept)
	}
	view := lookupMoraleUnit(t, board, "unit-a")
	if view.State != impl.MoraleRouted || view.Morale != 50 || view.Supports != 0 || view.Revision != 6 {
		t.Fatalf("Unit after Sweep = %+v, want the unit routed again at revision 6", view)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Sweeps != 1 || stats.Routed != 1 || stats.Supporters != 0 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want one sweep and no supporters", stats)
	}
}

func TestRallyRejectsBadTargets(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 50)
	addMoraleStandard(t, board, "standard-a", 100, 10, 20)
	if _, err := board.Rally("unit-a", "standard-a"); !errors.Is(err, impl.ErrNotRouted) {
		t.Fatalf("Rally on a steady unit = %v, want ErrNotRouted", err)
	}
	routMoraleUnit(t, board, "unit-a")
	if _, err := board.Rally("unit-a", "standard-a"); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("Rally outside the radius = %v, want ErrOutOfRange", err)
	}
	addMoraleStandard(t, board, "standard-b", 0, 10, 20)
	rallied := rallyMoraleUnit(t, board, "unit-a", "standard-b")
	if rallied.State != impl.MoraleSteady || rallied.Morale != 70 || rallied.Revision != 5 {
		t.Fatalf("Rally = %+v, want the unit steady at morale 70 and revision 5", rallied)
	}
	if _, err := board.Rally("unit-a", "standard-b"); !errors.Is(err, impl.ErrAlreadyRallied) {
		t.Fatalf("repeated Rally = %v, want ErrAlreadyRallied", err)
	}
	if _, err := board.Rally("unit-x", "standard-b"); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("Rally for an unknown unit = %v, want ErrUnitUnknown", err)
	}
	if _, err := board.Rally("unit-a", "standard-x"); !errors.Is(err, impl.ErrStandardUnknown) {
		t.Fatalf("Rally with an unknown standard = %v, want ErrStandardUnknown", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 5 || stats.Rallies != 1 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want one rally and five rejections", stats)
	}
}

func TestMoveAndRemoveRejectUnknown(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 50)
	if _, err := board.MoveUnit("unit-x", 0); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("MoveUnit on an unknown unit = %v, want ErrUnitUnknown", err)
	}
	if _, err := board.MoveUnit("unit-a", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MoveUnit to a negative position = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.RemoveUnit("unit-x"); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("RemoveUnit of an unknown unit = %v, want ErrUnitUnknown", err)
	}
	if _, err := board.RemoveStandard("standard-x"); !errors.Is(err, impl.ErrStandardUnknown) {
		t.Fatalf("RemoveStandard of an unknown standard = %v, want ErrStandardUnknown", err)
	}
	if _, err := board.UnitsInRange("standard-x"); !errors.Is(err, impl.ErrStandardUnknown) {
		t.Fatalf("UnitsInRange of an unknown standard = %v, want ErrStandardUnknown", err)
	}
	removed, err := board.RemoveUnit("unit-a")
	if err != nil {
		t.Fatalf("RemoveUnit: %v", err)
	}
	if removed.UnitID != "unit-a" || removed.Base != 50 || removed.Revision != 2 {
		t.Fatalf("RemoveUnit = %+v, want the released unit at revision 2", removed)
	}
	if _, err := board.RemoveUnit("unit-a"); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("repeated RemoveUnit = %v, want ErrUnitUnknown", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 6 || stats.Units != 0 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want six rejections and no units", stats)
	}
}

func TestCasualtyRejectsBadLosses(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 50)
	if _, err := board.Casualty("unit-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Casualty with no losses = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Casualty("unit-a", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Casualty with negative losses = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Casualty("unit-x", 5); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("Casualty on an unknown unit = %v, want ErrUnitUnknown", err)
	}
	broken, err := board.Casualty("unit-a", 50)
	if err != nil {
		t.Fatalf("Casualty: %v", err)
	}
	if broken.Base != 0 || broken.Morale != 0 || broken.State != impl.MoraleRouted || broken.Revision != 2 {
		t.Fatalf("Casualty to zero = %+v, want the unit routed at revision 2", broken)
	}
	drained, err := board.Casualty("unit-a", 100)
	if err != nil {
		t.Fatalf("Casualty on a routed unit: %v", err)
	}
	if drained.Base != 0 || drained.Morale != 0 || drained.Revision != 3 {
		t.Fatalf("Casualty on a routed unit = %+v, want the base clamped at zero", drained)
	}
	if _, err := board.Rout("unit-a"); !errors.Is(err, impl.ErrAlreadyRouted) {
		t.Fatalf("Rout on an already routed unit = %v, want ErrAlreadyRouted", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Casualties != 150 || stats.Routs != 1 || stats.Routed != 1 || stats.Rejected != 4 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want 150 losses and one rout", stats)
	}
}

func TestUnitAndStandardCapacity(t *testing.T) {
	cfg := testMoraleConfig()
	cfg.MaxUnits = 2
	cfg.MaxStandards = 1
	board := newMoraleBoard(t, cfg)
	addMoraleUnit(t, board, "unit-a", 0, 60)
	addMoraleUnit(t, board, "unit-b", 10, 60)
	if _, err := board.AddUnit("unit-c", 20, 60); !errors.Is(err, impl.ErrUnitLimit) {
		t.Fatalf("AddUnit beyond the bound = %v, want ErrUnitLimit", err)
	}
	addMoraleStandard(t, board, "standard-a", 0, 10, 20)
	if _, err := board.AddStandard("standard-b", 0, 10, 20); !errors.Is(err, impl.ErrStandardLimit) {
		t.Fatalf("AddStandard beyond the bound = %v, want ErrStandardLimit", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Units != 2 || stats.Standards != 1 || stats.Rejected != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two units and one standard", stats)
	}
}

func TestSweepRespectsBudget(t *testing.T) {
	cfg := testMoraleConfig()
	cfg.SweepBudget = 2
	board := newMoraleBoard(t, cfg)
	for index := 0; index < 5; index++ {
		addMoraleUnit(t, board, fmt.Sprintf("unit-%d", index), index*10, 60)
	}
	first, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Adjusted != 0 || first.Remaining != 3 || first.BudgetLeft != 0 {
		t.Fatalf("first Sweep = %+v, want two of five units", first)
	}
	second, err := board.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 2 || second.Adjusted != 0 || second.Remaining != 3 || second.BudgetLeft != 0 {
		t.Fatalf("second Sweep = %+v, want the next two units", second)
	}
	third, err := board.Sweep()
	if err != nil {
		t.Fatalf("third Sweep: %v", err)
	}
	if third.Examined != 2 || third.Adjusted != 0 || third.Remaining != 3 || third.BudgetLeft != 0 {
		t.Fatalf("third Sweep = %+v, want the sweep to wrap around", third)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Units != 5 || stats.Steady != 5 || stats.Sweeps != 3 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want five untouched units at revision 5", stats)
	}
}

func TestSnapshotRoundTripKeepsMorale(t *testing.T) {
	cfg := testMoraleConfig()
	board := newMoraleBoard(t, cfg)
	addMoraleUnit(t, board, "unit-a", 0, 80)
	if _, err := board.Casualty("unit-a", 30); err != nil {
		t.Fatalf("Casualty: %v", err)
	}
	routMoraleUnit(t, board, "unit-a")
	addMoraleStandard(t, board, "standard-a", 0, 20, 20)
	rallyMoraleUnit(t, board, "unit-a", "standard-a")
	addMoraleUnit(t, board, "unit-b", 50, 70)
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMoraleBoard(impl.MoraleConfig{MaxUnits: 1, MaxStandards: 1, RoutThreshold: 50, SweepBudget: 1})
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
	if revision, err := fresh.Revision(); err != nil || revision != 6 {
		t.Fatalf("Revision() after Restore = %d/%v, want 6", revision, err)
	}
	unitA := lookupMoraleUnit(t, fresh, "unit-a")
	if unitA.Base != 50 || unitA.Morale != 70 || unitA.State != impl.MoraleSteady || unitA.Supports != 1 {
		t.Fatalf("Unit(unit-a) after Restore = %+v, want base 50 with one supporter", unitA)
	}
	unitB := lookupMoraleUnit(t, fresh, "unit-b")
	if unitB.Base != 70 || unitB.Morale != 70 || unitB.Supports != 0 {
		t.Fatalf("Unit(unit-b) after Restore = %+v, want the saved steady unit", unitB)
	}
	standard, ok, err := fresh.Standard("standard-a")
	if err != nil || !ok || standard.Supporters != 1 || standard.Bonus != 20 {
		t.Fatalf("Standard after Restore = %+v/%v/%v, want one supporter", standard, ok, err)
	}
	ralliedBy, err := fresh.Rallied("unit-a")
	if err != nil {
		t.Fatalf("Rallied after Restore: %v", err)
	}
	if len(ralliedBy) != 1 || ralliedBy[0] != "standard-a" {
		t.Fatalf("Rallied(unit-a) after Restore = %+v, want standard-a", ralliedBy)
	}
	hit, err := fresh.Casualty("unit-a", 60)
	if err != nil {
		t.Fatalf("Casualty after Restore: %v", err)
	}
	if hit.Base != 0 || hit.Morale != 0 || hit.State != impl.MoraleRouted || hit.Supports != 0 || hit.Revision != 7 {
		t.Fatalf("Casualty after Restore = %+v, want the unit routed and released at revision 7", hit)
	}
	report, err := fresh.RemoveStandard("standard-a")
	if err != nil {
		t.Fatalf("RemoveStandard after Restore: %v", err)
	}
	if report.Released != 0 || report.Revision != 8 {
		t.Fatalf("RemoveStandard after Restore = %+v, want nothing left to release", report)
	}
	stats, err := fresh.Stats()
	if err != nil {
		t.Fatalf("Stats() after Restore: %v", err)
	}
	if stats.Units != 2 || stats.Standards != 0 || stats.Supporters != 0 || stats.Casualties != 90 || stats.Routs != 2 || stats.Rallies != 1 || stats.Releases != 0 || stats.Revision != 8 {
		t.Fatalf("Stats() after Restore = %+v, want two units and a cleared standard", stats)
	}
	routedIDs, err := fresh.UnitsByState(impl.MoraleRouted)
	if err != nil {
		t.Fatalf("UnitsByState(routed) after Restore: %v", err)
	}
	if len(routedIDs) != 1 || routedIDs[0] != "unit-a" {
		t.Fatalf("UnitsByState(routed) after Restore = %+v, want unit-a", routedIDs)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newMoraleBoard(t, testMoraleConfig())
	addMoraleUnit(t, board, "unit-a", 0, 30)
	routMoraleUnit(t, board, "unit-a")
	addMoraleStandard(t, board, "standard-a", 0, 20, 20)
	rallyMoraleUnit(t, board, "unit-a", "standard-a")
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-morale-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
	}
	view := lookupMoraleUnit(t, board, "unit-a")
	if view.Morale != 50 || view.Supports != 1 || view.State != impl.MoraleSteady || view.Revision != 4 {
		t.Fatalf("Unit after rejected payloads = %+v, want the live morale untouched", view)
	}
	moved, err := board.MoveUnit("unit-a", 5)
	if err != nil {
		t.Fatalf("MoveUnit after rejected payloads: %v", err)
	}
	if moved.Position != 5 || moved.Revision != 5 {
		t.Fatalf("MoveUnit after rejected payloads = %+v, want position 5 at revision 5", moved)
	}
}

func TestParallelSeparateUnits(t *testing.T) {
	cfg := testMoraleConfig()
	board := newMoraleBoard(t, cfg)
	for index := 0; index < 6; index++ {
		addMoraleUnit(t, board, fmt.Sprintf("unit-%d", index), 0, 40)
	}
	addMoraleStandard(t, board, "standard-a", 0, 100, 20)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			unitID := fmt.Sprintf("unit-%d", slot)
			if _, err := board.Rout(unitID); err != nil {
				failures <- fmt.Errorf("Rout(%s): %w", unitID, err)
				return
			}
			if _, err := board.Rally(unitID, "standard-a"); err != nil {
				failures <- fmt.Errorf("Rally(%s): %w", unitID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel unit: %v", err)
	}
	for index := 0; index < 6; index++ {
		unitID := fmt.Sprintf("unit-%d", index)
		view := lookupMoraleUnit(t, board, unitID)
		if view.State != impl.MoraleSteady || view.Morale != 60 || view.Supports != 1 {
			t.Fatalf("Unit(%s) = %+v, want a rallied unit at morale 60", unitID, view)
		}
		ralliedBy, err := board.Rallied(unitID)
		if err != nil {
			t.Fatalf("Rallied(%s): %v", unitID, err)
		}
		if len(ralliedBy) != 1 || ralliedBy[0] != "standard-a" {
			t.Fatalf("Rallied(%s) = %+v, want standard-a", unitID, ralliedBy)
		}
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Units != 6 || stats.Standards != 1 || stats.Supporters != 6 || stats.Rallies != 6 || stats.Routs != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independently rallied units", stats)
	}
	if stats.Revision != 19 {
		t.Fatalf("Revision() = %d, want 19 after one standard, six units and twelve unit operations", stats.Revision)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
