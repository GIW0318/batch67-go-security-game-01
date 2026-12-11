package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-work-stealing-scheduler"
)

func testStealConfig() impl.StealConfig {
	return impl.StealConfig{MaxQueues: 4, MaxTasks: 16, StealBatch: 2}
}

func mustAddQueue(t *testing.T, s *impl.StealScheduler, id string) impl.Queue {
	t.Helper()
	queue, err := s.AddQueue(id)
	if err != nil {
		t.Fatalf("AddQueue(%q) failed: %v", id, err)
	}
	return queue
}

func mustSubmitTask(t *testing.T, s *impl.StealScheduler, queueID, taskID string) impl.Task {
	t.Helper()
	task, err := s.Submit(queueID, taskID)
	if err != nil {
		t.Fatalf("Submit(%q, %q) failed: %v", queueID, taskID, err)
	}
	return task
}

func TestNewSchedulerStartsEmpty(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	queue := mustAddQueue(t, s, "queue-1")
	if queue.ID != "queue-1" || queue.Pending != 0 || queue.Stolen != 0 {
		t.Fatalf("queue = %+v, want an empty queue", queue)
	}
	if stats := s.Stats(); stats.Queues != 1 || stats.Tasks != 0 {
		t.Fatalf("stats = %+v, want one empty queue", stats)
	}
}

func TestConfigureReplacesStealLimits(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	cfg := impl.StealConfig{MaxQueues: 8, MaxTasks: 32, StealBatch: 4}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustAddQueue(t, s, "queue-cfg")
	mustSubmitTask(t, s, "queue-cfg", "task-cfg")
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	cases := []impl.StealConfig{
		{MaxQueues: 0, MaxTasks: 8, StealBatch: 1},
		{MaxQueues: 2, MaxTasks: 0, StealBatch: 1},
		{MaxQueues: 2, MaxTasks: 8, StealBatch: 0},
	}
	for i, cfg := range cases {
		if err := s.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestAddQueueRecordsQueue(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-2")
	stored, ok := s.Queue("queue-2")
	if !ok || stored.Pending != 0 {
		t.Fatalf("queue = %+v/%v, want the empty queue", stored, ok)
	}
	if queues := s.Queues(); len(queues) != 1 || queues[0].ID != "queue-2" {
		t.Fatalf("Queues = %+v, want the single queue", queues)
	}
}

func TestSubmitAppendsPendingTask(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-3")
	task := mustSubmitTask(t, s, "queue-3", "task-1")
	if task.ID != "task-1" || task.Queue != "queue-3" || task.State != impl.TaskPending || task.Worker != "" {
		t.Fatalf("task = %+v, want a pending task", task)
	}
	if got := s.Pending("queue-3"); got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
}

func TestClaimTakesOldestTask(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-4")
	mustSubmitTask(t, s, "queue-4", "task-1")
	mustSubmitTask(t, s, "queue-4", "task-2")
	claimed, err := s.Claim("queue-4", "worker-1")
	if err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	if claimed.ID != "task-1" || claimed.State != impl.TaskClaimed || claimed.Worker != "worker-1" {
		t.Fatalf("task = %+v, want the oldest task claimed by worker-1", claimed)
	}
	if got := s.Pending("queue-4"); got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
	if stats := s.Stats(); stats.Claims != 1 {
		t.Fatalf("stats = %+v, want one claim", stats)
	}
}

func TestStealTakesBatchFromVictim(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-5")
	mustAddQueue(t, s, "queue-6")
	for i := 1; i <= 3; i++ {
		mustSubmitTask(t, s, "queue-5", fmt.Sprintf("task-%d", i))
	}
	stolen, err := s.Steal("queue-6", "queue-5", "worker-2")
	if err != nil {
		t.Fatalf("Steal failed: %v", err)
	}
	if len(stolen) != 2 || stolen[0].State != impl.TaskClaimed || stolen[0].Worker != "worker-2" {
		t.Fatalf("stolen = %+v, want the two-task steal batch", stolen)
	}
	if got := s.Pending("queue-5"); got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
	if got := s.Stolen("queue-5"); got != 2 {
		t.Fatalf("Stolen = %d, want 2", got)
	}
	if stats := s.Stats(); stats.Steals != 1 {
		t.Fatalf("stats = %+v, want one steal", stats)
	}
}

func TestCompleteMarksClaimedTaskDone(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-7")
	mustSubmitTask(t, s, "queue-7", "task-1")
	if _, err := s.Claim("queue-7", "worker-3"); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	done, err := s.Complete("task-1")
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if done.State != impl.TaskDone || done.Worker != "worker-3" {
		t.Fatalf("task = %+v, want the done task", done)
	}
	if _, err := s.Complete("task-1"); !errors.Is(err, impl.ErrTaskNotClaimed) {
		t.Fatalf("second complete error = %v, want ErrTaskNotClaimed", err)
	}
	if stats := s.Stats(); stats.Done != 1 {
		t.Fatalf("stats = %+v, want one done task", stats)
	}
}

func TestDuplicateQueueAndTaskRejected(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-8")
	if _, err := s.AddQueue("queue-8"); !errors.Is(err, impl.ErrQueueExists) {
		t.Fatalf("duplicate queue error = %v, want ErrQueueExists", err)
	}
	mustSubmitTask(t, s, "queue-8", "task-1")
	if _, err := s.Submit("queue-8", "task-1"); !errors.Is(err, impl.ErrTaskExists) {
		t.Fatalf("duplicate task error = %v, want ErrTaskExists", err)
	}
	if _, err := s.Submit("missing", "task-2"); !errors.Is(err, impl.ErrQueueNotFound) {
		t.Fatalf("unknown queue error = %v, want ErrQueueNotFound", err)
	}
}

func TestClaimAndStealEmptyQueueRejected(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-9")
	mustAddQueue(t, s, "queue-10")
	if _, err := s.Claim("queue-9", "worker-4"); !errors.Is(err, impl.ErrQueueEmpty) {
		t.Fatalf("empty claim error = %v, want ErrQueueEmpty", err)
	}
	if _, err := s.Steal("queue-9", "queue-10", "worker-4"); !errors.Is(err, impl.ErrQueueEmpty) {
		t.Fatalf("empty steal error = %v, want ErrQueueEmpty", err)
	}
}

func TestStealFromSameQueueRejected(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-11")
	mustSubmitTask(t, s, "queue-11", "task-1")
	if _, err := s.Steal("queue-11", "queue-11", "worker-5"); !errors.Is(err, impl.ErrInvalidSteal) {
		t.Fatalf("same queue steal error = %v, want ErrInvalidSteal", err)
	}
	if got := s.Pending("queue-11"); got != 1 {
		t.Fatalf("Pending = %d, want the task retained", got)
	}
}

func TestCompleteRejectsUnclaimedTask(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "queue-12")
	mustSubmitTask(t, s, "queue-12", "task-1")
	if _, err := s.Complete("task-1"); !errors.Is(err, impl.ErrTaskNotClaimed) {
		t.Fatalf("pending complete error = %v, want ErrTaskNotClaimed", err)
	}
	if _, err := s.Complete("missing"); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("unknown complete error = %v, want ErrTaskNotFound", err)
	}
}

