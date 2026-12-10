package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the directional shield board.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrShieldUnknown      = errors.New("shield is not registered")
	ErrShieldExists       = errors.New("shield is already registered")
	ErrShieldLimit        = errors.New("shield capacity reached")
	ErrArcOutside         = errors.New("angle is outside every arc of the shield")
	ErrCapacity           = errors.New("absorb capacity is exhausted")
	ErrStaleGeneration    = errors.New("facing generation is out of date")
	ErrReservationUnknown = errors.New("hit reservation is not known")
	ErrReservationLimit   = errors.New("hit reservation capacity reached")
	ErrSameFacing         = errors.New("shield already faces that direction")
	ErrBadSnapshot        = errors.New("malformed snapshot")
	ErrInvariant          = errors.New("board invariant violated")
)

// Arc identifiers kept by the board.
const (
	ArcFront = "front"
	ArcBack  = "back"
)

const (
	frontArcIndex = iota
	backArcIndex
)

const (
	snapshotFormat  = "gsb-batch67-go-directional-shield-facing"
	snapshotVersion = 1
)

// ShieldConfig bounds one directional shield board. MaxAbsorb is the board
// wide ceiling that further narrows the registered capacity of every shield.
type ShieldConfig struct {
	MaxShields      int // shields the board may hold
	MaxAbsorb       int // board wide absorption ceiling per shield
	MaxReservations int // prepared hits that may stay open at once
	SealBudget      int // shields one reconciliation pass may inspect
}

// ShieldView reports one registered shield. Generation is the facing
// generation: it starts at 1 and advances when the shield turns.
type ShieldView struct {
	ShieldID   string
	Facing     int
	ArcWidth   int
	Capacity   int // effective capacity, the smaller of the registered value and the board ceiling
	Absorbed   int
	Generation uint64
	Revision   uint64
}

// ArcView reports one arc segment of one shield. Absorbed is the amount
// attributed to this segment; turning the shield rotates the segments and does
// not move already absorbed amounts between them.
type ArcView struct {
	ShieldID   string
	ArcID      string
	Center     int
	Width      int
	Absorbed   int
	Generation uint64
}

// HitView reports one accepted hit.
type HitView struct {
	ShieldID   string
	ArcID      string
	Angle      int
	Amount     int
	Absorbed   int // total absorbed after this hit
	Generation uint64
	Revision   uint64
}

// HitReservation identifies one prepared hit. It is an opaque handle: nothing
// is absorbed until the reservation is committed.
type HitReservation struct {
	ReservationID string
	ShieldID      string
	Angle         int
	Amount        int
	ArcID         string
	Generation    uint64
	Revision      uint64
}

// SealReport is the outcome of one bounded arc table reconciliation pass.
type SealReport struct {
	Examined   int // shields inspected in this pass
	Reconciled int // shields whose arc table was corrected in this pass
	Mismatched int // shields found out of balance in this pass
	Remaining  int // shields this cycle has not reached yet
	BudgetLeft int // shields the pass was allowed to inspect but did not
	Generation uint64
}

// ShieldStats counts the activity of one directional shield board.
type ShieldStats struct {
	Shields       int
	Arcs          int
	Absorbed      int
	Capacity      int
	Hits          int64
	AbsorbedTotal int64
	Turns         int64
	Seals         int64
	Reconciled    int64
	Rejected      int64
	Generation    uint64
	Revision      uint64
}

// compactHit is the durable hit fact. Arc is the stable segment identity; the
// current geometric centre is derived from the shield's current facing.
type compactHit struct {
	Arc        int    `json:"arc"`
	Angle      int    `json:"angle"`
	Amount     int    `json:"amount"`
	Absorbed   int    `json:"absorbed"`
	Generation uint64 `json:"generation"`
	Revision   uint64 `json:"revision"`
}

// shieldRecord is the single source of truth for one shield. Its two arc
// totals are transactional projections of hits; every accepted hit appends
// one ledger entry and updates exactly one arc total and the shield total.
type shieldRecord struct {
	id                 string
	view               ShieldView
	registeredCapacity int
	arcAbsorbed        [2]int
	hits               []compactHit
}

// reservationState is one prepared hit.
type reservationState struct {
	reservation HitReservation
	open        bool
}

type snapshotShield struct {
	View               ShieldView   `json:"view"`
	RegisteredCapacity int          `json:"registered_capacity"`
	ArcAbsorbed        [2]int       `json:"arc_absorbed"`
	Hits               []compactHit `json:"hits"`
}

