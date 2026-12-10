package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-dag-readiness-gate"
)

func testGateConfig() impl.GateConfig {
	return impl.GateConfig{
		MaxTasks:     8,
		MaxEdges:     12,
		MaxPending:   4,
		ExpireBudget: 4,
	}
}

func newGate(t *testing.T, cfg impl.GateConfig) *impl.DagReadinessGate {
	t.Helper()
	gate := impl.NewDagReadinessGate(cfg)
	if gate == nil {
		t.Fatal("NewDagReadinessGate returned nil")
	}
	return gate
}

func mustAddTask(t *testing.T, gate *impl.DagReadinessGate, taskID string) impl.TaskInfo {
	t.Helper()
	info, err := gate.AddTask(taskID)
	if err != nil {
		t.Fatalf("AddTask(%s): %v", taskID, err)
	}
	return info
}

func mustAddEdge(t *testing.T, gate *impl.DagReadinessGate, from, to string) impl.EdgeInfo {
	t.Helper()
	edge, err := gate.AddEdge(from, to)
	if err != nil {
		t.Fatalf("AddEdge(%s, %s): %v", from, to, err)
	}
	return edge
}

func mustComplete(t *testing.T, gate *impl.DagReadinessGate, taskID string) impl.CompleteReceipt {
	t.Helper()
	receipt, err := gate.Complete(taskID)
	if err != nil {
		t.Fatalf("Complete(%s): %v", taskID, err)
	}
	return receipt
}

func mustBeginComplete(t *testing.T, gate *impl.DagReadinessGate, taskID string) impl.CompletionToken {
	t.Helper()
	token, err := gate.BeginComplete(taskID)
	if err != nil {
		t.Fatalf("BeginComplete(%s): %v", taskID, err)
	}
	return token
}

