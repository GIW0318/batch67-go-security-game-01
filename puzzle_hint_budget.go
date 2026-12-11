package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the puzzle hint ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPuzzleExists    = errors.New("puzzle already exists")
	ErrPuzzleNotFound  = errors.New("puzzle not found")
	ErrPuzzleCap       = errors.New("puzzle capacity exhausted")
	ErrPuzzleSolved    = errors.New("puzzle is already solved")
	ErrStepCap         = errors.New("step capacity exhausted")
	ErrHintCap         = errors.New("hint capacity exhausted")
	ErrAlreadyRevealed = errors.New("hint for the current step is already revealed")
	ErrOutOfOrder      = errors.New("step is not the current unsolved step")
	ErrNoHints         = errors.New("hint tokens are insufficient")
	ErrSolved          = errors.New("puzzle has no unsolved steps left")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Puzzle states kept by the ledger.
const (
	PuzzleOpen   = "open"
	PuzzleSolved = "solved"
)

// PuzzleConfig bounds one puzzle hint ledger.
type PuzzleConfig struct {
	MaxPuzzles int
	MaxSteps   int
	MaxHints   int
}

// Puzzle is the externally visible state of one puzzle.
type Puzzle struct {
	ID         string
	Name       string
	Steps      int
	Progress   int
	Revealed   int
	Hints      int
	State      string
	Generation uint64
}

// Hint is one revealed hint for one step.
type Hint struct {
	PuzzleID string
	Step     int
	At       int64
}

// PuzzleStats counts the activity of one puzzle hint ledger.
type PuzzleStats struct {
	Puzzles       int
	StepsSolved   int
	HintsRevealed int
	TokensSpent   int64
	Rejections    int
	Generation    uint64
}

// PuzzleHintLedger tracks puzzle definitions, step progress, the per-player
// hint token wallet and the revealed hint log.
type PuzzleHintLedger struct {
	cfg     PuzzleConfig
	mu      sync.Mutex
	gen     uint64
	puzzles map[string]*puzzleEntry
	wallets map[string]int64
	stats   PuzzleStats
}

// puzzleEntry keeps the private hint log of one puzzle.
type puzzleEntry struct {
	view  Puzzle
	hints []Hint
}

// NewPuzzleHintLedger builds an empty ledger with the given bounds.
func NewPuzzleHintLedger(cfg PuzzleConfig) *PuzzleHintLedger {
	return &PuzzleHintLedger{
		cfg:     cfg,
		puzzles: make(map[string]*puzzleEntry),
		wallets: make(map[string]int64),
	}
}

// Configure replaces the bounds of the ledger.
func (l *PuzzleHintLedger) Configure(cfg PuzzleConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *PuzzleHintLedger) Config() PuzzleConfig {
	return l.cfg
}

// AddPuzzle records one puzzle definition.
func (l *PuzzleHintLedger) AddPuzzle(id, name string, steps int) (Puzzle, error) {
	return Puzzle{}, errNotImplemented
}

// Puzzle returns the public view of one puzzle.
func (l *PuzzleHintLedger) Puzzle(id string) (Puzzle, bool) {
	return Puzzle{}, false
}

// Puzzles lists every puzzle.
func (l *PuzzleHintLedger) Puzzles() []Puzzle {
	return nil
}

// GrantHints adds hint tokens to one player.
func (l *PuzzleHintLedger) GrantHints(player string, amount int64) (int64, error) {
	return 0, errNotImplemented
}

// Hints reports the hint tokens held by one player.
func (l *PuzzleHintLedger) Hints(player string) int64 {
	return 0
}

// Reveal spends one hint token to reveal the current unsolved step.
func (l *PuzzleHintLedger) Reveal(puzzleID, player string, at int64) (Hint, error) {
	return Hint{}, errNotImplemented
}

// SolveStep advances one puzzle by one solved step.
func (l *PuzzleHintLedger) SolveStep(puzzleID string) (Puzzle, error) {
	return Puzzle{}, errNotImplemented
}

// Progress reports how many steps of one puzzle are solved.
func (l *PuzzleHintLedger) Progress(id string) int {
	return 0
}

// Revealed reports how many hints one puzzle has revealed.
func (l *PuzzleHintLedger) Revealed(id string) int {
	return 0
}

// Solved reports whether one puzzle is solved.
func (l *PuzzleHintLedger) Solved(id string) bool {
	return false
}

// HintAt returns the hint revealed for one step.
func (l *PuzzleHintLedger) HintAt(id string, step int) (Hint, bool) {
	return Hint{}, false
}

// HintsOf lists the revealed hints of one puzzle.
func (l *PuzzleHintLedger) HintsOf(id string) []Hint {
	return nil
}

// ActivePuzzles lists the identifiers of unsolved puzzles.
func (l *PuzzleHintLedger) ActivePuzzles() []string {
	return nil
}

// SolvedPuzzles lists the identifiers of solved puzzles.
func (l *PuzzleHintLedger) SolvedPuzzles() []string {
	return nil
}

// Stats reports the counters of the ledger.
func (l *PuzzleHintLedger) Stats() PuzzleStats {
	return PuzzleStats{}
}

// Generation reports the generation of the ledger.
func (l *PuzzleHintLedger) Generation() uint64 {
	return l.gen
}

// Snapshot exports the puzzles, hints, wallets and counters.
func (l *PuzzleHintLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *PuzzleHintLedger) Restore(data []byte) error {
	return errNotImplemented
}

// hintSnapshot is the serialized form written by Snapshot.
type hintSnapshot struct {
	Version int
	Config  PuzzleConfig
	Gen     uint64
	Puzzles []Puzzle
	Hints   map[string][]Hint
	Wallets map[string]int64
	Stats   PuzzleStats
}

// marshalHintSnapshot encodes a snapshot.
func marshalHintSnapshot(snap hintSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validHintConfig reports whether the bounds are usable.
func validHintConfig(cfg PuzzleConfig) bool {
	return cfg.MaxPuzzles > 0 && cfg.MaxSteps > 0 && cfg.MaxHints > 0
}
