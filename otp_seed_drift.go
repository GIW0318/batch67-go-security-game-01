package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the one-time password window.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSeedNotFound    = errors.New("seed not found")
	ErrSeedRetired     = errors.New("seed generation retired")
	ErrSeedCap         = errors.New("seed generation capacity exhausted")
	ErrStepReused      = errors.New("time step already used")
	ErrStepOutOfWindow = errors.New("time step outside the drift window")
	ErrCodeMismatch    = errors.New("one-time code mismatch")
	ErrUserLocked      = errors.New("user locked after failed attempts")
	ErrUserSuspended   = errors.New("user suspended")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Seed, user and result states kept by the window.
const (
	SeedActive       = "active"
	SeedRetired      = "retired"
	OTPUserActive    = "active"
	OTPUserLocked    = "locked"
	OTPUserSuspended = "suspended"
)

// OTPConfig bounds one one-time password window.
type OTPConfig struct {
	MaxSeedsPerUser int
	WindowSteps     uint64
	MaxAttempts     int
	MaxComparisons  int
}

// OTPSeed is the externally visible state of one seed generation.
type OTPSeed struct {
	User       string
	Generation uint64
	State      string
}

// OTPResult is the outcome of one verification.
type OTPResult struct {
	User       string
	Generation uint64
	Step       uint64
	Accepted   bool
}

// OTPStats counts the activity of one window.
type OTPStats struct {
	Users           int
	Seeds           int
	ActiveSeeds     int
	Accepted        int
	Rejected        int
	Replays         int
	DriftRejections int
	Locked          int
	Comparisons     int
}

// OTPWindow tracks seed generations, the time steps already spent and the
// failure counters of every user.
type OTPWindow struct {
	cfg      OTPConfig
	mu       sync.Mutex
	gen      uint64
	seeds    map[string]map[uint64]*seedEntry
	active   map[string]uint64
	used     map[string]map[uint64]bool
	highest  map[string]uint64
	attempts map[string]int
	users    map[string]string
	stats    OTPStats
}

// seedEntry is one seed generation and the state that is not part of its
// public view.
type seedEntry struct {
	seed   OTPSeed
	secret string
}

// NewOTPWindow builds an empty window with the given bounds.
func NewOTPWindow(cfg OTPConfig) *OTPWindow {
	return &OTPWindow{
		cfg:      cfg,
		seeds:    make(map[string]map[uint64]*seedEntry),
		active:   make(map[string]uint64),
		used:     make(map[string]map[uint64]bool),
		highest:  make(map[string]uint64),
		attempts: make(map[string]int),
		users:    make(map[string]string),
	}
}

// Configure replaces the bounds of the window.
func (w *OTPWindow) Configure(cfg OTPConfig) error {
	return errNotImplemented
}

// Config returns the bounds the window was built with.
func (w *OTPWindow) Config() OTPConfig {
	return w.cfg
}

// ProvisionSeed creates the first seed generation for a user.
func (w *OTPWindow) ProvisionSeed(user string) (OTPSeed, error) {
	return OTPSeed{}, errNotImplemented
}

// RotateSeed retires the active seed generation and creates the next one.
func (w *OTPWindow) RotateSeed(user string) (OTPSeed, error) {
	return OTPSeed{}, errNotImplemented
}

// RetireSeed retires one seed generation.
func (w *OTPWindow) RetireSeed(user string, generation uint64) error {
	return errNotImplemented
}

// SeedView returns the public view of one seed generation.
func (w *OTPWindow) SeedView(user string, generation uint64) (OTPSeed, bool) {
	return OTPSeed{}, false
}

// ActiveSeed returns the active seed generation of a user.
func (w *OTPWindow) ActiveSeed(user string) (OTPSeed, error) {
	return OTPSeed{}, errNotImplemented
}

// GenerateCode derives the one-time code for one seed generation and step.
func (w *OTPWindow) GenerateCode(user string, generation, step uint64) (string, error) {
	return "", errNotImplemented
}

// Verify spends one time step of one seed generation.
func (w *OTPWindow) Verify(user string, generation uint64, code string, step uint64) (OTPResult, error) {
	return OTPResult{}, errNotImplemented
}

// UsedSteps lists the time steps already spent by a user.
func (w *OTPWindow) UsedSteps(user string) ([]uint64, error) {
	return nil, errNotImplemented
}

// RemainingAttempts reports how many attempts a user has left before locking.
func (w *OTPWindow) RemainingAttempts(user string) (int, error) {
	return 0, errNotImplemented
}

// Locked reports whether a user is locked.
func (w *OTPWindow) Locked(user string) bool {
	return false
}

// Unlock clears the failure counter and lock of a user.
func (w *OTPWindow) Unlock(user string) error {
	return errNotImplemented
}

// SuspendUser stops a suspended user from verifying codes.
func (w *OTPWindow) SuspendUser(user string) error {
	return errNotImplemented
}

// ResumeUser brings a suspended user back into service.
func (w *OTPWindow) ResumeUser(user string) error {
	return errNotImplemented
}

// PurgeUser removes every seed, used step and counter of a user.
func (w *OTPWindow) PurgeUser(user string) (int, error) {
	return 0, errNotImplemented
}

// UserSeeds lists the seed generations retained for a user.
func (w *OTPWindow) UserSeeds(user string) ([]OTPSeed, error) {
	return nil, errNotImplemented
}

// SeedCount reports how many seed generations a user has retained.
func (w *OTPWindow) SeedCount(user string) (int, error) {
	return 0, errNotImplemented
}

// Generation reports how many seed generations the window has created.
func (w *OTPWindow) Generation() uint64 {
	return 0
}

// Stats reports the counters of the window.
func (w *OTPWindow) Stats() OTPStats {
	return OTPStats{}
}

// Snapshot exports the seeds, used steps, user states and counters.
func (w *OTPWindow) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole window state with a snapshot.
func (w *OTPWindow) Restore(data []byte) error {
	return errNotImplemented
}

// otpSnapshot is the serialized form written by Snapshot.
type otpSnapshot struct {
	Config     OTPConfig
	Generation uint64
	Seeds      []OTPSeed
	Active     map[string]uint64
	Used       map[string][]uint64
	Highest    map[string]uint64
	Attempts   map[string]int
	Users      map[string]string
	Stats      OTPStats
}

// marshalOTPSnapshot encodes a snapshot.
func marshalOTPSnapshot(snap otpSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validOTPConfig reports whether the bounds are usable.
func validOTPConfig(cfg OTPConfig) bool {
	return cfg.MaxSeedsPerUser > 0 && cfg.WindowSteps > 0 && cfg.MaxAttempts > 0 && cfg.MaxComparisons > 0
}
