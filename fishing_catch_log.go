package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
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
	catches     []uint64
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
	heaviestID  uint64
}

const (
	snapshotMagic   = "FISHLOG1"
	snapshotVersion = uint16(1)
	snapFlagFresh   = uint8(1 << 0)
	snapFlagStale   = uint8(1 << 1)
)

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
		stats:   FishingStats{Trip: 1},
	}
}

// Config returns the bounds the log was built with.
func (f *FishingLog) Config() FishingConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}

// Configure replaces the bounds of the log. Invalid bounds and bounds that
// would shrink the spot ledger or the catch log below their current
// population are rejected without changing anything. A successful configure
// keeps every spot, catch and species count untouched.
func (f *FishingLog) Configure(cfg FishingConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !validFishingConfig(cfg) {
		return ErrInvalidArgument
	}
	if cfg.MaxSpots < len(f.spots) || cfg.MaxCatches < len(f.catches) {
		return ErrInvalidArgument
	}
	f.cfg = cfg
	return nil
}

// AddSpot starts tracking one fishing spot. An empty identity or a spot that
// already exists is rejected with ErrInvalidArgument or ErrSpotExists, and a
// full spot ledger with ErrSpotCapacity. A successful addition starts the spot
// idle in the current trip.
func (f *FishingLog) AddSpot(spotID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if spotID == "" {
		return ErrInvalidArgument
	}
	if _, exists := f.spots[spotID]; exists {
		return ErrSpotExists
	}
	if len(f.spots) >= f.cfg.MaxSpots {
		return ErrSpotCapacity
	}
	f.spots[spotID] = &spotState{spotID: spotID, trip: f.trip}
	f.stats.Spots = len(f.spots)
	return nil
}

// AddSpots starts tracking several fishing spots. An empty batch, more entries
// than the configured batch limit, a duplicated or empty identity, or a spot
// that already exists rejects the whole batch with ErrInvalidArgument or
// ErrSpotExists and changes nothing. A batch that needs more free spots than
// the ledger has left is rejected with ErrSpotCapacity as a whole.
func (f *FishingLog) AddSpots(spotIDs []string) (BatchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(spotIDs) == 0 {
		return BatchResult{}, ErrInvalidArgument
	}
	if len(spotIDs) > f.cfg.MaxBatch {
		return BatchResult{}, ErrBatchBudget
	}
	seen := make(map[string]struct{}, len(spotIDs))
	for _, spotID := range spotIDs {
		if spotID == "" {
			return BatchResult{}, ErrInvalidArgument
		}
		if _, dup := seen[spotID]; dup {
			return BatchResult{}, ErrInvalidArgument
		}
		seen[spotID] = struct{}{}
		if _, exists := f.spots[spotID]; exists {
			return BatchResult{}, ErrInvalidArgument
		}
	}
	if len(f.spots)+len(spotIDs) > f.cfg.MaxSpots {
		return BatchResult{}, ErrSpotCapacity
	}
	for _, spotID := range spotIDs {
		f.spots[spotID] = &spotState{spotID: spotID, trip: f.trip}
	}
	f.stats.Spots = len(f.spots)
	return BatchResult{Accepted: len(spotIDs), Rejected: 0}, nil
}

// Cast places one pending catch on a spot. An empty spot or species identity,
// and a non-positive or over the configured maximum weight are rejected with
// ErrInvalidArgument, an unknown spot with ErrSpotNotFound, and a spot that
// already holds a pending catch with ErrSpotBusy. A successful cast consumes
// nothing from the catch log and reports the pending catch.
func (f *FishingLog) Cast(cast Cast) (SpotReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cast.SpotID == "" || cast.Species == "" || cast.Weight <= 0 || cast.Weight > f.cfg.MaxWeight {
		f.stats.Rejections++
		return SpotReport{}, ErrInvalidArgument
	}
	spot, ok := f.spots[cast.SpotID]
	if !ok {
		f.stats.Rejections++
		return SpotReport{}, ErrSpotNotFound
	}
	if spot.pending != nil {
		return SpotReport{}, ErrSpotBusy
	}
	spot.pending = &pendingCatch{
		species: cast.Species,
		weight:  cast.Weight,
		trip:    f.trip,
	}
	spot.casts++
	f.stats.Casts++
	f.stats.Pending++
	return f.spotReportLocked(spot), nil
}

