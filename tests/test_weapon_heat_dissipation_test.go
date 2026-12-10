package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-weapon-heat-dissipation"
)

func testHeatConfig() impl.HeatConfig {
	return impl.HeatConfig{
		MaxWeapons:  8,
		MaxShots:    8,
		MaxHeat:     100,
		SafeHeat:    40,
		ColdRate:    4,
		WarmRate:    2,
		HotRate:     1,
		SweepBudget: 2,
	}
}

func newHeatBoard(t *testing.T, cfg impl.HeatConfig) *impl.WeaponHeatBoard {
	t.Helper()
	return impl.NewWeaponHeatBoard(cfg)
}

func addHeatWeapon(t *testing.T, board *impl.WeaponHeatBoard, weaponID string, maxHeat int, sink bool) impl.WeaponView {
	t.Helper()
	view, err := board.AddWeapon(weaponID, maxHeat, sink)
	if err != nil {
		t.Fatalf("AddWeapon(%s, %d, %v): %v", weaponID, maxHeat, sink, err)
	}
	return view
}

func fireHeatWeapon(t *testing.T, board *impl.WeaponHeatBoard, weaponID, shotID string, heat int) impl.WeaponView {
	t.Helper()
	view, err := board.Fire(weaponID, shotID, heat)
	if err != nil {
		t.Fatalf("Fire(%s, %s, %d): %v", weaponID, shotID, heat, err)
	}
	return view
}

func coolHeatWeapon(t *testing.T, board *impl.WeaponHeatBoard, weaponID string, ticks int) impl.CoolReport {
	t.Helper()
	report, err := board.Cool(weaponID, ticks)
	if err != nil {
		t.Fatalf("Cool(%s, %d): %v", weaponID, ticks, err)
	}
	return report
}

func lookupHeatWeapon(t *testing.T, board *impl.WeaponHeatBoard, weaponID string) impl.WeaponView {
	t.Helper()
	view, ok, err := board.Weapon(weaponID)
	if err != nil {
		t.Fatalf("Weapon(%s): %v", weaponID, err)
	}
	if !ok {
		t.Fatalf("Weapon(%s) is not registered", weaponID)
	}
	return view
}

func TestNewHeatBoardStartsEmpty(t *testing.T) {
	cfg := testHeatConfig()
	board := newHeatBoard(t, cfg)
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
	if stats.Weapons != 0 || stats.Shots != 0 || stats.Overheated != 0 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty board", stats)
	}
	weapons, err := board.Weapons()
	if err != nil {
		t.Fatalf("Weapons(): %v", err)
	}
	if len(weapons) != 0 {
		t.Fatalf("Weapons() = %+v, want none", weapons)
	}
	if _, ok, err := board.Weapon("weapon-a"); err != nil || ok {
		t.Fatalf("Weapon(weapon-a) = %v/%v, want an unregistered weapon", ok, err)
	}
	view := addHeatWeapon(t, board, "weapon-a", 100, true)
	if view.MaxHeat != 100 || view.Heat != 0 || view.Band != impl.HeatCold || view.Overheated || view.Shots != 0 || view.Voided != 0 || !view.Sink || view.Revision != 1 {
		t.Fatalf("AddWeapon = %+v, want a cold first revision weapon with a sink", view)
	}
	cold, err := board.WeaponsInBand(impl.HeatCold)
	if err != nil {
		t.Fatalf("WeaponsInBand(cold): %v", err)
	}
	if len(cold) != 1 || cold[0] != "weapon-a" {
		t.Fatalf("WeaponsInBand(cold) = %+v, want weapon-a", cold)
	}
	hot, err := board.WeaponsInBand(impl.HeatHot)
	if err != nil {
		t.Fatalf("WeaponsInBand(hot): %v", err)
	}
	if len(hot) != 0 {
		t.Fatalf("WeaponsInBand(hot) = %+v, want none", hot)
	}
	if heat, err := board.Heat("weapon-a"); err != nil || heat != 0 {
		t.Fatalf("Heat() = %d/%v, want 0", heat, err)
	}
	if ratio, err := board.HeatRatio("weapon-a"); err != nil || ratio != 0 {
		t.Fatalf("HeatRatio() = %d/%v, want 0", ratio, err)
	}
	band, err := board.HeatBand("weapon-a")
	if err != nil {
		t.Fatalf("HeatBand(): %v", err)
	}
	if band.Band != impl.HeatCold || band.Heat != 0 || band.MaxHeat != 100 || band.Overheated {
		t.Fatalf("HeatBand() = %+v, want a cold weapon at the full ceiling", band)
	}
	if sink, err := board.Sink("weapon-a"); err != nil || !sink {
		t.Fatalf("Sink() = %v/%v, want true", sink, err)
	}
	if overheated, err := board.Overheated("weapon-a"); err != nil || overheated {
		t.Fatalf("Overheated() = %v/%v, want false", overheated, err)
	}
	stats, err = board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Weapons != 1 || stats.Shots != 0 || stats.Fired != 0 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one idle weapon", stats)
	}
}

