package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while starting, advancing, pausing and resuming runs.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrRunExists         = errors.New("run already exists")
	ErrRunMissing        = errors.New("run not found")
	ErrRunState          = errors.New("run is not in a usable state")
	ErrRunLimit          = errors.New("run limit reached")
	ErrPartyBusy         = errors.New("party already holds a live run")
	ErrCheckpointMissing = errors.New("checkpoint not found")
	ErrCheckpointState   = errors.New("checkpoint is not in a usable state")
	ErrCheckpointExpired = errors.New("checkpoint lease has expired")
	ErrFloorsComplete    = errors.New("run has already cleared every floor")
	ErrFloorsIncomplete  = errors.New("run has not cleared every floor")
	ErrDayBackwards      = errors.New("day does not move forward")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Run states kept by the ledger.
const (
	RunActive    = "active"
	RunPaused    = "paused"
	RunCompleted = "completed"
	RunAbandoned = "abandoned"
)

// Checkpoint states kept by the checkpoint index.
const (
	CheckpointReady    = "ready"
	CheckpointLeased   = "leased"
	CheckpointConsumed = "consumed"
	CheckpointExpired  = "expired"
)

// RunConfig bounds one dungeon run ledger.
type RunConfig struct {
	MaxRuns       int // runs retained, live or terminal
	MaxFloors     int // floors in one run
	MaxParty      int // party members in one run
	MaxDifficulty int // difficulties 0..MaxDifficulty-1 are accepted
	CheckpointTTL int // days a resume lease stays usable
	ReclaimBudget int // checkpoint records inspected by one reclaim pass
}

// RunRequest asks to open one dungeon run.
type RunRequest struct {
	RunID      string
	PartyID    string
	LeaderID   string
	Difficulty int
	PartySize  int
	Floors     int
}

// Run is the visible record of one dungeon run. The checkpoint history
// behind the current floor stays inside the ledger.
type Run struct {
	RunID      string
	PartyID    string
	LeaderID   string
	Difficulty int
	PartySize  int
	Floors     int
	Floor      int
	State      string
	Sequence   uint64
	Generation uint64
}

// Checkpoint is the visible record of one committed floor. Expires is the
// end of the current resume lease.
type Checkpoint struct {
	RunID      string
	Floor      int
	State      string
	Expires    uint64
	Sequence   uint64
	Generation uint64
}

