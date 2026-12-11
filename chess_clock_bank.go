package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the clock bank.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrGameExists      = errors.New("game already exists")
	ErrGameNotFound    = errors.New("game not found")
	ErrGameClosed      = errors.New("game is already finished")
	ErrWrongSide       = errors.New("move was submitted by the side that is not to move")
	ErrTimeReversed    = errors.New("move time is before the previous move")
	ErrTimedOut        = errors.New("side to move has exhausted the clock")
	ErrGameCap         = errors.New("game capacity exhausted")
	ErrMoveCap         = errors.New("move capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Game states kept by the clock bank.
const (
	GameActive   = "active"
	GameFinished = "finished"
	GameExpired  = "expired"
)

// ClockConfig bounds one clock bank.
type ClockConfig struct {
	MaxGames  int
	MaxMoves  int
	BaseBank  int64
	Increment int64
}

// GameView is the externally visible state of one timed game.
type GameView struct {
	ID         string
	White      string
	Black      string
	Turn       string
	State      string
	Winner     string
	MoveCount  int
	Generation uint64
}

// PlayerClock is the time bank of one side.
type PlayerClock struct {
	GameID     string
	Side       string
	Remaining  int64
	Increments int64
}

// MoveRecord is one accepted move and the time it consumed.
type MoveRecord struct {
	GameID string
	Seq    int
	Side   string
	From   string
	To     string
	At     int64
	Spent  int64
}

// ClockStats counts the activity of one clock bank.
type ClockStats struct {
	Games      int
	Active     int
	Finished   int
	Expired    int
	Moves      int
	Rejections int
	Generation uint64
}

// ChessClockBank tracks timed games, both time banks, the move log and the
// increment schedule.
type ChessClockBank struct {
	cfg   ClockConfig
	mu    sync.Mutex
	now   int64
	gen   uint64
	games map[string]*gameEntry
	stats ClockStats
}

// gameEntry keeps the private clocks and move log of one game.
type gameEntry struct {
	view   GameView
	clocks map[string]*PlayerClock
	lastAt int64
	moves  []MoveRecord
}

// NewChessClockBank builds an empty clock bank with the given bounds.
func NewChessClockBank(cfg ClockConfig) *ChessClockBank {
	return &ChessClockBank{
		cfg:   cfg,
		games: make(map[string]*gameEntry),
	}
}

// Configure replaces the bounds of the clock bank.
func (b *ChessClockBank) Configure(cfg ClockConfig) error {
	return errNotImplemented
}

// Config returns the bounds the clock bank was built with.
func (b *ChessClockBank) Config() ClockConfig {
	return b.cfg
}

// SetClock advances the logical clock used for expirations.
func (b *ChessClockBank) SetClock(now int64) error {
	return errNotImplemented
}

// StartGame creates one timed game with both banks at the base amount.
func (b *ChessClockBank) StartGame(id, white, black string) (GameView, error) {
	return GameView{}, errNotImplemented
}

// Game returns the public view of one game.
func (b *ChessClockBank) Game(id string) (GameView, bool) {
	return GameView{}, false
}

// Games lists every game.
func (b *ChessClockBank) Games() []GameView {
	return nil
}

// CommitMove debits the side to move, applies the increment and switches turn.
func (b *ChessClockBank) CommitMove(id, side, from, to string, at int64) (MoveRecord, error) {
	return MoveRecord{}, errNotImplemented
}

// Clock returns the time bank of one side.
func (b *ChessClockBank) Clock(id, side string) (PlayerClock, bool) {
	return PlayerClock{}, false
}

// Remaining reports the time left for one side.
func (b *ChessClockBank) Remaining(id, side string) int64 {
	return 0
}

// Turn reports which side is to move.
func (b *ChessClockBank) Turn(id string) string {
	return ""
}

// MoveCount reports how many moves one game has accepted.
func (b *ChessClockBank) MoveCount(id string) int {
	return 0
}

// Moves lists the accepted moves of one game.
func (b *ChessClockBank) Moves(id string) []MoveRecord {
	return nil
}

// Resign ends one game in favour of the other side.
func (b *ChessClockBank) Resign(id, side string) (GameView, error) {
	return GameView{}, errNotImplemented
}

// Timeout expires one game when the side to move has no time left.
func (b *ChessClockBank) Timeout(id string, at int64) (GameView, error) {
	return GameView{}, errNotImplemented
}

// ActiveGames lists the identifiers of active games.
func (b *ChessClockBank) ActiveGames() []string {
	return nil
}

// FinishedGames lists the identifiers of finished or expired games.
func (b *ChessClockBank) FinishedGames() []string {
	return nil
}

// Stats reports the counters of the clock bank.
func (b *ChessClockBank) Stats() ClockStats {
	return ClockStats{}
}

// Generation reports the generation of the clock bank.
func (b *ChessClockBank) Generation() uint64 {
	return b.gen
}

// Snapshot exports the games, clocks and move logs.
func (b *ChessClockBank) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole clock bank state with a snapshot.
func (b *ChessClockBank) Restore(data []byte) error {
	return errNotImplemented
}

// clockSnapshot is the serialized form written by Snapshot.
type clockSnapshot struct {
	Version int
	Config  ClockConfig
	Now     int64
	Gen     uint64
	Games   []GameView
	Clocks  map[string]map[string]PlayerClock
	Moves   map[string][]MoveRecord
	Stats   ClockStats
}

// marshalClockSnapshot encodes a snapshot.
func marshalClockSnapshot(snap clockSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validClockConfig reports whether the bounds are usable.
func validClockConfig(cfg ClockConfig) bool {
	return cfg.MaxGames > 0 && cfg.MaxMoves > 0 && cfg.BaseBank > 0 && cfg.Increment >= 0
}
