package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-gear-durability-repair"
)

func testDurabilityConfig() impl.DurabilityConfig {
	return impl.DurabilityConfig{
		MaxGear:        8,
		MaxDurability:  100,
		MaxRepairUnits: 30,
		MaxMaterial:    200,
	}
}

func newTestLedger(t *testing.T, cfg impl.DurabilityConfig) *impl.DurabilityLedger {
	t.Helper()
	return impl.NewDurabilityLedger(cfg)
}

func registerGear(t *testing.T, l *impl.DurabilityLedger, id, slot string, max int64) impl.Gear {
	t.Helper()
	gear, err := l.RegisterGear(id, slot, max)
	if err != nil {
		t.Fatalf("RegisterGear(%q) failed: %v", id, err)
	}
	return gear
}

func TestNewDurabilityLedgerStartsEmpty(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	if got := l.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := l.Material(); got != 0 {
		t.Fatalf("Material() = %d, want 0", got)
	}
	gear := registerGear(t, l, "gear-1", "weapon", 80)
	if gear.ID != "gear-1" || gear.Slot != "weapon" || gear.Durability != 80 || gear.Max != 80 || gear.State != impl.GearIntact || gear.Generation == 0 {
		t.Fatalf("gear = %+v, want an intact 80-durability weapon", gear)
	}
	if stats := l.Stats(); stats.Gear != 1 || stats.Intact != 1 || stats.Material != 0 {
		t.Fatalf("stats = %+v, want one intact item", stats)
	}
}

func TestConfigureReplacesDurabilityLimits(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	cfg := impl.DurabilityConfig{MaxGear: 12, MaxDurability: 200, MaxRepairUnits: 50, MaxMaterial: 500}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	registerGear(t, l, "gear-cfg", "armor", 180)
	if got := l.Durability("gear-cfg"); got != 180 {
		t.Fatalf("Durability() = %d, want 180", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	cases := []impl.DurabilityConfig{
		{MaxGear: 0, MaxDurability: 100, MaxRepairUnits: 30, MaxMaterial: 200},
		{MaxGear: 8, MaxDurability: 0, MaxRepairUnits: 30, MaxMaterial: 200},
		{MaxGear: 8, MaxDurability: 100, MaxRepairUnits: 0, MaxMaterial: 200},
		{MaxGear: 8, MaxDurability: 100, MaxRepairUnits: 30, MaxMaterial: 0},
	}
	for i, cfg := range cases {
		if err := l.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := l.Config(); got != testDurabilityConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestRegisterGearRecordsDurability(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	gear := registerGear(t, l, "gear-a", "chest", 60)
	if gear.Durability != 60 || gear.Max != 60 || gear.State != impl.GearIntact {
		t.Fatalf("gear = %+v, want a full 60-durability chest", gear)
	}
	if got := l.MaxDurability("gear-a"); got != 60 {
		t.Fatalf("MaxDurability() = %d, want 60", got)
	}
	if got := l.State("gear-a"); got != impl.GearIntact {
		t.Fatalf("State() = %q, want intact", got)
	}
	if count := l.GearList(); len(count) != 1 || count[0] != "gear-a" {
		t.Fatalf("GearList() = %v, want [gear-a]", count)
	}
}

func TestApplyWearMovesThroughStates(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	registerGear(t, l, "gear-a", "weapon", 100)
	worn, err := l.ApplyWear("gear-a", 40)
	if err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
	}
	if worn.Durability != 60 || worn.State != impl.GearWorn {
		t.Fatalf("gear = %+v, want a worn item at 60", worn)
	}
	broken, err := l.ApplyWear("gear-a", 80)
	if err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
	}
	if broken.Durability != 0 || broken.State != impl.GearBroken || !l.Broken("gear-a") {
		t.Fatalf("gear = %+v, want a broken item at 0", broken)
	}
	if _, err := l.ApplyWear("gear-a", 1); !errors.Is(err, impl.ErrGearBroken) {
		t.Fatalf("wear on broken gear error = %v, want ErrGearBroken", err)
	}
	if stats := l.Stats(); stats.Wear != 120 || stats.Broken != 1 || stats.Worn != 0 {
		t.Fatalf("stats = %+v, want 120 total wear and one broken item", stats)
	}
}

func TestRepairRestoresAndConsumesMaterial(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	registerGear(t, l, "gear-a", "weapon", 100)
	if err := l.AddMaterial(50); err != nil {
		t.Fatalf("AddMaterial failed: %v", err)
	}
	if _, err := l.ApplyWear("gear-a", 70); err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
	}
	repaired, err := l.Repair("gear-a", 30)
	if err != nil {
		t.Fatalf("Repair failed: %v", err)
	}
	if repaired.Durability != 60 || repaired.State != impl.GearWorn {
		t.Fatalf("gear = %+v, want durability 60", repaired)
	}
	if got := l.Material(); got != 20 {
		t.Fatalf("Material() = %d, want 20", got)
	}
	if log := l.RepairLog("gear-a"); len(log) != 1 || log[0].Restored != 30 || log[0].Units != 30 {
		t.Fatalf("RepairLog() = %+v, want one 30-unit repair", log)
	}
	if stats := l.Stats(); stats.Repairs != 1 || stats.Repaired != 30 || stats.Material != 20 {
		t.Fatalf("stats = %+v, want one repair restoring 30", stats)
	}
}

func TestReplaceGearResetsDurabilityAndGeneration(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	before := registerGear(t, l, "gear-a", "weapon", 100)
	if _, err := l.ApplyWear("gear-a", 60); err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
	}
	replaced, err := l.ReplaceGear("gear-a", 120)
	if err != nil {
		t.Fatalf("ReplaceGear failed: %v", err)
	}
	if replaced.Durability != 120 || replaced.Max != 120 || replaced.State != impl.GearIntact || replaced.Generation <= before.Generation {
		t.Fatalf("gear = %+v, want a full 120-durability item with a newer generation", replaced)
	}
	if stats := l.Stats(); stats.Replaced != 1 || stats.Intact != 1 {
		t.Fatalf("stats = %+v, want one replacement and one intact item", stats)
	}
}

