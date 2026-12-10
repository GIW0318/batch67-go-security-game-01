package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

var errZiplineInconsistent = errors.New("zipline ledger state is inconsistent")

// Errors reported by the zipline reservation ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrLineUnknown     = errors.New("line is not registered")
	ErrLineExists      = errors.New("line is already registered")
	ErrLineRetired     = errors.New("line is retired")
	ErrLineLimit       = errors.New("line capacity reached")
	ErrLineBusy        = errors.New("line still carries riders")
	ErrAnchorLimit     = errors.New("anchor capacity reached")
	ErrRiderUnknown    = errors.New("rider is not tracked")
	ErrRiderLimit      = errors.New("rider capacity reached")
	ErrRiderBusy       = errors.New("rider already holds a chair")
	ErrLineFull        = errors.New("line has no free chair")
	ErrUnreachable     = errors.New("departure anchor is not reachable")
	ErrChairUnknown    = errors.New("chair is not registered")
	ErrChairLimit      = errors.New("chair capacity reached")
	ErrChairState      = errors.New("chair is not usable")
	ErrChairStale      = errors.New("chair belongs to an older line")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// ZiplineConfig bounds one zipline reservation ledger.
type ZiplineConfig struct {
	MaxAnchors    int // distinct anchors the ledger may know
	MaxLines      int // line records the ledger may hold, retired records included
	MaxRiders     int // riders the ledger may track
	MaxChairs     int // chairs that may be reserved at once
	RebuildBudget int // anchors one reachability rebuild pass may process
}

// ZiplineLine is one registered zipline between two anchors.
type ZiplineLine struct {
	ID         string
	From       string
	To         string
	Capacity   int
	Generation uint64
	Active     bool
	Riders     int // chairs currently reserved on this line
}

// ZiplineRider is one tracked rider. Anchor is the place the rider waits at.
type ZiplineRider struct {
	ID       string
	Anchor   string
	Chair    string // chair currently held, empty when the rider holds none
	Rides    int
	Revision uint64
}

// ZiplineChair is one reservation on one line.
type ZiplineChair struct {
	ChairID    string
	RiderID    string
	LineID     string
	Generation uint64
	Active     bool
	Revision   uint64
}

// ZiplineRide is the outcome of one completed ride.
type ZiplineRide struct {
	ChairID    string
	RiderID    string
	LineID     string
	From       string
	To         string
	Generation uint64
	Revision   uint64
}

// ZiplineRebuildReport is the outcome of one bounded reachability rebuild.
type ZiplineRebuildReport struct {
	Examined   int // dirty anchors inspected in this pass
	Rebuilt    int // anchors whose reachable set was rebuilt
	Remaining  int // dirty anchors still waiting after the pass
	BudgetLeft int // anchors the pass was allowed to inspect but did not
	Generation uint64
}

// ZiplineStats counts the activity of one reservation ledger.
type ZiplineStats struct {
	Anchors    int
	Lines      int
	Active     int
	Riders     int
	Chairs     int   // chairs currently reserved
	Rides      int64 // completed rides
	Cancels    int64 // chairs released without a ride
	Rebuilds   int64 // anchors whose reachable set was rebuilt
	Rejected   int64
	Revision   uint64
	Generation uint64
}

type ziplineAnchorID uint32

type ziplineLineState struct {
	line ZiplineLine
	from ziplineAnchorID
	to   ziplineAnchorID
}

type ziplineRiderState struct {
	rider  ZiplineRider
	anchor ziplineAnchorID
}

type ziplineChairState struct {
	chair ZiplineChair
	seq   uint64
}

type ziplineReachCacheEntry struct {
	bits    []uint64
	version uint64
}

type ziplineChairSnapshot struct {
	Chair ZiplineChair `json:"chair"`
	Seq   uint64       `json:"seq"`
}

type ziplineSnapshotDocument struct {
	Magic      string                 `json:"magic"`
	Version    int                    `json:"version"`
	Config     ZiplineConfig          `json:"config"`
	Generation uint64                 `json:"generation"`
	Revision   uint64                 `json:"revision"`
	Sequence   uint64                 `json:"sequence"`
	Stats      ZiplineStats           `json:"stats"`
	Anchors    []string               `json:"anchors"`
	Lines      []ZiplineLine          `json:"lines"`
	Riders     []ZiplineRider         `json:"riders"`
	Chairs     []ziplineChairSnapshot `json:"chairs"`
	Dirty      []string               `json:"dirty"`
}

type ziplinePreparedSnapshot struct {
	anchorNames []string
	anchorIDs   map[string]ziplineAnchorID
	anchorOrder []ziplineAnchorID
	lines       map[string]*ziplineLineState
	riders      map[string]*ziplineRiderState
	chairs      map[string]*ziplineChairState
	adjacency   map[ziplineAnchorID]map[ziplineAnchorID]int
	dirtySet    map[string]struct{}
}

const ziplineSnapshotMagic = "gsb-batch67-go-game-zipline-ride-reservation-v1"
const ziplineSnapshotVersion = 1

