package task

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"sync"
)

// maxSegmentQuota is the hard ceiling for the number of climbers a single
// ladder segment may hold at once. Requested quotas above it are adjudicated
// down to this bound instead of being rejected.
const maxSegmentQuota = 2

// mantleFrameCost is the number of logical frames a started mantle takes to
// settle into the standing space above the segment. The acceptance budget is
// six frames; one frame keeps the visible contract (a single AdvanceTo(1)
// completes the mantle) while leaving ample margin.
const mantleFrameCost = 1

// defaultClimbCap is used only when a configuration omits the per-frame climb
// bound. It matches the acceptance ceiling so zero-value configs can never
// produce an unbounded step.
const defaultClimbCap = 4

const (
	snapshotMagic   = "ladder-climb-arbiter/v1"
	snapshotVersion = 1
)

// Errors reported while snapping climbers, keeping segment quotas and
// exchanging climb snapshots.
var (
	ErrInvalidSpec     = errors.New("invalid ladder specification")
	ErrInvalidRequest  = errors.New("invalid climb request")
	ErrFrameRegression = errors.New("frame regression")
	ErrLadderExists    = errors.New("ladder already registered")
	ErrLadderNotFound  = errors.New("ladder not found")
	ErrEntityExists    = errors.New("entity already registered")
	ErrEntityNotFound  = errors.New("entity not found")
	ErrAlreadyClimbing = errors.New("entity already climbing")
	ErrAlreadyQueued   = errors.New("entity already waiting for this ladder")
	ErrNotClimbing     = errors.New("entity not climbing")
	ErrAlignTooFar     = errors.New("horizontal distance exceeds the alignment tolerance")
	ErrBadSnapshot     = errors.New("bad ladder snapshot")
)

// LadderConfig carries the per-frame climb bound, top wait budget and
// alignment tolerance of one arbiter.
type LadderConfig struct {
	MaxClimbPerFrame int
	TopWaitFrames    int
	AlignTolerance   int
}

// LadderSpec registers one ladder segment.
type LadderSpec struct {
	ID      string
	CenterX int
	BottomY int
	TopY    int
	Quota   int
}

// ClimbPhase is the phase of one tracked entity.
type ClimbPhase int

const (
	PhaseFree ClimbPhase = iota
	PhaseClimbing
	PhaseTopWait
	PhaseMantle
	PhaseWaiting
)

// String renders the climb phase for diagnostics.
func (p ClimbPhase) String() string {
	switch p {
	case PhaseFree:
		return "free"
	case PhaseClimbing:
		return "climbing"
	case PhaseTopWait:
		return "top-wait"
	case PhaseMantle:
		return "mantle"
	case PhaseWaiting:
		return "waiting"
	default:
		return "unknown"
	}
}

// ClimbState is one tracked entity as seen by callers.
type ClimbState struct {
	EntityID   string
	LadderID   string
	Phase      ClimbPhase
	X          int
	Y          int
	Progress   int
	Height     int
	Waiting    bool
	WaitOrder  int
	WaitFrames int
	VX         int
	VY         int
}

// LadderState is one registered ladder as seen by callers.
type LadderState struct {
	ID          string
	CenterX     int
	BottomY     int
	TopY        int
	Quota       int
	Used        int
	ExitClear   bool
	ExitClaimed bool
	Waiters     int
}

// ClimbStats reports cumulative counters.
type ClimbStats struct {
	Entries        int
	Queued         int
	Promotions     int
	Mantles        int
	BottomDetaches int
	Leaves         int
}

type ladderRecord struct {
	id          string
	centerX     int
	bottomY     int
	topY        int
	quota       int
	used        int
	exitClear   bool
	exitClaimed bool
	waitQueue   []string
}

type climberRecord struct {
	id         string
	ladder     string
	phase      ClimbPhase
	x          int
	y          int
	progress   int
	waitOrder  int
	waitFrames int
	vx         int
	vy         int
}

// LadderClimbArbiter owns the ladder table, segment quotas, exit claims and
// the wait order used to refill freed slots.
type LadderClimbArbiter struct {
	mu       sync.Mutex
	cfg      LadderConfig
	frame    int
	ladders  map[string]*ladderRecord
	climbers map[string]*climberRecord
	seq      int
	stats    ClimbStats
}

