package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the referee card ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrMatchExists     = errors.New("match already exists")
	ErrMatchNotFound   = errors.New("match not found")
	ErrMatchCap        = errors.New("match capacity exhausted")
	ErrMatchClosed     = errors.New("match is already finished")
	ErrPlayerExists    = errors.New("player already registered")
	ErrPlayerNotFound  = errors.New("player not found")
	ErrPlayerCap       = errors.New("player capacity exhausted")
	ErrInvalidTeam     = errors.New("team does not belong to the match")
	ErrCardExists      = errors.New("card already recorded")
	ErrCardCap         = errors.New("card capacity exhausted")
	ErrInvalidColor    = errors.New("card color is not yellow or red")
	ErrPlayerSentOff   = errors.New("player has already been sent off")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Match states and card colors kept by the ledger.
const (
	MatchOpen     = "open"
	MatchFinished = "finished"

	CardYellow = "yellow"
	CardRed    = "red"
)

// RefereeConfig bounds one referee card ledger.
type RefereeConfig struct {
	MaxMatches int
	MaxPlayers int
	MaxCards   int
}

// Match is the externally visible state of one match.
type Match struct {
	ID         string
	Home       string
	Away       string
	State      string
	Yellows    int
	Reds       int
	Cards      int
	Generation uint64
}

// Player is one registered player and the disciplinary record.
type Player struct {
	MatchID   string
	ID        string
	Team      string
	Yellow    int
	Red       bool
	Suspended bool
}

// Card is one recorded booking or sending-off.
type Card struct {
	MatchID string
	CardID  string
	Player  string
	Color   string
	At      int64
}

// RefereeStats counts the activity of one referee card ledger.
type RefereeStats struct {
	Matches     int
	Players     int
	Cards       int
	Yellows     int
	Reds        int
	Suspensions int
	Rejections  int
	Generation  uint64
}

// RefereeCardLedger tracks matches, registered players, the card log and the
// suspension ledger.
type RefereeCardLedger struct {
	cfg     RefereeConfig
	mu      sync.Mutex
	gen     uint64
	matches map[string]*matchEntry
	stats   RefereeStats
}

// matchEntry keeps the private player and card material of one match.
type matchEntry struct {
	view    Match
	players map[string]*Player
	order   []string
	cards   map[string]*Card
	cardLog []string
}

// NewRefereeCardLedger builds an empty ledger with the given bounds.
func NewRefereeCardLedger(cfg RefereeConfig) *RefereeCardLedger {
	return &RefereeCardLedger{
		cfg:     cfg,
		matches: make(map[string]*matchEntry),
	}
}

// Configure replaces the bounds of the ledger.
func (l *RefereeCardLedger) Configure(cfg RefereeConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *RefereeCardLedger) Config() RefereeConfig {
	return l.cfg
}

// OpenMatch records one match between two teams.
func (l *RefereeCardLedger) OpenMatch(id, home, away string) (Match, error) {
	return Match{}, errNotImplemented
}

// Match returns the public view of one match.
func (l *RefereeCardLedger) Match(id string) (Match, bool) {
	return Match{}, false
}

// Matches lists every match.
func (l *RefereeCardLedger) Matches() []Match {
	return nil
}

// RegisterPlayer adds one player to a match under a team.
func (l *RefereeCardLedger) RegisterPlayer(matchID, playerID, team string) (Player, error) {
	return Player{}, errNotImplemented
}

// Player returns one registered player.
func (l *RefereeCardLedger) Player(matchID, playerID string) (Player, bool) {
	return Player{}, false
}

// Players lists the players of one match in registration order.
func (l *RefereeCardLedger) Players(matchID string) []Player {
	return nil
}

// Book records one yellow or red card.
func (l *RefereeCardLedger) Book(matchID, cardID, playerID, color string, at int64) (Card, error) {
	return Card{}, errNotImplemented
}

// Card returns one recorded card.
func (l *RefereeCardLedger) Card(matchID, cardID string) (Card, bool) {
	return Card{}, false
}

// Cards lists the recorded cards of one match.
func (l *RefereeCardLedger) Cards(matchID string) []Card {
	return nil
}

// YellowCount reports the yellow cards of one player.
func (l *RefereeCardLedger) YellowCount(matchID, playerID string) int {
	return 0
}

// RedCount reports whether one player has been sent off.
func (l *RefereeCardLedger) RedCount(matchID, playerID string) bool {
	return false
}

// Suspended reports whether one player is suspended.
func (l *RefereeCardLedger) Suspended(matchID, playerID string) bool {
	return false
}

// EndMatch closes one match to further cards.
func (l *RefereeCardLedger) EndMatch(id string) (Match, error) {
	return Match{}, errNotImplemented
}

// ActiveMatches lists the identifiers of open matches.
func (l *RefereeCardLedger) ActiveMatches() []string {
	return nil
}

// SuspendedPlayers lists the players suspended in one match.
func (l *RefereeCardLedger) SuspendedPlayers(matchID string) []string {
	return nil
}

// Stats reports the counters of the ledger.
func (l *RefereeCardLedger) Stats() RefereeStats {
	return RefereeStats{}
}

// Generation reports the generation of the ledger.
func (l *RefereeCardLedger) Generation() uint64 {
	return l.gen
}

// Snapshot exports the matches, players, cards and counters.
func (l *RefereeCardLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *RefereeCardLedger) Restore(data []byte) error {
	return errNotImplemented
}

// refereeSnapshot is the serialized form written by Snapshot.
type refereeSnapshot struct {
	Version int
	Config  RefereeConfig
	Gen     uint64
	Matches []Match
	Players map[string][]Player
	Cards   map[string][]Card
	Stats   RefereeStats
}

// marshalRefereeSnapshot encodes a snapshot.
func marshalRefereeSnapshot(snap refereeSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validRefereeConfig reports whether the bounds are usable.
func validRefereeConfig(cfg RefereeConfig) bool {
	return cfg.MaxMatches > 0 && cfg.MaxPlayers > 0 && cfg.MaxCards > 0
}