// ZiplineReservationLedger arbitrates lines, the reachability index built from
// them, riders, chairs and the departure matching shared by the reservation
// and rebuild paths.
type ZiplineReservationLedger struct {
	cfg ZiplineConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64

	anchorNames []string
	anchorIDs   map[string]ziplineAnchorID
	anchorOrder []ziplineAnchorID

	lines  map[string]*ziplineLineState
	riders map[string]*ziplineRiderState
	chairs map[string]*ziplineChairState

	// adjacency stores the number of active lines for each directed anchor
	// pair. Parallel lines share one reachability edge while their line records
	// remain separate facts.
	adjacency map[ziplineAnchorID]map[ziplineAnchorID]int

	// reachCache contains compact reachability bitmaps tagged with the line
	// fact version that produced them.
	reachCache   []ziplineReachCacheEntry
	reachVersion uint64

	dirty    []string
	dirtySet map[string]struct{}

	stats ZiplineStats
}

// NewZiplineReservationLedger builds a usable, empty ledger with the given
// bounds. The ledger starts at generation 1 and revision 0.
func NewZiplineReservationLedger(cfg ZiplineConfig) *ZiplineReservationLedger {
	return &ZiplineReservationLedger{
		cfg:        cfg,
		generation: 1,
		anchorIDs:  make(map[string]ziplineAnchorID),
		lines:      make(map[string]*ziplineLineState),
		riders:     make(map[string]*ziplineRiderState),
		chairs:     make(map[string]*ziplineChairState),
		adjacency:  make(map[ziplineAnchorID]map[ziplineAnchorID]int),
		dirtySet:   make(map[string]struct{}),
		stats:      ZiplineStats{Generation: 1},
	}
}

func validZiplineConfig(cfg ZiplineConfig) bool {
	return cfg.MaxAnchors > 0 && cfg.MaxLines > 0 && cfg.MaxRiders > 0 &&
		cfg.MaxChairs > 0 && cfg.RebuildBudget > 0
}

func sortedStringKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (z *ZiplineReservationLedger) rejectLocked() {
	z.stats.Rejected++
}

func (z *ZiplineReservationLedger) bumpRevisionLocked() {
	z.revision++
	z.stats.Revision = z.revision
}

func (z *ZiplineReservationLedger) bumpGenerationLocked() {
	z.generation++
	z.stats.Generation = z.generation
}

func (z *ZiplineReservationLedger) checkAnchorCapacityLocked(names ...string) error {
	seen := make(map[string]struct{}, len(names))
	added := 0
	for _, name := range names {
		if name == "" {
			return ErrInvalidArgument
		}
		if _, duplicate := seen[name]; duplicate {
			continue
		}
		seen[name] = struct{}{}
		if _, known := z.anchorIDs[name]; !known {
			added++
		}
	}
	if z.cfg.MaxAnchors <= 0 || len(z.anchorNames)+added > z.cfg.MaxAnchors {
		return ErrAnchorLimit
	}
	return nil
}

func (z *ZiplineReservationLedger) addAnchorLocked(name string) ziplineAnchorID {
	if id, ok := z.anchorIDs[name]; ok {
		return id
	}
	id := ziplineAnchorID(len(z.anchorNames))
	z.anchorIDs[name] = id
	z.anchorNames = append(z.anchorNames, name)
	position := sort.Search(len(z.anchorOrder), func(i int) bool {
		return z.anchorNames[z.anchorOrder[i]] >= name
	})
	z.anchorOrder = append(z.anchorOrder, 0)
	copy(z.anchorOrder[position+1:], z.anchorOrder[position:])
	z.anchorOrder[position] = id
	return id
}

func (z *ZiplineReservationLedger) markDirtyLocked(names ...string) {
	for _, name := range names {
		if name == "" {
			continue
		}
		if _, pending := z.dirtySet[name]; pending {
			continue
		}
		z.dirtySet[name] = struct{}{}
		z.dirty = append(z.dirty, name)
	}
}

func (z *ZiplineReservationLedger) invalidateReachLocked() {
	z.reachVersion++
}

func addAdjacencyEdge(adjacency map[ziplineAnchorID]map[ziplineAnchorID]int, from, to ziplineAnchorID) {
	neighbors := adjacency[from]
	if neighbors == nil {
		neighbors = make(map[ziplineAnchorID]int)
		adjacency[from] = neighbors
	}
	neighbors[to]++
}

func removeAdjacencyEdge(adjacency map[ziplineAnchorID]map[ziplineAnchorID]int, from, to ziplineAnchorID) {
	neighbors := adjacency[from]
	if neighbors == nil {
		return
	}
	if count := neighbors[to]; count <= 1 {
		delete(neighbors, to)
	} else {
		neighbors[to] = count - 1
	}
	if len(neighbors) == 0 {
		delete(adjacency, from)
	}
}

func bitmapWordCount(anchorCount int) int {
	return (anchorCount + 63) / 64
}

func setBitmapBit(bits []uint64, id ziplineAnchorID) {
	word := int(id / 64)
	if word < len(bits) {
		bits[word] |= 1 << uint(id%64)
	}
}

func bitmapHasBit(bits []uint64, id ziplineAnchorID) bool {
	word := int(id / 64)
	return word < len(bits) && bits[word]&(1<<uint(id%64)) != 0
}

func clearBitmapBit(bits []uint64, id ziplineAnchorID) {
	word := int(id / 64)
	if word < len(bits) {
		bits[word] &^= 1 << uint(id%64)
	}
}

func computeReachBitmap(adjacency map[ziplineAnchorID]map[ziplineAnchorID]int, start ziplineAnchorID, anchorCount int) []uint64 {
	bits := make([]uint64, bitmapWordCount(anchorCount))
	setBitmapBit(bits, start)
	stack := make([]ziplineAnchorID, 0, 16)
	stack = append(stack, start)
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for next := range adjacency[current] {
			if !bitmapHasBit(bits, next) {
				setBitmapBit(bits, next)
				stack = append(stack, next)
			}
		}
	}
	clearBitmapBit(bits, start)
	return bits
}

