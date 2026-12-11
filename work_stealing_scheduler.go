package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the work-stealing scheduler.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrQueueNotFound   = errors.New("queue not found")
	ErrQueueExists     = errors.New("queue already exists")
	ErrQueueCap        = errors.New("queue capacity exhausted")
	ErrQueueEmpty      = errors.New("queue has no pending task")
	ErrTaskNotFound    = errors.New("task not found")
	ErrTaskExists      = errors.New("task already submitted")
	ErrTaskCap         = errors.New("task capacity exhausted")
	ErrTaskNotClaimed  = errors.New("task is not claimed")
	ErrInvalidSteal    = errors.New("cannot steal from the same queue")
	ErrSealed          = errors.New("scheduler is sealed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Task states kept by the scheduler.
const (
	TaskPending = "pending"
	TaskClaimed = "claimed"
	TaskDone    = "done"
)

// StealConfig bounds one scheduler.
type StealConfig struct {
	MaxQueues  int
	MaxTasks   int
	StealBatch int
}

// Queue is one local task queue.
type Queue struct {
	ID      string
	Pending int
	Stolen  int
}

// Task is one unit of work in a queue.
type Task struct {
	ID     string
	Queue  string
	State  string
	Worker string
}

// StealStats counts the activity of one scheduler.
type StealStats struct {
	Queues     int
	Tasks      int
	Pending    int
	Claimed    int
	Done       int
	Claims     int
	Steals     int
	Rejections int
}

// StealScheduler lets an idle worker claim from its own queue or steal a
// batch from another queue's tail.
type StealScheduler struct {
	cfg    StealConfig
	mu     sync.Mutex
	seq    uint64
	gen    uint64
	queues map[string]*Queue
	tasks  map[string]*Task
	order  map[string][]string
	stats  StealStats
	sealed bool
}

// NewStealScheduler builds an empty scheduler with the given bounds.
func NewStealScheduler(cfg StealConfig) *StealScheduler {
	return &StealScheduler{
		cfg:    cfg,
		queues: make(map[string]*Queue),
		tasks:  make(map[string]*Task),
		order:  make(map[string][]string),
	}
}

// Configure replaces the bounds of the scheduler.
func (s *StealScheduler) Configure(cfg StealConfig) error {
	return errNotImplemented
}

// Config returns the bounds the scheduler was built with.
func (s *StealScheduler) Config() StealConfig {
	return s.cfg
}

// AddQueue registers one empty work queue.
func (s *StealScheduler) AddQueue(id string) (Queue, error) {
	return Queue{}, errNotImplemented
}

// Submit appends one pending task to a queue.
func (s *StealScheduler) Submit(queueID, taskID string) (Task, error) {
	return Task{}, errNotImplemented
}

// Claim takes the oldest pending task of one queue for a worker.
func (s *StealScheduler) Claim(queueID, workerID string) (Task, error) {
	return Task{}, errNotImplemented
}

// Steal takes up to the steal batch from another queue for a worker.
func (s *StealScheduler) Steal(thiefQueue, victimQueue, workerID string) ([]Task, error) {
	return nil, errNotImplemented
}

// Complete marks one claimed task done.
func (s *StealScheduler) Complete(taskID string) (Task, error) {
	return Task{}, errNotImplemented
}

// Task returns one task.
func (s *StealScheduler) Task(id string) (Task, bool) {
	return Task{}, false
}

// Tasks returns every task ordered by identifier.
func (s *StealScheduler) Tasks() []Task {
	return nil
}

// Queue returns one queue.
func (s *StealScheduler) Queue(id string) (Queue, bool) {
	return Queue{}, false
}

// Queues returns every queue ordered by identifier.
func (s *StealScheduler) Queues() []Queue {
	return nil
}

// Pending reports how many tasks one queue still holds.
func (s *StealScheduler) Pending(queueID string) int {
	return 0
}

// Stolen reports how many tasks one queue lost to stealing.
func (s *StealScheduler) Stolen(queueID string) int {
	return 0
}

// Stats reports the counters of the scheduler.
func (s *StealScheduler) Stats() StealStats {
	return StealStats{}
}

// Snapshot exports the queues, tasks and counters.
func (s *StealScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole scheduler state with a snapshot.
func (s *StealScheduler) Restore(data []byte) error {
	return errNotImplemented
}

// SetStealBatch replaces the maximum tasks taken by one steal.
func (s *StealScheduler) SetStealBatch(n int) error {
	return errNotImplemented
}

// Seal stops the scheduler from accepting new tasks.
func (s *StealScheduler) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the scheduler has been sealed.
func (s *StealScheduler) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (s *StealScheduler) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every task.
func (s *StealScheduler) Audit() []Task {
	return nil
}

// stealSnapshot is the serialized form written by Snapshot.
type stealSnapshot struct {
	Config StealConfig
	Seq    uint64
	Gen    uint64
	Queues []Queue
	Tasks  []Task
	Order  map[string][]string
	Stats  StealStats
	Sealed bool
}

// marshalStealSnapshot encodes a snapshot.
func marshalStealSnapshot(snap stealSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validStealConfig reports whether the bounds are usable.
func validStealConfig(cfg StealConfig) bool {
	return cfg.MaxQueues > 0 && cfg.MaxTasks > 0 && cfg.StealBatch > 0
}
