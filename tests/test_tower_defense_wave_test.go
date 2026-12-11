package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-tower-defense-wave"
)

func testDefenseConfig() impl.DefenseConfig {
	return impl.DefenseConfig{
		MaxBoards: 8,
		MaxTowers: 8,
		MaxWaves:  4,
		MaxLevel:  3,
		StartGold: 300,
	}
}

func newTestDefense(t *testing.T) *impl.TowerDefenseBoard {
	t.Helper()
	return impl.NewTowerDefenseBoard(testDefenseConfig())
}

func createTestBoard(t *testing.T, d *impl.TowerDefenseBoard, id string) impl.BoardView {
	t.Helper()
	board, err := d.CreateBoard(id)
	if err != nil {
		t.Fatalf("CreateBoard(%q) failed: %v", id, err)
	}
	return board
}

func buildTestTower(t *testing.T, d *impl.TowerDefenseBoard, id string, slot int) impl.Tower {
	t.Helper()
	tower, err := d.BuildTower(id, slot, "arrow", 10, 100)
	if err != nil {
		t.Fatalf("BuildTower(%q, %d) failed: %v", id, slot, err)
	}
	return tower
}

func TestCreateBoardSeedsGold(t *testing.T) {
	d := newTestDefense(t)
	board := createTestBoard(t, d, "board-1")
	if board.ID != "board-1" || board.Gold != 300 || board.Towers != 0 || board.Waves != 0 || board.State != impl.BoardOpen {
		t.Fatalf("board = %+v, want an open board with 300 gold", board)
	}
	stored, ok := d.Board("board-1")
	if !ok || stored.Gold != 300 {
		t.Fatalf("stored board = %+v/%v, want 300 gold", stored, ok)
	}
	if stats := d.Stats(); stats.Boards != 1 || stats.Towers != 0 {
		t.Fatalf("stats = %+v, want one board with no towers", stats)
	}
}

func TestConfigureReplacesDefenseBounds(t *testing.T) {
	d := newTestDefense(t)
	cfg := impl.DefenseConfig{
		MaxBoards: 12,
		MaxTowers: 12,
		MaxWaves:  8,
		MaxLevel:  4,
		StartGold: 500,
	}
	if err := d.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := d.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		board := createTestBoard(t, d, fmt.Sprintf("board-cfg-%02d", i))
		if board.Gold != 500 {
			t.Fatalf("board %d gold = %d, want 500 under the new bound", i, board.Gold)
		}
	}
	if stats := d.Stats(); stats.Boards != 12 {
		t.Fatalf("stats = %+v, want twelve boards", stats)
	}
}

func TestBuildTowerPlacesLevelOne(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	tower := buildTestTower(t, d, "board-1", 1)
	if tower.BoardID != "board-1" || tower.Slot != 1 || tower.Kind != "arrow" || tower.Level != 1 ||
		tower.Damage != 10 || tower.Invested != 100 {
		t.Fatalf("tower = %+v, want a level-one arrow tower costing 100", tower)
	}
	stored, ok := d.Tower("board-1", 1)
	if !ok || stored.Level != 1 || stored.Damage != 10 {
		t.Fatalf("stored tower = %+v/%v, want the level-one tower", stored, ok)
	}
	if towers := d.Towers("board-1"); len(towers) != 1 || towers[0].Slot != 1 {
		t.Fatalf("towers = %+v, want the tower in slot 1", towers)
	}
	if got := d.Gold("board-1"); got != 200 {
		t.Fatalf("gold = %d, want 200 after spending 100", got)
	}
}

func TestBuildTowerSpendsGold(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	buildTestTower(t, d, "board-1", 2)
	board, ok := d.Board("board-1")
	if !ok || board.Gold != 200 || board.Towers != 1 {
		t.Fatalf("board = %+v/%v, want 200 gold and one tower", board, ok)
	}
	if stats := d.Stats(); stats.GoldSpent != 100 || stats.Towers != 1 {
		t.Fatalf("stats = %+v, want 100 spent and one tower", stats)
	}
}

