package task

import (
	"bytes"
	"container/list"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the physics grab board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBodyExists      = errors.New("body already spawned")
	ErrBodyMissing     = errors.New("body not spawned")
	ErrBodyLimit       = errors.New("body capacity reached")
	ErrBodyHeld        = errors.New("body is already held")
	ErrHolderLimit     = errors.New("holder capacity reached")
	ErrHoldLimit       = errors.New("hold limit reached")
	ErrHoldMissing     = errors.New("hold not found")
	ErrGrabMissing     = errors.New("grab draft not found")
	ErrGrabCommitted   = errors.New("grab draft already committed")
	ErrGrabAborted     = errors.New("grab draft already discarded")
	ErrGrabStale       = errors.New("grab draft belongs to an older body generation")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	// maxThrowPower bounds the accepted throw power; power 101 is rejected.
	maxThrowPower = 100

	snapshotMagic   = "PGHB"
	snapshotVersion = 1
)

// draftStatus tracks the lifecycle of one prepared grab.
type draftStatus int

const (
	draftActive draftStatus = iota
	draftCommitted
	draftAborted
	draftVoid
)

// GrabConfig bounds one physics grab board.
type GrabConfig struct {
	MaxBodies   int // bodies the board may hold
	MaxHolders  int // holders that may hold something at once
	MaxHolds    int // bodies one holder may hold at once
	EvictBudget int // holds one sweep may evict
}

// BodyView is the visible state of one physics body.
type BodyView struct {
	ID       string
	Mass     int
	Held     bool
	Epoch    uint64
	Revision uint64
}

// HoldView is the visible state of one hold.
type HoldView struct {
	HolderID string
	BodyID   string
	Mass     int
	Sequence uint64
	Revision uint64
}

// GrabDraft is one prepared grab waiting for a commit.
type GrabDraft struct {
	Sequence  uint64
	HolderID  string
	BodyID    string
	BodyEpoch uint64
}

// ThrowReport is the outcome of one throw.
type ThrowReport struct {
	HolderID   string
	BodyID     string
	Power      int
	DX         int
	DY         int
	Remaining  int
	Generation uint64
	Revision   uint64
}

// ConstraintView is the visible state of one hold constraint.
type ConstraintView struct {
	BodyID     string
	HolderID   string
	Length     int
	Generation uint64
}

// GrabSweepReport is the outcome of one bounded eviction pass.
type GrabSweepReport struct {
	Examined   int
	Evicted    int
	Pending    int
	BudgetLeft int
	Generation uint64
	Revision   uint64
}

// GrabStats counts the activity of one physics grab board.
type GrabStats struct {
	Bodies     int
	Held       int
	Holders    int
	Holds      int
	Pending    int
	Grabs      int64
	Begins     int64
	Commits    int64
	Aborts     int64
	Releases   int64
	Throws     int64
	Swept      int64
	Rejected   int64
	Generation uint64
	Revision   uint64
}

// body is the internal physics body fact. Its Epoch changes only when the
// identifier is spawned again after a despawn.
type body struct {
	id    string
	mass  int
	epoch uint64
	rev   uint64
}

// hold is the single grab fact. The per-body index and the constraint views
// are derived from holds; a hold is never duplicated across tables.
type hold struct {
	holder      string
	body        string
	mass        int
	epoch       uint64
	seq         uint64
	rev         uint64
	pendingElem *list.Element
}

// draft is the server-side record of a two-phase grab.
type draft struct {
	seq    uint64
	holder string
	body   string
	epoch  uint64
	status draftStatus
}

// snapshotWire is the opaque-on-the-wire, versioned serialization envelope.
type snapshotWire struct {
	Version       int
	Cfg           GrabConfig
	Generation    uint64
	Revision      uint64
	NextBodyEpoch uint64
	NextSeq       uint64
	Stats         GrabStats
	Bodies        []snapshotBody
	Holds         []snapshotHold
	Drafts        []snapshotDraft
	PendingBodies []string
}

type snapshotBody struct {
	ID    string
	Mass  int
	Epoch uint64
}

type snapshotHold struct {
	Holder string
	Body   string
	Mass   int
	Epoch  uint64
	Seq    uint64
}

type snapshotDraft struct {
	Seq    uint64
	Holder string
	Body   string
	Epoch  uint64
	Status int
}

var errStateInconsistent = errors.New("physics grab board tables disagree")

