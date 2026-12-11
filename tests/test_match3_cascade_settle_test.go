package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-match3-cascade-settle"
)

func testCascadeConfig() impl.CascadeConfig {
	return impl.CascadeConfig{
		MaxBoards:   8,
		MaxRows:     6,
		MaxCols:     6,
		MaxMoves:    4,
		MaxCascades: 4,
		RefillToken: "x",
	}
}

func newTestBoards(t *testing.T, cfg impl.CascadeConfig) *impl.CascadeBoard {
	t.Helper()
	return impl.NewCascadeBoard(cfg)
}

func loadBoard(t *testing.T, c *impl.CascadeBoard, id string, rows []string) impl.BoardInfo {
	t.Helper()
	info, err := c.LoadBoard(id, rows)
	if err != nil {
		t.Fatalf("LoadBoard(%q) failed: %v", id, err)
	}
	return info
}

func TestNewCascadeBoardStartsEmpty(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := c.Score("missing"); got != 0 {
		t.Fatalf("Score(missing) = %d, want 0", got)
	}
	info := loadBoard(t, c, "board-1", []string{"abc", "bca", "cab"})
	if info.ID != "board-1" || info.Rows != 3 || info.Cols != 3 || info.MovesLeft != 4 || info.State != impl.BoardReady || info.Generation == 0 {
		t.Fatalf("board = %+v, want a ready three-by-three board with four moves", info)
	}
	if stats := c.Stats(); stats.Boards != 1 || stats.Moves != 0 || stats.Score != 0 {
		t.Fatalf("stats = %+v, want one idle board", stats)
	}
}

