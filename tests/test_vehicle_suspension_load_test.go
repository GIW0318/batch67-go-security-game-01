package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-vehicle-suspension-load"
)

func testSuspensionConfig() impl.SuspensionConfig {
	return impl.SuspensionConfig{
		MaxVehicles:  8,
		MaxAxles:     4,
		MaxCargo:     8,
		MaxLoad:      2000,
		RecalcBudget: 4,
	}
}

func newSuspensionLedger(t *testing.T, cfg impl.SuspensionConfig) *impl.VehicleSuspensionLedger {
	t.Helper()
	return impl.NewVehicleSuspensionLedger(cfg)
}

func addSuspensionVehicle(t *testing.T, ledger *impl.VehicleSuspensionLedger, vehicleID string, offsets, rates []int) impl.VehicleRecord {
	t.Helper()
	axles := make([]impl.AxleSpec, len(offsets))
	for i := range offsets {
		axles[i] = impl.AxleSpec{Offset: offsets[i], SpringRate: rates[i]}
	}
	record, err := ledger.AddVehicle(impl.VehicleSpec{ID: vehicleID, Axles: axles})
	if err != nil {
		t.Fatalf("AddVehicle(%s, %v, %v): %v", vehicleID, offsets, rates, err)
	}
	return record
}

func loadSuspensionCargo(t *testing.T, ledger *impl.VehicleSuspensionLedger, vehicleID, cargoID string, mass, offset int) impl.LoadReceipt {
	t.Helper()
	receipt, err := ledger.Load(vehicleID, cargoID, mass, offset)
	if err != nil {
		t.Fatalf("Load(%s, %s, %d, %d): %v", vehicleID, cargoID, mass, offset, err)
	}
	return receipt
}

func unloadSuspensionCargo(t *testing.T, ledger *impl.VehicleSuspensionLedger, vehicleID, cargoID string) impl.CargoRecord {
	t.Helper()
	cargo, err := ledger.Unload(vehicleID, cargoID)
	if err != nil {
		t.Fatalf("Unload(%s, %s): %v", vehicleID, cargoID, err)
	}
	return cargo
}

