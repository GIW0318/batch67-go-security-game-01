package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-control-component-index"
)

func testControlConfig() impl.ControlConfig {
	return impl.ControlConfig{MaxNodes: 16, MaxEdges: 24, ExpireBudget: 4}
}

func newControlIndex(t *testing.T, cfg impl.ControlConfig) *impl.ControlComponentIndex {
	t.Helper()
	return impl.NewControlComponentIndex(cfg)
}

func addControlNode(t *testing.T, index *impl.ControlComponentIndex, nodeID string) impl.ControlNodeView {
	t.Helper()
	view, err := index.AddNode(nodeID)
	if err != nil {
		t.Fatalf("AddNode(%s): %v", nodeID, err)
	}
	return view
}

func addControlEdge(t *testing.T, index *impl.ControlComponentIndex, from, to string) impl.ControlEdgeView {
	t.Helper()
	view, err := index.AddEdge(from, to)
	if err != nil {
		t.Fatalf("AddEdge(%s, %s): %v", from, to, err)
	}
	return view
}

func captureControlNode(t *testing.T, index *impl.ControlComponentIndex, nodeID string) impl.ControlNodeView {
	t.Helper()
	view, err := index.Capture(nodeID)
	if err != nil {
		t.Fatalf("Capture(%s): %v", nodeID, err)
	}
	return view
}

func loseControlNode(t *testing.T, index *impl.ControlComponentIndex, nodeID string) impl.ControlNodeView {
	t.Helper()
	view, err := index.LoseNode(nodeID)
	if err != nil {
		t.Fatalf("LoseNode(%s): %v", nodeID, err)
	}
	return view
}

func componentOfControlNode(t *testing.T, index *impl.ControlComponentIndex, nodeID string) impl.ControlComponentView {
	t.Helper()
	view, err := index.Component(nodeID)
	if err != nil {
		t.Fatalf("Component(%s): %v", nodeID, err)
	}
	return view
}

func controlStats(t *testing.T, index *impl.ControlComponentIndex) impl.ControlStats {
	t.Helper()
	stats, err := index.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	return stats
}

func TestNewControlIndexStartsEmpty(t *testing.T) {
	cfg := testControlConfig()
	index := newControlIndex(t, cfg)
	got, err := index.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	generation, err := index.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", generation)
	}
	revision, err := index.Revision()
	if err != nil {
		t.Fatalf("Revision(): %v", err)
	}
	if revision != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh index", revision)
	}
	stats := controlStats(t, index)
	if stats.Nodes != 0 || stats.Controlled != 0 || stats.Edges != 0 || stats.Components != 0 || stats.Captures != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty index at generation 1", stats)
	}
	nodes, err := index.Nodes()
	if err != nil {
		t.Fatalf("Nodes(): %v", err)
	}
	if len(nodes) != 0 {
		t.Fatalf("Nodes() = %+v, want no nodes", nodes)
	}
	edges, err := index.Edges()
	if err != nil {
		t.Fatalf("Edges(): %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("Edges() = %+v, want no edges", edges)
	}
	if _, ok, err := index.Node("node-a"); err != nil || ok {
		t.Fatalf("Node(node-a) = %v/%v, want an unknown node", ok, err)
	}
	if _, err := index.Controlled("node-a"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Controlled on an unknown node = %v, want ErrNodeUnknown", err)
	}
	if _, err := index.Component("node-a"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Component on an unknown node = %v, want ErrNodeUnknown", err)
	}
	if components, err := index.Components(); err != nil || len(components) != 0 {
		t.Fatalf("Components() = %+v/%v, want no components", components, err)
	}
	if _, err := index.Articulation("node-a"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Articulation on an unknown node = %v, want ErrNodeUnknown", err)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testControlConfig()
	index := newControlIndex(t, cfg)
	wider := cfg
	wider.MaxNodes = 32
	wider.MaxEdges = 64
	wider.ExpireBudget = 8
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	got, err := index.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	generation, err := index.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", generation)
	}
	tighter := wider
	tighter.MaxNodes = 4
	tighter.ExpireBudget = 2
	if err := index.Configure(tighter); err != nil {
		t.Fatalf("Configure tighter: %v", err)
	}
	if got, err := index.Config(); err != nil || got != tighter {
		t.Fatalf("Config() = %+v, %v, want %+v", got, err, tighter)
	}
	if generation, err := index.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() = %d, %v, want 3", generation, err)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testControlConfig()
	index := newControlIndex(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ControlConfig
	}{
		{"zero nodes", impl.ControlConfig{MaxNodes: 0, MaxEdges: 4, ExpireBudget: 2}},
		{"negative edges", impl.ControlConfig{MaxNodes: 4, MaxEdges: -1, ExpireBudget: 2}},
		{"zero budget", impl.ControlConfig{MaxNodes: 4, MaxEdges: 4, ExpireBudget: 0}},
		{"negative budget", impl.ControlConfig{MaxNodes: 4, MaxEdges: 4, ExpireBudget: -2}},
	}
	for _, testCase := range cases {
		if err := index.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got, err := index.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, %v, want %+v", got, err, cfg)
	}
	if generation, err := index.Generation(); err != nil || generation != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, %v, want 1", generation, err)
	}
	wider := cfg
	wider.ExpireBudget = 6
	if err := index.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if generation, err := index.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d, %v, want 2 after one accepted configuration", generation, err)
	}
}

