package task

import (
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the dependency readiness gate.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrTaskExists       = errors.New("task already exists")
	ErrTaskMissing      = errors.New("task is not known")
	ErrTaskLimit        = errors.New("task capacity reached")
	ErrEdgeExists       = errors.New("dependency edge already exists")
	ErrEdgeMissing      = errors.New("dependency edge is not known")
	ErrEdgeLimit        = errors.New("dependency edge capacity reached")
	ErrCycle            = errors.New("dependency edge would form a cycle")
	ErrNotReady         = errors.New("task dependencies are not satisfied")
	ErrAlreadyCompleted = errors.New("task is already completed")
	ErrCompletionOpen   = errors.New("task already has a prepared completion")
	ErrPendingLimit     = errors.New("prepared completion ceiling reached")
	ErrTokenMissing     = errors.New("completion token is not known")
	ErrCompleteStale    = errors.New("completion was prepared against an older graph")
	ErrSnapshotStale    = errors.New("snapshot predates a graph change")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Task states kept by the readiness gate.
const (
	TaskWaiting   = "waiting"
	TaskReady     = "ready"
	TaskCompleted = "completed"
)

// GateConfig bounds one readiness gate.
type GateConfig struct {
	MaxTasks     int // tasks the gate may hold
	MaxEdges     int // dependency edges the gate may hold
	MaxPending   int // prepared completions that may be open at once
	ExpireBudget int // completed tasks one expiry pass may inspect
}

// TaskInfo is the visible state of one task.
type TaskInfo struct {
	TaskID       string
	State        string
	BlockedBy    int // direct dependencies that are not completed
	Deps         int // direct dependencies
	Dependents   int // tasks that directly depend on this one
	Epoch        uint64
	CompletedSeq uint64 // completion order, zero until the task is completed
}

// EdgeInfo is one dependency edge.
type EdgeInfo struct {
	From       string
	To         string
	Generation uint64
}

// CompletionToken identifies one prepared completion.
type CompletionToken struct {
	ID         string
	TaskID     string
	Epoch      uint64
	Generation uint64
}

// CompleteReceipt is the outcome of one accepted completion.
type CompleteReceipt struct {
	TaskID        string
	CompletionSeq uint64
	Revision      uint64
	Generation    uint64
}

// ExpireReport is the outcome of one bounded expiry pass.
type ExpireReport struct {
	Examined     int // completed tasks inspected
	Expired      int // completed tasks removed
	Retained     int // completed tasks kept because a live task still needs them
	EdgesDropped int
	BudgetLeft   int
	Generation   uint64
}

// GateStats counts the activity of one readiness gate.
type GateStats struct {
	Tasks        int
	Edges        int
	Waiting      int
	Ready        int
	Completed    int
	Prepared     int64
	Completions  int64
	Expirations  int64
	Rejected     int64
	Revision     uint64
	Generation   uint64
	ExpiredEdges int64
}

// GateAudit reconciles the task table, the edge table and the ready set.
type GateAudit struct {
	Tasks      int
	Edges      int
	Waiting    int
	Ready      int
	Completed  int
	Consistent bool
	Generation uint64
}

// taskNode is one task plus the epoch used by prepared completions.
type taskNode struct {
	state        string
	epoch        uint64
	completedSeq uint64
}

// completionPrep is one prepared completion.
type completionPrep struct {
	id         string
	taskID     string
	epoch      uint64
	generation uint64
}

// DagReadinessGate arbitrates the task table, the dependency edge table, the
// completion order and the prepared completions. Readiness, completion and
// expiry all share one structural generation and one revision.
type DagReadinessGate struct {
	cfg GateConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	tasks      map[string]*taskNode
	deps       map[string]map[string]struct{} // task -> tasks it waits for
	dependents map[string]map[string]struct{} // task -> tasks that wait for it
	pending    map[string]*completionPrep
	order      []string
	stats      GateStats
}

// NewDagReadinessGate builds an empty gate with the given bounds. The gate
// starts at generation 1 and revision 0 with no tasks, edges or preparations.
func NewDagReadinessGate(cfg GateConfig) *DagReadinessGate {
	return &DagReadinessGate{
		cfg:        cfg,
		generation: 1,
		tasks:      make(map[string]*taskNode),
		deps:       make(map[string]map[string]struct{}),
		dependents: make(map[string]map[string]struct{}),
		pending:    make(map[string]*completionPrep),
		stats:      GateStats{Generation: 1},
	}
}

// Config returns the bounds the gate was built with.
func (g *DagReadinessGate) Config() GateConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generation reports the current structural generation. It advances whenever
// the task table or the dependency edge table changes.
func (g *DagReadinessGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Revision reports the change counter of the gate.
func (g *DagReadinessGate) Revision() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.revision
}

// TaskCount reports how many tasks the gate holds.
func (g *DagReadinessGate) TaskCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.tasks)
}

