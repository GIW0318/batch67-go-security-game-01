package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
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

const (
	snapshotMagic   = "gsb-batch67-go-safety-sys-11"
	snapshotVersion = 1
)

// queueKey identifies one per-class, per-CPU quarantine queue (and the
// matching per-CPU free list). The CPU is always the processor on which the
// release happened: cross-processor frees are attributed to the freeing CPU
// so that watermarks and cooldowns are accounted on the right queue.
type queueKey struct {
	class string
	cpu   int
}

// slabObject is the internal mutable record behind an ObjectRecord.
type slabObject struct {
	handle        uint64
	class         string
	cpu           int
	state         string
	releaseSeq    uint64
	orderSeq      uint64
	callsite      string
	freedTick     uint64
	firstSeq      uint64
	firstCallsite string
}

type snapshotObject struct {
	Handle        uint64 `json:"handle"`
	Class         string `json:"class"`
	CPU           int    `json:"cpu"`
	State         string `json:"state"`
	ReleaseSeq    uint64 `json:"release_seq"`
	OrderSeq      uint64 `json:"order_seq"`
	Callsite      string `json:"callsite"`
	FreedTick     uint64 `json:"freed_tick"`
	FirstSeq      uint64 `json:"first_seq"`
	FirstCallsite string `json:"first_callsite"`
}

type snapshotQueue struct {
	Class   string   `json:"class"`
	CPU     int      `json:"cpu"`
	Handles []uint64 `json:"handles"`
}

type snapshotDTO struct {
	Magic      string             `json:"magic"`
	Version    int                `json:"version"`
	Config     GateConfig         `json:"config"`
	NextHandle uint64             `json:"next_handle"`
	NextOrder  uint64             `json:"next_order"`
	Terminated bool               `json:"terminated"`
	Objects    []snapshotObject   `json:"objects"`
	Queues     []snapshotQueue    `json:"queues"`
	FreeLists  []snapshotQueue    `json:"free_lists"`
	Reports    []DoubleFreeReport `json:"reports"`
	Counters   QuarantineStats    `json:"counters"`
}

// SlabQuarantineGate owns slab objects, free lists and per CPU quarantine
// queues. Every state transition is serialized by mu so that a quarantined
// handle can never reach an allocation path unless a drain explicitly returns
// it, and the global quarantine ceiling is invariant across concurrent use.
type SlabQuarantineGate struct {
	cfg        GateConfig
	mu         sync.Mutex
	terminated bool
	nextHandle uint64
	nextOrder  uint64

	objects   map[uint64]*slabObject
	queues    map[queueKey][]uint64
	freeLists map[queueKey][]uint64
	reports   []DoubleFreeReport
	reportFor map[uint64]DoubleFreeReport
	counters  QuarantineStats
}

// NewSlabQuarantineGate builds an empty gate with fixed limits.
func NewSlabQuarantineGate(cfg GateConfig) *SlabQuarantineGate {
	return &SlabQuarantineGate{
		cfg:        cfg,
		nextHandle: 1,
		nextOrder:  1,
		objects:    make(map[uint64]*slabObject),
		queues:     make(map[queueKey][]uint64),
		freeLists:  make(map[queueKey][]uint64),
		reportFor:  make(map[uint64]DoubleFreeReport),
	}
}

// Config returns the limits fixed at construction (or restored from a
// snapshot, which exports the configuration in effect at capture time).
func (g *SlabQuarantineGate) Config() GateConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Alloc hands out one object of the requested size class on the given CPU.
// It never reuses an object that is still inside a quarantine queue: only
// objects already returned to a free list (after a batch drain or pressure
// return) or freshly minted handles are handed out.
func (g *SlabQuarantineGate) Alloc(class string, cpu int) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.terminated {
		return 0, ErrGateTerminated
	}
	if _, ok := g.classIndexLocked(class); !ok {
		return 0, ErrClassNotFound
	}
	if !g.cpuInRangeLocked(cpu) {
		return 0, ErrCPURange
	}

	key := queueKey{class: class, cpu: cpu}
	if free := g.freeLists[key]; len(free) > 0 {
		handle := free[0]
		g.freeLists[key] = free[1:]
		obj := g.objects[handle]
		if obj == nil {
			return 0, ErrBadSnapshot
		}
		obj.state = ObjectLive
		obj.cpu = cpu
		obj.releaseSeq = 0
		obj.callsite = ""
		obj.freedTick = 0
		obj.firstSeq = 0
		obj.firstCallsite = ""
		g.counters.Allocs++
		return handle, nil
	}

	handle := g.nextHandle
	g.nextHandle++
	g.objects[handle] = &slabObject{
		handle: handle,
		class:  class,
		cpu:    cpu,
		state:  ObjectLive,
	}
	g.counters.Allocs++
	return handle, nil
}

