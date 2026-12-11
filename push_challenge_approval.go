package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the push challenge gate.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrDeviceExists      = errors.New("device already bound")
	ErrDeviceNotFound    = errors.New("device not found")
	ErrDeviceRevoked     = errors.New("device revoked")
	ErrDeviceCap         = errors.New("device capacity exhausted")
	ErrChallengeNotFound = errors.New("challenge not found")
	ErrChallengeResolved = errors.New("challenge already resolved")
	ErrChallengeExpired  = errors.New("challenge expired")
	ErrNumberMismatch    = errors.New("matching number does not match")
	ErrOutstandingCap    = errors.New("outstanding challenge capacity exhausted")
	ErrUserSuspended     = errors.New("user suspended")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Device, challenge and user states kept by the gate.
const (
	PushDeviceBound   = "bound"
	PushDeviceRevoked = "revoked"
	PushPending       = "pending"
	PushApproved      = "approved"
	PushDenied        = "denied"
	PushCancelled     = "cancelled"
	PushExpired       = "expired"
	PushUserActive    = "active"
	PushUserSuspended = "suspended"
)

// PushConfig bounds one push challenge gate.
type PushConfig struct {
	MaxOutstandingPerUser int
	MaxDevicesPerUser     int
	ChallengeRounds       uint64
	MaxComparisons        int
}

// PushDevice is one bound push device.
type PushDevice struct {
	ID    string
	User  string
	State string
}

// PushChallenge is one push approval challenge.
type PushChallenge struct {
	ID          string
	User        string
	Device      string
	Number      int
	IssuedRound uint64
	State       string
}

// PushDecision is the outcome of one approval or denial.
type PushDecision struct {
	ChallengeID string
	User        string
	Decision    string
	State       string
}

// PushStats counts the activity of one gate.
type PushStats struct {
	Users         int
	Devices       int
	ActiveDevices int
	Challenges    int
	Pending       int
	Approved      int
	Denied        int
	Expired       int
	Rejected      int
	Comparisons   int
}

// PushChallengeGate tracks bound devices and the outstanding push challenges
// issued to them.
type PushChallengeGate struct {
	cfg        PushConfig
	mu         sync.Mutex
	gen        uint64
	devices    map[string]*PushDevice
	challenges map[string]*PushChallenge
	users      map[string]string
	stats      PushStats
}

// NewPushChallengeGate builds an empty gate with the given bounds.
func NewPushChallengeGate(cfg PushConfig) *PushChallengeGate {
	return &PushChallengeGate{
		cfg:        cfg,
		devices:    make(map[string]*PushDevice),
		challenges: make(map[string]*PushChallenge),
		users:      make(map[string]string),
	}
}

// Configure replaces the bounds of the gate.
func (g *PushChallengeGate) Configure(cfg PushConfig) error {
	return errNotImplemented
}

// Config returns the bounds the gate was built with.
func (g *PushChallengeGate) Config() PushConfig {
	return g.cfg
}

// BindDevice binds one push device to a user.
func (g *PushChallengeGate) BindDevice(user, deviceID string) (PushDevice, error) {
	return PushDevice{}, errNotImplemented
}

// RevokeDevice revokes one bound device.
func (g *PushChallengeGate) RevokeDevice(deviceID string) error {
	return errNotImplemented
}

// DeviceView returns the public view of one device.
func (g *PushChallengeGate) DeviceView(deviceID string) (PushDevice, bool) {
	return PushDevice{}, false
}

// UserDevices lists the devices bound to a user.
func (g *PushChallengeGate) UserDevices(user string) ([]PushDevice, error) {
	return nil, errNotImplemented
}

// IssueChallenge issues one pending push challenge to a bound device.
func (g *PushChallengeGate) IssueChallenge(user, deviceID string, number int, round uint64) (PushChallenge, error) {
	return PushChallenge{}, errNotImplemented
}

// Approve resolves one challenge as approved when the number matches.
func (g *PushChallengeGate) Approve(challengeID string, number int, round uint64) (PushDecision, error) {
	return PushDecision{}, errNotImplemented
}

// Deny resolves one challenge as denied.
func (g *PushChallengeGate) Deny(challengeID string, round uint64) (PushDecision, error) {
	return PushDecision{}, errNotImplemented
}

// CancelChallenge cancels one pending challenge.
func (g *PushChallengeGate) CancelChallenge(challengeID string) error {
	return errNotImplemented
}

// ChallengeView returns the public view of one challenge.
func (g *PushChallengeGate) ChallengeView(challengeID string) (PushChallenge, bool) {
	return PushChallenge{}, false
}

// UserChallenges lists the challenges issued to a user.
func (g *PushChallengeGate) UserChallenges(user string) ([]PushChallenge, error) {
	return nil, errNotImplemented
}

// PendingCount reports how many challenges are pending for a user.
func (g *PushChallengeGate) PendingCount(user string) (int, error) {
	return 0, errNotImplemented
}

// SweepExpired marks pending challenges past their lifetime as expired.
func (g *PushChallengeGate) SweepExpired(round uint64) (int, error) {
	return 0, errNotImplemented
}

// SuspendUser stops a suspended user from issuing or approving challenges.
func (g *PushChallengeGate) SuspendUser(user string) error {
	return errNotImplemented
}

// ResumeUser brings a suspended user back into service.
func (g *PushChallengeGate) ResumeUser(user string) error {
	return errNotImplemented
}

// PurgeUser removes every device and challenge of a user.
func (g *PushChallengeGate) PurgeUser(user string) (int, error) {
	return 0, errNotImplemented
}

// Generation reports how many challenge generations the gate has accepted.
func (g *PushChallengeGate) Generation() uint64 {
	return 0
}

// Stats reports the counters of the gate.
func (g *PushChallengeGate) Stats() PushStats {
	return PushStats{}
}

// Snapshot exports the devices, challenges, user states and counters.
func (g *PushChallengeGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state with a snapshot.
func (g *PushChallengeGate) Restore(data []byte) error {
	return errNotImplemented
}

// IsPending reports whether one challenge is still pending.
func (g *PushChallengeGate) IsPending(challengeID string) bool {
	return false
}

// pushSnapshot is the serialized form written by Snapshot.
type pushSnapshot struct {
	Config     PushConfig
	Generation uint64
	Devices    []PushDevice
	Challenges []PushChallenge
	Users      map[string]string
	Stats      PushStats
}

// marshalPushSnapshot encodes a snapshot.
func marshalPushSnapshot(snap pushSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validPushConfig reports whether the bounds are usable.
func validPushConfig(cfg PushConfig) bool {
	return cfg.MaxOutstandingPerUser > 0 && cfg.MaxDevicesPerUser > 0 && cfg.ChallengeRounds > 0 && cfg.MaxComparisons > 0
}
