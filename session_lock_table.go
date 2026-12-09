package task

import (
	"errors"
	"sort"
	"sync"
	"time"
)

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
	mu      sync.RWMutex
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
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cfg
}

// Configure validates and replaces the limits. Invalid limits, or limits that
// the existing table and queues cannot fit into, must leave the table
// unchanged.
func (t *SessionLockTable) Configure(cfg Config) error {
	if cfg.MaxSessions <= 0 || cfg.MaxWaiters <= 0 || cfg.DefaultTTL <= 0 {
		return ErrInvalidArgument
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.sessions) > cfg.MaxSessions {
		return ErrInvalidArgument
	}
	for _, rec := range t.sessions {
		if len(rec.waiters) > cfg.MaxWaiters {
			return ErrInvalidArgument
		}
	}
	t.cfg = cfg
	return nil
}

// SetClock replaces the time source; a nil clock is rejected.
func (t *SessionLockTable) SetClock(clock Clock) error {
	if clock == nil {
		return ErrInvalidArgument
	}
	t.mu.Lock()
	t.clock = clock
	t.mu.Unlock()
	return nil
}

func (t *SessionLockTable) nowLocked() time.Time {
	if t.clock == nil {
		return time.Now()
	}
	return t.clock()
}

func normalizeAcquireTTL(defaultTTL, ttl time.Duration) (time.Duration, error) {
	if ttl == 0 {
		return defaultTTL, nil
	}
	if ttl < 0 {
		return 0, ErrInvalidArgument
	}
	return ttl, nil
}

func waiterPosition(rec *sessionRecord, owner string) int {
	for i := range rec.waiters {
		if rec.waiters[i].owner == owner {
			return i + 1
		}
	}
	return 0
}

// promoteHeadLocked transfers the first queued waiter to the current owner.
// The caller must hold t.mu.
func (t *SessionLockTable) promoteHeadLocked(rec *sessionRecord, now time.Time) string {
	if len(rec.waiters) == 0 {
		return ""
	}
	head := rec.waiters[0]
	rec.waiters = append([]waiterRecord(nil), rec.waiters[1:]...)
	oldOwner := rec.info.Owner
	rec.info.Owner = head.owner
	rec.info.Generation++
	rec.info.ExpiresAt = now.Add(head.ttl)
	rec.info.Waiters = len(rec.waiters)
	if current, ok := t.owners[oldOwner]; ok && current == rec.info.SessionID {
		delete(t.owners, oldOwner)
	}
	t.owners[head.owner] = rec.info.SessionID
	t.stats.Promotions++
	return head.owner
}

// expireRecordLocked applies the same promote-or-remove transition used by
// Release. It reports whether the record had reached its expiry instant.
func (t *SessionLockTable) expireRecordLocked(rec *sessionRecord, now time.Time) bool {
	if rec.info.ExpiresAt.After(now) {
		return false
	}
	t.stats.Expirations++
	if len(rec.waiters) > 0 {
		t.promoteHeadLocked(rec, now)
		return true
	}
	delete(t.sessions, rec.info.SessionID)
	delete(t.owners, rec.info.Owner)
	return true
}

