package task

import (
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the replica set ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrReplicaMissing  = errors.New("replica is not part of the set")
	ErrEntryMissing    = errors.New("key is not stored")
	ErrCapacity        = errors.New("key capacity reached")
	ErrStaleGeneration = errors.New("generation is no longer current")
	ErrTicketMissing   = errors.New("write ticket is not pending")
	ErrTicketSpent     = errors.New("write ticket was already resolved")
	ErrSealed          = errors.New("replica set is sealed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Replica states kept by the ledger.
const (
	ReplicaActive = "active"
	ReplicaSealed = "sealed"
)

// ReplicaSetConfig bounds one replica set. Replicas is the number of active
// replicas the set keeps, MaxKeys is how many distinct keys the set may hold
// and SealBudget is how many pending write reservations one sealing pass may
// settle.
type ReplicaSetConfig struct {
	Replicas   int
	MaxKeys    int
	SealBudget int
}

// ReplicaInfo is the visible state of one replica.
type ReplicaInfo struct {
	Replica    int
	State      string
	Watermark  uint64
	Entries    int
	Generation uint64
}

// ReplicaEntry is the visible state of one stored key.
type ReplicaEntry struct {
	Key        string
	Value      string
	Sequence   uint64
	Copies     int
	Generation uint64
}

// WriteReceipt is the outcome of one accepted write.
type WriteReceipt struct {
	Key        string
	Sequence   uint64
	Copies     int
	Watermark  uint64
	Generation uint64
}

// WriteTicket is one reserved write that has not been applied yet.
type WriteTicket struct {
	Key        string
	Value      string
	Sequence   uint64
	Generation uint64
}

// SealReport is the outcome of one bounded sealing pass.
type SealReport struct {
	Settled    int
	Pending    int
	Sealed     bool
	Watermark  uint64
	Generation uint64
}

// ReplicaAudit reconciles the key index with the replica copies.
type ReplicaAudit struct {
	Replicas   int
	Active     int
	Keys       int
	Indexed    int
	Orphaned   int
	Consistent bool
	Watermark  uint64
	Generation uint64
}

// ReplicaSetStats counts the activity of one replica set. Keys, Replicas,
// Active, Watermark and Generation are live aggregates; Writes counts accepted
// Write and WriteThrough calls, Tickets counts opened reservations and Commits
// counts reservations that were committed.
type ReplicaSetStats struct {
	Keys          int
	Replicas      int
	Active        int
	Writes        int64
	Deletes       int64
	Shrinks       int64
	Commits       int64
	Tickets       int64
	Migrated      int64
	MigratedBytes int64
	Rejected      int64
	Watermark     uint64
	Generation    uint64
}

// replicaCopy is one stored value on one replica.
type replicaCopy struct {
	value    string
	sequence uint64
}

// replicaRecord is one replica and the copies it holds.
type replicaRecord struct {
	id         int
	state      string
	watermark  uint64
	generation uint64
	copies     map[string]*replicaCopy
}

// replicaSetEntry is one key as seen by callers, plus the per-replica copies
// that back it.
type replicaSetEntry struct {
	key        string
	value      string
	sequence   uint64
	generation uint64
	copies     map[int]uint64
}

// ReplicaSetLedger arbitrates replica membership, key copies, the commit
// watermark and the generation shared by every path.
type ReplicaSetLedger struct {
	cfg ReplicaSetConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	watermark  uint64
	sealed     bool
	replicas   map[int]*replicaRecord
	index      map[string]*replicaSetEntry
	tickets    map[uint64]*WriteTicket
	stats      ReplicaSetStats
}

// NewReplicaSetLedger builds a set with cfg.Replicas active replicas,
// generation 1, sequence 0, commit watermark 0 and no keys. A non-positive
// replica count is treated as one replica.
func NewReplicaSetLedger(cfg ReplicaSetConfig) *ReplicaSetLedger {
	replicas := cfg.Replicas
	if replicas < 1 {
		replicas = 1
	}
	cfg.Replicas = replicas
	ledger := &ReplicaSetLedger{
		cfg:        cfg,
		generation: 1,
		replicas:   make(map[int]*replicaRecord),
		index:      make(map[string]*replicaSetEntry),
		tickets:    make(map[uint64]*WriteTicket),
	}
	for id := 1; id <= replicas; id++ {
		ledger.replicas[id] = &replicaRecord{
			id:         id,
			state:      ReplicaActive,
			generation: 1,
			copies:     make(map[string]*replicaCopy),
		}
	}
	ledger.stats = ReplicaSetStats{
		Replicas:   replicas,
		Active:     replicas,
		Generation: 1,
	}
	return ledger
}

// Config returns the bounds the ledger was built with.
func (r *ReplicaSetLedger) Config() ReplicaSetConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Generation reports the current replica set generation.
func (r *ReplicaSetLedger) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// Replicas reports how many replicas are active.
func (r *ReplicaSetLedger) Replicas() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	active := 0
	for _, replica := range r.replicas {
		if replica.state == ReplicaActive {
			active++
		}
	}
	return active
}

// ReplicaState reports one replica, including replicas that were removed by a
// shrink and have not been dropped yet.
func (r *ReplicaSetLedger) ReplicaState(replica int) (ReplicaInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.replicas[replica]
	if !ok {
		return ReplicaInfo{}, false
	}
	return ReplicaInfo{
		Replica:    record.id,
		State:      record.state,
		Watermark:  record.watermark,
		Entries:    len(record.copies),
		Generation: record.generation,
	}, true
}

// ReplicaStates reports every replica in ascending replica number order.
func (r *ReplicaSetLedger) ReplicaStates() []ReplicaInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]int, 0, len(r.replicas))
	for id := range r.replicas {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	states := make([]ReplicaInfo, 0, len(ids))
	for _, id := range ids {
		record := r.replicas[id]
		states = append(states, ReplicaInfo{
			Replica:    record.id,
			State:      record.state,
			Watermark:  record.watermark,
			Entries:    len(record.copies),
			Generation: record.generation,
		})
	}
	return states
}