// PhysicsGrabBoard arbitrates physics bodies, per-holder holds, hold
// constraints and the eviction shared by the grab and recovery paths.
type PhysicsGrabBoard struct {
	cfg GrabConfig

	mu sync.Mutex

	generation uint64
	revision   uint64

	// bodies is the authoritative live body table keyed by identifier.
	bodies map[string]*body
	// holdsByBody is the per-target grab index: at most one hold per body.
	holdsByBody map[string]*hold
	// holderHolds keeps each holder's grants in grant (sequence) order.
	holderHolds map[string][]*hold
	// pending is the FIFO backlog of excess holds awaiting bounded eviction,
	// ordered oldest first by grant sequence.
	pending *list.List
	// drafts retains every draft record so repeated commit/abort calls are
	// classified correctly.
	drafts map[uint64]*draft

	nextBodyEpoch uint64
	nextSeq       uint64

	stats GrabStats
}

// NewPhysicsGrabBoard builds an empty board with the given bounds.
func NewPhysicsGrabBoard(cfg GrabConfig) *PhysicsGrabBoard {
	return &PhysicsGrabBoard{
		cfg:         cfg,
		generation:  1,
		bodies:      make(map[string]*body),
		holdsByBody: make(map[string]*hold),
		holderHolds: make(map[string][]*hold),
		pending:     list.New(),
		drafts:      make(map[uint64]*draft),
		stats:       GrabStats{Generation: 1},
	}
}

func configValid(cfg GrabConfig) bool {
	return cfg.MaxBodies > 0 && cfg.MaxHolders > 0 && cfg.MaxHolds > 0 && cfg.EvictBudget > 0
}

// Config returns the bounds the board was built with.
func (g *PhysicsGrabBoard) Config() GrabConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Configure replaces the bounds without touching bodies or holds. Every bound
// must be positive. A narrower hold limit evicts excess holds oldest first, at
// most EvictBudget holds per call, and leaves the rest pending.
func (g *PhysicsGrabBoard) Configure(cfg GrabConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !configValid(cfg) {
		g.stats.Rejected++
		return ErrInvalidArgument
	}

	g.cfg = cfg
	g.generation++

	candidates := g.excessCandidatesLocked()
	budget := cfg.EvictBudget
	evicted := budget
	if evicted > len(candidates) {
		evicted = len(candidates)
	}
	for i := 0; i < evicted; i++ {
		g.removeHoldLocked(candidates[i])
	}
	// Every candidate beyond this round's budget becomes the ordered pending
	// backlog; the counts and the queue therefore describe the same set.
	g.setPendingLocked(candidates[evicted:])

	g.revision++
	return nil
}

// Generation reports the current board generation.
func (g *PhysicsGrabBoard) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Revision reports the current global revision.
func (g *PhysicsGrabBoard) Revision() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.revision
}

// Stats returns the counters of the board.
func (g *PhysicsGrabBoard) Stats() GrabStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := g.stats
	stats.Generation = g.generation
	stats.Revision = g.revision
	stats.Pending = g.pending.Len()
	return stats
}

// Spawn registers one physics body with a mass. The identifier must not be
// empty, must not already be spawned, the mass must be positive and the body
// budget must not be reached.
func (g *PhysicsGrabBoard) Spawn(bodyID string, mass int) (BodyView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if bodyID == "" || mass <= 0 {
		g.stats.Rejected++
		return BodyView{}, ErrInvalidArgument
	}
	if _, exists := g.bodies[bodyID]; exists {
		g.stats.Rejected++
		return BodyView{}, ErrBodyExists
	}
	if len(g.bodies) >= g.cfg.MaxBodies {
		g.stats.Rejected++
		return BodyView{}, ErrBodyLimit
	}

	g.nextBodyEpoch++
	body := &body{id: bodyID, mass: mass, epoch: g.nextBodyEpoch}
	g.bodies[bodyID] = body
	g.stats.Bodies++

	g.revision++
	body.rev = g.revision
	return body.view(false, g.revision), nil
}

