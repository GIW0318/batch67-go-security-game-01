package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-replica-rebuild-throttle"
)

func testRebuildConfig() impl.RebuildConfig {
	return impl.RebuildConfig{
		BatchBlocks: 512,
		MaxReplicas: 8,
		MaxQueue:    4,
		SealBudget:  2,
	}
}

func newScheduler(t *testing.T, cfg impl.RebuildConfig) *impl.RebuildScheduler {
	t.Helper()
	scheduler := impl.NewRebuildScheduler(cfg)
	if scheduler == nil {
		t.Fatal("NewRebuildScheduler returned nil")
	}
	return scheduler
}

func detectReplica(t *testing.T, scheduler *impl.RebuildScheduler, replicaID string, blocks int) impl.ReplicaHandle {
	t.Helper()
	handle, err := scheduler.Detect(replicaID, blocks)
	if err != nil {
		t.Fatalf("Detect(%s, %d): %v", replicaID, blocks, err)
	}
	return handle
}

func rebuildReplica(t *testing.T, scheduler *impl.RebuildScheduler, handle impl.ReplicaHandle) impl.BatchReport {
	t.Helper()
	report, err := scheduler.Rebuild(handle)
	if err != nil {
		t.Fatalf("Rebuild(%+v): %v", handle, err)
	}
	return report
}

func completeReplica(t *testing.T, scheduler *impl.RebuildScheduler, handle impl.ReplicaHandle) impl.CompleteReport {
	t.Helper()
	report, err := scheduler.Complete(handle)
	if err != nil {
		t.Fatalf("Complete(%+v): %v", handle, err)
	}
	return report
}

func rebuildToEnd(t *testing.T, scheduler *impl.RebuildScheduler, handle impl.ReplicaHandle) impl.BatchReport {
	t.Helper()
	var last impl.BatchReport
	for {
		state, ok := scheduler.Progress(handle.ReplicaID)
		if !ok {
			t.Fatalf("Progress(%s) missing during rebuild", handle.ReplicaID)
		}
		if state.Rebuilt >= state.Blocks {
			return last
		}
		last = rebuildReplica(t, scheduler, handle)
	}
}