func bitmapsEqual(left, right []uint64) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func (z *ZiplineReservationLedger) reachBitmapLocked(id ziplineAnchorID) []uint64 {
	if int(id) < len(z.reachCache) {
		entry := z.reachCache[id]
		if entry.version == z.reachVersion && entry.bits != nil {
			return entry.bits
		}
	}
	bits := computeReachBitmap(z.adjacency, id, len(z.anchorNames))
	z.storeReachBitmapLocked(id, bits)
	return bits
}

func (z *ZiplineReservationLedger) storeReachBitmapLocked(id ziplineAnchorID, bits []uint64) {
	if int(id) >= len(z.reachCache) {
		extended := make([]ziplineReachCacheEntry, int(id)+1)
		copy(extended, z.reachCache)
		z.reachCache = extended
	}
	z.reachCache[id] = ziplineReachCacheEntry{bits: bits, version: z.reachVersion}
}

func (z *ZiplineReservationLedger) canReachLocked(from, to ziplineAnchorID) bool {
	if from == to {
		return true
	}
	return bitmapHasBit(z.reachBitmapLocked(from), to)
}

// Config returns the bounds the ledger was built with.
func (z *ZiplineReservationLedger) Config() ZiplineConfig {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.cfg
}

// Configure replaces the bounds without touching lines, riders or chairs.
// Every bound must be positive. A successful configuration advances the
// generation; existing records are preserved even when a new bound is smaller
// than the current population, and the new bounds govern later registrations
// and later loads only.
func (z *ZiplineReservationLedger) Configure(cfg ZiplineConfig) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if !validZiplineConfig(cfg) {
		z.rejectLocked()
		return ErrInvalidArgument
	}
	z.cfg = cfg
	z.bumpGenerationLocked()
	return nil
}

// Generation reports the current reachability index generation.
func (z *ZiplineReservationLedger) Generation() uint64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.generation
}

// Revision reports the current revision of the ledger.
func (z *ZiplineReservationLedger) Revision() uint64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.revision
}

// Stats returns the counters of the ledger.
func (z *ZiplineReservationLedger) Stats() ZiplineStats {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.stats
}

// Line reports one registered line, retired lines included.
func (z *ZiplineReservationLedger) Line(lineID string) (ZiplineLine, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	stored, ok := z.lines[lineID]
	if !ok {
		return ZiplineLine{}, false
	}
	return stored.line, true
}

// Lines reports every registered line in ascending identifier order, retired
// lines included.
func (z *ZiplineReservationLedger) Lines() []ZiplineLine {
	z.mu.Lock()
	defer z.mu.Unlock()
	ids := sortedStringKeys(z.lines)
	lines := make([]ZiplineLine, 0, len(ids))
	for _, id := range ids {
		lines = append(lines, z.lines[id].line)
	}
	return lines
}

// Reachable reports, in ascending anchor order, every anchor reachable from
// one departure anchor through active lines. The departure anchor itself is
// not listed. The result is a fresh copy: changing it must not change the
// reachability index kept by the ledger. Computing a set here does not change
// the rebuild queue.
func (z *ZiplineReservationLedger) Reachable(from string) []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	id, ok := z.anchorIDs[from]
	if !ok {
		return nil
	}
	bits := z.reachBitmapLocked(id)
	result := make([]string, 0, len(z.anchorOrder))
	for _, anchorID := range z.anchorOrder {
		if anchorID == id || !bitmapHasBit(bits, anchorID) {
			continue
		}
		result = append(result, z.anchorNames[anchorID])
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// ReachPending reports how many anchors still wait for a reachability rebuild.
func (z *ZiplineReservationLedger) ReachPending() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.dirty)
}

// Rider reports one tracked rider.
func (z *ZiplineReservationLedger) Rider(riderID string) (ZiplineRider, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	stored, ok := z.riders[riderID]
	if !ok {
		return ZiplineRider{}, false
	}
	return stored.rider, true
}

// Riders reports every tracked rider in ascending identifier order.
func (z *ZiplineReservationLedger) Riders() []ZiplineRider {
	z.mu.Lock()
	defer z.mu.Unlock()
	ids := sortedStringKeys(z.riders)
	riders := make([]ZiplineRider, 0, len(ids))
	for _, id := range ids {
		riders = append(riders, z.riders[id].rider)
	}
	return riders
}

// Chair reports one reserved chair, released chairs included until they leave
// the ledger.
func (z *ZiplineReservationLedger) Chair(chairID string) (ZiplineChair, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	stored, ok := z.chairs[chairID]
	if !ok {
		return ZiplineChair{}, false
	}
	return stored.chair, true
}

// Chairs reports every chair in ascending identifier order, released chairs
// included.
func (z *ZiplineReservationLedger) Chairs() []ZiplineChair {
	z.mu.Lock()
	defer z.mu.Unlock()
	ids := sortedStringKeys(z.chairs)
	chairs := make([]ZiplineChair, 0, len(ids))
	for _, id := range ids {
		chairs = append(chairs, z.chairs[id].chair)
	}
	return chairs
}

