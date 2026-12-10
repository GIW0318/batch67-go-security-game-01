package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-job-lease-reaper"
)

func testLeaseConfig() impl.LeaseConfig {
	return impl.LeaseConfig{
		MaxLeased:   8,
		MaxJobs:     8,
		LeaseEpochs: 2,
		SweepBudget: 4,
	}
}

func newQueue(t *testing.T, cfg impl.LeaseConfig) *impl.JobLeaseQueue {
	t.Helper()
	queue := impl.NewJobLeaseQueue(cfg)
	if queue == nil {
		t.Fatal("NewJobLeaseQueue returned nil")
	}
	return queue
}

func mustEnqueue(t *testing.T, queue *impl.JobLeaseQueue, jobID string) impl.JobInfo {
	t.Helper()
	job, err := queue.Enqueue(jobID)
	if err != nil {
		t.Fatalf("Enqueue(%s): %v", jobID, err)
	}
	return job
}

func mustLease(t *testing.T, queue *impl.JobLeaseQueue, workerID, jobID string) impl.LeaseInfo {
	t.Helper()
	lease, err := queue.Lease(workerID, jobID)
	if err != nil {
		t.Fatalf("Lease(%s, %s): %v", workerID, jobID, err)
	}
	return lease
}

func mustRenew(t *testing.T, queue *impl.JobLeaseQueue, workerID, jobID string) impl.LeaseInfo {
	t.Helper()
	lease, err := queue.Renew(workerID, jobID)
	if err != nil {
		t.Fatalf("Renew(%s, %s): %v", workerID, jobID, err)
	}
	return lease
}

func mustRelease(t *testing.T, queue *impl.JobLeaseQueue, workerID, jobID string) {
	t.Helper()
	if err := queue.Release(workerID, jobID); err != nil {
		t.Fatalf("Release(%s, %s): %v", workerID, jobID, err)
	}
}

func mustComplete(t *testing.T, queue *impl.JobLeaseQueue, workerID, jobID string) impl.JobInfo {
	t.Helper()
	job, err := queue.Complete(workerID, jobID)
	if err != nil {
		t.Fatalf("Complete(%s, %s): %v", workerID, jobID, err)
	}
	return job
}

func mustAdvance(t *testing.T, queue *impl.JobLeaseQueue, epoch uint64) {
	t.Helper()
	if err := queue.Advance(epoch); err != nil {
		t.Fatalf("Advance(%d): %v", epoch, err)
	}
}

func mustSweep(t *testing.T, queue *impl.JobLeaseQueue) impl.SweepReport {
	t.Helper()
	report, err := queue.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	return report
}