// Free moves a live object into the per CPU quarantine of the freeing CPU.
// Releasing a handle that still carries an outstanding release record is a
// double free: both release sites are retained in a report and the gate is
// terminated so no further mutation can hide the evidence.
func (g *SlabQuarantineGate) Free(handle uint64, cpu int, callsite string, now uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.terminated {
		return ErrGateTerminated
	}
	if strings.TrimSpace(callsite) == "" {
		return ErrInvalidRequest
	}
	if !g.cpuInRangeLocked(cpu) {
		return ErrCPURange
	}
	obj, ok := g.objects[handle]
	if !ok {
		return ErrObjectNotFound
	}

	switch obj.state {
	case ObjectLive:
		obj.state = ObjectQuarantined
		obj.cpu = cpu
		obj.releaseSeq++
		obj.orderSeq = g.nextOrder
		g.nextOrder++
		seq := obj.releaseSeq
		obj.callsite = callsite
		obj.freedTick = now
		obj.firstSeq = seq
		obj.firstCallsite = callsite

		key := queueKey{class: obj.class, cpu: cpu}
		g.queues[key] = append(g.queues[key], handle)
		g.counters.Frees++

		// The global ceiling is a hard invariant: if the new entry pushes the
		// total over GlobalQuarantineLimit, the globally oldest quarantined
		// object is returned immediately (memory-pressure early return).
		g.enforceGlobalLimitLocked()
		return nil

	case ObjectQuarantined, ObjectFree:
		firstSeq := obj.firstSeq
		firstSite := obj.firstCallsite
		if firstSeq == 0 {
			firstSeq = obj.releaseSeq
		}
		if firstSite == "" {
			firstSite = obj.callsite
		}
		obj.releaseSeq++
		secondSeq := obj.releaseSeq
		report := DoubleFreeReport{
			Handle:         handle,
			Class:          obj.class,
			CPU:            obj.cpu,
			FirstSeq:       firstSeq,
			SecondSeq:      secondSeq,
			FirstCallsite:  firstSite,
			SecondCallsite: callsite,
		}
		g.reports = append(g.reports, report)
		if _, exists := g.reportFor[handle]; !exists {
			g.reportFor[handle] = report
		}
		g.counters.DoubleFrees++
		g.terminated = true
		return ErrDoubleFree

	default:
		return ErrObjectNotFound
	}
}

// QuarantineDepth reports the queued objects for one class and CPU. Unknown
// class/CPU combinations report zero instead of panicking.
func (g *SlabQuarantineGate) QuarantineDepth(class string, cpu int) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.cpuInRangeLocked(cpu) {
		return 0
	}
	return len(g.queues[queueKey{class: class, cpu: cpu}])
}

// Drain returns the oldest batch when the watermark or cooldown allows it.
// At/above the per-CPU watermark a full DrainBatch is returned immediately
// (watermark path, cooldown independent). Below the watermark the oldest
// entry's cooldown must have elapsed; the head gates one batch of up to
// DrainBatch oldest entries, and the whole batch is returned together.
func (g *SlabQuarantineGate) Drain(class string, cpu int, now uint64) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.terminated {
		return 0, ErrGateTerminated
	}
	classIndex, ok := g.classIndexLocked(class)
	if !ok {
		return 0, ErrClassNotFound
	}
	if !g.cpuInRangeLocked(cpu) {
		return 0, ErrCPURange
	}

	key := queueKey{class: class, cpu: cpu}
	queue := g.queues[key]
	if len(queue) == 0 {
		return 0, nil
	}

	cc := g.cfg.Classes[classIndex]
	batch := cc.DrainBatch
	if batch <= 0 {
		batch = 1
	}

	canDrain := false
	if cc.PerCPUWatermark > 0 && len(queue) >= cc.PerCPUWatermark {
		canDrain = true
	} else {
		head := g.objects[queue[0]]
		if head != nil && cooldownElapsedLocked(head.freedTick, now, g.cfg.CooldownTicks) {
			canDrain = true
		}
	}
	if !canDrain {
		return 0, nil
	}

	moved := g.returnBatchLocked(key, batch, false)
	if moved > 0 {
		g.counters.Drains++
	}
	return moved, nil
}

