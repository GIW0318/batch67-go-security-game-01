package task

import (
	"container/heap"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the lease queue.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrJobMissing      = errors.New("job is not known")
	ErrJobExists       = errors.New("job is already registered")
	ErrJobLimit        = errors.New("job capacity reached")
	ErrJobState        = errors.New("job is not in a usable state")
	ErrWorkerBusy      = errors.New("worker already holds a lease")
	ErrLeaseMissing    = errors.New("lease is not known")
	ErrLeaseOwner      = errors.New("lease belongs to another job")
	ErrLeaseExpired    = errors.New("lease has expired")
	ErrLeaseLimit      = errors.New("leased job ceiling reached")
	ErrEpochOrder      = errors.New("lease epoch must move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	LeaseJobQueued = "queued"
	LeaseJobLeased = "leased"
	LeaseJobDone   = "done"
)

const (
	maxSweepBatch       = 32
	snapshotMagic       = "GSB-JOB-LEASE-REAPER-SNAPSHOT-V1"
	snapshotFormatV1    = 1
	snapshotChecksumLen = sha256.Size * 2
)

// LeaseConfig bounds one lease queue. MaxLeased is the number of jobs that may
// be leased at once; MaxJobs counts job records; LeaseEpochs is how many lease
// epochs one lease stays valid; SweepBudget is how many expired leases one
// sweep pass may reclaim.
type LeaseConfig struct {
	MaxLeased   int
	MaxJobs     int
	LeaseEpochs uint64
	SweepBudget int
}

// JobInfo is the visible state of one job record.
type JobInfo struct {
	JobID    string
	State    string
	WorkerID string
	Attempts int
	Revision uint64
}

// LeaseInfo is one live lease.
type LeaseInfo struct {
	WorkerID  string
	JobID     string
	Epoch     uint64
	ExpiresAt uint64
	Renewals  int
	Revision  uint64
}

// SweepReport is the outcome of one bounded reclaim pass.
type SweepReport struct {
	Examined   int
	Reclaimed  int
	Leased     int
	Queued     int
	BudgetLeft int
	Epoch      uint64
	Revision   uint64
}

// QueueStats counts the activity of one lease queue.
type QueueStats struct {
	Jobs        int
	Queued      int
	Leased      int
	Done        int
	Leases      int64
	Renewals    int64
	Releases    int64
	Completions int64
	Sweeps      int64
	Reclaimed   int64
	Rejected    int64
	Epoch       uint64
	Revision    uint64
	Generation  uint64
}

// QueueAudit reconciles the lease table with the job table.
type QueueAudit struct {
	Jobs       int
	Queued     int
	Leased     int
	Done       int
	Leases     int
	Consistent bool
	Epoch      uint64
	Generation uint64
}

// leaseJob is one job record.
type leaseJob struct {
	id       string
	state    string
	worker   string
	attempts int
	revision uint64
}

// jobLease is one worker lease.
type jobLease struct {
	worker    string
	job       string
	epoch     uint64
	expiresAt uint64
	renewals  int
	revision  uint64
	heapIndex int
}

// leaseExpiryHeap orders live leases by their expiry epoch and then worker.
type leaseExpiryHeap []*jobLease

func (h leaseExpiryHeap) Len() int { return len(h) }

func (h leaseExpiryHeap) Less(i, j int) bool {
	left, right := h[i], h[j]
	if left.expiresAt != right.expiresAt {
		return left.expiresAt < right.expiresAt
	}
	return left.worker < right.worker
}

func (h *leaseExpiryHeap) Swap(i, j int) {
	items := *h
	items[i], items[j] = items[j], items[i]
	items[i].heapIndex = i
	items[j].heapIndex = j
}

func (h *leaseExpiryHeap) Push(value any) {
	lease := value.(*jobLease)
	lease.heapIndex = len(*h)
	*h = append(*h, lease)
}

func (h *leaseExpiryHeap) Pop() any {
	items := *h
	last := len(items) - 1
	lease := items[last]
	items[last] = nil
	lease.heapIndex = -1
	*h = items[:last]
	return lease
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotJob struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Worker   string `json:"worker"`
	Attempts int    `json:"attempts"`
	Revision uint64 `json:"revision"`
}

type snapshotLease struct {
	Worker    string `json:"worker"`
	Job       string `json:"job"`
	Epoch     uint64 `json:"epoch"`
	ExpiresAt uint64 `json:"expires_at"`
	Renewals  int    `json:"renewals"`
	Revision  uint64 `json:"revision"`
}

type snapshotDocument struct {
	Version    int             `json:"version"`
	Config     LeaseConfig     `json:"config"`
	Generation uint64          `json:"generation"`
	Revision   uint64          `json:"revision"`
	Epoch      uint64          `json:"epoch"`
	Stats      QueueStats      `json:"stats"`
	Jobs       []snapshotJob   `json:"jobs"`
	Leases     []snapshotLease `json:"leases"`
}

// JobLeaseQueue arbitrates job records, worker leases and the lease clock.
type JobLeaseQueue struct {
	cfg LeaseConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	epoch      uint64
	jobs       map[string]*leaseJob
	leases     map[string]*jobLease
	expiry     leaseExpiryHeap
	stats      QueueStats
}

// NewJobLeaseQueue builds an empty queue at revision 0, generation 1 and lease
// epoch 1. No job is registered and no lease is held.
func NewJobLeaseQueue(cfg LeaseConfig) *JobLeaseQueue {
	return &JobLeaseQueue{
		cfg:        cfg,
		generation: 1,
		epoch:      1,
		jobs:       make(map[string]*leaseJob),
		leases:     make(map[string]*jobLease),
		expiry:     make(leaseExpiryHeap, 0),
		stats:      QueueStats{Generation: 1, Epoch: 1},
	}
}

func validLeaseConfig(cfg LeaseConfig) bool {
	return cfg.MaxLeased > 0 && cfg.MaxJobs > 0 && cfg.LeaseEpochs > 0 && cfg.SweepBudget > 0
}

func addLeaseEpochs(clock, epochs uint64) uint64 {
	if epochs == 0 || clock > ^uint64(0)-epochs {
		return ^uint64(0)
	}
	return clock + epochs
}

func jobInfoFromRecord(job *leaseJob) JobInfo {
	return JobInfo{
		JobID:    job.id,
		State:    job.state,
		WorkerID: job.worker,
		Attempts: job.attempts,
		Revision: job.revision,
	}
}

func leaseInfoFromRecord(lease *jobLease) LeaseInfo {
	return LeaseInfo{
		WorkerID:  lease.worker,
		JobID:     lease.job,
		Epoch:     lease.epoch,
		ExpiresAt: lease.expiresAt,
		Renewals:  lease.renewals,
		Revision:  lease.revision,
	}
}

func (q *JobLeaseQueue) advanceRevisionLocked() {
	q.revision++
	q.stats.Revision = q.revision
}

func (q *JobLeaseQueue) rejectLocked(err error) error {
	q.stats.Rejected++
	return err
}

func (q *JobLeaseQueue) refreshJobCountsLocked() {
	q.stats.Jobs = len(q.jobs)
	q.stats.Leased = len(q.leases)
	queued := 0
	done := 0
	for _, job := range q.jobs {
		switch job.state {
		case LeaseJobQueued:
			queued++
		case LeaseJobDone:
			done++
		}
	}
	q.stats.Queued = queued
	q.stats.Done = done
}

func (q *JobLeaseQueue) removeLeaseIndexLocked(lease *jobLease) {
	if lease.heapIndex >= 0 && lease.heapIndex < len(q.expiry) && q.expiry[lease.heapIndex] == lease {
		heap.Remove(&q.expiry, lease.heapIndex)
	}
}

// Config returns the bounds the queue was built with.
func (q *JobLeaseQueue) Config() LeaseConfig {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cfg
}

// Generation reports the current configuration generation.
func (q *JobLeaseQueue) Generation() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.generation
}