func TestUpgradeTowerAddsDamage(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	buildTestTower(t, d, "board-1", 1)
	tower, err := d.UpgradeTower("board-1", 1, 15, 50)
	if err != nil {
		t.Fatalf("UpgradeTower failed: %v", err)
	}
	if tower.Level != 2 || tower.Damage != 25 || tower.Invested != 150 {
		t.Fatalf("tower = %+v, want level two with 25 damage and 150 invested", tower)
	}
	if got := d.Gold("board-1"); got != 150 {
		t.Fatalf("gold = %d, want 150 after the 50 upgrade", got)
	}
}

func TestSellTowerRefundsHalf(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	buildTestTower(t, d, "board-1", 1)
	if _, err := d.UpgradeTower("board-1", 1, 15, 50); err != nil {
		t.Fatalf("UpgradeTower failed: %v", err)
	}
	refund, err := d.SellTower("board-1", 1)
	if err != nil {
		t.Fatalf("SellTower failed: %v", err)
	}
	if refund != 75 {
		t.Fatalf("refund = %d, want half of 150", refund)
	}
	if got := d.Gold("board-1"); got != 225 {
		t.Fatalf("gold = %d, want 225 after the refund", got)
	}
	if _, ok := d.Tower("board-1", 1); ok {
		t.Fatalf("tower must be removed after selling")
	}
	if towers := d.Towers("board-1"); len(towers) != 0 {
		t.Fatalf("towers = %+v, want none", towers)
	}
}

func TestResolveWaveAwardsGold(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	wave, err := d.StartWave("board-1", 50)
	if err != nil {
		t.Fatalf("StartWave failed: %v", err)
	}
	if wave.Number != 1 || wave.Budget != 50 || wave.State != impl.WaveRunning || wave.Reward != 0 {
		t.Fatalf("wave = %+v, want a running wave with budget 50", wave)
	}
	wave, err = d.ResolveWave("board-1", 5)
	if err != nil {
		t.Fatalf("ResolveWave failed: %v", err)
	}
	if wave.State != impl.WaveLeaked || wave.Leaked != 5 || wave.Reward != 45 {
		t.Fatalf("wave = %+v, want 5 leaked and 45 rewarded", wave)
	}
	if got := d.Gold("board-1"); got != 245 {
		t.Fatalf("gold = %d, want 245 after the wave reward", got)
	}
	if stats := d.Stats(); stats.Waves != 1 || stats.Leaked != 5 {
		t.Fatalf("stats = %+v, want one wave with five leaked", stats)
	}
}

func TestBuildTowerRejectsOccupiedSlot(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	buildTestTower(t, d, "board-1", 0)
	if _, err := d.BuildTower("board-1", 0, "cannon", 20, 100); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("occupied slot error = %v, want ErrSlotOccupied", err)
	}
	if got := d.Gold("board-1"); got != 200 {
		t.Fatalf("gold = %d, want 200 after the rejected build", got)
	}
	if board, ok := d.Board("board-1"); !ok || board.Towers != 1 {
		t.Fatalf("board = %+v/%v, want one tower", board, ok)
	}
}

func TestBuildTowerRejectsInsufficientGold(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	if _, err := d.BuildTower("board-1", 0, "cannon", 50, 500); !errors.Is(err, impl.ErrGoldShort) {
		t.Fatalf("insufficient gold error = %v, want ErrGoldShort", err)
	}
	if got := d.Gold("board-1"); got != 300 {
		t.Fatalf("gold = %d, want 300 after the rejected build", got)
	}
	if towers := d.Towers("board-1"); len(towers) != 0 {
		t.Fatalf("towers = %+v, want none", towers)
	}
}

func TestUpgradeTowerRejectsUnknownSlot(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	if _, err := d.UpgradeTower("board-1", 3, 10, 50); !errors.Is(err, impl.ErrTowerNotFound) {
		t.Fatalf("unknown tower error = %v, want ErrTowerNotFound", err)
	}
	if _, err := d.SellTower("board-1", 3); !errors.Is(err, impl.ErrTowerNotFound) {
		t.Fatalf("unknown sell error = %v, want ErrTowerNotFound", err)
	}
	if got := d.Gold("board-1"); got != 300 {
		t.Fatalf("gold = %d, want 300", got)
	}
}

