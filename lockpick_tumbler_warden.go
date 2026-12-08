package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering locks, starting sessions and advancing
// tumblers.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrLockExists     = errors.New("lock already registered")
	ErrLockUnknown    = errors.New("lock unknown")
	ErrToolExists     = errors.New("tool already registered")
	ErrToolUnknown    = errors.New("tool unknown")
	ErrSessionActive  = errors.New("lock session already active")
	ErrNoSession      = errors.New("lock session is not active")
	ErrAlreadyOpen    = errors.New("lock already opened")
	ErrToolBroken     = errors.New("tool is broken")
	ErrAttemptOrder   = errors.New("attempt sequence out of order")
	ErrBadSnapshot    = errors.New("malformed lockpick snapshot")
)

// LockpickConfig carries the tool attempt limit and the alert threshold.
type LockpickConfig struct {
	ToolAttemptLimit int
	AlertThreshold   int
}

// PickOutcome is the deterministic result an attempt would have without
// changing any state.
type PickOutcome struct {
	Tumbler    int
	Kind       string
	NextOffset int
	WouldLock  bool
}

// PickResult is the outcome of one applied pick attempt.
type PickResult struct {
	Tumbler  int
	Kind     string
	Offset   int
	Locked   bool
	Unlocked bool
	Wear     int
	Alert    int
	Forced   bool
	Broken   bool
}

// LockpickStats reports accepted and rejected pick actions.
type LockpickStats struct {
	Locks       int
	Tools       int
	Attempts    int
	Advances    int
	Stucks      int
	Rebounds    int
	LocksOpened int
	Breaks      int
	Forced      int
	Rejected    int
}

// LockpickTumblerWarden owns the tumbler order, the tool wear and the alert
// counter of one lockpicking setup.
type LockpickTumblerWarden struct{}

// NewLockpickTumblerWarden builds an empty warden with the given limits.
func NewLockpickTumblerWarden(cfg LockpickConfig) *LockpickTumblerWarden {
	return &LockpickTumblerWarden{}
}

// Config returns the limits the warden was built with.
func (w *LockpickTumblerWarden) Config() LockpickConfig {
	return LockpickConfig{}
}

// RegisterLock adds one lock with its tumbler count and required offset.
func (w *LockpickTumblerWarden) RegisterLock(lockID string, tumblerCount, requiredOffset int) error {
	return errNotImplemented
}

// RegisterTool adds one lockpick tool with zero wear.
func (w *LockpickTumblerWarden) RegisterTool(toolID string) error {
	return errNotImplemented
}

// Begin starts one picking session for the given lock and tool.
func (w *LockpickTumblerWarden) Begin(lockID, toolID string) error {
	return errNotImplemented
}

// Pick applies one attempt in the given order to the lowest unlocked tumbler.
func (w *LockpickTumblerWarden) Pick(lockID string, attemptSeq int) (PickResult, error) {
	return PickResult{}, errNotImplemented
}

// PreviewAttempt returns the deterministic outcome of one attempt without
// consuming tool wear or advancing the sequence.
func (w *LockpickTumblerWarden) PreviewAttempt(lockID string, attemptSeq int) (PickOutcome, error) {
	return PickOutcome{}, errNotImplemented
}

// Leave ends the active session, keeps locked tumblers and resets the alert.
func (w *LockpickTumblerWarden) Leave(lockID string) error {
	return errNotImplemented
}

// LockedTumblers returns the number of tumblers already locked in one lock.
func (w *LockpickTumblerWarden) LockedTumblers(lockID string) (int, error) {
	return 0, errNotImplemented
}

// ToolWear returns the accumulated wear of one tool.
func (w *LockpickTumblerWarden) ToolWear(toolID string) (int, error) {
	return 0, errNotImplemented
}

// AlertOf returns the current alert value of one lock.
func (w *LockpickTumblerWarden) AlertOf(lockID string) (int, error) {
	return 0, errNotImplemented
}

// Stats reports the lockpicking counters of the warden.
func (w *LockpickTumblerWarden) Stats() LockpickStats {
	return LockpickStats{}
}

// Snapshot exports locks, tool wear and alert counters.
func (w *LockpickTumblerWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole warden state from a snapshot.
func (w *LockpickTumblerWarden) Restore(data []byte) error {
	return errNotImplemented
}