// Acquire grants a free or expired session to owner, or appends owner to the
// FIFO queue when another owner holds it. Re-acquiring a session already held
// by the same owner is idempotent: it must return the same generation and
// expiry and must not create a second record. An owner that already holds a
// different session is rejected with ErrOwnerOccupied.
func (t *SessionLockTable) Acquire(sessionID, owner string, ttl time.Duration) (AcquireResult, error) {
	if sessionID == "" || owner == "" {
		return AcquireResult{}, ErrInvalidArgument
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowLocked()
	effectiveTTL, err := normalizeAcquireTTL(t.cfg.DefaultTTL, ttl)
	if err != nil {
		return AcquireResult{}, err
	}

	rec, exists := t.sessions[sessionID]
	if exists && t.expireRecordLocked(rec, now) {
		rec, exists = t.sessions[sessionID]
	}

	if exists {
		if rec.info.Owner == owner {
			t.stats.Acquires++
			return AcquireResult{
				SessionID:  sessionID,
				Owner:      rec.info.Owner,
				Granted:    true,
				Generation: rec.info.Generation,
				ExpiresAt:  rec.info.ExpiresAt,
				Waiters:    rec.info.Waiters,
				Position:   0,
			}, nil
		}

		if position := waiterPosition(rec, owner); position != 0 {
			t.stats.Acquires++
			return AcquireResult{
				SessionID:  sessionID,
				Owner:      rec.info.Owner,
				Granted:    false,
				Generation: rec.info.Generation,
				ExpiresAt:  rec.info.ExpiresAt,
				Waiters:    rec.info.Waiters,
				Position:   position,
			}, nil
		}

		if currentSession, occupied := t.owners[owner]; occupied && currentSession != sessionID {
			return AcquireResult{}, ErrOwnerOccupied
		}
		if len(rec.waiters) >= t.cfg.MaxWaiters {
			return AcquireResult{}, ErrWaitQueueFull
		}

		t.nextSeq++
		rec.waiters = append(rec.waiters, waiterRecord{
			owner: owner,
			ttl:   effectiveTTL,
			seq:   t.nextSeq,
		})
		rec.info.Waiters = len(rec.waiters)
		t.stats.Waits++
		t.stats.Acquires++
		return AcquireResult{
			SessionID:  sessionID,
			Owner:      rec.info.Owner,
			Granted:    false,
			Generation: rec.info.Generation,
			ExpiresAt:  rec.info.ExpiresAt,
			Waiters:    rec.info.Waiters,
			Position:   len(rec.waiters),
		}, nil
	}

	if _, occupied := t.owners[owner]; occupied {
		return AcquireResult{}, ErrOwnerOccupied
	}
	if len(t.sessions) >= t.cfg.MaxSessions {
		return AcquireResult{}, ErrSessionTableFull
	}

	expiresAt := now.Add(effectiveTTL)
	rec = &sessionRecord{
		info: SessionInfo{
			SessionID:  sessionID,
			Owner:      owner,
			Generation: 1,
			ExpiresAt:  expiresAt,
			Waiters:    0,
		},
	}
	t.sessions[sessionID] = rec
	t.owners[owner] = sessionID
	t.stats.Acquires++
	return AcquireResult{
		SessionID:  sessionID,
		Owner:      owner,
		Granted:    true,
		Generation: 1,
		ExpiresAt:  expiresAt,
		Waiters:    0,
		Position:   0,
	}, nil
}

// Release is accepted only from the current owner. When waiters exist the head
// waiter is promoted and the generation advances; otherwise the record and
// its owner index entry are removed.
func (t *SessionLockTable) Release(sessionID, owner string) (ReleaseResult, error) {
	if sessionID == "" || owner == "" {
		return ReleaseResult{}, ErrInvalidArgument
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowLocked()

	rec, exists := t.sessions[sessionID]
	if !exists {
		return ReleaseResult{}, ErrSessionAbsent
	}
	if t.expireRecordLocked(rec, now) {
		return ReleaseResult{}, ErrSessionAbsent
	}
	if rec.info.Owner != owner {
		return ReleaseResult{}, ErrHolderMismatch
	}

	t.stats.Releases++
	result := ReleaseResult{
		SessionID:  sessionID,
		Released:   true,
		Generation: rec.info.Generation,
		Waiters:    len(rec.waiters),
	}

	if len(rec.waiters) > 0 {
		result.Promoted = t.promoteHeadLocked(rec, now)
		result.Generation = rec.info.Generation
		result.Waiters = rec.info.Waiters
		return result, nil
	}

	delete(t.sessions, sessionID)
	delete(t.owners, owner)
	return result, nil
}

// Renew extends the lease of the current owner without changing the
// generation.
func (t *SessionLockTable) Renew(sessionID, owner string, ttl time.Duration) (SessionInfo, error) {
	if sessionID == "" || owner == "" || ttl <= 0 {
		return SessionInfo{}, ErrInvalidArgument
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowLocked()

	rec, exists := t.sessions[sessionID]
	if !exists {
		return SessionInfo{}, ErrSessionAbsent
	}
	if t.expireRecordLocked(rec, now) {
		return SessionInfo{}, ErrSessionAbsent
	}
	if rec.info.Owner != owner {
		return SessionInfo{}, ErrHolderMismatch
	}

	rec.info.ExpiresAt = now.Add(ttl)
	t.stats.Renewals++
	return rec.info, nil
}

// Transfer moves ownership to a new owner, advances the generation and
// removes the new owner from this session's waiter queue. The target must not
// already hold another session; the previous owner must not be able to
// release afterwards.
func (t *SessionLockTable) Transfer(sessionID, from, to string) (SessionInfo, error) {
	if sessionID == "" || from == "" || to == "" || from == to {
		return SessionInfo{}, ErrInvalidArgument
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowLocked()

	rec, exists := t.sessions[sessionID]
	if !exists {
		return SessionInfo{}, ErrSessionAbsent
	}
	if t.expireRecordLocked(rec, now) {
		return SessionInfo{}, ErrSessionAbsent
	}
	if rec.info.Owner != from {
		return SessionInfo{}, ErrHolderMismatch
	}
	if currentSession, occupied := t.owners[to]; occupied && currentSession != sessionID {
		return SessionInfo{}, ErrOwnerOccupied
	}

	if index := waiterPosition(rec, to); index != 0 {
		rec.waiters = append(rec.waiters[:index-1], rec.waiters[index:]...)
		rec.info.Waiters = len(rec.waiters)
	}

	delete(t.owners, from)
	t.owners[to] = sessionID
	rec.info.Owner = to
	rec.info.Generation++
	t.stats.Transfers++
	return rec.info, nil
}

// Expire processes every session whose lease has elapsed. The head waiter is
// promoted when one exists, otherwise the record and its owner index entry are
// removed. It returns the number of elapsed leases.
func (t *SessionLockTable) Expire() (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowLocked()

	expired := 0
	for _, rec := range t.sessions {
		if t.expireRecordLocked(rec, now) {
			expired++
		}
	}
	return expired, nil
}

// Query returns a detached view of a live session; an excluded or expired
// session reports false.
func (t *SessionLockTable) Query(sessionID string) (SessionInfo, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	rec, exists := t.sessions[sessionID]
	now := t.nowLocked()
	if !exists || !rec.info.ExpiresAt.After(now) {
		return SessionInfo{}, false
	}
	return rec.info, true
}

// Waiters returns the FIFO owner names queued on a live session.
func (t *SessionLockTable) Waiters(sessionID string) ([]string, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	rec, exists := t.sessions[sessionID]
	if !exists {
		return nil, ErrSessionAbsent
	}
	now := t.nowLocked()
	if !rec.info.ExpiresAt.After(now) {
		return nil, ErrSessionAbsent
	}

	names := make([]string, len(rec.waiters))
	for i, waiter := range rec.waiters {
		names[i] = waiter.owner
	}
	return names, nil
}

// Snapshot returns a detached copy of the table sorted by session identifier,
// together with the counters.
func (t *SessionLockTable) Snapshot() Snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()

	sessions := make([]SnapshotSession, 0, len(t.sessions))
	for _, rec := range t.sessions {
		waiters := make([]Waiter, len(rec.waiters))
		for i, waiter := range rec.waiters {
			waiters[i] = Waiter{
				Owner: waiter.owner,
				TTL:   waiter.ttl,
				Seq:   waiter.seq,
			}
		}
		sessions = append(sessions, SnapshotSession{
			SessionID:   rec.info.SessionID,
			Owner:       rec.info.Owner,
			Generation:  rec.info.Generation,
			ExpiresAt:   rec.info.ExpiresAt,
			WaiterCount: len(waiters),
			Waiters:     waiters,
		})
	}
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].SessionID < sessions[j].SessionID
	})

	return Snapshot{
		Version:  t.version,
		Sessions: sessions,
		Stats:    t.stats,
	}
}