func TestNewSuspensionLedgerStartsEmpty(t *testing.T) {
	cfg := testSuspensionConfig()
	ledger := newSuspensionLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	stats := ledger.Stats()
	if stats.Vehicles != 0 || stats.Axles != 0 || stats.Cargo != 0 || stats.TotalLoad != 0 || stats.Loads != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	if got := ledger.Vehicles(); len(got) != 0 {
		t.Fatalf("Vehicles() = %+v, want no vehicles", got)
	}
	if _, ok := ledger.Vehicle("vehicle-a"); ok {
		t.Fatal("Vehicle reported a vehicle that was never registered")
	}
	if got := ledger.Axles("vehicle-a"); len(got) != 0 {
		t.Fatalf("Axles(vehicle-a) = %+v, want none", got)
	}
	if _, ok := ledger.Cargo("vehicle-a", "cargo-a"); ok {
		t.Fatal("Cargo reported cargo that was never loaded")
	}
	if got := ledger.CargoList("vehicle-a"); len(got) != 0 {
		t.Fatalf("CargoList(vehicle-a) = %+v, want none", got)
	}
	if got := ledger.AxleLoad("vehicle-a"); len(got) != 0 {
		t.Fatalf("AxleLoad(vehicle-a) = %+v, want none", got)
	}
	if got := ledger.Wheels("vehicle-a"); len(got) != 0 {
		t.Fatalf("Wheels(vehicle-a) = %+v, want none", got)
	}
	if got := ledger.LoadOrder("vehicle-a"); len(got) != 0 {
		t.Fatalf("LoadOrder(vehicle-a) = %+v, want none", got)
	}
	if got := ledger.TotalLoad("vehicle-a"); got != 0 {
		t.Fatalf("TotalLoad(vehicle-a) = %d, want 0", got)
	}
	record := addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 200})
	if record.ID != "vehicle-a" || record.Axles != 2 || record.Cargo != 0 || record.TotalLoad != 0 || record.Generation != 1 {
		t.Fatalf("AddVehicle = %+v, want a fresh two axle vehicle", record)
	}
	if got := ledger.Revision(); got != 1 {
		t.Fatalf("Revision() after the first vehicle = %d, want 1", got)
	}
	axles := ledger.Axles("vehicle-a")
	if len(axles) != 2 || axles[0].Offset != -100 || axles[1].Offset != 100 || axles[0].SpringRate != 100 || axles[1].SpringRate != 200 {
		t.Fatalf("Axles(vehicle-a) = %+v, want the registered offsets and rates", axles)
	}
	if !axles[0].Attached || !axles[1].Attached || axles[0].Load != 0 || axles[0].Compression != 0 {
		t.Fatalf("Axles(vehicle-a) = %+v, want fresh attached springs", axles)
	}
	wheels := ledger.Wheels("vehicle-a")
	if len(wheels) != 2 || !wheels[0].Contact || !wheels[1].Contact || wheels[0].Compression != 0 || wheels[0].Generation != 1 {
		t.Fatalf("Wheels(vehicle-a) = %+v, want two untouched contacts", wheels)
	}
	loads := ledger.AxleLoad("vehicle-a")
	if len(loads) != 2 || loads[0].Load != 0 || loads[1].Load != 0 {
		t.Fatalf("AxleLoad(vehicle-a) = %+v, want no load", loads)
	}
	stats = ledger.Stats()
	if stats.Vehicles != 1 || stats.Axles != 2 {
		t.Fatalf("Stats() = %+v, want one two axle vehicle", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testSuspensionConfig()
	ledger := newSuspensionLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.SuspensionConfig
	}{
		{"zero vehicles", impl.SuspensionConfig{MaxVehicles: 0, MaxAxles: 2, MaxCargo: 2, MaxLoad: 100, RecalcBudget: 2}},
		{"negative axles", impl.SuspensionConfig{MaxVehicles: 2, MaxAxles: -1, MaxCargo: 2, MaxLoad: 100, RecalcBudget: 2}},
		{"zero cargo", impl.SuspensionConfig{MaxVehicles: 2, MaxAxles: 2, MaxCargo: 0, MaxLoad: 100, RecalcBudget: 2}},
		{"zero load", impl.SuspensionConfig{MaxVehicles: 2, MaxAxles: 2, MaxCargo: 2, MaxLoad: 0, RecalcBudget: 2}},
		{"negative recalc", impl.SuspensionConfig{MaxVehicles: 2, MaxAxles: 2, MaxCargo: 2, MaxLoad: 100, RecalcBudget: -3}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxLoad = 4000
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after one accepted configuration = %d, want 2", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() after configuration = %d, want 0", got)
	}
}

func TestConfigureShrinkKeepsLoads(t *testing.T) {
	cfg := testSuspensionConfig()
	ledger := newSuspensionLedger(t, cfg)
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 200})
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 400, 0)
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-b", 300, 100)
	tight := cfg
	tight.MaxVehicles = 1
	tight.MaxLoad = 500
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	record, ok := ledger.Vehicle("vehicle-a")
	if !ok || record.Cargo != 2 || record.TotalLoad != 700 {
		t.Fatalf("Vehicle after shrinking = %+v/%v, want both cargo entries and the original total", record, ok)
	}
	if got := ledger.CargoList("vehicle-a"); len(got) != 2 {
		t.Fatalf("CargoList(vehicle-a) after shrinking = %+v, want both entries", got)
	}
	loads := ledger.AxleLoad("vehicle-a")
	total := 0
	for _, axle := range loads {
		total += axle.Load
	}
	if total != 700 {
		t.Fatalf("AxleLoad(vehicle-a) sums to %d, want the preserved 700", total)
	}
	if _, err := ledger.AddVehicle(impl.VehicleSpec{ID: "vehicle-b", Axles: []impl.AxleSpec{{Offset: 0, SpringRate: 100}, {Offset: 100, SpringRate: 100}}}); !errors.Is(err, impl.ErrVehicleLimit) {
		t.Fatalf("AddVehicle beyond the shrunk vehicle bound = %v, want ErrVehicleLimit", err)
	}
	if _, err := ledger.Load("vehicle-a", "cargo-c", 100, 0); !errors.Is(err, impl.ErrLoadLimit) {
		t.Fatalf("Load beyond the shrunk load ceiling = %v, want ErrLoadLimit", err)
	}
	unloaded := unloadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a")
	if unloaded.Loaded {
		t.Fatalf("Unload = %+v, want an unloaded record", unloaded)
	}
	if got := ledger.TotalLoad("vehicle-a"); got != 300 {
		t.Fatalf("TotalLoad after the unload = %d, want 300", got)
	}
	stats := ledger.Stats()
	if stats.Vehicles != 1 || stats.Cargo != 1 || stats.TotalLoad != 300 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want the preserved vehicle with one cargo entry", stats)
	}
}

