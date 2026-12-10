package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-crowd-avoidance-flow"
)

func testCrowdConfig() impl.CrowdConfig {
	return impl.CrowdConfig{
		MaxAgents:      8,
		CellSize:       4,
		NeighborRadius: 6,
		Separation:     2,
		Speed:          2,
		CompactBudget:  4,
	}
}

func newCrowdBoard(t *testing.T, cfg impl.CrowdConfig) *impl.CrowdFlowBoard {
	t.Helper()
	return impl.NewCrowdFlowBoard(cfg)
}

func addCrowdAgent(t *testing.T, board *impl.CrowdFlowBoard, agentID string, x, y int) impl.CrowdAgentView {
	t.Helper()
	view, err := board.AddAgent(agentID, x, y)
	if err != nil {
		t.Fatalf("AddAgent(%s, %d, %d): %v", agentID, x, y, err)
	}
	return view
}

func crowdStats(t *testing.T, board *impl.CrowdFlowBoard) impl.CrowdStats {
	t.Helper()
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	return stats
}

func TestNewCrowdBoardStartsEmpty(t *testing.T) {
	cfg := testCrowdConfig()
	board := newCrowdBoard(t, cfg)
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
	if gridGeneration, err := board.GridGeneration(); err != nil || gridGeneration != 0 {
		t.Fatalf("GridGeneration() = %d/%v, want 0", gridGeneration, err)
	}
	stats := crowdStats(t, board)
	if stats.Agents != 0 || stats.Cells != 0 || stats.Neighbors != 0 || stats.Steps != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	agents, err := board.Agents()
	if err != nil {
		t.Fatalf("Agents(): %v", err)
	}
	if len(agents) != 0 {
		t.Fatalf("Agents() = %+v, want no agents", agents)
	}
	if count, err := board.Count(); err != nil || count != 0 {
		t.Fatalf("Count() = %d/%v, want 0", count, err)
	}
	if capacity, err := board.Capacity(); err != nil || capacity != cfg.MaxAgents {
		t.Fatalf("Capacity() = %d/%v, want %d", capacity, err, cfg.MaxAgents)
	}
	if over, err := board.OverCapacity(); err != nil || over != 0 {
		t.Fatalf("OverCapacity() = %d/%v, want 0", over, err)
	}
	if _, ok, err := board.Agent("agent-a"); err != nil || ok {
		t.Fatalf("Agent(agent-a) = %v/%v, want an unknown agent", ok, err)
	}
	if _, err := board.Neighbors("agent-a"); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("Neighbors on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	if _, err := board.AgentCell("agent-a"); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("AgentCell on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	cell, err := board.CellAt(0, 0)
	if err != nil {
		t.Fatalf("CellAt(0, 0): %v", err)
	}
	if cell.Agents != 0 || cell.X != 0 || cell.Y != 0 {
		t.Fatalf("CellAt(0, 0) = %+v, want an empty cell", cell)
	}
	if ids, err := board.CellAgents(cell.Cell); err != nil || len(ids) != 0 {
		t.Fatalf("CellAgents(%d) = %+v/%v, want no agents", cell.Cell, ids, err)
	}
	if occupancy, err := board.Occupancy(cell.Cell); err != nil || occupancy != 0 {
		t.Fatalf("Occupancy(%d) = %d/%v, want 0", cell.Cell, occupancy, err)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testCrowdConfig()
	board := newCrowdBoard(t, cfg)
	wider := cfg
	wider.MaxAgents = 16
	wider.CellSize = 5
	wider.NeighborRadius = 10
	wider.Separation = 3
	wider.Speed = 3
	wider.CompactBudget = 6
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
	if generation, err := board.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d/%v, want 2 after one accepted configuration", generation, err)
	}
	narrow := wider
	narrow.MaxAgents = 2
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got, err := board.Config(); err != nil || got != narrow {
		t.Fatalf("Config() = %+v/%v, want %+v", got, err, narrow)
	}
	if generation, err := board.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() = %d/%v, want 3", generation, err)
	}
	if count, err := board.Count(); err != nil || count != 0 {
		t.Fatalf("Count() = %d/%v, want 0", count, err)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCrowdConfig()
	board := newCrowdBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.CrowdConfig
	}{
		{"zero agents", impl.CrowdConfig{MaxAgents: 0, CellSize: 4, NeighborRadius: 4, Separation: 1, Speed: 1, CompactBudget: 2}},
		{"zero cell", impl.CrowdConfig{MaxAgents: 2, CellSize: 0, NeighborRadius: 4, Separation: 1, Speed: 1, CompactBudget: 2}},
		{"negative radius", impl.CrowdConfig{MaxAgents: 2, CellSize: 4, NeighborRadius: -1, Separation: 1, Speed: 1, CompactBudget: 2}},
		{"zero separation", impl.CrowdConfig{MaxAgents: 2, CellSize: 4, NeighborRadius: 4, Separation: 0, Speed: 1, CompactBudget: 2}},
		{"zero speed", impl.CrowdConfig{MaxAgents: 2, CellSize: 4, NeighborRadius: 4, Separation: 1, Speed: 0, CompactBudget: 2}},
		{"zero budget", impl.CrowdConfig{MaxAgents: 2, CellSize: 4, NeighborRadius: 4, Separation: 1, Speed: 1, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got, err := board.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v/%v, want %+v", got, err, cfg)
	}
	if generation, err := board.Generation(); err != nil || generation != 1 {
		t.Fatalf("Generation() after rejected configurations = %d/%v, want 1", generation, err)
	}
	wider := cfg
	wider.MaxAgents = 10
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if generation, err := board.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d/%v, want 2 after one accepted configuration", generation, err)
	}
}

func TestAddAgentsAndCells(t *testing.T) {
	board := newCrowdBoard(t, testCrowdConfig())
	first := addCrowdAgent(t, board, "agent-a", 0, 0)
	if first.AgentID != "agent-a" || first.X != 0 || first.Y != 0 || first.Revision == 0 {
		t.Fatalf("AddAgent(agent-a) = %+v, want the origin", first)
	}
	second := addCrowdAgent(t, board, "agent-b", 1, 0)
	if second.X != 1 || second.Y != 0 {
		t.Fatalf("AddAgent(agent-b) = %+v, want 1,0", second)
	}
	third := addCrowdAgent(t, board, "agent-c", 10, 10)
	if third.X != 10 || third.Y != 10 {
		t.Fatalf("AddAgent(agent-c) = %+v, want 10,10", third)
	}
	firstCell, err := board.AgentCell("agent-a")
	if err != nil {
		t.Fatalf("AgentCell(agent-a): %v", err)
	}
	secondCell, err := board.AgentCell("agent-b")
	if err != nil {
		t.Fatalf("AgentCell(agent-b): %v", err)
	}
	if firstCell.Cell != secondCell.Cell || firstCell.Agents != 2 {
		t.Fatalf("AgentCell(agent-a) = %+v and AgentCell(agent-b) = %+v, want both in one cell", firstCell, secondCell)
	}
	cellAt, err := board.CellAt(1, 0)
	if err != nil {
		t.Fatalf("CellAt(1, 0): %v", err)
	}
	if cellAt.Cell != firstCell.Cell || cellAt.Agents != 2 {
		t.Fatalf("CellAt(1, 0) = %+v, want the shared cell", cellAt)
	}
	ids, err := board.CellAgents(firstCell.Cell)
	if err != nil {
		t.Fatalf("CellAgents(%d): %v", firstCell.Cell, err)
	}
	if len(ids) != 2 || ids[0] != "agent-a" || ids[1] != "agent-b" {
		t.Fatalf("CellAgents(%d) = %+v, want both agents in ascending order", firstCell.Cell, ids)
	}
	if occupancy, err := board.Occupancy(firstCell.Cell); err != nil || occupancy != 2 {
		t.Fatalf("Occupancy(%d) = %d/%v, want 2", firstCell.Cell, occupancy, err)
	}
	stats := crowdStats(t, board)
	if stats.Agents != 3 || stats.Cells != 2 || stats.Adds != 3 {
		t.Fatalf("Stats() = %+v, want three agents in two cells", stats)
	}
	if count, err := board.Count(); err != nil || count != 3 {
		t.Fatalf("Count() = %d/%v, want 3", count, err)
	}
}

func TestNeighborsWithinRadius(t *testing.T) {
	board := newCrowdBoard(t, testCrowdConfig())
	addCrowdAgent(t, board, "agent-a", 0, 0)
	addCrowdAgent(t, board, "agent-b", 2, 0)
	addCrowdAgent(t, board, "agent-c", 20, 20)
	neighbors, err := board.Neighbors("agent-a")
	if err != nil {
		t.Fatalf("Neighbors(agent-a): %v", err)
	}
	if len(neighbors) != 1 || neighbors[0] != "agent-b" {
		t.Fatalf("Neighbors(agent-a) = %+v, want agent-b", neighbors)
	}
	neighbors, err = board.Neighbors("agent-c")
	if err != nil {
		t.Fatalf("Neighbors(agent-c): %v", err)
	}
	if len(neighbors) != 0 {
		t.Fatalf("Neighbors(agent-c) = %+v, want none", neighbors)
	}
	generation, err := board.GridGeneration()
	if err != nil {
		t.Fatalf("GridGeneration(): %v", err)
	}
	if generation == 0 {
		t.Fatal("GridGeneration() = 0 after a neighbour query, want a rebuilt grid")
	}
	stats := crowdStats(t, board)
	if stats.Neighbors != 1 {
		t.Fatalf("Stats() = %+v, want one neighbour pair", stats)
	}
	report, err := board.RebuildGrid()
	if err != nil {
		t.Fatalf("RebuildGrid(): %v", err)
	}
	if report.Agents != 3 || report.Cells != 2 || report.Neighbors != 1 {
		t.Fatalf("RebuildGrid() = %+v, want three agents, two cells and one pair", report)
	}
}

func TestStepSeparatesNeighbours(t *testing.T) {
	cfg := testCrowdConfig()
	cfg.NeighborRadius = 6
	cfg.Separation = 2
	cfg.Speed = 2
	board := newCrowdBoard(t, cfg)
	addCrowdAgent(t, board, "agent-a", 5, 5)
	addCrowdAgent(t, board, "agent-b", 6, 5)
	report, err := board.Step()
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if report.Stepped != 2 {
		t.Fatalf("Step = %+v, want two stepped agents", report)
	}
	if report.Moved < 1 {
		t.Fatalf("Step = %+v, want at least one agent moved by the separation force", report)
	}
	if report.Cells < 1 {
		t.Fatalf("Step = %+v, want a populated neighbour grid", report)
	}
	if report.Generation != 2 || report.Revision == 0 {
		t.Fatalf("Step = %+v, want generation 2 and a new revision", report)
	}
	first, ok, err := board.Agent("agent-a")
	if err != nil || !ok {
		t.Fatalf("Agent(agent-a) = %+v/%v/%v", first, ok, err)
	}
	second, ok, err := board.Agent("agent-b")
	if err != nil || !ok {
		t.Fatalf("Agent(agent-b) = %+v/%v/%v", second, ok, err)
	}
	if first.X < 0 || first.Y < 0 || second.X < 0 || second.Y < 0 {
		t.Fatalf("Step moved an agent off the positive plane: %+v %+v", first, second)
	}
	before := (6-5)*(6-5) + (5-5)*(5-5)
	after := (second.X-first.X)*(second.X-first.X) + (second.Y-first.Y)*(second.Y-first.Y)
	if after <= before {
		t.Fatalf("distance after Step squared = %d, want it above the initial %d", after, before)
	}
	if stats := crowdStats(t, board); stats.Steps != 1 {
		t.Fatalf("Stats() = %+v, want one step", stats)
	}
}

func TestMoveAndRemoveAgent(t *testing.T) {
	board := newCrowdBoard(t, testCrowdConfig())
	addCrowdAgent(t, board, "agent-a", 0, 0)
	addCrowdAgent(t, board, "agent-b", 2, 0)
	addCrowdAgent(t, board, "agent-c", 20, 20)
	moved, err := board.MoveAgent("agent-b", 30, 30)
	if err != nil {
		t.Fatalf("MoveAgent(agent-b): %v", err)
	}
	if moved.X != 30 || moved.Y != 30 {
		t.Fatalf("MoveAgent(agent-b) = %+v, want 30,30", moved)
	}
	removed, err := board.RemoveAgent("agent-c")
	if err != nil {
		t.Fatalf("RemoveAgent(agent-c): %v", err)
	}
	if removed.AgentID != "agent-c" {
		t.Fatalf("RemoveAgent(agent-c) = %+v, want the removed agent", removed)
	}
	if _, ok, err := board.Agent("agent-c"); err != nil || ok {
		t.Fatalf("Agent(agent-c) after RemoveAgent = %v/%v, want it gone", ok, err)
	}
	agents, err := board.Agents()
	if err != nil {
		t.Fatalf("Agents(): %v", err)
	}
	if len(agents) != 2 || agents[0].AgentID != "agent-a" || agents[1].AgentID != "agent-b" {
		t.Fatalf("Agents() = %+v, want agent-a and agent-b", agents)
	}
	stats := crowdStats(t, board)
	if stats.Agents != 2 || stats.Moves != 1 || stats.Removes != 1 {
		t.Fatalf("Stats() = %+v, want two agents, one move and one removal", stats)
	}
}

func TestRejectInvalidAgentAdd(t *testing.T) {
	board := newCrowdBoard(t, testCrowdConfig())
	if _, err := board.AddAgent("", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddAgent with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddAgent("agent-a", -1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddAgent with a negative x = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddAgent("agent-a", 0, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddAgent with a negative y = %v, want ErrInvalidArgument", err)
	}
	addCrowdAgent(t, board, "agent-a", 0, 0)
	if _, err := board.AddAgent("agent-a", 1, 1); !errors.Is(err, impl.ErrAgentExists) {
		t.Fatalf("duplicate AddAgent = %v, want ErrAgentExists", err)
	}
	if stats := crowdStats(t, board); stats.Rejected < 4 || stats.Agents != 1 {
		t.Fatalf("Stats() = %+v, want the rejected adds counted", stats)
	}
}

func TestRejectInvalidAgentTransitions(t *testing.T) {
	board := newCrowdBoard(t, testCrowdConfig())
	if _, err := board.RemoveAgent("agent-x"); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("RemoveAgent on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	if _, err := board.MoveAgent("agent-x", 1, 1); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("MoveAgent on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	addCrowdAgent(t, board, "agent-a", 0, 0)
	if _, err := board.MoveAgent("agent-a", -1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MoveAgent to a negative x = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.MoveAgent("agent-a", 0, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MoveAgent to a negative y = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.RemoveAgent("agent-a"); err != nil {
		t.Fatalf("RemoveAgent: %v", err)
	}
	if _, err := board.RemoveAgent("agent-a"); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("repeated RemoveAgent = %v, want ErrAgentUnknown", err)
	}
	if stats := crowdStats(t, board); stats.Rejected < 5 || stats.Agents != 0 {
		t.Fatalf("Stats() = %+v, want the rejected transitions counted", stats)
	}
}

func TestRejectInvalidQueries(t *testing.T) {
	board := newCrowdBoard(t, testCrowdConfig())
	addCrowdAgent(t, board, "agent-a", 0, 0)
	if _, err := board.Neighbors("agent-x"); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("Neighbors on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	if _, err := board.AgentCell("agent-x"); !errors.Is(err, impl.ErrAgentUnknown) {
		t.Fatalf("AgentCell on an unknown agent = %v, want ErrAgentUnknown", err)
	}
	if _, err := board.CellAt(-1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CellAt with a negative x = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.CellAt(0, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CellAt with a negative y = %v, want ErrInvalidArgument", err)
	}
	if stats := crowdStats(t, board); stats.Rejected < 4 {
		t.Fatalf("Stats() = %+v, want the rejected queries counted", stats)
	}
}

func TestAgentCapacity(t *testing.T) {
	cfg := testCrowdConfig()
	cfg.MaxAgents = 2
	board := newCrowdBoard(t, cfg)
	addCrowdAgent(t, board, "agent-a", 0, 0)
	addCrowdAgent(t, board, "agent-b", 2, 0)
	if _, err := board.AddAgent("agent-c", 4, 0); !errors.Is(err, impl.ErrAgentLimit) {
		t.Fatalf("AddAgent beyond MaxAgents = %v, want ErrAgentLimit", err)
	}
	if _, err := board.RemoveAgent("agent-a"); err != nil {
		t.Fatalf("RemoveAgent: %v", err)
	}
	addCrowdAgent(t, board, "agent-c", 4, 0)
	if _, err := board.AddAgent("agent-d", 6, 0); !errors.Is(err, impl.ErrAgentLimit) {
		t.Fatalf("AddAgent after refilling the capacity = %v, want ErrAgentLimit", err)
	}
	if count, err := board.Count(); err != nil || count != 2 {
		t.Fatalf("Count() = %d/%v, want 2", count, err)
	}
	if over, err := board.OverCapacity(); err != nil || over != 0 {
		t.Fatalf("OverCapacity() = %d/%v, want 0", over, err)
	}
	if stats := crowdStats(t, board); stats.Agents != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two agents and two rejections", stats)
	}
}

func TestCompactRespectsBudget(t *testing.T) {
	cfg := testCrowdConfig()
	cfg.CellSize = 4
	cfg.CompactBudget = 2
	board := newCrowdBoard(t, cfg)
	addCrowdAgent(t, board, "agent-a", 0, 0)
	addCrowdAgent(t, board, "agent-b", 4, 0)
	addCrowdAgent(t, board, "agent-c", 8, 0)
	report, err := board.RebuildGrid()
	if err != nil {
		t.Fatalf("RebuildGrid(): %v", err)
	}
	if report.Agents != 3 || report.Cells != 3 {
		t.Fatalf("RebuildGrid() = %+v, want three agents in three cells", report)
	}
	generation, err := board.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	inspected := 0
	for pass := 0; pass < 2; pass++ {
		compaction, err := board.Compact()
		if err != nil {
			t.Fatalf("Compact pass %d: %v", pass, err)
		}
		if compaction.Inspected < 1 || compaction.Inspected > cfg.CompactBudget {
			t.Fatalf("Compact pass %d inspected %d cells, want between 1 and %d", pass, compaction.Inspected, cfg.CompactBudget)
		}
		if compaction.Dropped != 0 {
			t.Fatalf("Compact pass %d dropped %d cells, want none", pass, compaction.Dropped)
		}
		if compaction.Cells != 3 {
			t.Fatalf("Compact pass %d reports %d cells, want 3", pass, compaction.Cells)
		}
		if compaction.BudgetLeft != cfg.CompactBudget-compaction.Inspected {
			t.Fatalf("Compact pass %d budget left = %d, want %d", pass, compaction.BudgetLeft, cfg.CompactBudget-compaction.Inspected)
		}
		if compaction.Generation != generation {
			t.Fatalf("Compact pass %d generation = %d, want %d", pass, compaction.Generation, generation)
		}
		inspected += compaction.Inspected
	}
	if inspected != 3 {
		t.Fatalf("two compaction passes inspected %d cells, want every cell once", inspected)
	}
	empty := newCrowdBoard(t, cfg)
	compaction, err := empty.Compact()
	if err != nil {
		t.Fatalf("Compact on an empty board: %v", err)
	}
	if compaction.Inspected != 0 || compaction.Dropped != 0 || compaction.Cells != 0 || compaction.BudgetLeft != cfg.CompactBudget {
		t.Fatalf("empty Compact = %+v, want no inspected cells and the whole budget left", compaction)
	}
	if stats := crowdStats(t, board); stats.Compactions != 2 {
		t.Fatalf("Stats() = %+v, want two compactions", stats)
	}
}

func TestSnapshotRoundTripKeepsCrowd(t *testing.T) {
	cfg := testCrowdConfig()
	board := newCrowdBoard(t, cfg)
	addCrowdAgent(t, board, "agent-a", 0, 0)
	addCrowdAgent(t, board, "agent-b", 2, 0)
	addCrowdAgent(t, board, "agent-c", 20, 20)
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCrowdFlowBoard(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got, err := fresh.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after Restore = %+v/%v, want %+v", got, err, cfg)
	}
	if count, err := fresh.Count(); err != nil || count != 3 {
		t.Fatalf("Count() after Restore = %d/%v, want 3", count, err)
	}
	agents, err := fresh.Agents()
	if err != nil {
		t.Fatalf("Agents() after Restore: %v", err)
	}
	if len(agents) != 3 || agents[0].AgentID != "agent-a" || agents[0].X != 0 || agents[2].AgentID != "agent-c" || agents[2].X != 20 {
		t.Fatalf("Agents() after Restore = %+v, want the three restored positions", agents)
	}
	neighbors, err := fresh.Neighbors("agent-a")
	if err != nil {
		t.Fatalf("Neighbors(agent-a) after Restore: %v", err)
	}
	if len(neighbors) != 1 || neighbors[0] != "agent-b" {
		t.Fatalf("Neighbors(agent-a) after Restore = %+v, want agent-b", neighbors)
	}
	report, err := fresh.Step()
	if err != nil {
		t.Fatalf("Step after Restore: %v", err)
	}
	if report.Stepped != 3 {
		t.Fatalf("Step after Restore = %+v, want three stepped agents", report)
	}
	stats := crowdStats(t, fresh)
	if stats.Agents != 3 || stats.Steps != 1 {
		t.Fatalf("Stats() after Restore = %+v, want the restored crowd and one step", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newCrowdBoard(t, testCrowdConfig())
	addCrowdAgent(t, board, "agent-a", 0, 0)
	addCrowdAgent(t, board, "agent-b", 2, 0)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-crowd-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if count, err := board.Count(); err != nil || count != 2 {
			t.Fatalf("Count() after rejected payload %d = %d/%v, want 2", i, count, err)
		}
		agent, ok, err := board.Agent("agent-a")
		if err != nil || !ok || agent.X != 0 || agent.Y != 0 {
			t.Fatalf("Agent(agent-a) after rejected payload %d = %+v/%v/%v, want the live position", i, agent, ok, err)
		}
		if generation, err := board.Generation(); err != nil || generation != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d/%v, want 1", i, generation, err)
		}
	}
	addCrowdAgent(t, board, "agent-c", 20, 20)
	if count, err := board.Count(); err != nil || count != 3 {
		t.Fatalf("Count() after the rejected payloads = %d/%v, want 3", count, err)
	}
}

func TestParallelSeparateAgents(t *testing.T) {
	cfg := testCrowdConfig()
	cfg.MaxAgents = 8
	board := newCrowdBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(number int) {
			defer wg.Done()
			agentID := fmt.Sprintf("agent-%d", number)
			if _, err := board.AddAgent(agentID, number*4, 0); err != nil {
				failures <- fmt.Errorf("AddAgent(%s): %w", agentID, err)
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
	if count, err := board.Count(); err != nil || count != 6 {
		t.Fatalf("Count() = %d/%v, want 6", count, err)
	}
	report, err := board.RebuildGrid()
	if err != nil {
		t.Fatalf("RebuildGrid(): %v", err)
	}
	if report.Agents != 6 || report.Cells != 6 {
		t.Fatalf("RebuildGrid() = %+v, want six agents in six cells", report)
	}
	stats := crowdStats(t, board)
	if stats.Agents != 6 || stats.Adds != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six agents and no rejections", stats)
	}
}
