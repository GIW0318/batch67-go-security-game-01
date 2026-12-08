package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering anchors, firing the hook, reeling and
// moving snapshots between wardens.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrFrameRegression = errors.New("frame regression")
	ErrDuplicateAnchor = errors.New("duplicate anchor")
	ErrUnknownAnchor   = errors.New("unknown anchor")
	ErrAnchorFull      = errors.New("anchor occupancy full")
	ErrDuplicateClaim  = errors.New("duplicate anchor claim")
	ErrClaimNotFound   = errors.New("anchor claim not found")
	ErrAlreadyAttached = errors.New("hook already attached")
	ErrNotAttached     = errors.New("hook not attached")
	ErrCooldown        = errors.New("hook on cooldown")
	ErrNoAnchor        = errors.New("no usable anchor")
	ErrRopeTooShort    = errors.New("rope shorter than the minimum")
	ErrRopeTooLong     = errors.New("rope longer than the maximum")
	ErrBadSnapshot     = errors.New("bad grapple snapshot")
)

// GrapplePhase is the phase of the hook.
type GrapplePhase int

const (
	// GrappleIdle means no rope is attached.
	GrappleIdle GrapplePhase = iota
	// GrappleAttached means the hook is attached and swinging.
	GrappleAttached
)

// String renders the grapple phase for diagnostics.
func (p GrapplePhase) String() string {
	switch p {
	case GrappleIdle:
		return "idle"
	case GrappleAttached:
		return "attached"
	default:
		return "unknown"
	}
}

// AnchorSpec is one registered grapple anchor.
type AnchorSpec struct {
	ID       string
	X        int
	Y        int
	Priority int
	Visible  bool
	Capacity int
}

// AnchorClaim is one occupancy claim on an anchor.
type AnchorClaim struct {
	AnchorID string
	OwnerID  string
	Priority int
}

// Velocity is a planar velocity.
type Velocity struct {
	X int
	Y int
}

// GrappleConfig carries the range, rope and occupancy bounds of one warden.
type GrappleConfig struct {
	MaxRange       int
	MaxAngleDeg    int
	AnchorCapacity int
	MinRope        int
	MaxRope        int
	PullBreakLimit int
	CooldownFrames int
	HookPriority   int
}

// FireRequest is one hook launch at one logical frame.
type FireRequest struct {
	Frame int
	AimX  int
	AimY  int
}

// FireResult reports an accepted hook launch.
type FireResult struct {
	Frame         int
	AnchorID      string
	RopeLength    int
	Score         int
	CooldownUntil int
}

// RopeState reports the rope after a reel action.
type RopeState struct {
	AnchorID   string
	RopeLength int
	MinRope    int
	MaxRope    int
}

// SwingState reports the swing phase after one rotation.
type SwingState struct {
	AnchorID     string
	PhaseDegrees int
	RopeLength   int
}

// BreakReport reports a detached rope.
type BreakReport struct {
	AnchorID      string
	Frame         int
	Reason        string
	Broke         bool
	Velocity      Velocity
	CooldownUntil int
}

// GrappleStats reports cumulative counters plus current hook values.
type GrappleStats struct {
	Fires         int
	FireFailures  int
	Attachments   int
	Breaks        int
	Reels         int
	Swings        int
	Frame         int
	Phase         GrapplePhase
	RopeLength    int
	CooldownUntil int
}

// GrappleAnchorWarden owns anchor selection, rope length, occupancy and swing
// state.
type GrappleAnchorWarden struct {
	mu sync.Mutex

	cfg   GrappleConfig
	frame int

	anchors map[string]AnchorSpec
	claims  map[string]map[string]int

	phase         GrapplePhase
	anchorID      string
	ropeLength    int
	phaseDegrees  int
	velocity      Velocity
	cooldownUntil int

	fires        int
	fireFailures int
	attachments  int
	breaks       int
	reels        int
	swings       int
}

// NewGrappleAnchorWarden builds a warden with the given bounds.
func NewGrappleAnchorWarden(cfg GrappleConfig) *GrappleAnchorWarden {
	return &GrappleAnchorWarden{cfg: cfg}
}

// Config returns the bounds the warden was built with.
func (w *GrappleAnchorWarden) Config() GrappleConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Frame returns the current logical frame.
func (w *GrappleAnchorWarden) Frame() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.frame
}

// RegisterAnchor registers one anchor.
func (w *GrappleAnchorWarden) RegisterAnchor(spec AnchorSpec) error {
	return errNotImplemented
}

// RemoveAnchor destroys one anchor and releases its claims.
func (w *GrappleAnchorWarden) RemoveAnchor(id string) error {
	return errNotImplemented
}

// Occupy records an occupancy claim from another owner.
func (w *GrappleAnchorWarden) Occupy(claim AnchorClaim) error {
	return errNotImplemented
}

// Release removes one occupancy claim.
func (w *GrappleAnchorWarden) Release(anchorID, ownerID string) error {
	return errNotImplemented
}

// Fire selects an anchor, occupies it and attaches the rope.
func (w *GrappleAnchorWarden) Fire(req FireRequest) (FireResult, error) {
	return FireResult{}, errNotImplemented
}

// Reel shortens the rope for positive delta and lengthens it for negative.
func (w *GrappleAnchorWarden) Reel(delta int) (RopeState, error) {
	return RopeState{}, errNotImplemented
}

// Swing rotates the swing phase around the anchor.
func (w *GrappleAnchorWarden) Swing(degrees int) (SwingState, error) {
	return SwingState{}, errNotImplemented
}

// ApplyPull resolves an external pull on the rope.
func (w *GrappleAnchorWarden) ApplyPull(pull int) (BreakReport, error) {
	return BreakReport{}, errNotImplemented
}

// Detach releases the rope with the supplied reason.
func (w *GrappleAnchorWarden) Detach(reason string) (BreakReport, error) {
	return BreakReport{}, errNotImplemented
}

// SetVelocity writes the player velocity used across detachments.
func (w *GrappleAnchorWarden) SetVelocity(v Velocity) error {
	return errNotImplemented
}

// Velocity returns the current player velocity.
func (w *GrappleAnchorWarden) Velocity() Velocity {
	return Velocity{}
}

// State returns the current hook phase.
func (w *GrappleAnchorWarden) State() GrapplePhase {
	return GrappleIdle
}

// AttachedAnchor returns the attached anchor identifier when one exists.
func (w *GrappleAnchorWarden) AttachedAnchor() (string, bool) {
	return "", false
}

// RopeLength returns the current rope length.
func (w *GrappleAnchorWarden) RopeLength() int {
	return 0
}

// PhaseDegrees returns the current swing phase in degrees.
func (w *GrappleAnchorWarden) PhaseDegrees() int {
	return 0
}

// CooldownRemaining reports how many frames of cooldown remain.
func (w *GrappleAnchorWarden) CooldownRemaining() int {
	return 0
}

// Snapshot exports the full warden state.
func (w *GrappleAnchorWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full warden state from a snapshot.
func (w *GrappleAnchorWarden) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports cumulative counters plus current hook values.
func (w *GrappleAnchorWarden) Stats() GrappleStats {
	return GrappleStats{}
}
