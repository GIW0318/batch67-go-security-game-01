package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-behavior-blackboard-scope"
)

func testBlackboardConfig() impl.BlackboardConfig {
	return impl.BlackboardConfig{MaxAgents: 8, MaxScopes: 4, MaxKeys: 8, SweepBudget: 4}
}

func newBlackboard(t *testing.T, cfg impl.BlackboardConfig) *impl.BehaviorScopeBoard {
	t.Helper()
	return impl.NewBehaviorScopeBoard(cfg)
}

func spawnBlackboardAgent(t *testing.T, board *impl.BehaviorScopeBoard, agentID string) impl.AgentHandle {
	t.Helper()
	handle, err := board.SpawnAgent(agentID)
	if err != nil {
		t.Fatalf("SpawnAgent(%s): %v", agentID, err)
	}
	return handle
}

func enterBlackboardNode(t *testing.T, board *impl.BehaviorScopeBoard, handle impl.AgentHandle, nodeID, parentNodeID string) impl.ScopeView {
	t.Helper()
	view, err := board.EnterNode(handle, nodeID, parentNodeID)
	if err != nil {
		t.Fatalf("EnterNode(%s, %s): %v", nodeID, parentNodeID, err)
	}
	return view
}

func setBlackboardLocal(t *testing.T, board *impl.BehaviorScopeBoard, handle impl.AgentHandle, nodeID, key, value string) impl.EntryView {
	t.Helper()
	view, err := board.SetLocal(handle, nodeID, key, value)
	if err != nil {
		t.Fatalf("SetLocal(%s, %s, %s): %v", nodeID, key, value, err)
	}
	return view
}

func setBlackboardNearest(t *testing.T, board *impl.BehaviorScopeBoard, handle impl.AgentHandle, nodeID, key, value string) impl.EntryView {
	t.Helper()
	view, err := board.SetNearest(handle, nodeID, key, value)
	if err != nil {
		t.Fatalf("SetNearest(%s, %s, %s): %v", nodeID, key, value, err)
	}
	return view
}

func getBlackboardKey(t *testing.T, board *impl.BehaviorScopeBoard, handle impl.AgentHandle, nodeID, key string) impl.EntryView {
	t.Helper()
	view, ok, err := board.GetBB(handle, nodeID, key)
	if err != nil {
		t.Fatalf("GetBB(%s, %s): %v", nodeID, key, err)
	}
	if !ok {
		t.Fatalf("GetBB(%s, %s) missed the key", nodeID, key)
	}
	return view
}

func blackboardStats(t *testing.T, board *impl.BehaviorScopeBoard) impl.BlackboardStats {
	t.Helper()
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	return stats
}

func TestNewBlackboardStartsEmpty(t *testing.T) {
	cfg := testBlackboardConfig()
	board := newBlackboard(t, cfg)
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
	stats := blackboardStats(t, board)
	if stats.Agents != 0 || stats.Scopes != 0 || stats.Keys != 0 || stats.Spawns != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	agents, err := board.Agents()
	if err != nil {
		t.Fatalf("Agents(): %v", err)
	}
	if len(agents) != 0 {
		t.Fatalf("Agents() = %+v, want no agents", agents)
	}
	if _, ok, err := board.Agent("agent-a"); err != nil || ok {
		t.Fatalf("Agent(agent-a) = %v/%v, want an unknown agent", ok, err)
	}
	if _, err := board.AgentGeneration("agent-a"); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("AgentGeneration on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	unknown := impl.AgentHandle{AgentID: "agent-a", Generation: 1}
	if _, err := board.Scopes(unknown); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("Scopes on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	if _, ok, err := board.Root(unknown); !errors.Is(err, impl.ErrAgentUnknown) || ok {
		t.Fatalf("Root on an unknown agent = %v/%v, want ErrAgentUnknown", ok, err)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testBlackboardConfig()
	board := newBlackboard(t, cfg)
	wider := cfg
	wider.MaxAgents = 16
	wider.MaxScopes = 8
	wider.MaxKeys = 16
	wider.SweepBudget = 6
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	got, err := board.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	generation, err := board.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", generation)
	}
	tighter := wider
	tighter.MaxScopes = 2
	if err := board.Configure(tighter); err != nil {
		t.Fatalf("Configure tighter: %v", err)
	}
	if got, err := board.Config(); err != nil || got != tighter {
		t.Fatalf("Config() = %+v, %v, want %+v", got, err, tighter)
	}
	if generation, err := board.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() = %d, %v, want 3", generation, err)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBlackboardConfig()
	board := newBlackboard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BlackboardConfig
	}{
		{"zero agents", impl.BlackboardConfig{MaxAgents: 0, MaxScopes: 2, MaxKeys: 2, SweepBudget: 2}},
		{"negative scopes", impl.BlackboardConfig{MaxAgents: 2, MaxScopes: -1, MaxKeys: 2, SweepBudget: 2}},
		{"zero keys", impl.BlackboardConfig{MaxAgents: 2, MaxScopes: 2, MaxKeys: 0, SweepBudget: 2}},
		{"negative budget", impl.BlackboardConfig{MaxAgents: 2, MaxScopes: 2, MaxKeys: 2, SweepBudget: -1}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got, err := board.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, %v, want %+v", got, err, cfg)
	}
	if generation, err := board.Generation(); err != nil || generation != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, %v, want 1", generation, err)
	}
	wider := cfg
	wider.MaxAgents = 10
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if generation, err := board.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d, %v, want 2 after one accepted configuration", generation, err)
	}
}

