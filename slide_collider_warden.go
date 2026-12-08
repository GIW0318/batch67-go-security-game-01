package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while starting slides, stepping them, cancelling them and
// moving snapshots between wards.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrFrameRegression = errors.New("frame regression")
	ErrNotSprinting    = errors.New("not sprinting")
	ErrTooSlow         = errors.New("speed below slide entry threshold")
	ErrSlideActive     = errors.New("slide already active")
	ErrNotSliding      = errors.New("not sliding")
	ErrStunned         = errors.New("stunned")
	ErrNotAirborne     = errors.New("not airborne")
	ErrLowCeiling      = errors.New("standing clearance too low")
	ErrBadSnapshot     = errors.New("bad slide snapshot")
)

// SlidePhase is the phase of the slide session.
type SlidePhase int

const (
	// PhaseStanding is the upright locomotion phase.
	PhaseStanding SlidePhase = iota
	// PhaseSliding is an active slide with a lowered collider.
	PhaseSliding
	// PhaseStunned is a forced low-collider hold after a hit.
	PhaseStunned
	// PhaseAirborne follows a slide jump until landing.
	PhaseAirborne
)

// String renders the slide phase for diagnostics.
func (p SlidePhase) String() string {
	switch p {
	case PhaseStanding:
		return "standing"
	case PhaseSliding:
		return "sliding"
	case PhaseStunned:
		return "stunned"
	case PhaseAirborne:
		return "airborne"
	default:
		return "unknown"
	}
}

// Collider is the body volume used for collision resolution.
type Collider struct {
	Height  int
	Width   int
	Lowered bool
}

// SlideConfig carries the frame bounds, speed thresholds and collider heights
// of one slide warden.
type SlideConfig struct {
	StandingHeight   int
	SlideHeight      int
	SlideWidth       int
	EntrySpeed       int
	Friction         int
	SlopeGain        int
	MaxSlopeGain     int
	EndSpeed         int
	MaxSlideFrames   int
	MinStandHeadroom int
	JumpSpeed        int
	MaxSlopeDegrees  int
}

// SlideRequest is one slide start submission at one logical frame.
type SlideRequest struct {
	Frame     int
	Speed     int
	Sprinting bool
}

// SlideTick is one logical frame of slide motion.
type SlideTick struct {
	SlopeDegrees int
	Headroom     int
}

// HitEvent is one incoming hit that may force the slide to end.
type HitEvent struct {
	HitID      string
	Frame      int
	StunFrames int
}

// SlideResult reports an accepted slide start.
type SlideResult struct {
	StartFrame     int
	Speed          int
	ColliderHeight int
	MaxFrames      int
}

// SlideReport reports the outcome of one slide tick.
type SlideReport struct {
	Frame          int
	Speed          int
	SlopeDegrees   int
	Delta          int
	ColliderHeight int
	Phase          SlidePhase
	StandAttempted bool
	Stood          bool
}

// JumpResult reports a slide jump.
type JumpResult struct {
	Frame           int
	HorizontalSpeed int
	VerticalSpeed   int
	Phase           SlidePhase
}

// HitReport reports a hit resolved during a slide.
type HitReport struct {
	HitID          string
	Frame          int
	StunUntil      int
	ColliderHeight int
	Phase          SlidePhase
}

// SlideStats reports cumulative counters plus the current slide values.
type SlideStats struct {
	Slides         int
	Ticks          int
	StandAttempts  int
	BlockedStands  int
	Jumps          int
	Hits           int
	ForcedStuns    int
	Frame          int
	Speed          int
	ColliderHeight int
	Phase          SlidePhase
}

// SlideColliderWarden owns slide admission, collider swapping, speed decay and
// headroom gated standing.
type SlideColliderWarden struct {
	mu     sync.Mutex
	cfg    SlideConfig
	frame  int
	phase  SlidePhase
	speed  int
	height int
	width  int

	slideStart   int
	slideFrames  int
	stunLeft     int
	lastHeadroom int
	blocked      bool

	slides        int
	ticks         int
	standAttempts int
	blockedStands int
	jumps         int
	hits          int
	forcedStuns   int
}

// NewSlideColliderWarden builds a warden with the given bounds.
func NewSlideColliderWarden(cfg SlideConfig) *SlideColliderWarden {
	return &SlideColliderWarden{cfg: cfg}
}

// Config returns the bounds the warden was built with.
func (w *SlideColliderWarden) Config() SlideConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Frame returns the current logical frame.
func (w *SlideColliderWarden) Frame() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.frame
}

// Phase returns the current slide phase.
func (w *SlideColliderWarden) Phase() SlidePhase {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.phase
}

// Speed returns the current horizontal speed.
func (w *SlideColliderWarden) Speed() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.speed
}

// Collider returns the current body volume.
func (w *SlideColliderWarden) Collider() Collider {
	w.mu.Lock()
	defer w.mu.Unlock()
	return Collider{Height: w.height, Width: w.width, Lowered: w.height == w.cfg.SlideHeight}
}

// BeginSlide adjudicates one slide start at its submission frame.
func (w *SlideColliderWarden) BeginSlide(req SlideRequest) (SlideResult, error) {
	return SlideResult{}, errNotImplemented
}

// Tick advances the slide by one logical frame under one slope and headroom.
func (w *SlideColliderWarden) Tick(tick SlideTick) (SlideReport, error) {
	return SlideReport{}, errNotImplemented
}

// Jump cancels an active slide and leaves the ground with the current speed.
func (w *SlideColliderWarden) Jump() (JumpResult, error) {
	return JumpResult{}, errNotImplemented
}

// ApplyHit resolves one incoming hit against the active slide.
func (w *SlideColliderWarden) ApplyHit(hit HitEvent) (HitReport, error) {
	return HitReport{}, errNotImplemented
}

// Land ends the airborne phase at the supplied horizontal speed.
func (w *SlideColliderWarden) Land(speed int) error {
	return errNotImplemented
}

// Snapshot exports the full warden state.
func (w *SlideColliderWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full warden state from a snapshot.
func (w *SlideColliderWarden) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports cumulative counters plus current slide values.
func (w *SlideColliderWarden) Stats() SlideStats {
	return SlideStats{}
}
