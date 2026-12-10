package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-fluid-current-drag"
)

func testFluidConfig() impl.FluidConfig {
	return impl.FluidConfig{
		MaxCells:      8,
		MaxGates:      4,
		MaxEntities:   8,
		RebuildBudget: 4,
	}
}

func newFluidField(t *testing.T, cfg impl.FluidConfig) *impl.FluidCurrentField {
	t.Helper()
	return impl.NewFluidCurrentField(cfg)
}

func addFluidGate(t *testing.T, field *impl.FluidCurrentField, gateID string, open bool) impl.GateView {
	t.Helper()
	gate, err := field.AddGate(gateID, open)
	if err != nil {
		t.Fatalf("AddGate(%s, %v): %v", gateID, open, err)
	}
	return gate
}

func addFluidCell(t *testing.T, field *impl.FluidCurrentField, cellID, dir string, velocity float64, gateID string) impl.FlowCell {
	t.Helper()
	cell, err := field.AddCurrent(impl.CurrentSpec{ID: cellID, Dir: dir, Velocity: velocity, GateID: gateID})
	if err != nil {
		t.Fatalf("AddCurrent(%s, %s, %v, %s): %v", cellID, dir, velocity, gateID, err)
	}
	return cell
}

func addFluidEntity(t *testing.T, field *impl.FluidCurrentField, entityID, cellID string) impl.EntityView {
	t.Helper()
	entity, err := field.AddEntity(entityID, cellID)
	if err != nil {
		t.Fatalf("AddEntity(%s, %s): %v", entityID, cellID, err)
	}
	return entity
}

func sampleFluidCell(t *testing.T, field *impl.FluidCurrentField, entityID, cellID string) impl.CurrentSample {
	t.Helper()
	sample, err := field.Sample(entityID, cellID)
	if err != nil {
		t.Fatalf("Sample(%s, %s): %v", entityID, cellID, err)
	}
	return sample
}

func TestNewFluidFieldStartsEmpty(t *testing.T) {
	cfg := testFluidConfig()
	field := newFluidField(t, cfg)
	if got := field.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := field.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh field", got)
	}
	if got := field.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh field", got)
	}
	if got := field.Gates(); len(got) != 0 {
		t.Fatalf("Gates() = %+v, want no gates", got)
	}
	if got := field.Currents(); len(got) != 0 {
		t.Fatalf("Currents() = %+v, want no cells", got)
	}
	if got := field.Field(); len(got) != 0 {
		t.Fatalf("Field() = %+v, want no flowing cell", got)
	}
	if got := field.DryCells(); len(got) != 0 {
		t.Fatalf("DryCells() = %+v, want no dry cell", got)
	}
	if got := field.Entities(); len(got) != 0 {
		t.Fatalf("Entities() = %+v, want no entity", got)
	}
	if _, ok := field.Gate("gate-a"); ok {
		t.Fatal("Gate reported a gate that was never registered")
	}
	if _, ok := field.Current("cell-a"); ok {
		t.Fatal("Current reported a cell that was never registered")
	}
	if _, ok := field.Entity("entity-a"); ok {
		t.Fatal("Entity reported an entity that was never registered")
	}
	stats := field.Stats()
	if stats.Cells != 0 || stats.Gates != 0 || stats.Entities != 0 || stats.Samples != 0 || stats.Steps != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty field at generation 1", stats)
	}
	gate := addFluidGate(t, field, "gate-a", true)
	if gate.ID != "gate-a" || !gate.Open || gate.Cells != 0 {
		t.Fatalf("AddGate = %+v, want an open empty gate", gate)
	}
	if got, ok := field.Gate("gate-a"); !ok || !got.Open {
		t.Fatalf("Gate(gate-a) = %+v/%v, want an open gate", got, ok)
	}
	if got := field.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after AddGate", got)
	}
}