func TestSpawnAgentsAndEnterScopes(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	first := spawnBlackboardAgent(t, board, "agent-a")
	if first.AgentID != "agent-a" || first.Generation == 0 {
		t.Fatalf("SpawnAgent = %+v, want a generation for agent-a", first)
	}
	agent, ok, err := board.Agent("agent-a")
	if err != nil {
		t.Fatalf("Agent(agent-a): %v", err)
	}
	if !ok || agent.AgentID != "agent-a" || agent.Generation != first.Generation || agent.Scopes != 0 || agent.Keys != 0 {
		t.Fatalf("Agent(agent-a) = %+v/%v, want the fresh incarnation", agent, ok)
	}
	generation, err := board.AgentGeneration("agent-a")
	if err != nil {
		t.Fatalf("AgentGeneration(agent-a): %v", err)
	}
	if generation != first.Generation {
		t.Fatalf("AgentGeneration(agent-a) = %d, want %d", generation, first.Generation)
	}
	second := spawnBlackboardAgent(t, board, "agent-b")
	if second.Generation == first.Generation {
		t.Fatalf("SpawnAgent for agent-b reused generation %d", second.Generation)
	}
	root := enterBlackboardNode(t, board, first, "node-root", "")
	if root.NodeID != "node-root" || root.Parent != "" || root.Depth != 0 || root.Keys != 0 {
		t.Fatalf("EnterNode(root) = %+v, want a depth zero root", root)
	}
	child := enterBlackboardNode(t, board, first, "node-child", "node-root")
	if child.NodeID != "node-child" || child.Parent != "node-root" || child.Depth != 1 {
		t.Fatalf("EnterNode(child) = %+v, want the child at depth 1", child)
	}
	sibling := enterBlackboardNode(t, board, first, "node-sibling", "node-root")
	if sibling.Depth != 1 || sibling.Parent != "node-root" {
		t.Fatalf("EnterNode(sibling) = %+v, want the second child", sibling)
	}
	rootNode, ok, err := board.Root(first)
	if err != nil {
		t.Fatalf("Root: %v", err)
	}
	if !ok || rootNode != "node-root" {
		t.Fatalf("Root() = %q/%v, want node-root", rootNode, ok)
	}
	depth, err := board.Depth(first, "node-child")
	if err != nil {
		t.Fatalf("Depth(node-child): %v", err)
	}
	if depth != 1 {
		t.Fatalf("Depth(node-child) = %d, want 1", depth)
	}
	parent, ok, err := board.Parent(first, "node-child")
	if err != nil {
		t.Fatalf("Parent(node-child): %v", err)
	}
	if !ok || parent != "node-root" {
		t.Fatalf("Parent(node-child) = %q/%v, want node-root", parent, ok)
	}
	scopes, err := board.Scopes(first)
	if err != nil {
		t.Fatalf("Scopes(): %v", err)
	}
	if len(scopes) != 3 {
		t.Fatalf("Scopes() = %+v, want three scopes", scopes)
	}
	if agent, ok, err := board.Agent("agent-a"); err != nil || !ok || agent.Scopes != 3 {
		t.Fatalf("Agent(agent-a) = %+v/%v/%v, want three scopes", agent, ok, err)
	}
	stats := blackboardStats(t, board)
	if stats.Agents != 2 || stats.Scopes != 3 || stats.Spawns != 2 || stats.Enters != 3 {
		t.Fatalf("Stats() = %+v, want two agents and three scopes", stats)
	}
}

