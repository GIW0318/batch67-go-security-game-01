package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the retention enforcer.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrPartitionExists  = errors.New("partition already exists")
	ErrPartitionMissing = errors.New("partition is not known")
	ErrPartitionLimit   = errors.New("partition capacity reached")
	ErrAlreadyFrozen    = errors.New("partition is already frozen")
	ErrPartitionFrozen  = errors.New("partition is frozen")
	ErrNotExpired       = errors.New("partition is still within retention")
	ErrDeleteOpen       = errors.New("partition already has a prepared delete")
	ErrPendingLimit     = errors.New("prepared delete ceiling reached")
	ErrDeleteMissing    = errors.New("delete token is not known")
	ErrDeleteStale      = errors.New("prepared delete no longer matches the partition")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Partition states kept by the enforcer.
const (
	PartitionLive   = "live"
	PartitionFrozen = "frozen"
)

// RetentionConfig bounds one retention enforcer.
type RetentionConfig struct {
	Retention     int // newest partition generations that stay within retention
	BatchShards   int // shards one expiry pass may delete
	MaxPartitions int // partitions the enforcer may hold
	MaxPending    int // prepared deletes that may be open at once
}

// PartitionInfo is the visible state of one partition.
type PartitionInfo struct {
	ID         string
	Generation uint64 // insertion generation used by the retention watermark
	Shards     int
	Frozen     bool
	State      string
}

// PutReceipt is the outcome of one accepted partition insertion.
type PutReceipt struct {
	PartitionID        string
	Generation         uint64
	Shards             int
	Partitions         int
	Watermark          uint64
	EnforcerGeneration uint64
}

// FreezeReceipt is the outcome of one accepted freeze.
type FreezeReceipt struct {
	PartitionID string
	Frozen      bool
	Generation  uint64
}

// DeleteToken identifies one prepared delete.
type DeleteToken struct {
	ID                 string
	PartitionID        string
	Generation         uint64
	EnforcerGeneration uint64
	Frozen             bool
}

// DeleteReceipt is the outcome of one accepted delete.
type DeleteReceipt struct {
	PartitionID string
	Shards      int
	Remaining   int
	Watermark   uint64
	Generation  uint64
}

// ExpireReport is the outcome of one bounded expiry pass.
type ExpireReport struct {
	Examined      int
	Deleted       int
	Retained      int // partitions kept because they are frozen or still retained
	ShardsDeleted int
	BudgetLeft    int
	Watermark     uint64
	Generation    uint64
}

// EnforcerStats counts the activity of one enforcer.
type EnforcerStats struct {
	Partitions  int
	Frozen      int
	Shards      int
	Puts        int64
	Expirations int64
	Deletes     int64
	Rejected    int64
	Watermark   uint64
	Generation  uint64
}

// EnforcerAudit reconciles the partition table with the retention watermark.
type EnforcerAudit struct {
	Partitions int
	Frozen     int
	Shards     int
	Watermark  uint64
	Consistent bool
	Generation uint64
}

// partitionNode is one partition plus its insertion order.
type partitionNode struct {
	info PartitionInfo
}

// deletePrep is one prepared delete.
type deletePrep struct {
	id                 string
	partitionID        string
	generation         uint64
	enforcerGeneration uint64
}

// RetentionEnforcer arbitrates the partition table, the insertion generations,
// the retention watermark, the frozen flags and the prepared deletes. Expiry,
// explicit deletes and two-phase deletes share one watermark and one generation.
type RetentionEnforcer struct {
	cfg RetentionConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	parts      map[string]*partitionNode
	order      []string
	pending    map[string]*deletePrep
	byPart     map[string]string
	stats      EnforcerStats
}

// NewRetentionEnforcer builds an empty enforcer with the given bounds. The
// enforcer starts at generation 1 with no partitions and watermark 0.
func NewRetentionEnforcer(cfg RetentionConfig) *RetentionEnforcer {
	return &RetentionEnforcer{
		cfg:        cfg,
		generation: 1,
		parts:      make(map[string]*partitionNode),
		pending:    make(map[string]*deletePrep),
		byPart:     make(map[string]string),
		stats:      EnforcerStats{Generation: 1},
	}
}