func TestNewGateStartsEmpty(t *testing.T) {
	cfg := testGateConfig()
	gate := newGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.TaskCount(); got != 0 {
		t.Fatalf("TaskCount() = %d, want 0", got)
	}
	if got := gate.EdgeCount(); got != 0 {
		t.Fatalf("EdgeCount() = %d, want 0", got)
	}
	if got := gate.CompletedCount(); got != 0 {
		t.Fatalf("CompletedCount() = %d, want 0", got)
	}
	if got := gate.ReadyCount(); got != 0 {
		t.Fatalf("ReadyCount() = %d, want 0", got)
	}
	if got := gate.WaitingCount(); got != 0 {
		t.Fatalf("WaitingCount() = %d, want 0", got)
	}
	if got := gate.PendingCompletions(); got != 0 {
		t.Fatalf("PendingCompletions() = %d, want 0", got)
	}
	if _, ok := gate.Task("t1"); ok {
		t.Fatal("Task reported a task that was never added")
	}
	if _, ok := gate.Edge("t1", "t2"); ok {
		t.Fatal("Edge reported an edge that was never added")
	}
	if got := gate.Deps("t1"); len(got) != 0 {
		t.Fatalf("Deps(t1) = %+v, want none", got)
	}
	if got := gate.Dependents("t1"); len(got) != 0 {
		t.Fatalf("Dependents(t1) = %+v, want none", got)
	}
	if got := gate.ReadySet(); len(got) != 0 {
		t.Fatalf("ReadySet() = %+v, want none", got)
	}
	if got := gate.Tasks(); len(got) != 0 {
		t.Fatalf("Tasks() = %+v, want none", got)
	}
	if got := gate.Edges(); len(got) != 0 {
		t.Fatalf("Edges() = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Tasks != 0 || stats.Edges != 0 || stats.Completed != 0 || stats.Prepared != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	audit := gate.Audit()
	if !audit.Consistent || audit.Tasks != 0 || audit.Edges != 0 || audit.Ready != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty gate", audit)
	}
	first := mustAddTask(t, gate, "t1")
	if first.TaskID != "t1" || first.State != impl.TaskReady || first.BlockedBy != 0 || first.Deps != 0 || first.Epoch != 1 {
		t.Fatalf("AddTask(t1) = %+v, want a ready task at epoch 1", first)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the first task", got)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testGateConfig()
	gate := newGate(t, cfg)
	mustAddTask(t, gate, "t1")
	mustAddTask(t, gate, "t2")
	mustAddEdge(t, gate, "t1", "t2")
	wider := cfg
	wider.MaxTasks = 16
	wider.MaxEdges = 24
	wider.ExpireBudget = 8
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after three changes and one configuration", got)
	}
	if got := gate.TaskCount(); got != 2 {
		t.Fatalf("TaskCount() = %d, want the two existing tasks", got)
	}
	if got := gate.EdgeCount(); got != 1 {
		t.Fatalf("EdgeCount() = %d, want the existing edge", got)
	}
	stored, ok := gate.Task("t2")
	if !ok || stored.State != impl.TaskWaiting || stored.BlockedBy != 1 {
		t.Fatalf("Task(t2) = %+v/%v, want a waiting task blocked by t1", stored, ok)
	}
	if got := gate.ReadySet(); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("ReadySet() = %+v, want t1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testGateConfig()
	gate := newGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.GateConfig
	}{
		{"zero tasks", impl.GateConfig{MaxTasks: 0, MaxEdges: 2, MaxPending: 2, ExpireBudget: 2}},
		{"negative edges", impl.GateConfig{MaxTasks: 2, MaxEdges: -1, MaxPending: 2, ExpireBudget: 2}},
		{"zero pending", impl.GateConfig{MaxTasks: 2, MaxEdges: 2, MaxPending: 0, ExpireBudget: 2}},
		{"negative expiry budget", impl.GateConfig{MaxTasks: 2, MaxEdges: 2, MaxPending: 2, ExpireBudget: -2}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	mustAddTask(t, gate, "t1")
	mustAddTask(t, gate, "t2")
	mustAddEdge(t, gate, "t1", "t2")
	mustAddTask(t, gate, "t3")
	mustAddEdge(t, gate, "t2", "t3")
	belowTasks := cfg
	belowTasks.MaxTasks = 1
	if err := gate.Configure(belowTasks); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the task population = %v, want ErrInvalidArgument", err)
	}
	belowEdges := cfg
	belowEdges.MaxEdges = 1
	if err := gate.Configure(belowEdges); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the edge population = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Generation(); got != 6 {
		t.Fatalf("Generation() after rejected configurations = %d, want 6", got)
	}
	tight := cfg
	tight.MaxPending = 2
	tight.ExpireBudget = 1
	if err := gate.Configure(tight); err != nil {
		t.Fatalf("Configure with smaller budgets: %v", err)
	}
	if got := gate.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := gate.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after one accepted configuration", got)
	}
}

func TestAddTasksAndEdgesBuildGraph(t *testing.T) {
	gate := newGate(t, testGateConfig())
	for _, taskID := range []string{"t1", "t2", "t3", "t4"} {
		mustAddTask(t, gate, taskID)
	}
	if stored, ok := gate.Task("t4"); !ok || stored.State != impl.TaskReady || stored.BlockedBy != 0 {
		t.Fatalf("Task(t4) = %+v/%v, want a ready task", stored, ok)
	}
	first := mustAddEdge(t, gate, "t1", "t4")
	if first.From != "t1" || first.To != "t4" {
		t.Fatalf("AddEdge = %+v, want t1 to t4", first)
	}
	stored, ok := gate.Task("t4")
	if !ok || stored.State != impl.TaskWaiting || stored.BlockedBy != 1 || stored.Deps != 1 {
		t.Fatalf("Task(t4) after the first edge = %+v/%v, want one blocking dependency", stored, ok)
	}
	if got := gate.Deps("t4"); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("Deps(t4) = %+v, want t1", got)
	}
	if got := gate.Dependents("t1"); len(got) != 1 || got[0] != "t4" {
		t.Fatalf("Dependents(t1) = %+v, want t4", got)
	}
	mustAddEdge(t, gate, "t3", "t4")
	stored, ok = gate.Task("t4")
	if !ok || stored.BlockedBy != 2 {
		t.Fatalf("Task(t4) after both edges = %+v/%v, want two blocking dependencies", stored, ok)
	}
	if got := gate.Deps("t4"); len(got) != 2 || got[0] != "t1" || got[1] != "t3" {
		t.Fatalf("Deps(t4) = %+v, want t1 and t3 in ascending order", got)
	}
	mustAddTask(t, gate, "t5")
	if got := gate.ReadySet(); len(got) != 4 || got[0] != "t1" || got[1] != "t2" || got[2] != "t3" || got[3] != "t5" {
		t.Fatalf("ReadySet() = %+v, want t1, t2, t3 and t5", got)
	}
	if got := gate.Edges(); len(got) != 2 || got[0].From != "t1" || got[0].To != "t4" || got[1].From != "t3" || got[1].To != "t4" {
		t.Fatalf("Edges() = %+v, want the two sorted edges", got)
	}
	audit := gate.Audit()
	if !audit.Consistent || audit.Tasks != 5 || audit.Edges != 2 || audit.Ready != 4 || audit.Waiting != 1 || audit.Completed != 0 {
		t.Fatalf("Audit() = %+v, want four ready tasks and one waiting task", audit)
	}
	stats := gate.Stats()
	if stats.Tasks != 5 || stats.Edges != 2 || stats.Ready != 4 || stats.Waiting != 1 || stats.Completed != 0 || stats.Revision != 7 || stats.Generation != 8 {
		t.Fatalf("Stats() = %+v, want seven changes at generation 8", stats)
	}
}

