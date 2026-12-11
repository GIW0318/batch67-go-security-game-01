package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-time-wheel-delay-queue"
)

func testWheelConfig() impl.WheelConfig {
	return impl.WheelConfig{
		Slots:      4,
		TickMillis: 10,
		MaxTasks:   4,
		MaxPerSlot: 2,
	}
}

func newTestDelayQueue(t *testing.T, cfg impl.WheelConfig) *impl.DelayQueue {
	t.Helper()
	return impl.NewDelayQueue(cfg)
}

func mustSchedule(t *testing.T, q *impl.DelayQueue, id string, delay int64) impl.Task {
	t.Helper()
	task, err := q.Schedule(id, delay)
	if err != nil {
		t.Fatalf("Schedule(%q, %d) failed: %v", id, delay, err)
	}
	return task
}

func TestNewQueueStartsEmpty(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	if got := q.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := q.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	task := mustSchedule(t, q, "t1", 5)
	if task.ID != "t1" || task.DueTick != 5 || task.State != impl.TaskPending || task.Generation != 1 {
		t.Fatalf("task = %+v, want a pending first-generation task due at 5", task)
	}
	if due, ok := q.NextDue(); !ok || due != 5 {
		t.Fatalf("NextDue() = %d/%v, want 5", due, ok)
	}
	if got := q.Stats().Tasks; got != 1 {
		t.Fatalf("Stats().Tasks = %d, want 1", got)
	}
}