// EdgeCount reports how many dependency edges the gate holds.
func (g *DagReadinessGate) EdgeCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.edgeCountLocked()
}

// CompletedCount reports how many tasks are completed.
func (g *DagReadinessGate) CompletedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.countStateLocked(TaskCompleted)
}

// ReadyCount reports how many tasks are ready to complete.
func (g *DagReadinessGate) ReadyCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.countStateLocked(TaskReady)
}

// WaitingCount reports how many tasks still wait for a dependency.
func (g *DagReadinessGate) WaitingCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.countStateLocked(TaskWaiting)
}

// PendingCompletions reports how many completions are prepared but not committed.
func (g *DagReadinessGate) PendingCompletions() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pending)
}

// Task reports one task.
func (g *DagReadinessGate) Task(taskID string) (TaskInfo, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	node, ok := g.tasks[taskID]
	if !ok {
		return TaskInfo{}, false
	}
	return g.taskInfoLocked(taskID, node), true
}

// Tasks reports every task in ascending identifier order.
func (g *DagReadinessGate) Tasks() []TaskInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := make([]string, 0, len(g.tasks))
	for taskID := range g.tasks {
		ids = append(ids, taskID)
	}
	sort.Strings(ids)
	infos := make([]TaskInfo, 0, len(ids))
	for _, taskID := range ids {
		infos = append(infos, g.taskInfoLocked(taskID, g.tasks[taskID]))
	}
	return infos
}

// Edge reports one dependency edge.
func (g *DagReadinessGate) Edge(from, to string) (EdgeInfo, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	deps, ok := g.deps[to]
	if !ok {
		return EdgeInfo{}, false
	}
	if _, ok := deps[from]; !ok {
		return EdgeInfo{}, false
	}
	return EdgeInfo{From: from, To: to, Generation: g.generation}, true
}

// Edges reports every dependency edge in ascending source then target order.
func (g *DagReadinessGate) Edges() []EdgeInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	edges := make([]EdgeInfo, 0, g.edgeCountLocked())
	for to, sources := range g.deps {
		for from := range sources {
			edges = append(edges, EdgeInfo{From: from, To: to, Generation: g.generation})
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	return edges
}

// Deps reports, in ascending order, the direct dependencies of one task.
func (g *DagReadinessGate) Deps(taskID string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	sources, ok := g.deps[taskID]
	if !ok {
		return nil
	}
	deps := make([]string, 0, len(sources))
	for from := range sources {
		deps = append(deps, from)
	}
	sort.Strings(deps)
	return deps
}

// Dependents reports, in ascending order, the tasks that directly depend on
// one task.
func (g *DagReadinessGate) Dependents(taskID string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	targets, ok := g.dependents[taskID]
	if !ok {
		return nil
	}
	dependents := make([]string, 0, len(targets))
	for to := range targets {
		dependents = append(dependents, to)
	}
	sort.Strings(dependents)
	return dependents
}

// ReadySet reports, in ascending order, every task whose direct dependencies
// are all completed and that is not completed itself.
func (g *DagReadinessGate) ReadySet() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	ready := make([]string, 0, len(g.tasks))
	for taskID, node := range g.tasks {
		if g.stateLocked(taskID, node) == TaskReady {
			ready = append(ready, taskID)
		}
	}
	sort.Strings(ready)
	return ready
}