func TestNewSchedulerStartsEmpty(t *testing.T) {
	cfg := testRebuildConfig()
	scheduler := newScheduler(t, cfg)
	if got := scheduler.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := scheduler.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := scheduler.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0", got)
	}
	if got := scheduler.ReplicaCount(); got != 0 {
		t.Fatalf("ReplicaCount() = %d, want 0", got)
	}
	if got := scheduler.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := scheduler.CompleteCount(); got != 0 {
		t.Fatalf("CompleteCount() = %d, want 0", got)
	}
	if got := scheduler.Replicas(); len(got) != 0 {
		t.Fatalf("Replicas() = %+v, want no replicas", got)
	}
	if got := scheduler.Queued(); len(got) != 0 {
		t.Fatalf("Queued() = %+v, want no replicas", got)
	}
	if got := scheduler.ProgressView(); len(got) != 0 {
		t.Fatalf("ProgressView() = %+v, want no replicas", got)
	}
	if _, ok := scheduler.Replica("r3"); ok {
		t.Fatal("Replica reported a replica that was never detected")
	}
	if _, ok := scheduler.Progress("r3"); ok {
		t.Fatal("Progress reported a replica that was never detected")
	}
	if _, ok := scheduler.Handle("r3"); ok {
		t.Fatal("Handle reported a replica that was never detected")
	}
	stats := scheduler.Stats()
	if stats.Replicas != 0 || stats.Queued != 0 || stats.Batches != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty scheduler", stats)
	}
	audit, err := scheduler.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Replicas != 0 || audit.Blocks != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty scheduler", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testRebuildConfig()
	scheduler := newScheduler(t, cfg)
	wider := cfg
	wider.BatchBlocks = 256
	wider.MaxReplicas = 16
	wider.MaxQueue = 8
	wider.SealBudget = 4
	if err := scheduler.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := scheduler.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := scheduler.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	handle := detectReplica(t, scheduler, "r3", 600)
	report := rebuildReplica(t, scheduler, handle)
	if report.Batch != 256 || report.Remaining != 344 {
		t.Fatalf("Rebuild under the new batch ceiling = %+v, want a 256 block batch", report)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRebuildConfig()
	scheduler := newScheduler(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RebuildConfig
	}{
		{"zero batch", impl.RebuildConfig{BatchBlocks: 0, MaxReplicas: 4, MaxQueue: 2, SealBudget: 2}},
		{"negative replicas", impl.RebuildConfig{BatchBlocks: 128, MaxReplicas: -1, MaxQueue: 2, SealBudget: 2}},
		{"zero queue", impl.RebuildConfig{BatchBlocks: 128, MaxReplicas: 4, MaxQueue: 0, SealBudget: 2}},
		{"zero seal budget", impl.RebuildConfig{BatchBlocks: 128, MaxReplicas: 4, MaxQueue: 2, SealBudget: 0}},
	}
	for _, testCase := range cases {
		if err := scheduler.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := scheduler.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := scheduler.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestDetectQueuesReplica(t *testing.T) {
	scheduler := newScheduler(t, testRebuildConfig())
	handle := detectReplica(t, scheduler, "r3", 1024)
	if handle.ReplicaID != "r3" || handle.Incarnation != 1 {
		t.Fatalf("Detect = %+v, want the first incarnation of r3", handle)
	}
	state, ok := scheduler.Replica("r3")
	if !ok || state.State != impl.ReplicaQueued || state.Blocks != 1024 || state.Rebuilt != 0 || state.Revision != 1 {
		t.Fatalf("Replica(r3) = %+v/%v, want a queued replica with 1024 blocks", state, ok)
	}
	if got := scheduler.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	queued := scheduler.Queued()
	if len(queued) != 1 || queued[0].ReplicaID != "r3" {
		t.Fatalf("Queued() = %+v, want r3", queued)
	}
	if got := scheduler.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	stats := scheduler.Stats()
	if stats.Replicas != 1 || stats.Queued != 1 || stats.Blocks != 1024 || stats.Rebuilt != 0 {
		t.Fatalf("Stats() = %+v, want one queued replica", stats)
	}
}

func TestRebuildAdvancesInBatches(t *testing.T) {
	scheduler := newScheduler(t, testRebuildConfig())
	handle := detectReplica(t, scheduler, "r3", 1000)
	first := rebuildReplica(t, scheduler, handle)
	if first.Batch != 512 || first.Rebuilt != 512 || first.Remaining != 488 || first.Blocks != 1000 {
		t.Fatalf("first Rebuild = %+v, want a 512 block batch with 488 remaining", first)
	}
	state, ok := scheduler.Replica("r3")
	if !ok || state.State != impl.ReplicaRebuilding || state.Rebuilt != 512 {
		t.Fatalf("Replica(r3) = %+v/%v, want a rebuilding replica at 512 blocks", state, ok)
	}
	second := rebuildReplica(t, scheduler, handle)
	if second.Batch != 488 || second.Rebuilt != 1000 || second.Remaining != 0 {
		t.Fatalf("second Rebuild = %+v, want the last 488 blocks", second)
	}
	state, ok = scheduler.Replica("r3")
	if !ok || state.State != impl.ReplicaRebuilt {
		t.Fatalf("Replica(r3) = %+v/%v, want a rebuilt replica", state, ok)
	}
	if _, err := scheduler.Rebuild(handle); !errors.Is(err, impl.ErrReplicaState) {
		t.Fatalf("Rebuild on a fully rebuilt replica = %v, want ErrReplicaState", err)
	}
	stats := scheduler.Stats()
	if stats.Batches != 2 || stats.Rebuilt != 1000 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two batches covering 1000 blocks", stats)
	}
}

func TestCompleteAfterFullRebuild(t *testing.T) {
	scheduler := newScheduler(t, testRebuildConfig())
	handle := detectReplica(t, scheduler, "r3", 600)
	rebuildReplica(t, scheduler, handle)
	last := rebuildReplica(t, scheduler, handle)
	if last.Rebuilt != 600 || last.Remaining != 0 {
		t.Fatalf("last Rebuild = %+v, want every block copied", last)
	}
	report := completeReplica(t, scheduler, handle)
	if report.ReplicaID != "r3" || report.Blocks != 600 || report.Revision != 4 {
		t.Fatalf("Complete = %+v, want completion at revision 4", report)
	}
	state, ok := scheduler.Replica("r3")
	if !ok || state.State != impl.ReplicaComplete {
		t.Fatalf("Replica(r3) = %+v/%v, want a completed replica", state, ok)
	}
	if got := scheduler.CompleteCount(); got != 1 {
		t.Fatalf("CompleteCount() = %d, want 1", got)
	}
	if got := scheduler.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	stats := scheduler.Stats()
	if stats.Completions != 1 || stats.Complete != 1 {
		t.Fatalf("Stats() = %+v, want one completion", stats)
	}
}

func TestDetachAndReattachReusesSlot(t *testing.T) {
	scheduler := newScheduler(t, testRebuildConfig())
	handle := detectReplica(t, scheduler, "r3", 700)
	rebuildToEnd(t, scheduler, handle)
	completeReplica(t, scheduler, handle)
	if err := scheduler.Detach(handle); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	state, ok := scheduler.Replica("r3")
	if !ok || state.State != impl.ReplicaDetached {
		t.Fatalf("Replica(r3) = %+v/%v, want a detached replica", state, ok)
	}
	report, err := scheduler.Reattach(handle)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	if report.ReplicaID != "r3" || report.Previous != 1 || report.Incarnation != 2 || report.Blocks != 700 {
		t.Fatalf("Reattach = %+v, want incarnation 2 with 700 blocks", report)
	}
	reused, ok := scheduler.Handle("r3")
	if !ok || reused.Incarnation != 2 {
		t.Fatalf("Handle(r3) = %+v/%v, want incarnation 2", reused, ok)
	}
	state, ok = scheduler.Replica("r3")
	if !ok || state.State != impl.ReplicaQueued || state.Rebuilt != 0 || state.Incarnation != 2 {
		t.Fatalf("Replica(r3) after the reuse = %+v/%v, want a fresh queued incarnation", state, ok)
	}
	batch := rebuildReplica(t, scheduler, reused)
	if batch.Batch != 512 || batch.Rebuilt != 512 {
		t.Fatalf("Rebuild after the reuse = %+v, want a 512 block batch", batch)
	}
	stats := scheduler.Stats()
	if stats.Reattachments != 1 || stats.Completions != 1 {
		t.Fatalf("Stats() = %+v, want one completion and one reattachment", stats)
	}
}

func TestDetectRejectsInvalidReplica(t *testing.T) {
	scheduler := newScheduler(t, testRebuildConfig())
	if _, err := scheduler.Detect("", 100); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Detect with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := scheduler.Detect("r3", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Detect with zero blocks = %v, want ErrInvalidArgument", err)
	}
	detectReplica(t, scheduler, "r3", 100)
	if _, err := scheduler.Detect("r3", 100); !errors.Is(err, impl.ErrReplicaExists) {
		t.Fatalf("repeated Detect = %v, want ErrReplicaExists", err)
	}
	if got := scheduler.ReplicaCount(); got != 1 {
		t.Fatalf("ReplicaCount() = %d, want 1", got)
	}
	stats := scheduler.Stats()
	if stats.Rejected != 3 || stats.Replicas != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one replica", stats)
	}
}