func TestAddNodesEdgesAndCapture(t *testing.T) {
	index := newControlIndex(t, testControlConfig())
	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		view := addControlNode(t, index, nodeID)
		if view.NodeID != nodeID || view.Controlled || view.Edges != 0 {
			t.Fatalf("AddNode(%s) = %+v, want an uncontrolled node without edges", nodeID, view)
		}
	}
	first := addControlEdge(t, index, "node-a", "node-b")
	if first.From != "node-a" || first.To != "node-b" {
		t.Fatalf("AddEdge(node-a, node-b) = %+v, want the edge in ascending order", first)
	}
	second := addControlEdge(t, index, "node-c", "node-b")
	if second.From != "node-b" || second.To != "node-c" {
		t.Fatalf("AddEdge(node-c, node-b) = %+v, want the endpoints in ascending order", second)
	}
	if edge, ok, err := index.Edge("node-b", "node-a"); err != nil || !ok || edge.From != "node-a" || edge.To != "node-b" {
		t.Fatalf("Edge(node-b, node-a) = %+v/%v/%v, want the registered edge", edge, ok, err)
	}
	edges, err := index.Edges()
	if err != nil {
		t.Fatalf("Edges(): %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("Edges() = %+v, want two edges", edges)
	}
	nodeA, ok, err := index.Node("node-a")
	if err != nil || !ok || nodeA.Edges != 1 {
		t.Fatalf("Node(node-a) = %+v/%v/%v, want one incident edge", nodeA, ok, err)
	}
	nodeB, ok, err := index.Node("node-b")
	if err != nil || !ok || nodeB.Edges != 2 {
		t.Fatalf("Node(node-b) = %+v/%v/%v, want two incident edges", nodeB, ok, err)
	}
	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		view := captureControlNode(t, index, nodeID)
		if !view.Controlled {
			t.Fatalf("Capture(%s) = %+v, want a controlled node", nodeID, view)
		}
	}
	controlled, err := index.Controlled("node-b")
	if err != nil {
		t.Fatalf("Controlled(node-b): %v", err)
	}
	if !controlled {
		t.Fatal("Controlled(node-b) = false, want true")
	}
	count, err := index.ControlledCount()
	if err != nil {
		t.Fatalf("ControlledCount(): %v", err)
	}
	if count != 3 {
		t.Fatalf("ControlledCount() = %d, want 3", count)
	}
	nodes, err := index.Nodes()
	if err != nil {
		t.Fatalf("Nodes(): %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("Nodes() = %+v, want three nodes", nodes)
	}
	stats := controlStats(t, index)
	if stats.Nodes != 3 || stats.Controlled != 3 || stats.Edges != 2 || stats.Captures != 3 || stats.Lost != 0 {
		t.Fatalf("Stats() = %+v, want three controlled nodes and two edges", stats)
	}
}