func TestNewQueueStartsEmpty(t *testing.T) {
	cfg := testLeaseConfig()
	queue := newQueue(t, cfg)
	if got := queue.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := queue.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh queue", got)
	}
	if got := queue.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh queue", got)
	}
	if got := queue.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want 1 for a fresh queue", got)
	}
	if got := queue.JobCount(); got != 0 {
		t.Fatalf("JobCount() = %d, want 0", got)
	}
	if got := queue.QueuedCount(); got != 0 {
		t.Fatalf("QueuedCount() = %d, want 0", got)
	}
	if got := queue.LeasedCount(); got != 0 {
		t.Fatalf("LeasedCount() = %d, want 0", got)
	}
	if got := queue.DoneCount(); got != 0 {
		t.Fatalf("DoneCount() = %d, want 0", got)
	}
	if got := queue.JobIDs(); len(got) != 0 {
		t.Fatalf("JobIDs() = %+v, want none", got)
	}
	if got := queue.JobView(); len(got) != 0 {
		t.Fatalf("JobView() = %+v, want none", got)
	}
	if got := queue.Leased(); len(got) != 0 {
		t.Fatalf("Leased() = %+v, want none", got)
	}
	if _, ok := queue.Job("j1"); ok {
		t.Fatal("Job reported a job that was never registered")
	}
	if _, ok := queue.LeaseOf("w1"); ok {
		t.Fatal("LeaseOf reported a lease that was never granted")
	}
	stats := queue.Stats()
	if stats.Jobs != 0 || stats.Queued != 0 || stats.Leased != 0 || stats.Leases != 0 || stats.Epoch != 1 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty queue", stats)
	}
	audit, err := queue.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Jobs != 0 || audit.Leases != 0 || audit.Leased != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty queue", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testLeaseConfig()
	queue := newQueue(t, cfg)
	wider := impl.LeaseConfig{MaxLeased: 16, MaxJobs: 16, LeaseEpochs: 3, SweepBudget: 8}
	if err := queue.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := queue.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := queue.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := queue.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want the revision untouched by Configure", got)
	}
	if got := queue.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want the lease clock untouched by Configure", got)
	}
	job := mustEnqueue(t, queue, "j1")
	if job.JobID != "j1" || job.State != impl.LeaseJobQueued || job.Attempts != 0 || job.Revision != 1 {
		t.Fatalf("Enqueue = %+v, want a queued job at revision 1", job)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testLeaseConfig()
	queue := newQueue(t, cfg)
	cases := []struct {
		name string
		cfg  impl.LeaseConfig
	}{
		{"zero leased", impl.LeaseConfig{MaxLeased: 0, MaxJobs: 8, LeaseEpochs: 2, SweepBudget: 4}},
		{"zero jobs", impl.LeaseConfig{MaxLeased: 8, MaxJobs: 0, LeaseEpochs: 2, SweepBudget: 4}},
		{"zero epochs", impl.LeaseConfig{MaxLeased: 8, MaxJobs: 8, LeaseEpochs: 0, SweepBudget: 4}},
		{"zero sweep", impl.LeaseConfig{MaxLeased: 8, MaxJobs: 8, LeaseEpochs: 2, SweepBudget: 0}},
		{"negative jobs", impl.LeaseConfig{MaxLeased: 8, MaxJobs: -1, LeaseEpochs: 2, SweepBudget: 4}},
	}
	for _, testCase := range cases {
		if err := queue.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustEnqueue(t, queue, "j1")
	mustEnqueue(t, queue, "j2")
	if err := queue.Configure(impl.LeaseConfig{MaxLeased: 8, MaxJobs: 1, LeaseEpochs: 2, SweepBudget: 4}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the job records = %v, want ErrInvalidArgument", err)
	}
	if got := queue.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := queue.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := queue.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected configurations = %d, want 2", got)
	}
	wider := impl.LeaseConfig{MaxLeased: 9, MaxJobs: 9, LeaseEpochs: 3, SweepBudget: 5}
	if err := queue.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := queue.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestEnqueueAndLease(t *testing.T) {
	queue := newQueue(t, testLeaseConfig())
	first := mustEnqueue(t, queue, "j1")
	if first.JobID != "j1" || first.State != impl.LeaseJobQueued || first.Attempts != 0 || first.Revision != 1 {
		t.Fatalf("first Enqueue = %+v, want a queued job at revision 1", first)
	}
	second := mustEnqueue(t, queue, "j2")
	if second.Revision != 2 || second.State != impl.LeaseJobQueued {
		t.Fatalf("second Enqueue = %+v, want a queued job at revision 2", second)
	}
	lease := mustLease(t, queue, "w1", "j1")
	if lease.WorkerID != "w1" || lease.JobID != "j1" || lease.Epoch != 1 || lease.ExpiresAt != 3 || lease.Renewals != 0 || lease.Revision != 3 {
		t.Fatalf("Lease = %+v, want a lease valid through epoch 3", lease)
	}
	job, ok := queue.Job("j1")
	if !ok || job.State != impl.LeaseJobLeased || job.WorkerID != "w1" || job.Attempts != 1 || job.Revision != 3 {
		t.Fatalf("Job(j1) = %+v/%v, want a leased job held by w1", job, ok)
	}
	if got := queue.JobCount(); got != 2 {
		t.Fatalf("JobCount() = %d, want 2", got)
	}
	if got := queue.QueuedCount(); got != 1 {
		t.Fatalf("QueuedCount() = %d, want 1", got)
	}
	if got := queue.LeasedCount(); got != 1 {
		t.Fatalf("LeasedCount() = %d, want 1", got)
	}
	if got := queue.Leased(); len(got) != 1 || got[0].WorkerID != "w1" {
		t.Fatalf("Leased() = %+v, want the w1 lease", got)
	}
	if stored, ok := queue.LeaseOf("w1"); !ok || stored.JobID != "j1" {
		t.Fatalf("LeaseOf(w1) = %+v/%v, want the j1 lease", stored, ok)
	}
	stats := queue.Stats()
	if stats.Jobs != 2 || stats.Queued != 1 || stats.Leased != 1 || stats.Leases != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one leased job", stats)
	}
	if _, err := queue.Lease("w2", "j1"); !errors.Is(err, impl.ErrJobState) {
		t.Fatalf("Lease of an already leased job = %v, want ErrJobState", err)
	}
	if _, err := queue.Lease("w1", "j2"); !errors.Is(err, impl.ErrWorkerBusy) {
		t.Fatalf("Lease for a busy worker = %v, want ErrWorkerBusy", err)
	}
}