type restoredTable struct {
	sessions map[string]*sessionRecord
	owners   map[string]string
	nextSeq  uint64
	stats    Stats
	version  uint64
}

func validateAndBuildSnapshot(s Snapshot, cfg Config, now time.Time) (*restoredTable, error) {
	if len(s.Sessions) > cfg.MaxSessions {
		return nil, ErrBadSnapshot
	}
	if s.Stats.LostWakeups != 0 {
		return nil, ErrBadSnapshot
	}

	sessions := make(map[string]*sessionRecord, len(s.Sessions))
	owners := make(map[string]string, len(s.Sessions))
	seenSessions := make(map[string]struct{}, len(s.Sessions))
	seenOwners := make(map[string]string, len(s.Sessions))
	var nextSeq uint64

	for _, session := range s.Sessions {
		if session.SessionID == "" || session.Owner == "" || session.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := seenSessions[session.SessionID]; duplicate {
			return nil, ErrBadSnapshot
		}
		seenSessions[session.SessionID] = struct{}{}
		if previous, duplicate := seenOwners[session.Owner]; duplicate && previous != session.SessionID {
			return nil, ErrBadSnapshot
		}
		seenOwners[session.Owner] = session.SessionID
		if !session.ExpiresAt.After(now) {
			return nil, ErrBadSnapshot
		}
		if session.WaiterCount != len(session.Waiters) || len(session.Waiters) > cfg.MaxWaiters {
			return nil, ErrBadSnapshot
		}

		waiters := make([]waiterRecord, len(session.Waiters))
		seenWaiters := make(map[string]struct{}, len(session.Waiters))
		var previousSeq uint64
		for i, waiter := range session.Waiters {
			if waiter.Owner == "" || waiter.Owner == session.Owner || waiter.TTL <= 0 {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := seenWaiters[waiter.Owner]; duplicate {
				return nil, ErrBadSnapshot
			}
			seenWaiters[waiter.Owner] = struct{}{}
			if waiter.Seq == 0 || waiter.Seq <= previousSeq {
				return nil, ErrBadSnapshot
			}
			previousSeq = waiter.Seq
			if waiter.Seq > nextSeq {
				nextSeq = waiter.Seq
			}
			waiters[i] = waiterRecord{
				owner: waiter.Owner,
				ttl:   waiter.TTL,
				seq:   waiter.Seq,
			}
		}

		sessions[session.SessionID] = &sessionRecord{
			info: SessionInfo{
				SessionID:  session.SessionID,
				Owner:      session.Owner,
				Generation: session.Generation,
				ExpiresAt:  session.ExpiresAt,
				Waiters:    len(waiters),
			},
			waiters: waiters,
		}
		owners[session.Owner] = session.SessionID
	}

	stats := s.Stats
	stats.Restores++
	return &restoredTable{
		sessions: sessions,
		owners:   owners,
		nextSeq:  nextSeq,
		stats:    stats,
		version:  s.Version,
	}, nil
}

// Restore validates a whole snapshot and replaces the table atomically. Any
// inconsistency must be rejected as ErrBadSnapshot with no state change.
func (t *SessionLockTable) Restore(s Snapshot) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	restored, err := validateAndBuildSnapshot(s, t.cfg, t.nowLocked())
	if err != nil {
		return err
	}

	t.sessions = restored.sessions
	t.owners = restored.owners
	t.nextSeq = restored.nextSeq
	t.stats = restored.stats
	t.version = restored.version
	return nil
}

// Stats returns a copy of the counters.
func (t *SessionLockTable) Stats() Stats {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.stats
}