// ReclaimReport is the outcome of one bounded expiry pass.
type ReclaimReport struct {
	Day        uint64
	Examined   int // checkpoint records inspected in this pass
	Reclaimed  int // expired resume leases reclaimed in this pass
	Retained   int // inspected records that stayed live
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one run and checkpoint compaction.
type CompactionReport struct {
	RunsBefore         int
	RunsAfter          int
	CheckpointsBefore  int
	CheckpointsAfter   int
	RunsDropped        int // completed or abandoned runs removed
	CheckpointsDropped int // checkpoint records removed with their runs
	Generation         uint64
}

// RunStats counts the activity of one run ledger.
type RunStats struct {
	Runs           int // records retained, live or terminal
	Active         int
	Paused         int
	Completed      int
	Abandoned      int
	Checkpoints    int // checkpoint records retained
	Leases         int // resume leases currently held
	FloorsCleared  int // sum of the floors reached by retained runs
	Started        int64
	Advanced       int64
	PausedTotal    int64
	Resumed        int64
	CompletedTotal int64
	AbandonedTotal int64
	ExpiredLeases  int64
	Rejected       int64
	Generation     uint64
}

// runRecord is one run plus its creation order and terminal marker.
type runRecord struct {
	run    Run
	order  uint64
	closed bool
}

// checkpointRecord is one committed floor plus its ledger order and terminal
// marker. The records stay in the run index and are never returned as a
// whole.
type checkpointRecord struct {
	checkpoint Checkpoint
	order      uint64
	closed     bool
}

// DungeonRunCheckpoint arbitrates dungeon runs, floor checkpoints, resume
// leases and checkpoint expiry over one shared book.
type DungeonRunCheckpoint struct {
	cfg RunConfig

	mu          sync.Mutex
	day         uint64
	generation  uint64
	sequence    uint64
	cursor      uint64
	runs        map[string]*runRecord
	checkpoints map[string][]*checkpointRecord
	byParty     map[string][]string
	stats       RunStats
}

// NewDungeonRunCheckpoint builds a usable, empty ledger with the given
// bounds. The ledger starts at day 0 and generation 1.
func NewDungeonRunCheckpoint(cfg RunConfig) *DungeonRunCheckpoint {
	return &DungeonRunCheckpoint{
		cfg:         cfg,
		generation:  1,
		runs:        make(map[string]*runRecord),
		checkpoints: make(map[string][]*checkpointRecord),
		byParty:     make(map[string][]string),
		stats:       RunStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (c *DungeonRunCheckpoint) Config() RunConfig {
	return c.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// live run and checkpoint in place. Invalid bounds are rejected unchanged.
func (c *DungeonRunCheckpoint) Configure(cfg RunConfig) error {
	return errNotImplemented
}

// Day reports the current ledger day.
func (c *DungeonRunCheckpoint) Day() uint64 {
	return c.day
}

// AdvanceDay moves the ledger to a day that is not earlier than the current
// one.
func (c *DungeonRunCheckpoint) AdvanceDay(day uint64) error {
	return errNotImplemented
}

// Generation reports the current book generation. Configure advances it.
func (c *DungeonRunCheckpoint) Generation() uint64 {
	return c.generation
}

// StartRun opens one active run at floor zero. The run identifier must be
// new, the party, leader and bounds must be valid, the run headroom must not
// be exhausted and the party must not already hold a live run.
func (c *DungeonRunCheckpoint) StartRun(req RunRequest) (Run, error) {
	return Run{}, errNotImplemented
}

// AdvanceFloor commits the next floor of one active run, records a fresh
// checkpoint that expires CheckpointTTL days after the given day and
// advances the ledger sequence. A run that has cleared every floor cannot
// advance further.
func (c *DungeonRunCheckpoint) AdvanceFloor(runID string, day uint64) (Checkpoint, error) {
	return Checkpoint{}, errNotImplemented
}

// Pause moves one active run that has at least one checkpoint to the paused
// state and places a resume lease on its latest checkpoint.
func (c *DungeonRunCheckpoint) Pause(runID string, day uint64) (Checkpoint, error) {
	return Checkpoint{}, errNotImplemented
}

// Resume consumes the live resume lease of one paused run and returns it to
// the active state. The lease may be consumed exactly once, and a lease whose
// expiry is at or before the given day is rejected.
func (c *DungeonRunCheckpoint) Resume(runID string, day uint64) (Run, error) {
	return Run{}, errNotImplemented
}

// Abandon moves one active or paused run to the abandoned state and releases
// its resume lease.
func (c *DungeonRunCheckpoint) Abandon(runID string) error {
	return errNotImplemented
}

// Complete closes one active run that has cleared every floor.
func (c *DungeonRunCheckpoint) Complete(runID string) (Run, error) {
	return Run{}, errNotImplemented
}

// Run reports one run, including terminal records that have not been
// compacted yet.
func (c *DungeonRunCheckpoint) Run(runID string) (Run, bool) {
	return Run{}, false
}

// ActiveRun reports the live run of one party, if any.
func (c *DungeonRunCheckpoint) ActiveRun(partyID string) (Run, bool) {
	return Run{}, false
}

// PartyRuns reports every run of one party in creation order, including
// terminal records that have not been compacted yet.
func (c *DungeonRunCheckpoint) PartyRuns(partyID string) []Run {
	return nil
}

// Checkpoint reports the latest checkpoint of one run, including terminal
// records that have not been compacted yet.
func (c *DungeonRunCheckpoint) Checkpoint(runID string) (Checkpoint, bool) {
	return Checkpoint{}, false
}

// Checkpoints reports every checkpoint of one run in commit order, including
// terminal records that have not been compacted yet.
func (c *DungeonRunCheckpoint) Checkpoints(runID string) []Checkpoint {
	return nil
}

// Reclaim moves the ledger to the given day and reclaims resume leases whose
// expiry is at or before it. One pass inspects at most ReclaimBudget
// checkpoint records and resumes from where the previous pass stopped. A run
// whose lease expires is abandoned.
func (c *DungeonRunCheckpoint) Reclaim(day uint64) (ReclaimReport, error) {
	return ReclaimReport{}, errNotImplemented
}

// Compact drops completed and abandoned run records together with their
// checkpoints. Live runs, their checkpoints and checkpoint order must be
// preserved.
func (c *DungeonRunCheckpoint) Compact() (CompactionReport, error) {
	return CompactionReport{}, errNotImplemented
}

// Stats reports the counters of the ledger.
func (c *DungeonRunCheckpoint) Stats() RunStats {
	return c.stats
}

// Snapshot exports the ledger as opaque bytes.
func (c *DungeonRunCheckpoint) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries its own bounds.
func (c *DungeonRunCheckpoint) Restore(data []byte) error {
	return errNotImplemented
}

// dungeonRunSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the checkpoint index or the party
// index directly.
type dungeonRunSnapshot struct {
	Version     int
	Config      RunConfig
	Day         uint64
	Generation  uint64
	Sequence    uint64
	Cursor      uint64
	Runs        []Run
	Checkpoints []Checkpoint
	PartyIndex  map[string][]string
	Stats       RunStats
}

// validRunConfig reports whether the bounds are usable.
func validRunConfig(cfg RunConfig) bool {
	return cfg.MaxRuns > 0 &&
		cfg.MaxFloors > 0 &&
		cfg.MaxParty > 0 &&
		cfg.MaxDifficulty > 0 &&
		cfg.CheckpointTTL > 0 &&
		cfg.ReclaimBudget > 0
}

// marshalDungeonRunSnapshot encodes a snapshot.
func marshalDungeonRunSnapshot(snap dungeonRunSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