func TestConfigureKeepsCellsWithinBudget(t *testing.T) {
	cfg := testFluidConfig()
	field := newFluidField(t, cfg)
	for i := 0; i < 4; i++ {
		addFluidCell(t, field, fmt.Sprintf("cell-%02d", i), impl.FlowEast, 1.0, "")
	}
	wider := cfg
	wider.MaxGates = 6
	wider.MaxEntities = 6
	wider.RebuildBudget = 8
	if err := field.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := field.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := field.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after Configure", got)
	}
	for i := 4; i < 8; i++ {
		addFluidCell(t, field, fmt.Sprintf("cell-%02d", i), impl.FlowEast, 1.0, "")
	}
	if got := field.Stats().Cells; got != 8 {
		t.Fatalf("Stats().Cells = %d, want 8", got)
	}
	generation := field.Generation()
	if _, err := field.AddCurrent(impl.CurrentSpec{ID: "cell-99", Dir: impl.FlowEast, Velocity: 1.0}); !errors.Is(err, impl.ErrCellLimit) {
		t.Fatalf("AddCurrent beyond the budget = %v, want ErrCellLimit", err)
	}
	if got := field.Generation(); got != generation {
		t.Fatalf("Generation() after a rejected registration = %d, want %d", got, generation)
	}
	if got := field.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
	if got := field.Field(); len(got) != 8 {
		t.Fatalf("Field() = %+v, want eight flowing cells", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testFluidConfig()
	field := newFluidField(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FluidConfig
	}{
		{"zero cells", impl.FluidConfig{MaxCells: 0, MaxGates: 2, MaxEntities: 2, RebuildBudget: 2}},
		{"negative gates", impl.FluidConfig{MaxCells: 2, MaxGates: -1, MaxEntities: 2, RebuildBudget: 2}},
		{"zero entities", impl.FluidConfig{MaxCells: 2, MaxGates: 2, MaxEntities: 0, RebuildBudget: 2}},
		{"zero rebuild budget", impl.FluidConfig{MaxCells: 2, MaxGates: 2, MaxEntities: 2, RebuildBudget: 0}},
	}
	for _, testCase := range cases {
		if err := field.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := field.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := field.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxEntities = 12
	if err := field.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := field.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := field.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddCurrentAndSampleFlow(t *testing.T) {
	cfg := testFluidConfig()
	field := newFluidField(t, cfg)
	addFluidGate(t, field, "gate-a", true)
	addFluidCell(t, field, "cell-east", impl.FlowEast, 2.0, "gate-a")
	addFluidCell(t, field, "cell-north", impl.FlowNorth, 1.5, "")
	addFluidEntity(t, field, "alice", "cell-east")
	addFluidEntity(t, field, "bob", "cell-north")
	east := sampleFluidCell(t, field, "alice", "cell-east")
	if east.EntityID != "alice" || east.CellID != "cell-east" || east.Dir != impl.FlowEast {
		t.Fatalf("Sample(alice) = %+v, want the east cell reading", east)
	}
	if east.Velocity != 2.0 || east.DX != 2.0 || east.DY != 0 || east.Dry {
		t.Fatalf("Sample(alice) = %+v, want velocity 2 east and no dryness", east)
	}
	if east.Generation != field.Generation() {
		t.Fatalf("Sample generation = %d, want the current generation %d", east.Generation, field.Generation())
	}
	north := sampleFluidCell(t, field, "bob", "cell-north")
	if north.Velocity != 1.5 || north.DX != 0 || north.DY != 1.5 || north.Dry {
		t.Fatalf("Sample(bob) = %+v, want velocity 1.5 north", north)
	}
	if got := field.Field(); len(got) != 2 || got[0] != "cell-east" || got[1] != "cell-north" {
		t.Fatalf("Field() = %+v, want both cells in ascending order", got)
	}
	stats := field.Stats()
	if stats.Cells != 2 || stats.Flowing != 2 || stats.Dry != 0 || stats.Entities != 2 || stats.Samples != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two flowing cells and two samples", stats)
	}
	if stored, ok := field.Current("cell-east"); !ok || stored.Velocity != 2.0 || stored.Dir != impl.FlowEast {
		t.Fatalf("Current(cell-east) = %+v/%v, want the registered reading", stored, ok)
	}
}

func TestGateClosureStopsCurrentAndReopens(t *testing.T) {
	field := newFluidField(t, testFluidConfig())
	addFluidGate(t, field, "gate-a", true)
	addFluidCell(t, field, "cell-a", impl.FlowEast, 2.0, "gate-a")
	addFluidEntity(t, field, "alice", "cell-a")
	before := sampleFluidCell(t, field, "alice", "cell-a")
	if before.Velocity != 2.0 || before.Dry {
		t.Fatalf("Sample before closing = %+v, want a flowing cell", before)
	}
	generation := field.Generation()
	if err := field.CloseGate("gate-a"); err != nil {
		t.Fatalf("CloseGate: %v", err)
	}
	stored, ok := field.Gate("gate-a")
	if !ok || stored.Open {
		t.Fatalf("Gate(gate-a) after closing = %+v/%v, want a closed gate", stored, ok)
	}
	if got := field.Generation(); got != generation+1 {
		t.Fatalf("Generation() after closing = %d, want %d", got, generation+1)
	}
	dry := sampleFluidCell(t, field, "alice", "cell-a")
	if dry.Velocity != 0 || dry.DX != 0 || dry.DY != 0 || !dry.Dry {
		t.Fatalf("Sample after closing = %+v, want a dry reading", dry)
	}
	if got := field.Field(); len(got) != 0 {
		t.Fatalf("Field() after closing = %+v, want no flowing cell", got)
	}
	if got := field.DryCells(); len(got) != 1 || got[0] != "cell-a" {
		t.Fatalf("DryCells() after closing = %+v, want cell-a", got)
	}
	if _, err := field.Step("alice"); !errors.Is(err, impl.ErrCellDry) {
		t.Fatalf("Step on a dry cell = %v, want ErrCellDry", err)
	}
	if err := field.OpenGate("gate-a"); err != nil {
		t.Fatalf("OpenGate: %v", err)
	}
	flowing := sampleFluidCell(t, field, "alice", "cell-a")
	if flowing.Velocity != 2.0 || flowing.Dry {
		t.Fatalf("Sample after reopening = %+v, want velocity 2 again", flowing)
	}
	if got := field.Stats().OpenGates; got != 1 {
		t.Fatalf("Stats().OpenGates = %d, want 1", got)
	}
}

func TestStepMovesEntityAlongCurrent(t *testing.T) {
	field := newFluidField(t, testFluidConfig())
	addFluidCell(t, field, "cell-east", impl.FlowEast, 2.0, "")
	addFluidCell(t, field, "cell-north", impl.FlowNorth, 1.5, "")
	addFluidEntity(t, field, "alice", "cell-east")
	addFluidEntity(t, field, "bob", "cell-north")
	sampleFluidCell(t, field, "alice", "cell-east")
	first, err := field.Step("alice")
	if err != nil {
		t.Fatalf("Step(alice): %v", err)
	}
	if first.FromX != 0 || first.FromY != 0 || first.ToX != 2.0 || first.ToY != 0 || first.DX != 2.0 || first.DY != 0 {
		t.Fatalf("Step(alice) = %+v, want a two unit move east", first)
	}
	stored, ok := field.Entity("alice")
	if !ok || stored.X != 2.0 || stored.Y != 0 || stored.CellID != "cell-east" {
		t.Fatalf("Entity(alice) after the step = %+v/%v, want x 2 on cell-east", stored, ok)
	}
	sampleFluidCell(t, field, "alice", "cell-east")
	second, err := field.Step("alice")
	if err != nil {
		t.Fatalf("second Step(alice): %v", err)
	}
	if second.ToX != 4.0 {
		t.Fatalf("second Step(alice) = %+v, want x 4", second)
	}
	sampleFluidCell(t, field, "bob", "cell-north")
	north, err := field.Step("bob")
	if err != nil {
		t.Fatalf("Step(bob): %v", err)
	}
	if north.ToX != 0 || north.ToY != 1.5 {
		t.Fatalf("Step(bob) = %+v, want a north move", north)
	}
	stats := field.Stats()
	if stats.Steps != 3 || stats.Distance != 5.5 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three steps over 5.5 units", stats)
	}
}

func TestFieldGateIndexes(t *testing.T) {
	field := newFluidField(t, testFluidConfig())
	addFluidGate(t, field, "gate-a", true)
	addFluidGate(t, field, "gate-b", false)
	addFluidGate(t, field, "gate-c", true)
	addFluidCell(t, field, "cell-a", impl.FlowEast, 1.0, "gate-a")
	addFluidCell(t, field, "cell-b", impl.FlowEast, 1.0, "gate-b")
	addFluidCell(t, field, "cell-c", impl.FlowEast, 1.0, "gate-c")
	addFluidCell(t, field, "cell-d", impl.FlowEast, 1.0, "")
	if got := field.Field(); len(got) != 3 || got[0] != "cell-a" || got[1] != "cell-c" || got[2] != "cell-d" {
		t.Fatalf("Field() = %+v, want the three open cells in ascending order", got)
	}
	if got := field.DryCells(); len(got) != 1 || got[0] != "cell-b" {
		t.Fatalf("DryCells() = %+v, want cell-b", got)
	}
	if got := field.CellsOfGate("gate-a"); len(got) != 1 || got[0] != "cell-a" {
		t.Fatalf("CellsOfGate(gate-a) = %+v, want cell-a", got)
	}
	if got := field.CellsOfGate("gate-b"); len(got) != 1 || got[0] != "cell-b" {
		t.Fatalf("CellsOfGate(gate-b) = %+v, want cell-b", got)
	}
	if got := field.CellsOfGate("gate-z"); len(got) != 0 {
		t.Fatalf("CellsOfGate(gate-z) = %+v, want no cells", got)
	}
	gates := field.Gates()
	if len(gates) != 3 || gates[0].ID != "gate-a" || gates[0].Cells != 1 || gates[1].ID != "gate-b" || gates[1].Open {
		t.Fatalf("Gates() = %+v, want three gates with their cell counts", gates)
	}
	stats := field.Stats()
	if stats.Cells != 4 || stats.Flowing != 3 || stats.Dry != 1 || stats.Gates != 3 || stats.OpenGates != 2 {
		t.Fatalf("Stats() = %+v, want four cells split into three flowing and one dry", stats)
	}
}

func TestAddCurrentRejectsBadSpecs(t *testing.T) {
	field := newFluidField(t, testFluidConfig())
	addFluidGate(t, field, "gate-a", true)
	if _, err := field.AddCurrent(impl.CurrentSpec{ID: "", Dir: impl.FlowEast, Velocity: 1.0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCurrent with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := field.AddCurrent(impl.CurrentSpec{ID: "cell-a", Dir: impl.FlowEast, Velocity: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCurrent with zero velocity = %v, want ErrInvalidArgument", err)
	}
	if _, err := field.AddCurrent(impl.CurrentSpec{ID: "cell-a", Dir: impl.FlowEast, Velocity: -1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCurrent with negative velocity = %v, want ErrInvalidArgument", err)
	}
	if _, err := field.AddCurrent(impl.CurrentSpec{ID: "cell-a", Dir: "sideways", Velocity: 1.0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCurrent with an unknown direction = %v, want ErrInvalidArgument", err)
	}
	addFluidCell(t, field, "cell-a", impl.FlowEast, 1.0, "")
	if _, err := field.AddCurrent(impl.CurrentSpec{ID: "cell-a", Dir: impl.FlowEast, Velocity: 1.0}); !errors.Is(err, impl.ErrCurrentExists) {
		t.Fatalf("duplicate AddCurrent = %v, want ErrCurrentExists", err)
	}
	if _, err := field.AddCurrent(impl.CurrentSpec{ID: "cell-b", Dir: impl.FlowEast, Velocity: 1.0, GateID: "gate-z"}); !errors.Is(err, impl.ErrGateMissing) {
		t.Fatalf("AddCurrent with an unknown gate = %v, want ErrGateMissing", err)
	}
	stats := field.Stats()
	if stats.Cells != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one cell and six rejections", stats)
	}
}

func TestEntityAndSampleRejections(t *testing.T) {
	field := newFluidField(t, testFluidConfig())
	addFluidCell(t, field, "cell-a", impl.FlowEast, 2.0, "")
	addFluidCell(t, field, "cell-b", impl.FlowEast, 1.0, "")
	addFluidEntity(t, field, "alice", "cell-a")
	if _, err := field.AddEntity("", "cell-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEntity with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := field.AddEntity("alice", "cell-a"); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate AddEntity = %v, want ErrEntityExists", err)
	}
	if _, err := field.AddEntity("bob", "cell-z"); !errors.Is(err, impl.ErrCurrentMissing) {
		t.Fatalf("AddEntity on an unknown cell = %v, want ErrCurrentMissing", err)
	}
	if _, err := field.Sample("", "cell-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Sample with an empty entity = %v, want ErrInvalidArgument", err)
	}
	if _, err := field.Sample("nobody", "cell-a"); !errors.Is(err, impl.ErrEntityMissing) {
		t.Fatalf("Sample for an unknown entity = %v, want ErrEntityMissing", err)
	}
	if _, err := field.Sample("alice", "cell-z"); !errors.Is(err, impl.ErrCurrentMissing) {
		t.Fatalf("Sample at an unknown cell = %v, want ErrCurrentMissing", err)
	}
	if _, err := field.Sample("alice", "cell-b"); !errors.Is(err, impl.ErrCellMismatch) {
		t.Fatalf("Sample at a foreign cell = %v, want ErrCellMismatch", err)
	}
	if _, err := field.Step("nobody"); !errors.Is(err, impl.ErrEntityMissing) {
		t.Fatalf("Step for an unknown entity = %v, want ErrEntityMissing", err)
	}
	if _, err := field.Step("alice"); !errors.Is(err, impl.ErrFieldStale) {
		t.Fatalf("Step before a sample = %v, want ErrFieldStale", err)
	}
	sampleFluidCell(t, field, "alice", "cell-a")
	addFluidCell(t, field, "cell-c", impl.FlowEast, 1.0, "")
	if _, err := field.Step("alice"); !errors.Is(err, impl.ErrFieldStale) {
		t.Fatalf("Step after the field changed = %v, want ErrFieldStale", err)
	}
	if _, err := field.MoveEntity("alice", "cell-z"); !errors.Is(err, impl.ErrCurrentMissing) {
		t.Fatalf("MoveEntity to an unknown cell = %v, want ErrCurrentMissing", err)
	}
	if _, err := field.MoveEntity("alice", "cell-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MoveEntity to the same cell = %v, want ErrInvalidArgument", err)
	}
	stats := field.Stats()
	if stats.Rejected != 12 || stats.Entities != 1 || stats.Samples != 1 {
		t.Fatalf("Stats() = %+v, want twelve rejections, one entity and one sample", stats)
	}
}

func TestGateBoundaries(t *testing.T) {
	cfg := testFluidConfig()
	cfg.MaxGates = 2
	field := newFluidField(t, cfg)
	if _, err := field.AddGate("", true); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddGate with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	addFluidGate(t, field, "gate-a", true)
	if _, err := field.AddGate("gate-a", false); !errors.Is(err, impl.ErrGateExists) {
		t.Fatalf("duplicate AddGate = %v, want ErrGateExists", err)
	}
	addFluidGate(t, field, "gate-b", false)
	if _, err := field.AddGate("gate-c", true); !errors.Is(err, impl.ErrGateLimit) {
		t.Fatalf("AddGate beyond the budget = %v, want ErrGateLimit", err)
	}
	if err := field.OpenGate("gate-z"); !errors.Is(err, impl.ErrGateMissing) {
		t.Fatalf("OpenGate for an unknown gate = %v, want ErrGateMissing", err)
	}
	if err := field.CloseGate("gate-z"); !errors.Is(err, impl.ErrGateMissing) {
		t.Fatalf("CloseGate for an unknown gate = %v, want ErrGateMissing", err)
	}
	if err := field.OpenGate("gate-a"); !errors.Is(err, impl.ErrGateState) {
		t.Fatalf("OpenGate on an open gate = %v, want ErrGateState", err)
	}
	if err := field.CloseGate("gate-b"); !errors.Is(err, impl.ErrGateState) {
		t.Fatalf("CloseGate on a closed gate = %v, want ErrGateState", err)
	}
	stats := field.Stats()
	if stats.Gates != 2 || stats.OpenGates != 1 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want two gates, one open and seven rejections", stats)
	}
}

func TestEntityCapacityEnforced(t *testing.T) {
	cfg := testFluidConfig()
	cfg.MaxEntities = 3
	field := newFluidField(t, cfg)
	for i := 0; i < 3; i++ {
		addFluidCell(t, field, fmt.Sprintf("cell-%d", i), impl.FlowEast, 1.0, "")
		addFluidEntity(t, field, fmt.Sprintf("entity-%d", i), fmt.Sprintf("cell-%d", i))
	}
	if _, err := field.AddEntity("entity-3", "cell-0"); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("AddEntity beyond the capacity = %v, want ErrEntityLimit", err)
	}
	if got := field.Stats().Entities; got != 3 {
		t.Fatalf("Stats().Entities = %d, want 3", got)
	}
	if _, ok := field.Entity("entity-3"); ok {
		t.Fatal("Entity reported an entity that was rejected")
	}
	if _, err := field.MoveEntity("entity-2", "cell-0"); err != nil {
		t.Fatalf("MoveEntity: %v", err)
	}
	if got := field.Stats().Entities; got != 3 {
		t.Fatalf("Stats().Entities after a move = %d, want 3", got)
	}
}

