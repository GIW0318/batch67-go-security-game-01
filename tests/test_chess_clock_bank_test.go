package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-chess-clock-bank"
)

func testClockConfig() impl.ClockConfig {
	return impl.ClockConfig{
		MaxGames:  8,
		MaxMoves:  16,
		BaseBank:  100,
		Increment: 2,
	}
}

func newTestBank(t *testing.T) *impl.ChessClockBank {
	t.Helper()
	b := impl.NewChessClockBank(testClockConfig())
	if err := b.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	return b
}

func startTestGame(t *testing.T, b *impl.ChessClockBank, id, white, black string) impl.GameView {
	t.Helper()
	game, err := b.StartGame(id, white, black)
	if err != nil {
		t.Fatalf("StartGame(%q) failed: %v", id, err)
	}
	return game
}

func TestStartGameInitializesClocks(t *testing.T) {
	b := newTestBank(t)
	game := startTestGame(t, b, "game-1", "alice", "bob")
	if game.ID != "game-1" || game.White != "alice" || game.Black != "bob" || game.Turn != "white" ||
		game.State != impl.GameActive || game.MoveCount != 0 {
		t.Fatalf("game = %+v, want an active game with white to move", game)
	}
	white, ok := b.Clock("game-1", "white")
	if !ok || white.Remaining != 100 || white.Increments != 0 {
		t.Fatalf("white clock = %+v/%v, want 100 with no increments", white, ok)
	}
	black, ok := b.Clock("game-1", "black")
	if !ok || black.Remaining != 100 {
		t.Fatalf("black clock = %+v/%v, want 100", black, ok)
	}
	if stats := b.Stats(); stats.Games != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one active game", stats)
	}
}

func TestConfigureReplacesClockBounds(t *testing.T) {
	b := newTestBank(t)
	cfg := impl.ClockConfig{
		MaxGames:  12,
		MaxMoves:  24,
		BaseBank:  200,
		Increment: 5,
	}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		startTestGame(t, b, fmt.Sprintf("game-cfg-%02d", i), "alice", "bob")
	}
	if stats := b.Stats(); stats.Games != 12 || stats.Active != 12 {
		t.Fatalf("stats = %+v, want twelve active games", stats)
	}
}

func TestSetClockAdvancesLogicalTime(t *testing.T) {
	b := impl.NewChessClockBank(testClockConfig())
	if err := b.SetClock(1500); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	startTestGame(t, b, "game-1", "alice", "bob")
	move, err := b.CommitMove("game-1", "white", "e2", "e4", 1505)
	if err != nil {
		t.Fatalf("CommitMove failed: %v", err)
	}
	if move.Spent != 5 {
		t.Fatalf("spent = %d, want 5 ticks from the logical clock", move.Spent)
	}
	if got := b.Remaining("game-1", "white"); got != 97 {
		t.Fatalf("white remaining = %d, want 97 after five ticks and a two-tick increment", got)
	}
}

func TestCommitMoveDebitsAndAddsIncrement(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	move, err := b.CommitMove("game-1", "white", "e2", "e4", 1010)
	if err != nil {
		t.Fatalf("CommitMove failed: %v", err)
	}
	if move.GameID != "game-1" || move.Seq != 1 || move.Side != "white" || move.From != "e2" || move.To != "e4" || move.Spent != 10 {
		t.Fatalf("move = %+v, want the first white move spending ten ticks", move)
	}
	if got := b.Remaining("game-1", "white"); got != 92 {
		t.Fatalf("white remaining = %d, want 92 after ten spent and two gained", got)
	}
	if got := b.Remaining("game-1", "black"); got != 100 {
		t.Fatalf("black remaining = %d, want 100 untouched", got)
	}
	if got := b.MoveCount("game-1"); got != 1 {
		t.Fatalf("move count = %d, want 1", got)
	}
	if moves := b.Moves("game-1"); len(moves) != 1 || moves[0].Side != "white" {
		t.Fatalf("moves = %+v, want the white move", moves)
	}
}

