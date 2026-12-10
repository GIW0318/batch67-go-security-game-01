package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the fishing log.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSpotExists      = errors.New("fishing spot already exists")
	ErrSpotNotFound    = errors.New("fishing spot not found")
	ErrSpotBusy        = errors.New("fishing spot already holds a pending catch")
	ErrNoCatch         = errors.New("fishing spot holds no pending catch")
	ErrSpotCapacity    = errors.New("fishing spot capacity reached")
	ErrCatchCapacity   = errors.New("catch log capacity reached")
	ErrBatchBudget     = errors.New("spot batch exceeds the configured limit")
	ErrIndexBudget     = errors.New("species request exceeds the configured ceiling")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Catch states kept by the fishing log.
const (
	// CatchActive marks a catch recorded during the current trip.
	CatchActive = "active"
	// CatchArchived marks a catch from an earlier trip.
	CatchArchived = "archived"
)

// FishingConfig bounds one fishing log together with its spots and catch
// index.
type FishingConfig struct {
	// MaxSpots caps the number of spots the log tracks.
	MaxSpots int
	// MaxCatches caps how many catch records the log retains, archived
	// records included.
	MaxCatches int
	// MaxBatch caps the entries accepted by one spot batch.
	MaxBatch int
	// MaxWeight caps the weight one cast may carry.
	MaxWeight int64
	// MaxTop caps one species request.
	MaxTop int
	// TripRetention is how many trips an archived catch stays on the books
	// before it may be reclaimed.
	TripRetention uint64
}

// Cast is one caller supplied attempt to place a pending catch on a spot.
type Cast struct {
	SpotID  string
	Species string
	Weight  int64
}

// CatchRecord is the externally visible state of one recorded catch.
type CatchRecord struct {
	CatchID  uint64
	SpotID   string
	AnglerID string
	Species  string
	Weight   int64
	Trip     uint64
	State    string
}

// SpotReport is the externally visible state of one fishing spot.
type SpotReport struct {
	SpotID  string
	Pending bool
	Species string
	Weight  int64
	Casts   int
	Trip    uint64
}

// AnglerSummary aggregates the catches recorded for one angler.
type AnglerSummary struct {
	AnglerID    string
	Catches     int
	TotalWeight int64
	Heaviest    int64
	Species     int
}

// SpeciesEntry is the population of one species in the catch index.
type SpeciesEntry struct {
	Species     string
	Catches     int
	TotalWeight int64
	Heaviest    int64
}

// SpeciesIndexReport reports the state of the materialised species index.
type SpeciesIndexReport struct {
	Trip      uint64
	Species   int
	Catches   int
	Refreshed bool
	Stale     bool
}

// BatchResult counts what one spot batch did.
type BatchResult struct {
	Accepted int
	Rejected int
}

// CompactionStatus reports the outcome of one compaction pass.
type CompactionStatus struct {
	Catches int
	Pending int
	Trip    uint64
}

// FishingStats counts the activity of one fishing log.
type FishingStats struct {
	Spots       int
	Catches     int
	Anglers     int
	Pending     int
	Casts       int
	Reels       int
	Rejections  int
	Removals    int
	Trips       uint64
	Refreshes   int
	Compactions int
	Reclaimed   int
	Trip        uint64
	Heaviest    int64
}

// FishingLog keeps the spot ledger, the catch log and the species index on one
// shared trip and budget.
type FishingLog struct {
	cfg     FishingConfig
	mu      sync.Mutex
	trip    uint64
	seq     uint64
	spots   map[string]*spotState
	catches map[uint64]*catchState
	anglers map[string]*anglerState
	species map[string]*speciesState
	fresh   bool
	stale   bool
	stats   FishingStats
	last    CompactionStatus
}

// spotState is the private state of one fishing spot.
type spotState struct {
	spotID  string
	pending *pendingCatch
	casts   int
	trip    uint64
}

// pendingCatch is the private state of one cast waiting to be reeled in.
type pendingCatch struct {
	species string
	weight  int64
	trip    uint64
}

// catchState is the private record of one recorded catch.
type catchState struct {
	catchID  uint64
	spotID   string
	anglerID string
	species  string
	weight   int64
	trip     uint64
}

// anglerState is the private aggregate of one angler's catches.
type anglerState struct {
	anglerID    string
	catches     []*catchState
	totalWeight int64
	heaviest    int64
	species     map[string]int
}

// speciesState is the private aggregate of one species.
type speciesState struct {
	species     string
	catches     int
	totalWeight int64
	heaviest    int64
}

// NewFishingLog builds an empty fishing log in trip one. No spot is tracked,
// no catch has been recorded and the species index has never been refreshed.
func NewFishingLog(cfg FishingConfig) *FishingLog {
	return &FishingLog{
		cfg:     cfg,
		trip:    1,
		spots:   make(map[string]*spotState),
		catches: make(map[uint64]*catchState),
		anglers: make(map[string]*anglerState),
		species: make(map[string]*speciesState),
		stale:   true,
	}
}

// Config returns the bounds the log was built with.
func (f *FishingLog) Config() FishingConfig {
	return f.cfg
}

// Configure replaces the bounds of the log. Invalid bounds and bounds that
// would shrink the spot ledger or the catch log below their current
// population are rejected without changing anything. A successful configure
// keeps every spot, catch and species count untouched.
func (f *FishingLog) Configure(cfg FishingConfig) error {
	return errNotImplemented
}

// AddSpot starts tracking one fishing spot. An empty identity or a spot that
// already exists is rejected with ErrInvalidArgument or ErrSpotExists, and a
// full spot ledger with ErrSpotCapacity. A successful addition starts the spot
// idle in the current trip.
func (f *FishingLog) AddSpot(spotID string) error {
	return errNotImplemented
}