func TestComponentIndexOnCapturedChain(t *testing.T) {
	index := newControlIndex(t, testControlConfig())
	for _, nodeID := range []string{"node-a", "node-b", "node-c", "node-d"} {
		addControlNode(t, index, nodeID)
	}
	addControlEdge(t, index, "node-a", "node-b")
	addControlEdge(t, index, "node-b", "node-c")
	addControlEdge(t, index, "node-c", "node-d")
	for _, nodeID := range []string{"node-a", "node-b", "node-c", "node-d"} {
		captureControlNode(t, index, nodeID)
	}
	first := componentOfControlNode(t, index, "node-a")
	if first.Size != 4 || first.Controlled != 4 || first.Component == 0 {
		t.Fatalf("Component(node-a) = %+v, want one component of four controlled nodes", first)
	}
	third := componentOfControlNode(t, index, "node-c")
	if third.Component != first.Component || third.Size != 4 {
		t.Fatalf("Component(node-c) = %+v, want the same component as node-a", third)
	}
	components, err := index.Components()
	if err != nil {
		t.Fatalf("Components(): %v", err)
	}
	if len(components) != 1 || components[0].Size != 4 || components[0].Component != first.Component {
		t.Fatalf("Components() = %+v, want the single four node component", components)
	}
	nodes, err := index.NodesInComponent(first.Component)
	if err != nil {
		t.Fatalf("NodesInComponent(%d): %v", first.Component, err)
	}
	if len(nodes) != 4 || nodes[0] != "node-a" || nodes[3] != "node-d" {
		t.Fatalf("NodesInComponent(%d) = %+v, want the four nodes in ascending order", first.Component, nodes)
	}
	size, err := index.ComponentSize(first.Component)
	if err != nil {
		t.Fatalf("ComponentSize(%d): %v", first.Component, err)
	}
	if size != 4 {
		t.Fatalf("ComponentSize(%d) = %d, want 4", first.Component, size)
	}
	addControlNode(t, index, "node-e")
	captureControlNode(t, index, "node-e")
	isolated := componentOfControlNode(t, index, "node-e")
	if isolated.Component == first.Component || isolated.Size != 1 {
		t.Fatalf("Component(node-e) = %+v, want an isolated component", isolated)
	}
	components, err = index.Components()
	if err != nil {
		t.Fatalf("Components(): %v", err)
	}
	if len(components) != 2 {
		t.Fatalf("Components() = %+v, want two components", components)
	}
}

func TestArticulationPoints(t *testing.T) {
	index := newControlIndex(t, testControlConfig())
	for _, nodeID := range []string{"node-a", "node-b", "node-c", "node-d"} {
		addControlNode(t, index, nodeID)
	}
	addControlEdge(t, index, "node-a", "node-b")
	addControlEdge(t, index, "node-b", "node-c")
	addControlEdge(t, index, "node-c", "node-d")
	for _, nodeID := range []string{"node-a", "node-b", "node-c", "node-d"} {
		captureControlNode(t, index, nodeID)
	}
	cases := map[string]bool{
		"node-a": false,
		"node-b": true,
		"node-c": true,
		"node-d": false,
	}
	for nodeID, want := range cases {
		got, err := index.Articulation(nodeID)
		if err != nil {
			t.Fatalf("Articulation(%s): %v", nodeID, err)
		}
		if got != want {
			t.Fatalf("Articulation(%s) = %v, want %v", nodeID, got, want)
		}
	}
	addControlNode(t, index, "node-e")
	captureControlNode(t, index, "node-e")
	if got, err := index.Articulation("node-e"); err != nil || got {
		t.Fatalf("Articulation(node-e) = %v/%v, want a single node not to be an articulation point", got, err)
	}
	if stats := controlStats(t, index); stats.Components != 2 {
		t.Fatalf("Stats() = %+v, want two components", stats)
	}
}