func TestWriteReadAndInheritance(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	handle := spawnBlackboardAgent(t, board, "agent-a")
	enterBlackboardNode(t, board, handle, "node-root", "")
	enterBlackboardNode(t, board, handle, "node-child", "node-root")
	rootEntry := setBlackboardLocal(t, board, handle, "node-root", "target", "enemy")
	if rootEntry.NodeID != "node-root" || rootEntry.Key != "target" || rootEntry.Value != "enemy" || rootEntry.Depth != 0 {
		t.Fatalf("SetLocal(root) = %+v, want the root entry", rootEntry)
	}
	inherited := getBlackboardKey(t, board, handle, "node-child", "target")
	if inherited.NodeID != "node-root" || inherited.Value != "enemy" || inherited.Depth != 0 {
		t.Fatalf("GetBB(node-child, target) = %+v, want the inherited root entry", inherited)
	}
	near := setBlackboardNearest(t, board, handle, "node-child", "target", "ally")
	if near.NodeID != "node-root" || near.Value != "ally" {
		t.Fatalf("SetNearest(node-child, target) = %+v, want the root entry updated", near)
	}
	if got := getBlackboardKey(t, board, handle, "node-child", "target"); got.Value != "ally" {
		t.Fatalf("GetBB(node-child, target) = %+v, want the updated value", got)
	}
	local := setBlackboardLocal(t, board, handle, "node-child", "local", "value")
	if local.NodeID != "node-child" || local.Depth != 1 || local.Value != "value" {
		t.Fatalf("SetLocal(node-child, local) = %+v, want a child local entry", local)
	}
	if got := getBlackboardKey(t, board, handle, "node-child", "local"); got.NodeID != "node-child" || got.Value != "value" {
		t.Fatalf("GetBB(node-child, local) = %+v, want the local entry", got)
	}
	if _, ok, err := board.GetBB(handle, "node-root", "local"); err != nil || ok {
		t.Fatalf("GetBB(node-root, local) = %v/%v, want a miss because child keys are not visible upward", ok, err)
	}
	setBlackboardLocal(t, board, handle, "node-root", "second", "shared")
	if got := getBlackboardKey(t, board, handle, "node-child", "second"); got.Value != "shared" {
		t.Fatalf("GetBB(node-child, second) = %+v, want the second root entry", got)
	}
	keys, err := board.Keys(handle, "node-root")
	if err != nil {
		t.Fatalf("Keys(node-root): %v", err)
	}
	if len(keys) != 2 || keys[0] != "second" || keys[1] != "target" {
		t.Fatalf("Keys(node-root) = %+v, want both root keys in ascending order", keys)
	}
	if agent, ok, err := board.Agent("agent-a"); err != nil || !ok || agent.Keys != 3 {
		t.Fatalf("Agent(agent-a) = %+v/%v/%v, want three keys", agent, ok, err)
	}
	if stats := blackboardStats(t, board); stats.Writes != 4 || stats.Keys != 3 {
		t.Fatalf("Stats() = %+v, want four writes over three keys", stats)
	}
}

