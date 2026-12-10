package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-power-grid-load-shed"
)

func testGridConfig() impl.GridConfig {
	return impl.GridConfig{
		MaxNodes:   16,
		MaxLines:   16,
		SealBudget: 4,
	}
}

func newPowerGrid(t *testing.T, cfg impl.GridConfig) *impl.PowerGrid {
	t.Helper()
	return impl.NewPowerGrid(cfg)
}

func addGridNode(t *testing.T, grid *impl.PowerGrid, nodeID string, supply, load, priority int) impl.GridNode {
	t.Helper()
	node, err := grid.AddNode(nodeID, supply, load, priority)
	if err != nil {
		t.Fatalf("AddNode(%s, %d, %d, %d): %v", nodeID, supply, load, priority, err)
	}
	return node
}

func connectGridLine(t *testing.T, grid *impl.PowerGrid, lineID, a, b string) impl.GridLine {
	t.Helper()
	line, err := grid.Connect(lineID, a, b, grid.Generation())
	if err != nil {
		t.Fatalf("Connect(%s, %s, %s): %v", lineID, a, b, err)
	}
	return line
}

func shedGridLoad(t *testing.T, grid *impl.PowerGrid, nodeID string) impl.ShedRecord {
	t.Helper()
	record, err := grid.Shed(nodeID, grid.Generation())
	if err != nil {
		t.Fatalf("Shed(%s): %v", nodeID, err)
	}
	return record
}

func gridStats(t *testing.T, grid *impl.PowerGrid) impl.GridStats {
	t.Helper()
	return grid.Stats()
}

