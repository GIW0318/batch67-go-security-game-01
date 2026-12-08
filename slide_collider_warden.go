package task

import (
	"encoding/json"
	"errors"
	"sync"
)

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

// snapshotVersion tags the on-disk snapshot layout.
const snapshotVersion = 1

// slideSnapshot is the serializable absolute state of one warden.
type slideSnapshot struct {
	Version       int         `json:"version"`
	Config        SlideConfig `json:"config"`
	Frame         int         `json:"frame"`
	Phase         SlidePhase  `json:"phase"`
	Speed         int         `json:"speed"`
	Height        int         `json:"height"`
	Width         int         `json:"width"`
	SlideStart    int         `json:"slideStart"`
	SlideFrames   int         `json:"slideFrames"`
	StunLeft      int         `json:"stunLeft"`
	LastHeadroom  int         `json:"lastHeadroom"`
	Blocked       bool        `json:"blocked"`
	Slides        int         `json:"slides"`
	Ticks         int         `json:"ticks"`
	StandAttempts int         `json:"standAttempts"`
	BlockedStands int         `json:"blockedStands"`
	Jumps         int         `json:"jumps"`
	Hits          int         `json:"hits"`
	ForcedStuns   int         `json:"forcedStuns"`
}

// NewSlideColliderWarden builds a warden with the given bounds.
func NewSlideColliderWarden(cfg SlideConfig) *SlideColliderWarden {
	return &SlideColliderWarden{cfg: cfg, height: cfg.StandingHeight, width: cfg.SlideWidth}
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
	w.mu.Lock()
	defer w.mu.Unlock()
	if req.Frame < 0 || req.Speed < 0 {
		return SlideResult{}, ErrInvalidRequest
	}
	if req.Frame < w.frame {
		return SlideResult{}, ErrFrameRegression
	}
	if w.phase != PhaseStanding {
		return SlideResult{}, ErrSlideActive
	}
	if !req.Sprinting {
		return SlideResult{}, ErrNotSprinting
	}
	if req.Speed < w.cfg.EntrySpeed {
		return SlideResult{}, ErrTooSlow
	}
	w.frame = req.Frame
	w.phase = PhaseSliding
	w.speed = req.Speed
	w.height = w.cfg.SlideHeight
	w.width = w.cfg.SlideWidth
	w.slideStart = req.Frame
	w.slideFrames = 0
	w.stunLeft = 0
	w.blocked = false
	w.slides++
	return SlideResult{
		StartFrame:     req.Frame,
		Speed:          req.Speed,
		ColliderHeight: w.cfg.SlideHeight,
		MaxFrames:      w.cfg.MaxSlideFrames,
	}, nil
}

// Tick advances the slide by one logical frame under one slope and headroom.
func (w *SlideColliderWarden) Tick(tick SlideTick) (SlideReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.phase != PhaseSliding && w.phase != PhaseStunned {
		return SlideReport{}, ErrNotSliding
	}
	if tick.Headroom < 0 || tick.SlopeDegrees > w.cfg.MaxSlopeDegrees || tick.SlopeDegrees < -w.cfg.MaxSlopeDegrees {
		return SlideReport{}, ErrInvalidRequest
	}

	w.frame++
	w.ticks++
	w.slideFrames++
	w.lastHeadroom = tick.Headroom

	gain := tick.SlopeDegrees * w.cfg.SlopeGain
	if gain > w.cfg.MaxSlopeGain {
		gain = w.cfg.MaxSlopeGain
	}
	if gain < -w.cfg.MaxSlopeGain {
		gain = -w.cfg.MaxSlopeGain
	}
	delta := gain - w.cfg.Friction
	w.speed += delta
	if w.speed < 0 {
		w.speed = 0
	}

	report := SlideReport{
		Frame:        w.frame,
		Speed:        w.speed,
		SlopeDegrees: tick.SlopeDegrees,
		Delta:        delta,
	}

	if w.phase == PhaseStunned {
		w.stunLeft--
		if w.stunLeft <= 0 {
			w.attemptStand(tick.Headroom, &report)
		}
	} else if w.speed <= w.cfg.EndSpeed || w.slideFrames >= w.cfg.MaxSlideFrames {
		w.attemptStand(tick.Headroom, &report)
	}

	report.ColliderHeight = w.height
	report.Phase = w.phase
	return report, nil
}

// attemptStand tries to raise the collider; low headroom keeps the slide low.
// The caller must hold w.mu.
func (w *SlideColliderWarden) attemptStand(headroom int, report *SlideReport) {
	w.standAttempts++
	report.StandAttempted = true
	if headroom >= w.cfg.MinStandHeadroom {
		w.phase = PhaseStanding
		w.height = w.cfg.StandingHeight
		w.stunLeft = 0
		w.blocked = false
		report.Stood = true
		return
	}
	w.blockedStands++
	w.blocked = true
	if w.phase == PhaseStunned {
		// Stun expired under a low ceiling: stay low and resume sliding so
		// friction and future stand attempts keep running.
		w.phase = PhaseSliding
		w.stunLeft = 0
	}
}