// Config returns the bounds the enforcer was built with.
func (e *RetentionEnforcer) Config() RetentionConfig {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// Generation reports the current enforcer generation.
func (e *RetentionEnforcer) Generation() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.generation
}

// Retention reports how many newest partition generations stay within retention.
func (e *RetentionEnforcer) Retention() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg.Retention
}

// Watermark reports the oldest partition generation that is still within
// retention, or zero when no partition exists.
func (e *RetentionEnforcer) Watermark() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.watermarkLocked()
}

// PartitionCount reports how many partitions the enforcer holds.
func (e *RetentionEnforcer) PartitionCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.parts)
}

// ShardCount reports how many shards the live partitions hold.
func (e *RetentionEnforcer) ShardCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.shardCountLocked()
}

// FrozenCount reports how many partitions are frozen.
func (e *RetentionEnforcer) FrozenCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.frozenCountLocked()
}

// Remaining reports how many partitions remain.
func (e *RetentionEnforcer) Remaining() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.parts)
}

// PendingDeletes reports how many deletes are prepared but not committed.
func (e *RetentionEnforcer) PendingDeletes() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.pending)
}

// Partition reports one partition.
func (e *RetentionEnforcer) Partition(partitionID string) (PartitionInfo, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	node, ok := e.parts[partitionID]
	if !ok {
		return PartitionInfo{}, false
	}
	return partitionViewLocked(node), true
}

// Partitions reports every partition in insertion generation order.
func (e *RetentionEnforcer) Partitions() []PartitionInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	infos := make([]PartitionInfo, 0, len(e.parts))
	for _, partitionID := range e.order {
		if node, ok := e.parts[partitionID]; ok {
			infos = append(infos, partitionViewLocked(node))
		}
	}
	return infos
}

// PartitionIDs reports every partition identifier in insertion generation order.
func (e *RetentionEnforcer) PartitionIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := make([]string, 0, len(e.parts))
	for _, partitionID := range e.order {
		if _, ok := e.parts[partitionID]; ok {
			ids = append(ids, partitionID)
		}
	}
	return ids
}

// PartitionView reports every partition in insertion generation order. The view
// is a copy and does not alias the partition table.
func (e *RetentionEnforcer) PartitionView() []PartitionInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	view := make([]PartitionInfo, 0, len(e.parts))
	for _, partitionID := range e.order {
		if node, ok := e.parts[partitionID]; ok {
			view = append(view, partitionViewLocked(node))
		}
	}
	return view
}

// Stats returns the counters of the enforcer.
func (e *RetentionEnforcer) Stats() EnforcerStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats
}

// Audit compares the partition table with the retention watermark, and reports
// whether they agree.
func (e *RetentionEnforcer) Audit() EnforcerAudit {
	e.mu.Lock()
	defer e.mu.Unlock()
	audit := EnforcerAudit{
		Partitions: len(e.parts),
		Frozen:     e.frozenCountLocked(),
		Shards:     e.shardCountLocked(),
		Watermark:  e.watermarkLocked(),
		Consistent: true,
		Generation: e.generation,
	}
	seen := make(map[string]struct{}, len(e.order))
	for _, partitionID := range e.order {
		node, ok := e.parts[partitionID]
		if !ok {
			continue
		}
		if _, ok := seen[partitionID]; ok {
			audit.Consistent = false
		}
		seen[partitionID] = struct{}{}
		if node.info.Generation == 0 || node.info.Shards <= 0 {
			audit.Consistent = false
		}
		if node.info.Frozen && node.info.State != PartitionFrozen {
			audit.Consistent = false
		}
		if !node.info.Frozen && node.info.State != PartitionLive {
			audit.Consistent = false
		}
	}
	if len(seen) != len(e.parts) {
		audit.Consistent = false
	}
	return audit
}

// Configure replaces the bounds without touching partitions, frozen flags or
// prepared deletes. Every bound must be positive and MaxPartitions must not fall
// below the number of live partitions. Shrinking Retention or BatchShards is
// accepted. A successful configuration advances the generation.
func (e *RetentionEnforcer) Configure(cfg RetentionConfig) error {
	return errNotImplemented
}