type snapshotDocument struct {
	Format     string           `json:"format"`
	Version    int              `json:"version"`
	Config     ShieldConfig     `json:"config"`
	Generation uint64           `json:"generation"`
	Revision   uint64           `json:"revision"`
	Sequence   uint64           `json:"sequence"`
	SealCursor int              `json:"seal_cursor"`
	Stats      ShieldStats      `json:"stats"`
	Shields    []snapshotShield `json:"shields"`
}

// DirectionalShieldBoard arbitrates shields, facing generations, arc coverage,
// per-arc absorption, total capacity, two-phase hits, the hit ledger and the
// bounded reconciliation cursor.
type DirectionalShieldBoard struct {
	cfg ShieldConfig

	mu           sync.Mutex
	generation   uint64
	revision     uint64
	sequence     uint64
	shields      map[string]*shieldRecord
	reservations map[string]*reservationState
	sealAt       int
	order        []string
	stats        ShieldStats
}

// NewDirectionalShieldBoard builds a usable, empty board with the given
// bounds. The board starts at facing generation 1 and revision 0.
func NewDirectionalShieldBoard(cfg ShieldConfig) *DirectionalShieldBoard {
	return &DirectionalShieldBoard{
		cfg:          cfg,
		generation:   1,
		shields:      make(map[string]*shieldRecord),
		reservations: make(map[string]*reservationState),
		stats:        ShieldStats{Generation: 1},
	}
}

// Config returns the bounds the board was built with.
func (b *DirectionalShieldBoard) Config() ShieldConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation reports the current board facing generation. It starts at 1 and
// advances once for every accepted turn. Registration, hits, configuration
// and sealing leave it unchanged.
func (b *DirectionalShieldBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current revision of the board.
func (b *DirectionalShieldBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the board.
func (b *DirectionalShieldBoard) Stats() ShieldStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// Shield reports one registered shield.
func (b *DirectionalShieldBoard) Shield(shieldID string) (ShieldView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.shields[shieldID]
	if !ok {
		return ShieldView{}, false
	}
	return b.shieldViewLocked(record), true
}

// Shields reports every registered shield in ascending identifier order.
func (b *DirectionalShieldBoard) Shields() []ShieldView {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]ShieldView, 0, len(b.order))
	for _, id := range b.order {
		result = append(result, b.shieldViewLocked(b.shields[id]))
	}
	return result
}

// Arcs reports the two arc segments of one shield: the front arc first and the
// back arc second, both with their current centres.
func (b *DirectionalShieldBoard) Arcs(shieldID string) []ArcView {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.shields[shieldID]
	if !ok {
		return nil
	}
	return []ArcView{
		b.arcViewLocked(record, frontArcIndex),
		b.arcViewLocked(record, backArcIndex),
	}
}

// Absorbed reports the total absorbed amount of one shield.
func (b *DirectionalShieldBoard) Absorbed(shieldID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.shields[shieldID]
	if !ok {
		return 0
	}
	return record.view.Absorbed
}

// AbsorbedByArc reports the amount absorbed by one arc segment. Front and back
// amounts are never merged.
func (b *DirectionalShieldBoard) AbsorbedByArc(shieldID, arcID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.shields[shieldID]
	if !ok {
		return 0, false
	}
	arcIndex, ok := arcIndexForID(arcID)
	if !ok {
		return 0, false
	}
	return record.arcAbsorbed[arcIndex], true
}

// Remaining reports how much capacity one shield still has. A capacity that
// was narrowed below the already absorbed amount leaves no room.
func (b *DirectionalShieldBoard) Remaining(shieldID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.shields[shieldID]
	if !ok {
		return 0
	}
	return remainingCapacityLocked(record)
}

// ArcAt reports the arc segment that covers one angle under the current
// facing.
func (b *DirectionalShieldBoard) ArcAt(shieldID string, angle int) (ArcView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.shields[shieldID]
	if !ok {
		return ArcView{}, false
	}
	arcIndex, ok := b.arcIndexLocked(record, angle)
	if !ok {
		return ArcView{}, false
	}
	return b.arcViewLocked(record, arcIndex), true
}

// HitLog reports the accepted hits of one shield in sequence order. The
// returned slice is a copy: changing it must not change the board.
func (b *DirectionalShieldBoard) HitLog(shieldID string) []HitView {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.shields[shieldID]
	if !ok {
		return nil
	}
	result := make([]HitView, len(record.hits))
	for index, hit := range record.hits {
		result[index] = hit.view(record.id)
	}
	return result
}

// ReservePending reports how many prepared hits are still open.
func (b *DirectionalShieldBoard) ReservePending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.reservations)
}