func TestQueueAndTaskCapsEnforced(t *testing.T) {
	cfg := impl.StealConfig{MaxQueues: 2, MaxTasks: 3, StealBatch: 1}
	s := impl.NewStealScheduler(cfg)
	mustAddQueue(t, s, "cap-1")
	mustAddQueue(t, s, "cap-2")
	if _, err := s.AddQueue("cap-3"); !errors.Is(err, impl.ErrQueueCap) {
		t.Fatalf("queue cap error = %v, want ErrQueueCap", err)
	}
	mustSubmitTask(t, s, "cap-1", "task-1")
	mustSubmitTask(t, s, "cap-1", "task-2")
	mustSubmitTask(t, s, "cap-2", "task-3")
	if _, err := s.Submit("cap-2", "task-4"); !errors.Is(err, impl.ErrTaskCap) {
		t.Fatalf("task cap error = %v, want ErrTaskCap", err)
	}
	if got := s.Stats().Tasks; got != 3 {
		t.Fatalf("Tasks = %d, want 3", got)
	}
}

func TestSnapshotRestoresQueuesAndClaims(t *testing.T) {
	s := impl.NewStealScheduler(testStealConfig())
	mustAddQueue(t, s, "snap-1")
	mustAddQueue(t, s, "snap-2")
	mustSubmitTask(t, s, "snap-1", "task-1")
	mustSubmitTask(t, s, "snap-1", "task-2")
	mustSubmitTask(t, s, "snap-1", "task-3")
	if _, err := s.Claim("snap-1", "worker-1"); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	if _, err := s.Steal("snap-2", "snap-1", "worker-2"); err != nil {
		t.Fatalf("Steal failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewStealScheduler(testStealConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	task, ok := restored.Task("task-1")
	if !ok || task.State != impl.TaskClaimed || task.Worker != "worker-1" {
		t.Fatalf("restored task = %+v/%v, want the claimed task", task, ok)
	}
	if got := restored.Stolen("snap-1"); got != 2 {
		t.Fatalf("Stolen = %d, want 2", got)
	}
	if got := restored.Pending("snap-1"); got != 0 {
		t.Fatalf("Pending = %d, want 0", got)
	}
	mustSubmitTask(t, restored, "snap-1", "task-4")
	if _, err := restored.Claim("snap-1", "worker-3"); err != nil {
		t.Fatalf("Claim after restore failed: %v", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentSubmitsOnDifferentQueues(t *testing.T) {
	cfg := impl.StealConfig{MaxQueues: 16, MaxTasks: 16, StealBatch: 2}
	s := impl.NewStealScheduler(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustAddQueue(t, s, fmt.Sprintf("queue-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Submit(fmt.Sprintf("queue-%02d", i), fmt.Sprintf("task-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("submit %d failed: %v", i, err)
		}
	}
	if stats := s.Stats(); stats.Tasks != workers || stats.Pending != workers {
		t.Fatalf("stats = %+v, want %d pending tasks", stats, workers)
	}
}