func TestLoadDistributesAndUnloads(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 200})
	first := loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 400, 0)
	if first.Mass != 400 || first.TotalLoad != 400 || first.Cargo != 1 || first.Revision != 2 {
		t.Fatalf("Load = %+v, want 400 loaded at revision 2", first)
	}
	record, ok := ledger.Vehicle("vehicle-a")
	if !ok || record.TotalLoad != 400 || record.Cargo != 1 || record.Generation != 2 {
		t.Fatalf("Vehicle after the load = %+v/%v, want the load and a new suspension generation", record, ok)
	}
	loads := ledger.AxleLoad("vehicle-a")
	if len(loads) != 2 {
		t.Fatalf("AxleLoad = %+v, want one entry per axle", loads)
	}
	total := 0
	for _, axle := range loads {
		total += axle.Load
		if axle.Compression != axle.Load/axleLoadRate(t, ledger, "vehicle-a", axle.Index) {
			t.Fatalf("axle %d compression = %d, want load over spring rate", axle.Index, axle.Compression)
		}
	}
	if total != 400 {
		t.Fatalf("axle shares sum to %d, want 400", total)
	}
	second := loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-b", 300, 100)
	if second.TotalLoad != 700 || second.Cargo != 2 {
		t.Fatalf("second Load = %+v, want the total at 700", second)
	}
	order := ledger.LoadOrder("vehicle-a")
	if len(order) != 2 || order[0] != "cargo-a" || order[1] != "cargo-b" {
		t.Fatalf("LoadOrder = %+v, want cargo-a then cargo-b", order)
	}
	list := ledger.CargoList("vehicle-a")
	if len(list) != 2 || list[0].CargoID != "cargo-a" || list[1].CargoID != "cargo-b" {
		t.Fatalf("CargoList = %+v, want both entries in identifier order", list)
	}
	unloaded := unloadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a")
	if unloaded.Loaded || unloaded.Mass != 400 {
		t.Fatalf("Unload = %+v, want the released 400", unloaded)
	}
	if got := ledger.TotalLoad("vehicle-a"); got != 300 {
		t.Fatalf("TotalLoad after the unload = %d, want 300", got)
	}
	order = ledger.LoadOrder("vehicle-a")
	if len(order) != 1 || order[0] != "cargo-b" {
		t.Fatalf("LoadOrder after the unload = %+v, want cargo-b only", order)
	}
	stats := ledger.Stats()
	if stats.Loads != 2 || stats.Unloads != 1 || stats.Cargo != 1 || stats.TotalLoad != 300 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two loads and one unload", stats)
	}
}

func axleLoadRate(t *testing.T, ledger *impl.VehicleSuspensionLedger, vehicleID string, index int) int {
	t.Helper()
	for _, axle := range ledger.Axles(vehicleID) {
		if axle.Index == index {
			return axle.SpringRate
		}
	}
	t.Fatalf("axle %d of %s is not registered", index, vehicleID)
	return 0
}

