package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the race split ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTrackExists     = errors.New("track already exists")
	ErrTrackNotFound   = errors.New("track not found")
	ErrTrackCap        = errors.New("track capacity exhausted")
	ErrRunExists       = errors.New("run already exists")
	ErrRunNotFound     = errors.New("run not found")
	ErrRunCap          = errors.New("run capacity exhausted")
	ErrRunClosed       = errors.New("run is already closed")
	ErrOutOfOrder      = errors.New("checkpoint is not the next one")
	ErrAlreadyPassed   = errors.New("checkpoint was already passed")
	ErrTimeReversed    = errors.New("checkpoint time is before the previous split")
	ErrNotReady        = errors.New("run has not reached the finish line")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Run states kept by the ledger.
const (
	RunRunning   = "running"
	RunReady     = "ready"
	RunFinished  = "finished"
	RunAbandoned = "abandoned"
)

// RaceConfig bounds one race split ledger.
type RaceConfig struct {
	MaxTracks      int
	MaxRuns        int
	MaxCheckpoints int
	MaxLaps        int
}

// Track is the externally visible definition of one race track.
type Track struct {
	ID          string
	Name        string
	Checkpoints int
	Laps        int
}

// Run is the externally visible state of one timed run.
type Run struct {
	ID             string
	TrackID        string
	Racer          string
	Lap            int
	NextCheckpoint int
	State          string
	Elapsed        int64
	BestLap        int64
	Generation     uint64
}

// Split is one checkpoint crossing.
type Split struct {
	RunID      string
	Lap        int
	Checkpoint int
	At         int64
	Split      int64
}

// RaceStats counts the activity of one race split ledger.
type RaceStats struct {
	Tracks     int
	Runs       int
	Splits     int
	Finished   int
	Abandoned  int
	BestLap    int64
	Rejections int
	Generation uint64
}

// RaceSplitLedger tracks tracks, runs, the checkpoint split log and the lap
// best ledger.
type RaceSplitLedger struct {
	cfg    RaceConfig
	mu     sync.Mutex
	gen    uint64
	tracks map[string]*Track
	runs   map[string]*runEntry
	stats  RaceStats
}

// runEntry keeps the private start and split material of one run.
type runEntry struct {
	view     Run
	startAt  int64
	lapStart int64
	lastAt   int64
	splits   []Split
}

// NewRaceSplitLedger builds an empty ledger with the given bounds.
func NewRaceSplitLedger(cfg RaceConfig) *RaceSplitLedger {
	return &RaceSplitLedger{
		cfg:    cfg,
		tracks: make(map[string]*Track),
		runs:   make(map[string]*runEntry),
	}
}

// Configure replaces the bounds of the ledger.
func (l *RaceSplitLedger) Configure(cfg RaceConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *RaceSplitLedger) Config() RaceConfig {
	return l.cfg
}

// AddTrack records one race track definition.
func (l *RaceSplitLedger) AddTrack(id, name string, checkpoints, laps int) (Track, error) {
	return Track{}, errNotImplemented
}

// Track returns one track definition.
func (l *RaceSplitLedger) Track(id string) (Track, bool) {
	return Track{}, false
}

// Tracks lists every track.
func (l *RaceSplitLedger) Tracks() []Track {
	return nil
}

// StartRun starts one timed run on a track.
func (l *RaceSplitLedger) StartRun(id, trackID, racer string, at int64) (Run, error) {
	return Run{}, errNotImplemented
}

// Run returns the public view of one run.
func (l *RaceSplitLedger) Run(id string) (Run, bool) {
	return Run{}, false
}

// Runs lists every run.
func (l *RaceSplitLedger) Runs() []Run {
	return nil
}

// PassCheckpoint records one checkpoint crossing in order.
func (l *RaceSplitLedger) PassCheckpoint(id string, checkpoint int, at int64) (Split, error) {
	return Split{}, errNotImplemented
}

// SplitAt returns one recorded split by lap and checkpoint.
func (l *RaceSplitLedger) SplitAt(id string, lap, checkpoint int) (Split, bool) {
	return Split{}, false
}

// Splits lists the recorded splits of one run.
func (l *RaceSplitLedger) Splits(id string) []Split {
	return nil
}

// NextCheckpoint reports the next checkpoint index of one run.
func (l *RaceSplitLedger) NextCheckpoint(id string) int {
	return 0
}

// Lap reports the current lap of one run.
func (l *RaceSplitLedger) Lap(id string) int {
	return 0
}

// Elapsed reports the elapsed time of one run.
func (l *RaceSplitLedger) Elapsed(id string) int64 {
	return 0
}

// FinishRun closes one run that has reached the finish line.
func (l *RaceSplitLedger) FinishRun(id string, at int64) (Run, error) {
	return Run{}, errNotImplemented
}

// AbandonRun abandons one active run.
func (l *RaceSplitLedger) AbandonRun(id string) (Run, error) {
	return Run{}, errNotImplemented
}

// BestLap reports the best lap time of one run.
func (l *RaceSplitLedger) BestLap(id string) int64 {
	return 0
}

// TrackBest reports the best lap time recorded on one track.
func (l *RaceSplitLedger) TrackBest(trackID string) int64 {
	return 0
}

// ActiveRuns lists the identifiers of running or ready runs.
func (l *RaceSplitLedger) ActiveRuns() []string {
	return nil
}

// FinishedRuns lists the identifiers of finished runs.
func (l *RaceSplitLedger) FinishedRuns() []string {
	return nil
}

// Stats reports the counters of the ledger.
func (l *RaceSplitLedger) Stats() RaceStats {
	return RaceStats{}
}

// Generation reports the generation of the ledger.
func (l *RaceSplitLedger) Generation() uint64 {
	return l.gen
}

// Snapshot exports the tracks, runs, splits and counters.
func (l *RaceSplitLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *RaceSplitLedger) Restore(data []byte) error {
	return errNotImplemented
}

// raceSnapshot is the serialized form written by Snapshot.
type raceSnapshot struct {
	Version int
	Config  RaceConfig
	Gen     uint64
	Tracks  []Track
	Runs    []Run
	Splits  map[string][]Split
	Stats   RaceStats
}

// marshalRaceSnapshot encodes a snapshot.
func marshalRaceSnapshot(snap raceSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validRaceConfig reports whether the bounds are usable.
func validRaceConfig(cfg RaceConfig) bool {
	return cfg.MaxTracks > 0 && cfg.MaxRuns > 0 && cfg.MaxCheckpoints > 0 && cfg.MaxLaps > 0
}