func TestConfigureReplacesQueueLimits(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	cfg := impl.WheelConfig{Slots: 8, TickMillis: 10, MaxTasks: 8, MaxPerSlot: 4}
	if err := q.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := q.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 1; i <= 6; i++ {
		mustSchedule(t, q, fmt.Sprintf("t-%d", i), int64(i))
	}
	if got := q.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	if got := q.Slots(); got != 8 {
		t.Fatalf("Slots() = %d, want 8", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	cases := []impl.WheelConfig{
		{Slots: 0, TickMillis: 10, MaxTasks: 4, MaxPerSlot: 2},
		{Slots: 4, TickMillis: 0, MaxTasks: 4, MaxPerSlot: 2},
		{Slots: 4, TickMillis: 10, MaxTasks: 0, MaxPerSlot: 2},
		{Slots: 4, TickMillis: 10, MaxTasks: 4, MaxPerSlot: 0},
	}
	for i, cfg := range cases {
		if err := q.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := q.Config(); got != testWheelConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestScheduleRecordsDueTick(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	mustSchedule(t, q, "t1", 5)
	task, ok := q.TaskOf("t1")
	if !ok || task.DueTick != 5 || task.State != impl.TaskPending {
		t.Fatalf("TaskOf() = %+v/%v, want the pending task", task, ok)
	}
	if got := q.SlotOf(5); got != 1 {
		t.Fatalf("SlotOf(5) = %d, want 1", got)
	}
	if got := q.ScheduledAt(5); len(got) != 1 || got[0].ID != "t1" {
		t.Fatalf("ScheduledAt(5) = %+v, want task t1", got)
	}
	if state, err := q.StateOf("t1"); err != nil || state != impl.TaskPending {
		t.Fatalf("StateOf() = %q/%v, want pending", state, err)
	}
}

func TestPopDueFiresOnlyDueTasks(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	mustSchedule(t, q, "early", 3)
	mustSchedule(t, q, "late", 10)
	fired, err := q.PopDue(5)
	if err != nil {
		t.Fatalf("PopDue failed: %v", err)
	}
	if len(fired) != 1 || fired[0].ID != "early" || fired[0].State != impl.TaskFired {
		t.Fatalf("fired = %+v, want only the early task", fired)
	}
	if got := q.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := q.DueCount(); got != 1 {
		t.Fatalf("DueCount() = %d, want 1", got)
	}
	if task, ok := q.TaskOf("late"); !ok || task.State != impl.TaskPending {
		t.Fatalf("late task = %+v/%v, want it still pending", task, ok)
	}
	again, err := q.PopDue(5)
	if err != nil || len(again) != 0 {
		t.Fatalf("PopDue again = %+v/%v, want no tasks", again, err)
	}
	if got := q.Stats().Fired; got != 1 {
		t.Fatalf("Stats().Fired = %d, want 1", got)
	}
}

func TestCancelRemovesFromWheel(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	mustSchedule(t, q, "t1", 3)
	cancelled, err := q.Cancel("t1")
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if cancelled.State != impl.TaskCancelled {
		t.Fatalf("task = %+v, want the cancelled state", cancelled)
	}
	if got := q.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if _, ok := q.NextDue(); ok {
		t.Fatalf("NextDue() found a task, want none")
	}
	fired, err := q.PopDue(10)
	if err != nil || len(fired) != 0 {
		t.Fatalf("PopDue = %+v/%v, want the cancelled task not to fire", fired, err)
	}
	if got := q.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want the cancelled task retained", got)
	}
	if got := q.Stats().Cancelled; got != 1 {
		t.Fatalf("Stats().Cancelled = %d, want 1", got)
	}
}

func TestRescheduleMovesDueTick(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	mustSchedule(t, q, "t1", 3)
	moved, err := q.Reschedule("t1", 20)
	if err != nil {
		t.Fatalf("Reschedule failed: %v", err)
	}
	if moved.DueTick != 20 || moved.Generation != 2 || moved.State != impl.TaskPending {
		t.Fatalf("task = %+v, want the task moved to tick 20 in generation 2", moved)
	}
	fired, err := q.PopDue(5)
	if err != nil || len(fired) != 0 {
		t.Fatalf("PopDue = %+v/%v, want the rescheduled task not to fire", fired, err)
	}
	if due, ok := q.NextDue(); !ok || due != 20 {
		t.Fatalf("NextDue() = %d/%v, want 20", due, ok)
	}
	if got := q.Stats().Rescheduled; got != 1 {
		t.Fatalf("Stats().Rescheduled = %d, want 1", got)
	}
}

func TestScheduleRejectsDuplicateTask(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	mustSchedule(t, q, "t1", 1)
	if _, err := q.Schedule("t1", 2); !errors.Is(err, impl.ErrDuplicateTask) {
		t.Fatalf("duplicate task error = %v, want ErrDuplicateTask", err)
	}
	if got := q.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if got := q.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestCancelRejectsUnknownTask(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	if _, err := q.Cancel("missing"); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("cancel unknown error = %v, want ErrTaskNotFound", err)
	}
	if _, err := q.StateOf("missing"); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("state of unknown error = %v, want ErrTaskNotFound", err)
	}
	if _, err := q.Reschedule("missing", 5); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("reschedule unknown error = %v, want ErrTaskNotFound", err)
	}
}

func TestScheduleRejectsNonPositiveDelay(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	for _, delay := range []int64{0, -1} {
		if _, err := q.Schedule("t1", delay); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("delay %d error = %v, want ErrInvalidArgument", delay, err)
		}
	}
	if _, err := q.Schedule("", 5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty id error = %v, want ErrInvalidArgument", err)
	}
	if got := q.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestCancelRejectsSettledTask(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	mustSchedule(t, q, "cancelled", 1)
	if _, err := q.Cancel("cancelled"); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if _, err := q.Cancel("cancelled"); !errors.Is(err, impl.ErrTaskCancelled) {
		t.Fatalf("second cancel error = %v, want ErrTaskCancelled", err)
	}
	mustSchedule(t, q, "fired", 2)
	if _, err := q.PopDue(5); err != nil {
		t.Fatalf("PopDue failed: %v", err)
	}
	if _, err := q.Cancel("fired"); !errors.Is(err, impl.ErrTaskCancelled) {
		t.Fatalf("cancel fired error = %v, want ErrTaskCancelled", err)
	}
	if state, err := q.StateOf("fired"); err != nil || state != impl.TaskFired {
		t.Fatalf("StateOf(fired) = %q/%v, want fired", state, err)
	}
}

func TestTaskCapEnforced(t *testing.T) {
	cfg := testWheelConfig()
	cfg.MaxTasks = 2
	q := newTestDelayQueue(t, cfg)
	mustSchedule(t, q, "t1", 1)
	mustSchedule(t, q, "t2", 2)
	if _, err := q.Schedule("t3", 3); !errors.Is(err, impl.ErrTaskCap) {
		t.Fatalf("task cap error = %v, want ErrTaskCap", err)
	}
	if got := q.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if _, err := q.PopDue(3); err != nil {
		t.Fatalf("PopDue failed: %v", err)
	}
	mustSchedule(t, q, "t3", 4)
	if got := q.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want the capacity to be reused", got)
	}
}