// Configure replaces the bounds without touching shields, facing, absorbed
// amounts or hits. Every bound must be positive; an invalid bound is rejected
// with ErrInvalidArgument and leaves the board untouched. The new absorption
// ceiling applies at once and may be smaller than an amount a shield has
// already absorbed; a narrowed ceiling never truncates, merges or discards
// what was already absorbed, it only limits new hits. A successful
// configuration advances the revision and leaves the facing generation alone.
func (b *DirectionalShieldBoard) Configure(cfg ShieldConfig) error {
	if !validConfig(cfg) {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = cfg
	capacityTotal := 0
	for _, record := range b.shields {
		record.view.Capacity = minInt(record.registeredCapacity, cfg.MaxAbsorb)
		capacityTotal += record.view.Capacity
	}
	b.stats.Capacity = capacityTotal
	b.bumpRevisionLocked()
	return nil
}

// AddShield registers one shield with an arc width and a registered capacity.
// The identifier must not be empty and must be unused, the width must be
// between 1 and 180 degrees, the capacity must be positive and the board must
// stay within MaxShields. The shield faces 0 degrees, starts at generation 1,
// carries a front and a back arc of the given width and has absorbed nothing.
// The effective capacity is the smaller of the registered capacity and
// MaxAbsorb. An accepted registration advances the revision.
func (b *DirectionalShieldBoard) AddShield(shieldID string, arcWidth, capacity int) (ShieldView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if shieldID == "" || arcWidth < 1 || arcWidth > 180 || capacity <= 0 {
		b.stats.Rejected++
		return ShieldView{}, ErrInvalidArgument
	}
	if _, exists := b.shields[shieldID]; exists {
		b.stats.Rejected++
		return ShieldView{}, ErrShieldExists
	}
	if len(b.shields) >= b.cfg.MaxShields {
		b.stats.Rejected++
		return ShieldView{}, ErrShieldLimit
	}

	record := &shieldRecord{
		id:                 shieldID,
		registeredCapacity: capacity,
		view: ShieldView{
			ShieldID:   shieldID,
			Facing:     0,
			ArcWidth:   arcWidth,
			Capacity:   minInt(capacity, b.cfg.MaxAbsorb),
			Absorbed:   0,
			Generation: 1,
			Revision:   b.revision,
		},
	}
	position := sort.SearchStrings(b.order, shieldID)
	b.order = append(b.order, "")
	copy(b.order[position+1:], b.order[position:])
	b.order[position] = shieldID

	b.shields[shieldID] = record
	b.bumpRevisionLocked()
	record.view.Revision = b.revision
	b.stats.Shields = len(b.shields)
	b.stats.Arcs = 2 * len(b.shields)
	b.stats.Capacity += record.view.Capacity
	return record.view, nil
}

// RemoveShield removes one shield together with its arcs, absorbed amounts and
// hit ledger. Pending reservations bound to the shield are removed as well.
// The shield must exist. An accepted removal advances the revision.
func (b *DirectionalShieldBoard) RemoveShield(shieldID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.shields[shieldID]
	if !ok {
		b.stats.Rejected++
		return ErrShieldUnknown
	}
	removedAbsorbed := record.view.Absorbed
	removedCapacity := record.view.Capacity

	if position := sort.SearchStrings(b.order, shieldID); position < len(b.order) && b.order[position] == shieldID {
		b.order = append(b.order[:position], b.order[position+1:]...)
	}
	delete(b.shields, shieldID)
	for reservationID, state := range b.reservations {
		if state.reservation.ShieldID == shieldID {
			delete(b.reservations, reservationID)
		}
	}

	b.stats.Shields = len(b.shields)
	b.stats.Arcs = 2 * len(b.shields)
	b.stats.Absorbed -= removedAbsorbed
	b.stats.Capacity -= removedCapacity
	b.bumpRevisionLocked()
	return nil
}

// Turn rotates one shield to a new facing. The shield must exist, the facing
// must be between 0 and 359 degrees and must differ from the current facing.
// The shield generation and the board facing generation advance; the two arcs
// rotate with the facing, already absorbed amounts stay attributed to the arc
// segments they hit, and every prepared hit bound to the old generation becomes
// stale. An accepted turn advances the revision.
func (b *DirectionalShieldBoard) Turn(shieldID string, facing int) (ShieldView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.shields[shieldID]
	if !ok {
		b.stats.Rejected++
		return ShieldView{}, ErrShieldUnknown
	}
	if facing < 0 || facing > 359 {
		b.stats.Rejected++
		return ShieldView{}, ErrInvalidArgument
	}
	if facing == record.view.Facing {
		b.stats.Rejected++
		return ShieldView{}, ErrSameFacing
	}

	record.view.Facing = facing
	record.view.Generation++
	b.generation++
	b.stats.Turns++
	b.bumpRevisionLocked()
	record.view.Revision = b.revision
	b.stats.Generation = b.generation
	return record.view, nil
}

// Hit absorbs one attack at one angle. The shield must exist, the angle must be
// between 0 and 359 degrees, the amount must be positive, the angle must
// fall inside one of the two arcs and the shield must stay within its
// effective capacity. The amount is attributed to the arc that covers the
// angle at hit time and the total absorbed amount grows with it. An accepted
// hit advances the revision.
func (b *DirectionalShieldBoard) Hit(shieldID string, angle, amount int) (HitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.shields[shieldID]
	if !ok {
		b.stats.Rejected++
		return HitView{}, ErrShieldUnknown
	}
	if angle < 0 || angle > 359 || amount <= 0 {
		b.stats.Rejected++
		return HitView{}, ErrInvalidArgument
	}
	arcIndex, ok := b.arcIndexLocked(record, angle)
	if !ok {
		b.stats.Rejected++
		return HitView{}, ErrArcOutside
	}
	if amount > remainingCapacityLocked(record) {
		b.stats.Rejected++
		return HitView{}, ErrCapacity
	}
	return b.settleLocked(record, arcIndex, angle, amount), nil
}

// BeginHit prepares one hit without absorbing anything. The shield must exist,
// the angle must be between 0 and 359 degrees, the amount must be positive,
// the angle must fall inside an arc and the board must stay within
// MaxReservations. The returned handle records the arc and the facing
// generation; no capacity is consumed and the revision does not change.
func (b *DirectionalShieldBoard) BeginHit(shieldID string, angle, amount int) (HitReservation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.shields[shieldID]
	if !ok {
		b.stats.Rejected++
		return HitReservation{}, ErrShieldUnknown
	}
	if angle < 0 || angle > 359 || amount <= 0 {
		b.stats.Rejected++
		return HitReservation{}, ErrInvalidArgument
	}
	arcIndex, ok := b.arcIndexLocked(record, angle)
	if !ok {
		b.stats.Rejected++
		return HitReservation{}, ErrArcOutside
	}
	if len(b.reservations) >= b.cfg.MaxReservations {
		b.stats.Rejected++
		return HitReservation{}, ErrReservationLimit
	}

	b.sequence++
	reservationID := fmt.Sprintf("reservation-%016d", b.sequence)
	reservation := HitReservation{
		ReservationID: reservationID,
		ShieldID:      record.id,
		Angle:         angle,
		Amount:        amount,
		ArcID:         arcIDForIndex(arcIndex),
		Generation:    record.view.Generation,
		Revision:      b.revision,
	}
	b.reservations[reservationID] = &reservationState{reservation: reservation, open: true}
	return reservation, nil
}

// CommitHit turns one prepared hit into an absorbed hit atomically. The
// reservation must be known and open and the shield must exist. The facing
// generation is checked first: a shield that turned since the hit was prepared
// rejects the commit with ErrStaleGeneration and absorbs nothing, and the
// reservation stays open for an abort. Only then is the arc and the remaining
// capacity checked. An accepted commit absorbs the amount, advances the
// revision and consumes the reservation.
func (b *DirectionalShieldBoard) CommitHit(res HitReservation) (HitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	state, ok := b.reservations[res.ReservationID]
	if !ok || !state.open {
		b.stats.Rejected++
		return HitView{}, ErrReservationUnknown
	}
	saved := state.reservation

	record, ok := b.shields[saved.ShieldID]
	if !ok {
		b.stats.Rejected++
		return HitView{}, ErrShieldUnknown
	}

	// This check is intentionally before geometry and capacity. A turn changes
	// the shield generation under the same lock as commit, so the check and
	// settlement are atomic with respect to Turn.
	if saved.Generation != record.view.Generation {
		b.stats.Rejected++
		return HitView{}, ErrStaleGeneration
	}

	arcIndex, ok := b.arcIndexLocked(record, saved.Angle)
	if !ok || arcIDForIndex(arcIndex) != saved.ArcID {
		b.stats.Rejected++
		return HitView{}, ErrArcOutside
	}
	if saved.Amount <= 0 || saved.Angle < 0 || saved.Angle > 359 {
		b.stats.Rejected++
		return HitView{}, ErrInvalidArgument
	}
	if saved.Amount > remainingCapacityLocked(record) {
		b.stats.Rejected++
		return HitView{}, ErrCapacity
	}

	delete(b.reservations, saved.ReservationID)
	return b.settleLocked(record, arcIndex, saved.Angle, saved.Amount), nil
}

// AbortHit drops one prepared hit without absorbing anything. The reservation
// must be known and open. An accepted abort advances the revision.
func (b *DirectionalShieldBoard) AbortHit(res HitReservation) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	state, ok := b.reservations[res.ReservationID]
	if !ok || !state.open {
		b.stats.Rejected++
		return ErrReservationUnknown
	}
	delete(b.reservations, res.ReservationID)
	b.bumpRevisionLocked()
	return nil
}