// Revision reports the current state revision.
func (q *JobLeaseQueue) Revision() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.revision
}

// Epoch reports the current lease epoch.
func (q *JobLeaseQueue) Epoch() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.epoch
}

// JobCount reports how many job records are retained.
func (q *JobLeaseQueue) JobCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.jobs)
}

// QueuedCount reports how many jobs are waiting to be leased.
func (q *JobLeaseQueue) QueuedCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stats.Queued
}

// LeasedCount reports how many jobs are leased.
func (q *JobLeaseQueue) LeasedCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.leases)
}

// DoneCount reports how many jobs are done.
func (q *JobLeaseQueue) DoneCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stats.Done
}

// Stats returns the counters of the queue.
func (q *JobLeaseQueue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stats
}

// JobIDs reports every job record in ascending identifier order.
func (q *JobLeaseQueue) JobIDs() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	ids := make([]string, 0, len(q.jobs))
	for id := range q.jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Job reports one job record.
func (q *JobLeaseQueue) Job(jobID string) (JobInfo, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	job, ok := q.jobs[jobID]
	if !ok {
		return JobInfo{}, false
	}
	return jobInfoFromRecord(job), true
}

// JobView reports every job record in ascending identifier order. The returned
// values are copies; mutating them cannot affect queue state.
func (q *JobLeaseQueue) JobView() []JobInfo {
	q.mu.Lock()
	defer q.mu.Unlock()
	ids := make([]string, 0, len(q.jobs))
	for id := range q.jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	view := make([]JobInfo, 0, len(ids))
	for _, id := range ids {
		view = append(view, jobInfoFromRecord(q.jobs[id]))
	}
	return view
}

