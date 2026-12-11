package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-puzzle-hint-budget"
)

func testHintConfig() impl.PuzzleConfig {
	return impl.PuzzleConfig{
		MaxPuzzles: 8,
		MaxSteps:   8,
		MaxHints:   2,
	}
}

func newTestHintLedger(t *testing.T) *impl.PuzzleHintLedger {
	t.Helper()
	return impl.NewPuzzleHintLedger(testHintConfig())
}

func addTestPuzzle(t *testing.T, l *impl.PuzzleHintLedger, id string, steps int) impl.Puzzle {
	t.Helper()
	puzzle, err := l.AddPuzzle(id, "riddle", steps)
	if err != nil {
		t.Fatalf("AddPuzzle(%q) failed: %v", id, err)
	}
	return puzzle
}

func grantTestHints(t *testing.T, l *impl.PuzzleHintLedger, player string, amount int64) {
	t.Helper()
	if _, err := l.GrantHints(player, amount); err != nil {
		t.Fatalf("GrantHints(%q) failed: %v", player, err)
	}
}

func TestAddPuzzleRecordsDefinition(t *testing.T) {
	l := newTestHintLedger(t)
	puzzle := addTestPuzzle(t, l, "puzzle-1", 3)
	if puzzle.ID != "puzzle-1" || puzzle.Name != "riddle" || puzzle.Steps != 3 ||
		puzzle.Progress != 0 || puzzle.Revealed != 0 || puzzle.Hints != 0 || puzzle.State != impl.PuzzleOpen {
		t.Fatalf("puzzle = %+v, want an untouched three-step puzzle", puzzle)
	}
	stored, ok := l.Puzzle("puzzle-1")
	if !ok || stored.Steps != 3 || stored.State != impl.PuzzleOpen {
		t.Fatalf("stored puzzle = %+v/%v, want the open puzzle", stored, ok)
	}
	if got := l.Progress("puzzle-1"); got != 0 {
		t.Fatalf("progress = %d, want 0", got)
	}
	if stats := l.Stats(); stats.Puzzles != 1 || stats.StepsSolved != 0 {
		t.Fatalf("stats = %+v, want one untouched puzzle", stats)
	}
}

func TestConfigureReplacesPuzzleBounds(t *testing.T) {
	l := newTestHintLedger(t)
	cfg := impl.PuzzleConfig{
		MaxPuzzles: 12,
		MaxSteps:   16,
		MaxHints:   4,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		addTestPuzzle(t, l, fmt.Sprintf("puzzle-cfg-%02d", i), 4)
	}
	if stats := l.Stats(); stats.Puzzles != 12 {
		t.Fatalf("stats = %+v, want twelve puzzles", stats)
	}
}

func TestGrantHintsIncreasesWallet(t *testing.T) {
	l := newTestHintLedger(t)
	balance, err := l.GrantHints("alice", 5)
	if err != nil {
		t.Fatalf("GrantHints failed: %v", err)
	}
	if balance != 5 || l.Hints("alice") != 5 {
		t.Fatalf("balance = %d/%d, want 5", balance, l.Hints("alice"))
	}
	balance, err = l.GrantHints("alice", 2)
	if err != nil {
		t.Fatalf("second GrantHints failed: %v", err)
	}
	if balance != 7 || l.Hints("alice") != 7 {
		t.Fatalf("balance = %d/%d, want 7", balance, l.Hints("alice"))
	}
	if got := l.Hints("bob"); got != 0 {
		t.Fatalf("bob hints = %d, want 0", got)
	}
}

func TestSolveStepAdvancesProgress(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	puzzle, err := l.SolveStep("puzzle-1")
	if err != nil {
		t.Fatalf("SolveStep failed: %v", err)
	}
	if puzzle.Progress != 1 || puzzle.State != impl.PuzzleOpen {
		t.Fatalf("puzzle = %+v, want one solved step and still open", puzzle)
	}
	puzzle, err = l.SolveStep("puzzle-1")
	if err != nil {
		t.Fatalf("second SolveStep failed: %v", err)
	}
	if puzzle.Progress != 2 || puzzle.State != impl.PuzzleOpen {
		t.Fatalf("puzzle = %+v, want two solved steps and still open", puzzle)
	}
	if stats := l.Stats(); stats.StepsSolved != 2 {
		t.Fatalf("stats = %+v, want two solved steps", stats)
	}
}

func TestRevealSpendsHintToken(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	grantTestHints(t, l, "alice", 5)
	hint, err := l.Reveal("puzzle-1", "alice", 1000)
	if err != nil {
		t.Fatalf("Reveal failed: %v", err)
	}
	if hint.PuzzleID != "puzzle-1" || hint.Step != 0 || hint.At != 1000 {
		t.Fatalf("hint = %+v, want the hint for step zero at 1000", hint)
	}
	if got := l.Hints("alice"); got != 4 {
		t.Fatalf("alice hints = %d, want 4 after spending one", got)
	}
	if got := l.Revealed("puzzle-1"); got != 1 {
		t.Fatalf("revealed = %d, want 1", got)
	}
	stored, ok := l.HintAt("puzzle-1", 0)
	if !ok || stored.At != 1000 {
		t.Fatalf("stored hint = %+v/%v, want the step-zero hint", stored, ok)
	}
	if stats := l.Stats(); stats.HintsRevealed != 1 || stats.TokensSpent != 1 {
		t.Fatalf("stats = %+v, want one hint and one token spent", stats)
	}
}

