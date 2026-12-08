package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering keys, starting ranging sessions and
// moving the gate state through snapshots.
var (
	ErrInvalidRequest    = errors.New("invalid ranging request")
	ErrKeyExists         = errors.New("key already registered")
	ErrKeyNotFound       = errors.New("key not registered")
	ErrChallengeNotFound = errors.New("challenge not found")
	ErrChallengeUsed     = errors.New("challenge already used")
	ErrChallengeBudget   = errors.New("challenge budget exhausted")
	ErrDoorBusy          = errors.New("door unlock lease is active")
	ErrInvalidConfig     = errors.New("invalid gate configuration")
	ErrBadSnapshot       = errors.New("malformed gate snapshot")
)

// DistanceConfig carries the timing limits, the calibration budget, the
// failure threshold and the door lease.
type DistanceConfig struct {
	SpeedOfLightMperNS float64
	MaxDistanceM       float64
	MinFlightNS        int64
	DriftBudgetNS      float64
	MaxFailures        int
	CooldownSeconds    int64
	CooldownAttempts   int
	UnlockHoldSeconds  int64
	MaxChallenges      int
	MaxOffsetNS        float64
}

// KeyCalibration is the calibration and failure state of one key.
type KeyCalibration struct {
	KeyID         string
	OffsetNS      float64
	DriftNS       float64
	DriftBudgetNS float64
	Failures      int
	CooldownUntil int64
	CooldownUsed  int
	Ranges        int
	Unlocks       int
}

// RangeChallenge is one one-time challenge issued to a key for a door.
type RangeChallenge struct {
	ID     string
	Door   string
	KeyID  string
	SentNS int64
	Used   bool
}

// RangeResponse is the key reply to a challenge.
type RangeResponse struct {
	ChallengeID         string
	KeyID               string
	Door                string
	ReplyNS             int64
	ClaimedProcessingNS int64
	SignatureOK         bool
}

// RangeResult is the distance bounding verdict of one response.
type RangeResult struct {
	Allowed             bool
	Door                string
	DistanceM           float64
	FlightNS            int64
	Reason              string
	CalibrationRequired bool
	Cooldown            bool
}

// UnlockRecord pairs an unlock decision with the measured distance.
type UnlockRecord struct {
	Door      string
	KeyID     string
	AtNS      int64
	DistanceM float64
}

// DistanceStats reports the accumulated counters of the gate.
type DistanceStats struct {
	Keys         int
	Challenges   int
	Ranges       int
	Unlocked     int
	Denied       int
	Replays      int
	CooldownHits int
	Calibrations int
}

// UwbDistanceBoundingGate owns the key calibrations, the pending challenges
// and the door unlock leases.
type UwbDistanceBoundingGate struct {
	cfg DistanceConfig
	mu  sync.Mutex
	now int64
}

// NewUwbDistanceBoundingGate builds an empty gate with the given limits.
func NewUwbDistanceBoundingGate(cfg DistanceConfig) *UwbDistanceBoundingGate {
	return &UwbDistanceBoundingGate{cfg: cfg}
}

// Config returns the limits the gate was built with.
func (g *UwbDistanceBoundingGate) Config() DistanceConfig {
	return g.cfg
}

// SetNow moves the logical clock measured in nanoseconds.
func (g *UwbDistanceBoundingGate) SetNow(nowNS int64) {
	g.now = nowNS
}

// Now returns the logical clock of the gate.
func (g *UwbDistanceBoundingGate) Now() int64 {
	return 0
}

// RegisterKey adds one key with its calibration offset and observed drift.
func (g *UwbDistanceBoundingGate) RegisterKey(keyID string, offsetNS, driftNS float64) error {
	return errNotImplemented
}

// CalibrateKey replaces the calibration offset of a registered key.
func (g *UwbDistanceBoundingGate) CalibrateKey(keyID string, offsetNS float64) error {
	return errNotImplemented
}

// BeginChallenge issues a one-time challenge for a door and key.
func (g *UwbDistanceBoundingGate) BeginChallenge(door, keyID string) (RangeChallenge, error) {
	return RangeChallenge{}, errNotImplemented
}

// SubmitResponse evaluates the key reply and decides whether the door unlocks.
func (g *UwbDistanceBoundingGate) SubmitResponse(resp RangeResponse) (RangeResult, error) {
	return RangeResult{}, errNotImplemented
}

// KeyState returns the calibration and failure state of one key.
func (g *UwbDistanceBoundingGate) KeyState(keyID string) (KeyCalibration, bool) {
	return KeyCalibration{}, false
}

// UnlockRecordFor returns the last unlock record of one door.
func (g *UwbDistanceBoundingGate) UnlockRecordFor(door string) (UnlockRecord, bool) {
	return UnlockRecord{}, false
}

// Unlocks returns every unlock record in decision order.
func (g *UwbDistanceBoundingGate) Unlocks() []UnlockRecord {
	return nil
}

// Stats reports the accumulated counters.
func (g *UwbDistanceBoundingGate) Stats() DistanceStats {
	return DistanceStats{}
}

// Snapshot exports the key states, pending challenges and door leases.
func (g *UwbDistanceBoundingGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *UwbDistanceBoundingGate) Restore(data []byte) error {
	return errNotImplemented
}
