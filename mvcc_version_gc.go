package task

import (
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the version store.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrKeyMissing      = errors.New("key is not known")
	ErrKeyLimit        = errors.New("key capacity reached")
	ErrVersionLimit    = errors.New("version capacity reached for the key")
	ErrVersionMissing  = errors.New("no version is visible for the snapshot")
	ErrReadLimit       = errors.New("active read ceiling reached")
	ErrReadMissing     = errors.New("read snapshot is not active")
	ErrPendingLimit    = errors.New("pending compaction ceiling reached")
	ErrCompactMissing  = errors.New("pending compaction is not known")
	ErrCompactStale    = errors.New("pending compaction no longer matches the store")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// MVCCConfig bounds one version store.
type MVCCConfig struct {
	Retention         int // versions kept per key even when nothing reads them
	MaxKeys           int // keys the store may hold
	MaxVersionsPerKey int // versions one key may chain
	CompactBudget     int // versions one compaction pass may remove
	MaxReads          int // read snapshots that may be active at once
	MaxPending        int // compactions that may be prepared at once
}

// VersionRecord is one stored version of one key.
type VersionRecord struct {
	Key        string
	Seq        uint64 // store sequence the version was written at
	Value      string
	Generation uint64 // store generation when the version was written
}

// ValueRecord is the version a read sees.
type ValueRecord struct {
	Key   string
	Seq   uint64
	Value string
}

// ReadSnapshot is one active read snapshot.
type ReadSnapshot struct {
	Seq        uint64 // store sequence the reader sees
	Active     int    // readers holding the same sequence
	Generation uint64
}

// CompactToken identifies one prepared compaction.
type CompactToken struct {
	ID         string
	Watermark  uint64 // oldest active read sequence when prepared
	Candidates int    // versions the preparation found removable
}

// CompactReport is the outcome of one compaction pass.
type CompactReport struct {
	Examined       int
	Removed        int
	Remaining      int
	OldestSnapshot uint64
	BudgetLeft     int
	Generation     uint64
}

// MVCCStats counts the activity of one store.
type MVCCStats struct {
	Keys        int
	Versions    int
	ActiveReads int
	Writes      int64
	Reads       int64
	Removed     int64
	Compactions int64
	ReadMisses  int64
	Rejected    int64
	Generation  uint64
}

// MVCCAudit reconciles the version chains with the active read table.
type MVCCAudit struct {
	Keys           int
	Versions       int
	ActiveReads    int
	OldestSnapshot uint64
	Consistent     bool
	Generation     uint64
}

// version is one member of a key chain.
type version struct {
	seq   uint64
	value string
	gen   uint64
}

// compactStage is one prepared compaction.
type compactStage struct {
	id         string
	watermark  uint64
	candidates int
}

// MVCCVersionLedger arbitrates the version chains, the active read snapshots,
// the prepared compactions and the counters. Every version, every reader
// watermark and every compaction shares one write sequence and one generation.
type MVCCVersionLedger struct {
	cfg MVCCConfig

	mu         sync.Mutex
	generation uint64
	writeSeq   uint64
	sequence   uint64
	chain      map[string][]version
	reads      map[uint64]int
	pending    map[string]*compactStage
	stats      MVCCStats
}

// NewMVCCVersionLedger builds an empty store with the given bounds. The store
// starts at generation 1 with no key, no version and no active read.
func NewMVCCVersionLedger(cfg MVCCConfig) *MVCCVersionLedger {
	return &MVCCVersionLedger{
		cfg:        cfg,
		generation: 1,
		chain:      make(map[string][]version),
		reads:      make(map[uint64]int),
		pending:    make(map[string]*compactStage),
		stats:      MVCCStats{Generation: 1},
	}
}

// Config returns the bounds the store was built with.
func (m *MVCCVersionLedger) Config() MVCCConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// Generation reports the current store generation.
func (m *MVCCVersionLedger) Generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// WriteSeq reports the sequence of the latest accepted write.
func (m *MVCCVersionLedger) WriteSeq() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writeSeq
}

// OldestSnapshot reports the sequence of the oldest active read, or the next
// sequence when no read is active.
func (m *MVCCVersionLedger) OldestSnapshot() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.oldestLocked()
}

// ActiveReads reports how many distinct read sequences are active.
func (m *MVCCVersionLedger) ActiveReads() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.reads)
}

// PendingCompactions reports how many compactions are prepared but not
// committed.
func (m *MVCCVersionLedger) PendingCompactions() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

// KeyCount reports how many keys the store holds.
func (m *MVCCVersionLedger) KeyCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.chain)
}

// Keys reports every key in ascending order.
func (m *MVCCVersionLedger) Keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([]string, 0, len(m.chain))
	for key := range m.chain {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Versions reports how many versions one key holds.
func (m *MVCCVersionLedger) Versions(key string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.chain[key])
}