func TestExitNodeRollsBackLocalWrites(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	handle := spawnBlackboardAgent(t, board, "agent-a")
	enterBlackboardNode(t, board, handle, "node-root", "")
	enterBlackboardNode(t, board, handle, "node-child", "node-root")
	enterBlackboardNode(t, board, handle, "node-grand", "node-child")
	setBlackboardLocal(t, board, handle, "node-root", "stable", "kept")
	setBlackboardLocal(t, board, handle, "node-child", "scratch", "gone")
	setBlackboardLocal(t, board, handle, "node-grand", "deep", "gone")
	exit, err := board.ExitNode(handle, "node-child")
	if err != nil {
		t.Fatalf("ExitNode(node-child): %v", err)
	}
	if exit.NodeID != "node-child" || exit.Keys != 2 {
		t.Fatalf("ExitNode(node-child) = %+v, want the child with two rolled back keys", exit)
	}
	if _, ok, err := board.Scope(handle, "node-child"); err != nil || ok {
		t.Fatalf("Scope(node-child) after ExitNode = %v/%v, want it gone", ok, err)
	}
	if _, ok, err := board.Scope(handle, "node-grand"); err != nil || ok {
		t.Fatalf("Scope(node-grand) after ExitNode = %v/%v, want the subtree gone", ok, err)
	}
	for _, key := range []string{"scratch", "deep"} {
		if _, ok, err := board.GetBB(handle, "node-root", key); err != nil || ok {
			t.Fatalf("GetBB(node-root, %s) after ExitNode = %v/%v, want the rolled back key gone", key, ok, err)
		}
	}
	if got := getBlackboardKey(t, board, handle, "node-root", "stable"); got.Value != "kept" {
		t.Fatalf("GetBB(node-root, stable) = %+v, want the root entry kept", got)
	}
	scopes, err := board.Scopes(handle)
	if err != nil || len(scopes) != 1 {
		t.Fatalf("Scopes() = %+v/%v, want the root only", scopes, err)
	}
	root, ok, err := board.Root(handle)
	if err != nil || !ok || root != "node-root" {
		t.Fatalf("Root() = %q/%v/%v, want node-root", root, ok, err)
	}
	if stats := blackboardStats(t, board); stats.Exits != 1 || stats.Rollbacks != 2 || stats.Keys != 1 {
		t.Fatalf("Stats() = %+v, want one exit and two rolled back keys", stats)
	}
	if _, err := board.ExitNode(handle, "node-root"); err != nil {
		t.Fatalf("ExitNode(root): %v", err)
	}
	if _, ok, err := board.Root(handle); err != nil || ok {
		t.Fatalf("Root() after exiting the root = %v/%v, want no root", ok, err)
	}
}

func TestDestroyAgentClearsItsTree(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	first := spawnBlackboardAgent(t, board, "agent-a")
	second := spawnBlackboardAgent(t, board, "agent-b")
	for _, handle := range []impl.AgentHandle{first, second} {
		nodeID := "node-root-" + handle.AgentID
		enterBlackboardNode(t, board, handle, nodeID, "")
		enterBlackboardNode(t, board, handle, "node-child-"+handle.AgentID, nodeID)
		setBlackboardLocal(t, board, handle, nodeID, "target", handle.AgentID)
	}
	destroyed, err := board.DestroyAgent(first)
	if err != nil {
		t.Fatalf("DestroyAgent(agent-a): %v", err)
	}
	if destroyed.AgentID != "agent-a" || destroyed.Scopes != 2 || destroyed.Keys != 1 {
		t.Fatalf("DestroyAgent = %+v, want the destroyed agent with its tree", destroyed)
	}
	if _, ok, err := board.Agent("agent-a"); err != nil || ok {
		t.Fatalf("Agent(agent-a) after DestroyAgent = %v/%v, want it gone", ok, err)
	}
	agents, err := board.Agents()
	if err != nil || len(agents) != 1 || agents[0].AgentID != "agent-b" {
		t.Fatalf("Agents() = %+v/%v, want agent-b only", agents, err)
	}
	kept, ok, err := board.Agent("agent-b")
	if err != nil || !ok || kept.Scopes != 2 || kept.Keys != 1 {
		t.Fatalf("Agent(agent-b) = %+v/%v/%v, want its tree untouched", kept, ok, err)
	}
	again := spawnBlackboardAgent(t, board, "agent-a")
	if again.AgentID != "agent-a" || again.Generation == 0 {
		t.Fatalf("SpawnAgent(agent-a) = %+v, want a usable handle for the new incarnation", again)
	}
	if agent, ok, err := board.Agent("agent-a"); err != nil || !ok || agent.Scopes != 0 || agent.Keys != 0 {
		t.Fatalf("Agent(agent-a) after respawn = %+v/%v/%v, want a fresh incarnation", agent, ok, err)
	}
	if stats := blackboardStats(t, board); stats.Agents != 2 || stats.Destroys != 1 || stats.Spawns != 3 {
		t.Fatalf("Stats() = %+v, want two live agents, one destruction and three spawns", stats)
	}
}