func TestConfigureAppliesBoundsAndRejectsInvalid(t *testing.T) {
	cfg := testHeatConfig()
	board := newHeatBoard(t, cfg)
	tight := impl.HeatConfig{
		MaxWeapons:  4,
		MaxShots:    4,
		MaxHeat:     80,
		SafeHeat:    30,
		ColdRate:    3,
		WarmRate:    2,
		HotRate:     1,
		SweepBudget: 2,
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
	if revision, err := board.Revision(); err != nil || revision != 1 {
		t.Fatalf("Revision() = %d/%v, want 1 after one configuration", revision, err)
	}
	invalid := []impl.HeatConfig{
		{MaxWeapons: 0, MaxShots: 4, MaxHeat: 80, SafeHeat: 30, ColdRate: 3, WarmRate: 2, HotRate: 1, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 0, MaxHeat: 80, SafeHeat: 30, ColdRate: 3, WarmRate: 2, HotRate: 1, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 4, MaxHeat: 0, SafeHeat: 0, ColdRate: 3, WarmRate: 2, HotRate: 1, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 4, MaxHeat: 80, SafeHeat: -1, ColdRate: 3, WarmRate: 2, HotRate: 1, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 4, MaxHeat: 80, SafeHeat: 80, ColdRate: 3, WarmRate: 2, HotRate: 1, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 4, MaxHeat: 80, SafeHeat: 30, ColdRate: 0, WarmRate: 2, HotRate: 1, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 4, MaxHeat: 80, SafeHeat: 30, ColdRate: 3, WarmRate: 0, HotRate: 1, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 4, MaxHeat: 80, SafeHeat: 30, ColdRate: 3, WarmRate: 2, HotRate: 0, SweepBudget: 2},
		{MaxWeapons: 4, MaxShots: 4, MaxHeat: 80, SafeHeat: 30, ColdRate: 3, WarmRate: 2, HotRate: 1, SweepBudget: 0},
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
	wider := impl.HeatConfig{MaxWeapons: 6, MaxShots: 6, MaxHeat: 100, SafeHeat: 40, ColdRate: 4, WarmRate: 2, HotRate: 1, SweepBudget: 3}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if revision, err := board.Revision(); err != nil || revision != 2 {
		t.Fatalf("Revision() = %d/%v, want 2", revision, err)
	}
}

func TestAddWeaponRejectsInvalidWeapons(t *testing.T) {
	cfg := testHeatConfig()
	cfg.MaxWeapons = 1
	board := newHeatBoard(t, cfg)
	if _, err := board.AddWeapon("", 100, true); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddWeapon with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddWeapon("weapon-a", 0, true); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddWeapon with a zero cap = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddWeapon("weapon-a", -1, true); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddWeapon with a negative cap = %v, want ErrInvalidArgument", err)
	}
	addHeatWeapon(t, board, "weapon-a", 100, true)
	if _, err := board.AddWeapon("weapon-a", 100, true); !errors.Is(err, impl.ErrWeaponExists) {
		t.Fatalf("duplicate AddWeapon = %v, want ErrWeaponExists", err)
	}
	if _, err := board.AddWeapon("weapon-b", 100, true); !errors.Is(err, impl.ErrWeaponLimit) {
		t.Fatalf("AddWeapon beyond the bound = %v, want ErrWeaponLimit", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 5 || stats.Weapons != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one weapon and five rejections", stats)
	}
}

func TestFireAccumulatesHeatAndShots(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	addHeatWeapon(t, board, "weapon-a", 100, true)
	first := fireHeatWeapon(t, board, "weapon-a", "shot-1", 20)
	if first.Heat != 20 || first.Band != impl.HeatCold || first.Overheated || first.Shots != 1 || first.Revision != 2 {
		t.Fatalf("Fire = %+v, want 20 heat in the cold band at revision 2", first)
	}
	second := fireHeatWeapon(t, board, "weapon-a", "shot-2", 30)
	if second.Heat != 50 || second.Band != impl.HeatWarm || second.Overheated || second.Shots != 2 || second.Revision != 3 {
		t.Fatalf("second Fire = %+v, want 50 heat in the warm band at revision 3", second)
	}
	shots, err := board.Shots("weapon-a")
	if err != nil {
		t.Fatalf("Shots: %v", err)
	}
	if len(shots) != 2 || shots[0].ShotID != "shot-1" || shots[0].Heat != 20 || shots[0].Voided || shots[1].ShotID != "shot-2" || shots[1].Heat != 30 {
		t.Fatalf("Shots() = %+v, want shot-1 and shot-2 in order", shots)
	}
	stored, ok, err := board.Shot("weapon-a", "shot-1")
	if err != nil || !ok || stored.Heat != 20 || stored.Voided {
		t.Fatalf("Shot(shot-1) = %+v/%v/%v, want the live twenty heat shot", stored, ok, err)
	}
	if _, ok, err := board.Shot("weapon-a", "shot-9"); err != nil || ok {
		t.Fatalf("Shot(shot-9) = %v/%v, want no such shot", ok, err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Shots != 2 || stats.Voided != 0 || stats.Fired != 2 || stats.Overheated != 0 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two live shots", stats)
	}
}

func TestFireBeyondCeilingLocksWeapon(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	addHeatWeapon(t, board, "weapon-a", 100, true)
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 60)
	locked := fireHeatWeapon(t, board, "weapon-a", "shot-2", 50)
	if locked.Heat != 110 || locked.Band != impl.HeatHot || !locked.Overheated {
		t.Fatalf("Fire over the ceiling = %+v, want 110 heat and an overheat lock", locked)
	}
	if _, err := board.Fire("weapon-a", "shot-3", 10); !errors.Is(err, impl.ErrOverheated) {
		t.Fatalf("Fire while overheated = %v, want ErrOverheated", err)
	}
	voided, err := board.VoidShot("weapon-a", "shot-2")
	if err != nil {
		t.Fatalf("VoidShot: %v", err)
	}
	if voided.Heat != 60 || !voided.Overheated || voided.Shots != 2 || voided.Voided != 1 {
		t.Fatalf("VoidShot = %+v, want 60 heat and the lock still on", voided)
	}
	if _, err := board.Fire("weapon-a", "shot-3", 10); !errors.Is(err, impl.ErrOverheated) {
		t.Fatalf("Fire after the void = %v, want ErrOverheated", err)
	}
	report := coolHeatWeapon(t, board, "weapon-a", 10)
	if report.Before != 60 || report.After != 40 || report.Removed != 20 || report.Band != impl.HeatWarm || report.Revision != 5 {
		t.Fatalf("Cool = %+v, want 20 removed down to the safe line at revision 5", report)
	}
	reopened := fireHeatWeapon(t, board, "weapon-a", "shot-3", 10)
	if reopened.Heat != 50 || reopened.Overheated || reopened.Band != impl.HeatWarm || reopened.Revision != 6 {
		t.Fatalf("Fire after the unlock = %+v, want 50 heat and no lock at revision 6", reopened)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Fired != 3 || stats.Voids != 1 || stats.Cooling != 20 || stats.Unlocks != 1 || stats.Shots != 3 || stats.Voided != 1 || stats.Overheated != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one unlock and two rejections", stats)
	}
}

func TestCoolByBandLowersHeat(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	addHeatWeapon(t, board, "weapon-a", 100, true)
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 80)
	first := coolHeatWeapon(t, board, "weapon-a", 6)
	if first.Before != 80 || first.After != 74 || first.Removed != 6 || first.Band != impl.HeatWarm || first.Revision != 3 {
		t.Fatalf("Cool in the hot band = %+v, want 6 removed down to 74", first)
	}
	second := coolHeatWeapon(t, board, "weapon-a", 10)
	if second.Before != 74 || second.After != 54 || second.Removed != 20 || second.Band != impl.HeatWarm {
		t.Fatalf("Cool in the warm band = %+v, want 20 removed down to 54", second)
	}
	third := coolHeatWeapon(t, board, "weapon-a", 10)
	if third.Before != 54 || third.After != 34 || third.Removed != 20 {
		t.Fatalf("second Cool in the warm band = %+v, want 20 removed down to 34", third)
	}
	fourth := coolHeatWeapon(t, board, "weapon-a", 10)
	if fourth.Before != 34 || fourth.After != 4 || fourth.Removed != 30 || fourth.Band != impl.HeatCold {
		t.Fatalf("Cool across the warm and cold bands = %+v, want 30 removed down to 4", fourth)
	}
	if heat, err := board.Heat("weapon-a"); err != nil || heat != 4 {
		t.Fatalf("Heat() = %d/%v, want 4", heat, err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Cooling != 76 || stats.Revision != 6 || stats.Overheated != 0 {
		t.Fatalf("Stats() = %+v, want 76 heat removed at revision 6", stats)
	}
}

func TestHeatStaysDerivedFromShotLedger(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	addHeatWeapon(t, board, "weapon-a", 100, true)
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 20)
	fireHeatWeapon(t, board, "weapon-a", "shot-2", 30)
	voided, err := board.VoidShot("weapon-a", "shot-1")
	if err != nil {
		t.Fatalf("VoidShot: %v", err)
	}
	if voided.Heat != 30 || voided.Shots != 2 || voided.Voided != 1 || voided.Revision != 4 {
		t.Fatalf("VoidShot = %+v, want 30 heat from the remaining shot at revision 4", voided)
	}
	third := fireHeatWeapon(t, board, "weapon-a", "shot-3", 10)
	if third.Heat != 40 || third.Shots != 3 || third.Voided != 1 || third.Revision != 5 {
		t.Fatalf("Fire after the void = %+v, want 40 heat from two live shots", third)
	}
	shots, err := board.Shots("weapon-a")
	if err != nil {
		t.Fatalf("Shots: %v", err)
	}
	if len(shots) != 3 || !shots[0].Voided || shots[1].Voided || shots[2].Voided {
		t.Fatalf("Shots() = %+v, want shot-1 voided and shot-2 and shot-3 live", shots)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Fired != 3 || stats.Voids != 1 || stats.Shots != 3 || stats.Voided != 1 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want three shots and one void", stats)
	}
}

func TestFireRejectsDuplicateAndBadHeat(t *testing.T) {
	cfg := testHeatConfig()
	cfg.MaxShots = 2
	board := newHeatBoard(t, cfg)
	addHeatWeapon(t, board, "weapon-a", 100, true)
	if _, err := board.Fire("weapon-a", "", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with an empty sequence = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("weapon-a", "shot-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with zero heat = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("weapon-a", "shot-1", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fire with negative heat = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Fire("weapon-x", "shot-1", 10); !errors.Is(err, impl.ErrWeaponUnknown) {
		t.Fatalf("Fire on an unknown weapon = %v, want ErrWeaponUnknown", err)
	}
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 10)
	if _, err := board.Fire("weapon-a", "shot-1", 10); !errors.Is(err, impl.ErrShotExists) {
		t.Fatalf("duplicate shot sequence = %v, want ErrShotExists", err)
	}
	fireHeatWeapon(t, board, "weapon-a", "shot-2", 10)
	if _, err := board.Fire("weapon-a", "shot-3", 10); !errors.Is(err, impl.ErrShotLimit) {
		t.Fatalf("Fire beyond the shot bound = %v, want ErrShotLimit", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 6 || stats.Shots != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two shots and six rejections at revision 3", stats)
	}
}

func TestCoolRejectsStrippedSinkAndBadTicks(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	addHeatWeapon(t, board, "weapon-a", 100, true)
	if _, err := board.Cool("weapon-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Cool with no ticks = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Cool("weapon-a", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Cool with negative ticks = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Cool("weapon-x", 5); !errors.Is(err, impl.ErrWeaponUnknown) {
		t.Fatalf("Cool on an unknown weapon = %v, want ErrWeaponUnknown", err)
	}
	stripped, err := board.StripSink("weapon-a")
	if err != nil {
		t.Fatalf("StripSink: %v", err)
	}
	if stripped.Sink || stripped.Revision != 2 {
		t.Fatalf("StripSink = %+v, want the sink gone at revision 2", stripped)
	}
	if _, err := board.Cool("weapon-a", 5); !errors.Is(err, impl.ErrSinkMissing) {
		t.Fatalf("Cool without a sink = %v, want ErrSinkMissing", err)
	}
	if _, err := board.StripSink("weapon-a"); !errors.Is(err, impl.ErrSinkMissing) {
		t.Fatalf("repeated StripSink = %v, want ErrSinkMissing", err)
	}
	if sink, err := board.Sink("weapon-a"); err != nil || sink {
		t.Fatalf("Sink() = %v/%v, want false", sink, err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 5 || stats.SinkStrips != 1 || stats.Revision != 2 {
		t.Fatalf("Stats() = %+v, want five rejections and one strip", stats)
	}
}

func TestVoidRejectsUnknownAndVoidedShot(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	addHeatWeapon(t, board, "weapon-a", 100, true)
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 20)
	if _, err := board.VoidShot("weapon-x", "shot-1"); !errors.Is(err, impl.ErrWeaponUnknown) {
		t.Fatalf("VoidShot on an unknown weapon = %v, want ErrWeaponUnknown", err)
	}
	if _, err := board.VoidShot("weapon-a", "shot-9"); !errors.Is(err, impl.ErrShotUnknown) {
		t.Fatalf("VoidShot of an unknown shot = %v, want ErrShotUnknown", err)
	}
	voided, err := board.VoidShot("weapon-a", "shot-1")
	if err != nil {
		t.Fatalf("VoidShot: %v", err)
	}
	if voided.Heat != 0 || voided.Band != impl.HeatCold || voided.Voided != 1 || voided.Revision != 3 {
		t.Fatalf("VoidShot = %+v, want the only shot voided at revision 3", voided)
	}
	if _, err := board.VoidShot("weapon-a", "shot-1"); !errors.Is(err, impl.ErrShotVoided) {
		t.Fatalf("repeated VoidShot = %v, want ErrShotVoided", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 3 || stats.Shots != 1 || stats.Voided != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one voided shot and three rejections", stats)
	}
}

func TestSnapshotRoundTripKeepsHeat(t *testing.T) {
	cfg := testHeatConfig()
	board := newHeatBoard(t, cfg)
	addHeatWeapon(t, board, "weapon-a", 100, true)
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 20)
	fireHeatWeapon(t, board, "weapon-a", "shot-2", 30)
	coolHeatWeapon(t, board, "weapon-a", 5)
	voided, err := board.VoidShot("weapon-a", "shot-1")
	if err != nil {
		t.Fatalf("VoidShot: %v", err)
	}
	if voided.Heat != 20 || voided.Revision != 5 {
		t.Fatalf("VoidShot before the snapshot = %+v, want 20 heat at revision 5", voided)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewWeaponHeatBoard(impl.HeatConfig{
		MaxWeapons:  1,
		MaxShots:    1,
		MaxHeat:     10,
		SafeHeat:    5,
		ColdRate:    1,
		WarmRate:    1,
		HotRate:     1,
		SweepBudget: 1,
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
	if revision, err := fresh.Revision(); err != nil || revision != 5 {
		t.Fatalf("Revision() after Restore = %d/%v, want 5", revision, err)
	}
	view := lookupHeatWeapon(t, fresh, "weapon-a")
	if view.Heat != 20 || view.Band != impl.HeatCold || view.Overheated || view.Shots != 2 || view.Voided != 1 || !view.Sink {
		t.Fatalf("Weapon after Restore = %+v, want 20 heat from one live shot", view)
	}
	shots, err := fresh.Shots("weapon-a")
	if err != nil {
		t.Fatalf("Shots after Restore: %v", err)
	}
	if len(shots) != 2 || !shots[0].Voided || shots[1].Voided || shots[1].Heat != 30 {
		t.Fatalf("Shots after Restore = %+v, want shot-1 voided and shot-2 live", shots)
	}
	fireHeatWeapon(t, fresh, "weapon-a", "shot-3", 10)
	swept, err := fresh.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if swept.Examined != 1 || swept.Cooled != 1 || swept.Remaining != 0 || swept.BudgetLeft != 1 {
		t.Fatalf("Sweep after Restore = %+v, want the single weapon cooled once", swept)
	}
	view = lookupHeatWeapon(t, fresh, "weapon-a")
	if view.Heat != 28 || view.Revision != 7 {
		t.Fatalf("Weapon after Sweep = %+v, want 28 heat at revision 7", view)
	}
	stats, err := fresh.Stats()
	if err != nil {
		t.Fatalf("Stats() after Restore: %v", err)
	}
	if stats.Shots != 3 || stats.Voided != 1 || stats.Cooling != 12 || stats.Sweeps != 1 || stats.Revision != 7 {
		t.Fatalf("Stats() after Restore = %+v, want the saved heat plus one fire and one sweep", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	addHeatWeapon(t, board, "weapon-a", 100, true)
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 25)
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-heat-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
	}
	view := lookupHeatWeapon(t, board, "weapon-a")
	if view.Heat != 25 || view.Shots != 1 || view.Revision != 2 {
		t.Fatalf("Weapon after rejected payloads = %+v, want the live weapon untouched", view)
	}
	fireHeatWeapon(t, board, "weapon-a", "shot-2", 5)
	if heat, err := board.Heat("weapon-a"); err != nil || heat != 30 {
		t.Fatalf("Heat() after rejected payloads = %d/%v, want 30", heat, err)
	}
	if revision, err := board.Revision(); err != nil || revision != 3 {
		t.Fatalf("Revision() after rejected payloads = %d/%v, want 3", revision, err)
	}
}

func TestWeaponAndShotCapacity(t *testing.T) {
	cfg := testHeatConfig()
	cfg.MaxWeapons = 1
	cfg.MaxShots = 2
	board := newHeatBoard(t, cfg)
	addHeatWeapon(t, board, "weapon-a", 100, true)
	if _, err := board.AddWeapon("weapon-b", 100, true); !errors.Is(err, impl.ErrWeaponLimit) {
		t.Fatalf("AddWeapon beyond the bound = %v, want ErrWeaponLimit", err)
	}
	fireHeatWeapon(t, board, "weapon-a", "shot-1", 10)
	fireHeatWeapon(t, board, "weapon-a", "shot-2", 10)
	if _, err := board.Fire("weapon-a", "shot-3", 10); !errors.Is(err, impl.ErrShotLimit) {
		t.Fatalf("Fire beyond the shot bound = %v, want ErrShotLimit", err)
	}
	if _, err := board.VoidShot("weapon-a", "shot-1"); err != nil {
		t.Fatalf("VoidShot: %v", err)
	}
	third := fireHeatWeapon(t, board, "weapon-a", "shot-3", 10)
	if third.Heat != 20 || third.Shots != 3 || third.Voided != 1 || third.Revision != 5 {
		t.Fatalf("Fire after the void = %+v, want 20 heat from two live shots at revision 5", third)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Weapons != 1 || stats.Shots != 3 || stats.Voided != 1 || stats.Rejected != 2 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want three shots and two rejections", stats)
	}
}

func TestSweepRespectsBudget(t *testing.T) {
	board := newHeatBoard(t, testHeatConfig())
	ids := make([]string, 5)
	for index := 0; index < 5; index++ {
		ids[index] = fmt.Sprintf("weapon-%d", index)
		addHeatWeapon(t, board, ids[index], 100, true)
	}
	for _, id := range ids {
		fireHeatWeapon(t, board, id, "shot-1", 50)
	}
	first, err := board.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Cooled != 2 || first.Remaining != 3 || first.BudgetLeft != 0 {
		t.Fatalf("first Sweep = %+v, want two of five weapons cooled", first)
	}
	second, err := board.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 2 || second.Cooled != 2 || second.Remaining != 3 || second.BudgetLeft != 0 {
		t.Fatalf("second Sweep = %+v, want the next two weapons cooled", second)
	}
	third, err := board.Sweep()
	if err != nil {
		t.Fatalf("third Sweep: %v", err)
	}
	if third.Examined != 2 || third.Cooled != 2 || third.Remaining != 3 || third.BudgetLeft != 0 {
		t.Fatalf("third Sweep = %+v, want the sweep to wrap around", third)
	}
	expected := map[string]int{"weapon-0": 46, "weapon-1": 48, "weapon-2": 48, "weapon-3": 48, "weapon-4": 48}
	for _, id := range ids {
		view := lookupHeatWeapon(t, board, id)
		if view.Heat != expected[id] {
			t.Fatalf("Weapon(%s) = %+v, want heat %d after three sweeps", id, view, expected[id])
		}
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Cooling != 12 || stats.Sweeps != 3 || stats.Revision != 16 {
		t.Fatalf("Stats() = %+v, want 12 heat removed over three sweeps at revision 16", stats)
	}
}

func TestParallelSeparateWeapons(t *testing.T) {
	cfg := testHeatConfig()
	cfg.MaxWeapons = 16
	board := newHeatBoard(t, cfg)
	for index := 0; index < 6; index++ {
		addHeatWeapon(t, board, fmt.Sprintf("weapon-%d", index), 100, true)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			weaponID := fmt.Sprintf("weapon-%d", slot)
			if _, err := board.Fire(weaponID, "shot-1", 20); err != nil {
				failures <- fmt.Errorf("Fire(%s, shot-1): %w", weaponID, err)
				return
			}
			if _, err := board.Fire(weaponID, "shot-2", 30); err != nil {
				failures <- fmt.Errorf("Fire(%s, shot-2): %w", weaponID, err)
				return
			}
			if _, err := board.Cool(weaponID, 5); err != nil {
				failures <- fmt.Errorf("Cool(%s): %w", weaponID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel weapon: %v", err)
	}
	for index := 0; index < 6; index++ {
		weaponID := fmt.Sprintf("weapon-%d", index)
		view := lookupHeatWeapon(t, board, weaponID)
		if view.Heat != 40 || view.Band != impl.HeatWarm || view.Shots != 2 || view.Overheated || view.Revision != 4 {
			t.Fatalf("Weapon(%s) = %+v, want 40 heat from two shots at revision 4", weaponID, view)
		}
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Weapons != 6 || stats.Shots != 12 || stats.Fired != 12 || stats.Cooling != 60 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independently cooled weapons", stats)
	}
	if stats.Revision != 24 {
		t.Fatalf("Revision() = %d, want 24 after six weapons and eighteen weapon operations", stats.Revision)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
