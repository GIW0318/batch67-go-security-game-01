package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while allocating and quarantining slab objects.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrClassNotFound  = errors.New("size class not found")
	ErrCPURange       = errors.New("cpu index outside the configured range")
	ErrObjectNotFound = errors.New("object handle not found")
	ErrGateTerminated = errors.New("gate terminated after a double free")
	ErrDoubleFree     = errors.New("double free detected")
	ErrBadSnapshot    = errors.New("malformed quarantine snapshot")
)

// SizeClass describes one slab size class and its quarantine limits.
type SizeClass struct {
	Name            string
	Size            int
	PerCPUWatermark int
	DrainBatch      int
}

// GateConfig carries the fixed quarantine limits.
type GateConfig struct {
	Classes               []SizeClass
	CPUs                  int
	GlobalQuarantineLimit int
	CooldownTicks         uint64
}

// Object states.
const (
	ObjectLive        = "live"
	ObjectQuarantined = "quarantined"
	ObjectFree        = "free"
)

// ObjectRecord is the observable state of one slab object.
type ObjectRecord struct {
	Handle     uint64
	Class      string
	CPU        int
	State      string
	ReleaseSeq uint64
	Callsite   string
	FreedTick  uint64
}

// DoubleFreeReport carries both release sites of one detected double free.
type DoubleFreeReport struct {
	Handle         uint64
	Class          string
	CPU            int
	FirstSeq       uint64
	SecondSeq      uint64
	FirstCallsite  string
	SecondCallsite string
}

// QuarantineStats aggregates object states and counter values.
type QuarantineStats struct {
	Live         int
	Quarantined  int
	Free         int
	Allocs       int
	Frees        int
	Drains       int
	Returned     int
	ForcedDrains int
	DoubleFrees  int
}

// SlabQuarantineGate owns slab objects, free lists and per CPU quarantine
// queues.
type SlabQuarantineGate struct {
	cfg GateConfig
	mu  sync.Mutex
}

// NewSlabQuarantineGate builds an empty gate with fixed limits.
func NewSlabQuarantineGate(cfg GateConfig) *SlabQuarantineGate {
	return &SlabQuarantineGate{cfg: cfg}
}

// Config returns the limits fixed at construction.
func (g *SlabQuarantineGate) Config() GateConfig {
	return g.cfg
}

// Alloc hands out one object of the requested size class on the given CPU.
func (g *SlabQuarantineGate) Alloc(class string, cpu int) (uint64, error) {
	return 0, errNotImplemented
}

// Free moves a live object into the per CPU quarantine.
func (g *SlabQuarantineGate) Free(handle uint64, cpu int, callsite string, now uint64) error {
	return errNotImplemented
}

// QuarantineDepth reports the queued objects for one class and CPU.
func (g *SlabQuarantineGate) QuarantineDepth(class string, cpu int) int {
	return 0
}

// Drain returns the oldest batch when the watermark or cooldown allows it.
func (g *SlabQuarantineGate) Drain(class string, cpu int, now uint64) (int, error) {
	return 0, errNotImplemented
}

// Pressure returns one oldest batch from every non-empty quarantine.
func (g *SlabQuarantineGate) Pressure() int {
	return 0
}

// Record returns one object record.
func (g *SlabQuarantineGate) Record(handle uint64) (ObjectRecord, bool) {
	return ObjectRecord{}, false
}

// Records returns every object record in handle order.
func (g *SlabQuarantineGate) Records() []ObjectRecord {
	return nil
}

// Report returns the double free report for one handle.
func (g *SlabQuarantineGate) Report(handle uint64) (DoubleFreeReport, bool) {
	return DoubleFreeReport{}, false
}

// Reports returns every double free report in detection order.
func (g *SlabQuarantineGate) Reports() []DoubleFreeReport {
	return nil
}

// Stats reports object states and accumulated counters.
func (g *SlabQuarantineGate) Stats() QuarantineStats {
	return QuarantineStats{}
}

// Terminated reports whether a double free stopped the gate.
func (g *SlabQuarantineGate) Terminated() bool {
	return false
}

// Snapshot exports the config, objects, free lists, queues and counters.
func (g *SlabQuarantineGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the gate state from a snapshot.
func (g *SlabQuarantineGate) Restore(data []byte) error {
	return errNotImplemented
}