func TestRenewExtendsLease(t *testing.T) {
	queue := newQueue(t, testLeaseConfig())
	mustEnqueue(t, queue, "j1")
	mustLease(t, queue, "w1", "j1")
	mustAdvance(t, queue, 2)
	renewed := mustRenew(t, queue, "w1", "j1")
	if renewed.ExpiresAt != 4 || renewed.Renewals != 1 || renewed.Revision != 4 {
		t.Fatalf("first Renew = %+v, want expiry 4 at revision 4", renewed)
	}
	mustAdvance(t, queue, 4)
	second := mustRenew(t, queue, "w1", "j1")
	if second.ExpiresAt != 6 || second.Renewals != 2 || second.Revision != 6 {
		t.Fatalf("second Renew = %+v, want expiry 6 at revision 6", second)
	}
	stored, ok := queue.LeaseOf("w1")
	if !ok || stored.ExpiresAt != 6 || stored.Renewals != 2 {
		t.Fatalf("LeaseOf(w1) = %+v/%v, want the renewed lease", stored, ok)
	}
	mustAdvance(t, queue, 7)
	if _, err := queue.Renew("w1", "j1"); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("Renew after the expiry = %v, want ErrLeaseExpired", err)
	}
	stats := queue.Stats()
	if stats.Renewals != 2 || stats.Rejected != 1 || stats.Leases != 1 {
		t.Fatalf("Stats() = %+v, want two renewals and one rejection", stats)
	}
}

func TestCompleteFinishesJob(t *testing.T) {
	queue := newQueue(t, testLeaseConfig())
	mustEnqueue(t, queue, "j1")
	mustLease(t, queue, "w1", "j1")
	job := mustComplete(t, queue, "w1", "j1")
	if job.JobID != "j1" || job.State != impl.LeaseJobDone || job.WorkerID != "" || job.Attempts != 1 || job.Revision != 3 {
		t.Fatalf("Complete = %+v, want a done job at revision 3", job)
	}
	if got := queue.LeasedCount(); got != 0 {
		t.Fatalf("LeasedCount() = %d, want 0", got)
	}
	if got := queue.QueuedCount(); got != 0 {
		t.Fatalf("QueuedCount() = %d, want 0", got)
	}
	if got := queue.DoneCount(); got != 1 {
		t.Fatalf("DoneCount() = %d, want 1", got)
	}
	if _, ok := queue.LeaseOf("w1"); ok {
		t.Fatal("LeaseOf reported a lease that was completed")
	}
	stats := queue.Stats()
	if stats.Completions != 1 || stats.Done != 1 || stats.Leased != 0 {
		t.Fatalf("Stats() = %+v, want one completed job", stats)
	}
}

func TestReleaseFreesLease(t *testing.T) {
	queue := newQueue(t, testLeaseConfig())
	mustEnqueue(t, queue, "j1")
	mustLease(t, queue, "w1", "j1")
	mustRelease(t, queue, "w1", "j1")
	if got := queue.LeasedCount(); got != 0 {
		t.Fatalf("LeasedCount() = %d, want 0 after the release", got)
	}
	if got := queue.Leased(); len(got) != 0 {
		t.Fatalf("Leased() = %+v, want none after the release", got)
	}
	if _, ok := queue.LeaseOf("w1"); ok {
		t.Fatal("LeaseOf reported a released lease")
	}
	if err := queue.Release("w1", "j1"); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("repeated Release = %v, want ErrLeaseMissing", err)
	}
	stats := queue.Stats()
	if stats.Releases != 1 || stats.Rejected != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one release at revision 3", stats)
	}
}

