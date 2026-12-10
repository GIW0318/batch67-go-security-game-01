package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-navmesh-obstacle-carve"
)

func testNavMeshConfig() impl.NavMeshConfig {
	return impl.NavMeshConfig{Width: 12, Height: 6, MaxObstacles: 8, RegionSize: 3, CompactBudget: 2}
}

func newNavMeshBoard(t *testing.T, cfg impl.NavMeshConfig) *impl.NavMeshCarveBoard {
	t.Helper()
	return impl.NewNavMeshCarveBoard(cfg)
}

func addNavObstacle(t *testing.T, board *impl.NavMeshCarveBoard, obstacleID string, x, y, width, height int) impl.ObstacleView {
	t.Helper()
	view, err := board.AddObstacle(obstacleID, x, y, width, height)
	if err != nil {
		t.Fatalf("AddObstacle(%s, %d, %d, %d, %d): %v", obstacleID, x, y, width, height, err)
	}
	return view
}

func meshGeneration(t *testing.T, board *impl.NavMeshCarveBoard) uint64 {
	t.Helper()
	generation, err := board.MeshGeneration()
	if err != nil {
		t.Fatalf("MeshGeneration(): %v", err)
	}
	return generation
}

func carveNavObstacle(t *testing.T, board *impl.NavMeshCarveBoard, obstacleID string) impl.CarveReport {
	t.Helper()
	report, err := board.Carve(obstacleID, meshGeneration(t, board))
	if err != nil {
		t.Fatalf("Carve(%s): %v", obstacleID, err)
	}
	return report
}

func uncarveNavObstacle(t *testing.T, board *impl.NavMeshCarveBoard, obstacleID string) impl.CarveReport {
	t.Helper()
	carveGeneration, err := board.CarveGeneration(obstacleID)
	if err != nil {
		t.Fatalf("CarveGeneration(%s): %v", obstacleID, err)
	}
	report, err := board.Uncarve(obstacleID, carveGeneration, meshGeneration(t, board))
	if err != nil {
		t.Fatalf("Uncarve(%s, %d): %v", obstacleID, carveGeneration, err)
	}
	return report
}

func moveNavObstacle(t *testing.T, board *impl.NavMeshCarveBoard, obstacleID string, x, y int) impl.ObstacleView {
	t.Helper()
	view, err := board.MoveObstacle(obstacleID, x, y, meshGeneration(t, board))
	if err != nil {
		t.Fatalf("MoveObstacle(%s, %d, %d): %v", obstacleID, x, y, err)
	}
	return view
}

func navPath(t *testing.T, board *impl.NavMeshCarveBoard, fromX, fromY, toX, toY int) impl.PathView {
	t.Helper()
	view, err := board.Path(fromX, fromY, toX, toY, meshGeneration(t, board))
	if err != nil {
		t.Fatalf("Path(%d, %d, %d, %d): %v", fromX, fromY, toX, toY, err)
	}
	return view
}

func navMeshStats(t *testing.T, board *impl.NavMeshCarveBoard) impl.NavMeshStats {
	t.Helper()
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	return stats
}