// Despawn removes one body. A held body releases its hold and constraint, and
// open grabs for the body are discarded.
func (g *PhysicsGrabBoard) Despawn(bodyID string) (BodyView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if bodyID == "" {
		g.stats.Rejected++
		return BodyView{}, ErrInvalidArgument
	}
	body, ok := g.bodies[bodyID]
	if !ok {
		g.stats.Rejected++
		return BodyView{}, ErrBodyMissing
	}

	view := body.view(g.holdsByBody[bodyID] != nil, g.revision)
	if hold := g.holdsByBody[bodyID]; hold != nil {
		g.removeHoldLocked(hold)
	}
	for _, draftRecord := range g.drafts {
		if draftRecord.body == bodyID && draftRecord.status == draftActive {
			draftRecord.status = draftVoid
		}
	}
	delete(g.bodies, bodyID)
	g.stats.Bodies--

	g.revision++
	return view, nil
}

// Body reports one spawned body.
func (g *PhysicsGrabBoard) Body(bodyID string) (BodyView, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	body, ok := g.bodies[bodyID]
	if !ok {
		return BodyView{}, false
	}
	return body.view(g.holdsByBody[bodyID] != nil, g.revision), true
}

// Bodies reports every spawned body in ascending identifier order.
func (g *PhysicsGrabBoard) Bodies() []BodyView {
	g.mu.Lock()
	defer g.mu.Unlock()

	ids := make([]string, 0, len(g.bodies))
	for id := range g.bodies {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	views := make([]BodyView, 0, len(ids))
	for _, id := range ids {
		body := g.bodies[id]
		views = append(views, body.view(g.holdsByBody[id] != nil, g.revision))
	}
	return views
}

// Grab creates one hold and its constraint in a single step. The body must be
// spawned and free, the holder must have room and the holder capacity must not
// be reached.
func (g *PhysicsGrabBoard) Grab(holderID, bodyID string) (HoldView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if holderID == "" || bodyID == "" {
		g.stats.Rejected++
		return HoldView{}, ErrInvalidArgument
	}
	body, ok := g.bodies[bodyID]
	if !ok {
		g.stats.Rejected++
		return HoldView{}, ErrBodyMissing
	}
	if existing := g.holdsByBody[bodyID]; existing != nil {
		g.stats.Rejected++
		return HoldView{}, ErrBodyHeld
	}
	if err := g.checkHolderRoomLocked(holderID); err != nil {
		g.stats.Rejected++
		return HoldView{}, err
	}

	hold := g.newHoldLocked(holderID, body.id, body.mass, body.epoch)
	g.addHoldLocked(hold)
	g.stats.Grabs++

	g.revision++
	hold.rev = g.revision
	body.rev = g.revision
	return hold.view(g.revision), nil
}

// BeginGrab prepares one hold without creating it and binds the draft to the
// current body generation.
func (g *PhysicsGrabBoard) BeginGrab(holderID, bodyID string) (GrabDraft, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if holderID == "" || bodyID == "" {
		g.stats.Rejected++
		return GrabDraft{}, ErrInvalidArgument
	}
	body, ok := g.bodies[bodyID]
	if !ok {
		g.stats.Rejected++
		return GrabDraft{}, ErrBodyMissing
	}

	g.nextSeq++
	draftRecord := &draft{
		seq:    g.nextSeq,
		holder: holderID,
		body:   body.id,
		epoch:  body.epoch,
		status: draftActive,
	}
	g.drafts[draftRecord.seq] = draftRecord
	g.stats.Begins++

	g.revision++
	return GrabDraft{
		Sequence:  draftRecord.seq,
		HolderID:  draftRecord.holder,
		BodyID:    draftRecord.body,
		BodyEpoch: draftRecord.epoch,
	}, nil
}

// CommitGrab applies one prepared grab if the body is still the same live body
// and the holder still has room. A draft that goes stale, is committed twice
// or was discarded is rejected.
func (g *PhysicsGrabBoard) CommitGrab(draft GrabDraft) (HoldView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if draft.Sequence == 0 {
		g.stats.Rejected++
		return HoldView{}, ErrInvalidArgument
	}
	draftRecord, ok := g.drafts[draft.Sequence]
	if !ok {
		g.stats.Rejected++
		return HoldView{}, ErrGrabMissing
	}
	switch draftRecord.status {
	case draftCommitted:
		g.stats.Rejected++
		return HoldView{}, ErrGrabCommitted
	case draftAborted:
		g.stats.Rejected++
		return HoldView{}, ErrGrabAborted
	case draftVoid:
		// The target was destroyed or replaced (or an earlier commitment
		// check failed); the bound generation can no longer be honoured.
		g.stats.Rejected++
		return HoldView{}, ErrGrabStale
	}

	// The draft is still active: re-check every commitment fact against the
	// current shared state. Failure voids the draft but never touches holds.
	if draftRecord.holder == "" || draftRecord.body == "" {
		g.voidDraftLocked(draftRecord)
		g.stats.Rejected++
		return HoldView{}, ErrInvalidArgument
	}
	body, ok := g.bodies[draftRecord.body]
	if !ok || body.epoch != draftRecord.epoch {
		g.voidDraftLocked(draftRecord)
		g.stats.Rejected++
		return HoldView{}, ErrGrabStale
	}
	if existing := g.holdsByBody[draftRecord.body]; existing != nil {
		g.voidDraftLocked(draftRecord)
		g.stats.Rejected++
		return HoldView{}, ErrBodyHeld
	}
	if err := g.checkHolderRoomLocked(draftRecord.holder); err != nil {
		g.voidDraftLocked(draftRecord)
		g.stats.Rejected++
		return HoldView{}, err
	}

	hold := g.newHoldLocked(draftRecord.holder, body.id, body.mass, body.epoch)
	g.addHoldLocked(hold)
	draftRecord.status = draftCommitted
	g.stats.Commits++

	g.revision++
	hold.rev = g.revision
	body.rev = g.revision
	return hold.view(g.revision), nil
}

// AbortGrab discards one prepared grab.
func (g *PhysicsGrabBoard) AbortGrab(draft GrabDraft) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if draft.Sequence == 0 {
		g.stats.Rejected++
		return ErrInvalidArgument
	}
	draftRecord, ok := g.drafts[draft.Sequence]
	if !ok {
		g.stats.Rejected++
		return ErrGrabMissing
	}
	switch draftRecord.status {
	case draftCommitted:
		g.stats.Rejected++
		return ErrGrabCommitted
	case draftAborted, draftVoid:
		g.stats.Rejected++
		return ErrGrabAborted
	}

	draftRecord.status = draftAborted
	g.stats.Aborts++
	g.revision++
	return nil
}