func TestCompleteAdvancesDependents(t *testing.T) {
	gate := newGate(t, testGateConfig())
	for _, taskID := range []string{"t1", "t2", "t3", "t4", "t5"} {
		mustAddTask(t, gate, taskID)
	}
	mustAddEdge(t, gate, "t1", "t4")
	mustAddEdge(t, gate, "t3", "t4")
	first := mustComplete(t, gate, "t1")
	if first.TaskID != "t1" || first.CompletionSeq != 1 || first.Revision != 8 || first.Generation != 8 {
		t.Fatalf("Complete(t1) = %+v, want the first completion at generation 8", first)
	}
	stored, ok := gate.Task("t4")
	if !ok || stored.State != impl.TaskWaiting || stored.BlockedBy != 1 {
		t.Fatalf("Task(t4) after t1 = %+v/%v, want one blocking dependency", stored, ok)
	}
	second := mustComplete(t, gate, "t3")
	if second.CompletionSeq != 2 || second.Revision != 9 || second.Generation != 8 {
		t.Fatalf("Complete(t3) = %+v, want the second completion at revision 9", second)
	}
	stored, ok = gate.Task("t4")
	if !ok || stored.State != impl.TaskReady || stored.BlockedBy != 0 {
		t.Fatalf("Task(t4) after t3 = %+v/%v, want a ready task", stored, ok)
	}
	third := mustComplete(t, gate, "t5")
	if third.CompletionSeq != 3 {
		t.Fatalf("Complete(t5) = %+v, want completion order 3", third)
	}
	if got := gate.ReadySet(); len(got) != 2 || got[0] != "t2" || got[1] != "t4" {
		t.Fatalf("ReadySet() = %+v, want t2 and t4", got)
	}
	fourth := mustComplete(t, gate, "t4")
	if fourth.CompletionSeq != 4 || fourth.Revision != 11 {
		t.Fatalf("Complete(t4) = %+v, want completion order 4 at revision 11", fourth)
	}
	stats := gate.Stats()
	if stats.Completed != 4 || stats.Ready != 1 || stats.Waiting != 0 || stats.Completions != 4 {
		t.Fatalf("Stats() = %+v, want four completed tasks and t2 ready", stats)
	}
	if _, err := gate.Complete("t4"); !errors.Is(err, impl.ErrAlreadyCompleted) {
		t.Fatalf("repeated Complete(t4) = %v, want ErrAlreadyCompleted", err)
	}
	if _, err := gate.Complete("tx"); !errors.Is(err, impl.ErrTaskMissing) {
		t.Fatalf("Complete(tx) = %v, want ErrTaskMissing", err)
	}
	mustAddTask(t, gate, "t6")
	mustAddEdge(t, gate, "t2", "t6")
	if _, err := gate.Complete("t6"); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("Complete(t6) with an open dependency = %v, want ErrNotReady", err)
	}
}