// Leased reports every live lease in ascending worker order.
func (q *JobLeaseQueue) Leased() []LeaseInfo {
	q.mu.Lock()
	defer q.mu.Unlock()
	workers := make([]string, 0, len(q.leases))
	for worker := range q.leases {
		workers = append(workers, worker)
	}
	sort.Strings(workers)
	leases := make([]LeaseInfo, 0, len(workers))
	for _, worker := range workers {
		leases = append(leases, leaseInfoFromRecord(q.leases[worker]))
	}
	return leases
}

// LeaseOf reports the live lease of one worker.
func (q *JobLeaseQueue) LeaseOf(workerID string) (LeaseInfo, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	lease, ok := q.leases[workerID]
	if !ok {
		return LeaseInfo{}, false
	}
	return leaseInfoFromRecord(lease), true
}

// Configure replaces the bounds without touching jobs, leases or the lease
// epoch. Every bound must be positive and MaxJobs must not be smaller than the
// number of retained job records. MaxLeased may be shrunk below the number of
// live leases; existing leases are kept and no new lease is granted until the
// leased count falls to the new bound. A successful configuration advances the
// generation only.
func (q *JobLeaseQueue) Configure(cfg LeaseConfig) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !validLeaseConfig(cfg) || cfg.MaxJobs < len(q.jobs) {
		return q.rejectLocked(ErrInvalidArgument)
	}

	q.cfg = cfg
	q.generation++
	q.stats.Generation = q.generation
	return nil
}