// LineRiders reports, in ascending rider order, every rider holding a chair on
// one line.
func (z *ZiplineReservationLedger) LineRiders(lineID string) []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	riders := make([]string, 0)
	for _, stored := range z.chairs {
		if stored.chair.Active && stored.chair.LineID == lineID {
			riders = append(riders, stored.chair.RiderID)
		}
	}
	sort.Strings(riders)
	return riders
}

// AddLine registers one zipline between two distinct anchors.
func (z *ZiplineReservationLedger) AddLine(line ZiplineLine) (ZiplineLine, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	if line.ID == "" || line.From == "" || line.To == "" ||
		line.From == line.To || line.Capacity <= 0 {
		z.rejectLocked()
		return ZiplineLine{}, ErrInvalidArgument
	}
	if _, exists := z.lines[line.ID]; exists {
		z.rejectLocked()
		return ZiplineLine{}, ErrLineExists
	}
	if len(z.lines) >= z.cfg.MaxLines {
		z.rejectLocked()
		return ZiplineLine{}, ErrLineLimit
	}
	if err := z.checkAnchorCapacityLocked(line.From, line.To); err != nil {
		z.rejectLocked()
		return ZiplineLine{}, err
	}

	z.bumpRevisionLocked()
	z.bumpGenerationLocked()

	fromID := z.addAnchorLocked(line.From)
	toID := z.addAnchorLocked(line.To)
	registered := line
	registered.Generation = 1
	registered.Active = true
	registered.Riders = 0
	z.lines[registered.ID] = &ziplineLineState{line: registered, from: fromID, to: toID}
	addAdjacencyEdge(z.adjacency, fromID, toID)
	z.markDirtyLocked(registered.From, registered.To)
	z.invalidateReachLocked()

	z.stats.Lines++
	z.stats.Active++
	z.stats.Anchors = len(z.anchorNames)
	return registered, nil
}

// Rewire replaces both anchors of one active line. The line must not carry
// riders. The line generation is pushed so older chair reservations stop
// matching.
func (z *ZiplineReservationLedger) Rewire(lineID, from, to string) (ZiplineLine, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	if from == "" || to == "" || from == to {
		z.rejectLocked()
		return ZiplineLine{}, ErrInvalidArgument
	}
	stored, ok := z.lines[lineID]
	if !ok {
		z.rejectLocked()
		return ZiplineLine{}, ErrLineUnknown
	}
	if !stored.line.Active {
		z.rejectLocked()
		return ZiplineLine{}, ErrLineRetired
	}
	if stored.line.Riders != 0 {
		z.rejectLocked()
		return ZiplineLine{}, ErrLineBusy
	}
	if err := z.checkAnchorCapacityLocked(from, to); err != nil {
		z.rejectLocked()
		return ZiplineLine{}, err
	}

	oldFromID := stored.from
	oldToID := stored.to
	oldFromName := stored.line.From
	oldToName := stored.line.To

	z.bumpRevisionLocked()
	z.bumpGenerationLocked()

	newFromID := z.addAnchorLocked(from)
	newToID := z.addAnchorLocked(to)
	removeAdjacencyEdge(z.adjacency, oldFromID, oldToID)
	addAdjacencyEdge(z.adjacency, newFromID, newToID)

	stored.from = newFromID
	stored.to = newToID
	stored.line.From = from
	stored.line.To = to
	stored.line.Generation++
	stored.line.Active = true
	stored.line.Riders = 0

	z.markDirtyLocked(oldFromName, oldToName, from, to)
	z.invalidateReachLocked()
	z.stats.Anchors = len(z.anchorNames)
	return stored.line, nil
}

// Remove retires one active line and releases every chair reserved on it.
// The retired record remains visible and both endpoint anchors are marked.
func (z *ZiplineReservationLedger) Remove(lineID string) (ZiplineLine, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	stored, ok := z.lines[lineID]
	if !ok {
		z.rejectLocked()
		return ZiplineLine{}, ErrLineUnknown
	}
	if !stored.line.Active {
		z.rejectLocked()
		return ZiplineLine{}, ErrLineRetired
	}

	z.bumpRevisionLocked()
	z.bumpGenerationLocked()

	for chairID, chairState := range z.chairs {
		chair := chairState.chair
		if !chair.Active || chair.LineID != lineID {
			continue
		}
		chair.Active = false
		chair.Revision = z.revision
		chairState.chair = chair
		z.stats.Chairs--
		z.stats.Cancels++
		if riderState := z.riders[chair.RiderID]; riderState != nil &&
			riderState.rider.Chair == chairID {
			riderState.rider.Chair = ""
			riderState.rider.Revision = z.revision
		}
	}

	removeAdjacencyEdge(z.adjacency, stored.from, stored.to)
	stored.line.Active = false
	stored.line.Riders = 0
	z.markDirtyLocked(stored.line.From, stored.line.To)
	z.invalidateReachLocked()

	z.stats.Active--
	return stored.line, nil
}