// Release drops one hold and its constraint.
func (g *PhysicsGrabBoard) Release(holderID, bodyID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if holderID == "" || bodyID == "" {
		g.stats.Rejected++
		return ErrInvalidArgument
	}
	hold := g.holdsByBody[bodyID]
	if hold == nil || hold.holder != holderID {
		g.stats.Rejected++
		return ErrHoldMissing
	}

	g.removeHoldLocked(hold)
	g.stats.Releases++
	g.revision++
	return nil
}

// Throw launches the most recent hold of one holder with the given power. The
// power must be positive (and at most 100) and the holder must hold something.
func (g *PhysicsGrabBoard) Throw(holderID string, power int) (ThrowReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if holderID == "" {
		g.stats.Rejected++
		return ThrowReport{}, ErrInvalidArgument
	}
	if power < 1 || power > maxThrowPower {
		g.stats.Rejected++
		return ThrowReport{}, ErrInvalidArgument
	}
	holds := g.holderHolds[holderID]
	if len(holds) == 0 {
		g.stats.Rejected++
		return ThrowReport{}, ErrHoldMissing
	}

	hold := holds[len(holds)-1]
	remaining := len(holds) - 1
	g.removeHoldLocked(hold)
	g.stats.Throws++

	g.revision++
	return ThrowReport{
		HolderID:   holderID,
		BodyID:     hold.body,
		Power:      power,
		DX:         power,
		DY:         0,
		Remaining:  remaining,
		Generation: g.generation,
		Revision:   g.revision,
	}, nil
}

// Held reports the holds of one holder in grant order.
func (g *PhysicsGrabBoard) Held(holderID string) []HoldView {
	g.mu.Lock()
	defer g.mu.Unlock()

	holds := g.holderHolds[holderID]
	if len(holds) == 0 {
		return nil
	}
	views := make([]HoldView, 0, len(holds))
	for _, hold := range holds {
		views = append(views, hold.view(g.revision))
	}
	return views
}

// HeldView reports one hold by holder and body.
func (g *PhysicsGrabBoard) HeldView(holderID, bodyID string) (HoldView, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	hold := g.holdsByBody[bodyID]
	if hold == nil || hold.holder != holderID {
		return HoldView{}, false
	}
	return hold.view(g.revision), true
}

// Holder reports the holder of one body.
func (g *PhysicsGrabBoard) Holder(bodyID string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	hold := g.holdsByBody[bodyID]
	if hold == nil {
		return "", false
	}
	return hold.holder, true
}