func TestNewGridStartsEmpty(t *testing.T) {
	cfg := testGridConfig()
	grid := newPowerGrid(t, cfg)
	if got := grid.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := grid.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh grid", got)
	}
	if got := grid.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh grid", got)
	}
	if got := grid.Components(); got != 0 {
		t.Fatalf("Components() = %d, want 0", got)
	}
	if got := grid.SealPending(); got != 0 {
		t.Fatalf("SealPending() = %d, want 0", got)
	}
	if got := grid.Nodes(); len(got) != 0 {
		t.Fatalf("Nodes() = %+v, want no nodes", got)
	}
	if got := grid.Lines(); len(got) != 0 {
		t.Fatalf("Lines() = %+v, want no lines", got)
	}
	if got := grid.Islanded(); len(got) != 0 {
		t.Fatalf("Islanded() = %+v, want no islanded nodes", got)
	}
	if got := grid.ShedLog(); len(got) != 0 {
		t.Fatalf("ShedLog() = %+v, want no shed records", got)
	}
	if got := grid.ShedOrder(); len(got) != 0 {
		t.Fatalf("ShedOrder() = %+v, want no loads", got)
	}
	if _, ok := grid.Node("node-a"); ok {
		t.Fatal("Node reported a node that was never registered")
	}
	if _, ok := grid.Line("line-a"); ok {
		t.Fatal("Line reported a line that was never registered")
	}
	if _, ok := grid.Power("node-a"); ok {
		t.Fatal("Power reported a node that was never registered")
	}
	stats := gridStats(t, grid)
	if stats.Nodes != 0 || stats.Lines != 0 || stats.Additions != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty grid at generation 1", stats)
	}
	node := addGridNode(t, grid, "node-a", 100, 0, 0)
	if node.NodeID != "node-a" || node.Supply != 100 || node.Load != 0 || node.Shed {
		t.Fatalf("AddNode = %+v, want a fresh source node", node)
	}
	if got := grid.Generation(); got != 1 {
		t.Fatalf("Generation() after AddNode = %d, want 1", got)
	}
	if got := grid.Revision(); got != 1 {
		t.Fatalf("Revision() after AddNode = %d, want 1", got)
	}
	stored, ok := grid.Node("node-a")
	if !ok || stored.Supply != 100 || stored.Generation != 1 || len(stored.Lines) != 0 {
		t.Fatalf("Node(node-a) = %+v/%v, want the registered source", stored, ok)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	addGridNode(t, grid, "node-a", 100, 0, 0)
	addGridNode(t, grid, "node-b", 0, 40, 1)
	addGridNode(t, grid, "node-c", 0, 10, 2)
	wider := impl.GridConfig{MaxNodes: 24, MaxLines: 20, SealBudget: 8}
	if err := grid.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := grid.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := grid.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := grid.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4 after three registrations and one configuration", got)
	}
	if got := grid.Nodes(); len(got) != 3 {
		t.Fatalf("Nodes() = %+v, want the three nodes preserved", got)
	}
	narrow := wider
	narrow.MaxNodes = 1
	narrow.MaxLines = 1
	narrow.SealBudget = 2
	if err := grid.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := grid.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := grid.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	if _, err := grid.AddNode("node-d", 0, 10, 3); !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("AddNode beyond the narrowed node bound = %v, want ErrNodeLimit", err)
	}
	if got := grid.Nodes(); len(got) != 3 {
		t.Fatalf("Nodes() = %+v, want the three accepted nodes", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testGridConfig()
	grid := newPowerGrid(t, cfg)
	cases := []struct {
		name string
		cfg  impl.GridConfig
	}{
		{"zero nodes", impl.GridConfig{MaxNodes: 0, MaxLines: 4, SealBudget: 2}},
		{"negative lines", impl.GridConfig{MaxNodes: 4, MaxLines: -1, SealBudget: 2}},
		{"zero budget", impl.GridConfig{MaxNodes: 4, MaxLines: 4, SealBudget: 0}},
		{"negative budget", impl.GridConfig{MaxNodes: 4, MaxLines: 4, SealBudget: -3}},
	}
	for _, testCase := range cases {
		if err := grid.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := grid.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := grid.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.SealBudget = 8
	if err := grid.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := grid.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := grid.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAddNodesAndConnectLines(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	first := addGridNode(t, grid, "node-a", 100, 0, 0)
	if first.Supply != 100 || first.Load != 0 || first.Priority != 0 || first.Shed || first.Generation != 1 {
		t.Fatalf("AddNode(node-a) = %+v, want a source at generation 1", first)
	}
	addGridNode(t, grid, "node-b", 0, 50, 2)
	addGridNode(t, grid, "node-c", 0, 30, 1)
	addGridNode(t, grid, "node-d", 0, 10, 3)
	if got := grid.Nodes(); len(got) != 4 || got[0].NodeID != "node-a" || got[1].NodeID != "node-b" || got[2].NodeID != "node-c" || got[3].NodeID != "node-d" {
		t.Fatalf("Nodes() = %+v, want ascending identifiers", got)
	}
	if got := grid.Generation(); got != 1 {
		t.Fatalf("Generation() after registrations = %d, want 1", got)
	}
	lineOne := connectGridLine(t, grid, "line-1", "node-a", "node-b")
	if lineOne.LineID != "line-1" || lineOne.A != "node-a" || lineOne.B != "node-b" || lineOne.Generation != 1 {
		t.Fatalf("Connect = %+v, want the first line at generation 1", lineOne)
	}
	connectGridLine(t, grid, "line-2", "node-b", "node-c")
	if got := grid.Generation(); got != 3 {
		t.Fatalf("Generation() after two lines = %d, want 3", got)
	}
	if got := grid.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after four nodes and two lines", got)
	}
	if got := grid.Lines(); len(got) != 2 || got[0].LineID != "line-1" || got[1].LineID != "line-2" {
		t.Fatalf("Lines() = %+v, want the two ascending lines", got)
	}
	middle, ok := grid.Node("node-b")
	if !ok || len(middle.Lines) != 2 || middle.Lines[0] != "line-1" || middle.Lines[1] != "line-2" {
		t.Fatalf("Node(node-b) = %+v/%v, want both incident lines ", middle, ok)
	}
	endpoint, ok := grid.Node("node-a")
	if !ok || len(endpoint.Lines) != 1 || endpoint.Lines[0] != "line-1" {
		t.Fatalf("Node(node-a) = %+v/%v, want line-1", endpoint, ok)
	}
	if got := grid.Components(); got != 2 {
		t.Fatalf("Components() = %d, want the chain and the lone load", got)
	}
	if got := grid.Islanded(); len(got) != 1 || got[0] != "node-d" {
		t.Fatalf("Islanded() = %+v, want node-d", got)
	}
	stats := gridStats(t, grid)
	if stats.Nodes != 4 || stats.Lines != 2 || stats.Sources != 1 || stats.Loads != 3 || stats.Components != 2 || stats.Islanded != 1 {
		t.Fatalf("Stats() = %+v, want four nodes, two lines and one islanded node", stats)
	}
}

func TestPowerFollowsComponents(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	addGridNode(t, grid, "source-a", 100, 0, 0)
	addGridNode(t, grid, "load-a", 0, 60, 2)
	addGridNode(t, grid, "load-b", 0, 50, 1)
	addGridNode(t, grid, "load-c", 0, 20, 3)
	addGridNode(t, grid, "source-b", 40, 0, 0)
	addGridNode(t, grid, "load-d", 0, 30, 1)
	connectGridLine(t, grid, "line-1", "source-a", "load-a")
	connectGridLine(t, grid, "line-2", "load-a", "load-b")
	connectGridLine(t, grid, "line-3", "source-b", "load-d")
	overloaded, ok := grid.Power("load-a")
	if !ok || overloaded.Powered || overloaded.Supplied != 100 || overloaded.Loaded != 110 || overloaded.Deficit != 10 {
		t.Fatalf("Power(load-a) = %+v/%v, want an overloaded component", overloaded, ok)
	}
	sourceA, ok := grid.Power("source-a")
	if !ok || sourceA.Powered || sourceA.Component != overloaded.Component {
		t.Fatalf("Power(source-a) = %+v/%v, want the same overloaded component", sourceA, ok)
	}
	healthy, ok := grid.Power("load-d")
	if !ok || !healthy.Powered || healthy.Supplied != 40 || healthy.Loaded != 30 || healthy.Deficit != 0 {
		t.Fatalf("Power(load-d) = %+v/%v, want a powered component", healthy, ok)
	}
	sourceB, ok := grid.Power("source-b")
	if !ok || !sourceB.Powered || sourceB.Component != healthy.Component {
		t.Fatalf("Power(source-b) = %+v/%v, want the same powered component", sourceB, ok)
	}
	island, ok := grid.Power("load-c")
	if !ok || island.Powered || island.Supplied != 0 || island.Loaded != 20 || island.Deficit != 0 {
		t.Fatalf("Power(load-c) = %+v/%v, want an islanded load", island, ok)
	}
	if island.Component == overloaded.Component || island.Component == healthy.Component {
		t.Fatalf("Power(load-c) component = %d, want its own component", island.Component)
	}
	if got := grid.Components(); got != 3 {
		t.Fatalf("Components() = %d, want 3", got)
	}
	if got := grid.Islanded(); len(got) != 1 || got[0] != "load-c" {
		t.Fatalf("Islanded() = %+v, want load-c", got)
	}
}

func TestShedRelievesOverload(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	addGridNode(t, grid, "source-a", 100, 0, 0)
	addGridNode(t, grid, "load-a", 0, 60, 5)
	addGridNode(t, grid, "load-b", 0, 50, 1)
	connectGridLine(t, grid, "line-1", "source-a", "load-a")
	connectGridLine(t, grid, "line-2", "source-a", "load-b")
	if got := grid.ShedOrder(); len(got) != 2 || got[0] != "load-b" || got[1] != "load-a" {
		t.Fatalf("ShedOrder() = %+v, want load-b before load-a", got)
	}
	if _, err := grid.Shed("load-a", grid.Generation()); !errors.Is(err, impl.ErrShedOrder) {
		t.Fatalf("Shed(load-a) = %v, want ErrShedOrder", err)
	}
	record := shedGridLoad(t, grid, "load-b")
	if record.NodeID != "load-b" || record.Load != 50 || record.Priority != 1 {
		t.Fatalf("Shed(load-b) = %+v, want the 50 unit load", record)
	}
	if got := grid.ShedLog(); len(got) != 1 || got[0].NodeID != "load-b" {
		t.Fatalf("ShedLog() = %+v, want load-b", got)
	}
	served, ok := grid.Power("load-a")
	if !ok || !served.Powered || served.Loaded != 60 || served.Deficit != 0 {
		t.Fatalf("Power(load-a) after shedding = %+v/%v, want the remaining load served", served, ok)
	}
	shed, ok := grid.Power("load-b")
	if !ok || shed.Powered {
		t.Fatalf("Power(load-b) = %+v/%v, want a shed load", shed, ok)
	}
	if _, err := grid.Shed("load-b", grid.Generation()); !errors.Is(err, impl.ErrAlreadyShed) {
		t.Fatalf("repeated Shed(load-b) = %v, want ErrAlreadyShed", err)
	}
	if _, err := grid.Shed("load-a", grid.Generation()); !errors.Is(err, impl.ErrNoOverload) {
		t.Fatalf("Shed(load-a) without an overload = %v, want ErrNoOverload", err)
	}
	restored, err := grid.Unshed("load-b", grid.Generation())
	if err != nil {
		t.Fatalf("Unshed: %v", err)
	}
	if restored.NodeID != "load-b" || restored.Shed {
		t.Fatalf("Unshed(load-b) = %+v, want the load back in the component", restored)
	}
	overloaded, ok := grid.Power("load-a")
	if !ok || overloaded.Powered {
		t.Fatalf("Power(load-a) after unshed = %+v/%v, want the overload back", overloaded, ok)
	}
	if _, err := grid.Unshed("load-b", grid.Generation()); !errors.Is(err, impl.ErrNotShed) {
		t.Fatalf("repeated Unshed(load-b) = %v, want ErrNotShed", err)
	}
	stats := gridStats(t, grid)
	if stats.Sheds != 1 || stats.Unsheds != 1 || stats.Rejected != 4 || stats.Shed != 0 {
		t.Fatalf("Stats() = %+v, want one shed, one unshed and four rejections", stats)
	}
	if got := grid.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7 after three nodes, two lines, one shed and one unshed", got)
	}
}

func TestRerouteCommitsAtomically(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	addGridNode(t, grid, "source-a", 100, 0, 0)
	addGridNode(t, grid, "load-a", 0, 40, 1)
	addGridNode(t, grid, "source-b", 60, 0, 0)
	addGridNode(t, grid, "load-b", 0, 30, 2)
	connectGridLine(t, grid, "line-1", "source-a", "load-a")
	connectGridLine(t, grid, "line-2", "load-a", "source-b")
	connectGridLine(t, grid, "line-3", "source-b", "load-b")
	plan, err := grid.StageReroute(
		[]impl.GridLine{{LineID: "line-4", A: "load-b", B: "source-a"}},
		[]impl.GridLine{{LineID: "line-3", A: "source-b", B: "load-b"}},
		grid.Generation(),
	)
	if err != nil {
		t.Fatalf("StageReroute: %v", err)
	}
	if plan.Added != 1 || plan.Dropped != 1 || plan.Generation != 4 {
		t.Fatalf("StageReroute = %+v, want one add and one drop at generation 4", plan)
	}
	report, err := grid.CommitReroute(plan)
	if err != nil {
		t.Fatalf("CommitReroute: %v", err)
	}
	if report.Added != 1 || report.Dropped != 1 || report.Nodes != 4 || report.Components != 1 || report.Generation != 5 || report.Revision != 8 {
		t.Fatalf("CommitReroute = %+v, want one add, one drop, one component and revision 8", report)
	}
	if _, ok := grid.Line("line-3"); ok {
		t.Fatal("Line(line-3) after commit reported a dropped line")
	}
	lines := grid.Lines()
	if len(lines) != 3 || lines[0].LineID != "line-1" || lines[1].LineID != "line-2" || lines[2].LineID != "line-4" {
		t.Fatalf("Lines() = %+v, want line-1, line-2 and line-4", lines)
	}
	loadB, ok := grid.Node("load-b")
	if !ok || len(loadB.Lines) != 1 || loadB.Lines[0] != "line-4" {
		t.Fatalf("Node(load-b) = %+v/%v, want only line-4", loadB, ok)
	}
	if err := grid.AbortReroute(plan); !errors.Is(err, impl.ErrRerouteDone) {
		t.Fatalf("AbortReroute after commit = %v, want ErrRerouteDone", err)
	}
	second, err := grid.StageReroute(nil, []impl.GridLine{{LineID: "line-4", A: "load-b", B: "source-a"}}, grid.Generation())
	if err != nil {
		t.Fatalf("StageReroute second: %v", err)
	}
	if err := grid.AbortReroute(second); err != nil {
		t.Fatalf("AbortReroute: %v", err)
	}
	if _, err := grid.CommitReroute(second); !errors.Is(err, impl.ErrRerouteUnknown) {
		t.Fatalf("CommitReroute after abort = %v, want ErrRerouteUnknown", err)
	}
	powered, ok := grid.Power("load-a")
	if !ok || !powered.Powered || powered.Supplied != 160 || powered.Loaded != 70 {
		t.Fatalf("Power(load-a) = %+v/%v, want the rerouted component powered", powered, ok)
	}
}

func TestShedRejectsInvalidNodes(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	addGridNode(t, grid, "source-a", 100, 0, 0)
	addGridNode(t, grid, "load-a", 0, 60, 1)
	addGridNode(t, grid, "load-b", 0, 50, 2)
	addGridNode(t, grid, "load-c", 0, 10, 1)
	connectGridLine(t, grid, "line-1", "source-a", "load-a")
	connectGridLine(t, grid, "line-2", "source-a", "load-b")
	if _, err := grid.Shed("", grid.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Shed with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := grid.Shed("load-x", grid.Generation()); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Shed on an unknown node = %v, want ErrNodeUnknown", err)
	}
	if _, err := grid.Shed("source-a", grid.Generation()); !errors.Is(err, impl.ErrNodeKind) {
		t.Fatalf("Shed on a source = %v, want ErrNodeKind", err)
	}
	if _, err := grid.Shed("load-c", grid.Generation()); !errors.Is(err, impl.ErrIslanded) {
		t.Fatalf("Shed on an islanded load = %v, want ErrIslanded", err)
	}
	if _, err := grid.Shed("load-b", grid.Generation()); !errors.Is(err, impl.ErrShedOrder) {
		t.Fatalf("Shed on the later load = %v, want ErrShedOrder", err)
	}
	stale := grid.Generation()
	connectGridLine(t, grid, "line-3", "source-a", "load-c")
	if _, err := grid.Shed("load-a", stale); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Shed with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if got := grid.ShedLog(); len(got) != 0 {
		t.Fatalf("ShedLog() = %+v, want no accepted shed", got)
	}
	stats := gridStats(t, grid)
	if stats.Sheds != 0 || stats.Rejected != 6 || stats.Shed != 0 {
		t.Fatalf("Stats() = %+v, want six rejections and no shed", stats)
	}
}

func TestConnectRejectsInvalidLines(t *testing.T) {
	cfg := testGridConfig()
	cfg.MaxLines = 2
	grid := newPowerGrid(t, cfg)
	addGridNode(t, grid, "node-a", 100, 0, 0)
	addGridNode(t, grid, "node-b", 0, 40, 1)
	addGridNode(t, grid, "node-c", 0, 20, 2)
	if _, err := grid.Connect("", "node-a", "node-b", grid.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Connect with an empty line = %v, want ErrInvalidArgument", err)
	}
	if _, err := grid.Connect("line-1", "node-a", "node-a", grid.Generation()); !errors.Is(err, impl.ErrLineEndpoints) {
		t.Fatalf("Connect a node to itself = %v, want ErrLineEndpoints", err)
	}
	if _, err := grid.Connect("line-1", "node-a", "node-x", grid.Generation()); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Connect an unknown node = %v, want ErrNodeUnknown", err)
	}
	connectGridLine(t, grid, "line-1", "node-a", "node-b")
	if _, err := grid.Connect("line-1", "node-b", "node-c", grid.Generation()); !errors.Is(err, impl.ErrLineExists) {
		t.Fatalf("Connect with a used line identifier = %v, want ErrLineExists", err)
	}
	if _, err := grid.Connect("line-2", "node-b", "node-a", grid.Generation()); !errors.Is(err, impl.ErrLinePair) {
		t.Fatalf("Connect an already connected pair = %v, want ErrLinePair", err)
	}
	if _, err := grid.Connect("line-4", "node-a", "node-c", 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Connect with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := grid.Connect("line-2", "node-a", "node-c", grid.Generation()); err != nil {
		t.Fatalf("Connect within the line budget: %v", err)
	}
	if _, err := grid.Connect("line-3", "node-b", "node-c", grid.Generation()); !errors.Is(err, impl.ErrLineLimit) {
		t.Fatalf("Connect beyond the line budget = %v, want ErrLineLimit", err)
	}
	if got := grid.Lines(); len(got) != 2 {
		t.Fatalf("Lines() = %+v, want the two accepted lines", got)
	}
	stats := gridStats(t, grid)
	if stats.Lines != 2 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want two lines and seven rejections", stats)
	}
}