// Jump cancels an active slide and leaves the ground with the current speed.
func (w *SlideColliderWarden) Jump() (JumpResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.phase == PhaseStunned {
		return JumpResult{}, ErrStunned
	}
	if w.phase != PhaseSliding {
		return JumpResult{}, ErrNotSliding
	}
	w.phase = PhaseAirborne
	w.height = w.cfg.StandingHeight
	w.jumps++
	return JumpResult{
		Frame:           w.frame,
		HorizontalSpeed: w.speed,
		VerticalSpeed:   w.cfg.JumpSpeed,
		Phase:           PhaseAirborne,
	}, nil
}

// ApplyHit resolves one incoming hit against the active slide.
func (w *SlideColliderWarden) ApplyHit(hit HitEvent) (HitReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if hit.Frame < 0 || hit.StunFrames < 0 {
		return HitReport{}, ErrInvalidRequest
	}
	if w.phase != PhaseSliding {
		return HitReport{}, ErrNotSliding
	}
	w.phase = PhaseStunned
	w.stunLeft = hit.StunFrames
	w.height = w.cfg.SlideHeight
	w.hits++
	w.forcedStuns++
	return HitReport{
		HitID:          hit.HitID,
		Frame:          w.frame,
		StunUntil:      w.frame + hit.StunFrames,
		ColliderHeight: w.cfg.SlideHeight,
		Phase:          PhaseStunned,
	}, nil
}

// Land ends the airborne phase at the supplied horizontal speed.
func (w *SlideColliderWarden) Land(speed int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.phase != PhaseAirborne {
		return ErrNotAirborne
	}
	if speed < 0 {
		return ErrInvalidRequest
	}
	w.phase = PhaseStanding
	w.height = w.cfg.StandingHeight
	w.speed = speed
	return nil
}

// Snapshot exports the full warden state.
func (w *SlideColliderWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	snap := slideSnapshot{
		Version:       snapshotVersion,
		Config:        w.cfg,
		Frame:         w.frame,
		Phase:         w.phase,
		Speed:         w.speed,
		Height:        w.height,
		Width:         w.width,
		SlideStart:    w.slideStart,
		SlideFrames:   w.slideFrames,
		StunLeft:      w.stunLeft,
		LastHeadroom:  w.lastHeadroom,
		Blocked:       w.blocked,
		Slides:        w.slides,
		Ticks:         w.ticks,
		StandAttempts: w.standAttempts,
		BlockedStands: w.blockedStands,
		Jumps:         w.jumps,
		Hits:          w.hits,
		ForcedStuns:   w.forcedStuns,
	}
	return json.Marshal(snap)
}

// Restore replaces the full warden state from a snapshot.
func (w *SlideColliderWarden) Restore(data []byte) error {
	var snap slideSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion ||
		snap.Frame < 0 || snap.Speed < 0 ||
		snap.Phase < PhaseStanding || snap.Phase > PhaseAirborne ||
		snap.Height <= 0 || snap.Width <= 0 ||
		snap.SlideFrames < 0 || snap.StunLeft < 0 {
		return ErrBadSnapshot
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg = snap.Config
	w.frame = snap.Frame
	w.phase = snap.Phase
	w.speed = snap.Speed
	w.height = snap.Height
	w.width = snap.Width
	w.slideStart = snap.SlideStart
	w.slideFrames = snap.SlideFrames
	w.stunLeft = snap.StunLeft
	w.lastHeadroom = snap.LastHeadroom
	w.blocked = snap.Blocked
	w.slides = snap.Slides
	w.ticks = snap.Ticks
	w.standAttempts = snap.StandAttempts
	w.blockedStands = snap.BlockedStands
	w.jumps = snap.Jumps
	w.hits = snap.Hits
	w.forcedStuns = snap.ForcedStuns
	return nil
}

// Stats reports cumulative counters plus current slide values.
func (w *SlideColliderWarden) Stats() SlideStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return SlideStats{
		Slides:         w.slides,
		Ticks:          w.ticks,
		StandAttempts:  w.standAttempts,
		BlockedStands:  w.blockedStands,
		Jumps:          w.jumps,
		Hits:           w.hits,
		ForcedStuns:    w.forcedStuns,
		Frame:          w.frame,
		Speed:          w.speed,
		ColliderHeight: w.height,
		Phase:          w.phase,
	}
}