func TestConfigureReplacesCascadeLimits(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	cfg := impl.CascadeConfig{MaxBoards: 10, MaxRows: 4, MaxCols: 4, MaxMoves: 5, MaxCascades: 3, RefillToken: "y"}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	loadBoard(t, c, "board-cfg", []string{"abcd", "bcda", "cdab", "dabc"})
	if got := c.Width("board-cfg"); got != 4 {
		t.Fatalf("Width() = %d, want 4", got)
	}
	if got := c.Height("board-cfg"); got != 4 {
		t.Fatalf("Height() = %d, want 4", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	cases := []impl.CascadeConfig{
		{MaxBoards: 0, MaxRows: 6, MaxCols: 6, MaxMoves: 4, MaxCascades: 4, RefillToken: "x"},
		{MaxBoards: 8, MaxRows: 0, MaxCols: 6, MaxMoves: 4, MaxCascades: 4, RefillToken: "x"},
		{MaxBoards: 8, MaxRows: 6, MaxCols: 0, MaxMoves: 4, MaxCascades: 4, RefillToken: "x"},
		{MaxBoards: 8, MaxRows: 6, MaxCols: 6, MaxMoves: 0, MaxCascades: 4, RefillToken: "x"},
		{MaxBoards: 8, MaxRows: 6, MaxCols: 6, MaxMoves: 4, MaxCascades: 0, RefillToken: "x"},
		{MaxBoards: 8, MaxRows: 6, MaxCols: 6, MaxMoves: 4, MaxCascades: 4},
	}
	for i, cfg := range cases {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := c.Config(); got != testCascadeConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestLoadBoardRecordsGrid(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	info := loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	if info.Rows != 3 || info.Cols != 3 || info.MovesLeft != 4 {
		t.Fatalf("board = %+v, want a three-by-three board with four moves", info)
	}
	view, ok := c.BoardView("board-a")
	if !ok || len(view.Rows) != 3 || view.Rows[0] != "abc" || view.Width != 3 || view.Height != 3 {
		t.Fatalf("view = %+v/%v, want the loaded grid", view, ok)
	}
	if token, ok := c.CellAt("board-a", 1, 2); !ok || token != "a" {
		t.Fatalf("CellAt(1,2) = %q/%v, want a", token, ok)
	}
	if row, ok := c.RowString("board-a", 0); !ok || row != "abc" {
		t.Fatalf("RowString(0) = %q/%v, want abc", row, ok)
	}
	if got := c.TokenCount("board-a", "a"); got != 3 {
		t.Fatalf("TokenCount(a) = %d, want 3", got)
	}
	if got := len(c.Positions("board-a", "b")); got != 3 {
		t.Fatalf("len(Positions(b)) = %d, want 3", got)
	}
}

func TestSwapExchangesAdjacentCells(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	before := c.Generation("board-a")
	result, err := c.Swap("board-a", 0, 0, 0, 1)
	if err != nil {
		t.Fatalf("Swap failed: %v", err)
	}
	if !result.Valid || result.Row1 != 0 || result.Col1 != 0 || result.Row2 != 0 || result.Col2 != 1 {
		t.Fatalf("swap = %+v, want an accepted swap of the first two cells", result)
	}
	if got := c.MovesLeft("board-a"); got != 3 {
		t.Fatalf("MovesLeft() = %d, want 3", got)
	}
	if got := c.Generation("board-a"); got <= before {
		t.Fatalf("Generation() = %d, want newer than %d", got, before)
	}
	if token, _ := c.CellAt("board-a", 0, 0); token != "b" {
		t.Fatalf("cell (0,0) = %q, want b", token)
	}
	if token, _ := c.CellAt("board-a", 0, 1); token != "a" {
		t.Fatalf("cell (0,1) = %q, want a", token)
	}
	if last, ok := c.LastSwap("board-a"); !ok || last.Row2 != 0 || last.Col2 != 1 {
		t.Fatalf("LastSwap() = %+v/%v, want the accepted swap", last, ok)
	}
}

func TestResolveSettlesMatchesAndRefills(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	loadBoard(t, c, "board-a", []string{"aaa", "bbb", "ccc"})
	result, err := c.Resolve("board-a")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if result.Cascades < 1 || result.Tiles < 9 || result.Gained <= 0 {
		t.Fatalf("resolve = %+v, want at least one cascade clearing nine tiles", result)
	}
	if got := c.Score("board-a"); got <= 0 {
		t.Fatalf("Score() = %d, want a positive score", got)
	}
	if got := c.CascadeMax("board-a"); got < 1 {
		t.Fatalf("CascadeMax() = %d, want at least 1", got)
	}
	view, ok := c.BoardView("board-a")
	if !ok || len(view.Rows) != 3 {
		t.Fatalf("view = %+v/%v, want the board", view, ok)
	}
	for r, row := range view.Rows {
		if len(row) != 3 {
			t.Fatalf("row %d = %q, want three refilled cells", r, row)
		}
		for col := 0; col < len(row); col++ {
			if row[col] == ' ' {
				t.Fatalf("cell (%d,%d) is empty after resolve", r, col)
			}
		}
	}
	if stats := c.Stats(); stats.Resolved != 1 || stats.Tiles < 9 {
		t.Fatalf("stats = %+v, want one resolve clearing at least nine tiles", stats)
	}
}

func TestAddMovesAndShuffle(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	if err := c.AddMoves("board-a", 2); err != nil {
		t.Fatalf("AddMoves failed: %v", err)
	}
	if got := c.MovesLeft("board-a"); got != 6 {
		t.Fatalf("MovesLeft() = %d, want 6", got)
	}
	before := c.Generation("board-a")
	view, err := c.Shuffle("board-a")
	if err != nil {
		t.Fatalf("Shuffle failed: %v", err)
	}
	if len(view.Rows) != 3 || view.Rows[0] == "" {
		t.Fatalf("view = %+v, want a full shuffled board", view)
	}
	if got := c.Generation("board-a"); got <= before {
		t.Fatalf("Generation() = %d, want newer than %d", got, before)
	}
	if stats := c.Stats(); stats.Shuffles != 1 {
		t.Fatalf("stats = %+v, want one shuffle", stats)
	}
}

func TestSwapRejectsInvalidCoordinates(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	if _, err := c.Swap("board-a", 0, 0, 2, 2); !errors.Is(err, impl.ErrInvalidSwap) {
		t.Fatalf("non-adjacent swap error = %v, want ErrInvalidSwap", err)
	}
	if _, err := c.Swap("board-a", 0, 0, 0, 5); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("out of range swap error = %v, want ErrOutOfRange", err)
	}
	if got := c.MovesLeft("board-a"); got != 4 {
		t.Fatalf("MovesLeft() = %d, want the moves untouched", got)
	}
	if token, _ := c.CellAt("board-a", 0, 0); token != "a" {
		t.Fatalf("cell (0,0) = %q, want a", token)
	}
}

func TestLoadBoardRejectsMalformedGrid(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	if _, err := c.LoadBoard("board-empty", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty board error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.LoadBoard("board-jagged", []string{"abc", "ab"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("jagged board error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.LoadBoard("board-empty-cell", []string{"abc", "a c"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty cell error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestLoadBoardRejectsDuplicateID(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	if _, err := c.LoadBoard("board-a", []string{"def", "efd", "fde"}); !errors.Is(err, impl.ErrBoardExists) {
		t.Fatalf("duplicate board error = %v, want ErrBoardExists", err)
	}
	if row, _ := c.RowString("board-a", 0); row != "abc" {
		t.Fatalf("row = %q, want the original board", row)
	}
}

func TestMoveBudgetEnforced(t *testing.T) {
	cfg := testCascadeConfig()
	cfg.MaxMoves = 1
	c := newTestBoards(t, cfg)
	loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	if _, err := c.Swap("board-a", 0, 0, 0, 1); err != nil {
		t.Fatalf("Swap failed: %v", err)
	}
	if _, err := c.Swap("board-a", 1, 0, 1, 1); !errors.Is(err, impl.ErrNoMoves) {
		t.Fatalf("swap without moves error = %v, want ErrNoMoves", err)
	}
	if got := c.MovesLeft("board-a"); got != 0 {
		t.Fatalf("MovesLeft() = %d, want 0", got)
	}
	if row, _ := c.RowString("board-a", 1); row != "bca" {
		t.Fatalf("row 1 = %q, want the second swap to leave it untouched", row)
	}
}

func TestBoardSizeCapEnforced(t *testing.T) {
	cfg := testCascadeConfig()
	cfg.MaxRows = 3
	cfg.MaxCols = 3
	c := newTestBoards(t, cfg)
	if _, err := c.LoadBoard("board-tall", []string{"abc", "bca", "cab", "abc"}); !errors.Is(err, impl.ErrBoardTooLarge) {
		t.Fatalf("tall board error = %v, want ErrBoardTooLarge", err)
	}
	if _, err := c.LoadBoard("board-wide", []string{"abcd", "bcda", "cdab"}); !errors.Is(err, impl.ErrBoardTooLarge) {
		t.Fatalf("wide board error = %v, want ErrBoardTooLarge", err)
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestSnapshotRestoresBoardAndScore(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	loadBoard(t, c, "board-b", []string{"aaa", "bbb", "ccc"})
	if _, err := c.Swap("board-a", 0, 0, 0, 1); err != nil {
		t.Fatalf("Swap failed: %v", err)
	}
	if _, err := c.Resolve("board-b"); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if err := c.AddMoves("board-a", 1); err != nil {
		t.Fatalf("AddMoves failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCascadeBoard(testCascadeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Score("board-b"); got <= 0 {
		t.Fatalf("restored score = %d, want a positive score", got)
	}
	if got := restored.MovesLeft("board-a"); got != 4 {
		t.Fatalf("restored moves = %d, want 4", got)
	}
	if token, _ := restored.CellAt("board-a", 0, 0); token != "b" {
		t.Fatalf("restored cell = %q, want b", token)
	}
	if _, err := restored.Swap("board-a", 1, 0, 1, 1); err != nil {
		t.Fatalf("Swap after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := newTestBoards(t, testCascadeConfig())
	loadBoard(t, c, "board-a", []string{"abc", "bca", "cab"})
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := c.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := c.Restore([]byte("{not-cascade")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if row, ok := c.RowString("board-a", 0); !ok || row != "abc" {
		t.Fatalf("row after rejected restore = %q/%v, want the original grid", row, ok)
	}
}

func TestConcurrentSwapDifferentBoards(t *testing.T) {
	cfg := testCascadeConfig()
	cfg.MaxBoards = 16
	cfg.MaxMoves = 2
	c := newTestBoards(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		loadBoard(t, c, fmt.Sprintf("board-c%02d", i), []string{"abc", "bca", "cab"})
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = c.Swap(fmt.Sprintf("board-c%02d", i), 0, 0, 0, 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("swap %d failed: %v", i, err)
		}
	}
	if got := c.Stats().Moves; got != workers {
		t.Fatalf("Stats().Moves = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if got := c.MovesLeft(fmt.Sprintf("board-c%02d", i)); got != 1 {
			t.Fatalf("board %d moves = %d, want 1", i, got)
		}
	}
}