// NewLadderClimbArbiter builds an empty arbiter at frame zero.
func NewLadderClimbArbiter(cfg LadderConfig) *LadderClimbArbiter {
	return &LadderClimbArbiter{
		cfg:      cfg,
		ladders:  make(map[string]*ladderRecord),
		climbers: make(map[string]*climberRecord),
	}
}

// Config returns the bounds the arbiter was built with.
func (a *LadderClimbArbiter) Config() LadderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Frame returns the current logical frame.
func (a *LadderClimbArbiter) Frame() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.frame
}

func (a *LadderClimbArbiter) climbCap() int {
	if a.cfg.MaxClimbPerFrame > 0 {
		return a.cfg.MaxClimbPerFrame
	}
	return defaultClimbCap
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// stateLocked builds the caller-facing snapshot of one climber. The caller
// must hold a.mu.
func (a *LadderClimbArbiter) stateLocked(rec *climberRecord) ClimbState {
	state := ClimbState{
		EntityID:   rec.id,
		Phase:      rec.phase,
		X:          rec.x,
		Y:          rec.y,
		Progress:   rec.progress,
		Waiting:    rec.phase == PhaseWaiting,
		WaitOrder:  rec.waitOrder,
		WaitFrames: rec.waitFrames,
		VX:         rec.vx,
		VY:         rec.vy,
	}
	if rec.ladder != "" {
		if ladder, ok := a.ladders[rec.ladder]; ok {
			state.LadderID = ladder.id
			state.Height = ladder.topY - ladder.bottomY
		}
	}
	return state
}

// ladderStateLocked builds the caller-facing snapshot of one ladder. The
// caller must hold a.mu.
func (a *LadderClimbArbiter) ladderStateLocked(ladder *ladderRecord) LadderState {
	return LadderState{
		ID:          ladder.id,
		CenterX:     ladder.centerX,
		BottomY:     ladder.bottomY,
		TopY:        ladder.topY,
		Quota:       ladder.quota,
		Used:        ladder.used,
		ExitClear:   ladder.exitClear,
		ExitClaimed: ladder.exitClaimed,
		Waiters:     len(ladder.waitQueue),
	}
}

// promoteNextLocked refills free quota slots from the head of the wait queue
// in arrival order. Promotion is synchronous: the waiter is snapped to the
// segment centre on the very same call that freed the slot, so the补位 delay
// is zero frames and a waiting entity is never aligned before its promotion.
// The caller must hold a.mu.
func (a *LadderClimbArbiter) promoteNextLocked(ladder *ladderRecord) {
	for ladder.used < ladder.quota && len(ladder.waitQueue) > 0 {
		entityID := ladder.waitQueue[0]
		ladder.waitQueue = ladder.waitQueue[1:]
		rec := a.climbers[entityID]
		if rec == nil || rec.phase != PhaseWaiting || rec.ladder != ladder.id {
			continue
		}
		ladder.used++
		rec.phase = PhaseClimbing
		rec.ladder = ladder.id
		rec.x = ladder.centerX
		rec.y = ladder.bottomY
		rec.progress = 0
		rec.waitOrder = 0
		rec.waitFrames = 0
		rec.vx = 0
		rec.vy = 0
		a.stats.Promotions++
	}
}

// startMantleLocked transitions a top-of-segment climber into the mantle
// phase and claims the single exit. The caller must hold a.mu.
func (a *LadderClimbArbiter) startMantleLocked(rec *climberRecord, ladder *ladderRecord) {
	rec.phase = PhaseMantle
	rec.waitFrames = 0
	rec.x = ladder.centerX
	rec.y = ladder.topY
	rec.progress = ladder.topY - ladder.bottomY
	ladder.exitClaimed = true
}

// dispatchTopMantleLocked starts one mantle through a clear, unclaimed exit
// for the first top-ready climber on the ladder: an explicit top-waiter or a
// climber parked at the top after its wait budget expired. Returns true when
// a mantle was started. The caller must hold a.mu.
func (a *LadderClimbArbiter) dispatchTopMantleLocked(ladder *ladderRecord) bool {
	if !ladder.exitClear || ladder.exitClaimed {
		return false
	}
	height := ladder.topY - ladder.bottomY
	for _, rec := range a.climbers {
		if rec.ladder != ladder.id {
			continue
		}
		topReady := rec.phase == PhaseTopWait ||
			(rec.phase == PhaseClimbing && rec.progress >= height)
		if topReady {
			a.startMantleLocked(rec, ladder)
			return true
		}
	}
	return false
}

// completeMantleLocked settles a finished mantle into the standing space one
// unit above the segment top, releases the quota slot and the exit claim and
// immediately promotes the next waiter. The caller must hold a.mu.
func (a *LadderClimbArbiter) completeMantleLocked(rec *climberRecord) {
	ladder := a.ladders[rec.ladder]
	rec.phase = PhaseFree
	rec.ladder = ""
	rec.progress = 0
	rec.waitFrames = 0
	rec.vx = 0
	rec.vy = 0
	if ladder != nil {
		rec.x = ladder.centerX
		rec.y = ladder.topY + 1
		ladder.exitClaimed = false
		if ladder.used > 0 {
			ladder.used--
		}
		a.stats.Mantles++
		a.promoteNextLocked(ladder)
	}
}

// AdvanceTo moves the logical frame forward, completes mantles and expires top
// waits. Jumping forward advances per-phase frame counters by the elapsed
// delta; advancing to the current frame is a no-op.
func (a *LadderClimbArbiter) AdvanceTo(frame int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if frame < a.frame {
		return ErrFrameRegression
	}
	delta := frame - a.frame
	if delta == 0 {
		return nil
	}
	a.frame = frame

	// Accumulate mantle time first, then settle every mantle whose budget is
	// exhausted. Completion frees an exit claim and a quota slot and promotes
	// waiters within this same frame.
	for _, rec := range a.climbers {
		if rec.phase == PhaseMantle {
			rec.waitFrames += delta
		}
	}
	for _, rec := range a.climbers {
		if rec.phase == PhaseMantle && rec.waitFrames >= mantleFrameCost {
			a.completeMantleLocked(rec)
		}
	}

	// Top waits either start a mantle as soon as the exit is clear and
	// unclaimed, or revert to climbing once the wait budget is spent so the
	// climber can retry on the next Climb call. Queued waiters accumulate
	// diagnostic frame time only; promotion is event driven.
	for _, rec := range a.climbers {
		switch rec.phase {
		case PhaseTopWait:
			rec.waitFrames += delta
			ladder := a.ladders[rec.ladder]
			if ladder != nil && ladder.exitClear && !ladder.exitClaimed {
				a.startMantleLocked(rec, ladder)
			} else if rec.waitFrames > a.cfg.TopWaitFrames {
				rec.phase = PhaseClimbing
			}
		case PhaseWaiting:
			rec.waitFrames += delta
		}
	}

	// Chain any remaining top-ready climber on each segment: a budget-expired
	// climber parked at the top or a second top-waiter once a claim released.
	for _, ladder := range a.ladders {
		a.dispatchTopMantleLocked(ladder)
	}
	return nil
}

// AddLadder registers one ladder segment with its quota. A quota above the
// hard ceiling is adjudicated down to maxSegmentQuota; zero/negative quotas
// and non-ascending segments are invalid.
func (a *LadderClimbArbiter) AddLadder(spec LadderSpec) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if spec.ID == "" {
		return ErrInvalidSpec
	}
	if spec.TopY <= spec.BottomY {
		return ErrInvalidSpec
	}
	if span := spec.TopY - spec.BottomY; span <= 0 {
		// Defends against integer overflow in extreme coordinate pairs.
		return ErrInvalidSpec
	}
	if spec.Quota < 1 {
		return ErrInvalidSpec
	}
	if _, exists := a.ladders[spec.ID]; exists {
		return ErrLadderExists
	}
	quota := spec.Quota
	if quota > maxSegmentQuota {
		quota = maxSegmentQuota
	}
	a.ladders[spec.ID] = &ladderRecord{
		id:        spec.ID,
		centerX:   spec.CenterX,
		bottomY:   spec.BottomY,
		topY:      spec.TopY,
		quota:     quota,
		waitQueue: make([]string, 0),
	}
	return nil
}