// Reel claims the pending catch of one spot for one angler. An empty spot or
// angler identity is rejected with ErrInvalidArgument, an unknown spot with
// ErrSpotNotFound, a spot without a pending catch with ErrNoCatch, and a full
// catch log with ErrCatchCapacity while the pending catch stays in place. A
// successful reel records the catch under the next identity, clears the spot
// and updates the angler totals and the species index.
func (f *FishingLog) Reel(spotID, anglerID string) (CatchRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if spotID == "" || anglerID == "" {
		f.stats.Rejections++
		return CatchRecord{}, ErrInvalidArgument
	}
	spot, ok := f.spots[spotID]
	if !ok {
		f.stats.Rejections++
		return CatchRecord{}, ErrSpotNotFound
	}
	pending := spot.pending
	if pending == nil {
		f.stats.Rejections++
		return CatchRecord{}, ErrNoCatch
	}
	if len(f.catches) >= f.cfg.MaxCatches {
		f.stats.Rejections++
		return CatchRecord{}, ErrCatchCapacity
	}

	// Atomically claim the cast: detach the pending catch while holding the
	// single log lock so concurrent reels from every entry point race for the
	// same pointer and exactly one of them wins.
	spot.pending = nil
	f.stats.Pending--

	f.seq++
	record := &catchState{
		catchID:  f.seq,
		spotID:   spotID,
		anglerID: anglerID,
		species:  pending.species,
		weight:   pending.weight,
		trip:     f.trip,
	}
	f.catches[record.catchID] = record

	angler := f.anglers[anglerID]
	if angler == nil {
		angler = &anglerState{anglerID: anglerID, species: make(map[string]int)}
		f.anglers[anglerID] = angler
	}
	angler.catches = append(angler.catches, record.catchID)
	angler.totalWeight += record.weight
	if record.weight > angler.heaviest {
		angler.heaviest = record.weight
	}
	angler.species[record.species]++

	species := f.species[record.species]
	if species == nil {
		species = &speciesState{species: record.species}
		f.species[record.species] = species
	}
	species.catches++
	species.totalWeight += record.weight
	if record.weight > species.heaviest {
		species.heaviest = record.weight
		species.heaviestID = record.catchID
	}

	f.stats.Reels++
	f.stats.Catches = len(f.catches)
	f.stats.Anglers = len(f.anglers)
	if record.weight > f.stats.Heaviest {
		f.stats.Heaviest = record.weight
	}
	return catchRecordLocked(record, f.trip), nil
}

// SpotState reports one spot without exposing the private state behind it.
func (f *FishingLog) SpotState(spotID string) (SpotReport, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	spot, ok := f.spots[spotID]
	if !ok {
		return SpotReport{}, false
	}
	return f.spotReportLocked(spot), true
}

// AnglerTotals aggregates the stored catches of one angler. Archived catches
// still count until reclaimed.
func (f *FishingLog) AnglerTotals(anglerID string) (AnglerSummary, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	angler, ok := f.anglers[anglerID]
	if !ok {
		return AnglerSummary{}, false
	}
	return AnglerSummary{
		AnglerID:    angler.anglerID,
		Catches:     len(angler.catches),
		TotalWeight: angler.totalWeight,
		Heaviest:    angler.heaviest,
		Species:     len(angler.species),
	}, true
}

// AnglerLog returns the stored catches of one angler in catch order.
func (f *FishingLog) AnglerLog(anglerID string) []CatchRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	angler, ok := f.anglers[anglerID]
	if !ok {
		return nil
	}
	log := make([]CatchRecord, 0, len(angler.catches))
	for _, catchID := range angler.catches {
		if record, ok := f.catches[catchID]; ok {
			log = append(log, catchRecordLocked(record, f.trip))
		}
	}
	return log
}

// SpeciesCount reports how many stored catches belong to one species.
func (f *FishingLog) SpeciesCount(species string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if state, ok := f.species[species]; ok {
		return state.catches
	}
	return 0
}

// SpeciesIndex reports the population of every species with stored catches,
// ordered by catch count from high to low and then by species identity.
func (f *FishingLog) SpeciesIndex() []SpeciesEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.speciesEntriesLocked()
}