// Place tracks one rider at an anchor or moves a rider that holds no chair.
func (z *ZiplineReservationLedger) Place(riderID, anchor string) (ZiplineRider, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	if riderID == "" || anchor == "" {
		z.rejectLocked()
		return ZiplineRider{}, ErrInvalidArgument
	}

	if stored, exists := z.riders[riderID]; exists {
		if stored.rider.Chair != "" {
			z.rejectLocked()
			return ZiplineRider{}, ErrRiderBusy
		}
		if _, known := z.anchorIDs[anchor]; !known {
			if err := z.checkAnchorCapacityLocked(anchor); err != nil {
				z.rejectLocked()
				return ZiplineRider{}, err
			}
		}
		z.bumpRevisionLocked()
		stored.anchor = z.addAnchorLocked(anchor)
		stored.rider.Anchor = anchor
		stored.rider.Revision = z.revision
		z.invalidateReachLocked()
		z.stats.Anchors = len(z.anchorNames)
		return stored.rider, nil
	}

	if len(z.riders) >= z.cfg.MaxRiders {
		z.rejectLocked()
		return ZiplineRider{}, ErrRiderLimit
	}
	if err := z.checkAnchorCapacityLocked(anchor); err != nil {
		z.rejectLocked()
		return ZiplineRider{}, err
	}

	z.bumpRevisionLocked()
	anchorID := z.addAnchorLocked(anchor)
	rider := ZiplineRider{
		ID:       riderID,
		Anchor:   anchor,
		Revision: z.revision,
	}
	z.riders[riderID] = &ziplineRiderState{rider: rider, anchor: anchorID}
	z.invalidateReachLocked()
	z.stats.Riders++
	z.stats.Anchors = len(z.anchorNames)
	return rider, nil
}

// Reserve matches one rider to one active line and locks one chair.
func (z *ZiplineReservationLedger) Reserve(riderID, lineID string) (ZiplineChair, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	if riderID == "" || lineID == "" {
		z.rejectLocked()
		return ZiplineChair{}, ErrInvalidArgument
	}
	lineState, ok := z.lines[lineID]
	if !ok {
		z.rejectLocked()
		return ZiplineChair{}, ErrLineUnknown
	}
	line := lineState.line
	if !line.Active {
		z.rejectLocked()
		return ZiplineChair{}, ErrLineRetired
	}

	riderState, riderExists := z.riders[riderID]
	if riderExists {
		if riderState.rider.Chair != "" {
			z.rejectLocked()
			return ZiplineChair{}, ErrRiderBusy
		}
		if !z.canReachLocked(riderState.anchor, lineState.from) {
			z.rejectLocked()
			return ZiplineChair{}, ErrUnreachable
		}
	} else if len(z.riders) >= z.cfg.MaxRiders {
		z.rejectLocked()
		return ZiplineChair{}, ErrRiderLimit
	}

	if line.Riders >= line.Capacity {
		z.rejectLocked()
		return ZiplineChair{}, ErrLineFull
	}
	if z.stats.Chairs >= z.cfg.MaxChairs {
		z.rejectLocked()
		return ZiplineChair{}, ErrChairLimit
	}

	z.bumpRevisionLocked()
	z.sequence++
	chairID := fmt.Sprintf("chair-%020d", z.sequence)
	chair := ZiplineChair{
		ChairID:    chairID,
		RiderID:    riderID,
		LineID:     lineID,
		Generation: line.Generation,
		Active:     true,
		Revision:   z.revision,
	}
	z.chairs[chairID] = &ziplineChairState{chair: chair, seq: z.sequence}
	lineState.line.Riders++

	if riderExists {
		riderState.rider.Chair = chairID
		riderState.rider.Anchor = line.From
		riderState.anchor = lineState.from
		riderState.rider.Revision = z.revision
	} else {
		rider := ZiplineRider{
			ID:       riderID,
			Anchor:   line.From,
			Chair:    chairID,
			Revision: z.revision,
		}
		z.riders[riderID] = &ziplineRiderState{rider: rider, anchor: lineState.from}
		z.stats.Riders++
	}
	z.stats.Chairs++
	return chair, nil
}

// Board completes one reserved ride and moves the rider to the destination.
func (z *ZiplineReservationLedger) Board(chairID string) (ZiplineRide, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	chairState, ok := z.chairs[chairID]
	if !ok {
		z.rejectLocked()
		return ZiplineRide{}, ErrChairUnknown
	}
	chair := chairState.chair
	if !chair.Active {
		z.rejectLocked()
		return ZiplineRide{}, ErrChairState
	}
	lineState, ok := z.lines[chair.LineID]
	if !ok || !lineState.line.Active {
		z.rejectLocked()
		return ZiplineRide{}, ErrLineRetired
	}
	if chair.Generation != lineState.line.Generation {
		z.rejectLocked()
		return ZiplineRide{}, ErrChairStale
	}
	riderState, ok := z.riders[chair.RiderID]
	if !ok {
		z.rejectLocked()
		return ZiplineRide{}, ErrRiderUnknown
	}
	if riderState.rider.Chair != chairID || riderState.rider.Anchor != lineState.line.From {
		z.rejectLocked()
		return ZiplineRide{}, ErrChairState
	}

	z.bumpRevisionLocked()
	chair.Active = false
	chair.Revision = z.revision
	chairState.chair = chair
	if lineState.line.Riders > 0 {
		lineState.line.Riders--
	}
	riderState.rider.Anchor = lineState.line.To
	riderState.anchor = lineState.to
	riderState.rider.Chair = ""
	riderState.rider.Rides++
	riderState.rider.Revision = z.revision

	z.stats.Chairs--
	z.stats.Rides++
	return ZiplineRide{
		ChairID:    chair.ChairID,
		RiderID:    chair.RiderID,
		LineID:     chair.LineID,
		From:       lineState.line.From,
		To:         lineState.line.To,
		Generation: chair.Generation,
		Revision:   z.revision,
	}, nil
}