// AddEntity registers one tracked entity at its spawn position.
func (a *LadderClimbArbiter) AddEntity(id string, x, y int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == "" {
		return ErrInvalidRequest
	}
	if _, exists := a.climbers[id]; exists {
		return ErrEntityExists
	}
	a.climbers[id] = &climberRecord{
		id:    id,
		phase: PhaseFree,
		x:     x,
		y:     y,
	}
	return nil
}

// Enter snaps an entity to the ladder centre and claims a quota slot. When
// the segment is full the entity is appended to the arrival-order wait queue
// untouched: no alignment, no position change and no slot occupation.
func (a *LadderClimbArbiter) Enter(entityID, ladderID string) (ClimbState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec := a.climbers[entityID]
	if rec == nil {
		return ClimbState{}, ErrEntityNotFound
	}
	ladder := a.ladders[ladderID]
	if ladder == nil {
		return ClimbState{}, ErrLadderNotFound
	}
	switch rec.phase {
	case PhaseClimbing, PhaseTopWait, PhaseMantle:
		return ClimbState{}, ErrAlreadyClimbing
	case PhaseWaiting:
		return ClimbState{}, ErrAlreadyQueued
	}

	if ladder.used >= ladder.quota {
		// Full segment: queue first. Alignment is intentionally not checked and
		// the spawn position is preserved until the promotion snap.
		ladder.waitQueue = append(ladder.waitQueue, entityID)
		rec.ladder = ladderID
		rec.phase = PhaseWaiting
		a.seq++
		rec.waitOrder = a.seq
		rec.waitFrames = 0
		a.stats.Entries++
		a.stats.Queued++
		return a.stateLocked(rec), nil
	}

	if absInt(rec.x-ladder.centerX) > a.cfg.AlignTolerance {
		return ClimbState{}, ErrAlignTooFar
	}

	ladder.used++
	rec.ladder = ladderID
	rec.phase = PhaseClimbing
	rec.x = ladder.centerX
	rec.y = ladder.bottomY
	rec.progress = 0
	rec.waitOrder = 0
	rec.waitFrames = 0
	rec.vx = 0
	rec.vy = 0
	a.stats.Entries++
	return a.stateLocked(rec), nil
}