// Pressure returns one oldest batch from every non-empty quarantine, ignoring
// watermark and cooldown. It is the memory-pressure escape valve.
func (g *SlabQuarantineGate) Pressure() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.terminated {
		return 0
	}

	keys := make([]queueKey, 0, len(g.queues))
	for key, queue := range g.queues {
		if len(queue) > 0 {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].class != keys[j].class {
			return keys[i].class < keys[j].class
		}
		return keys[i].cpu < keys[j].cpu
	})

	total := 0
	for _, key := range keys {
		classIndex, ok := g.classIndexLocked(key.class)
		if !ok {
			continue
		}
		batch := g.cfg.Classes[classIndex].DrainBatch
		if batch <= 0 {
			batch = len(g.queues[key])
		}
		total += g.returnBatchLocked(key, batch, true)
	}
	return total
}

// Record returns one object record.
func (g *SlabQuarantineGate) Record(handle uint64) (ObjectRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	obj, ok := g.objects[handle]
	if !ok {
		return ObjectRecord{}, false
	}
	return objectRecordLocked(obj), true
}

// Records returns every object record in handle order.
func (g *SlabQuarantineGate) Records() []ObjectRecord {
	g.mu.Lock()
	defer g.mu.Unlock()

	handles := make([]uint64, 0, len(g.objects))
	for handle := range g.objects {
		handles = append(handles, handle)
	}
	sort.Slice(handles, func(i, j int) bool { return handles[i] < handles[j] })

	records := make([]ObjectRecord, 0, len(handles))
	for _, handle := range handles {
		records = append(records, objectRecordLocked(g.objects[handle]))
	}
	return records
}

// Report returns the double free report for one handle.
func (g *SlabQuarantineGate) Report(handle uint64) (DoubleFreeReport, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	report, ok := g.reportFor[handle]
	return report, ok
}

// Reports returns every double free report in detection order.
func (g *SlabQuarantineGate) Reports() []DoubleFreeReport {
	g.mu.Lock()
	defer g.mu.Unlock()
	reports := make([]DoubleFreeReport, len(g.reports))
	copy(reports, g.reports)
	return reports
}

// Stats reports object states and accumulated counters. State counts are
// derived from the live object table so they can never drift.
func (g *SlabQuarantineGate) Stats() QuarantineStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := g.counters
	for _, obj := range g.objects {
		switch obj.state {
		case ObjectLive:
			stats.Live++
		case ObjectQuarantined:
			stats.Quarantined++
		case ObjectFree:
			stats.Free++
		}
	}
	return stats
}

// Terminated reports whether a double free stopped the gate.
func (g *SlabQuarantineGate) Terminated() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.terminated
}