func TestLeaseRejectsInvalidTargets(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxLeased = 3
	cfg.MaxJobs = 4
	queue := newQueue(t, cfg)
	if _, err := queue.Lease("", "j1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Lease with an empty worker = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.Lease("w1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Lease with an empty job = %v, want ErrInvalidArgument", err)
	}
	if _, err := queue.Lease("w1", "ghost"); !errors.Is(err, impl.ErrJobMissing) {
		t.Fatalf("Lease of an unknown job = %v, want ErrJobMissing", err)
	}
	mustEnqueue(t, queue, "j1")
	mustEnqueue(t, queue, "j2")
	mustEnqueue(t, queue, "j3")
	mustEnqueue(t, queue, "j4")
	mustLease(t, queue, "w1", "j1")
	if _, err := queue.Lease("w1", "j2"); !errors.Is(err, impl.ErrWorkerBusy) {
		t.Fatalf("Lease for a busy worker = %v, want ErrWorkerBusy", err)
	}
	if _, err := queue.Lease("w2", "j1"); !errors.Is(err, impl.ErrJobState) {
		t.Fatalf("Lease of a leased job = %v, want ErrJobState", err)
	}
	mustLease(t, queue, "w2", "j2")
	mustLease(t, queue, "w3", "j3")
	if _, err := queue.Lease("w4", "j4"); !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("Lease beyond the leased ceiling = %v, want ErrLeaseLimit", err)
	}
	if _, err := queue.Enqueue("j1"); !errors.Is(err, impl.ErrJobExists) {
		t.Fatalf("duplicate Enqueue = %v, want ErrJobExists", err)
	}
	if _, err := queue.Enqueue("j5"); !errors.Is(err, impl.ErrJobLimit) {
		t.Fatalf("Enqueue beyond the job ceiling = %v, want ErrJobLimit", err)
	}
	stats := queue.Stats()
	if stats.Rejected != 8 || stats.Leases != 3 || stats.Jobs != 4 {
		t.Fatalf("Stats() = %+v, want eight rejections and three leases", stats)
	}
}

func TestRenewRejectsExpiredAndForeign(t *testing.T) {
	queue := newQueue(t, testLeaseConfig())
	mustEnqueue(t, queue, "j1")
	mustEnqueue(t, queue, "j2")
	mustLease(t, queue, "w1", "j1")
	if _, err := queue.Renew("ghost", "j1"); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Renew without a lease = %v, want ErrLeaseMissing", err)
	}
	if _, err := queue.Renew("w1", "j2"); !errors.Is(err, impl.ErrLeaseOwner) {
		t.Fatalf("Renew for another job = %v, want ErrLeaseOwner", err)
	}
	mustAdvance(t, queue, 4)
	if _, err := queue.Renew("w1", "j1"); !errors.Is(err, impl.ErrLeaseExpired) {
		t.Fatalf("Renew after the expiry = %v, want ErrLeaseExpired", err)
	}
	mustRelease(t, queue, "w1", "j1")
	if _, err := queue.Renew("w1", "j1"); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Renew after the release = %v, want ErrLeaseMissing", err)
	}
	stats := queue.Stats()
	if stats.Rejected != 4 || stats.Releases != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one release", stats)
	}
}

func TestAdvanceRejectsBackwards(t *testing.T) {
	queue := newQueue(t, testLeaseConfig())
	if err := queue.Advance(1); !errors.Is(err, impl.ErrEpochOrder) {
		t.Fatalf("Advance to the same epoch = %v, want ErrEpochOrder", err)
	}
	if err := queue.Advance(0); !errors.Is(err, impl.ErrEpochOrder) {
		t.Fatalf("Advance to a lower epoch = %v, want ErrEpochOrder", err)
	}
	mustAdvance(t, queue, 2)
	if got := queue.Epoch(); got != 2 {
		t.Fatalf("Epoch() = %d, want 2", got)
	}
	if got := queue.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted advance", got)
	}
	if err := queue.Advance(1); !errors.Is(err, impl.ErrEpochOrder) {
		t.Fatalf("Advance after moving forward = %v, want ErrEpochOrder", err)
	}
	stats := queue.Stats()
	if stats.Rejected != 3 || stats.Epoch != 2 {
		t.Fatalf("Stats() = %+v, want three rejections at epoch 2", stats)
	}
}