// Enqueue registers one job in the queued state. The identifier must not be
// empty, must not already be registered and the job table must stay within
// MaxJobs.
func (q *JobLeaseQueue) Enqueue(jobID string) (JobInfo, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if jobID == "" {
		return JobInfo{}, q.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := q.jobs[jobID]; exists {
		return JobInfo{}, q.rejectLocked(ErrJobExists)
	}
	if len(q.jobs) >= q.cfg.MaxJobs {
		return JobInfo{}, q.rejectLocked(ErrJobLimit)
	}

	q.advanceRevisionLocked()
	job := &leaseJob{
		id:       jobID,
		state:    LeaseJobQueued,
		revision: q.revision,
	}
	q.jobs[jobID] = job
	q.stats.Jobs = len(q.jobs)
	q.stats.Queued++
	return jobInfoFromRecord(job), nil
}

// Lease leases one queued job to one worker. Both identifiers must not be
// empty, the worker must not already hold a lease, the job must be known and
// queued and the leased count must stay below MaxLeased. Checks run in this
// order: identifiers, worker, job, leased ceiling. The lease is valid through
// its expiry epoch.
func (q *JobLeaseQueue) Lease(workerID, jobID string) (LeaseInfo, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if workerID == "" || jobID == "" {
		return LeaseInfo{}, q.rejectLocked(ErrInvalidArgument)
	}
	if _, busy := q.leases[workerID]; busy {
		return LeaseInfo{}, q.rejectLocked(ErrWorkerBusy)
	}
	job, exists := q.jobs[jobID]
	if !exists {
		return LeaseInfo{}, q.rejectLocked(ErrJobMissing)
	}
	if job.state != LeaseJobQueued {
		return LeaseInfo{}, q.rejectLocked(ErrJobState)
	}
	if len(q.leases) >= q.cfg.MaxLeased {
		return LeaseInfo{}, q.rejectLocked(ErrLeaseLimit)
	}

	q.advanceRevisionLocked()
	lease := &jobLease{
		worker:    workerID,
		job:       job.id,
		epoch:     q.epoch,
		expiresAt: addLeaseEpochs(q.epoch, q.cfg.LeaseEpochs),
		revision:  q.revision,
		heapIndex: -1,
	}
	q.leases[workerID] = lease
	heap.Push(&q.expiry, lease)

	job.state = LeaseJobLeased
	job.worker = workerID
	job.attempts++
	job.revision = q.revision

	q.stats.Leases++
	q.stats.Leased = len(q.leases)
	q.stats.Queued--
	return leaseInfoFromRecord(lease), nil
}

// Renew extends one live lease. The worker must hold a lease for the job and
// the lease clock must not be past the expiry epoch.
func (q *JobLeaseQueue) Renew(workerID, jobID string) (LeaseInfo, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if workerID == "" || jobID == "" {
		return LeaseInfo{}, q.rejectLocked(ErrInvalidArgument)
	}
	lease, exists := q.leases[workerID]
	if !exists {
		return LeaseInfo{}, q.rejectLocked(ErrLeaseMissing)
	}
	if lease.job != jobID {
		return LeaseInfo{}, q.rejectLocked(ErrLeaseOwner)
	}
	if q.epoch > lease.expiresAt {
		return LeaseInfo{}, q.rejectLocked(ErrLeaseExpired)
	}

	q.advanceRevisionLocked()
	lease.epoch = q.epoch
	lease.expiresAt = addLeaseEpochs(q.epoch, q.cfg.LeaseEpochs)
	lease.renewals++
	lease.revision = q.revision
	heap.Fix(&q.expiry, lease.heapIndex)

	q.stats.Renewals++
	return leaseInfoFromRecord(lease), nil
}

// Release returns one leased job to the queued state and frees the worker. The
// worker must hold a lease for the job.
func (q *JobLeaseQueue) Release(workerID, jobID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if workerID == "" || jobID == "" {
		return q.rejectLocked(ErrInvalidArgument)
	}
	lease, exists := q.leases[workerID]
	if !exists {
		return q.rejectLocked(ErrLeaseMissing)
	}
	if lease.job != jobID {
		return q.rejectLocked(ErrLeaseOwner)
	}

	q.advanceRevisionLocked()
	q.removeLeaseIndexLocked(lease)
	delete(q.leases, workerID)

	job := q.jobs[lease.job]
	if job != nil {
		job.state = LeaseJobQueued
		job.worker = ""
		job.revision = q.revision
	}

	q.stats.Releases++
	q.stats.Leased = len(q.leases)
	q.stats.Queued++
	return nil
}

// Complete finishes one leased job and frees the worker. The worker must hold a
// lease for the job.
func (q *JobLeaseQueue) Complete(workerID, jobID string) (JobInfo, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if workerID == "" || jobID == "" {
		return JobInfo{}, q.rejectLocked(ErrInvalidArgument)
	}
	lease, exists := q.leases[workerID]
	if !exists {
		return JobInfo{}, q.rejectLocked(ErrLeaseMissing)
	}
	if lease.job != jobID {
		return JobInfo{}, q.rejectLocked(ErrLeaseOwner)
	}

	q.advanceRevisionLocked()
	q.removeLeaseIndexLocked(lease)
	delete(q.leases, workerID)

	job := q.jobs[lease.job]
	if job != nil {
		job.state = LeaseJobDone
		job.worker = ""
		job.revision = q.revision
	}

	q.stats.Completions++
	q.stats.Leased = len(q.leases)
	q.stats.Done++
	if job == nil {
		q.refreshJobCountsLocked()
	}
	if job != nil {
		return jobInfoFromRecord(job), nil
	}
	return JobInfo{}, ErrJobMissing
}

// Advance moves the lease clock forward. The new epoch must be strictly
// greater than the current one. Advancing does not change any lease by itself.
func (q *JobLeaseQueue) Advance(epoch uint64) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if epoch <= q.epoch {
		return q.rejectLocked(ErrEpochOrder)
	}

	q.epoch = epoch
	q.advanceRevisionLocked()
	q.stats.Epoch = epoch
	return nil
}