func TestSolveAllStepsMarksSolved(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	for i := 0; i < 3; i++ {
		if _, err := l.SolveStep("puzzle-1"); err != nil {
			t.Fatalf("SolveStep %d failed: %v", i, err)
		}
	}
	puzzle, ok := l.Puzzle("puzzle-1")
	if !ok || puzzle.Progress != 3 || puzzle.State != impl.PuzzleSolved {
		t.Fatalf("puzzle = %+v/%v, want solved after three steps", puzzle, ok)
	}
	if !l.Solved("puzzle-1") {
		t.Fatalf("puzzle must be solved")
	}
	if active := l.ActivePuzzles(); len(active) != 0 {
		t.Fatalf("active = %+v, want none", active)
	}
	if solved := l.SolvedPuzzles(); len(solved) != 1 || solved[0] != "puzzle-1" {
		t.Fatalf("solved = %+v, want puzzle-1", solved)
	}
}

func TestRevealTracksCurrentStep(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	grantTestHints(t, l, "alice", 5)
	if _, err := l.SolveStep("puzzle-1"); err != nil {
		t.Fatalf("SolveStep failed: %v", err)
	}
	hint, err := l.Reveal("puzzle-1", "alice", 1010)
	if err != nil {
		t.Fatalf("Reveal failed: %v", err)
	}
	if hint.Step != 1 {
		t.Fatalf("hint = %+v, want the hint for step one", hint)
	}
	if _, ok := l.HintAt("puzzle-1", 0); ok {
		t.Fatalf("step zero must not have a hint")
	}
	if stored, ok := l.HintAt("puzzle-1", 1); !ok || stored.At != 1010 {
		t.Fatalf("stored hint = %+v/%v, want the step-one hint", stored, ok)
	}
	if hints := l.HintsOf("puzzle-1"); len(hints) != 1 || hints[0].Step != 1 {
		t.Fatalf("hints = %+v, want only step one", hints)
	}
}

func TestRevealRejectsDuplicate(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	grantTestHints(t, l, "alice", 5)
	if _, err := l.Reveal("puzzle-1", "alice", 1000); err != nil {
		t.Fatalf("first reveal failed: %v", err)
	}
	if _, err := l.Reveal("puzzle-1", "alice", 1010); !errors.Is(err, impl.ErrAlreadyRevealed) {
		t.Fatalf("duplicate reveal error = %v, want ErrAlreadyRevealed", err)
	}
	if got := l.Hints("alice"); got != 4 {
		t.Fatalf("alice hints = %d, want only one spent", got)
	}
	if got := l.Revealed("puzzle-1"); got != 1 {
		t.Fatalf("revealed = %d, want 1", got)
	}
}

func TestRevealRejectsNoHints(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	if _, err := l.Reveal("puzzle-1", "alice", 1000); !errors.Is(err, impl.ErrNoHints) {
		t.Fatalf("no hints error = %v, want ErrNoHints", err)
	}
	if got := l.Revealed("puzzle-1"); got != 0 {
		t.Fatalf("revealed = %d, want 0", got)
	}
	if hints := l.HintsOf("puzzle-1"); len(hints) != 0 {
		t.Fatalf("hints = %+v, want none", hints)
	}
}

func TestRevealRejectsUnknownPuzzle(t *testing.T) {
	l := newTestHintLedger(t)
	grantTestHints(t, l, "alice", 5)
	if _, err := l.Reveal("puzzle-missing", "alice", 1000); !errors.Is(err, impl.ErrPuzzleNotFound) {
		t.Fatalf("unknown reveal error = %v, want ErrPuzzleNotFound", err)
	}
	if _, err := l.SolveStep("puzzle-missing"); !errors.Is(err, impl.ErrPuzzleNotFound) {
		t.Fatalf("unknown solve error = %v, want ErrPuzzleNotFound", err)
	}
	if got := l.Hints("alice"); got != 5 {
		t.Fatalf("alice hints = %d, want 5", got)
	}
}

func TestAddPuzzleEnforcesPuzzleCap(t *testing.T) {
	cfg := testHintConfig()
	cfg.MaxPuzzles = 2
	l := impl.NewPuzzleHintLedger(cfg)
	addTestPuzzle(t, l, "puzzle-1", 3)
	addTestPuzzle(t, l, "puzzle-2", 3)
	if _, err := l.AddPuzzle("puzzle-3", "riddle", 3); !errors.Is(err, impl.ErrPuzzleCap) {
		t.Fatalf("puzzle cap error = %v, want ErrPuzzleCap", err)
	}
	if stats := l.Stats(); stats.Puzzles != 2 {
		t.Fatalf("stats = %+v, want two puzzles", stats)
	}
}