func TestTwoPhaseCompleteCommitsOnce(t *testing.T) {
	gate := newGate(t, testGateConfig())
	for _, taskID := range []string{"t1", "t3", "t4"} {
		mustAddTask(t, gate, taskID)
	}
	mustAddEdge(t, gate, "t1", "t4")
	mustAddEdge(t, gate, "t3", "t4")
	mustComplete(t, gate, "t1")
	mustComplete(t, gate, "t3")
	stored, ok := gate.Task("t4")
	if !ok || stored.State != impl.TaskReady {
		t.Fatalf("Task(t4) = %+v/%v, want a ready task", stored, ok)
	}
	token := mustBeginComplete(t, gate, "t4")
	if token.TaskID != "t4" || token.Epoch != stored.Epoch || token.Generation != 6 {
		t.Fatalf("BeginComplete(t4) = %+v, want epoch %d at generation 6", token, stored.Epoch)
	}
	if got := gate.PendingCompletions(); got != 1 {
		t.Fatalf("PendingCompletions() = %d, want 1", got)
	}
	if _, err := gate.BeginComplete("t4"); !errors.Is(err, impl.ErrCompletionOpen) {
		t.Fatalf("duplicate BeginComplete(t4) = %v, want ErrCompletionOpen", err)
	}
	receipt, err := gate.CommitComplete(token)
	if err != nil {
		t.Fatalf("CommitComplete: %v", err)
	}
	if receipt.TaskID != "t4" || receipt.CompletionSeq != 3 || receipt.Revision != 8 || receipt.Generation != 6 {
		t.Fatalf("CommitComplete = %+v, want completion 3 at revision 8 and generation 6", receipt)
	}
	if got := gate.PendingCompletions(); got != 0 {
		t.Fatalf("PendingCompletions() after the commit = %d, want 0", got)
	}
	if _, err := gate.CommitComplete(token); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("repeated CommitComplete = %v, want ErrTokenMissing", err)
	}
	if _, err := gate.BeginComplete("t4"); !errors.Is(err, impl.ErrAlreadyCompleted) {
		t.Fatalf("BeginComplete on a completed task = %v, want ErrAlreadyCompleted", err)
	}
	mustAddTask(t, gate, "t5")
	second := mustBeginComplete(t, gate, "t5")
	if err := gate.AbortComplete(second); err != nil {
		t.Fatalf("AbortComplete: %v", err)
	}
	if got := gate.PendingCompletions(); got != 0 {
		t.Fatalf("PendingCompletions() after the abort = %d, want 0", got)
	}
	if _, err := gate.CommitComplete(second); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("CommitComplete after the abort = %v, want ErrTokenMissing", err)
	}
	if err := gate.AbortComplete(second); !errors.Is(err, impl.ErrTokenMissing) {
		t.Fatalf("repeated AbortComplete = %v, want ErrTokenMissing", err)
	}
	stats := gate.Stats()
	if stats.Prepared != 2 || stats.Completions != 3 {
		t.Fatalf("Stats() = %+v, want two preparations and three completions", stats)
	}
}