// ReplicaWatermark reports how far one replica has applied writes.
func (r *ReplicaSetLedger) ReplicaWatermark(replica int) (uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.replicas[replica]
	if !ok {
		return 0, false
	}
	return record.watermark, true
}

// Watermark reports the commit watermark: the highest sequence every active
// replica has applied.
func (r *ReplicaSetLedger) Watermark() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.watermark
}

// Entry reports one stored key.
func (r *ReplicaSetLedger) Entry(key string) (ReplicaEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.index[key]
	if !ok {
		return ReplicaEntry{}, false
	}
	copies := 0
	for id, sequence := range entry.copies {
		record, exists := r.replicas[id]
		if !exists || record.state != ReplicaActive {
			continue
		}
		if sequence == entry.sequence {
			copies++
		}
	}
	return ReplicaEntry{
		Key:        entry.key,
		Value:      entry.value,
		Sequence:   entry.sequence,
		Copies:     copies,
		Generation: entry.generation,
	}, true
}

// Keys reports every stored key in ascending order.
func (r *ReplicaSetLedger) Keys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := make([]string, 0, len(r.index))
	for key := range r.index {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Pending reports how many write reservations are waiting for a commit or an
// abort.
func (r *ReplicaSetLedger) Pending() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tickets)
}

// Sealed reports whether the set currently refuses writes.
func (r *ReplicaSetLedger) Sealed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sealed
}

// Stats returns the counters of the ledger.
func (r *ReplicaSetLedger) Stats() ReplicaSetStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := r.stats
	stats.Keys = len(r.index)
	stats.Replicas = len(r.replicas)
	stats.Active = 0
	for _, replica := range r.replicas {
		if replica.state == ReplicaActive {
			stats.Active++
		}
	}
	stats.Watermark = r.watermark
	stats.Generation = r.generation
	return stats
}