// Climb advances the segment progress in the requested direction. The actual
// delta is clamped to the configured per-frame bound and progress is always
// pinned to [0, segment height]. Reaching the bottom while descending detaches
// the climber and frees the slot; reaching the top starts a mantle when the
// exit is clear or a top wait otherwise.
func (a *LadderClimbArbiter) Climb(entityID string, direction, distance int) (ClimbState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if direction != 1 && direction != -1 {
		return ClimbState{}, ErrInvalidRequest
	}
	if distance <= 0 {
		return ClimbState{}, ErrInvalidRequest
	}
	rec := a.climbers[entityID]
	if rec == nil {
		return ClimbState{}, ErrEntityNotFound
	}
	if rec.phase != PhaseClimbing {
		return ClimbState{}, ErrNotClimbing
	}
	ladder := a.ladders[rec.ladder]
	if ladder == nil {
		return ClimbState{}, ErrLadderNotFound
	}
	height := ladder.topY - ladder.bottomY
	step := distance
	if capBound := a.climbCap(); step > capBound {
		step = capBound
	}

	if direction == -1 {
		target := rec.progress - step
		if target <= 0 {
			// Reached (or overshot) the bottom: detach cleanly at the base.
			rec.progress = 0
			rec.y = ladder.bottomY
			rec.phase = PhaseFree
			rec.ladder = ""
			rec.waitFrames = 0
			rec.waitOrder = 0
			rec.vx = 0
			rec.vy = 0
			if ladder.used > 0 {
				ladder.used--
			}
			a.stats.BottomDetaches++
			a.promoteNextLocked(ladder)
			return a.stateLocked(rec), nil
		}
		rec.progress = target
		rec.y = ladder.bottomY + rec.progress
		return a.stateLocked(rec), nil
	}

	target := rec.progress + step
	if target > height {
		target = height
	}
	rec.progress = target
	rec.y = ladder.bottomY + rec.progress
	if rec.progress >= height {
		if ladder.exitClear && !ladder.exitClaimed {
			a.startMantleLocked(rec, ladder)
		} else {
			rec.phase = PhaseTopWait
			rec.waitFrames = 0
		}
	}
	return a.stateLocked(rec), nil
}