func TestStageRerouteRejectsBadPlan(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	addGridNode(t, grid, "node-a", 100, 0, 0)
	addGridNode(t, grid, "node-b", 0, 40, 1)
	addGridNode(t, grid, "node-c", 0, 20, 2)
	connectGridLine(t, grid, "line-1", "node-a", "node-b")
	if _, err := grid.StageReroute(
		[]impl.GridLine{{LineID: "line-2", A: "node-a", B: "node-x"}},
		nil,
		grid.Generation(),
	); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Stage with an unknown endpoint = %v, want ErrNodeUnknown", err)
	}
	if _, err := grid.StageReroute(nil, []impl.GridLine{{LineID: "line-x", A: "node-a", B: "node-b"}}, grid.Generation()); !errors.Is(err, impl.ErrLineUnknown) {
		t.Fatalf("Stage dropping an unknown line = %v, want ErrLineUnknown", err)
	}
	if _, err := grid.StageReroute([]impl.GridLine{{LineID: "line-2", A: "node-b", B: "node-a"}}, nil, grid.Generation()); !errors.Is(err, impl.ErrLinePair) {
		t.Fatalf("Stage adding an existing pair = %v, want ErrLinePair", err)
	}
	if _, err := grid.StageReroute(
		[]impl.GridLine{
			{LineID: "line-2", A: "node-a", B: "node-c"},
			{LineID: "line-3", A: "node-c", B: "node-a"},
		},
		nil,
		grid.Generation(),
	); !errors.Is(err, impl.ErrLinePair) {
		t.Fatalf("Stage adding the same pair twice = %v, want ErrLinePair", err)
	}
	if _, err := grid.StageReroute([]impl.GridLine{{LineID: "", A: "node-a", B: "node-c"}}, nil, grid.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Stage with an empty line identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := grid.StageReroute([]impl.GridLine{{LineID: "line-2", A: "node-a", B: "node-c"}}, nil, 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Stage with a stale generation = %v, want ErrStaleGeneration", err)
	}
	plan, err := grid.StageReroute([]impl.GridLine{{LineID: "line-2", A: "node-a", B: "node-c"}}, nil, grid.Generation())
	if err != nil {
		t.Fatalf("StageReroute: %v", err)
	}
	if got := grid.Generation(); got != 2 {
		t.Fatalf("Generation() after staging = %d, want 2", got)
	}
	if got := grid.Revision(); got != 4 {
		t.Fatalf("Revision() after staging = %d, want 4", got)
	}
	if err := grid.AbortReroute(plan); err != nil {
		t.Fatalf("AbortReroute: %v", err)
	}
	if _, err := grid.CommitReroute(plan); !errors.Is(err, impl.ErrRerouteUnknown) {
		t.Fatalf("CommitReroute after abort = %v, want ErrRerouteUnknown", err)
	}
	if got := grid.Lines(); len(got) != 1 {
		t.Fatalf("Lines() = %+v, want the original line only", got)
	}
	stats := gridStats(t, grid)
	if stats.Reroutes != 0 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want seven rejections and no reroute", stats)
	}
}

