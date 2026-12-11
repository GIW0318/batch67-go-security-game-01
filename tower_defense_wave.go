package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the defense board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBoardExists     = errors.New("board already exists")
	ErrBoardNotFound   = errors.New("board not found")
	ErrBoardCap        = errors.New("board capacity exhausted")
	ErrTowerCap        = errors.New("tower capacity exhausted")
	ErrSlotOccupied    = errors.New("tower slot is occupied")
	ErrTowerNotFound   = errors.New("tower not found")
	ErrTowerMaxLevel   = errors.New("tower is already at the maximum level")
	ErrGoldShort       = errors.New("gold is insufficient")
	ErrWaveCap         = errors.New("wave capacity exhausted")
	ErrWaveActive      = errors.New("a wave is already running")
	ErrWaveNotFound    = errors.New("wave not found")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Board and wave states kept by the defense board.
const (
	BoardOpen   = "open"
	WaveRunning = "running"
	WaveCleared = "cleared"
	WaveLeaked  = "leaked"
)

// DefenseConfig bounds one defense board set.
type DefenseConfig struct {
	MaxBoards int
	MaxTowers int
	MaxWaves  int
	MaxLevel  int
	StartGold int64
}

// BoardView is the externally visible state of one defense board.
type BoardView struct {
	ID         string
	Gold       int64
	Towers     int
	Waves      int
	State      string
	Generation uint64
}

// Tower is one placed defense tower.
type Tower struct {
	BoardID  string
	Slot     int
	Kind     string
	Level    int
	Damage   int64
	Invested int64
}

// Wave is one resolved or running enemy wave.
type Wave struct {
	BoardID string
	Number  int
	Budget  int64
	Leaked  int
	State   string
	Reward  int64
}

// DefenseStats counts the activity of one defense board set.
type DefenseStats struct {
	Boards     int
	Towers     int
	Waves      int
	Cleared    int
	Leaked     int
	GoldSpent  int64
	Rejections int
	Generation uint64
}

// TowerDefenseBoard tracks defense boards, their towers, the shared gold ledger
// and the wave records.
type TowerDefenseBoard struct {
	cfg    DefenseConfig
	mu     sync.Mutex
	gen    uint64
	boards map[string]*boardEntry
	stats  DefenseStats
}

// boardEntry keeps the private tower and wave material of one board.
type boardEntry struct {
	view   BoardView
	towers map[int]*Tower
	waves  []Wave
	active int
}

// NewTowerDefenseBoard builds an empty defense board set with the given bounds.
func NewTowerDefenseBoard(cfg DefenseConfig) *TowerDefenseBoard {
	return &TowerDefenseBoard{
		cfg:    cfg,
		boards: make(map[string]*boardEntry),
	}
}

// Configure replaces the bounds of the defense board set.
func (d *TowerDefenseBoard) Configure(cfg DefenseConfig) error {
	return errNotImplemented
}

// Config returns the bounds the defense board set was built with.
func (d *TowerDefenseBoard) Config() DefenseConfig {
	return d.cfg
}

// CreateBoard creates one defense board with the configured starting gold.
func (d *TowerDefenseBoard) CreateBoard(id string) (BoardView, error) {
	return BoardView{}, errNotImplemented
}

// Board returns the public view of one defense board.
func (d *TowerDefenseBoard) Board(id string) (BoardView, bool) {
	return BoardView{}, false
}

// Boards lists every defense board.
func (d *TowerDefenseBoard) Boards() []BoardView {
	return nil
}

// Gold reports the gold held by one board.
func (d *TowerDefenseBoard) Gold(id string) int64 {
	return 0
}

// BuildTower places a new level-one tower in one slot.
func (d *TowerDefenseBoard) BuildTower(id string, slot int, kind string, damage, cost int64) (Tower, error) {
	return Tower{}, errNotImplemented
}

// UpgradeTower increases the damage of one placed tower.
func (d *TowerDefenseBoard) UpgradeTower(id string, slot int, damage, cost int64) (Tower, error) {
	return Tower{}, errNotImplemented
}

// SellTower removes one tower and refunds half of its invested gold.
func (d *TowerDefenseBoard) SellTower(id string, slot int) (int64, error) {
	return 0, errNotImplemented
}

// Tower returns the tower in one slot.
func (d *TowerDefenseBoard) Tower(id string, slot int) (Tower, bool) {
	return Tower{}, false
}

// Towers lists the towers of one board in slot order.
func (d *TowerDefenseBoard) Towers(id string) []Tower {
	return nil
}

// StartWave opens one enemy wave with the given budget.
func (d *TowerDefenseBoard) StartWave(id string, budget int64) (Wave, error) {
	return Wave{}, errNotImplemented
}

// ResolveWave closes the running wave and awards the un-leaked budget as gold.
func (d *TowerDefenseBoard) ResolveWave(id string, leaked int) (Wave, error) {
	return Wave{}, errNotImplemented
}

// Wave returns the running or latest wave of one board.
func (d *TowerDefenseBoard) Wave(id string) (Wave, bool) {
	return Wave{}, false
}

// Waves lists the waves of one board in order.
func (d *TowerDefenseBoard) Waves(id string) []Wave {
	return nil
}

// ActiveBoards lists the identifiers of boards with a running wave.
func (d *TowerDefenseBoard) ActiveBoards() []string {
	return nil
}

// WaveCount reports how many waves one board has started.
func (d *TowerDefenseBoard) WaveCount(id string) int {
	return 0
}

// Stats reports the counters of the defense board set.
func (d *TowerDefenseBoard) Stats() DefenseStats {
	return DefenseStats{}
}

// Generation reports the generation of the defense board set.
func (d *TowerDefenseBoard) Generation() uint64 {
	return d.gen
}

// Snapshot exports the boards, towers, waves, gold and counters.
func (d *TowerDefenseBoard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole defense board state with a snapshot.
func (d *TowerDefenseBoard) Restore(data []byte) error {
	return errNotImplemented
}

// defenseSnapshot is the serialized form written by Snapshot.
type defenseSnapshot struct {
	Version int
	Config  DefenseConfig
	Gen     uint64
	Boards  []BoardView
	Towers  map[string][]Tower
	Waves   map[string][]Wave
	Stats   DefenseStats
}

// marshalDefenseSnapshot encodes a snapshot.
func marshalDefenseSnapshot(snap defenseSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validDefenseConfig reports whether the bounds are usable.
func validDefenseConfig(cfg DefenseConfig) bool {
	return cfg.MaxBoards > 0 && cfg.MaxTowers > 0 && cfg.MaxWaves > 0 && cfg.MaxLevel > 0 && cfg.StartGold > 0
}
