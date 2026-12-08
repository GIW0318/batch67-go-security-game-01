package task

import (
	"encoding/json"
	"errors"
	"sync"
)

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
//
// Every exported method takes mu, so online callers may interleave frame
// advancement, input, sampling and snapshot/restore from different goroutines
// without data races or lost updates.
type SwimBuoyancyWarden struct {
	mu            sync.Mutex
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
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Frame returns the current logical frame.
func (w *SwimBuoyancyWarden) Frame() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.frame
}

// InWater reports whether the character is inside a water body.
func (w *SwimBuoyancyWarden) InWater() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inWater
}

// FeetY returns the current feet depth coordinate.
func (w *SwimBuoyancyWarden) FeetY() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.feetY
}

// Layer returns the current immersion layer.
func (w *SwimBuoyancyWarden) Layer() SwimLayer {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.layer
}

// Oxygen returns the oxygen account.
func (w *SwimBuoyancyWarden) Oxygen() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.oxygen
}

// Health returns the remaining health.
func (w *SwimBuoyancyWarden) Health() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.health
}

// Drowning reports whether the drowning segment is active.
func (w *SwimBuoyancyWarden) Drowning() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.drowning
}

// BreathingGear reports whether underwater breathing gear is active.
func (w *SwimBuoyancyWarden) BreathingGear() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.gear
}

// Sprinting reports whether sprint is active.
func (w *SwimBuoyancyWarden) Sprinting() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sprinting
}

// VerticalVelocity returns the vertical velocity, positive downwards.
func (w *SwimBuoyancyWarden) VerticalVelocity() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.velocityY
}

// Stats reports cumulative counters.
func (w *SwimBuoyancyWarden) Stats() SwimStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// AdvanceTo moves the logical frame forward and applies buoyancy, oxygen and
// drowning updates. Frame numbers are monotonic: targeting a frame behind the
// current one is rejected with ErrFrameRegression and leaves the state
// untouched. A target equal to the current frame is an idempotent no-op. Any
// forward jump is settled one frame at a time so per-frame oxygen and
// damage-cadence contracts stay exact for batched callers.
func (w *SwimBuoyancyWarden) AdvanceTo(frame int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if frame < w.frame {
		return ErrFrameRegression
	}
	for w.frame < frame {
		w.stepLocked()
	}
	return nil
}

// EnterWater switches the character into water at a boundary frame. The
// vertical velocity is reset so the entry boundary cannot leave residual
// jitter in the motion state.
func (w *SwimBuoyancyWarden) EnterWater(feetY, surfaceY int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.inWater {
		return ErrAlreadyInWater
	}
	w.inWater = true
	w.surfaceY = surfaceY
	w.feetY = feetY
	w.velocityY = 0
	w.layer = classifySwimLayer(feetY, surfaceY, w.cfg.BodyHeight)
	w.stats.Entries++
	return nil
}

// ExitWater switches the character out of water at a boundary frame. The
// vertical velocity is reset and the layer returns to land; oxygen, health
// and any active drowning segment are preserved so the safe-line resolution
// continues to be governed by the frame settlement.
func (w *SwimBuoyancyWarden) ExitWater(feetY int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.inWater {
		return ErrNotInWater
	}
	w.inWater = false
	w.feetY = feetY
	w.velocityY = 0
	w.layer = LayerLand
	w.stats.Exits++
	return nil
}

// SetFeetY moves the feet to a new depth inside the water body and reclassifies
// the immersion layer immediately, so sampling between frames always sees a
// geometry-consistent layer.
func (w *SwimBuoyancyWarden) SetFeetY(feetY int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.inWater {
		return ErrNotInWater
	}
	w.feetY = feetY
	w.layer = classifySwimLayer(feetY, w.surfaceY, w.cfg.BodyHeight)
	return nil
}

// ApplyVerticalImpulse writes the vertical velocity. The warden never derives
// velocity from buoyancy drift, so boundary crossings cannot feed velocity
// back into the motion state.
func (w *SwimBuoyancyWarden) ApplyVerticalImpulse(velocity int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.velocityY = velocity
	return nil
}

// SetBreathingGear toggles the underwater breathing gear. The gear halves
// underwater oxygen consumption; it never grants complete immunity.
func (w *SwimBuoyancyWarden) SetBreathingGear(on bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gear = on
	return nil
}

// SetSprinting toggles sprint, which is refused while drowning. A refused
// request leaves the sprint state unchanged.
func (w *SwimBuoyancyWarden) SetSprinting(on bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if on && w.drowning {
		return ErrDrownSprint
	}
	w.sprinting = on
	return nil
}