func TestSlotCapEnforced(t *testing.T) {
	cfg := testWheelConfig()
	cfg.MaxPerSlot = 1
	q := newTestDelayQueue(t, cfg)
	mustSchedule(t, q, "t1", 1)
	if _, err := q.Schedule("t2", 5); !errors.Is(err, impl.ErrSlotCap) {
		t.Fatalf("slot cap error = %v, want ErrSlotCap", err)
	}
	mustSchedule(t, q, "t2", 2)
	if got := q.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if got := q.ScheduledAt(1); len(got) != 1 || got[0].ID != "t1" {
		t.Fatalf("ScheduledAt(1) = %+v, want only t1", got)
	}
	if got := q.ScheduledAt(5); len(got) != 0 {
		t.Fatalf("ScheduledAt(5) = %+v, want none", got)
	}
}

func TestSnapshotRestoresWheel(t *testing.T) {
	q := newTestDelayQueue(t, testWheelConfig())
	mustSchedule(t, q, "fired", 3)
	mustSchedule(t, q, "pending", 10)
	if _, err := q.PopDue(5); err != nil {
		t.Fatalf("PopDue failed: %v", err)
	}
	mustSchedule(t, q, "cancelled", 6)
	if _, err := q.Cancel("cancelled"); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDelayQueue(testWheelConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if state, err := restored.StateOf("fired"); err != nil || state != impl.TaskFired {
		t.Fatalf("StateOf(fired) = %q/%v, want fired", state, err)
	}
	if state, err := restored.StateOf("pending"); err != nil || state != impl.TaskPending {
		t.Fatalf("StateOf(pending) = %q/%v, want pending", state, err)
	}
	if state, err := restored.StateOf("cancelled"); err != nil || state != impl.TaskCancelled {
		t.Fatalf("StateOf(cancelled) = %q/%v, want cancelled", state, err)
	}
	if got := restored.GenerationOf("fired"); got != 2 {
		t.Fatalf("GenerationOf(fired) = %d, want 2", got)
	}
	if due, ok := restored.NextDue(); !ok || due != 10 {
		t.Fatalf("NextDue() = %d/%v, want 10", due, ok)
	}
	if got := restored.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := restored.DueCount(); got != 1 {
		t.Fatalf("DueCount() = %d, want 1", got)
	}
	if got := restored.Usage(); got != 3 {
		t.Fatalf("Usage() = %d, want 3", got)
	}
	if got := restored.Stats().Fired; got != 1 {
		t.Fatalf("Stats().Fired = %d, want 1", got)
	}
	order := restored.Order()
	if len(order) != 3 || order[0] != "fired" || order[1] != "pending" || order[2] != "cancelled" {
		t.Fatalf("Order() = %v, want scheduling order", order)
	}
}

func TestConcurrentScheduleDifferentTasks(t *testing.T) {
	cfg := impl.WheelConfig{Slots: 16, TickMillis: 10, MaxTasks: 16, MaxPerSlot: 8}
	q := newTestDelayQueue(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = q.Schedule(fmt.Sprintf("con-%02d", i), int64(i+1))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Schedule %d failed: %v", i, err)
		}
	}
	if got := q.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	if got := q.PendingCount(); got != workers {
		t.Fatalf("PendingCount() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := q.TaskOf(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("task %d missing after concurrent scheduling", i)
		}
	}
}