func TestCreateBoardEnforcesBoardCap(t *testing.T) {
	cfg := testDefenseConfig()
	cfg.MaxBoards = 2
	d := impl.NewTowerDefenseBoard(cfg)
	createTestBoard(t, d, "board-1")
	createTestBoard(t, d, "board-2")
	if _, err := d.CreateBoard("board-3"); !errors.Is(err, impl.ErrBoardCap) {
		t.Fatalf("board cap error = %v, want ErrBoardCap", err)
	}
	if stats := d.Stats(); stats.Boards != 2 {
		t.Fatalf("stats = %+v, want two boards", stats)
	}
}

func TestStartWaveEnforcesWaveCap(t *testing.T) {
	cfg := testDefenseConfig()
	cfg.MaxWaves = 2
	d := impl.NewTowerDefenseBoard(cfg)
	createTestBoard(t, d, "board-1")
	for i := 0; i < 2; i++ {
		if _, err := d.StartWave("board-1", 20); err != nil {
			t.Fatalf("wave %d start failed: %v", i, err)
		}
		if _, err := d.ResolveWave("board-1", 0); err != nil {
			t.Fatalf("wave %d resolve failed: %v", i, err)
		}
	}
	if _, err := d.StartWave("board-1", 20); !errors.Is(err, impl.ErrWaveCap) {
		t.Fatalf("wave cap error = %v, want ErrWaveCap", err)
	}
	if got := d.WaveCount("board-1"); got != 2 {
		t.Fatalf("wave count = %d, want 2", got)
	}
	if got := d.Gold("board-1"); got != 340 {
		t.Fatalf("gold = %d, want 340 after two clean waves", got)
	}
}

func TestSnapshotRestoresTowersAndGold(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	buildTestTower(t, d, "board-1", 0)
	if _, err := d.StartWave("board-1", 40); err != nil {
		t.Fatalf("StartWave failed: %v", err)
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewTowerDefenseBoard(testDefenseConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	tower, ok := restored.Tower("board-1", 0)
	if !ok || tower.Damage != 10 || tower.Level != 1 {
		t.Fatalf("restored tower = %+v/%v, want the level-one tower", tower, ok)
	}
	if got := restored.Gold("board-1"); got != 200 {
		t.Fatalf("gold = %d, want 200 after restore", got)
	}
	wave, ok := restored.Wave("board-1")
	if !ok || wave.State != impl.WaveRunning || wave.Budget != 40 {
		t.Fatalf("restored wave = %+v/%v, want the running 40 wave", wave, ok)
	}
	wave, err = restored.ResolveWave("board-1", 0)
	if err != nil {
		t.Fatalf("ResolveWave after restore failed: %v", err)
	}
	if wave.State != impl.WaveCleared || wave.Reward != 40 {
		t.Fatalf("wave = %+v, want a clean wave with 40 reward", wave)
	}
	if got := restored.Gold("board-1"); got != 240 {
		t.Fatalf("gold = %d, want 240 after the restored wave", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	d := newTestDefense(t)
	createTestBoard(t, d, "board-1")
	buildTestTower(t, d, "board-1", 0)
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := d.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := d.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := d.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if tower, ok := d.Tower("board-1", 0); !ok || tower.Damage != 10 {
		t.Fatalf("tower after rejected restore = %+v/%v, want the untouched tower", tower, ok)
	}
	if got := d.Gold("board-1"); got != 200 {
		t.Fatalf("gold after rejected restore = %d, want 200", got)
	}
}

func TestConcurrentDistinctBoardsAreIsolated(t *testing.T) {
	cfg := testDefenseConfig()
	cfg.MaxBoards = 16
	d := impl.NewTowerDefenseBoard(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		createTestBoard(t, d, fmt.Sprintf("board-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = d.BuildTower(fmt.Sprintf("board-%02d", i), 0, "arrow", 10, 100)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("board %d build failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		board, ok := d.Board(fmt.Sprintf("board-%02d", i))
		if !ok || board.Gold != 200 || board.Towers != 1 {
			t.Fatalf("board %d = %+v/%v, want 200 gold and one tower", i, board, ok)
		}
	}
	if stats := d.Stats(); stats.Towers != workers || stats.GoldSpent != 100*workers {
		t.Fatalf("stats = %+v, want %d towers and %d spent", stats, workers, 100*workers)
	}
}