func TestRegisterGearRejectsDuplicateID(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	registerGear(t, l, "gear-a", "weapon", 80)
	if _, err := l.RegisterGear("gear-a", "armor", 70); !errors.Is(err, impl.ErrGearExists) {
		t.Fatalf("duplicate gear error = %v, want ErrGearExists", err)
	}
	gear, ok := l.Gear("gear-a")
	if !ok || gear.Slot != "weapon" || gear.Max != 80 {
		t.Fatalf("gear = %+v/%v, want the original gear", gear, ok)
	}
}

func TestApplyWearRejectsUnknownGear(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	if _, err := l.ApplyWear("gear-missing", 10); !errors.Is(err, impl.ErrGearNotFound) {
		t.Fatalf("unknown wear error = %v, want ErrGearNotFound", err)
	}
	if _, err := l.Repair("gear-missing", 10); !errors.Is(err, impl.ErrGearNotFound) {
		t.Fatalf("unknown repair error = %v, want ErrGearNotFound", err)
	}
	if got := l.TotalWear(); got != 0 {
		t.Fatalf("TotalWear() = %d, want 0", got)
	}
}

func TestRepairRejectsInsufficientMaterial(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	registerGear(t, l, "gear-a", "weapon", 100)
	if _, err := l.ApplyWear("gear-a", 50); err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
	}
	if err := l.AddMaterial(10); err != nil {
		t.Fatalf("AddMaterial failed: %v", err)
	}
	if _, err := l.Repair("gear-a", 20); !errors.Is(err, impl.ErrMaterialShort) {
		t.Fatalf("repair without material error = %v, want ErrMaterialShort", err)
	}
	if got := l.Durability("gear-a"); got != 50 {
		t.Fatalf("Durability() = %d, want 50", got)
	}
	if got := l.Material(); got != 10 {
		t.Fatalf("Material() = %d, want 10", got)
	}
}

func TestGearCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testDurabilityConfig()
	cfg.MaxGear = 2
	l := newTestLedger(t, cfg)
	registerGear(t, l, "gear-a", "weapon", 50)
	registerGear(t, l, "gear-b", "armor", 50)
	if _, err := l.RegisterGear("gear-c", "helm", 50); !errors.Is(err, impl.ErrGearCap) {
		t.Fatalf("gear over capacity error = %v, want ErrGearCap", err)
	}
	if err := l.RemoveGear("gear-a"); err != nil {
		t.Fatalf("RemoveGear failed: %v", err)
	}
	registerGear(t, l, "gear-c", "helm", 50)
	if got := l.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
}

func TestRepairUnitCapEnforced(t *testing.T) {
	cfg := testDurabilityConfig()
	cfg.MaxRepairUnits = 20
	l := newTestLedger(t, cfg)
	registerGear(t, l, "gear-a", "weapon", 100)
	if err := l.AddMaterial(100); err != nil {
		t.Fatalf("AddMaterial failed: %v", err)
	}
	if _, err := l.ApplyWear("gear-a", 50); err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
	}
	if _, err := l.Repair("gear-a", 21); !errors.Is(err, impl.ErrRepairCap) {
		t.Fatalf("over repair cap error = %v, want ErrRepairCap", err)
	}
	if got := l.Durability("gear-a"); got != 50 {
		t.Fatalf("Durability() = %d, want the failed repair to leave 50", got)
	}
	if got := l.Material(); got != 100 {
		t.Fatalf("Material() = %d, want 100", got)
	}
}

func TestSnapshotRestoresDurabilityAndMaterial(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	registerGear(t, l, "gear-a", "weapon", 100)
	registerGear(t, l, "gear-b", "armor", 80)
	if err := l.AddMaterial(60); err != nil {
		t.Fatalf("AddMaterial failed: %v", err)
	}
	if _, err := l.ApplyWear("gear-a", 70); err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
	}
	if _, err := l.Repair("gear-a", 20); err != nil {
		t.Fatalf("Repair failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDurabilityLedger(testDurabilityConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Durability("gear-a"); got != 50 {
		t.Fatalf("restored durability = %d, want 50", got)
	}
	if got := restored.Material(); got != 40 {
		t.Fatalf("restored material = %d, want 40", got)
	}
	if log := restored.RepairLog("gear-a"); len(log) != 1 {
		t.Fatalf("restored repair log = %+v, want one entry", log)
	}
	if _, err := restored.ApplyWear("gear-b", 80); err != nil {
		t.Fatalf("ApplyWear after restore failed: %v", err)
	}
	if got := restored.State("gear-b"); got != impl.GearBroken {
		t.Fatalf("gear-b state = %q, want broken", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestLedger(t, testDurabilityConfig())
	registerGear(t, l, "gear-a", "weapon", 80)
	if _, err := l.ApplyWear("gear-a", 20); err != nil {
		t.Fatalf("ApplyWear failed: %v", err)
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
	if err := l.Restore([]byte("{not-durability")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := l.Durability("gear-a"); got != 60 {
		t.Fatalf("Durability() = %d, want the original 60", got)
	}
}

func TestConcurrentWearDifferentGear(t *testing.T) {
	cfg := testDurabilityConfig()
	cfg.MaxGear = 16
	l := newTestLedger(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		registerGear(t, l, fmt.Sprintf("gear-c%02d", i), "weapon", 100)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.ApplyWear(fmt.Sprintf("gear-c%02d", i), 25)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("wear %d failed: %v", i, err)
		}
	}
	if got := l.Stats().Wear; got != int64(workers*25) {
		t.Fatalf("Stats().Wear = %d, want %d", got, workers*25)
	}
	for i := 0; i < workers; i++ {
		if got := l.Durability(fmt.Sprintf("gear-c%02d", i)); got != 75 {
			t.Fatalf("gear %d durability = %d, want 75", i, got)
		}
	}
}