func TestLostNodeLifecycle(t *testing.T) {
	index := newControlIndex(t, testControlConfig())
	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		addControlNode(t, index, nodeID)
	}
	addControlEdge(t, index, "node-a", "node-b")
	addControlEdge(t, index, "node-b", "node-c")
	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		captureControlNode(t, index, nodeID)
	}
	lost := loseControlNode(t, index, "node-b")
	if lost.Controlled {
		t.Fatalf("LoseNode(node-b) = %+v, want an uncontrolled node", lost)
	}
	controlled, err := index.Controlled("node-b")
	if err != nil {
		t.Fatalf("Controlled(node-b): %v", err)
	}
	if controlled {
		t.Fatal("Controlled(node-b) = true after the loss")
	}
	count, err := index.ControlledCount()
	if err != nil {
		t.Fatalf("ControlledCount(): %v", err)
	}
	if count != 2 {
		t.Fatalf("ControlledCount() = %d, want 2", count)
	}
	if _, err := index.LoseNode("node-b"); !errors.Is(err, impl.ErrNodeLost) {
		t.Fatalf("repeated LoseNode = %v, want ErrNodeLost", err)
	}
	if _, err := index.RemoveNode("node-a"); !errors.Is(err, impl.ErrNodePresent) {
		t.Fatalf("RemoveNode on a controlled node = %v, want ErrNodePresent", err)
	}
	removed, err := index.RemoveNode("node-b")
	if err != nil {
		t.Fatalf("RemoveNode(node-b): %v", err)
	}
	if removed.NodeID != "node-b" {
		t.Fatalf("RemoveNode(node-b) = %+v, want the removed node", removed)
	}
	if _, ok, err := index.Node("node-b"); err != nil || ok {
		t.Fatalf("Node(node-b) after removal = %v/%v, want it gone", ok, err)
	}
	nodes, err := index.Nodes()
	if err != nil {
		t.Fatalf("Nodes(): %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("Nodes() = %+v, want two nodes", nodes)
	}
	addControlNode(t, index, "node-b")
	if controlled, err := index.Controlled("node-b"); err != nil || controlled {
		t.Fatalf("Controlled(node-b) after re-adding = %v/%v, want an uncontrolled node", controlled, err)
	}
	captureControlNode(t, index, "node-b")
	stats := controlStats(t, index)
	if stats.Nodes != 3 || stats.Controlled != 3 || stats.Lost != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want three controlled nodes, one loss and two rejections", stats)
	}
}