func TestSpringChangeRecalculates(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 0, 100}, []int{100, 100, 100})
	vehicle, ok := ledger.Vehicle("vehicle-a")
	if !ok || vehicle.Generation != 1 {
		t.Fatalf("Vehicle = %+v/%v, want the first suspension generation", vehicle, ok)
	}
	stiffened, err := ledger.SetSpring("vehicle-a", 0, 150)
	if err != nil {
		t.Fatalf("SetSpring: %v", err)
	}
	if !stiffened.Attached || stiffened.SpringRate != 150 || stiffened.Index != 0 {
		t.Fatalf("SetSpring = %+v, want the front spring stiffened", stiffened)
	}
	vehicle, ok = ledger.Vehicle("vehicle-a")
	if !ok || vehicle.Generation != 2 {
		t.Fatalf("Vehicle after SetSpring = %+v/%v, want suspension generation 2", vehicle, ok)
	}
	detached, err := ledger.RemoveSpring("vehicle-a", 2)
	if err != nil {
		t.Fatalf("RemoveSpring: %v", err)
	}
	if detached.Attached || detached.Index != 2 {
		t.Fatalf("RemoveSpring = %+v, want the rear spring detached", detached)
	}
	reattached, err := ledger.SetSpring("vehicle-a", 2, 120)
	if err != nil {
		t.Fatalf("second SetSpring: %v", err)
	}
	if !reattached.Attached || reattached.SpringRate != 120 {
		t.Fatalf("second SetSpring = %+v, want the rear spring reattached", reattached)
	}
	axles := ledger.Axles("vehicle-a")
	if len(axles) != 3 || axles[0].SpringRate != 150 || axles[2].SpringRate != 120 {
		t.Fatalf("Axles() = %+v, want the spring changes applied", axles)
	}
	report, err := ledger.Recalculate()
	if err != nil {
		t.Fatalf("Recalculate: %v", err)
	}
	if report.Examined != 1 || report.Recalculated != 1 || report.Remaining != 0 || report.BudgetLeft != 3 {
		t.Fatalf("Recalculate = %+v, want the queued vehicle recomputed once", report)
	}
	stats := ledger.Stats()
	if stats.Recalcs != 1 || stats.Rejected != 0 || stats.Vehicles != 1 {
		t.Fatalf("Stats() = %+v, want one recalculation", stats)
	}
}

func TestCargoQueriesAndLoadOrder(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 200, -100)
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-b", 100, 0)
	if got := ledger.TotalLoad("vehicle-a"); got != 300 {
		t.Fatalf("TotalLoad = %d, want 300", got)
	}
	cargo, ok := ledger.Cargo("vehicle-a", "cargo-b")
	if !ok || cargo.Mass != 100 || cargo.Offset != 0 || !cargo.Loaded || cargo.VehicleID != "vehicle-a" {
		t.Fatalf("Cargo(cargo-b) = %+v/%v, want the loaded entry", cargo, ok)
	}
	list := ledger.CargoList("vehicle-a")
	if len(list) != 2 || list[0].CargoID != "cargo-a" || list[1].CargoID != "cargo-b" {
		t.Fatalf("CargoList = %+v, want both entries in identifier order", list)
	}
	order := ledger.LoadOrder("vehicle-a")
	if len(order) != 2 || order[0] != "cargo-a" || order[1] != "cargo-b" {
		t.Fatalf("LoadOrder = %+v, want the load sequence", order)
	}
	stats := ledger.Stats()
	if stats.Cargo != 2 || stats.TotalLoad != 300 || stats.Loads != 2 {
		t.Fatalf("Stats() = %+v, want two loaded entries", stats)
	}
}