// Stats returns the counters of the gate.
func (g *DagReadinessGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Audit compares the task table, the edge table and the ready set, and reports
// whether they agree.
func (g *DagReadinessGate) Audit() GateAudit {
	g.mu.Lock()
	defer g.mu.Unlock()
	audit := GateAudit{
		Tasks:      len(g.tasks),
		Edges:      g.edgeCountLocked(),
		Waiting:    g.countStateLocked(TaskWaiting),
		Ready:      g.countStateLocked(TaskReady),
		Completed:  g.countStateLocked(TaskCompleted),
		Consistent: true,
		Generation: g.generation,
	}
	for to, sources := range g.deps {
		if _, ok := g.tasks[to]; !ok {
			audit.Consistent = false
		}
		for from := range sources {
			if _, ok := g.tasks[from]; !ok {
				audit.Consistent = false
			}
			if _, ok := g.dependents[from][to]; !ok {
				audit.Consistent = false
			}
		}
	}
	for from, targets := range g.dependents {
		if _, ok := g.tasks[from]; !ok {
			audit.Consistent = false
		}
		for to := range targets {
			if _, ok := g.deps[to][from]; !ok {
				audit.Consistent = false
			}
		}
	}
	return audit
}

// Configure replaces the bounds without touching tasks, edges, completions or
// the revision. Every bound must be positive, MaxTasks must not fall below the
// number of tasks the gate holds and MaxEdges must not fall below the number of
// edges it holds. Shrinking MaxPending or ExpireBudget is accepted. A successful
// configuration advances the generation.
func (g *DagReadinessGate) Configure(cfg GateConfig) error {
	return errNotImplemented
}

// AddTask registers one task. The identifier must not be empty, must not be
// known already and the task capacity must not be reached. A task without
// dependencies starts ready in the waiting/ready/completed state machine and
// every task starts at epoch 1. An accepted task advances the revision and the
// structural generation.
func (g *DagReadinessGate) AddTask(taskID string) (TaskInfo, error) {
	return TaskInfo{}, errNotImplemented
}

// AddEdge adds one dependency edge from a completed-or-pending task to another
// task. Both identifiers must be known, must differ, the edge must not exist
// already, the edge capacity must not be reached and the edge must not close a
// cycle. An accepted edge advances the revision, the structural generation and
// the epoch of the target task.
func (g *DagReadinessGate) AddEdge(from, to string) (EdgeInfo, error) {
	return EdgeInfo{}, errNotImplemented
}

// RemoveEdge removes one dependency edge. A missing edge reports ErrEdgeMissing.
// An accepted removal advances the revision, the structural generation and the
// epoch of the target task.
func (g *DagReadinessGate) RemoveEdge(from, to string) error {
	return errNotImplemented
}

// Complete marks one ready task completed in one step. The task must exist, must
// not be completed already and every direct dependency must be completed. An
// accepted completion advances the revision and records the next completion
// order.
func (g *DagReadinessGate) Complete(taskID string) (CompleteReceipt, error) {
	return CompleteReceipt{}, errNotImplemented
}

// BeginComplete prepares one completion without changing any visible state. It
// records the target task, the task epoch and the structural generation the
// readiness check ran against. A task may have only one preparation open and at
// most MaxPending preparations may be open at once. Preparation advances
// neither the revision nor the generation.
func (g *DagReadinessGate) BeginComplete(taskID string) (CompletionToken, error) {
	return CompletionToken{}, errNotImplemented
}

// CommitComplete applies one prepared completion. The task must still exist,
// must still be completed-able and the recorded epoch must still match. The
// dependencies are re-judged against the current edge table; a dependency that
// was removed or added since the preparation makes the commit stale. An accepted
// commit advances the revision and the completion order.
func (g *DagReadinessGate) CommitComplete(token CompletionToken) (CompleteReceipt, error) {
	return CompleteReceipt{}, errNotImplemented
}

// AbortComplete drops one prepared completion and releases its slot.
func (g *DagReadinessGate) AbortComplete(token CompletionToken) error {
	return errNotImplemented
}

// Expire inspects at most ExpireBudget completed tasks in completion order and
// removes those that no live task still depends on. A completed task that a
// waiting or ready task depends on is retained and counted. Removing a task also
// removes the edges attached to it. A pass that removes anything advances the
// revision, the structural generation and the expiry counter.
func (g *DagReadinessGate) Expire() (ExpireReport, error) {
	return ExpireReport{}, errNotImplemented
}

// Snapshot exports the whole gate as opaque bytes.
func (g *DagReadinessGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A snapshot whose recorded
// structural generation is older than the live generation of a gate that already
// holds tasks or edges is rejected with ErrSnapshotStale. Every rejected restore
// leaves the live gate untouched.
func (g *DagReadinessGate) Restore(data []byte) error {
	return errNotImplemented
}

// stateLocked derives the visible state of one task. The caller holds g.mu.
func (g *DagReadinessGate) stateLocked(taskID string, node *taskNode) string {
	if node.state == TaskCompleted {
		return TaskCompleted
	}
	if g.blockedByLocked(taskID) == 0 {
		return TaskReady
	}
	return TaskWaiting
}

// blockedByLocked counts the direct dependencies of one task that are not
// completed. The caller holds g.mu.
func (g *DagReadinessGate) blockedByLocked(taskID string) int {
	blocked := 0
	for from := range g.deps[taskID] {
		if node, ok := g.tasks[from]; !ok || node.state != TaskCompleted {
			blocked++
		}
	}
	return blocked
}

// taskInfoLocked builds the visible state of one task. The caller holds g.mu.
func (g *DagReadinessGate) taskInfoLocked(taskID string, node *taskNode) TaskInfo {
	return TaskInfo{
		TaskID:       taskID,
		State:        g.stateLocked(taskID, node),
		BlockedBy:    g.blockedByLocked(taskID),
		Deps:         len(g.deps[taskID]),
		Dependents:   len(g.dependents[taskID]),
		Epoch:        node.epoch,
		CompletedSeq: node.completedSeq,
	}
}

// countStateLocked counts tasks in one derived state. The caller holds g.mu.
func (g *DagReadinessGate) countStateLocked(state string) int {
	count := 0
	for taskID, node := range g.tasks {
		if g.stateLocked(taskID, node) == state {
			count++
		}
	}
	return count
}

// edgeCountLocked counts the dependency edges. The caller holds g.mu.
func (g *DagReadinessGate) edgeCountLocked() int {
	edges := 0
	for _, sources := range g.deps {
		edges += len(sources)
	}
	return edges
}