func TestBeginRejectsNotReadyTask(t *testing.T) {
	gate := newGate(t, testGateConfig())
	mustAddTask(t, gate, "t1")
	mustAddTask(t, gate, "t2")
	mustAddEdge(t, gate, "t1", "t2")
	if _, err := gate.BeginComplete("t2"); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("BeginComplete(t2) with an open dependency = %v, want ErrNotReady", err)
	}
	if _, err := gate.Complete("t2"); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("Complete(t2) with an open dependency = %v, want ErrNotReady", err)
	}
	mustComplete(t, gate, "t1")
	token := mustBeginComplete(t, gate, "t2")
	if token.TaskID != "t2" {
		t.Fatalf("BeginComplete(t2) = %+v, want the prepared task t2", token)
	}
	if _, err := gate.Complete("t1"); !errors.Is(err, impl.ErrAlreadyCompleted) {
		t.Fatalf("repeated Complete(t1) = %v, want ErrAlreadyCompleted", err)
	}
	if _, err := gate.BeginComplete("tx"); !errors.Is(err, impl.ErrTaskMissing) {
		t.Fatalf("BeginComplete(tx) = %v, want ErrTaskMissing", err)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4; rejections and completions must not change it", got)
	}
	if got := gate.PendingCompletions(); got != 1 {
		t.Fatalf("PendingCompletions() = %d, want the one open preparation", got)
	}
}

func TestUnknownAndDuplicateInputsRejected(t *testing.T) {
	gate := newGate(t, testGateConfig())
	if _, err := gate.AddTask(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddTask with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	mustAddTask(t, gate, "t1")
	if _, err := gate.AddTask("t1"); !errors.Is(err, impl.ErrTaskExists) {
		t.Fatalf("duplicate AddTask = %v, want ErrTaskExists", err)
	}
	if _, err := gate.AddEdge("t1", "t2"); !errors.Is(err, impl.ErrTaskMissing) {
		t.Fatalf("AddEdge to an unknown task = %v, want ErrTaskMissing", err)
	}
	mustAddTask(t, gate, "t2")
	mustAddEdge(t, gate, "t1", "t2")
	if _, err := gate.AddEdge("t1", "t2"); !errors.Is(err, impl.ErrEdgeExists) {
		t.Fatalf("duplicate AddEdge = %v, want ErrEdgeExists", err)
	}
	if _, err := gate.AddEdge("t2", "t1"); !errors.Is(err, impl.ErrCycle) {
		t.Fatalf("AddEdge closing a cycle = %v, want ErrCycle", err)
	}
	if _, err := gate.AddEdge("t1", "t1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("self edge = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AddEdge("", "t2"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEdge with an empty source = %v, want ErrInvalidArgument", err)
	}
	if err := gate.RemoveEdge("t2", "t1"); !errors.Is(err, impl.ErrEdgeMissing) {
		t.Fatalf("RemoveEdge of a missing edge = %v, want ErrEdgeMissing", err)
	}
	if err := gate.RemoveEdge("", "t2"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RemoveEdge with an empty source = %v, want ErrInvalidArgument", err)
	}
	if got := gate.TaskCount(); got != 2 {
		t.Fatalf("TaskCount() = %d, want 2", got)
	}
	if got := gate.EdgeCount(); got != 1 {
		t.Fatalf("EdgeCount() = %d, want the one accepted edge", got)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want only accepted changes to advance it", got)
	}
	stats := gate.Stats()
	if stats.Rejected != 9 || stats.Tasks != 2 || stats.Edges != 1 {
		t.Fatalf("Stats() = %+v, want nine rejections over two tasks and one edge", stats)
	}
}

func TestRemoveEdgeAndReadySet(t *testing.T) {
	gate := newGate(t, testGateConfig())
	mustAddTask(t, gate, "t1")
	mustAddTask(t, gate, "t2")
	mustAddEdge(t, gate, "t1", "t2")
	stored, ok := gate.Task("t2")
	if !ok || stored.State != impl.TaskWaiting || stored.Epoch != 2 {
		t.Fatalf("Task(t2) = %+v/%v, want a waiting task at epoch 2", stored, ok)
	}
	if err := gate.RemoveEdge("t1", "t2"); err != nil {
		t.Fatalf("RemoveEdge: %v", err)
	}
	stored, ok = gate.Task("t2")
	if !ok || stored.State != impl.TaskReady || stored.Epoch != 3 || stored.BlockedBy != 0 {
		t.Fatalf("Task(t2) after the removal = %+v/%v, want a ready task at epoch 3", stored, ok)
	}
	if got := gate.EdgeCount(); got != 0 {
		t.Fatalf("EdgeCount() = %d, want 0", got)
	}
	if got := gate.ReadySet(); len(got) != 2 || got[0] != "t1" || got[1] != "t2" {
		t.Fatalf("ReadySet() = %+v, want t1 and t2", got)
	}
	if err := gate.RemoveEdge("t1", "t2"); !errors.Is(err, impl.ErrEdgeMissing) {
		t.Fatalf("repeated RemoveEdge = %v, want ErrEdgeMissing", err)
	}
	if got := gate.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after the removal", got)
	}
	mustAddEdge(t, gate, "t1", "t2")
	stored, ok = gate.Task("t2")
	if !ok || stored.State != impl.TaskWaiting || stored.Epoch != 4 {
		t.Fatalf("Task(t2) after re-adding the edge = %+v/%v, want waiting at epoch 4", stored, ok)
	}
	if got := gate.Deps("t2"); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("Deps(t2) = %+v, want t1", got)
	}
}