func TestNodeAndLineCapacity(t *testing.T) {
	cfg := testGridConfig()
	cfg.MaxNodes = 3
	cfg.MaxLines = 2
	grid := newPowerGrid(t, cfg)
	addGridNode(t, grid, "node-a", 100, 0, 0)
	addGridNode(t, grid, "node-b", 0, 40, 1)
	addGridNode(t, grid, "node-c", 0, 20, 2)
	if _, err := grid.AddNode("node-d", 0, 10, 3); !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("AddNode beyond the node bound = %v, want ErrNodeLimit", err)
	}
	connectGridLine(t, grid, "line-1", "node-a", "node-b")
	connectGridLine(t, grid, "line-2", "node-a", "node-c")
	if _, err := grid.Connect("line-3", "node-b", "node-c", grid.Generation()); !errors.Is(err, impl.ErrLineLimit) {
		t.Fatalf("Connect beyond the line bound = %v, want ErrLineLimit", err)
	}
	if _, err := grid.RemoveNode("node-c", grid.Generation()); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	if got := grid.Lines(); len(got) != 1 {
		t.Fatalf("Lines() after removing node-c = %+v, want only line-1", got)
	}
	addGridNode(t, grid, "node-d", 0, 10, 3)
	if _, err := grid.Connect("line-3", "node-b", "node-d", grid.Generation()); err != nil {
		t.Fatalf("Connect after freeing a line: %v", err)
	}
	if got := grid.Nodes(); len(got) != 3 {
		t.Fatalf("Nodes() = %+v, want three nodes after the replacement", got)
	}
	if got := grid.Lines(); len(got) != 2 {
		t.Fatalf("Lines() = %+v, want two lines after the replacement", got)
	}
	stats := gridStats(t, grid)
	if stats.Nodes != 3 || stats.Lines != 2 || stats.Additions != 4 || stats.Connections != 3 || stats.Disconnections != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want four registrations, three lines and two rejections", stats)
	}
}

