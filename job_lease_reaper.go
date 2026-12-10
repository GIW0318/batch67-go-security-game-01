package task

import (
	"errors"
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

// Job states kept by the queue.
const (
	LeaseJobQueued = "queued"
	LeaseJobLeased = "leased"
	LeaseJobDone   = "done"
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
		stats:      QueueStats{Generation: 1, Epoch: 1},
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
	queued := 0
	for _, job := range q.jobs {
		if job.state == LeaseJobQueued {
			queued++
		}
	}
	return queued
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
	done := 0
	for _, job := range q.jobs {
		if job.state == LeaseJobDone {
			done++
		}
	}
	return done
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
	return JobInfo{
		JobID:    job.id,
		State:    job.state,
		WorkerID: job.worker,
		Attempts: job.attempts,
		Revision: job.revision,
	}, true
}

// JobView reports every job record in ascending identifier order.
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
		job := q.jobs[id]
		view = append(view, JobInfo{
			JobID:    job.id,
			State:    job.state,
			WorkerID: job.worker,
			Attempts: job.attempts,
			Revision: job.revision,
		})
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
		lease := q.leases[worker]
		leases = append(leases, LeaseInfo{
			WorkerID:  lease.worker,
			JobID:     lease.job,
			Epoch:     lease.epoch,
			ExpiresAt: lease.expiresAt,
			Renewals:  lease.renewals,
			Revision:  lease.revision,
		})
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
	return LeaseInfo{
		WorkerID:  lease.worker,
		JobID:     lease.job,
		Epoch:     lease.epoch,
		ExpiresAt: lease.expiresAt,
		Renewals:  lease.renewals,
		Revision:  lease.revision,
	}, true
}

// Configure replaces the bounds without touching jobs, leases or the lease
// epoch. Every bound must be positive and MaxJobs must not be smaller than the
// number of retained job records. MaxLeased may be shrunk below the number of
// live leases; existing leases are kept and no new lease is granted until the
// leased count falls to the new bound. A successful configuration advances the
// generation only.
func (q *JobLeaseQueue) Configure(cfg LeaseConfig) error {
	return ErrNotImplemented
}

// Enqueue registers one job in the queued state. The identifier must not be
// empty, must not already be registered and the job table must stay within
// MaxJobs.
func (q *JobLeaseQueue) Enqueue(jobID string) (JobInfo, error) {
	return JobInfo{}, ErrNotImplemented
}

// Lease leases one queued job to one worker. Both identifiers must not be
// empty, the worker must not already hold a lease, the job must be known and
// queued and the leased count must stay below MaxLeased. Checks run in this
// order: identifiers, worker, job, leased ceiling. The lease is valid through
// its expiry epoch.
func (q *JobLeaseQueue) Lease(workerID, jobID string) (LeaseInfo, error) {
	return LeaseInfo{}, ErrNotImplemented
}

// Renew extends one live lease. The worker must hold a lease for the job and
// the lease clock must not be past the expiry epoch.
func (q *JobLeaseQueue) Renew(workerID, jobID string) (LeaseInfo, error) {
	return LeaseInfo{}, ErrNotImplemented
}

// Release returns one leased job to the queued state and frees the worker. The
// worker must hold a lease for the job.
func (q *JobLeaseQueue) Release(workerID, jobID string) error {
	return ErrNotImplemented
}

// Complete finishes one leased job and frees the worker. The worker must hold a
// lease for the job.
func (q *JobLeaseQueue) Complete(workerID, jobID string) (JobInfo, error) {
	return JobInfo{}, ErrNotImplemented
}

// Advance moves the lease clock forward. The new epoch must be strictly
// greater than the current one. Advancing does not change any lease by itself.
func (q *JobLeaseQueue) Advance(epoch uint64) error {
	return ErrNotImplemented
}

// Sweep reclaims at most SweepBudget expired leases, oldest expiry first. Each
// reclaimed job returns to the queued state and its worker is freed. A pass
// that reclaims nothing leaves the revision unchanged.
func (q *JobLeaseQueue) Sweep() (SweepReport, error) {
	return SweepReport{}, ErrNotImplemented
}

// Audit reconciles the lease table with the job table: every lease points at a
// leased job held by the same worker, every leased job has exactly one lease
// and queued or done jobs hold no lease.
func (q *JobLeaseQueue) Audit() (QueueAudit, error) {
	return QueueAudit{}, ErrNotImplemented
}

// Snapshot exports the queue as opaque bytes.
func (q *JobLeaseQueue) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole queue state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot produced by the queue itself is accepted even when the shrunk lease
// ceiling is below its live lease count.
func (q *JobLeaseQueue) Restore(data []byte) error {
	return ErrNotImplemented
}