func (q *JobLeaseQueue) sweepBudgetLocked() int {
	budget := q.cfg.SweepBudget
	if budget > maxSweepBatch {
		budget = maxSweepBatch
	}
	if budget < 0 {
		budget = 0
	}
	return budget
}

// Sweep reclaims at most SweepBudget expired leases, oldest expiry first. Each
// reclaimed job returns to the queued state and its worker is freed. A pass
// that reclaims nothing leaves the revision unchanged.
func (q *JobLeaseQueue) Sweep() (SweepReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	budget := q.sweepBudgetLocked()
	report := SweepReport{
		Leased:     len(q.leases),
		Queued:     q.stats.Queued,
		BudgetLeft: budget,
		Epoch:      q.epoch,
		Revision:   q.revision,
	}
	q.stats.Sweeps++

	reclaimed := 0
	nextRevision := q.revision + 1
	for reclaimed < budget && q.expiry.Len() > 0 {
		oldest := q.expiry[0]
		if q.epoch <= oldest.expiresAt {
			break
		}

		heap.Pop(&q.expiry)
		delete(q.leases, oldest.worker)

		job := q.jobs[oldest.job]
		if job != nil {
			job.state = LeaseJobQueued
			job.worker = ""
			job.revision = nextRevision
		}

		reclaimed++
		q.stats.Reclaimed++
		q.stats.Queued++
	}

	if reclaimed > 0 {
		q.revision = nextRevision
		q.stats.Revision = q.revision
		q.stats.Leased = len(q.leases)
	}

	report.Examined = reclaimed
	report.Reclaimed = reclaimed
	report.Leased = len(q.leases)
	report.Queued = q.stats.Queued
	report.BudgetLeft = budget - reclaimed
	report.Revision = q.revision
	return report, nil
}

// Audit reconciles the lease table with the job table: every lease points at a
// leased job held by the same worker, every leased job has exactly one lease
// and queued or done jobs hold no lease.
func (q *JobLeaseQueue) Audit() (QueueAudit, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	audit := QueueAudit{
		Jobs:       len(q.jobs),
		Leases:     len(q.leases),
		Epoch:      q.epoch,
		Generation: q.generation,
		Consistent: true,
	}

	leaseCountByJob := make(map[string]int, len(q.jobs))
	for _, job := range q.jobs {
		switch job.state {
		case LeaseJobQueued:
			audit.Queued++
			if job.worker != "" {
				audit.Consistent = false
			}
		case LeaseJobLeased:
			audit.Leased++
			if job.worker == "" {
				audit.Consistent = false
			}
		case LeaseJobDone:
			audit.Done++
			if job.worker != "" {
				audit.Consistent = false
			}
		default:
			audit.Consistent = false
		}
	}

	seenWorkers := make(map[string]string, len(q.leases))
	for workerID, lease := range q.leases {
		if workerID == "" || lease.worker != workerID || lease.heapIndex < 0 || lease.heapIndex >= q.expiry.Len() || q.expiry[lease.heapIndex] != lease {
			audit.Consistent = false
		}
		if previous, exists := seenWorkers[workerID]; exists && previous != lease.job {
			audit.Consistent = false
		}
		seenWorkers[workerID] = lease.job

		job, exists := q.jobs[lease.job]
		if !exists || job.state != LeaseJobLeased || job.worker != lease.worker {
			audit.Consistent = false
			continue
		}
		leaseCountByJob[lease.job]++
	}

	for jobID, job := range q.jobs {
		count := leaseCountByJob[jobID]
		if job.state == LeaseJobLeased && count != 1 {
			audit.Consistent = false
		}
		if job.state != LeaseJobLeased && count != 0 {
			audit.Consistent = false
		}
	}

	if q.expiry.Len() != len(q.leases) {
		audit.Consistent = false
	}
	if q.stats.Jobs != audit.Jobs ||
		q.stats.Queued != audit.Queued ||
		q.stats.Leased != audit.Leased ||
		q.stats.Done != audit.Done ||
		q.stats.Revision != q.revision ||
		q.stats.Epoch != q.epoch ||
		q.stats.Generation != q.generation {
		audit.Consistent = false
	}
	return audit, nil
}