// Configure replaces the bounds without touching stored keys. Every bound must
// be positive and MaxKeys must not be smaller than the number of stored keys.
// Growing the set adds empty replicas at the current commit watermark.
// Shrinking the set is accepted: the highest numbered replicas are removed and
// every key that only those replicas hold is copied to the retained replicas
// before they are dropped. Every accepted configuration advances the
// generation, stamps every retained replica with the new generation and
// reopens a sealed set.
func (r *ReplicaSetLedger) Configure(cfg ReplicaSetConfig) error {
	return ErrNotImplemented
}

// Write stores one value on every active replica. The key and the value must
// not be empty, a new key must stay within MaxKeys and a sealed set rejects
// writes. An accepted write advances the sequence, copies the value to every
// active replica, advances the commit watermark to the new sequence and stamps
// the entry with the current generation.
func (r *ReplicaSetLedger) Write(key, value string) (WriteReceipt, error) {
	return WriteReceipt{}, ErrNotImplemented
}

// Delete removes one key from every replica and from the index. The key must
// not be empty. A key that is not stored reports false and changes nothing.
func (r *ReplicaSetLedger) Delete(key string) (bool, error) {
	return false, ErrNotImplemented
}

// WriteThrough stores one value on one explicit replica under an explicit
// generation. The generation must equal the current set generation, the
// replica must be active, the key and value must not be empty and a new key
// must stay within MaxKeys. An accepted write advances the sequence and that
// replica's watermark but not the commit watermark.
func (r *ReplicaSetLedger) WriteThrough(replica int, key, value string, generation uint64) (WriteReceipt, error) {
	return WriteReceipt{}, ErrNotImplemented
}

// BeginWrite reserves the next sequence for one key and value without touching
// any replica. The key and value must not be empty, a new key must stay within
// MaxKeys and a sealed set rejects reservations. The ticket records the
// reserved sequence and the current generation.
func (r *ReplicaSetLedger) BeginWrite(key, value string) (WriteTicket, error) {
	return WriteTicket{}, ErrNotImplemented
}

// CommitWrite applies one reserved write. The ticket must still be pending,
// its generation must still be current and every replica it targets must still
// be active; otherwise the ticket is dropped and rejected. A ticket that was
// already committed or aborted is rejected as spent. An accepted commit writes
// the value to every active replica and advances the commit watermark.
func (r *ReplicaSetLedger) CommitWrite(ticket WriteTicket) (WriteReceipt, error) {
	return WriteReceipt{}, ErrNotImplemented
}

// AbortWrite drops one pending reservation without touching any replica. A
// ticket that is unknown or already resolved is rejected.
func (r *ReplicaSetLedger) AbortWrite(ticket WriteTicket) error {
	return ErrNotImplemented
}

// Seal settles at most SealBudget pending reservations, oldest first, by
// aborting them, and seals the set once no reservation is left. A sealed set
// keeps answering reads but rejects writes, write-through writes, reservations
// and commits. Sealing an already sealed set is rejected.
func (r *ReplicaSetLedger) Seal() (SealReport, error) {
	return SealReport{}, ErrNotImplemented
}

// Audit reconciles the key index with the replica copies: every stored key must
// be held by at least one active replica, every indexed copy must point at a
// key that still exists and every replica watermark must not exceed the
// sequence it holds.
func (r *ReplicaSetLedger) Audit() (ReplicaAudit, error) {
	return ReplicaAudit{}, ErrNotImplemented
}

// Snapshot exports the ledger as opaque bytes.
func (r *ReplicaSetLedger) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// snapshot older than the current generation is rejected, a malformed payload
// is rejected and both leave the current state untouched.
func (r *ReplicaSetLedger) Restore(data []byte) error {
	return ErrNotImplemented
}
