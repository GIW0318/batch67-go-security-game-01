package task

import (
	"errors"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Replica rebuild states kept by the scheduler.
const (
	ReplicaQueued     = "queued"
	ReplicaRebuilding = "rebuilding"
	ReplicaRebuilt    = "rebuilt"
	ReplicaComplete   = "complete"
	ReplicaDetached   = "detached"
)

// Errors reported by the rebuild scheduler.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrReplicaMissing     = errors.New("replica is not known")
	ErrReplicaExists      = errors.New("replica is already registered")
	ErrReplicaLimit       = errors.New("replica capacity reached")
	ErrQueueLimit         = errors.New("rebuild queue capacity reached")
	ErrReplicaState       = errors.New("replica is not in a usable state")
	ErrStaleHandle        = errors.New("replica handle is no longer current")
	ErrStaleSnapshot      = errors.New("snapshot no longer matches the rebuild ledger")
	ErrGenerationRollback = errors.New("snapshot generation moves backwards")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// RebuildConfig bounds one rebuild scheduler. BatchBlocks is the number of
// blocks one rebuild call may copy, MaxReplicas the number of replica records
// the scheduler may hold, MaxQueue the number of replicas waiting for their
// first batch and SealBudget the completed replica records one seal pass may
// drop.
type RebuildConfig struct {
	BatchBlocks int
	MaxReplicas int
	MaxQueue    int
	SealBudget  int
}

// ReplicaHandle identifies one incarnation of one replica. A reused slot gets a
// new incarnation, so a handle issued before the reuse stops being current.
type ReplicaHandle struct {
	ReplicaID   string
	Incarnation uint64
}

// ReplicaState is the visible rebuild progress of one replica.
type ReplicaState struct {
	ReplicaID   string
	Blocks      int
	Rebuilt     int
	State       string
	Incarnation uint64
	Revision    uint64
}

// BatchReport is the outcome of one accepted rebuild batch.
type BatchReport struct {
	ReplicaID   string
	Incarnation uint64
	Batch       int // blocks copied by this call
	Rebuilt     int // blocks copied so far
	Remaining   int // blocks still missing
	Blocks      int
	Revision    uint64
	Generation  uint64
}

// CompleteReport is the outcome of one accepted completion.
type CompleteReport struct {
	ReplicaID   string
	Incarnation uint64
	Blocks      int
	Revision    uint64
	Generation  uint64
}

// ReattachReport is the outcome of one accepted slot reuse.
type ReattachReport struct {
	ReplicaID   string
	Previous    uint64
	Incarnation uint64
	Blocks      int
	Generation  uint64
}

// SealReport is the outcome of one bounded pass over completed replica
// records.
type SealReport struct {
	Examined   int
	Sealed     int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// RebuildStats counts the activity of one rebuild scheduler.
type RebuildStats struct {
	Replicas      int
	Queued        int
	Rebuilding    int
	Complete      int
	Blocks        int
	Rebuilt       int
	Batches       int64
	Completions   int64
	Reattachments int64
	Sealed        int64
	Rejected      int64
	Revision      uint64
	Generation    uint64
}

// AuditReport reconciles the replica list, the rebuild progress and the
// completed replica records.
type AuditReport struct {
	Replicas   int
	Queued     int
	Rebuilding int
	Complete   int
	Detached   int
	Blocks     int
	Rebuilt    int
	Consistent bool
	Generation uint64
}

// RebuildScheduler arbitrates replica rebuild progress, the rebuild queue, the
// completed replica records and the progress index shared by the batch,
// completion and seal paths.
type RebuildScheduler struct {
	cfg RebuildConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	replicas   map[string]*ReplicaState
	pending    int
	stats      RebuildStats
}

// NewRebuildScheduler builds a usable, empty scheduler. No replica is
// registered and no progress exists.
func NewRebuildScheduler(cfg RebuildConfig) *RebuildScheduler {
	return &RebuildScheduler{
		cfg:        cfg,
		generation: 1,
		replicas:   make(map[string]*ReplicaState),
		stats: RebuildStats{
			Generation: 1,
		},
	}
}

// Config returns the bounds the scheduler was built with.
func (s *RebuildScheduler) Config() RebuildConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Generation reports the current state generation.
func (s *RebuildScheduler) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// Revision reports the current progress revision.
func (s *RebuildScheduler) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

// ReplicaCount reports how many replica records the scheduler holds.
func (s *RebuildScheduler) ReplicaCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.replicas)
}