// Holders reports every holder in ascending identifier order.
func (g *PhysicsGrabBoard) Holders() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	ids := make([]string, 0, len(g.holderHolds))
	for holderID := range g.holderHolds {
		ids = append(ids, holderID)
	}
	sort.Strings(ids)
	return ids
}

// BodiesHeld reports the bodies one holder holds in grant order.
func (g *PhysicsGrabBoard) BodiesHeld(holderID string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	holds := g.holderHolds[holderID]
	if len(holds) == 0 {
		return nil
	}
	bodyIDs := make([]string, 0, len(holds))
	for _, hold := range holds {
		bodyIDs = append(bodyIDs, hold.body)
	}
	return bodyIDs
}

// Constraint reports the hold constraint of one body. The constraint is a
// view over the same hold fact, so it can never drift from the hold table.
func (g *PhysicsGrabBoard) Constraint(bodyID string) (ConstraintView, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	hold := g.holdsByBody[bodyID]
	if hold == nil {
		return ConstraintView{}, false
	}
	return ConstraintView{
		BodyID:     hold.body,
		HolderID:   hold.holder,
		Length:     hold.mass,
		Generation: hold.epoch,
	}, true
}

// Constraints reports every hold constraint in ascending body order.
func (g *PhysicsGrabBoard) Constraints() []ConstraintView {
	g.mu.Lock()
	defer g.mu.Unlock()

	bodyIDs := make([]string, 0, len(g.holdsByBody))
	for bodyID := range g.holdsByBody {
		bodyIDs = append(bodyIDs, bodyID)
	}
	sort.Strings(bodyIDs)

	views := make([]ConstraintView, 0, len(bodyIDs))
	for _, bodyID := range bodyIDs {
		hold := g.holdsByBody[bodyID]
		views = append(views, ConstraintView{
			BodyID:     hold.body,
			HolderID:   hold.holder,
			Length:     hold.mass,
			Generation: hold.epoch,
		})
	}
	return views
}

// Sweep evicts pending excess holds oldest first, at most EvictBudget holds
// per pass, and reports how many holds it examined and evicted.
func (g *PhysicsGrabBoard) Sweep() (GrabSweepReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	report := GrabSweepReport{
		Generation: g.generation,
		Revision:   g.revision,
		BudgetLeft: g.cfg.EvictBudget,
	}
	budget := g.cfg.EvictBudget

	for report.Evicted < budget && g.pending.Len() > 0 {
		element := g.pending.Front()
		hold := element.Value.(*hold)
		g.pending.Remove(element)
		hold.pendingElem = nil

		report.Examined++
		if current := g.holdsByBody[hold.body]; current != hold {
			// Defensive: the queue is maintained eagerly, so this only happens
			// for a stale entry that was already detached.
			continue
		}
		g.removeHoldLocked(hold)
		report.Evicted++
		g.stats.Swept++
	}

	report.Pending = g.pending.Len()
	report.BudgetLeft = budget - report.Evicted
	if report.Evicted > 0 {
		g.revision++
		report.Revision = g.revision
	}
	return report, nil
}

// Validate reports whether the hold table, the body table and the constraint
// views agree with each other.
func (g *PhysicsGrabBoard) Validate() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	for id, body := range g.bodies {
		if body == nil || body.id != id || body.mass <= 0 || body.epoch == 0 {
			return errStateInconsistent
		}
	}

	for bodyID, hold := range g.holdsByBody {
		if hold == nil || hold.body != bodyID || hold.holder == "" || hold.mass <= 0 || hold.seq == 0 {
			return errStateInconsistent
		}
		body, ok := g.bodies[bodyID]
		if !ok || body.mass != hold.mass || body.epoch != hold.epoch {
			return errStateInconsistent
		}
		list := g.holderHolds[hold.holder]
		found := false
		for _, candidate := range list {
			if candidate == hold {
				found = true
				break
			}
		}
		if !found {
			return errStateInconsistent
		}
	}

	for holderID, list := range g.holderHolds {
		if len(list) == 0 {
			return errStateInconsistent
		}
		var previousSeq uint64
		for index, hold := range list {
			if hold == nil || hold.holder != holderID {
				return errStateInconsistent
			}
			if index > 0 && hold.seq <= previousSeq {
				return errStateInconsistent
			}
			previousSeq = hold.seq
			if g.holdsByBody[hold.body] != hold {
				return errStateInconsistent
			}
		}
	}

	if g.stats.Bodies != len(g.bodies) ||
		g.stats.Holds != len(g.holdsByBody) ||
		g.stats.Held != len(g.holdsByBody) ||
		g.stats.Holders != len(g.holderHolds) ||
		g.stats.Pending != g.pending.Len() {
		return errStateInconsistent
	}

	for element := g.pending.Front(); element != nil; element = element.Next() {
		hold := element.Value.(*hold)
		if hold.pendingElem != element || g.holdsByBody[hold.body] != hold {
			return errStateInconsistent
		}
	}

	for seq, draftRecord := range g.drafts {
		if draftRecord == nil || draftRecord.seq != seq || draftRecord.holder == "" || draftRecord.body == "" {
			return errStateInconsistent
		}
		if draftRecord.status == draftActive {
			body, ok := g.bodies[draftRecord.body]
			if !ok || body.epoch != draftRecord.epoch {
				return errStateInconsistent
			}
		}
	}
	return nil
}