// Cancel releases one active chair without completing the ride.
func (z *ZiplineReservationLedger) Cancel(chairID string) (ZiplineChair, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	chairState, ok := z.chairs[chairID]
	if !ok {
		z.rejectLocked()
		return ZiplineChair{}, ErrChairUnknown
	}
	chair := chairState.chair
	if !chair.Active {
		z.rejectLocked()
		return ZiplineChair{}, ErrChairState
	}

	z.bumpRevisionLocked()
	chair.Active = false
	chair.Revision = z.revision
	chairState.chair = chair

	if lineState := z.lines[chair.LineID]; lineState != nil && lineState.line.Riders > 0 {
		lineState.line.Riders--
	}
	if riderState := z.riders[chair.RiderID]; riderState != nil && riderState.rider.Chair == chairID {
		riderState.rider.Chair = ""
		riderState.rider.Revision = z.revision
	}
	z.stats.Chairs--
	z.stats.Cancels++
	return chair, nil
}

// RebuildReachability processes at most RebuildBudget dirty anchors, oldest
// first, and recomputes each reachability bitmap from the active line facts.
func (z *ZiplineReservationLedger) RebuildReachability() (ZiplineRebuildReport, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	if z.cfg.RebuildBudget <= 0 {
		z.rejectLocked()
		return ZiplineRebuildReport{}, ErrInvalidArgument
	}
	budget := z.cfg.RebuildBudget
	report := ZiplineRebuildReport{BudgetLeft: budget}
	take := budget
	if take > len(z.dirty) {
		take = len(z.dirty)
	}

	for index := 0; index < take; index++ {
		name := z.dirty[0]
		z.dirty = z.dirty[1:]
		delete(z.dirtySet, name)
		id, ok := z.anchorIDs[name]
		if !ok {
			return ZiplineRebuildReport{}, errZiplineInconsistent
		}
		bits := computeReachBitmap(z.adjacency, id, len(z.anchorNames))
		z.storeReachBitmapLocked(id, bits)
		z.stats.Rebuilds++
		report.Examined++
		report.Rebuilt++
	}

	report.Remaining = len(z.dirty)
	report.BudgetLeft = budget - report.Examined
	if report.Examined > 0 {
		z.bumpGenerationLocked()
	}
	report.Generation = z.generation
	return report, nil
}

func adjacencyMapsEqual(left, right map[ziplineAnchorID]map[ziplineAnchorID]int) bool {
	if len(left) != len(right) {
		return false
	}
	for from, leftNeighbors := range left {
		rightNeighbors, ok := right[from]
		if !ok || len(leftNeighbors) != len(rightNeighbors) {
			return false
		}
		for to, count := range leftNeighbors {
			if rightNeighbors[to] != count {
				return false
			}
		}
	}
	return true
}