func TestPendingCompletionBudget(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxPending = 2
	gate := newGate(t, cfg)
	for _, taskID := range []string{"ta", "tb", "tc"} {
		mustAddTask(t, gate, taskID)
	}
	tokenA := mustBeginComplete(t, gate, "ta")
	tokenB := mustBeginComplete(t, gate, "tb")
	if got := gate.PendingCompletions(); got != 2 {
		t.Fatalf("PendingCompletions() = %d, want 2", got)
	}
	if _, err := gate.BeginComplete("tc"); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("BeginComplete beyond the preparation ceiling = %v, want ErrPendingLimit", err)
	}
	if err := gate.AbortComplete(tokenA); err != nil {
		t.Fatalf("AbortComplete: %v", err)
	}
	tokenC := mustBeginComplete(t, gate, "tc")
	if _, err := gate.CommitComplete(tokenB); err != nil {
		t.Fatalf("CommitComplete(tb): %v", err)
	}
	if _, err := gate.CommitComplete(tokenC); err != nil {
		t.Fatalf("CommitComplete(tc): %v", err)
	}
	tokenA = mustBeginComplete(t, gate, "ta")
	if _, err := gate.CommitComplete(tokenA); err != nil {
		t.Fatalf("CommitComplete(ta): %v", err)
	}
	if got := gate.PendingCompletions(); got != 0 {
		t.Fatalf("PendingCompletions() = %d, want 0", got)
	}
	if got := gate.CompletedCount(); got != 3 {
		t.Fatalf("CompletedCount() = %d, want 3", got)
	}
	stats := gate.Stats()
	if stats.Prepared != 4 || stats.Completions != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want four preparations, three completions and one rejection", stats)
	}
}

