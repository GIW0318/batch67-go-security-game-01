package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while buffering jump intents, adjudicating ledge grace and
// moving snapshots across worlds.
var (
	ErrInvalidRequest  = errors.New("invalid jump request")
	ErrFrameRegression = errors.New("frame regression")
	ErrJumpForbidden   = errors.New("jump forbidden in current state")
	ErrAirJumpLimit    = errors.New("air jump limit reached")
	ErrAlreadyAirborne = errors.New("already airborne")
	ErrAlreadyGrounded = errors.New("already grounded")
	ErrBadSnapshot     = errors.New("bad jump snapshot")
)

// JumpState is the motion phase of the tracked character.
type JumpState int

const (
	JumpGrounded JumpState = iota
	JumpRising
	JumpFalling
	JumpStunned
	JumpClimbing
)

// String renders the motion phase for diagnostics.
func (s JumpState) String() string {
	switch s {
	case JumpGrounded:
		return "grounded"
	case JumpRising:
		return "rising"
	case JumpFalling:
		return "falling"
	case JumpStunned:
		return "stunned"
	case JumpClimbing:
		return "climbing"
	default:
		return "unknown"
	}
}

// DepartCause explains why the character left the ground.
type DepartCause int

const (
	DepartWalkOff DepartCause = iota
	DepartKnockback
	DepartPlatformLost
)

// JumpConfig carries the frame bounds, impulses and cut ratios of one buffer.
type JumpConfig struct {
	GravityPerFrame int
	JumpImpulse     int
	AirJumpImpulse  int
	BufferFrames    int
	CoyoteFrames    int
	MaxAirJumps     int
	CutPercent      int
	RiseCutFrames   int
	MaxFallSpeed    int
}

// JumpRequest is one jump submission at one logical frame.
type JumpRequest struct {
	RequestID string
	Frame     int
}

// JumpResult reports how a submission was adjudicated.
type JumpResult struct {
	RequestID       string
	Frame           int
	Jumped          bool
	Buffered        bool
	Impulse         int
	BufferRemaining int
	CoyoteRemaining int
	AirJumpsLeft    int
}

// AirJumpResult reports one accepted air jump.
type AirJumpResult struct {
	Frame        int
	Impulse      int
	Velocity     int
	AirJumpsLeft int
}

// Pose is the observable motion state at the current frame.
type Pose struct {
	Frame           int
	State           JumpState
	Altitude        int
	Velocity        int
	Grounded        bool
	BufferRemaining int
	CoyoteRemaining int
	AirJumpsLeft    int
}

// JumpStats reports cumulative counters.
type JumpStats struct {
	Requests int
	Jumped   int
	Buffered int
	AirJumps int
	Cuts     int
	Rejected int
	Landings int
}

// JumpIntentBuffer owns the jump buffer, ledge grace window, variable-height
// cut and air jump counter of one character.
type JumpIntentBuffer struct {
	cfg            JumpConfig
	frame          int
	state          JumpState
	altitude       int
	velocity       int
	grounded       bool
	stunned        bool
	climbing       bool
	bufferDeadline int
	coyoteDeadline int
	airJumpsUsed   int
	takeoffFrame   int
	cutUsed        bool
	stats          JumpStats
}

// NewJumpIntentBuffer builds a buffer standing on the ground with empty
// windows and a full air jump budget.
func NewJumpIntentBuffer(cfg JumpConfig) *JumpIntentBuffer {
	return &JumpIntentBuffer{cfg: cfg, state: JumpGrounded, grounded: true}
}

// Config returns the bounds the buffer was built with.
func (j *JumpIntentBuffer) Config() JumpConfig {
	return j.cfg
}

// Frame returns the current logical frame.
func (j *JumpIntentBuffer) Frame() int {
	return j.frame
}

// State returns the current motion phase.
func (j *JumpIntentBuffer) State() JumpState {
	return j.state
}

// Altitude returns the height above the ground plane.
func (j *JumpIntentBuffer) Altitude() int {
	return j.altitude
}

// Velocity returns the vertical velocity, positive upwards.
func (j *JumpIntentBuffer) Velocity() int {
	return j.velocity
}

// Grounded reports whether the character is standing.
func (j *JumpIntentBuffer) Grounded() bool {
	return j.grounded
}

// BufferRemaining returns the frames left in the input buffer.
func (j *JumpIntentBuffer) BufferRemaining() int {
	if j.bufferDeadline > j.frame {
		return j.bufferDeadline - j.frame
	}
	return 0
}

// CoyoteRemaining returns the frames left in the ledge grace window.
func (j *JumpIntentBuffer) CoyoteRemaining() int {
	if j.coyoteDeadline > j.frame {
		return j.coyoteDeadline - j.frame
	}
	return 0
}

// AirJumpsLeft returns the remaining air jump count.
func (j *JumpIntentBuffer) AirJumpsLeft() int {
	left := j.cfg.MaxAirJumps - j.airJumpsUsed
	if left < 0 {
		return 0
	}
	return left
}

// Stats reports cumulative counters.
func (j *JumpIntentBuffer) Stats() JumpStats {
	return j.stats
}

// Pose reports the observable motion state at the current frame.
func (j *JumpIntentBuffer) Pose() Pose {
	return Pose{
		Frame:           j.frame,
		State:           j.state,
		Altitude:        j.altitude,
		Velocity:        j.velocity,
		Grounded:        j.grounded,
		BufferRemaining: j.BufferRemaining(),
		CoyoteRemaining: j.CoyoteRemaining(),
		AirJumpsLeft:    j.AirJumpsLeft(),
	}
}

// AdvanceTo moves the logical frame forward and integrates motion.
func (j *JumpIntentBuffer) AdvanceTo(frame int) error {
	return errNotImplemented
}

// SubmitJump writes one jump request into the buffer and adjudicates it.
func (j *JumpIntentBuffer) SubmitJump(req JumpRequest) (JumpResult, error) {
	return JumpResult{}, errNotImplemented
}

// AirJump executes one counted air jump.
func (j *JumpIntentBuffer) AirJump(frame int) (AirJumpResult, error) {
	return AirJumpResult{}, errNotImplemented
}

// ReleaseJump cuts the rising velocity when the release lands in the cut
// window.
func (j *JumpIntentBuffer) ReleaseJump(frame int) (bool, error) {
	return false, errNotImplemented
}

// SetStunned toggles the stunned state.
func (j *JumpIntentBuffer) SetStunned(stunned bool) error {
	return errNotImplemented
}

// SetClimbing toggles the climbing state.
func (j *JumpIntentBuffer) SetClimbing(climbing bool) error {
	return errNotImplemented
}

// LeaveGround marks the character as airborne from the given departure cause
// and edge altitude.
func (j *JumpIntentBuffer) LeaveGround(cause DepartCause, altitude int) error {
	return errNotImplemented
}

// Snapshot exports the full buffer state.
func (j *JumpIntentBuffer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full buffer state from a snapshot.
func (j *JumpIntentBuffer) Restore(data []byte) error {
	return errNotImplemented
}