// Validate checks lines, chairs, riders, the reachability index and counters
// against the single line table.
func (z *ZiplineReservationLedger) Validate() error {
	z.mu.Lock()
	defer z.mu.Unlock()

	if z.generation < 1 || z.stats.Generation != z.generation || z.stats.Revision != z.revision {
		return fmt.Errorf("%w: generation/revision counters disagree", errZiplineInconsistent)
	}
	if len(z.anchorNames) != len(z.anchorIDs) || len(z.anchorOrder) != len(z.anchorNames) {
		return fmt.Errorf("%w: anchor index size", errZiplineInconsistent)
	}
	for id, name := range z.anchorNames {
		if z.anchorIDs[name] != ziplineAnchorID(id) {
			return fmt.Errorf("%w: anchor map for %q", errZiplineInconsistent, name)
		}
	}
	for position, id := range z.anchorOrder {
		if int(id) >= len(z.anchorNames) {
			return fmt.Errorf("%w: sorted anchor id", errZiplineInconsistent)
		}
		if position > 0 && z.anchorNames[z.anchorOrder[position-1]] >= z.anchorNames[id] {
			return fmt.Errorf("%w: anchor order", errZiplineInconsistent)
		}
	}

	expectedAdjacency := make(map[ziplineAnchorID]map[ziplineAnchorID]int)
	activeLines := 0
	for lineID, stored := range z.lines {
		line := stored.line
		if line.ID != lineID || line.From == "" || line.To == "" || line.From == line.To || line.Capacity <= 0 || line.Generation == 0 {
			return fmt.Errorf("%w: invalid line %q", errZiplineInconsistent, lineID)
		}
		fromID, fromOK := z.anchorIDs[line.From]
		toID, toOK := z.anchorIDs[line.To]
		if !fromOK || !toOK || stored.from != fromID || stored.to != toID {
			return fmt.Errorf("%w: line anchors %q", errZiplineInconsistent, lineID)
		}
		if line.Riders < 0 {
			return fmt.Errorf("%w: negative line riders %q", errZiplineInconsistent, lineID)
		}
		if line.Active {
			activeLines++
			addAdjacencyEdge(expectedAdjacency, fromID, toID)
		}
	}
	if !adjacencyMapsEqual(z.adjacency, expectedAdjacency) {
		return fmt.Errorf("%w: adjacency differs from active line table", errZiplineInconsistent)
	}

	activeChairs := 0
	lineChairCounts := make(map[string]int)
	for chairID, stored := range z.chairs {
		chair := stored.chair
		if chair.ChairID != chairID {
			return fmt.Errorf("%w: chair key %q", errZiplineInconsistent, chairID)
		}
		lineState, lineOK := z.lines[chair.LineID]
		riderState, riderOK := z.riders[chair.RiderID]
		if !lineOK || !riderOK {
			return fmt.Errorf("%w: chair references missing record %q", errZiplineInconsistent, chairID)
		}
		if !chair.Active {
			continue
		}
		activeChairs++
		lineChairCounts[chair.LineID]++
		if !lineState.line.Active || chair.Generation != lineState.line.Generation {
			return fmt.Errorf("%w: active chair generation/line state %q", errZiplineInconsistent, chairID)
		}
		if riderState.rider.Chair != chairID || riderState.rider.ID != chair.RiderID {
			return fmt.Errorf("%w: active chair/rider link %q", errZiplineInconsistent, chairID)
		}
		if riderState.rider.Anchor != lineState.line.From || riderState.anchor != lineState.from {
			return fmt.Errorf("%w: rider departure mismatch %q", errZiplineInconsistent, chairID)
		}
	}
	for lineID, stored := range z.lines {
		if stored.line.Riders != lineChairCounts[lineID] {
			return fmt.Errorf("%w: line rider count %q", errZiplineInconsistent, lineID)
		}
	}

	for riderID, stored := range z.riders {
		rider := stored.rider
		if rider.ID != riderID {
			return fmt.Errorf("%w: rider key %q", errZiplineInconsistent, riderID)
		}
		anchorID, ok := z.anchorIDs[rider.Anchor]
		if !ok || stored.anchor != anchorID {
			return fmt.Errorf("%w: rider anchor %q", errZiplineInconsistent, riderID)
		}
		if rider.Chair == "" {
			continue
		}
		chairState, ok := z.chairs[rider.Chair]
		if !ok || !chairState.chair.Active || chairState.chair.RiderID != riderID {
			return fmt.Errorf("%w: rider chair link %q", errZiplineInconsistent, riderID)
		}
	}

	if z.stats.Lines != len(z.lines) || z.stats.Active != activeLines ||
		z.stats.Riders != len(z.riders) || z.stats.Chairs != activeChairs ||
		z.stats.Anchors != len(z.anchorNames) {
		return fmt.Errorf("%w: aggregate counters disagree", errZiplineInconsistent)
	}
	if len(z.dirty) != len(z.dirtySet) {
		return fmt.Errorf("%w: dirty queue size", errZiplineInconsistent)
	}
	for _, name := range z.dirty {
		if _, pending := z.dirtySet[name]; !pending {
			return fmt.Errorf("%w: dirty queue/set %q", errZiplineInconsistent, name)
		}
		if _, known := z.anchorIDs[name]; !known {
			return fmt.Errorf("%w: dirty anchor %q", errZiplineInconsistent, name)
		}
	}
	for name := range z.dirtySet {
		found := false
		for _, queued := range z.dirty {
			if queued == name {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: dirty set/queue %q", errZiplineInconsistent, name)
		}
	}

	for id, entry := range z.reachCache {
		if entry.bits == nil || entry.version != z.reachVersion {
			continue
		}
		expected := computeReachBitmap(expectedAdjacency, ziplineAnchorID(id), len(z.anchorNames))
		if !bitmapsEqual(entry.bits, expected) {
			return fmt.Errorf("%w: reach index for anchor %d differs from lines", errZiplineInconsistent, id)
		}
	}
	return nil
}

// Snapshot exports the ledger as opaque JSON bytes.
func (z *ZiplineReservationLedger) Snapshot() ([]byte, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	document := ziplineSnapshotDocument{
		Magic:      ziplineSnapshotMagic,
		Version:    ziplineSnapshotVersion,
		Config:     z.cfg,
		Generation: z.generation,
		Revision:   z.revision,
		Sequence:   z.sequence,
		Stats:      z.stats,
		Anchors:    append([]string(nil), z.anchorNames...),
		Dirty:      append([]string(nil), z.dirty...),
	}

	lineIDs := sortedStringKeys(z.lines)
	document.Lines = make([]ZiplineLine, 0, len(lineIDs))
	for _, id := range lineIDs {
		document.Lines = append(document.Lines, z.lines[id].line)
	}
	riderIDs := sortedStringKeys(z.riders)
	document.Riders = make([]ZiplineRider, 0, len(riderIDs))
	for _, id := range riderIDs {
		document.Riders = append(document.Riders, z.riders[id].rider)
	}
	chairIDs := sortedStringKeys(z.chairs)
	document.Chairs = make([]ziplineChairSnapshot, 0, len(chairIDs))
	for _, id := range chairIDs {
		stored := z.chairs[id]
		document.Chairs = append(document.Chairs, ziplineChairSnapshot{Chair: stored.chair, Seq: stored.seq})
	}

	data, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode zipline snapshot: %w", err)
	}
	return data, nil
}