// Snapshot exports the queue as opaque bytes.
func (q *JobLeaseQueue) Snapshot() ([]byte, error) {
	q.mu.Lock()
	document := snapshotDocument{
		Version:    snapshotFormatV1,
		Config:     q.cfg,
		Generation: q.generation,
		Revision:   q.revision,
		Epoch:      q.epoch,
		Stats:      q.stats,
		Jobs:       make([]snapshotJob, 0, len(q.jobs)),
		Leases:     make([]snapshotLease, 0, len(q.leases)),
	}
	for _, job := range q.jobs {
		document.Jobs = append(document.Jobs, snapshotJob{
			ID:       job.id,
			State:    job.state,
			Worker:   job.worker,
			Attempts: job.attempts,
			Revision: job.revision,
		})
	}
	for _, lease := range q.leases {
		document.Leases = append(document.Leases, snapshotLease{
			Worker:    lease.worker,
			Job:       lease.job,
			Epoch:     lease.epoch,
			ExpiresAt: lease.expiresAt,
			Renewals:  lease.renewals,
			Revision:  lease.revision,
		})
	}
	q.mu.Unlock()

	sort.Slice(document.Jobs, func(i, j int) bool { return document.Jobs[i].ID < document.Jobs[j].ID })
	sort.Slice(document.Leases, func(i, j int) bool { return document.Leases[i].Worker < document.Leases[j].Worker })

	payload, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode lease snapshot: %w", err)
	}
	checksum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Checksum: hex.EncodeToString(checksum[:]),
		Payload:  payload,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("encode lease snapshot envelope: %w", err)
	}
	return data, nil
}

func validateSnapshotDocument(document *snapshotDocument) error {
	if document == nil || document.Version != snapshotFormatV1 {
		return ErrBadSnapshot
	}
	if !validLeaseConfig(document.Config) || document.Generation == 0 || document.Epoch == 0 {
		return ErrBadSnapshot
	}
	if document.Stats.Generation != document.Generation ||
		document.Stats.Epoch != document.Epoch ||
		document.Stats.Revision != document.Revision {
		return ErrBadSnapshot
	}
	if document.Stats.Jobs != len(document.Jobs) ||
		document.Stats.Leased != len(document.Leases) ||
		document.Stats.Queued < 0 || document.Stats.Done < 0 {
		return ErrBadSnapshot
	}
	if document.Config.MaxJobs < len(document.Jobs) {
		return ErrBadSnapshot
	}
	if document.Stats.Leases < int64(len(document.Leases)) ||
		document.Stats.Renewals < 0 || document.Stats.Releases < 0 ||
		document.Stats.Completions < 0 || document.Stats.Sweeps < 0 ||
		document.Stats.Reclaimed < 0 || document.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}

	jobsByID := make(map[string]*snapshotJob, len(document.Jobs))
	stateCounts := map[string]int{LeaseJobQueued: 0, LeaseJobLeased: 0, LeaseJobDone: 0}
	for index := range document.Jobs {
		job := &document.Jobs[index]
		if job.ID == "" || job.Revision == 0 {
			return ErrBadSnapshot
		}
		if _, exists := jobsByID[job.ID]; exists {
			return ErrBadSnapshot
		}
		switch job.State {
		case LeaseJobQueued, LeaseJobDone:
			if job.Worker != "" {
				return ErrBadSnapshot
			}
		case LeaseJobLeased:
			if job.Worker == "" {
				return ErrBadSnapshot
			}
		default:
			return ErrBadSnapshot
		}
		stateCounts[job.State]++
		jobsByID[job.ID] = job
	}
	if stateCounts[LeaseJobQueued] != document.Stats.Queued ||
		stateCounts[LeaseJobLeased] != document.Stats.Leased ||
		stateCounts[LeaseJobDone] != document.Stats.Done ||
		stateCounts[LeaseJobQueued]+stateCounts[LeaseJobLeased]+stateCounts[LeaseJobDone] != document.Stats.Jobs {
		return ErrBadSnapshot
	}

	workers := make(map[string]string, len(document.Leases))
	leaseCountByJob := make(map[string]int, len(document.Jobs))
	for _, lease := range document.Leases {
		if lease.Worker == "" || lease.Job == "" || lease.Revision == 0 ||
			lease.Epoch == 0 || lease.ExpiresAt < lease.Epoch || lease.Renewals < 0 {
			return ErrBadSnapshot
		}
		if _, exists := workers[lease.Worker]; exists {
			return ErrBadSnapshot
		}
		workers[lease.Worker] = lease.Job

		job, exists := jobsByID[lease.Job]
		if !exists || job.State != LeaseJobLeased || job.Worker != lease.Worker {
			return ErrBadSnapshot
		}
		leaseCountByJob[lease.Job]++
	}
	for jobID, job := range jobsByID {
		count := leaseCountByJob[jobID]
		if job.State == LeaseJobLeased && count != 1 {
			return ErrBadSnapshot
		}
		if job.State != LeaseJobLeased && count != 0 {
			return ErrBadSnapshot
		}
	}
	return nil
}