func TestRevealEnforcesHintCap(t *testing.T) {
	cfg := testHintConfig()
	cfg.MaxHints = 2
	l := impl.NewPuzzleHintLedger(cfg)
	addTestPuzzle(t, l, "puzzle-1", 3)
	grantTestHints(t, l, "alice", 5)
	if _, err := l.Reveal("puzzle-1", "alice", 1000); err != nil {
		t.Fatalf("first reveal failed: %v", err)
	}
	if _, err := l.SolveStep("puzzle-1"); err != nil {
		t.Fatalf("first solve failed: %v", err)
	}
	if _, err := l.Reveal("puzzle-1", "alice", 1010); err != nil {
		t.Fatalf("second reveal failed: %v", err)
	}
	if _, err := l.SolveStep("puzzle-1"); err != nil {
		t.Fatalf("second solve failed: %v", err)
	}
	if _, err := l.Reveal("puzzle-1", "alice", 1020); !errors.Is(err, impl.ErrHintCap) {
		t.Fatalf("hint cap error = %v, want ErrHintCap", err)
	}
	if got := l.Hints("alice"); got != 3 {
		t.Fatalf("alice hints = %d, want only two spent", got)
	}
	if got := l.Revealed("puzzle-1"); got != 2 {
		t.Fatalf("revealed = %d, want 2", got)
	}
}

func TestSnapshotRestoresProgressAndWallet(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	grantTestHints(t, l, "alice", 5)
	if _, err := l.Reveal("puzzle-1", "alice", 1000); err != nil {
		t.Fatalf("Reveal failed: %v", err)
	}
	if _, err := l.SolveStep("puzzle-1"); err != nil {
		t.Fatalf("SolveStep failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPuzzleHintLedger(testHintConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	puzzle, ok := restored.Puzzle("puzzle-1")
	if !ok || puzzle.Progress != 1 || puzzle.Revealed != 1 || puzzle.State != impl.PuzzleOpen {
		t.Fatalf("restored puzzle = %+v/%v, want one solved step and one hint", puzzle, ok)
	}
	if got := restored.Hints("alice"); got != 4 {
		t.Fatalf("alice hints = %d, want 4 after restore", got)
	}
	hint, err := restored.Reveal("puzzle-1", "alice", 1010)
	if err != nil {
		t.Fatalf("Reveal after restore failed: %v", err)
	}
	if hint.Step != 1 || restored.Hints("alice") != 3 {
		t.Fatalf("hint = %+v and wallet %d, want step one and three tokens", hint, restored.Hints("alice"))
	}
	if _, err := restored.SolveStep("puzzle-1"); err != nil {
		t.Fatalf("second solve after restore failed: %v", err)
	}
	if _, err := restored.SolveStep("puzzle-1"); err != nil {
		t.Fatalf("third solve after restore failed: %v", err)
	}
	if !restored.Solved("puzzle-1") {
		t.Fatalf("puzzle must be solved after the restored steps")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestHintLedger(t)
	addTestPuzzle(t, l, "puzzle-1", 3)
	grantTestHints(t, l, "alice", 5)
	if _, err := l.Reveal("puzzle-1", "alice", 1000); err != nil {
		t.Fatalf("Reveal failed: %v", err)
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
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := l.Revealed("puzzle-1"); got != 1 {
		t.Fatalf("revealed after rejected restore = %d, want 1", got)
	}
	if got := l.Hints("alice"); got != 4 {
		t.Fatalf("alice hints after rejected restore = %d, want 4", got)
	}
}

func TestConcurrentDistinctPuzzlesAreIsolated(t *testing.T) {
	cfg := testHintConfig()
	cfg.MaxPuzzles = 16
	l := impl.NewPuzzleHintLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		addTestPuzzle(t, l, fmt.Sprintf("puzzle-%02d", i), 3)
		grantTestHints(t, l, fmt.Sprintf("player-%02d", i), 5)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Reveal(fmt.Sprintf("puzzle-%02d", i), fmt.Sprintf("player-%02d", i), 1000)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("puzzle %d reveal failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		puzzle, ok := l.Puzzle(fmt.Sprintf("puzzle-%02d", i))
		if !ok || puzzle.Revealed != 1 || puzzle.Hints != 1 {
			t.Fatalf("puzzle %d = %+v/%v, want one hint", i, puzzle, ok)
		}
		if got := l.Hints(fmt.Sprintf("player-%02d", i)); got != 4 {
			t.Fatalf("player %d hints = %d, want 4", i, got)
		}
	}
	if stats := l.Stats(); stats.HintsRevealed != workers || stats.TokensSpent != int64(workers) {
		t.Fatalf("stats = %+v, want %d hints and tokens", stats, workers)
	}
}