// Seal reconciles the arc table of at most SealBudget shields with their hit
// ledgers, continuing where the previous pass stopped and wrapping at the end
// of the shield table. Every arc is recomputed from the hits that were
// attributed to it at hit time; a mismatch corrects the arc table and the
// shield total. It reports how many shields it examined, how many it corrected,
// how many were out of balance, how many shields the current cycle has not
// reached and how much of the budget was left. A pass that corrects anything
// advances the revision once and leaves the facing generation alone.
func (b *DirectionalShieldBoard) Seal() (SealReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ids := b.order
	shieldCount := len(ids)
	budget := b.cfg.SealBudget
	report := SealReport{Generation: b.generation, BudgetLeft: budget}
	b.stats.Seals++

	if shieldCount == 0 {
		b.sealAt = 0
		return report, nil
	}
	if budget <= 0 {
		report.BudgetLeft = 0
		return report, nil
	}

	start := b.sealAt
	if start < 0 || start >= shieldCount {
		start = 0
	}
	examined := minInt(budget, shieldCount-start)
	mismatched := 0
	corrected := 0

	for offset := 0; offset < examined; offset++ {
		id := ids[start+offset]
		record := b.shields[id]
		expectedArcs := arcTotalsLocked(record.hits)
		expectedTotal := expectedArcs[frontArcIndex] + expectedArcs[backArcIndex]

		if record.arcAbsorbed != expectedArcs || record.view.Absorbed != expectedTotal {
			record.arcAbsorbed = expectedArcs
			record.view.Absorbed = expectedTotal
			mismatched++
			corrected++
		}
	}

	b.sealAt = start + examined
	if b.sealAt >= shieldCount {
		b.sealAt = 0
	}

	report.Examined = examined
	report.Mismatched = mismatched
	report.Reconciled = corrected
	report.Remaining = shieldCount - start - examined
	report.BudgetLeft = budget - examined

	if corrected > 0 {
		b.stats.Reconciled += int64(corrected)
		b.bumpRevisionLocked()
	}
	return report, nil
}