func TestRebuildStaysWithinBudget(t *testing.T) {
	cfg := testFluidConfig()
	cfg.MaxCells = 64
	cfg.RebuildBudget = 16
	field := newFluidField(t, cfg)
	for i := 0; i < 40; i++ {
		addFluidCell(t, field, fmt.Sprintf("cell-%02d", i), impl.FlowEast, 1.0, "")
	}
	generation := field.Generation()
	first, err := field.Rebuild()
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if first.Rebuilt != 16 || first.BudgetLeft != 0 || first.Cells != 40 || first.Generation != generation+1 {
		t.Fatalf("first Rebuild = %+v, want 16 cells rebuilt at the next generation", first)
	}
	second, err := field.Rebuild()
	if err != nil {
		t.Fatalf("second Rebuild: %v", err)
	}
	if second.Rebuilt != 16 || second.Generation != generation+2 {
		t.Fatalf("second Rebuild = %+v, want another 16 cells", second)
	}
	third, err := field.Rebuild()
	if err != nil {
		t.Fatalf("third Rebuild: %v", err)
	}
	if third.Rebuilt != 8 || third.BudgetLeft != 8 || third.Generation != generation+3 {
		t.Fatalf("third Rebuild = %+v, want the last 8 cells and 8 budget left", third)
	}
	fourth, err := field.Rebuild()
	if err != nil {
		t.Fatalf("fourth Rebuild: %v", err)
	}
	if fourth.Rebuilt != 0 || fourth.BudgetLeft != 16 || fourth.Generation != generation+3 {
		t.Fatalf("fourth Rebuild = %+v, want a completed pass without change", fourth)
	}
	if got := field.Stats().Rebuilds; got != 3 {
		t.Fatalf("Stats().Rebuilds = %d, want 3", got)
	}
	if got := field.Field(); len(got) != 40 {
		t.Fatalf("Field() = %d cells, want 40", len(got))
	}
}

