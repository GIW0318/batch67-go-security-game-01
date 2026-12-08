package task

import "errors"

var errNotImplemented = errors.New("not implemented")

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
	return a.cfg
}

// Frame returns the current logical frame.
func (a *LadderClimbArbiter) Frame() int {
	return a.frame
}

// AdvanceTo moves the logical frame forward, completes mantles and expires top
// waits.
func (a *LadderClimbArbiter) AdvanceTo(frame int) error {
	return errNotImplemented
}

// AddLadder registers one ladder segment with its quota.
func (a *LadderClimbArbiter) AddLadder(spec LadderSpec) error {
	return errNotImplemented
}

// AddEntity registers one tracked entity.
func (a *LadderClimbArbiter) AddEntity(id string, x, y int) error {
	return errNotImplemented
}

// Enter snaps an entity to the ladder centre and claims a quota slot.
func (a *LadderClimbArbiter) Enter(entityID, ladderID string) (ClimbState, error) {
	return ClimbState{}, errNotImplemented
}

// Climb advances the segment progress in the requested direction.
func (a *LadderClimbArbiter) Climb(entityID string, direction, distance int) (ClimbState, error) {
	return ClimbState{}, errNotImplemented
}

// Leave removes an entity from a ladder, keeping its vertical velocity.
func (a *LadderClimbArbiter) Leave(entityID string, verticalVelocity int) (ClimbState, error) {
	return ClimbState{}, errNotImplemented
}

// SetExitClearance marks whether the ladder top has standing space.
func (a *LadderClimbArbiter) SetExitClearance(ladderID string, clear bool) (LadderState, error) {
	return LadderState{}, errNotImplemented
}

// Entity returns one tracked entity.
func (a *LadderClimbArbiter) Entity(id string) (ClimbState, error) {
	return ClimbState{}, errNotImplemented
}

// Ladder returns one registered ladder.
func (a *LadderClimbArbiter) Ladder(id string) (LadderState, error) {
	return LadderState{}, errNotImplemented
}

// QuotaUsed returns how many slots a ladder currently holds.
func (a *LadderClimbArbiter) QuotaUsed(ladderID string) (int, error) {
	return 0, errNotImplemented
}

// Waiters lists the entities waiting for a ladder in arrival order.
func (a *LadderClimbArbiter) Waiters(ladderID string) ([]string, error) {
	return nil, errNotImplemented
}

// Stats reports cumulative counters.
func (a *LadderClimbArbiter) Stats() ClimbStats {
	return a.stats
}

// Snapshot exports the full arbiter state.
func (a *LadderClimbArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full arbiter state from a snapshot.
func (a *LadderClimbArbiter) Restore(data []byte) error {
	return errNotImplemented
}
