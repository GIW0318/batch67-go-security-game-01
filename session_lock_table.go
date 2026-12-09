package task

import (
	"errors"
	"sync"
	"time"
)

// errNotImplemented marks every business method that the candidate must
// implement. The constructor and the read-only accessors are already usable.
var errNotImplemented = errors.New("not implemented")

// Default limits applied by the constructor when a field is left at its zero
// value.
const (
	DefaultMaxSessions = 4096
	DefaultMaxWaiters  = 64
	DefaultLeaseTTL    = 30 * time.Second
)

// Errors returned by the session lock table.
var (
	// ErrInvalidArgument is returned for empty identifiers, non-positive
	// durations and nil clocks.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrBadSnapshot is returned when a snapshot is internally inconsistent;
	// the live table must stay untouched in that case.
	ErrBadSnapshot = errors.New("malformed snapshot")
	// ErrSessionTableFull is returned when a new session would exceed the
	// table cap.
	ErrSessionTableFull = errors.New("session table is full")
	// ErrWaitQueueFull is returned when a new waiter would exceed the
	// per-session queue cap.
	ErrWaitQueueFull = errors.New("wait queue is full")
	// ErrSessionAbsent is returned for identifiers that are absent, live but
	// expired, or already released.
	ErrSessionAbsent = errors.New("session is not present")
	// ErrHolderMismatch is returned when a mutation names an owner that does
	// not currently hold the session.
	ErrHolderMismatch = errors.New("caller is not the current session holder")
	// ErrOwnerOccupied is returned when one owner tries to hold a second
	// session.
	ErrOwnerOccupied = errors.New("owner already holds another session")
)

// Clock supplies the table's notion of now; SetClock allows tests and callers
// to drive lease expiry without sleeping.
type Clock func() time.Time

// Config bounds the table. MaxSessions limits live session records,
// MaxWaiters limits the FIFO queue of one session and DefaultTTL is applied to
// acquisitions that omit a positive lease.
type Config struct {
	MaxSessions int
	MaxWaiters  int
	DefaultTTL  time.Duration
}

// AcquireResult describes the outcome of one acquisition attempt. Granted is
// true when the caller owns the session after the call; otherwise Position is
// the one-based place in the waiter queue.
type AcquireResult struct {
	SessionID  string
	Owner      string
	Granted    bool
	Generation uint64
	ExpiresAt  time.Time
	Waiters    int
	Position   int
}

// ReleaseResult describes one release. Promoted names the waiter that became
// the new owner, or is empty when the session was removed instead.
type ReleaseResult struct {
	SessionID  string
	Released   bool
	Promoted   string
	Generation uint64
	Waiters    int
}

// SessionInfo is a detached view of one live session.
type SessionInfo struct {
	SessionID  string
	Owner      string
	Generation uint64
	ExpiresAt  time.Time
	Waiters    int
}

// Waiter is one queued contender captured in a snapshot.
type Waiter struct {
	Owner string
	TTL   time.Duration
	Seq   uint64
}

// Stats counts table activity. LostWakeups must stay zero: every queued
// waiter must be woken exactly once.
type Stats struct {
	Acquires    uint64
	Waits       uint64
	Releases    uint64
	Promotions  uint64
	Renewals    uint64
	Transfers   uint64
	Expirations uint64
	Restores    uint64
	LostWakeups uint64
}

// SnapshotSession is one session record captured in a snapshot. WaiterCount
// must equal len(Waiters); a mismatch makes the snapshot malformed.
type SnapshotSession struct {
	SessionID   string
	Owner       string
	Generation  uint64
	ExpiresAt   time.Time
	WaiterCount int
	Waiters     []Waiter
}

// Snapshot is a detached point-in-time copy of the table and its counters.
type Snapshot struct {
	Version  uint64
	Sessions []SnapshotSession
	Stats    Stats
}

type waiterRecord struct {
	owner string
	ttl   time.Duration
	seq   uint64
}

type sessionRecord struct {
	info    SessionInfo
	waiters []waiterRecord
}

