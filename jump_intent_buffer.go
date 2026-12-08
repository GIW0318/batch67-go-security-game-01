package task

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
)

var (
	ErrInvalidRequest  = errors.New("invalid jump request")
	ErrFrameRegression = errors.New("frame regression")
	ErrJumpForbidden   = errors.New("jump forbidden in current state")
	ErrAirJumpLimit    = errors.New("air jump limit reached")
	ErrAlreadyAirborne = errors.New("already airborne")
	ErrAlreadyGrounded = errors.New("already grounded")
	ErrBadSnapshot     = errors.New("bad jump snapshot")
)

type JumpState int

const (
	JumpGrounded JumpState = iota
	JumpRising
	JumpFalling
	JumpStunned
	JumpClimbing
)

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

type DepartCause int

const (
	DepartWalkOff DepartCause = iota
	DepartKnockback
	DepartPlatformLost
)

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

type JumpRequest struct {
	RequestID string
	Frame     int
}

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

type AirJumpResult struct {
	Frame        int
	Impulse      int
	Velocity     int
	AirJumpsLeft int
}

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

type JumpStats struct {
	Requests int
	Jumped   int
	Buffered int
	AirJumps int
	Cuts     int
	Rejected int
	Landings int
}

const (
	jumpSnapshotMagic   = "gsb-jump-intent-buffer"
	jumpSnapshotVersion = 1
)

type jumpSnapshot struct {
	Magic           string     `json:"magic"`
	Version         int        `json:"version"`
	Config          JumpConfig `json:"config"`
	Frame           int        `json:"frame"`
	State           JumpState  `json:"state"`
	Altitude        int        `json:"altitude"`
	Velocity        int        `json:"velocity"`
	Grounded        bool       `json:"grounded"`
	Stunned         bool       `json:"stunned"`
	Climbing        bool       `json:"climbing"`
	BufferDeadline  int        `json:"buffer_deadline"`
	CoyoteDeadline  int        `json:"coyote_deadline"`
	AirJumpsUsed    int        `json:"air_jumps_used"`
	TakeoffFrame    int        `json:"takeoff_frame"`
	CutUsed         bool       `json:"cut_used"`
	BufferRequestID string     `json:"buffer_request_id"`
	Stats           JumpStats  `json:"stats"`
}

type JumpIntentBuffer struct {
	mu sync.Mutex

	cfg             JumpConfig
	frame           int
	state           JumpState
	altitude        int
	velocity        int
	grounded        bool
	stunned         bool
	climbing        bool
	bufferDeadline  int
	coyoteDeadline  int
	airJumpsUsed    int
	takeoffFrame    int
	cutUsed         bool
	bufferRequestID string
	stats           JumpStats
}

func NewJumpIntentBuffer(cfg JumpConfig) *JumpIntentBuffer {
	return &JumpIntentBuffer{cfg: cfg, state: JumpGrounded, grounded: true}
}

func (j *JumpIntentBuffer) Config() JumpConfig {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cfg
}

func (j *JumpIntentBuffer) Frame() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.frame
}

func (j *JumpIntentBuffer) State() JumpState {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state
}

func (j *JumpIntentBuffer) Altitude() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.altitude
}

func (j *JumpIntentBuffer) Velocity() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.velocity
}

func (j *JumpIntentBuffer) Grounded() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.grounded
}

func (j *JumpIntentBuffer) BufferRemaining() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.bufferRemainingLocked()
}

func (j *JumpIntentBuffer) CoyoteRemaining() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.coyoteRemainingLocked()
}

func (j *JumpIntentBuffer) AirJumpsLeft() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.airJumpsLeftLocked()
}

func (j *JumpIntentBuffer) Stats() JumpStats {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.stats
}