// AddSpots starts tracking several fishing spots. An empty batch, more entries
// than the configured batch limit, a duplicated or empty identity, or a spot
// that already exists rejects the whole batch with ErrInvalidArgument or
// ErrSpotExists and changes nothing. A batch that needs more free spots than
// the ledger has left is rejected with ErrSpotCapacity as a whole.
func (f *FishingLog) AddSpots(spotIDs []string) (BatchResult, error) {
	return BatchResult{}, errNotImplemented
}

// Cast places one pending catch on a spot. An empty spot or species identity,
// and a non-positive or over the configured maximum weight are rejected with
// ErrInvalidArgument, an unknown spot with ErrSpotNotFound, and a spot that
// already holds a pending catch with ErrSpotBusy. A successful cast consumes
// nothing from the catch log and reports the pending catch.
func (f *FishingLog) Cast(cast Cast) (SpotReport, error) {
	return SpotReport{}, errNotImplemented
}

// Reel claims the pending catch of one spot for one angler. An empty spot or
// angler identity is rejected with ErrInvalidArgument, an unknown spot with
// ErrSpotNotFound, a spot without a pending catch with ErrNoCatch, and a full
// catch log with ErrCatchCapacity while the pending catch stays in place. A
// successful reel records the catch under the next identity, clears the spot
// and updates the angler totals and the species index.
func (f *FishingLog) Reel(spotID, anglerID string) (CatchRecord, error) {
	return CatchRecord{}, errNotImplemented
}

// SpotState reports one spot without exposing the private state behind it.
func (f *FishingLog) SpotState(spotID string) (SpotReport, bool) {
	return SpotReport{}, false
}

// AnglerTotals aggregates the stored catches of one angler. Archived catches
// still count until reclaimed.
func (f *FishingLog) AnglerTotals(anglerID string) (AnglerSummary, bool) {
	return AnglerSummary{}, false
}

// AnglerLog returns the stored catches of one angler in catch order.
func (f *FishingLog) AnglerLog(anglerID string) []CatchRecord {
	return nil
}

// SpeciesCount reports how many stored catches belong to one species.
func (f *FishingLog) SpeciesCount(species string) int {
	return 0
}

// SpeciesIndex reports the population of every species with stored catches,
// ordered by catch count from high to low and then by species identity.
func (f *FishingLog) SpeciesIndex() []SpeciesEntry {
	return nil
}

// RefreshSpeciesIndex rebuilds the species index from the catch log and
// reports the resulting population. It never changes a catch.
func (f *FishingLog) RefreshSpeciesIndex() (SpeciesIndexReport, error) {
	return SpeciesIndexReport{}, errNotImplemented
}

// SpeciesIndexStatus reports the current trip and the species index
// population together with its freshness.
func (f *FishingLog) SpeciesIndexStatus() SpeciesIndexReport {
	return SpeciesIndexReport{}
}

// HeaviestCatch reports the heaviest stored catch of one species.
func (f *FishingLog) HeaviestCatch(species string) (CatchRecord, bool) {
	return CatchRecord{}, false
}

// TopSpecies reports the leading species by catch count. A limit below one is
// rejected with ErrInvalidArgument and a limit above the configured ceiling
// with ErrIndexBudget.
func (f *FishingLog) TopSpecies(limit int) ([]SpeciesEntry, error) {
	return nil, errNotImplemented
}

// RemoveSpot stops tracking one spot, active or idle, and frees its slot
// immediately. A pending catch is discarded. Unknown spots are rejected.
func (f *FishingLog) RemoveSpot(spotID string) error {
	return errNotImplemented
}

// RotateTrip advances the trip and returns the new value. Every active catch
// becomes archived so it leaves the current trip, pending casts are discarded,
// and stored catches stay on the books until reclaimed. Species counts are
// unaffected until reclaiming.
func (f *FishingLog) RotateTrip() uint64 {
	return 0
}

// Trip returns the current trip.
func (f *FishingLog) Trip() uint64 {
	return f.trip
}

// Compact reclaims archived catches that lie more than TripRetention trips
// behind the current trip and reports how many catches were reclaimed together
// with how many archived catches are still retained. It never changes an
// active catch or a pending cast.
func (f *FishingLog) Compact() (CompactionStatus, error) {
	return CompactionStatus{}, errNotImplemented
}

// Compaction reports the outcome of the latest compaction pass.
func (f *FishingLog) Compaction() CompactionStatus {
	return f.last
}

// SpotCount reports how many spots the log tracks.
func (f *FishingLog) SpotCount() int {
	return 0
}

// CatchCount reports how many catches the log retains, archived catches
// included.
func (f *FishingLog) CatchCount() int {
	return 0
}

// AnglerCount reports how many anglers have at least one stored catch.
func (f *FishingLog) AnglerCount() int {
	return 0
}

// Stats reports the counters of the fishing log.
func (f *FishingLog) Stats() FishingStats {
	return f.stats
}

// Snapshot exports the whole fishing log, including spots, catches, the
// species index and the stats, as opaque bytes.
func (f *FishingLog) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole fishing log with an opaque snapshot. A malformed
// snapshot is rejected without changing the current log.
func (f *FishingLog) Restore(data []byte) error {
	return errNotImplemented
}

// validFishingConfig reports whether the bounds are usable.
func validFishingConfig(cfg FishingConfig) bool {
	return cfg.MaxSpots > 0 &&
		cfg.MaxCatches > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.MaxBatch <= cfg.MaxSpots &&
		cfg.MaxWeight > 0 &&
		cfg.MaxTop > 0 &&
		cfg.MaxTop <= cfg.MaxSpots
}