// RefreshSpeciesIndex reports the population of the maintained species
// index. The index is updated incrementally by every reel and rebuilt from
// the catch facts after compaction or restore, so a refresh only materialises
// the bounded ordered view and never scans or sorts the catch ledger.
func (f *FishingLog) RefreshSpeciesIndex() (SpeciesIndexReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stats.Refreshes++
	f.fresh = true
	f.stale = false
	return SpeciesIndexReport{
		Trip:      f.trip,
		Species:   len(f.species),
		Catches:   len(f.catches),
		Refreshed: true,
		Stale:     false,
	}, nil
}

// SpeciesIndexStatus reports the current trip and the species index
// population together with its freshness.
func (f *FishingLog) SpeciesIndexStatus() SpeciesIndexReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return SpeciesIndexReport{
		Trip:      f.trip,
		Species:   len(f.species),
		Catches:   len(f.catches),
		Refreshed: f.fresh,
		Stale:     f.stale,
	}
}

// HeaviestCatch reports the heaviest stored catch of one species.
func (f *FishingLog) HeaviestCatch(species string) (CatchRecord, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state, ok := f.species[species]
	if !ok || state.heaviestID == 0 {
		return CatchRecord{}, false
	}
	record, ok := f.catches[state.heaviestID]
	if !ok {
		return CatchRecord{}, false
	}
	return catchRecordLocked(record, f.trip), true
}

// TopSpecies reports the leading species by catch count. A limit below one is
// rejected with ErrInvalidArgument and a limit above the configured ceiling
// with ErrIndexBudget.
func (f *FishingLog) TopSpecies(limit int) ([]SpeciesEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if limit < 1 {
		return nil, ErrInvalidArgument
	}
	if limit > f.cfg.MaxTop {
		return nil, ErrIndexBudget
	}
	entries := f.speciesEntriesLocked()
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}

// RemoveSpot stops tracking one spot, active or idle, and frees its slot
// immediately. A pending catch is discarded. Unknown spots are rejected.
func (f *FishingLog) RemoveSpot(spotID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if spotID == "" {
		return ErrInvalidArgument
	}
	spot, ok := f.spots[spotID]
	if !ok {
		return ErrSpotNotFound
	}
	if spot.pending != nil {
		f.stats.Pending--
	}
	delete(f.spots, spotID)
	f.stats.Spots = len(f.spots)
	f.stats.Removals++
	return nil
}

// RotateTrip advances the trip and returns the new value. Every active catch
// becomes archived so it leaves the current trip, pending casts are discarded,
// and stored catches stay on the books until reclaimed. Species counts are
// unaffected until reclaiming.
func (f *FishingLog) RotateTrip() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trip++
	for _, spot := range f.spots {
		spot.pending = nil
		spot.trip = f.trip
	}
	f.stats.Trips++
	f.stats.Trip = f.trip
	f.stats.Pending = 0
	return f.trip
}

// Trip returns the current trip.
func (f *FishingLog) Trip() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.trip
}

// Compact reclaims archived catches that lie more than TripRetention trips
// behind the current trip and reports how many catches were reclaimed together
// with how many archived catches are still retained. It never changes an
// active catch or a pending cast.
func (f *FishingLog) Compact() (CompactionStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reclaimed := 0
	archivedRetained := 0
	for catchID, record := range f.catches {
		switch {
		case record.trip < f.trip && f.trip-record.trip > f.cfg.TripRetention:
			delete(f.catches, catchID)
			reclaimed++
			f.stats.Reclaimed++
		case record.trip < f.trip:
			archivedRetained++
		}
	}
	if reclaimed > 0 {
		anglers, species, heaviest := rebuildIndexesLocked(f.catches)
		f.anglers = anglers
		f.species = species
		f.stats.Anglers = len(f.anglers)
		f.stats.Heaviest = heaviest
	}
	f.stats.Catches = len(f.catches)
	f.stats.Compactions++
	f.last = CompactionStatus{
		Catches: reclaimed,
		Pending: archivedRetained,
		Trip:    f.trip,
	}
	return f.last, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (f *FishingLog) Compaction() CompactionStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// SpotCount reports how many spots the log tracks.
func (f *FishingLog) SpotCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.spots)
}