// Snapshot exports the board as opaque bytes.
func (g *PhysicsGrabBoard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	wire := snapshotWire{
		Version:       snapshotVersion,
		Cfg:           g.cfg,
		Generation:    g.generation,
		Revision:      g.revision,
		NextBodyEpoch: g.nextBodyEpoch,
		NextSeq:       g.nextSeq,
		Stats:         g.stats,
		Bodies:        make([]snapshotBody, 0, len(g.bodies)),
		Holds:         make([]snapshotHold, 0, len(g.holdsByBody)),
		Drafts:        make([]snapshotDraft, 0, len(g.drafts)),
		PendingBodies: make([]string, 0, g.pending.Len()),
	}
	for _, body := range g.bodies {
		wire.Bodies = append(wire.Bodies, snapshotBody{ID: body.id, Mass: body.mass, Epoch: body.epoch})
	}
	for _, hold := range g.holdsByBody {
		wire.Holds = append(wire.Holds, snapshotHold{
			Holder: hold.holder, Body: hold.body, Mass: hold.mass, Epoch: hold.epoch, Seq: hold.seq,
		})
	}
	for _, draftRecord := range g.drafts {
		wire.Drafts = append(wire.Drafts, snapshotDraft{
			Seq: draftRecord.seq, Holder: draftRecord.holder, Body: draftRecord.body,
			Epoch: draftRecord.epoch, Status: int(draftRecord.status),
		})
	}
	for element := g.pending.Front(); element != nil; element = element.Next() {
		wire.PendingBodies = append(wire.PendingBodies, element.Value.(*hold).body)
	}

	return encodeSnapshot(wire)
}

// Restore replaces the whole board state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (g *PhysicsGrabBoard) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	wire, err := decodeSnapshot(data)
	if err != nil || !snapshotWireValid(wire) {
		g.stats.Rejected++
		return ErrBadSnapshot
	}

	bodies := make(map[string]*body, len(wire.Bodies))
	for _, item := range wire.Bodies {
		bodies[item.ID] = &body{id: item.ID, mass: item.Mass, epoch: item.Epoch}
	}

	holdsByBody := make(map[string]*hold, len(wire.Holds))
	holderHolds := make(map[string][]*hold)
	orderedHolds := make([]snapshotHold, len(wire.Holds))
	copy(orderedHolds, wire.Holds)
	sort.Slice(orderedHolds, func(i, j int) bool { return orderedHolds[i].Seq < orderedHolds[j].Seq })
	for _, item := range orderedHolds {
		hold := &hold{
			holder: item.Holder, body: item.Body, mass: item.Mass, epoch: item.Epoch, seq: item.Seq,
		}
		holdsByBody[item.Body] = hold
		holderHolds[item.Holder] = append(holderHolds[item.Holder], hold)
	}

	drafts := make(map[uint64]*draft, len(wire.Drafts))
	for _, item := range wire.Drafts {
		drafts[item.Seq] = &draft{
			seq: item.Seq, holder: item.Holder, body: item.Body, epoch: item.Epoch,
			status: draftStatus(item.Status),
		}
	}

	pending := list.New()
	for _, bodyID := range wire.PendingBodies {
		hold := holdsByBody[bodyID]
		hold.pendingElem = pending.PushBack(hold)
	}

	// Atomic swap: every map is fully rebuilt before any live field is replaced.
	g.cfg = wire.Cfg
	g.generation = wire.Generation
	g.revision = wire.Revision
	g.nextBodyEpoch = wire.NextBodyEpoch
	g.nextSeq = wire.NextSeq
	g.bodies = bodies
	g.holdsByBody = holdsByBody
	g.holderHolds = holderHolds
	g.drafts = drafts
	g.pending = pending

	g.stats = wire.Stats
	g.stats.Bodies = len(bodies)
	g.stats.Holds = len(holdsByBody)
	g.stats.Held = len(holdsByBody)
	g.stats.Holders = len(holderHolds)
	g.stats.Pending = pending.Len()
	g.stats.Generation = g.generation
	g.stats.Revision = g.revision
	return nil
}