func TestSealRespectsBudget(t *testing.T) {
	cfg := testGridConfig()
	cfg.MaxNodes = 40
	cfg.SealBudget = 4
	grid := newPowerGrid(t, cfg)
	for i := 0; i < 24; i++ {
		addGridNode(t, grid, fmt.Sprintf("node-%02d", i), 10+i, 0, 0)
	}
	if got := grid.SealPending(); got != 24 {
		t.Fatalf("SealPending() = %d, want 24", got)
	}
	examined := 0
	passes := 0
	for grid.SealPending() > 0 && passes < 10 {
		report, err := grid.Seal()
		if err != nil {
			t.Fatalf("Seal pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SealBudget {
			t.Fatalf("Seal pass %d examined %d nodes, want between 1 and %d", passes, report.Examined, cfg.SealBudget)
		}
		if report.BudgetLeft != cfg.SealBudget-report.Examined {
			t.Fatalf("Seal pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.SealBudget-report.Examined)
		}
		if report.Remaining != grid.SealPending() {
			t.Fatalf("Seal pass %d remaining = %d, want %d", passes, report.Remaining, grid.SealPending())
		}
		if report.Generation != 1 {
			t.Fatalf("Seal pass %d generation = %d, want 1", passes, report.Generation)
		}
		examined += report.Examined
		passes++
	}
	if examined != 24 || passes != 6 || grid.SealPending() != 0 {
		t.Fatalf("sealed %d nodes over %d passes with %d pending, want 24 over 6 with none pending", examined, passes, grid.SealPending())
	}
	if got := grid.Generation(); got != 1 {
		t.Fatalf("Generation() after sealing = %d, want 1", got)
	}
	if got := grid.Revision(); got != 24 {
		t.Fatalf("Revision() after sealing = %d, want 24", got)
	}
	stats := gridStats(t, grid)
	if stats.Seals != 6 || stats.Nodes != 24 {
		t.Fatalf("Stats() = %+v, want six seal passes over 24 nodes", stats)
	}
	empty, err := grid.Seal()
	if err != nil {
		t.Fatalf("empty Seal: %v", err)
	}
	if empty.Examined != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.SealBudget {
		t.Fatalf("empty Seal = %+v, want no work", empty)
	}
}

func TestSnapshotRoundTripKeepsGrid(t *testing.T) {
	cfg := testGridConfig()
	grid := newPowerGrid(t, cfg)
	addGridNode(t, grid, "source-a", 100, 0, 0)
	addGridNode(t, grid, "load-a", 0, 80, 5)
	addGridNode(t, grid, "load-b", 0, 90, 1)
	connectGridLine(t, grid, "line-1", "source-a", "load-a")
	connectGridLine(t, grid, "line-2", "load-a", "load-b")
	shedGridLoad(t, grid, "load-b")
	if got := grid.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	data, err := grid.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPowerGrid(impl.GridConfig{MaxNodes: 2, MaxLines: 2, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 6 {
		t.Fatalf("Revision() after restore = %d, want 6", got)
	}
	if got := fresh.Nodes(); len(got) != 3 || got[0].NodeID != "load-a" || got[1].NodeID != "load-b" || got[2].NodeID != "source-a" {
		t.Fatalf("Nodes() after restore = %+v, want the three ascending nodes", got)
	}
	if got := fresh.Lines(); len(got) != 2 || got[0].LineID != "line-1" || got[1].LineID != "line-2" {
		t.Fatalf("Lines() after restore = %+v, want the two lines", got)
	}
	if got := fresh.ShedLog(); len(got) != 1 || got[0].NodeID != "load-b" || got[0].Load != 90 {
		t.Fatalf("ShedLog() after restore = %+v, want load-b", got)
	}
	served, ok := fresh.Power("load-a")
	if !ok || !served.Powered || served.Supplied != 100 || served.Loaded != 80 || served.Deficit != 0 {
		t.Fatalf("Power(load-a) after restore = %+v/%v, want the shed component", served, ok)
	}
	shed, ok := fresh.Power("load-b")
	if !ok || shed.Powered {
		t.Fatalf("Power(load-b) after restore = %+v/%v, want the shed load", shed, ok)
	}
	if got := fresh.SealPending(); got != 0 {
		t.Fatalf("SealPending() after restore = %d, want 0", got)
	}
	if _, err := fresh.Unshed("load-b", fresh.Generation()); err != nil {
		t.Fatalf("Unshed after restore: %v", err)
	}
	if _, err := fresh.Shed("load-b", fresh.Generation()); err != nil {
		t.Fatalf("Shed after restore: %v", err)
	}
	stats := fresh.Stats()
	if stats.Nodes != 3 || stats.Lines != 2 || stats.Sheds != 2 || stats.Unsheds != 1 || stats.Shed != 1 {
		t.Fatalf("Stats() after restore = %+v, want the restored grid with two sheds and one unshed", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	grid := newPowerGrid(t, testGridConfig())
	addGridNode(t, grid, "source-a", 100, 0, 0)
	addGridNode(t, grid, "load-a", 0, 40, 1)
	connectGridLine(t, grid, "line-1", "source-a", "load-a")
	good, err := grid.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-power-grid-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := grid.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := grid.Nodes(); len(got) != 2 {
			t.Fatalf("Nodes() after rejected payload %d = %+v, want the live nodes", i, got)
		}
		if got := grid.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := grid.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
	}
	next := addGridNode(t, grid, "load-b", 0, 10, 2)
	if next.NodeID != "load-b" || next.Load != 10 {
		t.Fatalf("AddNode after rejected payloads = %+v, want a fresh load", next)
	}
	stats := gridStats(t, grid)
	if stats.Nodes != 3 || stats.Rejected != 0 || stats.Additions != 3 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live grid untouched", stats)
	}
}

func TestParallelShedSeparateComponents(t *testing.T) {
	cfg := testGridConfig()
	cfg.MaxNodes = 24
	cfg.MaxLines = 12
	grid := newPowerGrid(t, cfg)
	for i := 0; i < 6; i++ {
		sourceID := fmt.Sprintf("source-%d", i)
		loadID := fmt.Sprintf("load-%d", i)
		addGridNode(t, grid, sourceID, 100, 0, 0)
		addGridNode(t, grid, loadID, 0, 120, 1)
		connectGridLine(t, grid, fmt.Sprintf("line-%d", i), sourceID, loadID)
	}
	generation := grid.Generation()
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			loadID := fmt.Sprintf("load-%d", index)
			if _, err := grid.Shed(loadID, generation); err != nil {
				failures <- fmt.Errorf("Shed(%s): %w", loadID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel shed: %v", err)
	}
	if got := grid.ShedLog(); len(got) != 6 {
		t.Fatalf("ShedLog() = %+v, want six sheds", got)
	}
	stats := gridStats(t, grid)
	if stats.Sheds != 6 || stats.Rejected != 0 || stats.Shed != 6 {
		t.Fatalf("Stats() = %+v, want six accepted sheds", stats)
	}
	if got := grid.Revision(); got != 24 {
		t.Fatalf("Revision() = %d, want 24 after eighteen registrations and six sheds", got)
	}
	for i := 0; i < 6; i++ {
		view, ok := grid.Power(fmt.Sprintf("load-%d", i))
		if !ok || view.Powered || view.Loaded != 0 {
			t.Fatalf("Power(load-%d) = %+v/%v, want the component served after shedding", i, view, ok)
		}
	}
}