func TestSnapshotRoundTripKeepsField(t *testing.T) {
	cfg := testFluidConfig()
	field := newFluidField(t, cfg)
	addFluidGate(t, field, "gate-a", true)
	addFluidGate(t, field, "gate-b", true)
	addFluidCell(t, field, "cell-a", impl.FlowEast, 2.0, "gate-a")
	addFluidCell(t, field, "cell-b", impl.FlowNorth, 1.5, "gate-b")
	addFluidEntity(t, field, "alice", "cell-a")
	addFluidEntity(t, field, "bob", "cell-b")
	sampleFluidCell(t, field, "alice", "cell-a")
	sampleFluidCell(t, field, "bob", "cell-b")
	data, err := field.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewFluidCurrentField(impl.FluidConfig{MaxCells: 2, MaxGates: 2, MaxEntities: 2, RebuildBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != field.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, field.Generation())
	}
	if got := fresh.Revision(); got != field.Revision() {
		t.Fatalf("Revision() after restore = %d, want %d", got, field.Revision())
	}
	if got := fresh.Field(); len(got) != 2 || got[0] != "cell-a" || got[1] != "cell-b" {
		t.Fatalf("Field() after restore = %+v, want both cells", got)
	}
	if got := fresh.Entities(); len(got) != 2 {
		t.Fatalf("Entities() after restore = %+v, want two entities", got)
	}
	sample := sampleFluidCell(t, fresh, "alice", "cell-a")
	if sample.Velocity != 2.0 || sample.Dir != impl.FlowEast {
		t.Fatalf("Sample after restore = %+v, want the east reading", sample)
	}
	step, err := fresh.Step("alice")
	if err != nil {
		t.Fatalf("Step after restore: %v", err)
	}
	if step.ToX != 2.0 {
		t.Fatalf("Step after restore = %+v, want x 2", step)
	}
	addFluidCell(t, fresh, "cell-c", impl.FlowWest, 1.0, "")
	if _, err := fresh.MoveEntity("bob", "cell-a"); err != nil {
		t.Fatalf("MoveEntity after restore: %v", err)
	}
	if err := fresh.CloseGate("gate-b"); err != nil {
		t.Fatalf("CloseGate after restore: %v", err)
	}
	moved := sampleFluidCell(t, fresh, "bob", "cell-a")
	if moved.Dir != impl.FlowEast || moved.Dry {
		t.Fatalf("Sample after moving = %+v, want the open east cell", moved)
	}
	stats := fresh.Stats()
	if stats.Cells != 3 || stats.Gates != 2 || stats.Entities != 2 || stats.Samples != 4 {
		t.Fatalf("Stats() after restore = %+v, want the restored counts plus the new cell", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	field := newFluidField(t, testFluidConfig())
	addFluidCell(t, field, "cell-a", impl.FlowEast, 2.0, "")
	addFluidEntity(t, field, "alice", "cell-a")
	sampleFluidCell(t, field, "alice", "cell-a")
	good, err := field.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-current-field"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := field.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := field.Field(); len(got) != 1 || got[0] != "cell-a" {
			t.Fatalf("Field() after rejected payload %d = %+v, want the live cell", i, got)
		}
		if got := field.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
	}
	sample := sampleFluidCell(t, field, "alice", "cell-a")
	if sample.Velocity != 2.0 {
		t.Fatalf("Sample after rejected payloads = %+v, want the live reading", sample)
	}
	addFluidCell(t, field, "cell-b", impl.FlowNorth, 1.0, "")
	if got := field.Stats().Cells; got != 2 {
		t.Fatalf("Stats().Cells = %d, want 2", got)
	}
	if got := field.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestParallelEntitiesStepSeparateCells(t *testing.T) {
	cfg := testFluidConfig()
	cfg.MaxEntities = 8
	field := newFluidField(t, cfg)
	for i := 0; i < 6; i++ {
		cellID := fmt.Sprintf("cell-%d", i)
		addFluidCell(t, field, cellID, impl.FlowEast, 2.0, "")
		addFluidEntity(t, field, fmt.Sprintf("entity-%d", i), cellID)
	}
	for i := 0; i < 6; i++ {
		sampleFluidCell(t, field, fmt.Sprintf("entity-%d", i), fmt.Sprintf("cell-%d", i))
	}
	var group sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			entityID := fmt.Sprintf("entity-%d", index)
			if _, err := field.Step(entityID); err != nil {
				failures <- fmt.Errorf("Step(%s): %w", entityID, err)
			}
		}(i)
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel step: %v", err)
	}
	for i := 0; i < 6; i++ {
		entityID := fmt.Sprintf("entity-%d", i)
		stored, ok := field.Entity(entityID)
		if !ok || stored.X != 2.0 || stored.Y != 0 {
			t.Fatalf("Entity(%s) = %+v/%v, want x 2", entityID, stored, ok)
		}
	}
	stats := field.Stats()
	if stats.Entities != 6 || stats.Cells != 6 || stats.Steps != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent steps", stats)
	}
}