// checkHolderRoomLocked applies the per-holder and total-holder quotas.
func (g *PhysicsGrabBoard) checkHolderRoomLocked(holderID string) error {
	holds := g.holderHolds[holderID]
	if len(holds) >= g.cfg.MaxHolds {
		return ErrHoldLimit
	}
	if len(holds) == 0 && len(g.holderHolds) >= g.cfg.MaxHolders {
		return ErrHolderLimit
	}
	return nil
}

func (g *PhysicsGrabBoard) newHoldLocked(holderID, bodyID string, mass int, epoch uint64) *hold {
	g.nextSeq++
	return &hold{
		holder: holderID,
		body:   bodyID,
		mass:   mass,
		epoch:  epoch,
		seq:    g.nextSeq,
	}
}

func (g *PhysicsGrabBoard) addHoldLocked(h *hold) {
	g.holdsByBody[h.body] = h
	holds := g.holderHolds[h.holder]
	if len(holds) == 0 {
		g.holderHolds[h.holder] = []*hold{h}
		g.stats.Holders++
	} else {
		g.holderHolds[h.holder] = append(holds, h)
	}
	g.stats.Holds++
	g.stats.Held++
}

// removeHoldLocked drops the single grab fact from every index it participates
// in. Constraint and body-held views are derived, so they converge immediately.
func (g *PhysicsGrabBoard) removeHoldLocked(h *hold) {
	if h.pendingElem != nil {
		g.pending.Remove(h.pendingElem)
		h.pendingElem = nil
	}

	delete(g.holdsByBody, h.body)

	holds := g.holderHolds[h.holder]
	switch {
	case len(holds) > 0 && holds[len(holds)-1] == h:
		// Throw always removes the newest grant: pop the tail in O(1).
		holds = holds[:len(holds)-1]
		if len(holds) == 0 {
			delete(g.holderHolds, h.holder)
			g.stats.Holders--
		} else {
			g.holderHolds[h.holder] = holds
		}
	default:
		index := -1
		for i, candidate := range holds {
			if candidate == h {
				index = i
				break
			}
		}
		if index >= 0 {
			holds = append(holds[:index], holds[index+1:]...)
			if len(holds) == 0 {
				delete(g.holderHolds, h.holder)
				g.stats.Holders--
			} else {
				g.holderHolds[h.holder] = holds
			}
		}
	}

	g.stats.Holds--
	g.stats.Held--
	g.stats.Pending = g.pending.Len()
}

// excessCandidatesLocked returns every hold that exceeds its holder's limit,
// oldest first within the holder and globally ordered by grant sequence.
func (g *PhysicsGrabBoard) excessCandidatesLocked() []*hold {
	var candidates []*hold
	for _, holds := range g.holderHolds {
		excess := len(holds) - g.cfg.MaxHolds
		if excess <= 0 {
			continue
		}
		// The holder slice is grant ordered, so its prefix is the oldest.
		for i := 0; i < excess; i++ {
			candidates = append(candidates, holds[i])
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].seq < candidates[j].seq
	})
	return candidates
}

// setPendingLocked replaces the pending backlog with the given ordered holds.
func (g *PhysicsGrabBoard) setPendingLocked(holds []*hold) {
	if g.pending != nil {
		for element := g.pending.Front(); element != nil; element = element.Next() {
			element.Value.(*hold).pendingElem = nil
		}
	}
	g.pending = list.New()
	for _, hold := range holds {
		hold.pendingElem = g.pending.PushBack(hold)
	}
	g.stats.Pending = g.pending.Len()
}

