package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while classifying immersion, draining oxygen and resolving
// drowning.
var (
	ErrInvalidRequest  = errors.New("invalid swim request")
	ErrFrameRegression = errors.New("frame regression")
	ErrAlreadyInWater  = errors.New("already in water")
	ErrNotInWater      = errors.New("not in water")
	ErrDrownSprint     = errors.New("sprint forbidden while drowning")
	ErrBadSnapshot     = errors.New("bad swim snapshot")
)

// SwimLayer is the immersion layer of the character.
type SwimLayer int

const (
	LayerLand SwimLayer = iota
	LayerSurface
	LayerShallow
	LayerDeep
)

// String renders the immersion layer for diagnostics.
func (l SwimLayer) String() string {
	switch l {
	case LayerLand:
		return "land"
	case LayerSurface:
		return "surface"
	case LayerShallow:
		return "shallow"
	case LayerDeep:
		return "deep"
	default:
		return "unknown"
	}
}

// SwimConfig carries the oxygen, damage, buoyancy and body bounds of one
// warden.
type SwimConfig struct {
	MaxOxygen             int
	DeepDrainPerFrame     int
	ShallowDrainPerFrame  int
	RecoveryPerFrame      int
	SafeLine              int
	MaxHealth             int
	DrownDamage           int
	DrownTickFrames       int
	MaxDrownDamagePerTick int
	BuoyancyPerFrame      int
	BodyHeight            int
}

// SwimStats reports cumulative counters.
type SwimStats struct {
	Entries        int
	Exits          int
	DrownStarts    int
	DrownTicks     int
	DamageTaken    int
	RecoveryFrames int
}

// SwimBuoyancyWarden owns the immersion layer, oxygen account, drowning
// segment and recovery progress of one character.
type SwimBuoyancyWarden struct {
	cfg           SwimConfig
	frame         int
	inWater       bool
	surfaceY      int
	feetY         int
	velocityY     int
	layer         SwimLayer
	oxygen        int
	health        int
	gear          bool
	sprinting     bool
	drowning      bool
	drownCounter  int
	recoveryFrame int
	stats         SwimStats
}

// NewSwimBuoyancyWarden builds a warden on land with full oxygen and health.
func NewSwimBuoyancyWarden(cfg SwimConfig) *SwimBuoyancyWarden {
	return &SwimBuoyancyWarden{
		cfg:    cfg,
		layer:  LayerLand,
		oxygen: cfg.MaxOxygen,
		health: cfg.MaxHealth,
	}
}

// Config returns the bounds the warden was built with.
func (w *SwimBuoyancyWarden) Config() SwimConfig {
	return w.cfg
}

// Frame returns the current logical frame.
func (w *SwimBuoyancyWarden) Frame() int {
	return w.frame
}

// InWater reports whether the character is inside a water body.
func (w *SwimBuoyancyWarden) InWater() bool {
	return w.inWater
}

// FeetY returns the current feet depth coordinate.
func (w *SwimBuoyancyWarden) FeetY() int {
	return w.feetY
}

// Layer returns the current immersion layer.
func (w *SwimBuoyancyWarden) Layer() SwimLayer {
	return w.layer
}

// Oxygen returns the oxygen account.
func (w *SwimBuoyancyWarden) Oxygen() int {
	return w.oxygen
}

// Health returns the remaining health.
func (w *SwimBuoyancyWarden) Health() int {
	return w.health
}

// Drowning reports whether the drowning segment is active.
func (w *SwimBuoyancyWarden) Drowning() bool {
	return w.drowning
}

// BreathingGear reports whether underwater breathing gear is active.
func (w *SwimBuoyancyWarden) BreathingGear() bool {
	return w.gear
}

// Sprinting reports whether sprint is active.
func (w *SwimBuoyancyWarden) Sprinting() bool {
	return w.sprinting
}

// VerticalVelocity returns the vertical velocity, positive downwards.
func (w *SwimBuoyancyWarden) VerticalVelocity() int {
	return w.velocityY
}

// Stats reports cumulative counters.
func (w *SwimBuoyancyWarden) Stats() SwimStats {
	return w.stats
}

// AdvanceTo moves the logical frame forward and applies buoyancy, oxygen and
// drowning updates.
func (w *SwimBuoyancyWarden) AdvanceTo(frame int) error {
	return errNotImplemented
}

// EnterWater switches the character into water at a boundary frame.
func (w *SwimBuoyancyWarden) EnterWater(feetY, surfaceY int) error {
	return errNotImplemented
}

// ExitWater switches the character out of water at a boundary frame.
func (w *SwimBuoyancyWarden) ExitWater(feetY int) error {
	return errNotImplemented
}

// SetFeetY moves the feet to a new depth inside the water body.
func (w *SwimBuoyancyWarden) SetFeetY(feetY int) error {
	return errNotImplemented
}

// ApplyVerticalImpulse writes the vertical velocity.
func (w *SwimBuoyancyWarden) ApplyVerticalImpulse(velocity int) error {
	return errNotImplemented
}

// SetBreathingGear toggles the underwater breathing gear.
func (w *SwimBuoyancyWarden) SetBreathingGear(on bool) error {
	return errNotImplemented
}

// SetSprinting toggles sprint, which is refused while drowning.
func (w *SwimBuoyancyWarden) SetSprinting(on bool) error {
	return errNotImplemented
}

// Snapshot exports the full warden state.
func (w *SwimBuoyancyWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full warden state from a snapshot.
func (w *SwimBuoyancyWarden) Restore(data []byte) error {
	return errNotImplemented
}