func TestCommitMoveSwitchesTurn(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	if _, err := b.CommitMove("game-1", "white", "e2", "e4", 1010); err != nil {
		t.Fatalf("white move failed: %v", err)
	}
	if got := b.Turn("game-1"); got != "black" {
		t.Fatalf("turn = %q, want black", got)
	}
	if _, err := b.CommitMove("game-1", "black", "e7", "e5", 1020); err != nil {
		t.Fatalf("black move failed: %v", err)
	}
	if got := b.Turn("game-1"); got != "white" {
		t.Fatalf("turn = %q, want white", got)
	}
	if got := b.Remaining("game-1", "black"); got != 92 {
		t.Fatalf("black remaining = %d, want 92 after ten spent and two gained", got)
	}
	if got := b.MoveCount("game-1"); got != 2 {
		t.Fatalf("move count = %d, want 2", got)
	}
}

func TestResignFinishesGame(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	game, err := b.Resign("game-1", "white")
	if err != nil {
		t.Fatalf("Resign failed: %v", err)
	}
	if game.State != impl.GameFinished || game.Winner != "black" {
		t.Fatalf("game = %+v, want black winning by resignation", game)
	}
	if _, err := b.CommitMove("game-1", "black", "e7", "e5", 1010); !errors.Is(err, impl.ErrGameClosed) {
		t.Fatalf("move after resignation error = %v, want ErrGameClosed", err)
	}
	if stats := b.Stats(); stats.Finished != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one finished game", stats)
	}
}

func TestTimeoutExpiresSideToMove(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	game, err := b.Timeout("game-1", 1200)
	if err != nil {
		t.Fatalf("Timeout failed: %v", err)
	}
	if game.State != impl.GameExpired || game.Winner != "black" {
		t.Fatalf("game = %+v, want white expired and black winning", game)
	}
	if got := b.Remaining("game-1", "white"); got != 0 {
		t.Fatalf("white remaining = %d, want 0 after expiry", got)
	}
	if _, err := b.CommitMove("game-1", "white", "e2", "e4", 1201); !errors.Is(err, impl.ErrGameClosed) {
		t.Fatalf("move after expiry error = %v, want ErrGameClosed", err)
	}
	if stats := b.Stats(); stats.Expired != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one expired game", stats)
	}
}

func TestCommitMoveRejectsWrongSide(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	if _, err := b.CommitMove("game-1", "black", "e7", "e5", 1010); !errors.Is(err, impl.ErrWrongSide) {
		t.Fatalf("wrong side error = %v, want ErrWrongSide", err)
	}
	if got := b.Remaining("game-1", "black"); got != 100 {
		t.Fatalf("black remaining = %d, want 100 after the rejected move", got)
	}
	if got := b.Turn("game-1"); got != "white" {
		t.Fatalf("turn = %q, want white", got)
	}
}

func TestCommitMoveRejectsTimeGoingBackward(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	if _, err := b.CommitMove("game-1", "white", "e2", "e4", 1010); err != nil {
		t.Fatalf("white move failed: %v", err)
	}
	if _, err := b.CommitMove("game-1", "black", "e7", "e5", 1005); !errors.Is(err, impl.ErrTimeReversed) {
		t.Fatalf("backward time error = %v, want ErrTimeReversed", err)
	}
	if got := b.Remaining("game-1", "black"); got != 100 {
		t.Fatalf("black remaining = %d, want 100 after the rejected move", got)
	}
	if got := b.MoveCount("game-1"); got != 1 {
		t.Fatalf("move count = %d, want 1", got)
	}
}

func TestCommitMoveRejectsUnknownGame(t *testing.T) {
	b := newTestBank(t)
	if _, err := b.CommitMove("game-missing", "white", "e2", "e4", 1010); !errors.Is(err, impl.ErrGameNotFound) {
		t.Fatalf("unknown move error = %v, want ErrGameNotFound", err)
	}
	if _, err := b.Resign("game-missing", "white"); !errors.Is(err, impl.ErrGameNotFound) {
		t.Fatalf("unknown resign error = %v, want ErrGameNotFound", err)
	}
	if _, err := b.Timeout("game-missing", 1200); !errors.Is(err, impl.ErrGameNotFound) {
		t.Fatalf("unknown timeout error = %v, want ErrGameNotFound", err)
	}
	if _, ok := b.Clock("game-missing", "white"); ok {
		t.Fatalf("unknown clock must not be reported")
	}
	if stats := b.Stats(); stats.Rejections != 3 || stats.Moves != 0 {
		t.Fatalf("stats = %+v, want three rejections and no moves", stats)
	}
}

