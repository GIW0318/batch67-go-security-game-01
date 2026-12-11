package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the construction queue.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrProjectExists   = errors.New("project already exists")
	ErrProjectNotFound = errors.New("project not found")
	ErrWrongState      = errors.New("project is not in the required state")
	ErrSlotInvalid     = errors.New("build slot index is out of range")
	ErrSlotOccupied    = errors.New("build slot is occupied")
	ErrMaterialShort   = errors.New("materials are insufficient")
	ErrProjectCap      = errors.New("project capacity exhausted")
	ErrSlotCap         = errors.New("build slot capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Project states kept by the construction queue.
const (
	ProjectQueued    = "queued"
	ProjectBuilding  = "building"
	ProjectCompleted = "completed"
	ProjectCancelled = "cancelled"
)

// BuildConfig bounds one construction queue.
type BuildConfig struct {
	MaxProjects  int
	MaxSlots     int
	MaxLevel     int
	SpeedupCost  int64
	SpeedupTicks int64
}

// ProjectView is the externally visible state of one construction project.
type ProjectView struct {
	ID         string
	Blueprint  string
	Level      int
	Slot       int
	State      string
	Progress   int64
	Required   int64
	Materials  int64
	Generation uint64
}

// BuildSlot is one build slot of the queue.
type BuildSlot struct {
	Index     int
	ProjectID string
	Busy      bool
}

// BuildStats counts the activity of one construction queue.
type BuildStats struct {
	Projects   int
	Queued     int
	Building   int
	Completed  int
	Cancelled  int
	Occupied   int
	Speedups   int
	Deposited  int64
	Spent      int64
	Refunded   int64
	Rejections int
	Generation uint64
}

// ConstructionQueue tracks projects, the build slots they reserve, the shared
// material stock and the cumulative counters.
type ConstructionQueue struct {
	cfg      BuildConfig
	mu       sync.Mutex
	gen      uint64
	order    []string
	projects map[string]*projectEntry
	slots    []slotEntry
	stock    int64
	stats    BuildStats
}

// projectEntry keeps the private material and slot state of one project.
type projectEntry struct {
	view ProjectView
}

// slotEntry is one build slot and the project that reserved it.
type slotEntry struct {
	projectID string
	busy      bool
}

// NewConstructionQueue builds an empty construction queue with the given
// bounds.
func NewConstructionQueue(cfg BuildConfig) *ConstructionQueue {
	q := &ConstructionQueue{
		cfg:      cfg,
		projects: make(map[string]*projectEntry),
	}
	if cfg.MaxSlots > 0 {
		q.slots = make([]slotEntry, cfg.MaxSlots)
	}
	return q
}

// Configure replaces the bounds of the construction queue.
func (q *ConstructionQueue) Configure(cfg BuildConfig) error {
	return errNotImplemented
}

// Config returns the bounds the construction queue was built with.
func (q *ConstructionQueue) Config() BuildConfig {
	return q.cfg
}

// Deposit adds materials to the shared stock.
func (q *ConstructionQueue) Deposit(amount int64) (int64, error) {
	return 0, errNotImplemented
}

// Material reports the materials held in the shared stock.
func (q *ConstructionQueue) Material() int64 {
	return 0
}

// Submit queues one project and reserves its build slot.
func (q *ConstructionQueue) Submit(id, blueprint string, level, slot int, materials, ticks int64) (ProjectView, error) {
	return ProjectView{}, errNotImplemented
}

// Start moves one queued project into construction.
func (q *ConstructionQueue) Start(id string) (ProjectView, error) {
	return ProjectView{}, errNotImplemented
}

// Advance adds work ticks to one building project.
func (q *ConstructionQueue) Advance(id string, ticks int64) (ProjectView, error) {
	return ProjectView{}, errNotImplemented
}

// Speedup spends materials to add a fixed amount of work to one project.
func (q *ConstructionQueue) Speedup(id string) (ProjectView, error) {
	return ProjectView{}, errNotImplemented
}

// Cancel closes one project and refunds its held materials.
func (q *ConstructionQueue) Cancel(id string) (ProjectView, error) {
	return ProjectView{}, errNotImplemented
}

// Project returns the public view of one project.
func (q *ConstructionQueue) Project(id string) (ProjectView, bool) {
	return ProjectView{}, false
}

// Projects lists every project in submission order.
func (q *ConstructionQueue) Projects() []ProjectView {
	return nil
}

// Queue lists the identifiers of projects that are queued or building.
func (q *ConstructionQueue) Queue() []string {
	return nil
}

// Slot returns one build slot.
func (q *ConstructionQueue) Slot(index int) (BuildSlot, bool) {
	return BuildSlot{}, false
}

// Slots lists every build slot.
func (q *ConstructionQueue) Slots() []BuildSlot {
	return nil
}

// OccupiedSlots lists the indexes of reserved build slots.
func (q *ConstructionQueue) OccupiedSlots() []int {
	return nil
}

// Progress reports the work already applied to one project.
func (q *ConstructionQueue) Progress(id string) int64 {
	return 0
}

// Required reports the work one project needs to complete.
func (q *ConstructionQueue) Required(id string) int64 {
	return 0
}

// State reports the state of one project.
func (q *ConstructionQueue) State(id string) string {
	return ""
}

// Stats reports the counters of the construction queue.
func (q *ConstructionQueue) Stats() BuildStats {
	return BuildStats{}
}

// Generation reports the generation of the construction queue.
func (q *ConstructionQueue) Generation() uint64 {
	return q.gen
}

// Snapshot exports the projects, slots, materials and counters.
func (q *ConstructionQueue) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole construction queue state with a snapshot.
func (q *ConstructionQueue) Restore(data []byte) error {
	return errNotImplemented
}

// buildSnapshot is the serialized form written by Snapshot.
type buildSnapshot struct {
	Version  int
	Config   BuildConfig
	Gen      uint64
	Order    []string
	Projects []ProjectView
	Slots    []BuildSlot
	Stock    int64
	Stats    BuildStats
}

// marshalBuildSnapshot encodes a snapshot.
func marshalBuildSnapshot(snap buildSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validBuildConfig reports whether the bounds are usable.
func validBuildConfig(cfg BuildConfig) bool {
	return cfg.MaxProjects > 0 && cfg.MaxSlots > 0 && cfg.MaxLevel > 0 &&
		cfg.SpeedupCost >= 0 && cfg.SpeedupTicks > 0
}