func TestRejectInvalidAgentAndScopeInput(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	if _, err := board.SpawnAgent(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SpawnAgent with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	handle := spawnBlackboardAgent(t, board, "agent-a")
	if _, err := board.SpawnAgent("agent-a"); !errors.Is(err, impl.ErrAgentExists) {
		t.Fatalf("duplicate SpawnAgent = %v, want ErrAgentExists", err)
	}
	if _, ok, err := board.Agent("agent-x"); err != nil || ok {
		t.Fatalf("Agent(agent-x) = %v/%v, want an unknown agent", ok, err)
	}
	unknown := impl.AgentHandle{AgentID: "agent-x", Generation: 1}
	if _, err := board.EnterNode(unknown, "node-root", ""); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("EnterNode on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	if _, err := board.EnterNode(handle, "", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("EnterNode with an empty node = %v, want ErrInvalidArgument", err)
	}
	enterBlackboardNode(t, board, handle, "node-root", "")
	if _, err := board.EnterNode(handle, "node-second-root", ""); !errors.Is(err, impl.ErrRootExists) {
		t.Fatalf("EnterNode with a second root = %v, want ErrRootExists", err)
	}
	if _, err := board.EnterNode(handle, "node-child", "node-x"); !errors.Is(err, impl.ErrScopeUnknown) {
		t.Fatalf("EnterNode under an unknown parent = %v, want ErrScopeUnknown", err)
	}
	if _, err := board.EnterNode(handle, "node-root", ""); !errors.Is(err, impl.ErrScopeExists) {
		t.Fatalf("duplicate EnterNode = %v, want ErrScopeExists", err)
	}
	if _, err := board.EnterNode(handle, "node-root", "node-root"); !errors.Is(err, impl.ErrScopeExists) {
		t.Fatalf("EnterNode with an existing node = %v, want ErrScopeExists", err)
	}
	if stats := blackboardStats(t, board); stats.Rejected < 7 || stats.Scopes != 1 {
		t.Fatalf("Stats() = %+v, want the rejected entries counted", stats)
	}
}

func TestRejectInvalidKeys(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	handle := spawnBlackboardAgent(t, board, "agent-a")
	enterBlackboardNode(t, board, handle, "node-root", "")
	enterBlackboardNode(t, board, handle, "node-child", "node-root")
	setBlackboardLocal(t, board, handle, "node-root", "target", "enemy")
	if _, err := board.SetLocal(handle, "node-child", "target", "ally"); !errors.Is(err, impl.ErrKeyConflict) {
		t.Fatalf("SetLocal shadowing a parent key = %v, want ErrKeyConflict", err)
	}
	if _, err := board.SetLocal(handle, "node-child", "", "value"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetLocal with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SetLocal(handle, "node-x", "key", "value"); !errors.Is(err, impl.ErrScopeUnknown) {
		t.Fatalf("SetLocal on an unknown scope = %v, want ErrScopeUnknown", err)
	}
	if _, _, err := board.GetBB(handle, "node-x", "target"); !errors.Is(err, impl.ErrScopeUnknown) {
		t.Fatalf("GetBB on an unknown scope = %v, want ErrScopeUnknown", err)
	}
	if _, ok, err := board.GetBB(handle, "node-child", "missing"); err != nil || ok {
		t.Fatalf("GetBB(missing) = %v/%v, want a miss", ok, err)
	}
	if err := board.DeleteBB(handle, "node-child", "missing"); !errors.Is(err, impl.ErrKeyMissing) {
		t.Fatalf("DeleteBB on a missing key = %v, want ErrKeyMissing", err)
	}
	if err := board.DeleteBB(handle, "node-root", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DeleteBB with an empty key = %v, want ErrInvalidArgument", err)
	}
	if err := board.DeleteBB(handle, "node-root", "target"); err != nil {
		t.Fatalf("DeleteBB(target): %v", err)
	}
	if _, ok, err := board.GetBB(handle, "node-child", "target"); err != nil || ok {
		t.Fatalf("GetBB(target) after DeleteBB = %v/%v, want a miss", ok, err)
	}
	if stats := blackboardStats(t, board); stats.Rejected < 6 || stats.Keys != 0 {
		t.Fatalf("Stats() = %+v, want the rejected writes counted", stats)
	}
}

func TestRejectInvalidScopeLifecycle(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	handle := spawnBlackboardAgent(t, board, "agent-a")
	if _, err := board.ExitNode(handle, "node-x"); !errors.Is(err, impl.ErrScopeUnknown) {
		t.Fatalf("ExitNode on an unknown scope = %v, want ErrScopeUnknown", err)
	}
	if _, ok, err := board.Scope(handle, "node-x"); err != nil || ok {
		t.Fatalf("Scope(node-x) = %v/%v, want an unknown scope", ok, err)
	}
	if _, _, err := board.Parent(handle, "node-x"); !errors.Is(err, impl.ErrScopeUnknown) {
		t.Fatalf("Parent on an unknown scope = %v, want ErrScopeUnknown", err)
	}
	if _, err := board.Depth(handle, "node-x"); !errors.Is(err, impl.ErrScopeUnknown) {
		t.Fatalf("Depth on an unknown scope = %v, want ErrScopeUnknown", err)
	}
	if _, err := board.Keys(handle, "node-x"); !errors.Is(err, impl.ErrScopeUnknown) {
		t.Fatalf("Keys on an unknown scope = %v, want ErrScopeUnknown", err)
	}
	if root, ok, err := board.Root(handle); err != nil || ok || root != "" {
		t.Fatalf("Root() on an agent without scopes = %q/%v/%v, want no root", root, ok, err)
	}
	unknown := impl.AgentHandle{AgentID: "agent-x", Generation: 1}
	if _, err := board.DestroyAgent(unknown); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("DestroyAgent on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	if _, err := board.DestroyAgent(handle); err != nil {
		t.Fatalf("DestroyAgent: %v", err)
	}
	if stats := blackboardStats(t, board); stats.Rejected < 5 || stats.Destroys != 1 {
		t.Fatalf("Stats() = %+v, want the rejected lifecycle calls counted", stats)
	}
}

func TestAgentScopeAndKeyCapacity(t *testing.T) {
	cfg := testBlackboardConfig()
	cfg.MaxAgents = 2
	cfg.MaxScopes = 2
	cfg.MaxKeys = 2
	board := newBlackboard(t, cfg)
	first := spawnBlackboardAgent(t, board, "agent-a")
	spawnBlackboardAgent(t, board, "agent-b")
	if _, err := board.SpawnAgent("agent-c"); !errors.Is(err, impl.ErrAgentLimit) {
		t.Fatalf("SpawnAgent beyond MaxAgents = %v, want ErrAgentLimit", err)
	}
	enterBlackboardNode(t, board, first, "node-root", "")
	enterBlackboardNode(t, board, first, "node-child", "node-root")
	if _, err := board.EnterNode(first, "node-third", "node-root"); !errors.Is(err, impl.ErrScopeLimit) {
		t.Fatalf("EnterNode beyond MaxScopes = %v, want ErrScopeLimit", err)
	}
	setBlackboardLocal(t, board, first, "node-root", "first", "1")
	setBlackboardLocal(t, board, first, "node-root", "second", "2")
	if _, err := board.SetLocal(first, "node-root", "third", "3"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("SetLocal beyond MaxKeys = %v, want ErrKeyLimit", err)
	}
	if _, err := board.SetLocal(first, "node-root", "first", "updated"); err != nil {
		t.Fatalf("SetLocal replacing a key: %v", err)
	}
	if stats := blackboardStats(t, board); stats.Agents != 2 || stats.Scopes != 2 || stats.Keys != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two agents, two scopes, two keys and three rejections", stats)
	}
}

func TestSweepRespectsBudget(t *testing.T) {
	cfg := testBlackboardConfig()
	cfg.SweepBudget = 2
	board := newBlackboard(t, cfg)
	for _, agentID := range []string{"agent-a", "agent-b"} {
		handle := spawnBlackboardAgent(t, board, agentID)
		enterBlackboardNode(t, board, handle, "node-root-"+agentID, "")
		enterBlackboardNode(t, board, handle, "node-child-"+agentID, "node-root-"+agentID)
		setBlackboardLocal(t, board, handle, "node-root-"+agentID, "target", agentID)
	}
	generation, err := board.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	examined := 0
	for pass := 0; pass < 2; pass++ {
		report, err := board.Sweep()
		if err != nil {
			t.Fatalf("Sweep pass %d: %v", pass, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep pass %d examined %d scopes, want between 1 and %d", pass, report.Examined, cfg.SweepBudget)
		}
		if report.Repaired != 0 {
			t.Fatalf("Sweep pass %d repaired %d scopes, want none", pass, report.Repaired)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep pass %d budget left = %d, want %d", pass, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Generation != generation {
			t.Fatalf("Sweep pass %d generation = %d, want %d", pass, report.Generation, generation)
		}
		examined += report.Examined
	}
	if examined != 4 {
		t.Fatalf("two sweeps examined %d scopes, want every scope once", examined)
	}
	reconcile, err := board.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile(): %v", err)
	}
	if !reconcile.Consistent || reconcile.Agents != 2 || reconcile.Scopes != 4 || reconcile.Keys != 2 || reconcile.Orphans != 0 {
		t.Fatalf("Reconcile() = %+v, want a consistent two agent board", reconcile)
	}
	if reconcile.Generation != generation {
		t.Fatalf("Reconcile() generation = %d, want %d", reconcile.Generation, generation)
	}
	empty := newBlackboard(t, cfg)
	report, err := empty.Sweep()
	if err != nil {
		t.Fatalf("Sweep on an empty board: %v", err)
	}
	if report.Examined != 0 || report.Remaining != 0 || report.BudgetLeft != cfg.SweepBudget {
		t.Fatalf("empty Sweep = %+v, want no examined scopes and the whole budget left", report)
	}
	if stats := blackboardStats(t, board); stats.Sweeps != 2 {
		t.Fatalf("Stats() = %+v, want two sweeps", stats)
	}
}

func TestSnapshotRoundTripKeepsBlackboard(t *testing.T) {
	cfg := testBlackboardConfig()
	board := newBlackboard(t, cfg)
	first := spawnBlackboardAgent(t, board, "agent-a")
	second := spawnBlackboardAgent(t, board, "agent-b")
	enterBlackboardNode(t, board, first, "node-root-a", "")
	enterBlackboardNode(t, board, first, "node-child-a", "node-root-a")
	enterBlackboardNode(t, board, second, "node-root-b", "")
	setBlackboardLocal(t, board, first, "node-root-a", "target", "enemy")
	setBlackboardLocal(t, board, second, "node-root-b", "mode", "patrol")
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	third := spawnBlackboardAgent(t, board, "agent-c")
	enterBlackboardNode(t, board, third, "node-root-c", "")
	setBlackboardLocal(t, board, third, "node-root-c", "mode", "hold")
	setBlackboardLocal(t, board, first, "node-root-a", "target", "changed")
	if err := board.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := getBlackboardKey(t, board, first, "node-root-a", "target"); got.Value != "enemy" {
		t.Fatalf("GetBB(agent-a, target) after Restore = %+v, want the snapshot value", got)
	}
	if got := getBlackboardKey(t, board, second, "node-root-b", "mode"); got.Value != "patrol" {
		t.Fatalf("GetBB(agent-b, mode) after Restore = %+v, want the snapshot value", got)
	}
	if got := getBlackboardKey(t, board, third, "node-root-c", "mode"); got.Value != "hold" {
		t.Fatalf("GetBB(agent-c, mode) after Restore = %+v, want the live value kept", got)
	}
	agents, err := board.Agents()
	if err != nil {
		t.Fatalf("Agents() after Restore: %v", err)
	}
	if len(agents) != 3 {
		t.Fatalf("Agents() after Restore = %+v, want the three live agents", agents)
	}
	if agent, ok, err := board.Agent("agent-a"); err != nil || !ok || agent.Generation != first.Generation {
		t.Fatalf("Agent(agent-a) after Restore = %+v/%v/%v, want the same incarnation", agent, ok, err)
	}
	if stats := blackboardStats(t, board); stats.Agents != 3 || stats.Keys != 3 {
		t.Fatalf("Stats() after Restore = %+v, want three agents and three keys", stats)
	}
	updated := setBlackboardNearest(t, board, first, "node-root-a", "target", "ally")
	if updated.NodeID != "node-root-a" || updated.Value != "ally" {
		t.Fatalf("SetNearest after Restore = %+v, want the restored root updated", updated)
	}
	if got := getBlackboardKey(t, board, first, "node-root-a", "target"); got.Value != "ally" {
		t.Fatalf("GetBB after SetNearest = %+v, want ally", got)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newBlackboard(t, testBlackboardConfig())
	handle := spawnBlackboardAgent(t, board, "agent-a")
	enterBlackboardNode(t, board, handle, "node-root", "")
	setBlackboardLocal(t, board, handle, "node-root", "target", "enemy")
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-blackboard-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := getBlackboardKey(t, board, handle, "node-root", "target"); got.Value != "enemy" {
			t.Fatalf("GetBB after rejected payload %d = %+v, want the live entry", i, got)
		}
		scopes, err := board.Scopes(handle)
		if err != nil || len(scopes) != 1 {
			t.Fatalf("Scopes() after rejected payload %d = %+v/%v, want the live scope", i, scopes, err)
		}
		if generation, err := board.Generation(); err != nil || generation != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d/%v, want 1", i, generation, err)
		}
	}
	setBlackboardLocal(t, board, handle, "node-root", "second", "value")
	if got := getBlackboardKey(t, board, handle, "node-root", "second"); got.Value != "value" {
		t.Fatalf("GetBB after the rejected payloads = %+v, want the live write", got)
	}
}