func (g *PhysicsGrabBoard) voidDraftLocked(draftRecord *draft) {
	draftRecord.status = draftVoid
	g.revision++
}

func (b *body) view(held bool, revision uint64) BodyView {
	return BodyView{
		ID:       b.id,
		Mass:     b.mass,
		Held:     held,
		Epoch:    b.epoch,
		Revision: revision,
	}
}

func (h *hold) view(revision uint64) HoldView {
	return HoldView{
		HolderID: h.holder,
		BodyID:   h.body,
		Mass:     h.mass,
		Sequence: h.seq,
		Revision: revision,
	}
}

func encodeSnapshot(wire snapshotWire) ([]byte, error) {
	var buffer bytes.Buffer
	if err := gob.NewEncoder(&buffer).Encode(wire); err != nil {
		return nil, err
	}
	payload := buffer.Bytes()

	data := make([]byte, 0, len(snapshotMagic)+len(payload)+4)
	data = append(data, snapshotMagic...)
	data = append(data, payload...)
	var checksum [4]byte
	binary.BigEndian.PutUint32(checksum[:], crc32.ChecksumIEEE(data[len(snapshotMagic):]))
	data = append(data, checksum[:]...)
	return data, nil
}

func decodeSnapshot(data []byte) (snapshotWire, error) {
	var wire snapshotWire
	if len(data) < len(snapshotMagic)+4 || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return wire, ErrBadSnapshot
	}

	payloadEnd := len(data) - 4
	expectedCRC := binary.BigEndian.Uint32(data[payloadEnd:])
	actualCRC := crc32.ChecksumIEEE(data[len(snapshotMagic):payloadEnd])
	if expectedCRC != actualCRC {
		return wire, ErrBadSnapshot
	}

	payload := data[len(snapshotMagic):payloadEnd]
	if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&wire); err != nil {
		return wire, ErrBadSnapshot
	}
	if wire.Version != snapshotVersion {
		return wire, ErrBadSnapshot
	}
	return wire, nil
}

func snapshotWireValid(wire snapshotWire) bool {
	if !configValid(wire.Cfg) {
		return false
	}
	bodyIDs := make(map[string]struct{}, len(wire.Bodies))
	for _, item := range wire.Bodies {
		if item.ID == "" || item.Mass <= 0 || item.Epoch == 0 {
			return false
		}
		if _, duplicate := bodyIDs[item.ID]; duplicate {
			return false
		}
		bodyIDs[item.ID] = struct{}{}
	}

	holdBodies := make(map[string]struct{}, len(wire.Holds))
	holdSeqs := make(map[uint64]struct{}, len(wire.Holds))
	for _, item := range wire.Holds {
		if item.Holder == "" || item.Body == "" || item.Mass <= 0 || item.Seq == 0 {
			return false
		}
		body, exists := bodyByID(wire.Bodies, item.Body)
		if !exists || body.Mass != item.Mass || body.Epoch != item.Epoch {
			return false
		}
		if _, duplicate := holdBodies[item.Body]; duplicate {
			return false
		}
		holdBodies[item.Body] = struct{}{}
		if _, duplicate := holdSeqs[item.Seq]; duplicate {
			return false
		}
		holdSeqs[item.Seq] = struct{}{}
	}

	draftSeqs := make(map[uint64]struct{}, len(wire.Drafts))
	for _, item := range wire.Drafts {
		if item.Seq == 0 || item.Holder == "" || item.Body == "" || item.Status < 0 || item.Status > int(draftVoid) {
			return false
		}
		if _, duplicate := draftSeqs[item.Seq]; duplicate {
			return false
		}
		draftSeqs[item.Seq] = struct{}{}
		if item.Status == int(draftActive) {
			body, exists := bodyByID(wire.Bodies, item.Body)
			if !exists || body.Epoch != item.Epoch {
				return false
			}
		}
	}

	pendingSeen := make(map[string]struct{}, len(wire.PendingBodies))
	for _, bodyID := range wire.PendingBodies {
		if _, isHold := holdBodies[bodyID]; !isHold {
			return false
		}
		if _, duplicate := pendingSeen[bodyID]; duplicate {
			return false
		}
		pendingSeen[bodyID] = struct{}{}
	}
	return true
}

func bodyByID(bodies []snapshotBody, id string) (snapshotBody, bool) {
	for _, body := range bodies {
		if body.ID == id {
			return body, true
		}
	}
	return snapshotBody{}, false
}