func TestStartGameEnforcesGameCap(t *testing.T) {
	cfg := testClockConfig()
	cfg.MaxGames = 2
	b := impl.NewChessClockBank(cfg)
	if err := b.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	startTestGame(t, b, "game-1", "alice", "bob")
	startTestGame(t, b, "game-2", "carol", "dave")
	if _, err := b.StartGame("game-3", "eve", "frank"); !errors.Is(err, impl.ErrGameCap) {
		t.Fatalf("game cap error = %v, want ErrGameCap", err)
	}
	if stats := b.Stats(); stats.Games != 2 {
		t.Fatalf("stats = %+v, want two games", stats)
	}
}

func TestCommitMoveEnforcesMoveCap(t *testing.T) {
	cfg := testClockConfig()
	cfg.MaxMoves = 2
	b := impl.NewChessClockBank(cfg)
	if err := b.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	startTestGame(t, b, "game-1", "alice", "bob")
	if _, err := b.CommitMove("game-1", "white", "e2", "e4", 1010); err != nil {
		t.Fatalf("white move failed: %v", err)
	}
	if _, err := b.CommitMove("game-1", "black", "e7", "e5", 1020); err != nil {
		t.Fatalf("black move failed: %v", err)
	}
	if _, err := b.CommitMove("game-1", "white", "g1", "f3", 1030); !errors.Is(err, impl.ErrMoveCap) {
		t.Fatalf("move cap error = %v, want ErrMoveCap", err)
	}
	if got := b.MoveCount("game-1"); got != 2 {
		t.Fatalf("move count = %d, want 2", got)
	}
	if got := b.Remaining("game-1", "white"); got != 94 {
		t.Fatalf("white remaining = %d, want 94 after two moves", got)
	}
}

func TestSnapshotRestoresClocksAndTurn(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	if _, err := b.CommitMove("game-1", "white", "e2", "e4", 1010); err != nil {
		t.Fatalf("white move failed: %v", err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewChessClockBank(testClockConfig())
	if err := restored.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	game, ok := restored.Game("game-1")
	if !ok || game.Turn != "black" || game.MoveCount != 1 || game.State != impl.GameActive {
		t.Fatalf("restored game = %+v/%v, want black to move with one move", game, ok)
	}
	if got := restored.Remaining("game-1", "white"); got != 92 {
		t.Fatalf("white remaining = %d, want 92 after restore", got)
	}
	move, err := restored.CommitMove("game-1", "black", "e7", "e5", 1020)
	if err != nil {
		t.Fatalf("move after restore failed: %v", err)
	}
	if move.Spent != 10 || restored.Remaining("game-1", "black") != 92 {
		t.Fatalf("move = %+v and black %d, want ten spent and 92 left", move, restored.Remaining("game-1", "black"))
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	b := newTestBank(t)
	startTestGame(t, b, "game-1", "alice", "bob")
	if _, err := b.CommitMove("game-1", "white", "e2", "e4", 1010); err != nil {
		t.Fatalf("white move failed: %v", err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := b.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := b.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := b.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := b.Remaining("game-1", "white"); got != 92 {
		t.Fatalf("white remaining after rejected restore = %d, want 92", got)
	}
	if got := b.Turn("game-1"); got != "black" {
		t.Fatalf("turn after rejected restore = %q, want black", got)
	}
}

func TestConcurrentDistinctGamesAreIsolated(t *testing.T) {
	cfg := testClockConfig()
	cfg.MaxGames = 16
	b := impl.NewChessClockBank(cfg)
	if err := b.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	const workers = 8
	for i := 0; i < workers; i++ {
		startTestGame(t, b, fmt.Sprintf("game-%02d", i), "alice", "bob")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.CommitMove(fmt.Sprintf("game-%02d", i), "white", "e2", "e4", 1010)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("game %d move failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		game, ok := b.Game(fmt.Sprintf("game-%02d", i))
		if !ok || game.Turn != "black" || game.MoveCount != 1 {
			t.Fatalf("game %d = %+v/%v, want black to move after one move", i, game, ok)
		}
		if got := b.Remaining(fmt.Sprintf("game-%02d", i), "white"); got != 92 {
			t.Fatalf("game %d white remaining = %d, want 92", i, got)
		}
	}
	if stats := b.Stats(); stats.Moves != workers || stats.Active != workers {
		t.Fatalf("stats = %+v, want %d moves across %d active games", stats, workers, workers)
	}
}