// CatchCount reports how many catches the log retains, archived catches
// included.
func (f *FishingLog) CatchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.catches)
}

// AnglerCount reports how many anglers have at least one stored catch.
func (f *FishingLog) AnglerCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.anglers)
}

// Stats reports the counters of the fishing log.
func (f *FishingLog) Stats() FishingStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
}

// Snapshot exports the whole fishing log, including spots, catches, the
// species index and the stats, as opaque bytes.
func (f *FishingLog) Snapshot() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	writer := &snapshotWriter{}
	writer.bytes([]byte(snapshotMagic))
	writer.u16(snapshotVersion)

	writer.i64(int64(f.cfg.MaxSpots))
	writer.i64(int64(f.cfg.MaxCatches))
	writer.i64(int64(f.cfg.MaxBatch))
	writer.i64(f.cfg.MaxWeight)
	writer.i64(int64(f.cfg.MaxTop))
	writer.u64(f.cfg.TripRetention)

	writer.u64(f.trip)
	writer.u64(f.seq)
	var flags uint8
	if f.fresh {
		flags |= snapFlagFresh
	}
	if f.stale {
		flags |= snapFlagStale
	}
	writer.u8(flags)

	writer.i64(int64(f.stats.Spots))
	writer.i64(int64(f.stats.Catches))
	writer.i64(int64(f.stats.Anglers))
	writer.i64(int64(f.stats.Pending))
	writer.i64(int64(f.stats.Casts))
	writer.i64(int64(f.stats.Reels))
	writer.i64(int64(f.stats.Rejections))
	writer.i64(int64(f.stats.Removals))
	writer.u64(f.stats.Trips)
	writer.i64(int64(f.stats.Refreshes))
	writer.i64(int64(f.stats.Compactions))
	writer.i64(int64(f.stats.Reclaimed))
	writer.u64(f.stats.Trip)
	writer.i64(f.stats.Heaviest)

	writer.i64(int64(f.last.Catches))
	writer.i64(int64(f.last.Pending))
	writer.u64(f.last.Trip)

	spotIDs := make([]string, 0, len(f.spots))
	for spotID := range f.spots {
		spotIDs = append(spotIDs, spotID)
	}
	sort.Strings(spotIDs)
	writer.u32(uint32(len(spotIDs)))
	for _, spotID := range spotIDs {
		spot := f.spots[spotID]
		writer.str(spot.spotID)
		writer.i64(int64(spot.casts))
		writer.u64(spot.trip)
		if spot.pending == nil {
			writer.u8(0)
		} else {
			writer.u8(1)
			writer.str(spot.pending.species)
			writer.i64(spot.pending.weight)
			writer.u64(spot.pending.trip)
		}
	}

	catchIDs := make([]uint64, 0, len(f.catches))
	for catchID := range f.catches {
		catchIDs = append(catchIDs, catchID)
	}
	sort.Slice(catchIDs, func(i, j int) bool { return catchIDs[i] < catchIDs[j] })
	writer.u32(uint32(len(catchIDs)))
	for _, catchID := range catchIDs {
		record := f.catches[catchID]
		writer.u64(record.catchID)
		writer.str(record.spotID)
		writer.str(record.anglerID)
		writer.str(record.species)
		writer.i64(record.weight)
		writer.u64(record.trip)
	}

	checksum := crc32.ChecksumIEEE(writer.buf)
	writer.u32(checksum)
	return writer.buf, nil
}