func TestRebuildRejectsMissingOrComplete(t *testing.T) {
	scheduler := newScheduler(t, testRebuildConfig())
	if _, err := scheduler.Rebuild(impl.ReplicaHandle{ReplicaID: "r9", Incarnation: 1}); !errors.Is(err, impl.ErrReplicaMissing) {
		t.Fatalf("Rebuild for an unknown replica = %v, want ErrReplicaMissing", err)
	}
	handle := detectReplica(t, scheduler, "r3", 600)
	rebuildToEnd(t, scheduler, handle)
	completeReplica(t, scheduler, handle)
	if _, err := scheduler.Rebuild(handle); !errors.Is(err, impl.ErrReplicaState) {
		t.Fatalf("Rebuild on a completed replica = %v, want ErrReplicaState", err)
	}
	if _, err := scheduler.Complete(handle); !errors.Is(err, impl.ErrReplicaState) {
		t.Fatalf("repeated Complete = %v, want ErrReplicaState", err)
	}
	stats := scheduler.Stats()
	if stats.Rejected != 3 || stats.Completions != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one completion", stats)
	}
}

func TestCompleteRejectsIncompleteRebuild(t *testing.T) {
	scheduler := newScheduler(t, testRebuildConfig())
	handle := detectReplica(t, scheduler, "r3", 1000)
	batch := rebuildReplica(t, scheduler, handle)
	if batch.Remaining != 488 {
		t.Fatalf("Rebuild = %+v, want 488 blocks remaining", batch)
	}
	if _, err := scheduler.Complete(handle); !errors.Is(err, impl.ErrReplicaState) {
		t.Fatalf("Complete before the rebuild finished = %v, want ErrReplicaState", err)
	}
	state, ok := scheduler.Replica("r3")
	if !ok || state.State != impl.ReplicaRebuilding || state.Rebuilt != 512 {
		t.Fatalf("Replica(r3) = %+v/%v, want the progress preserved", state, ok)
	}
	if got := scheduler.CompleteCount(); got != 0 {
		t.Fatalf("CompleteCount() = %d, want 0", got)
	}
}