// Stats returns the counters of the store.
func (m *MVCCVersionLedger) Stats() MVCCStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// Reconcile compares the version chains with the active read table, the write
// sequence and the counters, and reports whether they agree.
func (m *MVCCVersionLedger) Reconcile() MVCCAudit {
	m.mu.Lock()
	defer m.mu.Unlock()
	audit := MVCCAudit{
		Keys:           len(m.chain),
		Versions:       m.totalVersionsLocked(),
		ActiveReads:    len(m.reads),
		OldestSnapshot: m.oldestLocked(),
		Consistent:     true,
		Generation:     m.generation,
	}
	for _, versions := range m.chain {
		last := uint64(0)
		for _, item := range versions {
			if item.seq <= last || item.seq > m.writeSeq {
				audit.Consistent = false
			}
			last = item.seq
		}
	}
	for seq := range m.reads {
		if seq == 0 || seq > m.writeSeq {
			audit.Consistent = false
		}
	}
	return audit
}

// Configure replaces the bounds without touching the version chains, the active
// reads or the write sequence. Every bound must be positive. Shrinking a bound
// below the current population is accepted: existing keys and versions are
// kept and the bound only limits later growth. A successful configuration
// advances the generation.
func (m *MVCCVersionLedger) Configure(cfg MVCCConfig) error {
	return errNotImplemented
}

// Write appends one version to a key chain. The key and the value must not be
// empty, a new key must stay within MaxKeys and a key chain must stay within
// MaxVersionsPerKey. Every accepted write advances the write sequence and the
// generation.
func (m *MVCCVersionLedger) Write(key, value string) (VersionRecord, error) {
	return VersionRecord{}, errNotImplemented
}

// Read reports the newest version of one key that is visible to the given store
// sequence. The sequence must be positive and must not exceed the current write
// sequence. A key without a visible version reports ErrVersionMissing.
func (m *MVCCVersionLedger) Read(key string, snapshotSeq uint64) (ValueRecord, error) {
	return ValueRecord{}, errNotImplemented
}

// ReadLatest reports the newest version of one key.
func (m *MVCCVersionLedger) ReadLatest(key string) (ValueRecord, error) {
	return ValueRecord{}, errNotImplemented
}

// ReadRaw reports every live version of one key in ascending sequence order.
// The chain is a copy: rewriting it leaves the store untouched.
func (m *MVCCVersionLedger) ReadRaw(key string) ([]VersionRecord, error) {
	return nil, errNotImplemented
}

// BeginRead registers one active read at the given store sequence. The sequence
// must be positive, must not exceed the current write sequence and at most
// MaxReads distinct sequences may be active at once. An accepted begin advances
// the generation.
func (m *MVCCVersionLedger) BeginRead(snapshotSeq uint64) (ReadSnapshot, error) {
	return ReadSnapshot{}, errNotImplemented
}

// EndRead drops one reader from an active read sequence. The sequence must be
// active. An accepted end advances the generation.
func (m *MVCCVersionLedger) EndRead(snapshotSeq uint64) error {
	return errNotImplemented
}

// Compact removes versions that are older than both the oldest active read and
// the newest Retention versions of their key, at most CompactBudget per pass.
// Removing never drops a version that an active read still needs and never
// leaves fewer than Retention versions. A pass that removes at least one
// version advances the generation.
func (m *MVCCVersionLedger) Compact() (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// BeginCompact prepares one compaction. The preparation records the current
// oldest read sequence and counts the versions that are removable under it; it
// changes no visible state and does not advance the generation. At most
// MaxPending preparations may be open at once.
func (m *MVCCVersionLedger) BeginCompact() (CompactToken, error) {
	return CompactToken{}, errNotImplemented
}

// CommitCompact applies one prepared compaction. Every candidate is re-judged
// against the current oldest read and the current retention; a candidate an
// active read now needs is spared. The token must still be known. An accepted
// commit advances the generation when it removes at least one version.
func (m *MVCCVersionLedger) CommitCompact(token CompactToken) (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// AbortCompact drops one prepared compaction and releases its slot.
func (m *MVCCVersionLedger) AbortCompact(token CompactToken) error {
	return errNotImplemented
}

// Reset drops every key, every version, every active read, every preparation
// and every counter, and returns the store to an empty state. The generation
// advances.
func (m *MVCCVersionLedger) Reset() error {
	return errNotImplemented
}

// Snapshot exports the whole store as opaque bytes. The payload carries the
// bounds, the write sequence, the version chains, the active reads and the
// counters.
func (m *MVCCVersionLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole store state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A snapshot taken by this
// store is always accepted, even when its version chains are longer than a
// retention bound configured after the snapshot; restoring must never prune
// versions down to that bound. Every rejected restore leaves the live store
// untouched.
func (m *MVCCVersionLedger) Restore(data []byte) error {
	return errNotImplemented
}

// oldestLocked reports the oldest active read sequence or the next sequence.
// The caller holds m.mu.
func (m *MVCCVersionLedger) oldestLocked() uint64 {
	oldest := uint64(0)
	for seq := range m.reads {
		if oldest == 0 || seq < oldest {
			oldest = seq
		}
	}
	if oldest == 0 {
		return m.writeSeq + 1
	}
	return oldest
}

// totalVersionsLocked counts every live version. The caller holds m.mu.
func (m *MVCCVersionLedger) totalVersionsLocked() int {
	total := 0
	for _, versions := range m.chain {
		total += len(versions)
	}
	return total
}