// Leave removes an entity from a ladder, keeping the supplied vertical
// velocity exactly. A waiting entity withdraws from its queue without ever
// having occupied a slot.
func (a *LadderClimbArbiter) Leave(entityID string, verticalVelocity int) (ClimbState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec := a.climbers[entityID]
	if rec == nil {
		return ClimbState{}, ErrEntityNotFound
	}

	switch rec.phase {
	case PhaseFree:
		return ClimbState{}, ErrNotClimbing
	case PhaseWaiting:
		if ladder := a.ladders[rec.ladder]; ladder != nil {
			kept := ladder.waitQueue[:0]
			for _, id := range ladder.waitQueue {
				if id != entityID {
					kept = append(kept, id)
				}
			}
			ladder.waitQueue = kept
		}
		rec.phase = PhaseFree
		rec.ladder = ""
		rec.waitOrder = 0
		rec.waitFrames = 0
		return a.stateLocked(rec), nil
	case PhaseClimbing, PhaseTopWait, PhaseMantle:
		ladder := a.ladders[rec.ladder]
		if ladder != nil {
			if rec.phase == PhaseMantle && ladder.exitClaimed {
				ladder.exitClaimed = false
			}
			if ladder.used > 0 {
				ladder.used--
			}
			a.promoteNextLocked(ladder)
		}
		rec.phase = PhaseFree
		rec.ladder = ""
		rec.progress = 0
		rec.waitOrder = 0
		rec.waitFrames = 0
		rec.vy = verticalVelocity
		a.stats.Leaves++
		return a.stateLocked(rec), nil
	default:
		return ClimbState{}, ErrNotClimbing
	}
}

// SetExitClearance marks whether the ladder top has standing space. Opening the
// exit immediately starts a queued top-wait mantle if the single claim is
// free; closing it only affects future mantle starts.
func (a *LadderClimbArbiter) SetExitClearance(ladderID string, clear bool) (LadderState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ladder := a.ladders[ladderID]
	if ladder == nil {
		return LadderState{}, ErrLadderNotFound
	}
	ladder.exitClear = clear
	if clear {
		a.dispatchTopMantleLocked(ladder)
	}
	return a.ladderStateLocked(ladder), nil
}

// Entity returns one tracked entity.
func (a *LadderClimbArbiter) Entity(id string) (ClimbState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec := a.climbers[id]
	if rec == nil {
		return ClimbState{}, ErrEntityNotFound
	}
	return a.stateLocked(rec), nil
}

// Ladder returns one registered ladder.
func (a *LadderClimbArbiter) Ladder(id string) (LadderState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ladder := a.ladders[id]
	if ladder == nil {
		return LadderState{}, ErrLadderNotFound
	}
	return a.ladderStateLocked(ladder), nil
}

// QuotaUsed returns how many slots a ladder currently holds.
func (a *LadderClimbArbiter) QuotaUsed(ladderID string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ladder := a.ladders[ladderID]
	if ladder == nil {
		return 0, ErrLadderNotFound
	}
	return ladder.used, nil
}

// Waiters lists the entities waiting for a ladder in arrival order.
func (a *LadderClimbArbiter) Waiters(ladderID string) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ladder := a.ladders[ladderID]
	if ladder == nil {
		return nil, ErrLadderNotFound
	}
	return append([]string(nil), ladder.waitQueue...), nil
}

// Stats reports cumulative counters.
func (a *LadderClimbArbiter) Stats() ClimbStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

// --- Snapshot / Restore ---------------------------------------------------