func TestReloadMovesToTheEndOfTheOrder(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 100, 0)
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-b", 200, 0)
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-c", 300, 0)
	unloadSuspensionCargo(t, ledger, "vehicle-a", "cargo-b")
	reloaded := loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-b", 250, 0)
	if reloaded.TotalLoad != 650 || reloaded.Cargo != 3 {
		t.Fatalf("reload = %+v, want the total at 650 with three entries", reloaded)
	}
	order := ledger.LoadOrder("vehicle-a")
	if len(order) != 3 || order[0] != "cargo-a" || order[1] != "cargo-c" || order[2] != "cargo-b" {
		t.Fatalf("LoadOrder after the reload = %+v, want cargo-b last", order)
	}
	list := ledger.CargoList("vehicle-a")
	if len(list) != 3 || list[0].CargoID != "cargo-a" || list[1].CargoID != "cargo-b" || list[2].CargoID != "cargo-c" {
		t.Fatalf("CargoList after the reload = %+v, want identifier order", list)
	}
	if got := ledger.TotalLoad("vehicle-a"); got != 650 {
		t.Fatalf("TotalLoad after the reload = %d, want 650", got)
	}
	stats := ledger.Stats()
	if stats.Loads != 4 || stats.Unloads != 1 || stats.Cargo != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want four loads and one unload", stats)
	}
}