func TestNewNavMeshBoardStartsEmpty(t *testing.T) {
	cfg := testNavMeshConfig()
	board := newNavMeshBoard(t, cfg)
	got, err := board.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if generation := meshGeneration(t, board); generation != 1 {
		t.Fatalf("MeshGeneration() = %d, want 1 for a fresh board", generation)
	}
	revision, err := board.Revision()
	if err != nil {
		t.Fatalf("Revision(): %v", err)
	}
	if revision != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", revision)
	}
	stats := navMeshStats(t, board)
	if stats.Obstacles != 0 || stats.Carved != 0 || stats.Cells != 0 || stats.Paths != 0 || stats.MeshGeneration != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	obstacles, err := board.Obstacles()
	if err != nil {
		t.Fatalf("Obstacles(): %v", err)
	}
	if len(obstacles) != 0 {
		t.Fatalf("Obstacles() = %+v, want no obstacles", obstacles)
	}
	carved, err := board.Carved()
	if err != nil {
		t.Fatalf("Carved(): %v", err)
	}
	if len(carved) != 0 {
		t.Fatalf("Carved() = %+v, want nothing carved", carved)
	}
	if _, ok, err := board.Obstacle("obstacle-a"); err != nil || ok {
		t.Fatalf("Obstacle(obstacle-a) = %v/%v, want an unknown obstacle", ok, err)
	}
	blocked, err := board.Blocked(0, 0)
	if err != nil {
		t.Fatalf("Blocked(0, 0): %v", err)
	}
	if blocked {
		t.Fatal("Blocked(0, 0) = true on a fresh board")
	}
	walkable, err := board.Walkable(0, 0)
	if err != nil {
		t.Fatalf("Walkable(0, 0): %v", err)
	}
	if !walkable {
		t.Fatal("Walkable(0, 0) = false on a fresh board")
	}
	if cached, err := board.CachedPaths(); err != nil || cached != 0 {
		t.Fatalf("CachedPaths() = %d/%v, want 0", cached, err)
	}
	if _, err := board.CarveGeneration("obstacle-a"); !errors.Is(err, impl.ErrObstacleUnknown) {
		t.Fatalf("CarveGeneration on an unknown obstacle = %v, want ErrObstacleUnknown", err)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testNavMeshConfig()
	board := newNavMeshBoard(t, cfg)
	wider := cfg
	wider.MaxObstacles = 16
	wider.CompactBudget = 4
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
	if generation := meshGeneration(t, board); generation != 2 {
		t.Fatalf("MeshGeneration() = %d, want 2 after one accepted configuration", generation)
	}
	second := wider
	second.RegionSize = 2
	if err := board.Configure(second); err != nil {
		t.Fatalf("Configure region size: %v", err)
	}
	if got, err := board.Config(); err != nil || got != second {
		t.Fatalf("Config() = %+v, %v, want %+v", got, err, second)
	}
	if generation := meshGeneration(t, board); generation != 3 {
		t.Fatalf("MeshGeneration() = %d, want 3", generation)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testNavMeshConfig()
	board := newNavMeshBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.NavMeshConfig
	}{
		{"zero width", impl.NavMeshConfig{Width: 0, Height: 4, MaxObstacles: 2, RegionSize: 2, CompactBudget: 2}},
		{"negative height", impl.NavMeshConfig{Width: 4, Height: -1, MaxObstacles: 2, RegionSize: 2, CompactBudget: 2}},
		{"zero obstacles", impl.NavMeshConfig{Width: 4, Height: 4, MaxObstacles: 0, RegionSize: 2, CompactBudget: 2}},
		{"zero region", impl.NavMeshConfig{Width: 4, Height: 4, MaxObstacles: 2, RegionSize: 0, CompactBudget: 2}},
		{"zero budget", impl.NavMeshConfig{Width: 4, Height: 4, MaxObstacles: 2, RegionSize: 2, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got, err := board.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, %v, want %+v", got, err, cfg)
	}
	if generation := meshGeneration(t, board); generation != 1 {
		t.Fatalf("MeshGeneration() after rejected configurations = %d, want 1", generation)
	}
	wider := cfg
	wider.MaxObstacles = 12
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if generation := meshGeneration(t, board); generation != 2 {
		t.Fatalf("MeshGeneration() = %d, want 2 after one accepted configuration", generation)
	}
}

func TestAddObstacles(t *testing.T) {
	board := newNavMeshBoard(t, testNavMeshConfig())
	first := addNavObstacle(t, board, "obstacle-a", 1, 1, 2, 2)
	if first.ObstacleID != "obstacle-a" || first.X != 1 || first.Y != 1 || first.Width != 2 || first.Height != 2 || first.Carved || first.CarveGeneration != 0 {
		t.Fatalf("AddObstacle = %+v, want an uncarved two by two obstacle at 1,1", first)
	}
	addNavObstacle(t, board, "obstacle-b", 6, 2, 2, 3)
	obstacle, ok, err := board.Obstacle("obstacle-b")
	if err != nil {
		t.Fatalf("Obstacle(obstacle-b): %v", err)
	}
	if !ok || obstacle.X != 6 || obstacle.Y != 2 || obstacle.Width != 2 || obstacle.Height != 3 {
		t.Fatalf("Obstacle(obstacle-b) = %+v/%v, want the registered rectangle", obstacle, ok)
	}
	obstacles, err := board.Obstacles()
	if err != nil {
		t.Fatalf("Obstacles(): %v", err)
	}
	if len(obstacles) != 2 || obstacles[0].ObstacleID != "obstacle-a" || obstacles[1].ObstacleID != "obstacle-b" {
		t.Fatalf("Obstacles() = %+v, want both obstacles in ascending order", obstacles)
	}
	if stats := navMeshStats(t, board); stats.Obstacles != 2 || stats.Carved != 0 || stats.Revision == 0 {
		t.Fatalf("Stats() = %+v, want two obstacles and no carves", stats)
	}
}

func TestCarveBlocksCellsAndMoveRestoresThem(t *testing.T) {
	cfg := testNavMeshConfig()
	board := newNavMeshBoard(t, cfg)
	addNavObstacle(t, board, "obstacle-a", 1, 1, 2, 2)
	carved := carveNavObstacle(t, board, "obstacle-a")
	if carved.Cells != 4 || carved.Generation != 1 || carved.MeshGeneration != 2 {
		t.Fatalf("Carve = %+v, want four cells at carve generation 1 and mesh generation 2", carved)
	}
	obstacle, ok, err := board.Obstacle("obstacle-a")
	if err != nil || !ok {
		t.Fatalf("Obstacle(obstacle-a) = %+v/%v/%v", obstacle, ok, err)
	}
	if !obstacle.Carved || obstacle.CarveGeneration != carved.Generation {
		t.Fatalf("Obstacle(obstacle-a) = %+v, want the carve recorded on the obstacle", obstacle)
	}
	for _, cell := range [][2]int{{1, 1}, {2, 1}, {1, 2}, {2, 2}} {
		blocked, err := board.Blocked(cell[0], cell[1])
		if err != nil {
			t.Fatalf("Blocked(%d, %d): %v", cell[0], cell[1], err)
		}
		if !blocked {
			t.Fatalf("Blocked(%d, %d) = false, want the carved cell", cell[0], cell[1])
		}
		walkable, err := board.Walkable(cell[0], cell[1])
		if err != nil || walkable {
			t.Fatalf("Walkable(%d, %d) = %v/%v, want a carved cell", cell[0], cell[1], walkable, err)
		}
	}
	records, err := board.Carved()
	if err != nil {
		t.Fatalf("Carved(): %v", err)
	}
	if len(records) != 1 || records[0].ObstacleID != "obstacle-a" || records[0].Cells != 4 || records[0].Generation != 1 {
		t.Fatalf("Carved() = %+v, want the four cell carve", records)
	}
	region, err := board.RegionAt(1, 1)
	if err != nil {
		t.Fatalf("RegionAt(1, 1): %v", err)
	}
	if region.Carved < 1 || region.Cells < 1 {
		t.Fatalf("RegionAt(1, 1) = %+v, want the carved cell counted in its region", region)
	}
	moved := moveNavObstacle(t, board, "obstacle-a", 5, 3)
	if moved.X != 5 || moved.Y != 3 || !moved.Carved {
		t.Fatalf("MoveObstacle = %+v, want the carved obstacle at 5,3", moved)
	}
	oldBlocked, err := board.Blocked(1, 1)
	if err != nil {
		t.Fatalf("Blocked(1, 1) after MoveObstacle: %v", err)
	}
	if oldBlocked {
		t.Fatal("Blocked(1, 1) = true after the obstacle moved away")
	}
	newBlocked, err := board.Blocked(5, 3)
	if err != nil {
		t.Fatalf("Blocked(5, 3) after MoveObstacle: %v", err)
	}
	if !newBlocked {
		t.Fatal("Blocked(5, 3) = false after the obstacle moved there")
	}
	records, err = board.Carved()
	if err != nil {
		t.Fatalf("Carved() after MoveObstacle: %v", err)
	}
	if len(records) != 1 || records[0].Cells != 4 || records[0].Generation == 0 {
		t.Fatalf("Carved() after MoveObstacle = %+v, want the carve recorded at the new origin", records)
	}
	if stats := navMeshStats(t, board); stats.Carves != 1 || stats.Moves != 1 || stats.Carved != 1 {
		t.Fatalf("Stats() = %+v, want one carve and one move", stats)
	}
}

func TestPathAroundCarvedObstacle(t *testing.T) {
	board := newNavMeshBoard(t, testNavMeshConfig())
	addNavObstacle(t, board, "obstacle-a", 4, 0, 1, 5)
	carveNavObstacle(t, board, "obstacle-a")
	first := navPath(t, board, 0, 2, 8, 2)
	if first.Length < 9 {
		t.Fatalf("Path length = %d, want a detour around the carved wall", first.Length)
	}
	if len(first.Steps) != first.Length {
		t.Fatalf("Path has %d steps but length %d", len(first.Steps), first.Length)
	}
	if first.FromX != 0 || first.FromY != 2 || first.ToX != 8 || first.ToY != 2 {
		t.Fatalf("Path = %+v, want the requested endpoints", first)
	}
	if first.Steps[0].X != 0 || first.Steps[0].Y != 2 || first.Steps[first.Length-1].X != 8 || first.Steps[first.Length-1].Y != 2 {
		t.Fatalf("Path endpoints = %+v..%+v, want 0,2 to 8,2", first.Steps[0], first.Steps[first.Length-1])
	}
	for _, step := range first.Steps {
		walkable, err := board.Walkable(step.X, step.Y)
		if err != nil {
			t.Fatalf("Walkable(%d, %d): %v", step.X, step.Y, err)
		}
		if !walkable {
			t.Fatalf("Path crosses the carved cell %d,%d", step.X, step.Y)
		}
	}
	if first.Cached {
		t.Fatal("first Path reported a cached route")
	}
	second := navPath(t, board, 0, 2, 8, 2)
	if !second.Cached || second.Length != first.Length {
		t.Fatalf("second Path = %+v, want the cached route", second)
	}
	reachable, err := board.Reachable(0, 2, 8, 2, meshGeneration(t, board))
	if err != nil {
		t.Fatalf("Reachable: %v", err)
	}
	if !reachable {
		t.Fatal("Reachable = false, want a route around the wall")
	}
	stats := navMeshStats(t, board)
	if stats.Paths != 2 || stats.Carves != 1 {
		t.Fatalf("Stats() = %+v, want two path queries and one carve", stats)
	}
}

func TestUncarveRestoresTheMesh(t *testing.T) {
	board := newNavMeshBoard(t, testNavMeshConfig())
	addNavObstacle(t, board, "obstacle-a", 2, 2, 2, 2)
	carved := carveNavObstacle(t, board, "obstacle-a")
	uncarved := uncarveNavObstacle(t, board, "obstacle-a")
	if uncarved.Cells != carved.Cells || uncarved.ObstacleID != "obstacle-a" {
		t.Fatalf("Uncarve = %+v, want the four cells released", uncarved)
	}
	blocked, err := board.Blocked(2, 2)
	if err != nil {
		t.Fatalf("Blocked(2, 2) after Uncarve: %v", err)
	}
	if blocked {
		t.Fatal("Blocked(2, 2) = true after the obstacle was uncarved")
	}
	walkable, err := board.Walkable(2, 2)
	if err != nil || !walkable {
		t.Fatalf("Walkable(2, 2) after Uncarve = %v/%v, want a walkable cell", walkable, err)
	}
	records, err := board.Carved()
	if err != nil {
		t.Fatalf("Carved(): %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("Carved() = %+v, want nothing carved", records)
	}
	generation, err := board.CarveGeneration("obstacle-a")
	if err != nil {
		t.Fatalf("CarveGeneration(obstacle-a): %v", err)
	}
	if generation != 0 {
		t.Fatalf("CarveGeneration(obstacle-a) = %d, want 0 after the uncarve", generation)
	}
	if _, err := board.RemoveObstacle("obstacle-a"); err != nil {
		t.Fatalf("RemoveObstacle: %v", err)
	}
	obstacles, err := board.Obstacles()
	if err != nil || len(obstacles) != 0 {
		t.Fatalf("Obstacles() = %+v/%v, want none", obstacles, err)
	}
	if stats := navMeshStats(t, board); stats.Uncaves != 1 || stats.Carved != 0 || stats.Obstacles != 0 {
		t.Fatalf("Stats() = %+v, want one uncarve and no obstacles", stats)
	}
}

func TestRejectInvalidObstacles(t *testing.T) {
	board := newNavMeshBoard(t, testNavMeshConfig())
	if _, err := board.AddObstacle("", 1, 1, 1, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddObstacle with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddObstacle("obstacle-a", -1, 1, 1, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddObstacle at a negative origin = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddObstacle("obstacle-a", 1, 1, 0, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddObstacle with zero width = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddObstacle("obstacle-a", 1, 1, 1, -2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddObstacle with negative height = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddObstacle("obstacle-a", 11, 1, 2, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddObstacle beyond the mesh = %v, want ErrInvalidArgument", err)
	}
	addNavObstacle(t, board, "obstacle-a", 1, 1, 2, 2)
	if _, err := board.AddObstacle("obstacle-a", 4, 4, 1, 1); !errors.Is(err, impl.ErrObstacleExists) {
		t.Fatalf("duplicate AddObstacle = %v, want ErrObstacleExists", err)
	}
	if _, err := board.RemoveObstacle("obstacle-x"); !errors.Is(err, impl.ErrObstacleUnknown) {
		t.Fatalf("RemoveObstacle on an unknown obstacle = %v, want ErrObstacleUnknown", err)
	}
	if _, ok, err := board.Obstacle("obstacle-x"); err != nil || ok {
		t.Fatalf("Obstacle(obstacle-x) = %v/%v, want an unknown obstacle", ok, err)
	}
	if stats := navMeshStats(t, board); stats.Rejected < 6 || stats.Obstacles != 1 {
		t.Fatalf("Stats() = %+v, want the rejected obstacles counted", stats)
	}
}

func TestRejectCarveAndUncarveTransitions(t *testing.T) {
	board := newNavMeshBoard(t, testNavMeshConfig())
	addNavObstacle(t, board, "obstacle-a", 1, 1, 2, 2)
	if _, err := board.Carve("obstacle-x", meshGeneration(t, board)); !errors.Is(err, impl.ErrObstacleUnknown) {
		t.Fatalf("Carve on an unknown obstacle = %v, want ErrObstacleUnknown", err)
	}
	carveNavObstacle(t, board, "obstacle-a")
	if _, err := board.Carve("obstacle-a", meshGeneration(t, board)); !errors.Is(err, impl.ErrObstacleCarved) {
		t.Fatalf("repeated Carve = %v, want ErrObstacleCarved", err)
	}
	if _, err := board.RemoveObstacle("obstacle-a"); !errors.Is(err, impl.ErrObstacleCarved) {
		t.Fatalf("RemoveObstacle on a carved obstacle = %v, want ErrObstacleCarved", err)
	}
	uncarveNavObstacle(t, board, "obstacle-a")
	if _, err := board.Uncarve("obstacle-a", 1, meshGeneration(t, board)); !errors.Is(err, impl.ErrObstacleClear) {
		t.Fatalf("repeated Uncarve = %v, want ErrObstacleClear", err)
	}
	if stats := navMeshStats(t, board); stats.Rejected < 4 || stats.Carves != 1 || stats.Uncaves != 1 {
		t.Fatalf("Stats() = %+v, want the rejected transitions counted", stats)
	}
}

func TestRejectPathAndRegionInput(t *testing.T) {
	board := newNavMeshBoard(t, testNavMeshConfig())
	addNavObstacle(t, board, "obstacle-a", 4, 0, 1, 6)
	carveNavObstacle(t, board, "obstacle-a")
	if _, err := board.Path(0, 2, 8, 2, meshGeneration(t, board)); !errors.Is(err, impl.ErrUnreachable) {
		t.Fatalf("Path across a full wall = %v, want ErrUnreachable", err)
	}
	if _, err := board.Path(-1, 0, 3, 3, meshGeneration(t, board)); !errors.Is(err, impl.ErrCellOutOfRange) && !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Path with a negative origin = %v, want a range or argument error", err)
	}
	if _, err := board.Path(0, 0, 12, 2, meshGeneration(t, board)); !errors.Is(err, impl.ErrCellOutOfRange) {
		t.Fatalf("Path beyond the mesh = %v, want ErrCellOutOfRange", err)
	}
	if _, err := board.Path(4, 2, 8, 2, meshGeneration(t, board)); !errors.Is(err, impl.ErrCellBlocked) {
		t.Fatalf("Path from a carved cell = %v, want ErrCellBlocked", err)
	}
	if _, err := board.RegionAt(12, 0); !errors.Is(err, impl.ErrCellOutOfRange) {
		t.Fatalf("RegionAt beyond the mesh = %v, want ErrCellOutOfRange", err)
	}
	if _, err := board.Blocked(-1, 0); !errors.Is(err, impl.ErrCellOutOfRange) {
		t.Fatalf("Blocked beyond the mesh = %v, want ErrCellOutOfRange", err)
	}
	if reachable, err := board.Reachable(0, 2, 8, 2, meshGeneration(t, board)); err != nil {
		t.Fatalf("Reachable: %v", err)
	} else if reachable {
		t.Fatal("Reachable across a full wall = true, want false")
	}
	if stats := navMeshStats(t, board); stats.Rejected < 6 {
		t.Fatalf("Stats() = %+v, want the rejected queries counted", stats)
	}
}

func TestObstacleCapacity(t *testing.T) {
	cfg := testNavMeshConfig()
	cfg.MaxObstacles = 2
	board := newNavMeshBoard(t, cfg)
	addNavObstacle(t, board, "obstacle-a", 0, 0, 1, 1)
	addNavObstacle(t, board, "obstacle-b", 2, 0, 1, 1)
	if _, err := board.AddObstacle("obstacle-c", 4, 0, 1, 1); !errors.Is(err, impl.ErrObstacleLimit) {
		t.Fatalf("AddObstacle beyond MaxObstacles = %v, want ErrObstacleLimit", err)
	}
	if _, err := board.RemoveObstacle("obstacle-a"); err != nil {
		t.Fatalf("RemoveObstacle: %v", err)
	}
	addNavObstacle(t, board, "obstacle-c", 4, 0, 1, 1)
	if _, err := board.AddObstacle("obstacle-d", 6, 0, 1, 1); !errors.Is(err, impl.ErrObstacleLimit) {
		t.Fatalf("AddObstacle after refilling the capacity = %v, want ErrObstacleLimit", err)
	}
	stats := navMeshStats(t, board)
	if stats.Obstacles != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two obstacles and two rejections", stats)
	}
}

func TestCompactRespectsBudget(t *testing.T) {
	cfg := testNavMeshConfig()
	cfg.Width = 6
	cfg.Height = 4
	cfg.RegionSize = 3
	cfg.CompactBudget = 2
	board := newNavMeshBoard(t, cfg)
	addNavObstacle(t, board, "obstacle-a", 1, 1, 1, 1)
	carveNavObstacle(t, board, "obstacle-a")
	navPath(t, board, 0, 0, 5, 3)
	if cached, err := board.CachedPaths(); err != nil || cached != 1 {
		t.Fatalf("CachedPaths() = %d/%v, want 1", cached, err)
	}
	generation := meshGeneration(t, board)
	inspected := 0
	for pass := 0; pass < 2; pass++ {
		report, err := board.Compact()
		if err != nil {
			t.Fatalf("Compact pass %d: %v", pass, err)
		}
		if report.Inspected < 1 || report.Inspected > cfg.CompactBudget {
			t.Fatalf("Compact pass %d inspected %d regions, want between 1 and %d", pass, report.Inspected, cfg.CompactBudget)
		}
		if report.Regions != 4 {
			t.Fatalf("Compact pass %d reports %d regions, want 4", pass, report.Regions)
		}
		if report.Dropped != 0 {
			t.Fatalf("Compact pass %d dropped %d routes, want none", pass, report.Dropped)
		}
		if report.BudgetLeft != cfg.CompactBudget-report.Inspected {
			t.Fatalf("Compact pass %d budget left = %d, want %d", pass, report.BudgetLeft, cfg.CompactBudget-report.Inspected)
		}
		if report.Generation != generation {
			t.Fatalf("Compact pass %d generation = %d, want %d", pass, report.Generation, generation)
		}
		inspected += report.Inspected
	}
	if inspected != 4 {
		t.Fatalf("two compaction passes inspected %d regions, want every region once", inspected)
	}
	dropped, err := board.ClearCache()
	if err != nil {
		t.Fatalf("ClearCache: %v", err)
	}
	if dropped != 1 {
		t.Fatalf("ClearCache() = %d, want one dropped route", dropped)
	}
	if cached, err := board.CachedPaths(); err != nil || cached != 0 {
		t.Fatalf("CachedPaths() = %d/%v, want 0", cached, err)
	}
	if stats := navMeshStats(t, board); stats.Compactions != 2 || stats.Paths != 1 {
		t.Fatalf("Stats() = %+v, want two compactions and one path", stats)
	}
}

func TestSnapshotRoundTripKeepsCarves(t *testing.T) {
	cfg := testNavMeshConfig()
	board := newNavMeshBoard(t, cfg)
	addNavObstacle(t, board, "obstacle-a", 1, 1, 2, 2)
	addNavObstacle(t, board, "obstacle-b", 6, 2, 2, 3)
	carved := carveNavObstacle(t, board, "obstacle-a")
	navPath(t, board, 0, 0, 8, 0)
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewNavMeshCarveBoard(impl.NavMeshConfig{Width: 4, Height: 4, MaxObstacles: 1, RegionSize: 1, CompactBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got, err := fresh.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after Restore = %+v, %v, want %+v", got, err, cfg)
	}
	obstacles, err := fresh.Obstacles()
	if err != nil {
		t.Fatalf("Obstacles() after Restore: %v", err)
	}
	if len(obstacles) != 2 {
		t.Fatalf("Obstacles() after Restore = %+v, want two obstacles", obstacles)
	}
	records, err := fresh.Carved()
	if err != nil {
		t.Fatalf("Carved() after Restore: %v", err)
	}
	if len(records) != 1 || records[0].ObstacleID != "obstacle-a" || records[0].Generation != carved.Generation || records[0].Cells != 4 {
		t.Fatalf("Carved() after Restore = %+v, want the restored carve", records)
	}
	blocked, err := fresh.Blocked(1, 1)
	if err != nil || !blocked {
		t.Fatalf("Blocked(1, 1) after Restore = %v/%v, want the restored carve", blocked, err)
	}
	if generation := meshGeneration(t, fresh); generation != carved.MeshGeneration {
		t.Fatalf("MeshGeneration() after Restore = %d, want %d", generation, carved.MeshGeneration)
	}
	if cached, err := fresh.CachedPaths(); err != nil || cached != 0 {
		t.Fatalf("CachedPaths() after Restore = %d/%v, want an empty cache", cached, err)
	}
	second := carveNavObstacle(t, fresh, "obstacle-b")
	if second.Cells != 6 {
		t.Fatalf("Carve after Restore = %+v, want six cells", second)
	}
	route := navPath(t, fresh, 0, 5, 8, 5)
	if route.Length < 9 {
		t.Fatalf("Path after Restore length = %d, want a route around the carved cells", route.Length)
	}
	stats := navMeshStats(t, fresh)
	if stats.Obstacles != 2 || stats.Carved != 2 || stats.Carves != 2 {
		t.Fatalf("Stats() after Restore = %+v, want the restored board plus one carve", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newNavMeshBoard(t, testNavMeshConfig())
	addNavObstacle(t, board, "obstacle-a", 1, 1, 2, 2)
	carved := carveNavObstacle(t, board, "obstacle-a")
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-navmesh-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		obstacles, err := board.Obstacles()
		if err != nil || len(obstacles) != 1 {
			t.Fatalf("Obstacles() after rejected payload %d = %+v/%v, want the live obstacle", i, obstacles, err)
		}
		blocked, err := board.Blocked(1, 1)
		if err != nil || !blocked {
			t.Fatalf("Blocked(1, 1) after rejected payload %d = %v/%v, want the live carve", i, blocked, err)
		}
		if generation := meshGeneration(t, board); generation != carved.MeshGeneration {
			t.Fatalf("MeshGeneration() after rejected payload %d = %d, want %d", i, generation, carved.MeshGeneration)
		}
	}
	uncarveNavObstacle(t, board, "obstacle-a")
	if stats := navMeshStats(t, board); stats.Uncaves != 1 || stats.Carved != 0 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live board usable", stats)
	}
}

func TestParallelSeparateObstacles(t *testing.T) {
	cfg := testNavMeshConfig()
	cfg.MaxObstacles = 8
	board := newNavMeshBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(number int) {
			defer wg.Done()
			obstacleID := fmt.Sprintf("obstacle-%d", number)
			if _, err := board.AddObstacle(obstacleID, number*2, 0, 1, 1); err != nil {
				failures <- fmt.Errorf("AddObstacle(%s): %w", obstacleID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel obstacle: %v", err)
	}
	obstacles, err := board.Obstacles()
	if err != nil {
		t.Fatalf("Obstacles(): %v", err)
	}
	if len(obstacles) != 6 {
		t.Fatalf("Obstacles() = %+v, want six obstacles", obstacles)
	}
	for i := 0; i < 6; i++ {
		obstacleID := fmt.Sprintf("obstacle-%d", i)
		carveNavObstacle(t, board, obstacleID)
		blocked, err := board.Blocked(i*2, 0)
		if err != nil {
			t.Fatalf("Blocked(%d, 0): %v", i*2, err)
		}
		if !blocked {
			t.Fatalf("Blocked(%d, 0) = false, want the carved cell", i*2)
		}
	}
	records, err := board.Carved()
	if err != nil {
		t.Fatalf("Carved(): %v", err)
	}
	if len(records) != 6 {
		t.Fatalf("Carved() = %+v, want six carves", records)
	}
	stats := navMeshStats(t, board)
	if stats.Obstacles != 6 || stats.Carved != 6 || stats.Carves != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six carved obstacles", stats)
	}
}
