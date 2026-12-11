package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the delay queue.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTaskNotFound    = errors.New("delayed task not found")
	ErrDuplicateTask   = errors.New("delayed task already scheduled")
	ErrTaskCancelled   = errors.New("delayed task is no longer pending")
	ErrTaskCap         = errors.New("delayed task capacity exhausted")
	ErrSlotCap         = errors.New("time wheel slot capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Delayed task states.
const (
	TaskPending   = "pending"
	TaskFired     = "fired"
	TaskCancelled = "cancelled"
)

// WheelConfig bounds one delay queue.
type WheelConfig struct {
	Slots      int
	TickMillis int64
	MaxTasks   int
	MaxPerSlot int
}

// Task is the externally visible state of one delayed task.
type Task struct {
	ID         string
	DueTick    int64
	State      string
	Generation uint64
}

// WheelStats counts the activity of one delay queue.
type WheelStats struct {
	Tasks       int
	Pending     int
	Fired       int
	Cancelled   int
	Rescheduled int
	Rejected    int
}

// DelayQueue stores tasks on a timing wheel and pops the ones whose due tick
// has passed.
type DelayQueue struct {
	cfg   WheelConfig
	mu    sync.Mutex
	seq   uint64
	tasks map[string]*Task
	order []string
	stats WheelStats
}

// NewDelayQueue builds an empty delay queue with the given bounds.
func NewDelayQueue(cfg WheelConfig) *DelayQueue {
	return &DelayQueue{
		cfg:   cfg,
		tasks: make(map[string]*Task),
	}
}

// Configure replaces the bounds of the queue.
func (q *DelayQueue) Configure(cfg WheelConfig) error {
	return errNotImplemented
}

// Config returns the bounds the queue was built with.
func (q *DelayQueue) Config() WheelConfig {
	return q.cfg
}

// Schedule adds one task due after the given number of ticks.
func (q *DelayQueue) Schedule(id string, delay int64) (Task, error) {
	return Task{}, errNotImplemented
}

// Cancel removes one pending task from the wheel.
func (q *DelayQueue) Cancel(id string) (Task, error) {
	return Task{}, errNotImplemented
}

// PopDue fires every pending task whose due tick is not after now.
func (q *DelayQueue) PopDue(now int64) ([]Task, error) {
	return nil, errNotImplemented
}

// Reschedule moves one pending task to a new due tick.
func (q *DelayQueue) Reschedule(id string, delay int64) (Task, error) {
	return Task{}, errNotImplemented
}

// TaskOf returns one task by identifier.
func (q *DelayQueue) TaskOf(id string) (Task, bool) {
	return Task{}, false
}

// StateOf reports the state of one task.
func (q *DelayQueue) StateOf(id string) (string, error) {
	return "", errNotImplemented
}

// GenerationOf reports the generation of one task.
func (q *DelayQueue) GenerationOf(id string) uint64 {
	return 0
}

// Usage reports how many tasks are retained.
func (q *DelayQueue) Usage() int {
	return 0
}

// PendingCount reports how many tasks are still pending.
func (q *DelayQueue) PendingCount() int {
	return 0
}

// DueCount reports how many fired tasks are retained.
func (q *DelayQueue) DueCount() int {
	return 0
}

// NextDue reports the earliest pending due tick.
func (q *DelayQueue) NextDue() (int64, bool) {
	return 0, false
}

// SlotOf reports the wheel slot of one due tick.
func (q *DelayQueue) SlotOf(dueTick int64) int {
	return 0
}

// Slots reports the configured slot count.
func (q *DelayQueue) Slots() int {
	return 0
}

// SetSlots replaces the slot count.
func (q *DelayQueue) SetSlots(n int) error {
	return errNotImplemented
}

// ScheduledAt returns the pending tasks due at one tick.
func (q *DelayQueue) ScheduledAt(dueTick int64) []Task {
	return nil
}

// Order lists task identifiers in scheduling order.
func (q *DelayQueue) Order() []string {
	return nil
}

// Stats reports the counters of the queue.
func (q *DelayQueue) Stats() WheelStats {
	return WheelStats{}
}

// Snapshot exports the tasks, generations and counters.
func (q *DelayQueue) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole queue state with a snapshot.
func (q *DelayQueue) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the queue and its counters.
func (q *DelayQueue) Reset() error {
	return errNotImplemented
}

// wheelSnapshot is the serialized form written by Snapshot.
type wheelSnapshot struct {
	Config WheelConfig
	Seq    uint64
	Tasks  []Task
	Stats  WheelStats
}

// marshalWheelSnapshot encodes a snapshot.
func marshalWheelSnapshot(snap wheelSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validWheelConfig reports whether the bounds are usable.
func validWheelConfig(cfg WheelConfig) bool {
	return cfg.Slots > 0 && cfg.TickMillis > 0 &&
		cfg.MaxTasks > 0 && cfg.MaxPerSlot > 0
}