func TestReplicaCapacityQuota(t *testing.T) {
	cfg := testRebuildConfig()
	cfg.MaxReplicas = 2
	cfg.MaxQueue = 1
	scheduler := newScheduler(t, cfg)
	first := detectReplica(t, scheduler, "r1", 512)
	if _, err := scheduler.Detect("r2", 512); !errors.Is(err, impl.ErrQueueLimit) {
		t.Fatalf("Detect while the queue is full = %v, want ErrQueueLimit", err)
	}
	rebuildReplica(t, scheduler, first)
	second := detectReplica(t, scheduler, "r2", 512)
	rebuildReplica(t, scheduler, second)
	if _, err := scheduler.Detect("r3", 512); !errors.Is(err, impl.ErrReplicaLimit) {
		t.Fatalf("Detect beyond the replica ceiling = %v, want ErrReplicaLimit", err)
	}
	if got := scheduler.ReplicaCount(); got != 2 {
		t.Fatalf("ReplicaCount() = %d, want 2", got)
	}
	stats := scheduler.Stats()
	if stats.Rejected != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", stats.Rejected)
	}
}

func TestSealStaysWithinBudget(t *testing.T) {
	cfg := testRebuildConfig()
	cfg.SealBudget = 2
	scheduler := newScheduler(t, cfg)
	for _, replicaID := range []string{"r1", "r2", "r3"} {
		handle := detectReplica(t, scheduler, replicaID, 512)
		rebuildReplica(t, scheduler, handle)
		completeReplica(t, scheduler, handle)
	}
	first, err := scheduler.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Examined != 2 || first.Sealed != 2 || first.Remaining != 1 || first.BudgetLeft != 0 {
		t.Fatalf("first Seal = %+v, want two of three completed records sealed", first)
	}
	if got := scheduler.ReplicaCount(); got != 1 {
		t.Fatalf("ReplicaCount() = %d, want 1 after the first seal", got)
	}
	second, err := scheduler.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Sealed != 1 || second.Remaining != 0 {
		t.Fatalf("second Seal = %+v, want the last completed record sealed", second)
	}
	if second.Generation <= first.Generation {
		t.Fatalf("Seal generations = %d then %d, want the second pass to advance", first.Generation, second.Generation)
	}
	empty, err := scheduler.Seal()
	if err != nil {
		t.Fatalf("empty Seal: %v", err)
	}
	if empty.Examined != 0 || empty.Sealed != 0 || empty.BudgetLeft != cfg.SealBudget || empty.Generation != second.Generation {
		t.Fatalf("empty Seal = %+v, want no change", empty)
	}
	stats := scheduler.Stats()
	if stats.Sealed != 3 || stats.Complete != 0 {
		t.Fatalf("Stats() = %+v, want three sealed records", stats)
	}
}