// PendingCount reports how many replicas are queued or rebuilding.
func (s *RebuildScheduler) PendingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := 0
	for _, replica := range s.replicas {
		if replica.State == ReplicaQueued || replica.State == ReplicaRebuilding {
			pending++
		}
	}
	return pending
}

// CompleteCount reports how many replicas completed their rebuild.
func (s *RebuildScheduler) CompleteCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	complete := 0
	for _, replica := range s.replicas {
		if replica.State == ReplicaComplete {
			complete++
		}
	}
	return complete
}

// Stats returns the counters of the scheduler.
func (s *RebuildScheduler) Stats() RebuildStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Audit reconciles the replica list, the rebuild progress and the completed
// replica records.
func (s *RebuildScheduler) Audit() (AuditReport, error) {
	return AuditReport{}, ErrNotImplemented
}

// Configure replaces the bounds without touching replicas, progress or
// completed records. Every bound must be positive, the replica ceiling must not
// be smaller than the current replica count and the batch ceiling must stay
// positive. A successful configuration advances the generation.
func (s *RebuildScheduler) Configure(cfg RebuildConfig) error {
	return ErrNotImplemented
}

// Detect registers one replica for a rebuild of the given block count. The
// identifier must not be empty, the block count must be positive, the
// identifier must not already be registered, the replica ceiling must hold one
// more record and the rebuild queue must hold one more waiting replica. A
// detected replica starts queued at incarnation 1 with no copied block and
// advances the revision and the generation.
func (s *RebuildScheduler) Detect(replicaID string, blocks int) (ReplicaHandle, error) {
	return ReplicaHandle{}, ErrNotImplemented
}

// Replica reports one replica.
func (s *RebuildScheduler) Replica(replicaID string) (ReplicaState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ReplicaState{}, false
}

// Replicas reports every replica in ascending identifier order.
func (s *RebuildScheduler) Replicas() []ReplicaState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil
}

// Progress reports the rebuild progress of one replica.
func (s *RebuildScheduler) Progress(replicaID string) (ReplicaState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ReplicaState{}, false
}

// Handle reports the current handle of one replica.
func (s *RebuildScheduler) Handle(replicaID string) (ReplicaHandle, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ReplicaHandle{}, false
}

// Queued reports the replicas waiting for their first or next batch in
// ascending identifier order.
func (s *RebuildScheduler) Queued() []ReplicaState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil
}

// ProgressView reports every replica in ascending identifier order. The
// result is a view owned by the caller: changing it must not change the
// scheduler.
func (s *RebuildScheduler) ProgressView() []ReplicaState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil
}

// Rebuild copies at most BatchBlocks blocks for one replica. The handle must be
// current and the replica must be queued or rebuilding. Progress only moves
// forward; a replica that already copied every block stays rebuilt until it is
// completed. An accepted batch advances the revision and the generation.
func (s *RebuildScheduler) Rebuild(handle ReplicaHandle) (BatchReport, error) {
	return BatchReport{}, ErrNotImplemented
}

// Complete finishes one fully rebuilt replica. The handle must be current and
// the replica must have copied every block. An accepted completion advances the
// revision and the generation.
func (s *RebuildScheduler) Complete(handle ReplicaHandle) (CompleteReport, error) {
	return CompleteReport{}, ErrNotImplemented
}

// Detach releases the slot of one completed replica so that the slot can be
// reused. The handle must be current and the replica must be complete. An
// accepted detach advances the revision and the generation.
func (s *RebuildScheduler) Detach(handle ReplicaHandle) error {
	return ErrNotImplemented
}

// Reattach reuses the slot of one detached replica. The handle must be the
// handle of the detached incarnation. The slot starts a new incarnation with
// the same block count, no copied block and the queued state; the supplied
// handle stops being current and progress handles from the earlier incarnation
// must not advance the new one. An accepted reattach advances the revision and
// the generation.
func (s *RebuildScheduler) Reattach(handle ReplicaHandle) (ReattachReport, error) {
	return ReattachReport{}, ErrNotImplemented
}

// Seal drops at most SealBudget completed replica records, oldest first. A
// pass that drops nothing leaves the generation unchanged.
func (s *RebuildScheduler) Seal() (SealReport, error) {
	return SealReport{}, ErrNotImplemented
}

// Snapshot exports the whole scheduler state as opaque bytes.
func (s *RebuildScheduler) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole scheduler state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched, a
// snapshot whose generation is older than the current one is rejected, and a
// snapshot that would move any replica backwards or drop a replica that
// progressed after the snapshot was taken is rejected as a whole.
func (s *RebuildScheduler) Restore(data []byte) error {
	return ErrNotImplemented
}