// Restore replaces the whole fishing log with an opaque snapshot. A malformed
// snapshot is rejected without changing the current log.
func (f *FishingLog) Restore(data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(data) < len(snapshotMagic)+2+4 {
		return ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	payloadEnd := len(data) - 4
	storedChecksum := binary.BigEndian.Uint32(data[payloadEnd:])
	if crc32.ChecksumIEEE(data[:payloadEnd]) != storedChecksum {
		return ErrBadSnapshot
	}

	reader := &snapshotReader{data: data[:payloadEnd], pos: len(snapshotMagic)}
	version := reader.u16()
	if reader.bad || version != snapshotVersion {
		return ErrBadSnapshot
	}

	cfg := FishingConfig{
		MaxSpots:      int(reader.i64()),
		MaxCatches:    int(reader.i64()),
		MaxBatch:      int(reader.i64()),
		MaxWeight:     reader.i64(),
		MaxTop:        int(reader.i64()),
		TripRetention: reader.u64(),
	}
	trip := reader.u64()
	seq := reader.u64()
	flags := reader.u8()
	stats := FishingStats{
		Spots:       int(reader.i64()),
		Catches:     int(reader.i64()),
		Anglers:     int(reader.i64()),
		Pending:     int(reader.i64()),
		Casts:       int(reader.i64()),
		Reels:       int(reader.i64()),
		Rejections:  int(reader.i64()),
		Removals:    int(reader.i64()),
		Trips:       reader.u64(),
		Refreshes:   int(reader.i64()),
		Compactions: int(reader.i64()),
		Reclaimed:   int(reader.i64()),
		Trip:        reader.u64(),
		Heaviest:    reader.i64(),
	}
	last := CompactionStatus{
		Catches: int(reader.i64()),
		Pending: int(reader.i64()),
		Trip:    reader.u64(),
	}

	spotCount := int(reader.u32())
	spots := make(map[string]*spotState, spotCount)
	for i := 0; i < spotCount; i++ {
		spotID := reader.str()
		spot := &spotState{
			spotID: spotID,
			casts:  int(reader.i64()),
			trip:   reader.u64(),
		}
		hasPending := reader.u8()
		switch hasPending {
		case 0:
		case 1:
			spot.pending = &pendingCatch{
				species: reader.str(),
				weight:  reader.i64(),
				trip:    reader.u64(),
			}
		default:
			reader.bad = true
		}
		if _, duplicate := spots[spotID]; duplicate {
			reader.bad = true
		}
		spots[spotID] = spot
	}

	catchCount := int(reader.u32())
	catches := make(map[uint64]*catchState, catchCount)
	for i := 0; i < catchCount; i++ {
		catchID := reader.u64()
		record := &catchState{
			catchID:  catchID,
			spotID:   reader.str(),
			anglerID: reader.str(),
			species:  reader.str(),
			weight:   reader.i64(),
			trip:     reader.u64(),
		}
		if catchID == 0 {
			reader.bad = true
		}
		if _, duplicate := catches[catchID]; duplicate {
			reader.bad = true
		}
		catches[catchID] = record
	}

	if reader.bad || reader.pos != len(reader.data) {
		return ErrBadSnapshot
	}
	if !validFishingConfig(cfg) || trip == 0 || seq == 0 && len(catches) > 0 {
		return ErrBadSnapshot
	}

	// Rebuild every projection from the single source of truth: the catch
	// ledger. Restored species counts, angler summaries and heaviest records
	// therefore agree with the restored facts by construction.
	anglers, species, globalHeaviest := rebuildIndexesLocked(catches)
	pendingCount := 0
	for _, spot := range spots {
		if spot.pending != nil {
			pendingCount++
		}
	}
	stats.Spots = len(spots)
	stats.Catches = len(catches)
	stats.Anglers = len(anglers)
	stats.Pending = pendingCount
	stats.Heaviest = globalHeaviest
	stats.Trip = trip

	f.cfg = cfg
	f.trip = trip
	f.seq = seq
	f.spots = spots
	f.catches = catches
	f.anglers = anglers
	f.species = species
	f.fresh = flags&snapFlagFresh != 0
	f.stale = flags&snapFlagStale != 0
	f.stats = stats
	f.last = last
	return nil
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

func (f *FishingLog) spotReportLocked(spot *spotState) SpotReport {
	report := SpotReport{
		SpotID:  spot.spotID,
		Pending: spot.pending != nil,
		Casts:   spot.casts,
		Trip:    spot.trip,
	}
	if spot.pending != nil {
		report.Species = spot.pending.species
		report.Weight = spot.pending.weight
	}
	return report
}

func catchRecordLocked(record *catchState, currentTrip uint64) CatchRecord {
	state := CatchActive
	if record.trip != currentTrip {
		state = CatchArchived
	}
	return CatchRecord{
		CatchID:  record.catchID,
		SpotID:   record.spotID,
		AnglerID: record.anglerID,
		Species:  record.species,
		Weight:   record.weight,
		Trip:     record.trip,
		State:    state,
	}
}

func (f *FishingLog) speciesEntriesLocked() []SpeciesEntry {
	entries := make([]SpeciesEntry, 0, len(f.species))
	for _, state := range f.species {
		entries = append(entries, SpeciesEntry{
			Species:     state.species,
			Catches:     state.catches,
			TotalWeight: state.totalWeight,
			Heaviest:    state.heaviest,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Catches != entries[j].Catches {
			return entries[i].Catches > entries[j].Catches
		}
		return entries[i].Species < entries[j].Species
	})
	return entries
}

// rebuildIndexesLocked replays the catch ledger in catch-id order and rebuilds
// the angler aggregates and the species index. Callers must hold f.mu; the
// helper itself is pure over the supplied ledger.
func rebuildIndexesLocked(catches map[uint64]*catchState) (map[string]*anglerState, map[string]*speciesState, int64) {
	anglers := make(map[string]*anglerState)
	species := make(map[string]*speciesState)
	ids := make([]uint64, 0, len(catches))
	for catchID := range catches {
		ids = append(ids, catchID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	var globalHeaviest int64
	for _, catchID := range ids {
		record := catches[catchID]

		angler := anglers[record.anglerID]
		if angler == nil {
			angler = &anglerState{
				anglerID: record.anglerID,
				species:  make(map[string]int),
			}
			anglers[record.anglerID] = angler
		}
		angler.catches = append(angler.catches, record.catchID)
		angler.totalWeight += record.weight
		if record.weight > angler.heaviest {
			angler.heaviest = record.weight
		}
		angler.species[record.species]++

		state := species[record.species]
		if state == nil {
			state = &speciesState{species: record.species}
			species[record.species] = state
		}
		state.catches++
		state.totalWeight += record.weight
		if record.weight > state.heaviest {
			state.heaviest = record.weight
			state.heaviestID = record.catchID
		}
		if record.weight > globalHeaviest {
			globalHeaviest = record.weight
		}
	}
	return anglers, species, globalHeaviest
}

type snapshotWriter struct {
	buf []byte
}

func (w *snapshotWriter) bytes(value []byte) {
	w.buf = append(w.buf, value...)
}

func (w *snapshotWriter) u8(value uint8) {
	w.buf = append(w.buf, value)
}

func (w *snapshotWriter) u16(value uint16) {
	var encoded [2]byte
	binary.BigEndian.PutUint16(encoded[:], value)
	w.bytes(encoded[:])
}

func (w *snapshotWriter) u32(value uint32) {
	var encoded [4]byte
	binary.BigEndian.PutUint32(encoded[:], value)
	w.bytes(encoded[:])
}

func (w *snapshotWriter) u64(value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	w.bytes(encoded[:])
}

func (w *snapshotWriter) i64(value int64) {
	w.u64(uint64(value))
}

func (w *snapshotWriter) str(value string) {
	w.u32(uint32(len(value)))
	w.buf = append(w.buf, value...)
}

type snapshotReader struct {
	data []byte
	pos  int
	bad  bool
}

func (r *snapshotReader) u8() uint8 {
	if r.bad || r.pos+1 > len(r.data) {
		r.bad = true
		return 0
	}
	value := r.data[r.pos]
	r.pos++
	return value
}

func (r *snapshotReader) u16() uint16 {
	if r.bad || r.pos+2 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.BigEndian.Uint16(r.data[r.pos:])
	r.pos += 2
	return value
}

func (r *snapshotReader) u32() uint32 {
	if r.bad || r.pos+4 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.BigEndian.Uint32(r.data[r.pos:])
	r.pos += 4
	return value
}

func (r *snapshotReader) u64() uint64 {
	if r.bad || r.pos+8 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.BigEndian.Uint64(r.data[r.pos:])
	r.pos += 8
	return value
}

func (r *snapshotReader) i64() int64 {
	return int64(r.u64())
}

func (r *snapshotReader) str() string {
	length := r.u32()
	if r.bad || r.pos+int(length) > len(r.data) {
		r.bad = true
		return ""
	}
	value := string(r.data[r.pos : r.pos+int(length)])
	r.pos += int(length)
	return value
}