// Snapshot exports the config, objects, free lists, queues and counters as a
// self-describing JSON document.
func (g *SlabQuarantineGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	dto := g.buildSnapshotLocked()
	g.mu.Unlock()

	data, err := json.Marshal(dto)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the gate state from a snapshot. Any malformed or
// inconsistent payload returns ErrBadSnapshot without touching the current
// state (all validation happens before the lock-protected swap).
func (g *SlabQuarantineGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var dto snapshotDTO
	if err := json.Unmarshal(data, &dto); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(&dto); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.installSnapshotLocked(&dto)
	return nil
}

func (g *SlabQuarantineGate) classIndexLocked(class string) (int, bool) {
	for i := range g.cfg.Classes {
		if g.cfg.Classes[i].Name == class {
			return i, true
		}
	}
	return 0, false
}

func (g *SlabQuarantineGate) cpuInRangeLocked(cpu int) bool {
	return cpu >= 0 && cpu < g.cfg.CPUs
}

func cooldownElapsedLocked(freedAt, now, cooldown uint64) bool {
	if cooldown == 0 {
		return true
	}
	if now < freedAt {
		return false
	}
	return now-freedAt >= cooldown
}

func objectRecordLocked(obj *slabObject) ObjectRecord {
	return ObjectRecord{
		Handle:     obj.handle,
		Class:      obj.class,
		CPU:        obj.cpu,
		State:      obj.state,
		ReleaseSeq: obj.releaseSeq,
		Callsite:   obj.callsite,
		FreedTick:  obj.freedTick,
	}
}

// returnBatchLocked moves up to n oldest entries of one quarantine queue onto
// the matching FIFO free list. The caller must hold g.mu.
func (g *SlabQuarantineGate) returnBatchLocked(key queueKey, n int, forced bool) int {
	queue := g.queues[key]
	if n > len(queue) {
		n = len(queue)
	}
	if n <= 0 {
		return 0
	}

	batch := make([]uint64, n)
	copy(batch, queue[:n])
	g.queues[key] = append([]uint64(nil), queue[n:]...)

	freeList := g.freeLists[key]
	for _, handle := range batch {
		obj := g.objects[handle]
		if obj != nil {
			obj.state = ObjectFree
		}
		freeList = append(freeList, handle)
	}
	g.freeLists[key] = freeList

	g.counters.Returned += n
	if forced {
		g.counters.ForcedDrains++
	}
	return n
}

func (g *SlabQuarantineGate) quarantineCountLocked() int {
	total := 0
	for _, queue := range g.queues {
		total += len(queue)
	}
	return total
}

// oldestQuarantinedLocked returns the queue key and handle of the globally
// oldest quarantined entry (smallest release sequence). Each queue is FIFO,
// so only queue heads need comparison.
func (g *SlabQuarantineGate) oldestQuarantinedLocked() (queueKey, uint64) {
	var bestKey queueKey
	var bestHandle uint64
	var bestOrder uint64
	found := false

	for key, queue := range g.queues {
		if len(queue) == 0 {
			continue
		}
		handle := queue[0]
		obj := g.objects[handle]
		if obj == nil {
			continue
		}
		if !found || obj.orderSeq < bestOrder {
			found = true
			bestKey = key
			bestHandle = handle
			bestOrder = obj.orderSeq
		}
	}
	return bestKey, bestHandle
}

func (g *SlabQuarantineGate) enforceGlobalLimitLocked() {
	limit := g.cfg.GlobalQuarantineLimit
	if limit <= 0 {
		return
	}
	for g.quarantineCountLocked() > limit {
		key, handle := g.oldestQuarantinedLocked()
		if handle == 0 {
			return
		}
		g.returnBatchLocked(key, 1, true)
	}
}

func (g *SlabQuarantineGate) buildSnapshotLocked() *snapshotDTO {
	dto := &snapshotDTO{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     g.cfg,
		NextHandle: g.nextHandle,
		NextOrder:  g.nextOrder,
		Terminated: g.terminated,
		Reports:    append([]DoubleFreeReport(nil), g.reports...),
		Counters:   g.counters,
	}

	dto.Objects = make([]snapshotObject, 0, len(g.objects))
	for handle := uint64(1); handle < g.nextHandle; handle++ {
		obj, ok := g.objects[handle]
		if !ok {
			continue
		}
		dto.Objects = append(dto.Objects, snapshotObject{
			Handle:        obj.handle,
			Class:         obj.class,
			CPU:           obj.cpu,
			State:         obj.state,
			ReleaseSeq:    obj.releaseSeq,
			OrderSeq:      obj.orderSeq,
			Callsite:      obj.callsite,
			FreedTick:     obj.freedTick,
			FirstSeq:      obj.firstSeq,
			FirstCallsite: obj.firstCallsite,
		})
	}

	dto.Queues = make([]snapshotQueue, 0, len(g.queues))
	for key, queue := range g.queues {
		if len(queue) == 0 {
			continue
		}
		dto.Queues = append(dto.Queues, snapshotQueue{
			Class:   key.class,
			CPU:     key.cpu,
			Handles: append([]uint64(nil), queue...),
		})
	}

	dto.FreeLists = make([]snapshotQueue, 0, len(g.freeLists))
	for key, freeList := range g.freeLists {
		if len(freeList) == 0 {
			continue
		}
		dto.FreeLists = append(dto.FreeLists, snapshotQueue{
			Class:   key.class,
			CPU:     key.cpu,
			Handles: append([]uint64(nil), freeList...),
		})
	}
	return dto
}

func validateSnapshot(dto *snapshotDTO) error {
	if dto.Magic != snapshotMagic || dto.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	classByName := make(map[string]SizeClass, len(dto.Config.Classes))
	for _, class := range dto.Config.Classes {
		if class.Name == "" {
			return ErrBadSnapshot
		}
		if _, dup := classByName[class.Name]; dup {
			return ErrBadSnapshot
		}
		classByName[class.Name] = class
	}

	objects := make(map[uint64]snapshotObject, len(dto.Objects))
	for _, obj := range dto.Objects {
		if obj.Handle == 0 {
			return ErrBadSnapshot
		}
		if _, dup := objects[obj.Handle]; dup {
			return ErrBadSnapshot
		}
		if _, ok := classByName[obj.Class]; !ok {
			return ErrBadSnapshot
		}
		if obj.CPU < 0 || dto.Config.CPUs <= 0 || obj.CPU >= dto.Config.CPUs {
			return ErrBadSnapshot
		}
		switch obj.State {
		case ObjectLive, ObjectQuarantined, ObjectFree:
		default:
			return ErrBadSnapshot
		}
		objects[obj.Handle] = obj
	}

	checkQueue := func(q snapshotQueue, wantState string) error {
		class, ok := classByName[q.Class]
		if !ok {
			return ErrBadSnapshot
		}
		_ = class
		if q.CPU < 0 || dto.Config.CPUs <= 0 || q.CPU >= dto.Config.CPUs {
			return ErrBadSnapshot
		}
		seen := make(map[uint64]bool, len(q.Handles))
		for _, handle := range q.Handles {
			if seen[handle] {
				return ErrBadSnapshot
			}
			seen[handle] = true
			obj, ok := objects[handle]
			if !ok || obj.State != wantState {
				return ErrBadSnapshot
			}
		}
		return nil
	}

	for _, q := range dto.Queues {
		if err := checkQueue(q, ObjectQuarantined); err != nil {
			return err
		}
	}
	for _, q := range dto.FreeLists {
		if err := checkQueue(q, ObjectFree); err != nil {
			return err
		}
	}
	for _, report := range dto.Reports {
		if _, ok := objects[report.Handle]; !ok {
			return ErrBadSnapshot
		}
	}
	return nil
}

func (g *SlabQuarantineGate) installSnapshotLocked(dto *snapshotDTO) {
	g.cfg = dto.Config
	g.terminated = dto.Terminated
	g.nextHandle = dto.NextHandle
	g.nextOrder = dto.NextOrder
	if g.nextHandle == 0 {
		g.nextHandle = 1
	}
	if g.nextOrder == 0 {
		g.nextOrder = 1
	}
	g.counters = dto.Counters
	// State counts are derived from the object table.
	g.counters.Live = 0
	g.counters.Quarantined = 0
	g.counters.Free = 0

	g.objects = make(map[uint64]*slabObject, len(dto.Objects))
	for i := range dto.Objects {
		src := dto.Objects[i]
		g.objects[src.Handle] = &slabObject{
			handle:        src.Handle,
			class:         src.Class,
			cpu:           src.CPU,
			state:         src.State,
			releaseSeq:    src.ReleaseSeq,
			orderSeq:      src.OrderSeq,
			callsite:      src.Callsite,
			freedTick:     src.FreedTick,
			firstSeq:      src.FirstSeq,
			firstCallsite: src.FirstCallsite,
		}
	}

	g.queues = make(map[queueKey][]uint64, len(dto.Queues))
	for _, q := range dto.Queues {
		g.queues[queueKey{class: q.Class, cpu: q.CPU}] = append([]uint64(nil), q.Handles...)
	}

	g.freeLists = make(map[queueKey][]uint64, len(dto.FreeLists))
	for _, q := range dto.FreeLists {
		g.freeLists[queueKey{class: q.Class, cpu: q.CPU}] = append([]uint64(nil), q.Handles...)
	}

	g.reports = append([]DoubleFreeReport(nil), dto.Reports...)
	g.reportFor = make(map[uint64]DoubleFreeReport, len(g.reports))
	for _, report := range g.reports {
		if _, exists := g.reportFor[report.Handle]; !exists {
			g.reportFor[report.Handle] = report
		}
	}
}
