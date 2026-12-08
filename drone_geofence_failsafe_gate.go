package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while loading a fence, moving the aircraft and moving the
// protection state through snapshots.
var (
	ErrInvalidRequest    = errors.New("invalid flight request")
	ErrInvalidConfig     = errors.New("invalid gate configuration")
	ErrStaleFence        = errors.New("fence generation is not newer")
	ErrBadFenceSignature = errors.New("fence signature does not match")
	ErrInvalidFence      = errors.New("invalid fence snapshot")
	ErrInvalidPose       = errors.New("invalid flight pose")
	ErrNoFence           = errors.New("no fence loaded")
	ErrBadSnapshot       = errors.New("malformed gate snapshot")
)

// FenceConfig carries the signature, the lookahead and the protection action
// budgets.
type FenceConfig struct {
	FenceSignature    string
	LookaheadSeconds  float64
	HomeX             float64
	HomeY             float64
	MaxAltitudeM      float64
	MinAltitudeM      float64
	DescendRateMps    float64
	MaxBorderAttempts int
	MaxLinkLosses     int
	MaxReturns        int
}

// Zone is one airspace region of a fence snapshot.
type Zone struct {
	ID           string
	Kind         string
	CenterX      float64
	CenterY      float64
	RadiusM      float64
	MaxAltitudeM float64
	FromSec      int64
	ToSec        int64
}

// FenceSnapshot is the signed version of the airspace layout.
type FenceSnapshot struct {
	Generation int64
	Zones      []Zone
	Signature  string
	ValidFrom  int64
	ValidTo    int64
}

// FlightPose is the position and velocity of the aircraft.
type FlightPose struct {
	X         float64
	Y         float64
	AltitudeM float64
	VelocityX float64
	VelocityY float64
}

// FenceDecision is the protection action selected by one evaluation.
type FenceDecision struct {
	Action     string
	ZoneID     string
	Generation int64
	AltitudeM  float64
	Reason     string
}

// FlightStateView is the externally visible flight and protection state.
type FlightStateView struct {
	Pose           FlightPose
	LinkUp         bool
	ZoneID         string
	ZoneKind       string
	Generation     int64
	FenceValid     bool
	BorderAttempts int
	LinkLosses     int
	Returns        int
	Landed         bool
	NeedsRecheck   bool
}

// FenceStats reports the accumulated counters of the gate.
type FenceStats struct {
	Fences         int
	Decisions      int
	BorderAttempts int
	LinkLosses     int
	Returns        int
	Landings       int
	Denied         int
}

// DroneGeofenceFailsafeGate owns the loaded fence, the flight pose and the
// protection counters.
type DroneGeofenceFailsafeGate struct {
	cfg FenceConfig
	mu  sync.Mutex
	now int64
}

// NewDroneGeofenceFailsafeGate builds an empty gate with the given limits.
func NewDroneGeofenceFailsafeGate(cfg FenceConfig) *DroneGeofenceFailsafeGate {
	return &DroneGeofenceFailsafeGate{cfg: cfg}
}

// Config returns the limits the gate was built with.
func (g *DroneGeofenceFailsafeGate) Config() FenceConfig {
	return g.cfg
}

// SetNow moves the logical clock used for fence validity and zone windows.
func (g *DroneGeofenceFailsafeGate) SetNow(now int64) {
	g.now = now
}

// LoadFence validates and installs a signed fence snapshot.
func (g *DroneGeofenceFailsafeGate) LoadFence(snap FenceSnapshot) error {
	return errNotImplemented
}

// SetPose rewrites the current position and velocity.
func (g *DroneGeofenceFailsafeGate) SetPose(pose FlightPose) error {
	return errNotImplemented
}

// SetLink records whether the remote control link is up.
func (g *DroneGeofenceFailsafeGate) SetLink(up bool) error {
	return errNotImplemented
}

// Evaluate predicts the next segment and returns the protection action.
func (g *DroneGeofenceFailsafeGate) Evaluate() (FenceDecision, error) {
	return FenceDecision{}, errNotImplemented
}

// State returns the flight and protection state.
func (g *DroneGeofenceFailsafeGate) State() FlightStateView {
	return FlightStateView{}
}

// Generation returns the generation of the loaded fence.
func (g *DroneGeofenceFailsafeGate) Generation() int64 {
	return 0
}

// Stats reports the accumulated counters.
func (g *DroneGeofenceFailsafeGate) Stats() FenceStats {
	return FenceStats{}
}

// Snapshot exports the fence, pose, link state and counters.
func (g *DroneGeofenceFailsafeGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *DroneGeofenceFailsafeGate) Restore(data []byte) error {
	return errNotImplemented
}