func (j *JumpIntentBuffer) Pose() Pose {
	j.mu.Lock()
	defer j.mu.Unlock()
	return Pose{
		Frame:           j.frame,
		State:           j.state,
		Altitude:        j.altitude,
		Velocity:        j.velocity,
		Grounded:        j.grounded,
		BufferRemaining: j.bufferRemainingLocked(),
		CoyoteRemaining: j.coyoteRemainingLocked(),
		AirJumpsLeft:    j.airJumpsLeftLocked(),
	}
}

func (j *JumpIntentBuffer) bufferRemainingLocked() int {
	if j.bufferDeadline > j.frame {
		return j.bufferDeadline - j.frame
	}
	return 0
}

func (j *JumpIntentBuffer) coyoteRemainingLocked() int {
	if j.coyoteDeadline > j.frame {
		return j.coyoteDeadline - j.frame
	}
	return 0
}

func (j *JumpIntentBuffer) airJumpsLeftLocked() int {
	left := j.cfg.MaxAirJumps - j.airJumpsUsed
	if left < 0 {
		return 0
	}
	return left
}

func (j *JumpIntentBuffer) motionStateLocked() JumpState {
	if j.climbing {
		return JumpClimbing
	}
	if j.stunned {
		return JumpStunned
	}
	if j.grounded {
		return JumpGrounded
	}
	if j.velocity > 0 {
		return JumpRising
	}
	return JumpFalling
}

func (j *JumpIntentBuffer) clearBufferLocked() {
	j.bufferDeadline = 0
	j.bufferRequestID = ""
}

func deadlineForFrame(frame, window int) int {
	if window <= 0 {
		return frame
	}
	if window > math.MaxInt-frame {
		return math.MaxInt
	}
	return frame + window
}

func (j *JumpIntentBuffer) AdvanceTo(frame int) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	if frame < 0 {
		return ErrInvalidRequest
	}
	if frame < j.frame {
		return ErrFrameRegression
	}

	for j.frame < frame {
		j.frame++
		j.stepFrameLocked()
	}
	return nil
}

func (j *JumpIntentBuffer) stepFrameLocked() {
	if j.bufferDeadline != 0 && j.bufferDeadline <= j.frame {
		j.clearBufferLocked()
	}
	if j.coyoteDeadline != 0 && j.coyoteDeadline <= j.frame {
		j.coyoteDeadline = 0
	}

	if j.grounded {
		j.altitude = 0
		j.velocity = 0
		j.state = j.motionStateLocked()
		return
	}

	gravity := j.cfg.GravityPerFrame
	if gravity < 0 {
		gravity = 0
	}
	j.velocity -= gravity
	if j.cfg.MaxFallSpeed > 0 && j.velocity < -j.cfg.MaxFallSpeed {
		j.velocity = -j.cfg.MaxFallSpeed
	}
	j.altitude += j.velocity

	if j.altitude <= 0 {
		j.altitude = 0
		j.landLocked()
	}
	j.state = j.motionStateLocked()
}

func (j *JumpIntentBuffer) landLocked() {
	if j.grounded {
		return
	}

	j.grounded = true
	j.velocity = 0
	j.stats.Landings++
	j.airJumpsUsed = 0
	j.coyoteDeadline = 0

	if !j.stunned && !j.climbing && j.bufferRemainingLocked() > 0 {
		j.clearBufferLocked()
		j.startGroundJumpLocked(j.frame)
		return
	}
	j.clearBufferLocked()
}

func (j *JumpIntentBuffer) startGroundJumpLocked(frame int) {
	j.clearBufferLocked()
	j.coyoteDeadline = 0
	j.grounded = false
	j.state = JumpRising
	j.velocity = j.cfg.JumpImpulse
	j.takeoffFrame = frame
	j.cutUsed = false
	j.airJumpsUsed = 0
	j.stats.Jumped++
}

func (j *JumpIntentBuffer) adjudicationResultLocked(req JumpRequest, jumped, buffered bool, impulse int) JumpResult {
	return JumpResult{
		RequestID:       req.RequestID,
		Frame:           req.Frame,
		Jumped:          jumped,
		Buffered:        buffered,
		Impulse:         impulse,
		BufferRemaining: j.bufferRemainingLocked(),
		CoyoteRemaining: j.coyoteRemainingLocked(),
		AirJumpsLeft:    j.airJumpsLeftLocked(),
	}
}