func TestJobCapacityAndLeaseLimit(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxLeased = 1
	cfg.MaxJobs = 2
	queue := newQueue(t, cfg)
	mustEnqueue(t, queue, "j1")
	mustEnqueue(t, queue, "j2")
	if _, err := queue.Enqueue("j3"); !errors.Is(err, impl.ErrJobLimit) {
		t.Fatalf("Enqueue beyond the job ceiling = %v, want ErrJobLimit", err)
	}
	mustLease(t, queue, "w1", "j1")
	if _, err := queue.Lease("w2", "j2"); !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("Lease beyond the leased ceiling = %v, want ErrLeaseLimit", err)
	}
	mustComplete(t, queue, "w1", "j1")
	mustLease(t, queue, "w2", "j2")
	if _, err := queue.Enqueue("j3"); !errors.Is(err, impl.ErrJobLimit) {
		t.Fatalf("Enqueue after a completion = %v, want ErrJobLimit", err)
	}
	stats := queue.Stats()
	if stats.Rejected != 3 || stats.Done != 1 || stats.Leased != 1 || stats.Completions != 1 {
		t.Fatalf("Stats() = %+v, want three rejections, one done and one leased job", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.LeaseEpochs = 1
	cfg.SweepBudget = 2
	queue := newQueue(t, cfg)
	for i := 1; i <= 5; i++ {
		mustEnqueue(t, queue, fmt.Sprintf("j%d", i))
	}
	for i := 1; i <= 5; i++ {
		mustLease(t, queue, fmt.Sprintf("w%d", i), fmt.Sprintf("j%d", i))
	}
	mustAdvance(t, queue, 2)
	early := mustSweep(t, queue)
	if early.Examined != 0 || early.Reclaimed != 0 || early.Leased != 5 || early.BudgetLeft != 2 || early.Revision != 11 {
		t.Fatalf("Sweep before the expiry = %+v, want nothing reclaimed", early)
	}
	mustAdvance(t, queue, 3)
	first := mustSweep(t, queue)
	if first.Examined != 2 || first.Reclaimed != 2 || first.Leased != 3 || first.BudgetLeft != 0 || first.Revision != 13 {
		t.Fatalf("first Sweep = %+v, want two of five leases reclaimed", first)
	}
	second := mustSweep(t, queue)
	if second.Reclaimed != 2 || second.Leased != 1 || second.Revision != 14 {
		t.Fatalf("second Sweep = %+v, want two more leases reclaimed", second)
	}
	third := mustSweep(t, queue)
	if third.Reclaimed != 1 || third.Leased != 0 || third.Revision != 15 {
		t.Fatalf("third Sweep = %+v, want the last lease reclaimed", third)
	}
	empty := mustSweep(t, queue)
	if empty.Examined != 0 || empty.Reclaimed != 0 || empty.Leased != 0 || empty.BudgetLeft != 2 || empty.Revision != 15 {
		t.Fatalf("empty Sweep = %+v, want no change", empty)
	}
	if got := queue.LeasedCount(); got != 0 {
		t.Fatalf("LeasedCount() = %d, want 0 after the sweeps", got)
	}
	stats := queue.Stats()
	if stats.Reclaimed != 5 || stats.Sweeps != 5 {
		t.Fatalf("Stats() = %+v, want five sweep calls and five reclaimed leases", stats)
	}
}

func TestSnapshotRoundTripKeepsLeases(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxLeased = 4
	cfg.LeaseEpochs = 3
	queue := newQueue(t, cfg)
	mustEnqueue(t, queue, "j1")
	mustEnqueue(t, queue, "j2")
	mustEnqueue(t, queue, "j3")
	mustLease(t, queue, "w1", "j1")
	mustLease(t, queue, "w2", "j2")
	mustAdvance(t, queue, 2)
	mustRenew(t, queue, "w1", "j1")
	revision := queue.Revision()
	data, err := queue.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewJobLeaseQueue(impl.LeaseConfig{MaxLeased: 1, MaxJobs: 1, LeaseEpochs: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != queue.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, queue.Generation())
	}
	if got := fresh.Revision(); got != revision {
		t.Fatalf("Revision() after restore = %d, want %d", got, revision)
	}
	if got := fresh.Epoch(); got != 2 {
		t.Fatalf("Epoch() after restore = %d, want 2", got)
	}
	if got := fresh.JobCount(); got != 3 {
		t.Fatalf("JobCount() after restore = %d, want 3", got)
	}
	if got := fresh.LeasedCount(); got != 2 {
		t.Fatalf("LeasedCount() after restore = %d, want 2", got)
	}
	if got := fresh.QueuedCount(); got != 1 {
		t.Fatalf("QueuedCount() after restore = %d, want 1", got)
	}
	stored, ok := fresh.LeaseOf("w1")
	if !ok || stored.JobID != "j1" || stored.ExpiresAt != 5 || stored.Renewals != 1 {
		t.Fatalf("LeaseOf(w1) after restore = %+v/%v, want the renewed lease", stored, ok)
	}
	if job, ok := fresh.Job("j1"); !ok || job.State != impl.LeaseJobLeased || job.WorkerID != "w1" {
		t.Fatalf("Job(j1) after restore = %+v/%v, want a leased job", job, ok)
	}
	if got := fresh.JobView(); len(got) != 3 {
		t.Fatalf("JobView() after restore = %+v, want three jobs", got)
	}
	audit, err := fresh.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Jobs != 3 || audit.Leased != 2 || audit.Queued != 1 || audit.Leases != 2 {
		t.Fatalf("Audit() after restore = %+v, want a consistent queue", audit)
	}
	mustEnqueue(t, fresh, "j4")
	mustLease(t, fresh, "w3", "j4")
	mustRenew(t, fresh, "w3", "j4")
	mustComplete(t, fresh, "w2", "j2")
	if got := fresh.DoneCount(); got != 1 {
		t.Fatalf("DoneCount() = %d, want 1", got)
	}
	if got := fresh.LeasedCount(); got != 2 {
		t.Fatalf("LeasedCount() = %d, want 2", got)
	}
	stats := fresh.Stats()
	if stats.Leases != 3 || stats.Renewals != 2 || stats.Completions != 1 {
		t.Fatalf("Stats() = %+v, want three leases, two renewals and one completion", stats)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	queue := newQueue(t, testLeaseConfig())
	mustEnqueue(t, queue, "j1")
	mustLease(t, queue, "w1", "j1")
	good, err := queue.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-lease-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := queue.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		job, ok := queue.Job("j1")
		if !ok || job.State != impl.LeaseJobLeased || job.WorkerID != "w1" {
			t.Fatalf("Job(j1) after rejected payload %d = %+v/%v, want the live lease", i, job, ok)
		}
		if got := queue.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := queue.Epoch(); got != 1 {
			t.Fatalf("Epoch() after rejected payload %d = %d, want 1", i, got)
		}
	}
	next := mustEnqueue(t, queue, "j2")
	if next.Revision != 3 {
		t.Fatalf("Enqueue after rejected payloads = %+v, want revision 3", next)
	}
}

func TestParallelLeasesSeparateJobs(t *testing.T) {
	cfg := testLeaseConfig()
	cfg.MaxLeased = 8
	cfg.MaxJobs = 8
	queue := newQueue(t, cfg)
	const workers = 6
	for i := 0; i < workers; i++ {
		mustEnqueue(t, queue, fmt.Sprintf("j-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			workerID := fmt.Sprintf("w-%d", index)
			jobID := fmt.Sprintf("j-%d", index)
			if _, err := queue.Lease(workerID, jobID); err != nil {
				failures <- fmt.Errorf("Lease(%s, %s): %w", workerID, jobID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel lease: %v", err)
	}
	if got := queue.LeasedCount(); got != workers {
		t.Fatalf("LeasedCount() = %d, want %d", got, workers)
	}
	if got := queue.QueuedCount(); got != 0 {
		t.Fatalf("QueuedCount() = %d, want 0", got)
	}
	for i := 0; i < workers; i++ {
		workerID := fmt.Sprintf("w-%d", i)
		lease, ok := queue.LeaseOf(workerID)
		if !ok || lease.JobID != fmt.Sprintf("j-%d", i) {
			t.Fatalf("LeaseOf(%s) = %+v/%v, want its own job", workerID, lease, ok)
		}
	}
	if got := queue.Revision(); got != workers*2 {
		t.Fatalf("Revision() = %d, want %d after six registrations and six leases", got, workers*2)
	}
	stats := queue.Stats()
	if stats.Leases != workers || stats.Rejected != 0 || stats.Leased != workers {
		t.Fatalf("Stats() = %+v, want %d leases and no rejections", stats, workers)
	}
	audit, err := queue.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Leases != workers || audit.Leased != workers {
		t.Fatalf("Audit() = %+v, want %d consistent leases", audit, workers)
	}
}