func prepareZiplineSnapshot(document *ziplineSnapshotDocument) (*ziplinePreparedSnapshot, error) {
	if document.Magic != ziplineSnapshotMagic || document.Version != ziplineSnapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validZiplineConfig(document.Config) || document.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	prepared := &ziplinePreparedSnapshot{
		anchorIDs: make(map[string]ziplineAnchorID, len(document.Anchors)),
		lines:     make(map[string]*ziplineLineState, len(document.Lines)),
		riders:    make(map[string]*ziplineRiderState, len(document.Riders)),
		chairs:    make(map[string]*ziplineChairState, len(document.Chairs)),
		adjacency: make(map[ziplineAnchorID]map[ziplineAnchorID]int),
		dirtySet:  make(map[string]struct{}, len(document.Dirty)),
	}
	prepared.anchorNames = append([]string(nil), document.Anchors...)
	for id, name := range prepared.anchorNames {
		if name == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := prepared.anchorIDs[name]; exists {
			return nil, ErrBadSnapshot
		}
		prepared.anchorIDs[name] = ziplineAnchorID(id)
	}
	prepared.anchorOrder = make([]ziplineAnchorID, len(prepared.anchorNames))
	for id := range prepared.anchorOrder {
		prepared.anchorOrder[id] = ziplineAnchorID(id)
	}
	sort.Slice(prepared.anchorOrder, func(i, j int) bool {
		return prepared.anchorNames[prepared.anchorOrder[i]] < prepared.anchorNames[prepared.anchorOrder[j]]
	})

	activeLines := 0
	for _, line := range document.Lines {
		if line.ID == "" || line.From == "" || line.To == "" || line.From == line.To ||
			line.Capacity <= 0 || line.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := prepared.lines[line.ID]; exists {
			return nil, ErrBadSnapshot
		}
		fromID, fromOK := prepared.anchorIDs[line.From]
		toID, toOK := prepared.anchorIDs[line.To]
		if !fromOK || !toOK {
			return nil, ErrBadSnapshot
		}
		prepared.lines[line.ID] = &ziplineLineState{line: line, from: fromID, to: toID}
		if line.Active {
			activeLines++
			addAdjacencyEdge(prepared.adjacency, fromID, toID)
		}
	}

	for _, rider := range document.Riders {
		if rider.ID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := prepared.riders[rider.ID]; exists {
			return nil, ErrBadSnapshot
		}
		anchorID, ok := prepared.anchorIDs[rider.Anchor]
		if !ok {
			return nil, ErrBadSnapshot
		}
		prepared.riders[rider.ID] = &ziplineRiderState{rider: rider, anchor: anchorID}
	}

	activeChairs := 0
	lineChairCounts := make(map[string]int)
	maxSequence := document.Sequence
	for _, snapshotChair := range document.Chairs {
		chair := snapshotChair.Chair
		if chair.ChairID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := prepared.chairs[chair.ChairID]; exists {
			return nil, ErrBadSnapshot
		}
		lineState, lineOK := prepared.lines[chair.LineID]
		riderState, riderOK := prepared.riders[chair.RiderID]
		if !lineOK || !riderOK || chair.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if snapshotChair.Seq > maxSequence {
			maxSequence = snapshotChair.Seq
		}
		if chair.Active {
			activeChairs++
			lineChairCounts[chair.LineID]++
			if !lineState.line.Active || chair.Generation != lineState.line.Generation {
				return nil, ErrBadSnapshot
			}
			if riderState.rider.Chair != chair.ChairID || riderState.rider.ID != chair.RiderID {
				return nil, ErrBadSnapshot
			}
			if riderState.rider.Anchor != lineState.line.From {
				return nil, ErrBadSnapshot
			}
		}
		prepared.chairs[chair.ChairID] = &ziplineChairState{chair: chair, seq: snapshotChair.Seq}
	}

	for riderID, riderState := range prepared.riders {
		if riderState.rider.Chair == "" {
			continue
		}
		chairState, ok := prepared.chairs[riderState.rider.Chair]
		if !ok || !chairState.chair.Active || chairState.chair.RiderID != riderID {
			return nil, ErrBadSnapshot
		}
	}
	for lineID, lineState := range prepared.lines {
		if lineState.line.Riders != lineChairCounts[lineID] {
			return nil, ErrBadSnapshot
		}
	}

	if document.Stats.Lines != len(prepared.lines) || document.Stats.Active != activeLines ||
		document.Stats.Riders != len(prepared.riders) || document.Stats.Chairs != activeChairs ||
		document.Stats.Anchors != len(prepared.anchorNames) {
		return nil, ErrBadSnapshot
	}

	for _, name := range document.Dirty {
		if name == "" {
			return nil, ErrBadSnapshot
		}
		if _, ok := prepared.anchorIDs[name]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := prepared.dirtySet[name]; duplicate {
			return nil, ErrBadSnapshot
		}
		prepared.dirtySet[name] = struct{}{}
	}
	if document.Generation == 0 || document.Revision < 0 || document.Sequence < maxSequence {
		return nil, ErrBadSnapshot
	}
	return prepared, nil
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// bounds carried by the snapshot are restored as they were, even when a bound
// is smaller than the population recorded in that same snapshot.
func (z *ZiplineReservationLedger) Restore(data []byte) error {
	z.mu.Lock()
	defer z.mu.Unlock()

	var document ziplineSnapshotDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return ErrBadSnapshot
	}
	prepared, err := prepareZiplineSnapshot(&document)
	if err != nil {
		return ErrBadSnapshot
	}

	z.cfg = document.Config
	z.generation = document.Generation
	z.revision = document.Revision
	z.sequence = document.Sequence
	z.anchorNames = prepared.anchorNames
	z.anchorIDs = prepared.anchorIDs
	z.anchorOrder = prepared.anchorOrder
	z.lines = prepared.lines
	z.riders = prepared.riders
	z.chairs = prepared.chairs
	z.adjacency = prepared.adjacency
	z.reachCache = make([]ziplineReachCacheEntry, len(z.anchorNames))
	z.reachVersion = 0
	z.dirty = append([]string(nil), document.Dirty...)
	z.dirtySet = prepared.dirtySet
	z.stats = document.Stats
	z.stats.Generation = z.generation
	z.stats.Revision = z.revision
	return nil
}