func (j *JumpIntentBuffer) SubmitJump(req JumpRequest) (JumpResult, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.stats.Requests++
	fallback := j.adjudicationResultLocked(req, false, false, 0)

	if strings.TrimSpace(req.RequestID) == "" {
		j.stats.Rejected++
		return fallback, ErrInvalidRequest
	}
	if req.Frame < 0 {
		j.stats.Rejected++
		return fallback, ErrInvalidRequest
	}
	if req.Frame < j.frame {
		j.stats.Rejected++
		return fallback, ErrFrameRegression
	}
	if j.stunned || j.climbing {
		j.stats.Rejected++
		return fallback, ErrJumpForbidden
	}

	if j.grounded {
		j.startGroundJumpLocked(req.Frame)
		return j.adjudicationResultLocked(req, true, false, j.cfg.JumpImpulse), nil
	}

	if j.coyoteRemainingLocked() > 0 {
		j.startGroundJumpLocked(req.Frame)
		return j.adjudicationResultLocked(req, true, false, j.cfg.JumpImpulse), nil
	}

	if j.cfg.BufferFrames <= 0 {
		j.stats.Rejected++
		return fallback, ErrJumpForbidden
	}

	j.bufferDeadline = deadlineForFrame(req.Frame, j.cfg.BufferFrames)
	j.bufferRequestID = req.RequestID
	j.stats.Buffered++
	return j.adjudicationResultLocked(req, false, true, 0), nil
}

func (j *JumpIntentBuffer) AirJump(frame int) (AirJumpResult, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	if frame < 0 {
		j.stats.Rejected++
		return AirJumpResult{Frame: frame}, ErrInvalidRequest
	}
	if frame < j.frame {
		j.stats.Rejected++
		return AirJumpResult{Frame: frame}, ErrFrameRegression
	}
	if j.stunned || j.climbing {
		j.stats.Rejected++
		return AirJumpResult{Frame: frame}, ErrJumpForbidden
	}
	if j.grounded {
		j.stats.Rejected++
		return AirJumpResult{Frame: frame}, ErrAlreadyGrounded
	}

	maxAirJumps := j.cfg.MaxAirJumps
	if maxAirJumps < 0 {
		maxAirJumps = 0
	}
	if j.airJumpsUsed >= maxAirJumps {
		j.stats.Rejected++
		return AirJumpResult{Frame: frame, AirJumpsLeft: j.airJumpsLeftLocked()}, ErrAirJumpLimit
	}

	j.airJumpsUsed++
	j.velocity = j.cfg.AirJumpImpulse
	j.state = JumpRising
	j.takeoffFrame = frame
	j.cutUsed = false
	j.stats.AirJumps++

	return AirJumpResult{
		Frame:        frame,
		Impulse:      j.cfg.AirJumpImpulse,
		Velocity:     j.velocity,
		AirJumpsLeft: j.airJumpsLeftLocked(),
	}, nil
}

func (j *JumpIntentBuffer) ReleaseJump(frame int) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	if frame < 0 {
		j.stats.Rejected++
		return false, ErrInvalidRequest
	}
	if frame < j.frame {
		j.stats.Rejected++
		return false, ErrFrameRegression
	}
	if j.stunned || j.climbing || j.cutUsed || j.state != JumpRising || j.velocity <= 0 {
		return false, nil
	}

	cutWindow := j.cfg.RiseCutFrames
	if cutWindow < 0 {
		cutWindow = 0
	}
	age := frame - j.takeoffFrame
	if age < 0 || age > cutWindow {
		return false, nil
	}

	cutPercent := j.cfg.CutPercent
	if cutPercent < 0 {
		cutPercent = 0
	}
	if cutPercent > 100 {
		cutPercent = 100
	}
	j.velocity = j.velocity * cutPercent / 100
	j.cutUsed = true
	j.stats.Cuts++
	return true, nil
}

