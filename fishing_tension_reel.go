package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the fishing ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrRodExists       = errors.New("rod already exists")
	ErrRodNotFound     = errors.New("rod not found")
	ErrRodBusy         = errors.New("rod is already fishing")
	ErrRodState        = errors.New("rod is not in a usable state")
	ErrLineSnapped     = errors.New("line tension exceeds strength")
	ErrCatchLogFull    = errors.New("catch log capacity exhausted")
	ErrRodCap          = errors.New("rod capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Rod states kept by the ledger.
const (
	RodIdle    = "idle"
	RodHooked  = "hooked"
	RodReady   = "ready"
	RodLanded  = "landed"
	RodEscaped = "escaped"
	RodSnapped = "snapped"
)

// ReelConfig bounds one fishing ledger.
type ReelConfig struct {
	MaxRods     int
	MaxTension  int
	MaxProgress int
	MaxCatchLog int
}

// Rod is the externally visible state of one fishing rod.
type Rod struct {
	ID         string
	Owner      string
	Tension    int
	Progress   int
	Fish       string
	Zone       string
	State      string
	Generation uint64
}

// CastResult is the outcome of one cast.
type CastResult struct {
	RodID    string
	Fish     string
	Zone     string
	Weight   int64
	Tension  int
	Progress int
}

// ReelTick is the outcome of one reel or slack operation.
type ReelTick struct {
	RodID    string
	Tension  int
	Progress int
	State    string
	Escaped  bool
}

// CatchRecord is one landed fish.
type CatchRecord struct {
	RodID  string
	Owner  string
	Fish   string
	Zone   string
	Weight int64
	At     int64
}

// ReelStats counts the activity of one ledger.
type ReelStats struct {
	Rods        int
	Casts       int
	Landed      int
	Escaped     int
	Snapped     int
	Rejections  int
	TotalWeight int64
	Generation  uint64
}

// FishingReelLedger tracks fishing rods, their live tension and the catch log
// of every owner.
type FishingReelLedger struct {
	cfg     ReelConfig
	mu      sync.Mutex
	now     int64
	gen     uint64
	rods    map[string]*rodEntry
	byOwner map[string][]string
	catches map[string][]CatchRecord
	log     []CatchRecord
	stats   ReelStats
}

// rodEntry keeps the private material of one rod.
type rodEntry struct {
	view   Rod
	fish   string
	weight int64
}

// NewFishingReelLedger builds an empty ledger with the given bounds.
func NewFishingReelLedger(cfg ReelConfig) *FishingReelLedger {
	return &FishingReelLedger{
		cfg:     cfg,
		rods:    make(map[string]*rodEntry),
		byOwner: make(map[string][]string),
		catches: make(map[string][]CatchRecord),
	}
}

// Configure replaces the bounds of the ledger.
func (l *FishingReelLedger) Configure(cfg ReelConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *FishingReelLedger) Config() ReelConfig {
	return l.cfg
}

// SetClock advances the logical clock of the ledger.
func (l *FishingReelLedger) SetClock(now int64) error {
	return errNotImplemented
}

// AddRod records one idle fishing rod.
func (l *FishingReelLedger) AddRod(id, owner string) (Rod, error) {
	return Rod{}, errNotImplemented
}

// RemoveRod drops one rod from the ledger.
func (l *FishingReelLedger) RemoveRod(id string) (Rod, error) {
	return Rod{}, errNotImplemented
}

// Cast hooks one fish on an idle rod.
func (l *FishingReelLedger) Cast(rodID, fish, zone string, weight int64) (CastResult, error) {
	return CastResult{}, errNotImplemented
}

// SetZone changes the fishing zone of one rod.
func (l *FishingReelLedger) SetZone(rodID, zone string) (Rod, error) {
	return Rod{}, errNotImplemented
}

// Reel pulls one hooked fish and raises line tension.
func (l *FishingReelLedger) Reel(rodID string, pull int) (ReelTick, error) {
	return ReelTick{}, errNotImplemented
}

// Slack releases line tension without moving the fish closer.
func (l *FishingReelLedger) Slack(rodID string, amount int) (ReelTick, error) {
	return ReelTick{}, errNotImplemented
}

// Land takes one fish that has been reeled all the way in.
func (l *FishingReelLedger) Land(rodID string) (CatchRecord, error) {
	return CatchRecord{}, errNotImplemented
}

// Escape releases one hooked fish back into the water.
func (l *FishingReelLedger) Escape(rodID string) (Rod, error) {
	return Rod{}, errNotImplemented
}

// Rod returns the public view of one fishing rod.
func (l *FishingReelLedger) Rod(id string) (Rod, bool) {
	return Rod{}, false
}

// Rods lists the identifiers of all rods.
func (l *FishingReelLedger) Rods() []string {
	return nil
}

// RodsOf lists the rods owned by one player.
func (l *FishingReelLedger) RodsOf(owner string) []string {
	return nil
}

// CatchLog lists the catches of one owner.
func (l *FishingReelLedger) CatchLog(owner string) []CatchRecord {
	return nil
}

// Catches lists the catches taken with one rod.
func (l *FishingReelLedger) Catches(rodID string) []CatchRecord {
	return nil
}

// TotalWeight reports the landed weight of one owner.
func (l *FishingReelLedger) TotalWeight(owner string) int64 {
	return 0
}

// Tension reports the current line tension of one rod.
func (l *FishingReelLedger) Tension(rodID string) int {
	return 0
}

// Progress reports how far one fish has been reeled in.
func (l *FishingReelLedger) Progress(rodID string) int {
	return 0
}

// Fish reports the fish currently hooked on one rod.
func (l *FishingReelLedger) Fish(rodID string) (string, bool) {
	return "", false
}

// Zone reports the fishing zone of one rod.
func (l *FishingReelLedger) Zone(rodID string) string {
	return ""
}

// Stats reports the counters of the ledger.
func (l *FishingReelLedger) Stats() ReelStats {
	return ReelStats{}
}

// Generation reports the generation of the ledger.
func (l *FishingReelLedger) Generation() uint64 {
	return l.gen
}

// Snapshot exports the rods, live fish, catch log and counters.
func (l *FishingReelLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *FishingReelLedger) Restore(data []byte) error {
	return errNotImplemented
}

// fishingSnapshot is the serialized form written by Snapshot.
type fishingSnapshot struct {
	Version int
	Config  ReelConfig
	Now     int64
	Gen     uint64
	Rods    []Rod
	Catches []CatchRecord
	Stats   ReelStats
}

// marshalFishingSnapshot encodes a snapshot.
func marshalFishingSnapshot(snap fishingSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validReelConfig reports whether the bounds are usable.
func validReelConfig(cfg ReelConfig) bool {
	return cfg.MaxRods > 0 && cfg.MaxTension > 0 && cfg.MaxProgress > 0 && cfg.MaxCatchLog > 0
}
