package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the darts checkout ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrMatchExists     = errors.New("match already exists")
	ErrMatchNotFound   = errors.New("match not found")
	ErrMatchCap        = errors.New("match capacity exhausted")
	ErrMatchClosed     = errors.New("match is already finished")
	ErrWrongPlayer     = errors.New("throw was made by the player who is not on turn")
	ErrThrowExists     = errors.New("throw already recorded")
	ErrInvalidThrow    = errors.New("throw points are invalid")
	ErrThrowCap        = errors.New("throw capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Match and throw states kept by the ledger.
const (
	MatchActive   = "active"
	MatchFinished = "finished"

	ThrowScored   = "scored"
	ThrowBust     = "bust"
	ThrowCheckout = "checkout"
)

// DartsConfig bounds one darts checkout ledger.
type DartsConfig struct {
	MaxMatches int
	MaxPlayers int
	MaxThrow   int64
	MaxThrows  int
}

// Match is the externally visible state of one darts match.
type Match struct {
	ID         string
	Home       string
	Away       string
	Turn       string
	State      string
	Winner     string
	Throws     int
	Generation uint64
}

// PlayerScore is the remaining score and record of one player.
type PlayerScore struct {
	MatchID   string
	Player    string
	Remaining int64
	Busts     int
	Checkouts int
}

// Throw is one recorded throw.
type Throw struct {
	MatchID   string
	ThrowID   string
	Player    string
	Points    int64
	Remaining int64
	State     string
}

// DartStats counts the activity of one darts checkout ledger.
type DartStats struct {
	Matches    int
	Players    int
	Throws     int
	Busts      int
	Checkouts  int
	Rejections int
	Generation uint64
}

// DartsCheckoutLedger tracks matches, both player scores, the throw log and the
// bust and checkout ledgers.
type DartsCheckoutLedger struct {
	cfg     DartsConfig
	mu      sync.Mutex
	gen     uint64
	matches map[string]*matchEntry
	stats   DartStats
}

// matchEntry keeps the private score and throw material of one match.
type matchEntry struct {
	view     Match
	scores   map[string]*PlayerScore
	order    []string
	throws   map[string]*Throw
	throwLog []string
}

// NewDartsCheckoutLedger builds an empty ledger with the given bounds.
func NewDartsCheckoutLedger(cfg DartsConfig) *DartsCheckoutLedger {
	return &DartsCheckoutLedger{
		cfg:     cfg,
		matches: make(map[string]*matchEntry),
	}
}

// Configure replaces the bounds of the ledger.
func (l *DartsCheckoutLedger) Configure(cfg DartsConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *DartsCheckoutLedger) Config() DartsConfig {
	return l.cfg
}

// OpenMatch starts one darts match with the given starting score.
func (l *DartsCheckoutLedger) OpenMatch(id, home, away string, start int64) (Match, error) {
	return Match{}, errNotImplemented
}

// Match returns the public view of one match.
func (l *DartsCheckoutLedger) Match(id string) (Match, bool) {
	return Match{}, false
}

// Matches lists every match.
func (l *DartsCheckoutLedger) Matches() []Match {
	return nil
}

// Player returns one player's score.
func (l *DartsCheckoutLedger) Player(matchID, player string) (PlayerScore, bool) {
	return PlayerScore{}, false
}

// Scores lists both player scores in match order.
func (l *DartsCheckoutLedger) Scores(matchID string) []PlayerScore {
	return nil
}

// ThrowDarts records one throw and applies it to the current player.
func (l *DartsCheckoutLedger) ThrowDarts(matchID, throwID, player string, points int64) (Throw, error) {
	return Throw{}, errNotImplemented
}

// Throw returns one recorded throw.
func (l *DartsCheckoutLedger) Throw(matchID, throwID string) (Throw, bool) {
	return Throw{}, false
}

// Throws lists the throws of one match in order.
func (l *DartsCheckoutLedger) Throws(matchID string) []Throw {
	return nil
}

// Remaining reports the remaining score of one player.
func (l *DartsCheckoutLedger) Remaining(matchID, player string) int64 {
	return 0
}

// Turn reports which player is on turn.
func (l *DartsCheckoutLedger) Turn(matchID string) string {
	return ""
}

// Winner reports the winner of one match.
func (l *DartsCheckoutLedger) Winner(matchID string) string {
	return ""
}

// State reports the state of one match.
func (l *DartsCheckoutLedger) State(matchID string) string {
	return ""
}

// Busts reports the bust count of one player.
func (l *DartsCheckoutLedger) Busts(matchID, player string) int {
	return 0
}

// Checkouts reports the checkout count of one player.
func (l *DartsCheckoutLedger) Checkouts(matchID, player string) int {
	return 0
}

// ThrowCount reports how many throws one match has recorded.
func (l *DartsCheckoutLedger) ThrowCount(matchID string) int {
	return 0
}

// Resign ends one match in favour of the other player.
func (l *DartsCheckoutLedger) Resign(matchID, player string) (Match, error) {
	return Match{}, errNotImplemented
}

// ActiveMatches lists the identifiers of active matches.
func (l *DartsCheckoutLedger) ActiveMatches() []string {
	return nil
}

// FinishedMatches lists the identifiers of finished matches.
func (l *DartsCheckoutLedger) FinishedMatches() []string {
	return nil
}

// Stats reports the counters of the ledger.
func (l *DartsCheckoutLedger) Stats() DartStats {
	return DartStats{}
}

// Generation reports the generation of the ledger.
func (l *DartsCheckoutLedger) Generation() uint64 {
	return l.gen
}

// Snapshot exports the matches, scores, throws and counters.
func (l *DartsCheckoutLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *DartsCheckoutLedger) Restore(data []byte) error {
	return errNotImplemented
}

// dartsSnapshot is the serialized form written by Snapshot.
type dartsSnapshot struct {
	Version int
	Config  DartsConfig
	Gen     uint64
	Matches []Match
	Scores  map[string][]PlayerScore
	Throws  map[string][]Throw
	Stats   DartStats
}

// marshalDartsSnapshot encodes a snapshot.
func marshalDartsSnapshot(snap dartsSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validDartsConfig reports whether the bounds are usable.
func validDartsConfig(cfg DartsConfig) bool {
	return cfg.MaxMatches > 0 && cfg.MaxPlayers >= 2 && cfg.MaxThrow > 0 && cfg.MaxThrows > 0
}