func TestRejectNodeInput(t *testing.T) {
	cfg := testControlConfig()
	index := newControlIndex(t, cfg)
	if _, err := index.AddNode(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddNode with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	addControlNode(t, index, "node-a")
	if _, err := index.AddNode("node-a"); !errors.Is(err, impl.ErrNodeExists) {
		t.Fatalf("duplicate AddNode = %v, want ErrNodeExists", err)
	}
	if _, ok, err := index.Node("node-x"); err != nil || ok {
		t.Fatalf("Node(node-x) = %v/%v, want an unknown node", ok, err)
	}
	if _, err := index.RemoveNode("node-x"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("RemoveNode on an unknown node = %v, want ErrNodeUnknown", err)
	}
	if _, err := index.Capture("node-x"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Capture on an unknown node = %v, want ErrNodeUnknown", err)
	}
	if _, err := index.LoseNode("node-x"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("LoseNode on an unknown node = %v, want ErrNodeUnknown", err)
	}
	addControlNode(t, index, "node-b")
	if _, err := index.RemoveNode("node-b"); err != nil {
		t.Fatalf("RemoveNode on an uncontrolled node: %v", err)
	}
	if stats := controlStats(t, index); stats.Rejected < 5 || stats.Nodes != 1 {
		t.Fatalf("Stats() = %+v, want the rejected operations counted", stats)
	}
}

func TestRejectEdgeInput(t *testing.T) {
	index := newControlIndex(t, testControlConfig())
	addControlNode(t, index, "node-a")
	addControlNode(t, index, "node-b")
	addControlNode(t, index, "node-c")
	if _, err := index.AddEdge("node-a", "node-a"); !errors.Is(err, impl.ErrEdgeSelf) {
		t.Fatalf("AddEdge self = %v, want ErrEdgeSelf", err)
	}
	if _, err := index.AddEdge("node-a", "node-x"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("AddEdge with an unknown endpoint = %v, want ErrNodeUnknown", err)
	}
	addControlEdge(t, index, "node-a", "node-b")
	if _, err := index.AddEdge("node-b", "node-a"); !errors.Is(err, impl.ErrEdgeExists) {
		t.Fatalf("duplicate AddEdge = %v, want ErrEdgeExists", err)
	}
	if _, ok, err := index.Edge("node-a", "node-c"); err != nil || ok {
		t.Fatalf("Edge(node-a, node-c) = %v/%v, want an unknown edge", ok, err)
	}
	if _, err := index.CutEdge("node-a", "node-c"); !errors.Is(err, impl.ErrEdgeUnknown) {
		t.Fatalf("CutEdge on an unknown edge = %v, want ErrEdgeUnknown", err)
	}
	if _, err := index.CutEdge("node-a", "node-x"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("CutEdge with an unknown endpoint = %v, want ErrNodeUnknown", err)
	}
	cut, err := index.CutEdge("node-b", "node-a")
	if err != nil {
		t.Fatalf("CutEdge: %v", err)
	}
	if cut.From != "node-a" || cut.To != "node-b" {
		t.Fatalf("CutEdge = %+v, want the removed edge in ascending order", cut)
	}
	if _, ok, err := index.Edge("node-a", "node-b"); err != nil || ok {
		t.Fatalf("Edge after CutEdge = %v/%v, want the edge gone", ok, err)
	}
	stats := controlStats(t, index)
	if stats.Edges != 0 || stats.Cuts != 1 || stats.Rejected < 5 {
		t.Fatalf("Stats() = %+v, want one cut and the rejected edges counted", stats)
	}
}

func TestRejectCaptureLoseAndComponent(t *testing.T) {
	index := newControlIndex(t, testControlConfig())
	addControlNode(t, index, "node-a")
	addControlNode(t, index, "node-b")
	captureControlNode(t, index, "node-a")
	if _, err := index.Capture("node-a"); !errors.Is(err, impl.ErrNodeControlled) {
		t.Fatalf("repeated Capture = %v, want ErrNodeControlled", err)
	}
	if _, err := index.LoseNode("node-b"); !errors.Is(err, impl.ErrNodeLost) {
		t.Fatalf("LoseNode on an uncontrolled node = %v, want ErrNodeLost", err)
	}
	if _, err := index.Component("node-b"); !errors.Is(err, impl.ErrNodeLost) {
		t.Fatalf("Component on an uncontrolled node = %v, want ErrNodeLost", err)
	}
	if _, err := index.Articulation("node-b"); !errors.Is(err, impl.ErrNodeLost) {
		t.Fatalf("Articulation on an uncontrolled node = %v, want ErrNodeLost", err)
	}
	if _, err := index.Component("node-x"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("Component on an unknown node = %v, want ErrNodeUnknown", err)
	}
	if _, err := index.NodesInComponent(999); !errors.Is(err, impl.ErrComponentUnknown) {
		t.Fatalf("NodesInComponent on an unknown component = %v, want ErrComponentUnknown", err)
	}
	if _, err := index.ComponentSize(999); !errors.Is(err, impl.ErrComponentUnknown) {
		t.Fatalf("ComponentSize on an unknown component = %v, want ErrComponentUnknown", err)
	}
	stats := controlStats(t, index)
	if stats.Nodes != 2 || stats.Controlled != 1 || stats.Rejected < 7 {
		t.Fatalf("Stats() = %+v, want one controlled node and the rejections counted", stats)
	}
}

func TestNodeAndEdgeCapacity(t *testing.T) {
	cfg := testControlConfig()
	cfg.MaxNodes = 3
	cfg.MaxEdges = 2
	index := newControlIndex(t, cfg)
	addControlNode(t, index, "node-a")
	addControlNode(t, index, "node-b")
	addControlNode(t, index, "node-c")
	if _, err := index.AddNode("node-d"); !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("AddNode beyond MaxNodes = %v, want ErrNodeLimit", err)
	}
	addControlEdge(t, index, "node-a", "node-b")
	addControlEdge(t, index, "node-b", "node-c")
	if _, err := index.AddEdge("node-a", "node-c"); !errors.Is(err, impl.ErrEdgeLimit) {
		t.Fatalf("AddEdge beyond MaxEdges = %v, want ErrEdgeLimit", err)
	}
	if _, err := index.RemoveNode("node-b"); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	addControlNode(t, index, "node-d")
	if got := controlStats(t, index); got.Nodes != 3 || got.Edges != 0 || got.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want the node capacity released and two rejections", got)
	}
}

