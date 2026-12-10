package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-infra-job-lease-reaper"
)

func TestZZJLRShrinkSnapshotViewIsolationAndReuse(t *testing.T) {
	source := impl.NewJobLeaseQueue(impl.LeaseConfig{
		MaxLeased:   32,
		MaxJobs:     8,
		LeaseEpochs: 2,
		SweepBudget: 4,
	})
	if _, err := source.Enqueue("j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Enqueue("j2"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Lease("w1", "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Lease("w2", "j2"); err != nil {
		t.Fatal(err)
	}
	if err := source.Configure(impl.LeaseConfig{
		MaxLeased:   1,
		MaxJobs:     8,
		LeaseEpochs: 2,
		SweepBudget: 4,
	}); err != nil {
		t.Fatal(err)
	}

	data, err := source.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewJobLeaseQueue(impl.LeaseConfig{
		MaxLeased:   99,
		MaxJobs:     99,
		LeaseEpochs: 9,
		SweepBudget: 9,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore shrunk-cap snapshot: %v", err)
	}
	if got := restored.Config().MaxLeased; got != 1 {
		t.Fatalf("restored MaxLeased=%d, want 1", got)
	}
	if got := restored.LeasedCount(); got != 2 {
		t.Fatalf("restored LeasedCount=%d, want 2", got)
	}
	if audit, err := restored.Audit(); err != nil || !audit.Consistent || audit.Leases != 2 {
		t.Fatalf("restored audit=%+v err=%v", audit, err)
	}

	if _, err := restored.Enqueue("j3"); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Lease("w3", "j3"); !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("over-cap lease error=%v, want ErrLeaseLimit", err)
	}
	if lease, err := restored.Renew("w1", "j1"); err != nil || lease.JobID != "j1" {
		t.Fatalf("existing over-cap renew failed: %+v %v", lease, err)
	}

	view := restored.JobView()
	for i := range view {
		view[i].State = impl.LeaseJobDone
		view[i].WorkerID = "intruder"
		view[i].Revision = 999
	}
	job, ok := restored.Job("j1")
	if !ok || job.State != impl.LeaseJobLeased || job.WorkerID != "w1" || job.Revision != 3 {
		t.Fatalf("internal job changed through view: %+v ok=%v", job, ok)
	}

	if err := restored.Release("w2", "j2"); err != nil {
		t.Fatal(err)
	}
	if err := restored.Release("w1", "j1"); err != nil {
		t.Fatal(err)
	}
	if got := restored.QueuedCount(); got != 3 {
		t.Fatalf("QueuedCount=%d, want j1, j2 and rejected-lease j3", got)
	}
	if _, err := restored.Lease("w3", "j3"); err != nil {
		t.Fatalf("lease after capacity frees: %v", err)
	}
	audit, err := restored.Audit()
	if err != nil || !audit.Consistent || audit.Jobs != 3 || audit.Queued != 2 || audit.Leased != 1 {
		t.Fatalf("final audit=%+v err=%v", audit, err)
	}
}

func TestZZJLRReclaimReturnsJobAndSupportsReloan(t *testing.T) {
	q := impl.NewJobLeaseQueue(impl.LeaseConfig{
		MaxLeased:   8,
		MaxJobs:     8,
		LeaseEpochs: 2,
		SweepBudget: 4,
	})
	if _, err := q.Enqueue("j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue("j2"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Lease("w1", "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Renew("w1", "j1"); err != nil {
		t.Fatal(err)
	}
	if err := q.Advance(4); err != nil {
		t.Fatal(err)
	}
	report, err := q.Sweep()
	if err != nil {
		t.Fatal(err)
	}
	if report.Reclaimed != 1 || report.Leased != 0 || report.Queued != 2 {
		t.Fatalf("sweep report=%+v", report)
	}
	job, ok := q.Job("j1")
	if !ok || job.State != impl.LeaseJobQueued || job.WorkerID != "" {
		t.Fatalf("reclaimed job=%+v ok=%v", job, ok)
	}
	if _, ok := q.LeaseOf("w1"); ok {
		t.Fatal("old worker lease remains after sweep")
	}
	if _, err := q.Lease("w2", "j1"); err != nil {
		t.Fatalf("re-loan reclaimed job: %v", err)
	}
	if audit, err := q.Audit(); err != nil || !audit.Consistent || audit.Queued != 1 || audit.Leased != 1 {
		t.Fatalf("audit=%+v err=%v", audit, err)
	}
}
