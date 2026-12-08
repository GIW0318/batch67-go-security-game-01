package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering walls, adjudicating wall kicks and moving
// snapshots between arbiters.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrFrameRegression = errors.New("frame regression")
	ErrGrounded        = errors.New("player is grounded")
	ErrAlreadyAirborne = errors.New("already airborne")
	ErrAlreadyGrounded = errors.New("already grounded")
	ErrUnknownWall     = errors.New("unknown wall")
	ErrDuplicateWall   = errors.New("duplicate wall")
	ErrNormalMismatch  = errors.New("normal does not match registered wall")
	ErrOutOfRange      = errors.New("wall contact out of range")
	ErrNoApproach      = errors.New("input does not point at the wall")
	ErrWallLocked      = errors.New("wall is locked")
	ErrWallExhausted   = errors.New("wall kick budget exhausted")
	ErrFrameBudget     = errors.New("frame kick budget exhausted")
	ErrBadSnapshot     = errors.New("bad wall kick snapshot")
)

// WallSpec is one registered wall contact surface.
type WallSpec struct {
	ID      string
	PosX    int
	NormalX int
}

// WallState reports the per-wall accounting of one wall.
type WallState struct {
	ID            string
	PosX          int
	NormalX       int
	Used          int
	Remaining     int
	LockUntil     int
	LockRemaining int
}

// KickRequest is one wall kick submission at one logical frame.
type KickRequest struct {
	Frame    int
	WallID   string
	NormalX  int
	Distance int
	InputX   int
}

// KickResult reports an accepted wall kick.
type KickResult struct {
	WallID    string
	Frame     int
	ImpulseX  int
	ImpulseY  int
	Used      int
	Remaining int
	LockUntil int
}

// WallStats reports cumulative counters plus the current air state.
type WallStats struct {
	Kicks        int
	Rejected     int
	Landings     int
	Alternations int
	Exhaustions  int
	Frame        int
	Airborne     bool
}

// WallKickArbiter owns wall registration, per-wall kick counts, wall groups and
// lock windows.
type WallKickArbiter struct {
	mu sync.Mutex

	cfg      WallConfig
	frame    int
	airborne bool

	walls        map[string]WallSpec
	used         map[string]int
	locks        map[string]int
	kicksInFrame map[int]int
	lastWall     string
	lastUsed     int

	kicks        int
	rejected     int
	landings     int
	alternations int
	exhaustions  int
}

// WallConfig carries the kick budget, lock window and wall grouping bounds.
type WallConfig struct {
	MaxSameWall      int
	WallLockFrames   int
	GapThreshold     int
	KickImpulse      int
	UpImpulse        int
	ContactRange     int
	MaxKicksPerFrame int
}

// NewWallKickArbiter builds an arbiter with the given bounds.
func NewWallKickArbiter(cfg WallConfig) *WallKickArbiter {
	return &WallKickArbiter{cfg: cfg}
}

// Config returns the bounds the arbiter was built with.
func (a *WallKickArbiter) Config() WallConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Frame returns the current logical frame.
func (a *WallKickArbiter) Frame() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.frame
}

// Airborne reports whether the player is currently airborne.
func (a *WallKickArbiter) Airborne() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.airborne
}

// SetAirborne switches the air state and clears wall accounting on landing.
func (a *WallKickArbiter) SetAirborne(airborne bool, frame int) error {
	return errNotImplemented
}

// RegisterWall registers one wall surface.
func (a *WallKickArbiter) RegisterWall(spec WallSpec) error {
	return errNotImplemented
}

// WallState returns the accounting of one wall at the current frame.
func (a *WallKickArbiter) WallState(id string) (WallState, bool) {
	return WallState{}, false
}

// WallStates returns all registered walls ordered by identifier.
func (a *WallKickArbiter) WallStates() []WallState {
	return nil
}

// Kick adjudicates one wall kick at its submission frame.
func (a *WallKickArbiter) Kick(req KickRequest) (KickResult, error) {
	return KickResult{}, errNotImplemented
}

// LockRemaining reports how many frames of lock remain on one wall.
func (a *WallKickArbiter) LockRemaining(wallID string, frame int) int {
	return 0
}

// Snapshot exports the full arbiter state.
func (a *WallKickArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full arbiter state from a snapshot.
func (a *WallKickArbiter) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports cumulative counters plus the current air state.
func (a *WallKickArbiter) Stats() WallStats {
	return WallStats{}
}