func TestParallelSeparateAgents(t *testing.T) {
	cfg := testBlackboardConfig()
	board := newBlackboard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(number int) {
			defer wg.Done()
			agentID := fmt.Sprintf("agent-%d", number)
			handle, err := board.SpawnAgent(agentID)
			if err != nil {
				failures <- fmt.Errorf("SpawnAgent(%s): %w", agentID, err)
				return
			}
			nodeID := fmt.Sprintf("node-%d", number)
			if _, err := board.EnterNode(handle, nodeID, ""); err != nil {
				failures <- fmt.Errorf("EnterNode(%s): %w", agentID, err)
				return
			}
			if _, err := board.SetLocal(handle, nodeID, "target", agentID); err != nil {
				failures <- fmt.Errorf("SetLocal(%s): %w", agentID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel agent: %v", err)
	}
	agents, err := board.Agents()
	if err != nil {
		t.Fatalf("Agents(): %v", err)
	}
	if len(agents) != 6 {
		t.Fatalf("Agents() = %+v, want six agents", agents)
	}
	for i := 0; i < 6; i++ {
		agentID := fmt.Sprintf("agent-%d", i)
		handle := impl.AgentHandle{AgentID: agentID, Generation: 0}
		agent, ok, err := board.Agent(agentID)
		if err != nil || !ok {
			t.Fatalf("Agent(%s) = %+v/%v/%v", agentID, agent, ok, err)
		}
		handle.Generation = agent.Generation
		nodeID := fmt.Sprintf("node-%d", i)
		if got := getBlackboardKey(t, board, handle, nodeID, "target"); got.Value != agentID {
			t.Fatalf("GetBB(%s) = %+v, want its own value", agentID, got)
		}
	}
	stats := blackboardStats(t, board)
	if stats.Agents != 6 || stats.Scopes != 6 || stats.Keys != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six agents, scopes and keys", stats)
	}
}