type snapEnvelope struct {
	Magic   string          `json:"magic"`
	Version int             `json:"version"`
	Payload json.RawMessage `json:"payload"`
	Sum     uint64          `json:"sum"`
}

type snapState struct {
	Frame    int           `json:"frame"`
	Seq      int           `json:"seq"`
	Stats    ClimbStats    `json:"stats"`
	Ladders  []snapLadder  `json:"ladders"`
	Climbers []snapClimber `json:"climbers"`
}

type snapLadder struct {
	ID          string   `json:"id"`
	CenterX     int      `json:"center_x"`
	BottomY     int      `json:"bottom_y"`
	TopY        int      `json:"top_y"`
	Quota       int      `json:"quota"`
	Used        int      `json:"used"`
	ExitClear   bool     `json:"exit_clear"`
	ExitClaimed bool     `json:"exit_claimed"`
	WaitQueue   []string `json:"wait_queue"`
}

type snapClimber struct {
	ID         string     `json:"id"`
	Ladder     string     `json:"ladder"`
	Phase      ClimbPhase `json:"phase"`
	X          int        `json:"x"`
	Y          int        `json:"y"`
	Progress   int        `json:"progress"`
	WaitOrder  int        `json:"wait_order"`
	WaitFrames int        `json:"wait_frames"`
	VX         int        `json:"vx"`
	VY         int        `json:"vy"`
}