// Put inserts one partition with the given shard count. The identifier must not
// be empty, the shard count must be positive and fit one expiry batch, the
// identifier must not exist already and the partition capacity must not be
// reached. The partition receives the next insertion generation. An accepted
// insertion advances the generation and the watermark.
func (e *RetentionEnforcer) Put(partitionID string, shards int) (PutReceipt, error) {
	return PutReceipt{}, errNotImplemented
}

// Freeze marks one partition frozen. An unknown partition reports
// ErrPartitionMissing and a frozen partition reports ErrAlreadyFrozen. A frozen
// partition is never deleted, neither by expiry nor by an explicit delete. An
// accepted freeze advances the generation.
func (e *RetentionEnforcer) Freeze(partitionID string) (FreezeReceipt, error) {
	return FreezeReceipt{}, errNotImplemented
}

// Delete removes one partition that is past the retention watermark. A frozen
// partition reports ErrPartitionFrozen, a partition still within retention
// reports ErrNotExpired and an unknown partition reports ErrPartitionMissing. An
// accepted delete advances the generation.
func (e *RetentionEnforcer) Delete(partitionID string) (DeleteReceipt, error) {
	return DeleteReceipt{}, errNotImplemented
}

// BeginDelete prepares one delete without changing the partition table. It
// records the partition, its insertion generation and the current enforcer
// generation. A frozen or not-yet-expired partition is rejected. A partition may
// have only one preparation open and at most MaxPending preparations may be open
// at once. Preparation advances neither the revision nor the generation.
func (e *RetentionEnforcer) BeginDelete(partitionID string) (DeleteToken, error) {
	return DeleteToken{}, errNotImplemented
}

// CommitDelete applies one prepared delete. The partition must still exist, must
// still not be frozen and must still be past the retention watermark; otherwise
// the commit is rejected with ErrDeleteStale and the enforcer is left untouched.
// An accepted commit advances the generation.
func (e *RetentionEnforcer) CommitDelete(token DeleteToken) (DeleteReceipt, error) {
	return DeleteReceipt{}, errNotImplemented
}

// AbortDelete drops one prepared delete and releases its slot.
func (e *RetentionEnforcer) AbortDelete(token DeleteToken) error {
	return errNotImplemented
}

// Expire walks partitions in insertion generation order and deletes those past
// the retention watermark that are not frozen, deleting at most BatchShards
// shards per pass. Frozen partitions and partitions still within retention are
// retained and counted. A pass that deletes anything advances the generation.
func (e *RetentionEnforcer) Expire() (ExpireReport, error) {
	return ExpireReport{}, errNotImplemented
}

// Snapshot exports the whole enforcer as opaque bytes.
func (e *RetentionEnforcer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole enforcer state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot and leaves the live enforcer
// untouched.
func (e *RetentionEnforcer) Restore(data []byte) error {
	return errNotImplemented
}

// watermarkLocked derives the oldest retained insert generation. The caller
// holds e.mu.
func (e *RetentionEnforcer) watermarkLocked() uint64 {
	if e.sequence == 0 {
		return 0
	}
	retention := uint64(e.cfg.Retention)
	if retention == 0 || e.sequence <= retention {
		return 1
	}
	return e.sequence - retention + 1
}

// shardCountLocked counts the shards of all live partitions. The caller holds
// e.mu.
func (e *RetentionEnforcer) shardCountLocked() int {
	shards := 0
	for _, node := range e.parts {
		shards += node.info.Shards
	}
	return shards
}

// frozenCountLocked counts frozen partitions. The caller holds e.mu.
func (e *RetentionEnforcer) frozenCountLocked() int {
	frozen := 0
	for _, node := range e.parts {
		if node.info.Frozen {
			frozen++
		}
	}
	return frozen
}

// partitionViewLocked builds one visible partition record. The caller holds
// e.mu.
func partitionViewLocked(node *partitionNode) PartitionInfo {
	info := node.info
	if info.Frozen {
		info.State = PartitionFrozen
	} else {
		info.State = PartitionLive
	}
	return info
}