// Validate checks that every arc centre follows the current facing, that the
// total absorbed amount equals the sum of both arcs and of the hit ledger,
// that the effective capacity equals the smaller of the registered capacity
// and the board ceiling, that no arc absorbed more than the shield total and
// that every counter agrees with the stored records.
func (b *DirectionalShieldBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.validateLocked()
}

// Snapshot exports the board as opaque bytes. The payload carries the bounds,
// the facing generation, the revision, every shield with its facing, width,
// registered capacity, generation, arcs and absorbed amounts, the hit ledger,
// the seal cursor and the counters. Open reservations are transient handles
// and are not part of the durable shield fact snapshot.
func (b *DirectionalShieldBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	document := snapshotDocument{
		Format:     snapshotFormat,
		Version:    snapshotVersion,
		Config:     b.cfg,
		Generation: b.generation,
		Revision:   b.revision,
		Sequence:   b.sequence,
		SealCursor: b.sealAt,
		Stats:      b.stats,
		Shields:    make([]snapshotShield, 0, len(b.shields)),
	}

	for _, id := range b.order {
		record := b.shields[id]
		hits := append([]compactHit(nil), record.hits...)
		document.Shields = append(document.Shields, snapshotShield{
			View:               b.shieldViewLocked(record),
			RegisteredCapacity: record.registeredCapacity,
			ArcAbsorbed:        record.arcAbsorbed,
			Hits:               hits,
		})
	}

	data, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("marshal shield snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the bounds, shields, facings, arcs, absorbed amounts,
// generations, hit ledger, revision and counters with one snapshot atomically.
// A saved absorbed amount larger than the receiver's or the snapshot's ceiling
// is installed exactly as saved and is never truncated by the restore. A
// malformed payload is rejected with ErrBadSnapshot and leaves the current
// board untouched.
func (b *DirectionalShieldBoard) Restore(data []byte) error {
	document, err := decodeSnapshot(data)
	if err != nil {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return err
	}

	newShields := make(map[string]*shieldRecord, len(document.Shields))
	for _, saved := range document.Shields {
		hits := append([]compactHit(nil), saved.Hits...)
		record := &shieldRecord{
			id:                 saved.View.ShieldID,
			view:               saved.View,
			registeredCapacity: saved.RegisteredCapacity,
			arcAbsorbed:        saved.ArcAbsorbed,
			hits:               hits,
		}
		newShields[record.id] = record
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.cfg = document.Config
	b.generation = document.Generation
	b.revision = document.Revision
	b.sequence = document.Sequence
	b.sealAt = document.SealCursor
	b.shields = newShields
	b.order = sortedShieldIDsLocked(newShields)
	b.reservations = make(map[string]*reservationState)
	b.stats = document.Stats
	b.recomputeGaugesLocked()
	return nil
}

func validConfig(cfg ShieldConfig) bool {
	return cfg.MaxShields > 0 &&
		cfg.MaxAbsorb > 0 &&
		cfg.MaxReservations > 0 &&
		cfg.SealBudget > 0
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func arcIndexForID(arcID string) (int, bool) {
	switch arcID {
	case ArcFront:
		return frontArcIndex, true
	case ArcBack:
		return backArcIndex, true
	default:
		return 0, false
	}
}

func arcIDForIndex(arcIndex int) string {
	if arcIndex == backArcIndex {
		return ArcBack
	}
	return ArcFront
}

func circularAngleDistance(left, right int) int {
	distance := left - right
	if distance < 0 {
		distance = -distance
	}
	if wrapped := 360 - distance; wrapped < distance {
		distance = wrapped
	}
	return distance
}

func angleInsideArc(center, width, angle int) bool {
	return 2*circularAngleDistance(angle, center) <= width
}

func (b *DirectionalShieldBoard) arcIndexLocked(record *shieldRecord, angle int) (int, bool) {
	if angle < 0 || angle > 359 {
		return 0, false
	}
	facing := record.view.Facing
	if angleInsideArc(facing, record.view.ArcWidth, angle) {
		return frontArcIndex, true
	}
	backCenter := (facing + 180) % 360
	if angleInsideArc(backCenter, record.view.ArcWidth, angle) {
		return backArcIndex, true
	}
	return 0, false
}

func (b *DirectionalShieldBoard) arcViewLocked(record *shieldRecord, arcIndex int) ArcView {
	center := record.view.Facing
	if arcIndex == backArcIndex {
		center = (center + 180) % 360
	}
	return ArcView{
		ShieldID:   record.id,
		ArcID:      arcIDForIndex(arcIndex),
		Center:     center,
		Width:      record.view.ArcWidth,
		Absorbed:   record.arcAbsorbed[arcIndex],
		Generation: record.view.Generation,
	}
}

func sortedShieldIDsLocked(shields map[string]*shieldRecord) []string {
	ids := make([]string, 0, len(shields))
	for id := range shields {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func remainingCapacityLocked(record *shieldRecord) int {
	remaining := record.view.Capacity - record.view.Absorbed
	if remaining < 0 {
		return 0
	}
	return remaining
}

func arcTotalsLocked(hits []compactHit) [2]int {
	var totals [2]int
	for _, hit := range hits {
		if hit.Arc == frontArcIndex || hit.Arc == backArcIndex {
			totals[hit.Arc] += hit.Amount
		}
	}
	return totals
}

func (hit compactHit) view(shieldID string) HitView {
	return HitView{
		ShieldID:   shieldID,
		ArcID:      arcIDForIndex(hit.Arc),
		Angle:      hit.Angle,
		Amount:     hit.Amount,
		Absorbed:   hit.Absorbed,
		Generation: hit.Generation,
		Revision:   hit.Revision,
	}
}

func (b *DirectionalShieldBoard) bumpRevisionLocked() {
	b.revision++
	b.stats.Revision = b.revision
}

func (b *DirectionalShieldBoard) shieldViewLocked(record *shieldRecord) ShieldView {
	view := record.view
	view.Revision = b.revision
	return view
}

func (b *DirectionalShieldBoard) recomputeGaugesLocked() {
	absorbedTotal := 0
	capacityTotal := 0
	for _, record := range b.shields {
		absorbedTotal += record.view.Absorbed
		capacityTotal += record.view.Capacity
	}
	b.stats.Shields = len(b.shields)
	b.stats.Arcs = 2 * len(b.shields)
	b.stats.Absorbed = absorbedTotal
	b.stats.Capacity = capacityTotal
	b.stats.Generation = b.generation
	b.stats.Revision = b.revision
}

func (b *DirectionalShieldBoard) settleLocked(record *shieldRecord, arcIndex, angle, amount int) HitView {
	record.arcAbsorbed[arcIndex] += amount
	record.view.Absorbed += amount

	b.bumpRevisionLocked()
	record.view.Revision = b.revision
	hit := compactHit{
		Arc:        arcIndex,
		Angle:      angle,
		Amount:     amount,
		Absorbed:   record.view.Absorbed,
		Generation: record.view.Generation,
		Revision:   b.revision,
	}
	record.hits = append(record.hits, hit)

	b.stats.Hits++
	b.stats.AbsorbedTotal += int64(amount)
	b.stats.Absorbed += amount
	return hit.view(record.id)
}

func (b *DirectionalShieldBoard) validateLocked() error {
	if b.stats.Generation != b.generation || b.stats.Revision != b.revision {
		return fmt.Errorf("%w: board generation/revision counters", ErrInvariant)
	}
	if b.stats.Shields != len(b.shields) || b.stats.Arcs != 2*len(b.shields) {
		return fmt.Errorf("%w: shield/arc gauges", ErrInvariant)
	}

	boardAbsorbed := 0
	boardCapacity := 0
	currentHits := 0
	for _, id := range b.order {
		record := b.shields[id]
		if record.id != id || record.view.ShieldID != id {
			return fmt.Errorf("%w: shield identifier %q", ErrInvariant, id)
		}
		if record.view.Facing < 0 || record.view.Facing > 359 {
			return fmt.Errorf("%w: facing for %q", ErrInvariant, id)
		}
		if record.view.ArcWidth < 1 || record.view.ArcWidth > 180 {
			return fmt.Errorf("%w: arc width for %q", ErrInvariant, id)
		}
		if record.registeredCapacity <= 0 || record.view.Generation == 0 {
			return fmt.Errorf("%w: registration facts for %q", ErrInvariant, id)
		}
		if wantCapacity := minInt(record.registeredCapacity, b.cfg.MaxAbsorb); record.view.Capacity != wantCapacity {
			return fmt.Errorf("%w: effective capacity for %q", ErrInvariant, id)
		}
		if record.arcAbsorbed[frontArcIndex] < 0 || record.arcAbsorbed[backArcIndex] < 0 {
			return fmt.Errorf("%w: negative arc absorption for %q", ErrInvariant, id)
		}

		var arcTotals [2]int
		ledgerTotal := 0
		runningTotal := 0
		for _, hit := range record.hits {
			if hit.Arc != frontArcIndex && hit.Arc != backArcIndex {
				return fmt.Errorf("%w: unknown arc in ledger for %q", ErrInvariant, id)
			}
			if hit.Angle < 0 || hit.Angle > 359 || hit.Amount <= 0 {
				return fmt.Errorf("%w: invalid ledger entry for %q", ErrInvariant, id)
			}
			if hit.Generation == 0 || hit.Revision == 0 || hit.Revision > b.revision {
				return fmt.Errorf("%w: ledger version for %q", ErrInvariant, id)
			}
			runningTotal += hit.Amount
			if hit.Absorbed != runningTotal {
				return fmt.Errorf("%w: cumulative total in ledger for %q", ErrInvariant, id)
			}
			arcTotals[hit.Arc] += hit.Amount
			ledgerTotal += hit.Amount
			currentHits++
		}

		if arcTotals != record.arcAbsorbed {
			return fmt.Errorf("%w: arc table differs from ledger for %q", ErrInvariant, id)
		}
		if ledgerTotal != record.view.Absorbed || record.arcAbsorbed[frontArcIndex]+record.arcAbsorbed[backArcIndex] != record.view.Absorbed {
			return fmt.Errorf("%w: shield total differs from arc/ledger for %q", ErrInvariant, id)
		}

		boardAbsorbed += record.view.Absorbed
		boardCapacity += record.view.Capacity
	}

	if b.stats.Absorbed != boardAbsorbed || b.stats.Capacity != boardCapacity {
		return fmt.Errorf("%w: board absorption/capacity gauges", ErrInvariant)
	}
	if b.stats.Hits < int64(currentHits) {
		return fmt.Errorf("%w: hit counter is below current ledger", ErrInvariant)
	}
	if b.sealAt < 0 || b.sealAt > len(b.shields) {
		return fmt.Errorf("%w: seal cursor", ErrInvariant)
	}

	for reservationID, state := range b.reservations {
		if state == nil || !state.open || state.reservation.ReservationID != reservationID {
			return fmt.Errorf("%w: reservation state %q", ErrInvariant, reservationID)
		}
		saved := state.reservation
		record, ok := b.shields[saved.ShieldID]
		if !ok {
			return fmt.Errorf("%w: reservation %q points at missing shield", ErrInvariant, reservationID)
		}
		if _, validArc := arcIndexForID(saved.ArcID); !validArc {
			return fmt.Errorf("%w: reservation %q arc", ErrInvariant, reservationID)
		}
		if saved.Angle < 0 || saved.Angle > 359 || saved.Amount <= 0 || saved.Generation == 0 {
			return fmt.Errorf("%w: reservation %q facts", ErrInvariant, reservationID)
		}
		if saved.Revision > b.revision {
			return fmt.Errorf("%w: reservation %q revision", ErrInvariant, reservationID)
		}
		_ = record
	}
	return nil
}

func decodeSnapshot(data []byte) (*snapshotDocument, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var document snapshotDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if document.Format != snapshotFormat || document.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validConfig(document.Config) {
		return nil, fmt.Errorf("%w: invalid bounds", ErrBadSnapshot)
	}
	if document.Generation == 0 || document.Stats.Generation != document.Generation || document.Stats.Revision != document.Revision {
		return nil, fmt.Errorf("%w: generation/revision", ErrBadSnapshot)
	}
	if document.SealCursor < 0 || document.SealCursor > len(document.Shields) {
		return nil, fmt.Errorf("%w: seal cursor", ErrBadSnapshot)
	}
	if len(document.Shields) > document.Config.MaxShields {
		return nil, fmt.Errorf("%w: too many shields", ErrBadSnapshot)
	}

	seen := make(map[string]struct{}, len(document.Shields))
	boardAbsorbed := 0
	boardCapacity := 0
	currentHits := 0
	for _, saved := range document.Shields {
		view := saved.View
		if view.ShieldID == "" {
			return nil, fmt.Errorf("%w: empty shield id", ErrBadSnapshot)
		}
		if _, duplicate := seen[view.ShieldID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate shield %q", ErrBadSnapshot, view.ShieldID)
		}
		seen[view.ShieldID] = struct{}{}

		if view.Facing < 0 || view.Facing > 359 || view.ArcWidth < 1 || view.ArcWidth > 180 {
			return nil, fmt.Errorf("%w: facing/arc width for %q", ErrBadSnapshot, view.ShieldID)
		}
		if view.Generation == 0 || view.Revision == 0 || view.Revision > document.Revision {
			return nil, fmt.Errorf("%w: shield versions for %q", ErrBadSnapshot, view.ShieldID)
		}
		if saved.RegisteredCapacity <= 0 {
			return nil, fmt.Errorf("%w: registered capacity for %q", ErrBadSnapshot, view.ShieldID)
		}
		if wantCapacity := minInt(saved.RegisteredCapacity, document.Config.MaxAbsorb); view.Capacity != wantCapacity {
			return nil, fmt.Errorf("%w: effective capacity for %q", ErrBadSnapshot, view.ShieldID)
		}
		if saved.ArcAbsorbed[frontArcIndex] < 0 || saved.ArcAbsorbed[backArcIndex] < 0 {
			return nil, fmt.Errorf("%w: negative arc amounts for %q", ErrBadSnapshot, view.ShieldID)
		}

		var arcTotals [2]int
		runningTotal := 0
		for _, hit := range saved.Hits {
			if hit.Arc != frontArcIndex && hit.Arc != backArcIndex {
				return nil, fmt.Errorf("%w: bad arc for hit on %q", ErrBadSnapshot, view.ShieldID)
			}
			if hit.Angle < 0 || hit.Angle > 359 || hit.Amount <= 0 || hit.Generation == 0 || hit.Revision == 0 || hit.Revision > document.Revision {
				return nil, fmt.Errorf("%w: bad hit fact on %q", ErrBadSnapshot, view.ShieldID)
			}
			runningTotal += hit.Amount
			if hit.Absorbed != runningTotal {
				return nil, fmt.Errorf("%w: cumulative hit total on %q", ErrBadSnapshot, view.ShieldID)
			}
			arcTotals[hit.Arc] += hit.Amount
			currentHits++
		}
		if arcTotals != saved.ArcAbsorbed || runningTotal != view.Absorbed {
			return nil, fmt.Errorf("%w: arc/ledger attribution for %q", ErrBadSnapshot, view.ShieldID)
		}

		boardAbsorbed += view.Absorbed
		boardCapacity += view.Capacity
	}

	if document.Stats.Shields != len(document.Shields) || document.Stats.Arcs != 2*len(document.Shields) {
		return nil, fmt.Errorf("%w: shield/arc counters", ErrBadSnapshot)
	}
	if document.Stats.Absorbed != boardAbsorbed || document.Stats.Capacity != boardCapacity {
		return nil, fmt.Errorf("%w: absorption/capacity counters", ErrBadSnapshot)
	}
	if document.Stats.Hits < int64(currentHits) || document.Stats.AbsorbedTotal < int64(boardAbsorbed) {
		return nil, fmt.Errorf("%w: activity counters", ErrBadSnapshot)
	}
	if document.Stats.Rejected < 0 || document.Stats.Turns < 0 || document.Stats.Seals < 0 || document.Stats.Reconciled < 0 {
		return nil, fmt.Errorf("%w: negative activity counters", ErrBadSnapshot)
	}
	return &document, nil
}