func TestExpireStaysWithinBudget(t *testing.T) {
	cfg := testGateConfig()
	cfg.ExpireBudget = 2
	gate := newGate(t, cfg)
	for _, taskID := range []string{"t1", "t2", "t3", "t4", "t5", "t6"} {
		mustAddTask(t, gate, taskID)
	}
	mustAddEdge(t, gate, "t1", "t2")
	mustAddEdge(t, gate, "t2", "t3")
	mustComplete(t, gate, "t1")
	mustComplete(t, gate, "t2")
	mustComplete(t, gate, "t3")
	first, err := gate.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if first.Examined != 2 || first.Expired != 2 || first.Retained != 0 || first.EdgesDropped != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first Expire = %+v, want two expired tasks with two edges dropped", first)
	}
	if first.Generation != 10 {
		t.Fatalf("first Expire generation = %d, want 10", first.Generation)
	}
	if got := gate.TaskCount(); got != 4 {
		t.Fatalf("TaskCount() = %d, want 4 after the first pass", got)
	}
	second, err := gate.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if second.Examined != 1 || second.Expired != 1 || second.Retained != 0 || second.EdgesDropped != 0 || second.BudgetLeft != 1 {
		t.Fatalf("second Expire = %+v, want the last completed task removed", second)
	}
	third, err := gate.Expire()
	if err != nil {
		t.Fatalf("third Expire: %v", err)
	}
	if third.Examined != 0 || third.Expired != 0 || third.BudgetLeft != 2 || third.Generation != 11 {
		t.Fatalf("third Expire = %+v, want an empty pass at generation 11", third)
	}
	if _, ok := gate.Task("t1"); ok {
		t.Fatal("Task(t1) still exists after it expired")
	}
	if got := gate.CompletedCount(); got != 0 {
		t.Fatalf("CompletedCount() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Expirations != 3 || stats.ExpiredEdges != 2 || stats.Generation != 11 {
		t.Fatalf("Stats() = %+v, want three expirations and two dropped edges", stats)
	}
}

func TestTaskAndEdgeCapacity(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxTasks = 6
	cfg.MaxEdges = 1
	gate := newGate(t, cfg)
	mustAddTask(t, gate, "ta")
	mustAddTask(t, gate, "tb")
	mustAddTask(t, gate, "tc")
	mustAddEdge(t, gate, "ta", "tb")
	if _, err := gate.AddEdge("tb", "tc"); !errors.Is(err, impl.ErrEdgeLimit) {
		t.Fatalf("AddEdge beyond the edge ceiling = %v, want ErrEdgeLimit", err)
	}
	if err := gate.RemoveEdge("ta", "tb"); err != nil {
		t.Fatalf("RemoveEdge: %v", err)
	}
	if _, err := gate.AddEdge("tb", "tc"); err != nil {
		t.Fatalf("AddEdge after freeing a slot: %v", err)
	}
	mustAddTask(t, gate, "td")
	mustAddTask(t, gate, "te")
	mustAddTask(t, gate, "tf")
	if _, err := gate.AddTask("tg"); !errors.Is(err, impl.ErrTaskLimit) {
		t.Fatalf("AddTask beyond the task ceiling = %v, want ErrTaskLimit", err)
	}
	if got := gate.TaskCount(); got != 6 {
		t.Fatalf("TaskCount() = %d, want 6", got)
	}
	if got := gate.EdgeCount(); got != 1 {
		t.Fatalf("EdgeCount() = %d, want 1", got)
	}
	if got := gate.Generation(); got != 10 {
		t.Fatalf("Generation() = %d, want 10 after six tasks and two accepted edge changes", got)
	}
	stats := gate.Stats()
	if stats.Rejected != 2 || stats.Tasks != 6 || stats.Edges != 1 {
		t.Fatalf("Stats() = %+v, want two rejections", stats)
	}
}