// Snapshot exports the full arbiter state as a versioned, checksummed blob.
func (a *LadderClimbArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapState{
		Frame:    a.frame,
		Seq:      a.seq,
		Stats:    a.stats,
		Ladders:  make([]snapLadder, 0, len(a.ladders)),
		Climbers: make([]snapClimber, 0, len(a.climbers)),
	}
	for _, ladder := range a.ladders {
		payload.Ladders = append(payload.Ladders, snapLadder{
			ID:          ladder.id,
			CenterX:     ladder.centerX,
			BottomY:     ladder.bottomY,
			TopY:        ladder.topY,
			Quota:       ladder.quota,
			Used:        ladder.used,
			ExitClear:   ladder.exitClear,
			ExitClaimed: ladder.exitClaimed,
			WaitQueue:   append([]string(nil), ladder.waitQueue...),
		})
	}
	for _, rec := range a.climbers {
		payload.Climbers = append(payload.Climbers, snapClimber{
			ID:         rec.id,
			Ladder:     rec.ladder,
			Phase:      rec.phase,
			X:          rec.x,
			Y:          rec.y,
			Progress:   rec.progress,
			WaitOrder:  rec.waitOrder,
			WaitFrames: rec.waitFrames,
			VX:         rec.vx,
			VY:         rec.vy,
		})
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	hasher := fnv.New64a()
	_, _ = hasher.Write(raw)
	envelope := snapEnvelope{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Payload: raw,
		Sum:     hasher.Sum64(),
	}
	return json.Marshal(envelope)
}

// Restore replaces the full arbiter state from a snapshot. Any malformed,
// tampered or internally inconsistent blob returns ErrBadSnapshot and leaves
// the live arbiter untouched.
func (a *LadderClimbArbiter) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var envelope snapEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	hasher := fnv.New64a()
	_, _ = hasher.Write(envelope.Payload)
	if hasher.Sum64() != envelope.Sum {
		return ErrBadSnapshot
	}
	var payload snapState
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(&payload); err != nil {
		return ErrBadSnapshot
	}

	ladders := make(map[string]*ladderRecord, len(payload.Ladders))
	for _, dl := range payload.Ladders {
		queue := append([]string(nil), dl.WaitQueue...)
		if queue == nil {
			queue = make([]string, 0)
		}
		ladders[dl.ID] = &ladderRecord{
			id:          dl.ID,
			centerX:     dl.CenterX,
			bottomY:     dl.BottomY,
			topY:        dl.TopY,
			quota:       dl.Quota,
			used:        dl.Used,
			exitClear:   dl.ExitClear,
			exitClaimed: dl.ExitClaimed,
			waitQueue:   queue,
		}
	}
	climbers := make(map[string]*climberRecord, len(payload.Climbers))
	for _, dc := range payload.Climbers {
		climbers[dc.ID] = &climberRecord{
			id:         dc.ID,
			ladder:     dc.Ladder,
			phase:      dc.Phase,
			x:          dc.X,
			y:          dc.Y,
			progress:   dc.Progress,
			waitOrder:  dc.WaitOrder,
			waitFrames: dc.WaitFrames,
			vx:         dc.VX,
			vy:         dc.VY,
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.frame = payload.Frame
	a.seq = payload.Seq
	a.stats = payload.Stats
	a.ladders = ladders
	a.climbers = climbers
	return nil
}

// validateSnapshot checks every cross-reference and invariant so a restored
// blob can never put the arbiter into an impossible state.
func validateSnapshot(p *snapState) error {
	if p.Frame < 0 || p.Seq < 0 {
		return ErrBadSnapshot
	}
	if p.Stats.Entries < 0 || p.Stats.Queued < 0 || p.Stats.Promotions < 0 ||
		p.Stats.Mantles < 0 || p.Stats.BottomDetaches < 0 || p.Stats.Leaves < 0 {
		return ErrBadSnapshot
	}

	ladderByID := make(map[string]*snapLadder, len(p.Ladders))
	for i := range p.Ladders {
		l := &p.Ladders[i]
		if l.ID == "" {
			return ErrBadSnapshot
		}
		if _, dup := ladderByID[l.ID]; dup {
			return ErrBadSnapshot
		}
		if l.TopY <= l.BottomY {
			return ErrBadSnapshot
		}
		if l.Quota < 1 || l.Quota > maxSegmentQuota {
			return ErrBadSnapshot
		}
		if l.Used < 0 || l.Used > l.Quota {
			return ErrBadSnapshot
		}
		seenQueue := make(map[string]bool, len(l.WaitQueue))
		for _, id := range l.WaitQueue {
			if id == "" || seenQueue[id] {
				return ErrBadSnapshot
			}
			seenQueue[id] = true
		}
		ladderByID[l.ID] = l
	}

	climberByID := make(map[string]*snapClimber, len(p.Climbers))
	for i := range p.Climbers {
		c := &p.Climbers[i]
		if c.ID == "" {
			return ErrBadSnapshot
		}
		if _, dup := climberByID[c.ID]; dup {
			return ErrBadSnapshot
		}
		if c.Phase < PhaseFree || c.Phase > PhaseWaiting {
			return ErrBadSnapshot
		}
		climberByID[c.ID] = c
	}

	occupied := make(map[string]int, len(ladderByID))
	mantling := make(map[string]int, len(ladderByID))
	for _, c := range p.Climbers {
		switch c.Phase {
		case PhaseFree:
			if c.Ladder != "" {
				return ErrBadSnapshot
			}
		case PhaseWaiting:
			l := ladderByID[c.Ladder]
			if l == nil {
				return ErrBadSnapshot
			}
			if c.WaitOrder < 1 {
				return ErrBadSnapshot
			}
			queued := false
			for _, id := range l.WaitQueue {
				if id == c.ID {
					queued = true
					break
				}
			}
			if !queued {
				return ErrBadSnapshot
			}
		case PhaseClimbing, PhaseTopWait, PhaseMantle:
			l := ladderByID[c.Ladder]
			if l == nil {
				return ErrBadSnapshot
			}
			height := l.TopY - l.BottomY
			if c.Progress < 0 || c.Progress > height {
				return ErrBadSnapshot
			}
			if c.X != l.CenterX || c.Y != l.BottomY+c.Progress {
				return ErrBadSnapshot
			}
			occupied[l.ID]++
			if c.Phase == PhaseMantle {
				mantling[l.ID]++
			}
		}
	}

	for id, l := range ladderByID {
		for _, queueID := range l.WaitQueue {
			c := climberByID[queueID]
			if c == nil || c.Phase != PhaseWaiting || c.Ladder != id {
				return ErrBadSnapshot
			}
		}
		if occupied[id] != l.Used {
			return ErrBadSnapshot
		}
		if l.ExitClaimed && mantling[id] == 0 {
			return ErrBadSnapshot
		}
	}
	return nil
}