func TestExpireRespectsBudget(t *testing.T) {
	cfg := testControlConfig()
	cfg.ExpireBudget = 2
	index := newControlIndex(t, cfg)
	for _, nodeID := range []string{"node-a", "node-b", "node-c", "node-d", "node-e", "node-f"} {
		addControlNode(t, index, nodeID)
	}
	addControlEdge(t, index, "node-a", "node-b")
	addControlEdge(t, index, "node-b", "node-c")
	addControlEdge(t, index, "node-c", "node-d")
	addControlEdge(t, index, "node-d", "node-e")
	addControlEdge(t, index, "node-e", "node-f")
	for _, nodeID := range []string{"node-a", "node-b", "node-c", "node-d", "node-e", "node-f"} {
		captureControlNode(t, index, nodeID)
	}
	component := componentOfControlNode(t, index, "node-a")
	if component.Size != 6 {
		t.Fatalf("Component(node-a) = %+v, want six controlled nodes", component)
	}
	generation, err := index.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	examined := 0
	for pass := 0; pass < 3; pass++ {
		report, err := index.Expire()
		if err != nil {
			t.Fatalf("Expire pass %d: %v", pass, err)
		}
		if report.Examined < 1 || report.Examined > cfg.ExpireBudget {
			t.Fatalf("Expire pass %d examined %d nodes, want between 1 and %d", pass, report.Examined, cfg.ExpireBudget)
		}
		if report.Rebuilt != 0 {
			t.Fatalf("Expire pass %d rebuilt %d entries, want none", pass, report.Rebuilt)
		}
		if report.BudgetLeft != cfg.ExpireBudget-report.Examined {
			t.Fatalf("Expire pass %d budget left = %d, want %d", pass, report.BudgetLeft, cfg.ExpireBudget-report.Examined)
		}
		if report.Generation != generation {
			t.Fatalf("Expire pass %d generation = %d, want %d", pass, report.Generation, generation)
		}
		if report.Components != 1 {
			t.Fatalf("Expire pass %d components = %d, want 1", pass, report.Components)
		}
		examined += report.Examined
	}
	if examined != 6 {
		t.Fatalf("three expire passes examined %d nodes, want every node once", examined)
	}
	reconcile, err := index.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile(): %v", err)
	}
	if !reconcile.Consistent || reconcile.Nodes != 6 || reconcile.Controlled != 6 || reconcile.Edges != 5 || reconcile.Components != 1 || reconcile.Rewritten != 0 {
		t.Fatalf("Reconcile() = %+v, want a consistent six node index", reconcile)
	}
	if reconcile.Generation != generation {
		t.Fatalf("Reconcile() generation = %d, want %d", reconcile.Generation, generation)
	}
	empty := newControlIndex(t, cfg)
	report, err := empty.Expire()
	if err != nil {
		t.Fatalf("Expire on an empty index: %v", err)
	}
	if report.Examined != 0 || report.Remaining != 0 || report.BudgetLeft != cfg.ExpireBudget || report.Components != 0 {
		t.Fatalf("empty Expire = %+v, want no examined nodes and the whole budget left", report)
	}
	if stats := controlStats(t, index); stats.Expirations != 3 {
		t.Fatalf("Stats() = %+v, want three expire passes", stats)
	}
}

