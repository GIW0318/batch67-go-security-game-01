package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering creatures, starting captures and
// resolving shakes.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrCreatureExists  = errors.New("creature already registered")
	ErrCreatureUnknown = errors.New("creature unknown")
	ErrPlayerExists    = errors.New("player already registered")
	ErrPlayerUnknown   = errors.New("player unknown")
	ErrToolExists      = errors.New("tool already registered")
	ErrToolUnknown     = errors.New("tool unknown")
	ErrToolExhausted   = errors.New("tool has no charges")
	ErrNotWeakened     = errors.New("creature is not weakened enough")
	ErrCreatureImmune  = errors.New("creature is immune to capture")
	ErrTargetOccupied  = errors.New("creature is already occupied")
	ErrAlreadyCaptured = errors.New("creature already captured")
	ErrCooldown        = errors.New("creature is in capture cooldown")
	ErrNotOccupant     = errors.New("player does not hold the capture")
	ErrShakeOrder      = errors.New("shake index out of order")
	ErrBadSnapshot     = errors.New("malformed capture snapshot")
)

// CaptureConfig carries the weaken threshold, the shake count, the failure
// compensation and the cooldown of one capture setup.
type CaptureConfig struct {
	WeakenPercent    int
	MaxShakes        int
	CompensationStep int
	CompensationCap  int
	CooldownFrames   int
	StatusBonus      int
	RankGapBonus     int
}

// CaptureSession is one occupied capture attempt.
type CaptureSession struct {
	CreatureID   string
	PlayerID     string
	ToolID       string
	CaptureValue int
	NextShake    int
}

// ShakeResult is the outcome of one shake check.
type ShakeResult struct {
	CreatureID   string
	ShakeIndex   int
	Passed       bool
	Captured     bool
	Escaped      bool
	CaptureValue int
	NextShake    int
	Cooldown     int
}

// CaptureStats reports accepted and rejected capture actions.
type CaptureStats struct {
	Initiations int
	Captures    int
	Escapes     int
	Shakes      int
	Releases    int
	Rejected    int
	Frames      int
}

// CreatureCaptureWarden owns creature health, tool charges, capture
// occupations and the deterministic shake sequence.
type CreatureCaptureWarden struct{}

// NewCreatureCaptureWarden builds an empty warden with the given limits.
func NewCreatureCaptureWarden(cfg CaptureConfig) *CreatureCaptureWarden {
	return &CreatureCaptureWarden{}
}

// Config returns the limits the warden was built with.
func (w *CreatureCaptureWarden) Config() CaptureConfig {
	return CaptureConfig{}
}

// RegisterCreature adds one creature with its rank and full health.
func (w *CreatureCaptureWarden) RegisterCreature(creatureID string, rank int) error {
	return errNotImplemented
}

// RegisterPlayer adds one player with its rank.
func (w *CreatureCaptureWarden) RegisterPlayer(playerID string, rank int) error {
	return errNotImplemented
}

// RegisterTool adds one capture tool with its multiplier and charge count.
func (w *CreatureCaptureWarden) RegisterTool(toolID string, multiplier, charges int) error {
	return errNotImplemented
}

// SetHealth sets the remaining health percentage of one creature.
func (w *CreatureCaptureWarden) SetHealth(creatureID string, hpPercent int) error {
	return errNotImplemented
}

// SetStatus sets the current status of one creature.
func (w *CreatureCaptureWarden) SetStatus(creatureID, status string) error {
	return errNotImplemented
}

// ToolCharges returns the remaining charges of one tool.
func (w *CreatureCaptureWarden) ToolCharges(toolID string) int {
	return 0
}

// CaptureValue computes the capture value of one attempt without consuming
// anything.
func (w *CreatureCaptureWarden) CaptureValue(creatureID, playerID, toolID string) (int, error) {
	return 0, errNotImplemented
}

// Initiate occupies one weakened creature and consumes one tool charge in the
// same step.
func (w *CreatureCaptureWarden) Initiate(creatureID, playerID, toolID string) (CaptureSession, error) {
	return CaptureSession{}, errNotImplemented
}

// Shake resolves one shake check for the current occupant.
func (w *CreatureCaptureWarden) Shake(creatureID, playerID string, shakeIndex int) (ShakeResult, error) {
	return ShakeResult{}, errNotImplemented
}

// Release drops one occupation without capturing the creature.
func (w *CreatureCaptureWarden) Release(creatureID, playerID string) error {
	return errNotImplemented
}

// Session returns the current occupation of one creature.
func (w *CreatureCaptureWarden) Session(creatureID string) (CaptureSession, bool) {
	return CaptureSession{}, false
}

// AdvanceFrame advances capture cooldowns by the given number of frames.
func (w *CreatureCaptureWarden) AdvanceFrame(frames int) (int, error) {
	return 0, errNotImplemented
}

// Stats reports the capture counters of the warden.
func (w *CreatureCaptureWarden) Stats() CaptureStats {
	return CaptureStats{}
}

// ShakePass reports whether one shake index passes for a capture value.
func (w *CreatureCaptureWarden) ShakePass(captureValue, shakeIndex int) bool {
	return false
}

// Snapshot exports creatures, tools, occupations and failure compensation.
func (w *CreatureCaptureWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole warden state from a snapshot.
func (w *CreatureCaptureWarden) Restore(data []byte) error {
	return errNotImplemented
}