func TestSnapshotRoundTripKeepsProgress(t *testing.T) {
	cfg := testRebuildConfig()
	scheduler := newScheduler(t, cfg)
	handle := detectReplica(t, scheduler, "r3", 1000)
	rebuildReplica(t, scheduler, handle)
	data, err := scheduler.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRebuildScheduler(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.ReplicaCount(); got != 1 {
		t.Fatalf("ReplicaCount() after restore = %d, want 1", got)
	}
	state, ok := fresh.Progress("r3")
	if !ok || state.Rebuilt != 512 || state.Blocks != 1000 || state.State != impl.ReplicaRebuilding {
		t.Fatalf("Progress(r3) after restore = %+v/%v, want 512 of 1000 blocks", state, ok)
	}
	restored, ok := fresh.Handle("r3")
	if !ok || restored.Incarnation != 1 {
		t.Fatalf("Handle(r3) after restore = %+v/%v, want incarnation 1", restored, ok)
	}
	last := rebuildReplica(t, fresh, restored)
	if last.Batch != 488 || last.Rebuilt != 1000 {
		t.Fatalf("Rebuild after restore = %+v, want the remaining 488 blocks", last)
	}
	completeReplica(t, fresh, restored)
	if got := fresh.CompleteCount(); got != 1 {
		t.Fatalf("CompleteCount() after restore = %d, want 1", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testRebuildConfig()
	scheduler := newScheduler(t, cfg)
	handle := detectReplica(t, scheduler, "r3", 1000)
	rebuildReplica(t, scheduler, handle)
	good, err := scheduler.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-rebuild-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := scheduler.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := scheduler.ReplicaCount(); got != 1 {
			t.Fatalf("ReplicaCount() after rejected payload %d = %d, want 1", i, got)
		}
		if state, ok := scheduler.Progress("r3"); !ok || state.Rebuilt != 512 {
			t.Fatalf("Progress(r3) after rejected payload %d = %+v/%v, want 512 blocks", i, state, ok)
		}
		if got := scheduler.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
	}
	rebuildReplica(t, scheduler, handle)
	if state, ok := scheduler.Progress("r3"); !ok || state.Rebuilt != 1000 {
		t.Fatalf("Progress(r3) after the rejected payloads = %+v/%v, want the rebuild continued", state, ok)
	}
}

func TestParallelReplicasRebuildSeparately(t *testing.T) {
	cfg := testRebuildConfig()
	cfg.MaxReplicas = 16
	cfg.MaxQueue = 16
	scheduler := newScheduler(t, cfg)
	const replicas = 6
	handles := make([]impl.ReplicaHandle, replicas)
	var wg sync.WaitGroup
	failures := make(chan error, replicas)
	for i := 0; i < replicas; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			replicaID := fmt.Sprintf("r%d", index)
			handle, err := scheduler.Detect(replicaID, 512)
			if err != nil {
				failures <- fmt.Errorf("Detect(%s): %w", replicaID, err)
				return
			}
			handles[index] = handle
			if _, err := scheduler.Rebuild(handle); err != nil {
				failures <- fmt.Errorf("Rebuild(%s): %w", replicaID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel rebuild: %v", err)
	}
	if got := scheduler.ReplicaCount(); got != replicas {
		t.Fatalf("ReplicaCount() = %d, want %d", got, replicas)
	}
	for i := 0; i < replicas; i++ {
		replicaID := fmt.Sprintf("r%d", i)
		state, ok := scheduler.Progress(replicaID)
		if !ok || state.Rebuilt != 512 || state.State != impl.ReplicaRebuilt {
			t.Fatalf("Progress(%s) = %+v/%v, want a fully rebuilt replica", replicaID, state, ok)
		}
		if handles[i].ReplicaID != replicaID || handles[i].Incarnation != 1 {
			t.Fatalf("handle %d = %+v, want the first incarnation of %s", i, handles[i], replicaID)
		}
	}
	stats := scheduler.Stats()
	if stats.Replicas != replicas || stats.Batches != replicas || stats.Rebuilt != 512*replicas {
		t.Fatalf("Stats() = %+v, want %d rebuilt replicas", stats, replicas)
	}
	if got := scheduler.Generation(); got != 1+2*replicas {
		t.Fatalf("Generation() = %d, want %d", got, 1+2*replicas)
	}
}