func TestLoadRejectsBadInput(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	if _, err := ledger.Load("", "cargo-a", 100, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with an empty vehicle = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Load("vehicle-a", "", 100, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with an empty cargo = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Load("vehicle-x", "cargo-a", 100, 0); !errors.Is(err, impl.ErrVehicleUnknown) {
		t.Fatalf("Load on an unknown vehicle = %v, want ErrVehicleUnknown", err)
	}
	if _, err := ledger.Load("vehicle-a", "cargo-a", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with zero mass = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Load("vehicle-a", "cargo-a", -5, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Load with negative mass = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Load("vehicle-a", "cargo-a", 100, 200); !errors.Is(err, impl.ErrOffset) {
		t.Fatalf("Load outside the axle span = %v, want ErrOffset", err)
	}
	if _, err := ledger.Load("vehicle-a", "cargo-a", 3000, 0); !errors.Is(err, impl.ErrLoadLimit) {
		t.Fatalf("Load beyond the ceiling = %v, want ErrLoadLimit", err)
	}
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 100, 0)
	if _, err := ledger.Load("vehicle-a", "cargo-a", 100, 0); !errors.Is(err, impl.ErrCargoExists) {
		t.Fatalf("duplicate Load = %v, want ErrCargoExists", err)
	}
	if _, err := ledger.Unload("vehicle-a", "cargo-x"); !errors.Is(err, impl.ErrCargoUnknown) {
		t.Fatalf("Unload of an unknown cargo = %v, want ErrCargoUnknown", err)
	}
	if _, err := ledger.RemoveVehicle("vehicle-a"); !errors.Is(err, impl.ErrVehicleLoaded) {
		t.Fatalf("RemoveVehicle while loaded = %v, want ErrVehicleLoaded", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 10 || stats.Loads != 1 || stats.Cargo != 1 {
		t.Fatalf("Stats() = %+v, want ten rejections and one load", stats)
	}
}

func TestSpringRejectsBadAxle(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	if _, err := ledger.SetSpring("vehicle-x", 0, 120); !errors.Is(err, impl.ErrVehicleUnknown) {
		t.Fatalf("SetSpring on an unknown vehicle = %v, want ErrVehicleUnknown", err)
	}
	if _, err := ledger.SetSpring("vehicle-a", -1, 120); !errors.Is(err, impl.ErrAxleUnknown) {
		t.Fatalf("SetSpring on a negative axle = %v, want ErrAxleUnknown", err)
	}
	if _, err := ledger.SetSpring("vehicle-a", 2, 120); !errors.Is(err, impl.ErrAxleUnknown) {
		t.Fatalf("SetSpring on an unknown axle = %v, want ErrAxleUnknown", err)
	}
	if _, err := ledger.SetSpring("vehicle-a", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetSpring with a zero rate = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.SetSpring("vehicle-a", 0, -10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetSpring with a negative rate = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RemoveSpring("vehicle-a", 5); !errors.Is(err, impl.ErrAxleUnknown) {
		t.Fatalf("RemoveSpring on an unknown axle = %v, want ErrAxleUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 6 || stats.Vehicles != 1 || stats.Axles != 2 {
		t.Fatalf("Stats() = %+v, want six rejections", stats)
	}
}

func TestAddVehicleRejectsBadSpec(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	bad := []impl.VehicleSpec{
		{ID: "", Axles: []impl.AxleSpec{{Offset: -100, SpringRate: 100}, {Offset: 100, SpringRate: 100}}},
		{ID: "vehicle-a", Axles: nil},
		{ID: "vehicle-a", Axles: []impl.AxleSpec{{Offset: 0, SpringRate: 100}}},
		{ID: "vehicle-a", Axles: []impl.AxleSpec{{Offset: 0, SpringRate: 100}, {Offset: 0, SpringRate: 100}}},
		{ID: "vehicle-a", Axles: []impl.AxleSpec{{Offset: 100, SpringRate: 100}, {Offset: -100, SpringRate: 100}}},
		{ID: "vehicle-a", Axles: []impl.AxleSpec{{Offset: -100, SpringRate: 0}, {Offset: 100, SpringRate: 100}}},
		{ID: "vehicle-a", Axles: []impl.AxleSpec{{Offset: -100, SpringRate: 100}, {Offset: 100, SpringRate: -5}}},
	}
	for i, spec := range bad {
		if _, err := ledger.AddVehicle(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("AddVehicle(case %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	if _, err := ledger.AddVehicle(impl.VehicleSpec{ID: "vehicle-a", Axles: []impl.AxleSpec{{Offset: -100, SpringRate: 100}, {Offset: 100, SpringRate: 100}}}); !errors.Is(err, impl.ErrVehicleExists) {
		t.Fatalf("duplicate AddVehicle = %v, want ErrVehicleExists", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 8 || stats.Vehicles != 1 || stats.Axles != 2 {
		t.Fatalf("Stats() = %+v, want eight rejections", stats)
	}
}

func TestVehicleCapacity(t *testing.T) {
	cfg := testSuspensionConfig()
	cfg.MaxVehicles = 2
	cfg.MaxAxles = 2
	cfg.MaxCargo = 1
	ledger := newSuspensionLedger(t, cfg)
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	if _, err := ledger.AddVehicle(impl.VehicleSpec{ID: "vehicle-b", Axles: []impl.AxleSpec{{Offset: -100, SpringRate: 100}, {Offset: 0, SpringRate: 100}, {Offset: 100, SpringRate: 100}}}); !errors.Is(err, impl.ErrAxleLimit) {
		t.Fatalf("AddVehicle beyond the axle bound = %v, want ErrAxleLimit", err)
	}
	addSuspensionVehicle(t, ledger, "vehicle-b", []int{-100, 100}, []int{100, 100})
	if _, err := ledger.AddVehicle(impl.VehicleSpec{ID: "vehicle-c", Axles: []impl.AxleSpec{{Offset: -100, SpringRate: 100}, {Offset: 100, SpringRate: 100}}}); !errors.Is(err, impl.ErrVehicleLimit) {
		t.Fatalf("AddVehicle at the vehicle bound = %v, want ErrVehicleLimit", err)
	}
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 100, 0)
	if _, err := ledger.Load("vehicle-a", "cargo-b", 100, 0); !errors.Is(err, impl.ErrCargoLimit) {
		t.Fatalf("Load at the cargo bound = %v, want ErrCargoLimit", err)
	}
	stats := ledger.Stats()
	if stats.Vehicles != 2 || stats.Cargo != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two vehicles and one cargo entry", stats)
	}
}

func TestRecalculateRespectsBudget(t *testing.T) {
	cfg := testSuspensionConfig()
	cfg.MaxVehicles = 32
	cfg.RecalcBudget = 8
	ledger := newSuspensionLedger(t, cfg)
	for i := 0; i < 30; i++ {
		vehicleID := fmt.Sprintf("vehicle-%02d", i)
		addSuspensionVehicle(t, ledger, vehicleID, []int{-100, 100}, []int{100, 100})
		if _, err := ledger.SetSpring(vehicleID, 0, 110); err != nil {
			t.Fatalf("SetSpring(%s): %v", vehicleID, err)
		}
	}
	priorGeneration := ledger.Generation()
	expectedExamined := []int{8, 8, 8, 6}
	expectedRemaining := []int{22, 14, 6, 0}
	for round := 0; round < 4; round++ {
		report, err := ledger.Recalculate()
		if err != nil {
			t.Fatalf("Recalculate round %d: %v", round, err)
		}
		if report.Examined != expectedExamined[round] || report.Recalculated != expectedExamined[round] {
			t.Fatalf("round %d = %+v, want %d vehicles recomputed", round, report, expectedExamined[round])
		}
		if report.Remaining != expectedRemaining[round] {
			t.Fatalf("round %d remaining = %d, want %d", round, report.Remaining, expectedRemaining[round])
		}
		if report.BudgetLeft != cfg.RecalcBudget-report.Examined {
			t.Fatalf("round %d budget left = %d, want %d", round, report.BudgetLeft, cfg.RecalcBudget-report.Examined)
		}
		if report.Generation != ledger.Generation() {
			t.Fatalf("round %d generation = %d, want the current %d", round, report.Generation, ledger.Generation())
		}
	}
	if got := ledger.Generation(); got != priorGeneration+4 {
		t.Fatalf("Generation() after four changing passes = %d, want %d", got, priorGeneration+4)
	}
	idle, err := ledger.Recalculate()
	if err != nil {
		t.Fatalf("idle Recalculate: %v", err)
	}
	if idle.Examined != 0 || idle.Recalculated != 0 || idle.Remaining != 0 || idle.BudgetLeft != cfg.RecalcBudget {
		t.Fatalf("idle Recalculate = %+v, want an empty pass within budget", idle)
	}
	if idle.Generation != ledger.Generation() {
		t.Fatalf("idle Recalculate generation = %d, want it unchanged at %d", idle.Generation, ledger.Generation())
	}
	stats := ledger.Stats()
	if stats.Recalcs != 30 || stats.Vehicles != 30 {
		t.Fatalf("Stats() = %+v, want thirty recomputed vehicles", stats)
	}
}

func TestSnapshotRoundTripKeepsCargo(t *testing.T) {
	cfg := testSuspensionConfig()
	ledger := newSuspensionLedger(t, cfg)
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	if _, err := ledger.SetSpring("vehicle-a", 0, 250); err != nil {
		t.Fatalf("SetSpring: %v", err)
	}
	if _, err := ledger.Recalculate(); err != nil {
		t.Fatalf("Recalculate: %v", err)
	}
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 400, 0)
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-b", 300, 100)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewVehicleSuspensionLedger(impl.SuspensionConfig{
		MaxVehicles:  1,
		MaxAxles:     1,
		MaxCargo:     1,
		MaxLoad:      100,
		RecalcBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	record, ok := fresh.Vehicle("vehicle-a")
	if !ok || record.Cargo != 2 || record.TotalLoad != 700 || record.Generation != 4 {
		t.Fatalf("Vehicle after restore = %+v/%v, want both cargo entries and the recorded generation", record, ok)
	}
	if got := fresh.LoadOrder("vehicle-a"); len(got) != 2 || got[0] != "cargo-a" || got[1] != "cargo-b" {
		t.Fatalf("LoadOrder after restore = %+v, want the load sequence", got)
	}
	loads := fresh.AxleLoad("vehicle-a")
	total := 0
	for _, axle := range loads {
		total += axle.Load
	}
	if total != 700 {
		t.Fatalf("AxleLoad after restore sums to %d, want 700", total)
	}
	axles := fresh.Axles("vehicle-a")
	if len(axles) != 2 || axles[0].SpringRate != 250 {
		t.Fatalf("Axles after restore = %+v, want the spring rate preserved", axles)
	}
	unloaded := unloadSuspensionCargo(t, fresh, "vehicle-a", "cargo-a")
	if unloaded.Loaded {
		t.Fatalf("Unload after restore = %+v, want the released entry", unloaded)
	}
	if got := fresh.TotalLoad("vehicle-a"); got != 300 {
		t.Fatalf("TotalLoad after the unload = %d, want 300", got)
	}
	stats := fresh.Stats()
	if stats.Vehicles != 1 || stats.Cargo != 1 || stats.TotalLoad != 300 || stats.Loads != 2 {
		t.Fatalf("Stats() after restore = %+v, want the preserved ledger", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newSuspensionLedger(t, testSuspensionConfig())
	addSuspensionVehicle(t, ledger, "vehicle-a", []int{-100, 100}, []int{100, 100})
	loadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a", 400, 0)
	if _, err := ledger.SetSpring("vehicle-a", 0, 150); err != nil {
		t.Fatalf("SetSpring: %v", err)
	}
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	revision := ledger.Revision()
	generation := ledger.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-suspension-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		record, ok := ledger.Vehicle("vehicle-a")
		if !ok || record.TotalLoad != 400 || record.Cargo != 1 {
			t.Fatalf("Vehicle after rejected payload %d = %+v/%v, want the live load", i, record, ok)
		}
		if got := ledger.Axles("vehicle-a"); len(got) != 2 || got[0].SpringRate != 150 {
			t.Fatalf("Axles after rejected payload %d = %+v, want the live spring", i, got)
		}
		if got := ledger.Revision(); got != revision {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, revision)
		}
		if got := ledger.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	unloaded := unloadSuspensionCargo(t, ledger, "vehicle-a", "cargo-a")
	if unloaded.Loaded {
		t.Fatalf("Unload after rejected payloads = %+v, want the live cargo released", unloaded)
	}
	report, err := ledger.Recalculate()
	if err != nil {
		t.Fatalf("Recalculate after rejected payloads: %v", err)
	}
	if report.Examined != 1 || report.Recalculated != 1 {
		t.Fatalf("Recalculate after rejected payloads = %+v, want the queued vehicle", report)
	}
	stats := ledger.Stats()
	if stats.Rejected != 0 || stats.Cargo != 0 || stats.Recalcs != 1 {
		t.Fatalf("Stats() = %+v, want the live records untouched", stats)
	}
}

func TestParallelLoadsSeparateVehicles(t *testing.T) {
	cfg := testSuspensionConfig()
	cfg.MaxVehicles = 6
	cfg.MaxCargo = 2
	ledger := newSuspensionLedger(t, cfg)
	for i := 0; i < 6; i++ {
		addSuspensionVehicle(t, ledger, fmt.Sprintf("vehicle-%d", i), []int{-100, 100}, []int{100, 100})
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			vehicleID := fmt.Sprintf("vehicle-%d", index)
			cargoID := fmt.Sprintf("cargo-%d", index)
			if _, err := ledger.Load(vehicleID, cargoID, 100*(index+1), 0); err != nil {
				failures <- fmt.Errorf("Load(%s, %s): %w", vehicleID, cargoID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel load: %v", err)
	}
	want := 0
	for i := 0; i < 6; i++ {
		vehicleID := fmt.Sprintf("vehicle-%d", i)
		mass := 100 * (i + 1)
		want += mass
		record, ok := ledger.Vehicle(vehicleID)
		if !ok || record.TotalLoad != mass || record.Cargo != 1 || record.Generation != 2 {
			t.Fatalf("Vehicle(%s) = %+v/%v, want one load of %d", vehicleID, record, ok, mass)
		}
	}
	stats := ledger.Stats()
	if stats.Vehicles != 6 || stats.Cargo != 6 || stats.Loads != 6 || stats.TotalLoad != want || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent loads", stats)
	}
}