func decodeSnapshot(data []byte) (*snapshotDocument, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || len(envelope.Payload) == 0 || len(envelope.Checksum) != snapshotChecksumLen {
		return nil, ErrBadSnapshot
	}
	checksum, err := hex.DecodeString(envelope.Checksum)
	if err != nil || len(checksum) != sha256.Size {
		return nil, ErrBadSnapshot
	}
	actual := sha256.Sum256(envelope.Payload)
	if subtle.ConstantTimeCompare(checksum, actual[:]) != 1 {
		return nil, ErrBadSnapshot
	}

	document := new(snapshotDocument)
	if err := json.Unmarshal(envelope.Payload, document); err != nil {
		return nil, ErrBadSnapshot
	}
	if err := validateSnapshotDocument(document); err != nil {
		return nil, err
	}
	return document, nil
}

// Restore replaces the whole queue state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot produced by the queue itself is accepted even when the shrunk lease
// ceiling is below its live lease count.
func (q *JobLeaseQueue) Restore(data []byte) error {
	document, err := decodeSnapshot(data)
	if err != nil {
		q.mu.Lock()
		q.stats.Rejected++
		q.mu.Unlock()
		return err
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	jobs := make(map[string]*leaseJob, len(document.Jobs))
	for _, snapshotJobRecord := range document.Jobs {
		jobs[snapshotJobRecord.ID] = &leaseJob{
			id:       snapshotJobRecord.ID,
			state:    snapshotJobRecord.State,
			worker:   snapshotJobRecord.Worker,
			attempts: snapshotJobRecord.Attempts,
			revision: snapshotJobRecord.Revision,
		}
	}

	leases := make(map[string]*jobLease, len(document.Leases))
	expiry := make(leaseExpiryHeap, 0, len(document.Leases))
	for _, snapshotLeaseRecord := range document.Leases {
		lease := &jobLease{
			worker:    snapshotLeaseRecord.Worker,
			job:       snapshotLeaseRecord.Job,
			epoch:     snapshotLeaseRecord.Epoch,
			expiresAt: snapshotLeaseRecord.ExpiresAt,
			renewals:  snapshotLeaseRecord.Renewals,
			revision:  snapshotLeaseRecord.Revision,
			heapIndex: len(expiry),
		}
		leases[lease.worker] = lease
		expiry = append(expiry, lease)
	}
	heap.Init(&expiry)

	q.cfg = document.Config
	q.generation = document.Generation
	q.revision = document.Revision
	q.epoch = document.Epoch
	q.jobs = jobs
	q.leases = leases
	q.expiry = expiry
	q.stats = document.Stats
	q.stats.Generation = document.Generation
	q.stats.Epoch = document.Epoch
	q.stats.Revision = document.Revision
	return nil
}