// Snapshot exports the full warden state as a versioned, self-describing byte
// blob.
func (w *SwimBuoyancyWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	snap := swimSnapshot{
		Magic:         swimSnapshotMagic,
		Version:       swimSnapshotVersion,
		Config:        w.cfg,
		Frame:         w.frame,
		InWater:       w.inWater,
		SurfaceY:      w.surfaceY,
		FeetY:         w.feetY,
		VelocityY:     w.velocityY,
		Layer:         w.layer,
		Oxygen:        w.oxygen,
		Health:        w.health,
		Gear:          w.gear,
		Sprinting:     w.sprinting,
		Drowning:      w.drowning,
		DrownCounter:  w.drownCounter,
		RecoveryFrame: w.recoveryFrame,
		Stats:         w.stats,
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the full warden state from a snapshot. Malformed or
// internally inconsistent data is rejected with ErrBadSnapshot and the
// receiver is left untouched.
func (w *SwimBuoyancyWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap swimSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Magic != swimSnapshotMagic || snap.Version != swimSnapshotVersion || !validSwimSnapshot(snap) {
		return ErrBadSnapshot
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg = snap.Config
	w.frame = snap.Frame
	w.inWater = snap.InWater
	w.surfaceY = snap.SurfaceY
	w.feetY = snap.FeetY
	w.velocityY = snap.VelocityY
	w.layer = snap.Layer
	w.oxygen = snap.Oxygen
	w.health = snap.Health
	w.gear = snap.Gear
	w.sprinting = snap.Sprinting
	w.drowning = snap.Drowning
	w.drownCounter = snap.DrownCounter
	w.recoveryFrame = snap.RecoveryFrame
	w.stats = snap.Stats

	// Re-derive the geometry layer and the sprint invariant so a restored
	// blob can never carry a contradictory boundary state into the next step.
	if w.inWater {
		w.layer = classifySwimLayer(w.feetY, w.surfaceY, w.cfg.BodyHeight)
	} else {
		w.layer = LayerLand
	}
	if w.drowning {
		w.sprinting = false
	}
	return nil
}

const (
	swimSnapshotMagic   = "gsb-batch67-go-game-dev-05-swim-warden-v1"
	swimSnapshotVersion = 1
)

// swimSnapshot is the serialized full state. It is a DTO so the on-wire
// format stays stable and independent of the mutex.
type swimSnapshot struct {
	Magic         string     `json:"magic"`
	Version       int        `json:"version"`
	Config        SwimConfig `json:"config"`
	Frame         int        `json:"frame"`
	InWater       bool       `json:"in_water"`
	SurfaceY      int        `json:"surface_y"`
	FeetY         int        `json:"feet_y"`
	VelocityY     int        `json:"velocity_y"`
	Layer         SwimLayer  `json:"layer"`
	Oxygen        int        `json:"oxygen"`
	Health        int        `json:"health"`
	Gear          bool       `json:"gear"`
	Sprinting     bool       `json:"sprinting"`
	Drowning      bool       `json:"drowning"`
	DrownCounter  int        `json:"drown_counter"`
	RecoveryFrame int        `json:"recovery_frame"`
	Stats         SwimStats  `json:"stats"`
}

func validSwimSnapshot(snap swimSnapshot) bool {
	if snap.Frame < 0 || snap.DrownCounter < 0 || snap.RecoveryFrame < 0 {
		return false
	}
	if snap.Layer < LayerLand || snap.Layer > LayerDeep {
		return false
	}
	if snap.Config.MaxOxygen < 0 || snap.Config.MaxHealth < 0 {
		return false
	}
	if snap.Oxygen < 0 || snap.Oxygen > snap.Config.MaxOxygen {
		return false
	}
	if snap.Health < 0 || snap.Health > snap.Config.MaxHealth {
		return false
	}
	if snap.Stats.Entries < 0 || snap.Stats.Exits < 0 ||
		snap.Stats.DrownStarts < 0 || snap.Stats.DrownTicks < 0 ||
		snap.Stats.DamageTaken < 0 || snap.Stats.RecoveryFrames < 0 {
		return false
	}
	if !snap.InWater && snap.Layer != LayerLand {
		return false
	}
	return true
}

// classifySwimLayer maps geometry to an immersion layer. Coordinates grow
// downward: the head sits BodyHeight above the feet.
//
//   - LayerSurface: the head is at or above the surface (oxygen recovers).
//   - LayerShallow: the head is under water but within one BodyHeight below
//     the surface (no recovery; shallow drain applies).
//   - LayerDeep: the head is deeper than one BodyHeight (fast drain).
func classifySwimLayer(feetY, surfaceY, bodyHeight int) SwimLayer {
	headY := feetY - bodyHeight
	if headY <= surfaceY {
		return LayerSurface
	}
	if bodyHeight > 0 && headY-surfaceY <= bodyHeight {
		return LayerShallow
	}
	if bodyHeight <= 0 {
		return LayerShallow
	}
	return LayerDeep
}

// halvedDrain applies breathing-gear consumption reduction. Gear halves the
// rate but a positive configured drain never becomes zero, so gear is an aid
// rather than complete immunity.
func halvedDrain(rate int, gear bool) int {
	if rate <= 0 {
		return 0
	}
	if !gear {
		return rate
	}
	half := rate / 2
	if half == 0 {
		return 1
	}
	return half
}

func effectiveDrownTickFrames(cfg SwimConfig) int {
	if cfg.DrownTickFrames <= 0 {
		return 1
	}
	return cfg.DrownTickFrames
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// stepLocked advances exactly one logical frame. The caller must hold mu.
//
// Settlement order is load-bearing for frame-exact acceptance: oxygen is
// settled against the layer/position at the start of the frame, drowning onset
// and tick resolution happen in the same frame the oxygen account reaches
// zero, the safe-line release is evaluated after settlement, and buoyancy
// movement (plus layer reclassification) happens last.
func (w *SwimBuoyancyWarden) stepLocked() {
	w.frame++

	alreadyDrowning := w.drowning

	if !w.inWater {
		w.applyRecoveryLocked(w.cfg.RecoveryPerFrame)
		w.layer = LayerLand
	} else {
		switch w.layer {
		case LayerSurface:
			w.applyRecoveryLocked(w.cfg.RecoveryPerFrame)
		case LayerShallow:
			w.oxygen = clampInt(w.oxygen-halvedDrain(w.cfg.ShallowDrainPerFrame, w.gear), 0, w.cfg.MaxOxygen)
			w.recoveryFrame = 0
		case LayerDeep:
			w.oxygen = clampInt(w.oxygen-halvedDrain(w.cfg.DeepDrainPerFrame, w.gear), 0, w.cfg.MaxOxygen)
			w.recoveryFrame = 0
		default:
			w.applyRecoveryLocked(w.cfg.RecoveryPerFrame)
		}
	}

	// Enter the drowning segment in the exact frame oxygen is exhausted.
	if w.oxygen <= 0 && !w.drowning {
		w.drowning = true
		w.drownCounter = 0
		w.sprinting = false
		w.stats.DrownStarts++
	}

	// Fixed-interval damage cadence; the onset frame itself deals no damage
	// and does not advance the interval counter.
	if w.drowning && alreadyDrowning {
		w.drownCounter++
		if w.drownCounter >= effectiveDrownTickFrames(w.cfg) {
			w.drownCounter = 0
			w.applyDrownTickLocked()
		}
	}

	// Drowning is lifted only once oxygen has reached the safe line.
	if w.drowning && w.oxygen >= w.cfg.SafeLine {
		w.drowning = false
		w.drownCounter = 0
	}

	// Buoyancy drifts the feet toward the surface by the configured step and
	// the layer is reclassified from the new position. Motion is a monotonic
	// deterministic drift; boundary crossing never feeds velocity back into
	// the state and cannot oscillate.
	if w.inWater && w.cfg.BuoyancyPerFrame != 0 {
		w.feetY -= w.cfg.BuoyancyPerFrame
		w.layer = classifySwimLayer(w.feetY, w.surfaceY, w.cfg.BodyHeight)
	}
}

func (w *SwimBuoyancyWarden) applyRecoveryLocked(rate int) {
	if rate <= 0 || w.oxygen >= w.cfg.MaxOxygen {
		return
	}
	w.oxygen = clampInt(w.oxygen+rate, 0, w.cfg.MaxOxygen)
	w.stats.RecoveryFrames++
	w.recoveryFrame++
}

func (w *SwimBuoyancyWarden) applyDrownTickLocked() {
	damage := w.cfg.DrownDamage
	if w.cfg.MaxDrownDamagePerTick > 0 && damage > w.cfg.MaxDrownDamagePerTick {
		damage = w.cfg.MaxDrownDamagePerTick
	}
	if damage < 0 {
		damage = 0
	}
	w.stats.DrownTicks++
	if damage == 0 || w.health <= 0 {
		return
	}
	loss := damage
	if loss > w.health {
		loss = w.health
	}
	w.health -= loss
	w.stats.DamageTaken += loss
}