func TestSnapshotRoundTripKeepsComponents(t *testing.T) {
	cfg := testControlConfig()
	index := newControlIndex(t, cfg)
	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		addControlNode(t, index, nodeID)
	}
	addControlEdge(t, index, "node-a", "node-b")
	addControlEdge(t, index, "node-b", "node-c")
	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		captureControlNode(t, index, nodeID)
	}
	before := componentOfControlNode(t, index, "node-a")
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewControlComponentIndex(impl.ControlConfig{MaxNodes: 2, MaxEdges: 2, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got, err := fresh.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after Restore = %+v, %v, want %+v", got, err, cfg)
	}
	nodes, err := fresh.Nodes()
	if err != nil {
		t.Fatalf("Nodes() after Restore: %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("Nodes() after Restore = %+v, want three nodes", nodes)
	}
	edges, err := fresh.Edges()
	if err != nil {
		t.Fatalf("Edges() after Restore: %v", err)
	}
	if len(edges) != 2 {
		t.Fatalf("Edges() after Restore = %+v, want two edges", edges)
	}
	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		controlled, err := fresh.Controlled(nodeID)
		if err != nil {
			t.Fatalf("Controlled(%s) after Restore: %v", nodeID, err)
		}
		if !controlled {
			t.Fatalf("Controlled(%s) after Restore = false, want true", nodeID)
		}
	}
	after := componentOfControlNode(t, fresh, "node-a")
	if after.Component != before.Component || after.Size != 3 {
		t.Fatalf("Component(node-a) after Restore = %+v, want the restored component", after)
	}
	nodesInComponent, err := fresh.NodesInComponent(after.Component)
	if err != nil {
		t.Fatalf("NodesInComponent after Restore: %v", err)
	}
	if len(nodesInComponent) != 3 || nodesInComponent[0] != "node-a" || nodesInComponent[2] != "node-c" {
		t.Fatalf("NodesInComponent after Restore = %+v, want the restored members", nodesInComponent)
	}
	addControlNode(t, fresh, "node-d")
	addControlEdge(t, fresh, "node-c", "node-d")
	captureControlNode(t, fresh, "node-d")
	grown := componentOfControlNode(t, fresh, "node-a")
	if grown.Size != 4 {
		t.Fatalf("Component(node-a) after adding node-d = %+v, want four nodes", grown)
	}
	stats := controlStats(t, fresh)
	if stats.Nodes != 4 || stats.Controlled != 4 || stats.Edges != 3 || stats.Captures != 4 {
		t.Fatalf("Stats() after Restore = %+v, want the restored graph and the new node", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	index := newControlIndex(t, testControlConfig())
	for _, nodeID := range []string{"node-a", "node-b"} {
		addControlNode(t, index, nodeID)
	}
	addControlEdge(t, index, "node-a", "node-b")
	captureControlNode(t, index, "node-a")
	captureControlNode(t, index, "node-b")
	good, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-control-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		nodes, err := index.Nodes()
		if err != nil || len(nodes) != 2 {
			t.Fatalf("Nodes() after rejected payload %d = %+v/%v, want the live nodes", i, nodes, err)
		}
		if component, err := index.Component("node-a"); err != nil || component.Size != 2 {
			t.Fatalf("Component(node-a) after rejected payload %d = %+v/%v, want the live component", i, component, err)
		}
		if generation, err := index.Generation(); err != nil || generation != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d/%v, want 1", i, generation, err)
		}
	}
	addControlNode(t, index, "node-c")
	captureControlNode(t, index, "node-c")
	if component, err := index.Component("node-c"); err != nil || component.Size != 1 {
		t.Fatalf("Component(node-c) after the rejected payloads = %+v/%v, want a new isolated component", component, err)
	}
}

func TestParallelSeparateNodes(t *testing.T) {
	cfg := testControlConfig()
	index := newControlIndex(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(number int) {
			defer wg.Done()
			nodeID := fmt.Sprintf("node-%d", number)
			if _, err := index.AddNode(nodeID); err != nil {
				failures <- fmt.Errorf("AddNode(%s): %w", nodeID, err)
				return
			}
			if _, err := index.Capture(nodeID); err != nil {
				failures <- fmt.Errorf("Capture(%s): %w", nodeID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel node: %v", err)
	}
	for i := 0; i < 6; i++ {
		nodeID := fmt.Sprintf("node-%d", i)
		controlled, err := index.Controlled(nodeID)
		if err != nil {
			t.Fatalf("Controlled(%s): %v", nodeID, err)
		}
		if !controlled {
			t.Fatalf("Controlled(%s) = false, want true", nodeID)
		}
	}
	stats := controlStats(t, index)
	if stats.Nodes != 6 || stats.Controlled != 6 || stats.Captures != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six controlled nodes and no rejections", stats)
	}
	if count, err := index.ControlledCount(); err != nil || count != 6 {
		t.Fatalf("ControlledCount() = %d/%v, want 6", count, err)
	}
}