func TestSnapshotRoundTripKeepsGraph(t *testing.T) {
	cfg := testGateConfig()
	gate := newGate(t, cfg)
	for _, taskID := range []string{"t1", "t2", "t3", "t4"} {
		mustAddTask(t, gate, taskID)
	}
	mustAddEdge(t, gate, "t1", "t4")
	mustAddEdge(t, gate, "t3", "t4")
	mustComplete(t, gate, "t1")
	mustComplete(t, gate, "t3")
	token := mustBeginComplete(t, gate, "t4")
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDagReadinessGate(impl.GateConfig{
		MaxTasks:     2,
		MaxEdges:     1,
		MaxPending:   1,
		ExpireBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 7 {
		t.Fatalf("Generation() after restore = %d, want 7", got)
	}
	if got := fresh.TaskCount(); got != 4 {
		t.Fatalf("TaskCount() after restore = %d, want 4", got)
	}
	if got := fresh.EdgeCount(); got != 2 {
		t.Fatalf("EdgeCount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Task("t4")
	if !ok || stored.State != impl.TaskReady || stored.BlockedBy != 0 {
		t.Fatalf("Task(t4) after restore = %+v/%v, want a ready task", stored, ok)
	}
	if got := fresh.ReadySet(); len(got) != 2 || got[0] != "t2" || got[1] != "t4" {
		t.Fatalf("ReadySet() after restore = %+v, want t2 and t4", got)
	}
	if got := fresh.CompletedCount(); got != 2 {
		t.Fatalf("CompletedCount() after restore = %d, want 2", got)
	}
	if got := fresh.PendingCompletions(); got != 1 {
		t.Fatalf("PendingCompletions() after restore = %d, want the open preparation", got)
	}
	receipt, err := fresh.CommitComplete(token)
	if err != nil {
		t.Fatalf("CommitComplete after restore: %v", err)
	}
	if receipt.CompletionSeq != 3 || receipt.Generation != 7 {
		t.Fatalf("CommitComplete after restore = %+v, want completion 3 at generation 7", receipt)
	}
	mustAddTask(t, fresh, "t5")
	mustAddEdge(t, fresh, "t5", "t2")
	if stored, ok := fresh.Task("t2"); !ok || stored.State != impl.TaskWaiting {
		t.Fatalf("Task(t2) after the new edge = %+v/%v, want a waiting task", stored, ok)
	}
	if _, err := fresh.Complete("t2"); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("Complete(t2) with the new dependency = %v, want ErrNotReady", err)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	gate := newGate(t, testGateConfig())
	mustAddTask(t, gate, "t1")
	mustAddTask(t, gate, "t2")
	mustAddEdge(t, gate, "t1", "t2")
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-gate-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := gate.Task("t2")
		if !ok || stored.State != impl.TaskWaiting || stored.BlockedBy != 1 {
			t.Fatalf("Task(t2) after rejected payload %d = %+v/%v, want the live task", i, stored, ok)
		}
		if got := gate.Generation(); got != 4 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 4", i, got)
		}
	}
	mustAddTask(t, gate, "t3")
	if got := gate.TaskCount(); got != 3 {
		t.Fatalf("TaskCount() = %d, want the live tasks plus t3", got)
	}
	stats := gate.Stats()
	if stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want no rejections counted by the gate", stats)
	}
}

func TestParallelIndependentTasksComplete(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxTasks = 16
	gate := newGate(t, cfg)
	const workers = 6
	for i := 0; i < workers; i++ {
		mustAddTask(t, gate, fmt.Sprintf("task-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			taskID := fmt.Sprintf("task-%d", index)
			if _, err := gate.Complete(taskID); err != nil {
				failures <- fmt.Errorf("Complete(%s): %w", taskID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel completion: %v", err)
	}
	if got := gate.CompletedCount(); got != workers {
		t.Fatalf("CompletedCount() = %d, want %d", got, workers)
	}
	if got := gate.ReadyCount(); got != 0 {
		t.Fatalf("ReadyCount() = %d, want 0", got)
	}
	if got := gate.ReadySet(); len(got) != 0 {
		t.Fatalf("ReadySet() = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Tasks != workers || stats.Completed != workers || stats.Completions != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d independent completions", stats, workers)
	}
	if got := gate.Generation(); got != workers+1 {
		t.Fatalf("Generation() = %d, want %d after the task registrations", got, workers+1)
	}
}