func (j *JumpIntentBuffer) SetStunned(stunned bool) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.stunned = stunned
	if stunned {
		j.state = JumpStunned
		j.clearBufferLocked()
	} else {
		j.state = j.motionStateLocked()
	}
	return nil
}

func (j *JumpIntentBuffer) SetClimbing(climbing bool) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.climbing = climbing
	if climbing {
		j.state = JumpClimbing
		j.clearBufferLocked()
	} else {
		j.state = j.motionStateLocked()
	}
	return nil
}

func (j *JumpIntentBuffer) LeaveGround(cause DepartCause, altitude int) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	if !j.grounded {
		j.stats.Rejected++
		return ErrAlreadyAirborne
	}

	_ = cause
	j.grounded = false
	j.altitude = altitude
	j.velocity = 0
	j.state = JumpFalling
	j.cutUsed = false
	j.clearBufferLocked()
	j.coyoteDeadline = deadlineForFrame(j.frame, j.cfg.CoyoteFrames)
	return nil
}

func (j *JumpIntentBuffer) Snapshot() ([]byte, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	snapshot := jumpSnapshot{
		Magic:           jumpSnapshotMagic,
		Version:         jumpSnapshotVersion,
		Config:          j.cfg,
		Frame:           j.frame,
		State:           j.state,
		Altitude:        j.altitude,
		Velocity:        j.velocity,
		Grounded:        j.grounded,
		Stunned:         j.stunned,
		Climbing:        j.climbing,
		BufferDeadline:  j.bufferDeadline,
		CoyoteDeadline:  j.coyoteDeadline,
		AirJumpsUsed:    j.airJumpsUsed,
		TakeoffFrame:    j.takeoffFrame,
		CutUsed:         j.cutUsed,
		BufferRequestID: j.bufferRequestID,
		Stats:           j.stats,
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

func (j *JumpIntentBuffer) Restore(data []byte) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot jumpSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Magic != jumpSnapshotMagic || snapshot.Version != jumpSnapshotVersion {
		return ErrBadSnapshot
	}
	if !validJumpSnapshot(snapshot) {
		return ErrBadSnapshot
	}

	j.cfg = snapshot.Config
	j.frame = snapshot.Frame
	j.state = snapshot.State
	j.altitude = snapshot.Altitude
	j.velocity = snapshot.Velocity
	j.grounded = snapshot.Grounded
	j.stunned = snapshot.Stunned
	j.climbing = snapshot.Climbing
	j.bufferDeadline = snapshot.BufferDeadline
	j.coyoteDeadline = snapshot.CoyoteDeadline
	j.airJumpsUsed = snapshot.AirJumpsUsed
	j.takeoffFrame = snapshot.TakeoffFrame
	j.cutUsed = snapshot.CutUsed
	j.bufferRequestID = snapshot.BufferRequestID
	j.stats = snapshot.Stats
	return nil
}

func validJumpSnapshot(snapshot jumpSnapshot) bool {
	if snapshot.Frame < 0 || snapshot.State < JumpGrounded || snapshot.State > JumpClimbing {
		return false
	}
	if snapshot.BufferDeadline < 0 || snapshot.CoyoteDeadline < 0 || snapshot.TakeoffFrame < 0 {
		return false
	}
	if snapshot.AirJumpsUsed < 0 || snapshot.Stats.Requests < 0 || snapshot.Stats.Jumped < 0 ||
		snapshot.Stats.Buffered < 0 || snapshot.Stats.AirJumps < 0 || snapshot.Stats.Cuts < 0 ||
		snapshot.Stats.Rejected < 0 || snapshot.Stats.Landings < 0 {
		return false
	}
	if snapshot.Config.MaxAirJumps >= 0 && snapshot.AirJumpsUsed > snapshot.Config.MaxAirJumps {
		return false
	}
	return true
}