// SessionLockTable owns the session records, the owner index, the waiter
// queues and the clock that every mutating operation shares.
type SessionLockTable struct {
	mu      sync.Mutex
	cfg     Config
	clock   Clock
	version uint64

	sessions map[string]*sessionRecord
	owners   map[string]string
	nextSeq  uint64

	stats Stats
}

// NewSessionLockTable builds an empty table. Zero-valued limits fall back to
// the package defaults; the returned object is always usable.
func NewSessionLockTable(cfg Config) *SessionLockTable {
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = DefaultMaxSessions
	}
	if cfg.MaxWaiters <= 0 {
		cfg.MaxWaiters = DefaultMaxWaiters
	}
	if cfg.DefaultTTL <= 0 {
		cfg.DefaultTTL = DefaultLeaseTTL
	}
	return &SessionLockTable{
		cfg:      cfg,
		clock:    time.Now,
		sessions: make(map[string]*sessionRecord),
		owners:   make(map[string]string),
	}
}

// Config returns the current limits.
func (t *SessionLockTable) Config() Config {
	return t.cfg
}

// Configure validates and replaces the limits. Invalid limits, or limits that
// the existing table and queues cannot fit into, must leave the table
// unchanged.
func (t *SessionLockTable) Configure(cfg Config) error {
	return errNotImplemented
}

// SetClock replaces the time source; a nil clock is rejected.
func (t *SessionLockTable) SetClock(clock Clock) error {
	return errNotImplemented
}

// Acquire grants a free or expired session to owner, or appends owner to the
// FIFO queue when another owner holds it. Re-acquiring a session already held
// by the same owner is idempotent: it must return the same generation and
// expiry and must not create a second record. An owner that already holds a
// different session is rejected with ErrOwnerOccupied.
func (t *SessionLockTable) Acquire(sessionID, owner string, ttl time.Duration) (AcquireResult, error) {
	return AcquireResult{}, errNotImplemented
}

// Release is accepted only from the current owner. When waiters exist the head
// waiter is promoted and the generation advances; otherwise the record and its
// owner index entry are removed.
func (t *SessionLockTable) Release(sessionID, owner string) (ReleaseResult, error) {
	return ReleaseResult{}, errNotImplemented
}

// Renew extends the lease of the current owner without changing the
// generation.
func (t *SessionLockTable) Renew(sessionID, owner string, ttl time.Duration) (SessionInfo, error) {
	return SessionInfo{}, errNotImplemented
}

// Transfer moves ownership to a new owner, advances the generation and
// removes the new owner from this session's waiter queue. The target must not
// already hold another session; the previous owner must not be able to
// release afterwards.
func (t *SessionLockTable) Transfer(sessionID, from, to string) (SessionInfo, error) {
	return SessionInfo{}, errNotImplemented
}

// Expire processes every session whose lease has elapsed. The head waiter is
// promoted when one exists, otherwise the record and its owner index entry are
// removed. It returns the number of elapsed leases.
func (t *SessionLockTable) Expire() (int, error) {
	return 0, errNotImplemented
}

// Query returns a detached view of a live session; an excluded or expired
// session reports false.
func (t *SessionLockTable) Query(sessionID string) (SessionInfo, bool) {
	return SessionInfo{}, false
}

// Waiters returns the FIFO owner names queued on a live session.
func (t *SessionLockTable) Waiters(sessionID string) ([]string, error) {
	return nil, errNotImplemented
}

// Snapshot returns a detached copy of the table sorted by session identifier,
// together with the counters.
func (t *SessionLockTable) Snapshot() Snapshot {
	return Snapshot{}
}

// Restore validates a whole snapshot and replaces the table atomically. Any
// inconsistency must be rejected as ErrBadSnapshot with no state change.
func (t *SessionLockTable) Restore(s Snapshot) error {
	return errNotImplemented
}

// Stats returns a copy of the counters.
func (t *SessionLockTable) Stats() Stats {
	return t.stats
}
