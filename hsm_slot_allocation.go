package task

import (
	"bytes"
	"container/heap"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the slot allocator.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrSlotCapacity     = errors.New("slot capacity reached")
	ErrSlotUnknown      = errors.New("slot is not known")
	ErrSlotOccupied     = errors.New("slot is not free")
	ErrHandleCapacity   = errors.New("handle capacity reached")
	ErrHandleActive     = errors.New("handle already holds a slot")
	ErrHandleUnknown    = errors.New("handle is not known")
	ErrHandleReleased   = errors.New("handle has already been released")
	ErrHandleQuarantine = errors.New("handle was released and is still quarantined")
	ErrPlanUnknown      = errors.New("allocation plan is not known")
	ErrPlanConsumed     = errors.New("allocation plan was already resolved")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Slot states kept by the allocator.
const (
	SlotFree        = "free"
	SlotReserved    = "reserved"
	SlotAllocated   = "allocated"
	SlotQuarantined = "quarantined"
)

// Handle states kept by the allocator.
const (
	HandleActive   = "active"
	HandleReleased = "released"
)

// HSMConfig bounds one allocator.
type HSMConfig struct {
	MaxSlots        int // slots the device exposes
	MaxHandles      int // key handles the allocator tracks
	SlotReuseRounds int // sweep rounds a released slot stays quarantined
}

// SlotLease is the outcome of one accepted allocation.
type SlotLease struct {
	HandleID   string
	SlotID     int
	Round      uint64
	Revision   uint64
	Generation uint64
}

// Slot is the visible state of one device slot.
type Slot struct {
	SlotID   int
	HandleID string
	State    string
	Round    uint64
}

// Handle is the visible state of one key handle.
type Handle struct {
	HandleID string
	SlotID   int
	State    string
	Revision uint64
}

// AllocationPlan is the first phase of a two-phase allocation. The plan holds
// one free slot until it is committed or aborted.
type AllocationPlan struct {
	PlanID     string
	HandleID   string
	SlotID     int
	Revision   uint64
	Generation uint64
}

// AllocationReceipt is the outcome of a committed allocation.
type AllocationReceipt struct {
	PlanID     string
	HandleID   string
	SlotID     int
	Revision   uint64
	Generation uint64
}

// ReleaseReceipt is the outcome of one accepted release.
type ReleaseReceipt struct {
	HandleID         string
	SlotID           int
	QuarantineRounds int
	Round            uint64
	Revision         uint64
	Generation       uint64
}

// SlotSweepReport is the outcome of one bounded sweep.
type SlotSweepReport struct {
	Round      uint64
	Examined   int
	Reclaimed  int
	Held       int
	BudgetLeft int
	Generation uint64
}

// SlotAudit is a consistency read of the allocator.
type SlotAudit struct {
	Slots        int
	Handles      int
	Allocated    int
	Reserved     int
	Quarantined  int
	Free         int
	Inconsistent int
	Generation   uint64
}

// HSMStats counts the activity of one allocator.
type HSMStats struct {
	Slots       int
	Allocated   int
	Reserved    int
	Quarantined int
	Free        int
	Handles     int
	Active      int
	Released    int
	Allocations int64
	Releases    int64
	Reclaims    int64
	Rejected    int64
	Round       uint64
	Generation  uint64
}

// slotEntry is one slot plus the round it entered quarantine.
type slotEntry struct {
	slot       Slot
	releaseAt  uint64
	quarantine bool
}

// freeSlotHeap is an indexed min-heap. It gives O(log n) insertion/removal and
// O(1) access to the lowest free slot.
type freeSlotHeap struct {
	ids []int
	pos map[int]int
}

func (h *freeSlotHeap) Len() int { return len(h.ids) }

func (h *freeSlotHeap) Less(i, j int) bool { return h.ids[i] < h.ids[j] }

func (h *freeSlotHeap) Swap(i, j int) {
	h.ids[i], h.ids[j] = h.ids[j], h.ids[i]
	h.pos[h.ids[i]] = i
	h.pos[h.ids[j]] = j
}

func (h *freeSlotHeap) Push(x any) {
	id := x.(int)
	h.pos[id] = len(h.ids)
	h.ids = append(h.ids, id)
}

func (h *freeSlotHeap) Pop() any {
	n := len(h.ids)
	id := h.ids[n-1]
	h.ids = h.ids[:n-1]
	delete(h.pos, id)
	return id
}

func (h *freeSlotHeap) remove(id int) {
	index, ok := h.pos[id]
	if !ok {
		return
	}
	heap.Remove(h, index)
}

func newFreeSlotHeap(ids []int) freeSlotHeap {
	h := freeSlotHeap{
		ids: append([]int(nil), ids...),
		pos: make(map[int]int, len(ids)),
	}
	for index, id := range h.ids {
		h.pos[id] = index
	}
	heap.Init(&h)
	return h
}

// quarantineHeap orders released slots by the first sweep round in which they
// may be reclaimed, then by slot identifier.
type quarantineHeap []*slotEntry

func (h quarantineHeap) Len() int { return len(h) }

func (h quarantineHeap) Less(i, j int) bool {
	if h[i].releaseAt != h[j].releaseAt {
		return h[i].releaseAt < h[j].releaseAt
	}
	return h[i].slot.SlotID < h[j].slot.SlotID
}

func (h quarantineHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *quarantineHeap) Push(x any) { *h = append(*h, x.(*slotEntry)) }

func (h *quarantineHeap) Pop() any {
	old := *h
	n := len(old)
	entry := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return entry
}

// handleNode is the ordered index used for sorted handle reads. Its expected
// depth is logarithmic in the number of handles.
type handleNode struct {
	id       string
	handle   *Handle
	priority uint64
	left     *handleNode
	right    *handleNode
}

func splitmix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func handlePriority(id string) uint64 {
	var hash uint64 = 1469598103934665603
	for index := 0; index < len(id); index++ {
		hash ^= uint64(id[index])
		hash *= 1099511628211
	}
	return splitmix64(hash)
}

func newHandleNode(handle *Handle) *handleNode {
	return &handleNode{
		id:       handle.HandleID,
		handle:   handle,
		priority: handlePriority(handle.HandleID),
	}
}

func rotateHandleRight(root *handleNode) *handleNode {
	next := root.left
	root.left = next.right
	next.right = root
	return next
}

func rotateHandleLeft(root *handleNode) *handleNode {
	next := root.right
	root.right = next.left
	next.left = root
	return next
}

func insertHandleNode(root, node *handleNode) *handleNode {
	if root == nil {
		return node
	}
	if node.id < root.id {
		root.left = insertHandleNode(root.left, node)
		if root.left.priority < root.priority {
			root = rotateHandleRight(root)
		}
	} else if node.id > root.id {
		root.right = insertHandleNode(root.right, node)
		if root.right.priority < root.priority {
			root = rotateHandleLeft(root)
		}
	}
	return root
}

func deleteHandleNode(root *handleNode, id string) *handleNode {
	if root == nil {
		return nil
	}
	switch {
	case id < root.id:
		root.left = deleteHandleNode(root.left, id)
	case id > root.id:
		root.right = deleteHandleNode(root.right, id)
	default:
		if root.left == nil {
			return root.right
		}
		if root.right == nil {
			return root.left
		}
		if root.left.priority < root.right.priority {
			root = rotateHandleRight(root)
			root.right = deleteHandleNode(root.right, id)
		} else {
			root = rotateHandleLeft(root)
			root.left = deleteHandleNode(root.left, id)
		}
	}
	return root
}

func collectHandleNodes(root *handleNode, state string, result *[]Handle) {
	if root == nil {
		return
	}
	collectHandleNodes(root.left, state, result)
	if state == "" || root.handle.State == state {
		*result = append(*result, *root.handle)
	}
	collectHandleNodes(root.right, state, result)
}

// HSMSlotAllocator arbitrates slots, handles and allocation plans that share
// one slot table and one generation.
type HSMSlotAllocator struct {
	cfg HSMConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	round      uint64
	nextPlan   uint64

	slots        []*slotEntry
	trackedSlots int
	freeSlots    freeSlotHeap
	quarantine   quarantineHeap

	handles    map[string]*Handle
	handleRoot *handleNode

	plans         map[string]*AllocationPlan
	planByHandle  map[string]string
	resolvedPlans map[string]struct{}

	stats HSMStats
}

func validHSMConfig(cfg HSMConfig) bool {
	return cfg.MaxSlots > 0 && cfg.MaxHandles > 0 && cfg.SlotReuseRounds > 0
}

// NewHSMSlotAllocator builds an empty allocator at generation 1 and round 0.
func NewHSMSlotAllocator(cfg HSMConfig) *HSMSlotAllocator {
	allocator := &HSMSlotAllocator{
		cfg:           cfg,
		generation:    1,
		nextPlan:      1,
		slots:         make([]*slotEntry, 1),
		freeSlots:     newFreeSlotHeap(nil),
		handles:       make(map[string]*Handle),
		plans:         make(map[string]*AllocationPlan),
		planByHandle:  make(map[string]string),
		resolvedPlans: make(map[string]struct{}),
		stats:         HSMStats{Generation: 1},
	}
	if validHSMConfig(cfg) {
		allocator.expandSlotsLocked(cfg.MaxSlots)
	}
	allocator.recalcCountsLocked()
	return allocator
}

func (a *HSMSlotAllocator) expandSlotsLocked(maxSlots int) {
	if maxSlots <= 0 {
		return
	}
	required := maxSlots + 1
	if len(a.slots) < required {
		a.slots = append(a.slots, make([]*slotEntry, required-len(a.slots))...)
	}
	for slotID := 1; slotID <= maxSlots; slotID++ {
		if a.slots[slotID] != nil {
			continue
		}
		entry := &slotEntry{slot: Slot{SlotID: slotID, State: SlotFree}}
		a.slots[slotID] = entry
		a.trackedSlots++
		a.pushFreeLocked(slotID)
	}
}

func (a *HSMSlotAllocator) pushFreeLocked(slotID int) {
	if _, exists := a.freeSlots.pos[slotID]; exists {
		return
	}
	heap.Push(&a.freeSlots, slotID)
}

func (a *HSMSlotAllocator) popFreeLocked() int {
	return heap.Pop(&a.freeSlots).(int)
}

func (a *HSMSlotAllocator) lowestFreeLocked() (int, bool) {
	for a.freeSlots.Len() > 0 {
		slotID := a.freeSlots.ids[0]
		if slotID > 0 && slotID <= a.cfg.MaxSlots && slotID < len(a.slots) {
			entry := a.slots[slotID]
			if entry != nil && entry.slot.State == SlotFree {
				return slotID, true
			}
		}
		a.popFreeLocked()
	}
	return 0, false
}

func (a *HSMSlotAllocator) takeLowestFreeLocked() (int, bool) {
	slotID, ok := a.lowestFreeLocked()
	if !ok {
		return 0, false
	}
	a.popFreeLocked()
	return slotID, true
}

func (a *HSMSlotAllocator) rejectLocked() {
	a.stats.Rejected++
}

func (a *HSMSlotAllocator) recalcCountsLocked() {
	a.stats.Slots = a.trackedSlots
	a.stats.Free = a.freeSlots.Len()
	a.stats.Reserved = len(a.plans)
	a.stats.Quarantined = len(a.quarantine)
	a.stats.Handles = len(a.handles)

	allocated := 0
	for slotID := 1; slotID < len(a.slots); slotID++ {
		entry := a.slots[slotID]
		if entry != nil && entry.slot.State == SlotAllocated {
			allocated++
		}
	}
	a.stats.Allocated = allocated

	active := 0
	released := 0
	for _, handle := range a.handles {
		switch handle.State {
		case HandleActive:
			active++
		case HandleReleased:
			released++
		}
	}
	a.stats.Active = active
	a.stats.Released = released
	a.stats.Round = a.round
	a.stats.Generation = a.generation
}

// Config returns the bounds the allocator was built with.
func (a *HSMSlotAllocator) Config() HSMConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Generation reports the current slot table generation.
func (a *HSMSlotAllocator) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// Round reports the current reuse round.
func (a *HSMSlotAllocator) Round() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.round
}

// Stats returns the counters of the allocator.
func (a *HSMSlotAllocator) Stats() HSMStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	stats := a.stats
	stats.Round = a.round
	stats.Generation = a.generation
	return stats
}

// SlotCount reports how many slots the allocator tracks.
func (a *HSMSlotAllocator) SlotCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.trackedSlots
}

// AllocatedCount reports how many slots currently carry a handle.
func (a *HSMSlotAllocator) AllocatedCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats.Allocated
}

// FreeCount reports how many slots may still be handed out.
func (a *HSMSlotAllocator) FreeCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	available := a.freeSlots.Len() - len(a.quarantine)
	if available < 0 {
		return 0
	}
	return available
}

// QuarantinedCount reports how many released slots still wait for reuse.
func (a *HSMSlotAllocator) QuarantinedCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.quarantine)
}

// Slot reports one slot by its numeric identifier.
func (a *HSMSlotAllocator) Slot(slotID int) (Slot, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if slotID <= 0 || slotID >= len(a.slots) {
		return Slot{}, false
	}
	entry := a.slots[slotID]
	if entry == nil {
		return Slot{}, false
	}
	return entry.slot, true
}

// Slots reports every slot in ascending identifier order.
func (a *HSMSlotAllocator) Slots() []Slot {
	a.mu.Lock()
	defer a.mu.Unlock()
	slots := make([]Slot, 0, a.trackedSlots)
	for slotID := 1; slotID < len(a.slots); slotID++ {
		if a.slots[slotID] != nil {
			slots = append(slots, a.slots[slotID].slot)
		}
	}
	return slots
}

// SlotsByState reports every slot in the given state in ascending identifier
// order.
func (a *HSMSlotAllocator) SlotsByState(state string) []Slot {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validSlotState(state) {
		return nil
	}
	capacity := 0
	switch state {
	case SlotFree:
		capacity = a.stats.Free
	case SlotReserved:
		capacity = a.stats.Reserved
	case SlotAllocated:
		capacity = a.stats.Allocated
	case SlotQuarantined:
		capacity = a.stats.Quarantined
	}
	slots := make([]Slot, 0, capacity)
	for slotID := 1; slotID < len(a.slots); slotID++ {
		entry := a.slots[slotID]
		if entry != nil && entry.slot.State == state {
			slots = append(slots, entry.slot)
		}
	}
	return slots
}

func validSlotState(state string) bool {
	switch state {
	case SlotFree, SlotReserved, SlotAllocated, SlotQuarantined:
		return true
	default:
		return false
	}
}

func validHandleState(state string) bool {
	return state == HandleActive || state == HandleReleased
}

// Handle reports one key handle, including released handles that were not
// swept yet.
func (a *HSMSlotAllocator) Handle(handleID string) (Handle, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	handle, ok := a.handles[handleID]
	if !ok {
		return Handle{}, false
	}
	return *handle, true
}

// Handles reports every tracked handle in ascending identifier order.
func (a *HSMSlotAllocator) Handles() []Handle {
	a.mu.Lock()
	defer a.mu.Unlock()
	handles := make([]Handle, 0, len(a.handles))
	collectHandleNodes(a.handleRoot, "", &handles)
	return handles
}

// HandlesByState reports every handle in the given state in ascending
// identifier order.
func (a *HSMSlotAllocator) HandlesByState(state string) []Handle {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validHandleState(state) {
		return nil
	}
	capacity := a.stats.Active
	if state == HandleReleased {
		capacity = a.stats.Released
	}
	handles := make([]Handle, 0, capacity)
	collectHandleNodes(a.handleRoot, state, &handles)
	return handles
}

// PendingReclaim reports how many released slots still wait for their reuse
// rounds.
func (a *HSMSlotAllocator) PendingReclaim() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.quarantine)
}

// PendingPlans reports how many two-phase allocation plans were started but
// not committed or aborted.
func (a *HSMSlotAllocator) PendingPlans() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.plans)
}

func (a *HSMSlotAllocator) pendingPlanForHandleLocked(handleID string) bool {
	_, ok := a.planByHandle[handleID]
	return ok
}

func (a *HSMSlotAllocator) handleAllocationConflictLocked(handleID string) error {
	if handle, ok := a.handles[handleID]; ok {
		switch handle.State {
		case HandleActive:
			return ErrHandleActive
		case HandleReleased:
			return ErrHandleQuarantine
		default:
			return ErrHandleUnknown
		}
	}
	if a.pendingPlanForHandleLocked(handleID) {
		return ErrHandleActive
	}
	return nil
}

// Allocate assigns the lowest free slot to one handle in a single step. The
// handle identifier must not be empty, the handle must not already be active,
// a released handle must have been swept, the handle count must not exceed
// MaxHandles and a free slot must exist below MaxSlots. A successful
// allocation advances the revision.
func (a *HSMSlotAllocator) Allocate(handleID string) (SlotLease, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validHSMConfig(a.cfg) || handleID == "" {
		a.rejectLocked()
		return SlotLease{}, ErrInvalidArgument
	}
	if err := a.handleAllocationConflictLocked(handleID); err != nil {
		a.rejectLocked()
		return SlotLease{}, err
	}
	if len(a.handles)+len(a.plans) >= a.cfg.MaxHandles {
		a.rejectLocked()
		return SlotLease{}, ErrHandleCapacity
	}
	slotID, ok := a.takeLowestFreeLocked()
	if !ok {
		a.rejectLocked()
		return SlotLease{}, ErrSlotCapacity
	}

	a.revision++
	revision := a.revision
	entry := a.slots[slotID]
	entry.slot = Slot{SlotID: slotID, HandleID: handleID, State: SlotAllocated, Round: a.round}
	entry.releaseAt = 0
	entry.quarantine = false

	handle := &Handle{HandleID: handleID, SlotID: slotID, State: HandleActive, Revision: revision}
	a.handles[handleID] = handle
	a.handleRoot = insertHandleNode(a.handleRoot, newHandleNode(handle))

	a.stats.Free--
	a.stats.Allocated++
	a.stats.Handles++
	a.stats.Active++
	a.stats.Allocations++

	return SlotLease{
		HandleID:   handleID,
		SlotID:     slotID,
		Round:      a.round,
		Revision:   revision,
		Generation: a.generation,
	}, nil
}

// BeginAllocation starts the first phase of an allocation. The plan reserves
// the lowest free slot and records the revision it observed; the reserved slot
// is not visible as allocated until the plan is committed.
func (a *HSMSlotAllocator) BeginAllocation(handleID string) (AllocationPlan, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validHSMConfig(a.cfg) || handleID == "" {
		a.rejectLocked()
		return AllocationPlan{}, ErrInvalidArgument
	}
	if err := a.handleAllocationConflictLocked(handleID); err != nil {
		a.rejectLocked()
		return AllocationPlan{}, err
	}
	if len(a.handles)+len(a.plans) >= a.cfg.MaxHandles {
		a.rejectLocked()
		return AllocationPlan{}, ErrHandleCapacity
	}
	slotID, ok := a.takeLowestFreeLocked()
	if !ok {
		a.rejectLocked()
		return AllocationPlan{}, ErrSlotCapacity
	}

	planID := fmt.Sprintf("plan-%d", a.nextPlan)
	a.nextPlan++
	plan := &AllocationPlan{
		PlanID:     planID,
		HandleID:   handleID,
		SlotID:     slotID,
		Revision:   a.revision,
		Generation: a.generation,
	}
	a.plans[planID] = plan
	a.planByHandle[handleID] = planID

	entry := a.slots[slotID]
	entry.slot = Slot{SlotID: slotID, State: SlotReserved, Round: a.round}
	entry.releaseAt = 0
	entry.quarantine = false

	a.stats.Free--
	a.stats.Reserved++
	return *plan, nil
}

// CommitAllocation completes the second phase of an allocation. The plan must
// exist, must not have been resolved, and must still match the revision it
// observed. A successful commit consumes the plan and advances the revision.
func (a *HSMSlotAllocator) CommitAllocation(planID string) (AllocationReceipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	plan, ok := a.plans[planID]
	if !ok {
		a.rejectLocked()
		if _, resolved := a.resolvedPlans[planID]; resolved {
			return AllocationReceipt{}, ErrPlanConsumed
		}
		return AllocationReceipt{}, ErrPlanUnknown
	}
	if plan.Revision != a.revision {
		a.rejectLocked()
		return AllocationReceipt{}, ErrPlanConsumed
	}
	if plan.SlotID <= 0 || plan.SlotID >= len(a.slots) || a.slots[plan.SlotID] == nil || a.slots[plan.SlotID].slot.State != SlotReserved {
		a.rejectLocked()
		return AllocationReceipt{}, ErrSlotUnknown
	}

	delete(a.plans, planID)
	if a.planByHandle[plan.HandleID] == planID {
		delete(a.planByHandle, plan.HandleID)
	}
	a.resolvedPlans[planID] = struct{}{}

	a.revision++
	revision := a.revision
	entry := a.slots[plan.SlotID]
	entry.slot = Slot{SlotID: plan.SlotID, HandleID: plan.HandleID, State: SlotAllocated, Round: a.round}
	entry.releaseAt = 0
	entry.quarantine = false

	handle := &Handle{HandleID: plan.HandleID, SlotID: plan.SlotID, State: HandleActive, Revision: revision}
	a.handles[plan.HandleID] = handle
	a.handleRoot = insertHandleNode(a.handleRoot, newHandleNode(handle))

	a.stats.Reserved--
	a.stats.Allocated++
	a.stats.Handles++
	a.stats.Active++
	a.stats.Allocations++

	return AllocationReceipt{
		PlanID:     plan.PlanID,
		HandleID:   plan.HandleID,
		SlotID:     plan.SlotID,
		Revision:   revision,
		Generation: a.generation,
	}, nil
}

// AbortAllocation discards one uncommitted plan and returns its reserved slot
// to the free pool. Aborting a committed or unknown plan is rejected.
func (a *HSMSlotAllocator) AbortAllocation(planID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	plan, ok := a.plans[planID]
	if !ok {
		a.rejectLocked()
		if _, resolved := a.resolvedPlans[planID]; resolved {
			return ErrPlanConsumed
		}
		return ErrPlanUnknown
	}
	if plan.SlotID <= 0 || plan.SlotID >= len(a.slots) || a.slots[plan.SlotID] == nil || a.slots[plan.SlotID].slot.State != SlotReserved {
		a.rejectLocked()
		return ErrSlotUnknown
	}

	delete(a.plans, planID)
	if a.planByHandle[plan.HandleID] == planID {
		delete(a.planByHandle, plan.HandleID)
	}
	a.resolvedPlans[planID] = struct{}{}

	entry := a.slots[plan.SlotID]
	entry.releaseAt = 0
	entry.quarantine = false
	if plan.SlotID <= a.cfg.MaxSlots {
		entry.slot = Slot{SlotID: plan.SlotID, State: SlotFree}
		a.pushFreeLocked(plan.SlotID)
		a.stats.Free++
	} else {
		a.slots[plan.SlotID] = nil
		a.trackedSlots--
		a.stats.Slots--
	}
	a.stats.Reserved--
	return nil
}

// Release frees the slot of one active handle. The slot enters quarantine for
// SlotReuseRounds sweep rounds and the handle keeps a released tombstone until
// the slot is reclaimed. A successful release advances the revision.
func (a *HSMSlotAllocator) Release(handleID string) (ReleaseReceipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validHSMConfig(a.cfg) || handleID == "" {
		a.rejectLocked()
		return ReleaseReceipt{}, ErrInvalidArgument
	}
	handle, ok := a.handles[handleID]
	if !ok {
		a.rejectLocked()
		return ReleaseReceipt{}, ErrHandleUnknown
	}
	if handle.State == HandleReleased {
		a.rejectLocked()
		return ReleaseReceipt{}, ErrHandleReleased
	}
	if handle.State != HandleActive || handle.SlotID <= 0 || handle.SlotID >= len(a.slots) {
		a.rejectLocked()
		return ReleaseReceipt{}, ErrHandleUnknown
	}
	entry := a.slots[handle.SlotID]
	if entry == nil || entry.slot.State != SlotAllocated || entry.slot.HandleID != handleID {
		a.rejectLocked()
		return ReleaseReceipt{}, ErrSlotOccupied
	}

	a.revision++
	revision := a.revision
	handle.State = HandleReleased
	handle.Revision = revision

	entry.slot = Slot{SlotID: handle.SlotID, HandleID: handleID, State: SlotQuarantined, Round: a.round}
	entry.releaseAt = a.round + uint64(a.cfg.SlotReuseRounds)
	entry.quarantine = true
	heap.Push(&a.quarantine, entry)

	a.stats.Allocated--
	a.stats.Quarantined++
	a.stats.Active--
	a.stats.Released++
	a.stats.Releases++

	return ReleaseReceipt{
		HandleID:         handleID,
		SlotID:           handle.SlotID,
		QuarantineRounds: a.cfg.SlotReuseRounds,
		Round:            a.round,
		Revision:         revision,
		Generation:       a.generation,
	}, nil
}

// Sweep advances the reuse round by one and reclaims at most MaxSlots
// quarantined slots whose reuse rounds have elapsed. Reclaimed slots become
// free and their released handle tombstones are removed. A pass that reclaims
// anything advances the generation.
func (a *HSMSlotAllocator) Sweep() (SlotSweepReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validHSMConfig(a.cfg) {
		a.rejectLocked()
		return SlotSweepReport{}, ErrInvalidArgument
	}

	a.round++
	round := a.round
	budget := a.cfg.MaxSlots
	examined := 0
	reclaimed := 0

	for examined < budget && len(a.quarantine) > 0 {
		entry := a.quarantine[0]
		if entry.releaseAt > round {
			break
		}
		heap.Pop(&a.quarantine)
		examined++

		if entry.slot.State != SlotQuarantined {
			continue
		}
		slotID := entry.slot.SlotID
		handleID := entry.slot.HandleID
		if handle, ok := a.handles[handleID]; ok && handle.State == HandleReleased && handle.SlotID == slotID {
			delete(a.handles, handleID)
			a.handleRoot = deleteHandleNode(a.handleRoot, handleID)
			a.stats.Handles--
			a.stats.Released--
		}

		entry.quarantine = false
		entry.releaseAt = 0
		if slotID <= a.cfg.MaxSlots {
			entry.slot = Slot{SlotID: slotID, State: SlotFree}
			a.pushFreeLocked(slotID)
			a.stats.Free++
		} else if slotID < len(a.slots) && a.slots[slotID] == entry {
			a.slots[slotID] = nil
			a.trackedSlots--
			a.stats.Slots--
		}
		a.stats.Quarantined--
		a.stats.Reclaims++
		reclaimed++
	}

	// After all due entries visible within the budget have been handled, any
	// entries still at the head are not due yet. Account for those bounded
	// checks in the report without touching an unbounded backlog.
	if examined < budget && len(a.quarantine) > 0 && a.quarantine[0].releaseAt > round {
		remaining := budget - examined
		if remaining > len(a.quarantine) {
			remaining = len(a.quarantine)
		}
		examined += remaining
	}

	if reclaimed > 0 {
		a.generation++
	}
	a.stats.Generation = a.generation
	a.stats.Round = a.round

	return SlotSweepReport{
		Round:      round,
		Examined:   examined,
		Reclaimed:  reclaimed,
		Held:       len(a.quarantine),
		BudgetLeft: budget - examined,
		Generation: a.generation,
	}, nil
}

// Configure replaces the bounds. Every bound must be positive; a bound below
// the current slot or handle usage is accepted and only limits later
// allocations. A successful configuration advances the generation.
func (a *HSMSlotAllocator) Configure(cfg HSMConfig) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validHSMConfig(cfg) {
		a.rejectLocked()
		return ErrInvalidArgument
	}

	for slotID := cfg.MaxSlots + 1; slotID < len(a.slots); slotID++ {
		entry := a.slots[slotID]
		if entry == nil || entry.slot.State != SlotFree {
			continue
		}
		a.freeSlots.remove(slotID)
		a.slots[slotID] = nil
		a.trackedSlots--
	}
	for len(a.slots) > 1 && a.slots[len(a.slots)-1] == nil {
		a.slots = a.slots[:len(a.slots)-1]
	}

	a.cfg = cfg
	a.expandSlotsLocked(cfg.MaxSlots)
	a.generation++
	a.stats.Generation = a.generation
	a.recalcCountsLocked()
	return nil
}

const snapshotMagic = "HSM1"
const snapshotVersion = 1
const snapshotHeaderSize = 12

type snapshotSlot struct {
	SlotID     int
	HandleID   string
	State      string
	Round      uint64
	ReleaseAt  uint64
	Quarantine bool
}

type snapshotPayload struct {
	Version       uint32
	Config        HSMConfig
	Generation    uint64
	Revision      uint64
	Round         uint64
	NextPlan      uint64
	Slots         []snapshotSlot
	Handles       []Handle
	Plans         []AllocationPlan
	ResolvedPlans []string
	Stats         HSMStats
}

// Snapshot exports the allocator as opaque bytes.
func (a *HSMSlotAllocator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapshotPayload{
		Version:    snapshotVersion,
		Config:     a.cfg,
		Generation: a.generation,
		Revision:   a.revision,
		Round:      a.round,
		NextPlan:   a.nextPlan,
		Stats:      a.stats,
	}
	payload.Slots = make([]snapshotSlot, 0, a.trackedSlots)
	for slotID := 1; slotID < len(a.slots); slotID++ {
		entry := a.slots[slotID]
		if entry == nil {
			continue
		}
		payload.Slots = append(payload.Slots, snapshotSlot{
			SlotID:     entry.slot.SlotID,
			HandleID:   entry.slot.HandleID,
			State:      entry.slot.State,
			Round:      entry.slot.Round,
			ReleaseAt:  entry.releaseAt,
			Quarantine: entry.quarantine,
		})
	}
	payload.Handles = make([]Handle, 0, len(a.handles))
	collectHandleNodes(a.handleRoot, "", &payload.Handles)
	payload.Plans = make([]AllocationPlan, 0, len(a.plans))
	for _, plan := range a.plans {
		payload.Plans = append(payload.Plans, *plan)
	}
	sort.Slice(payload.Plans, func(i, j int) bool { return payload.Plans[i].PlanID < payload.Plans[j].PlanID })
	payload.ResolvedPlans = make([]string, 0, len(a.resolvedPlans))
	for planID := range a.resolvedPlans {
		payload.ResolvedPlans = append(payload.ResolvedPlans, planID)
	}
	sort.Strings(payload.ResolvedPlans)

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(payload); err != nil {
		return nil, err
	}
	encoded := body.Bytes()
	result := make([]byte, snapshotHeaderSize+len(encoded))
	copy(result[0:4], snapshotMagic)
	binary.LittleEndian.PutUint32(result[4:8], uint32(len(encoded)))
	binary.LittleEndian.PutUint32(result[8:12], crc32.ChecksumIEEE(encoded))
	copy(result[snapshotHeaderSize:], encoded)
	return result, nil
}

// Restore replaces the whole allocator state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (a *HSMSlotAllocator) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = restored.cfg
	a.generation = restored.generation
	a.revision = restored.revision
	a.round = restored.round
	a.nextPlan = restored.nextPlan
	a.slots = restored.slots
	a.trackedSlots = restored.trackedSlots
	a.freeSlots = restored.freeSlots
	a.quarantine = restored.quarantine
	a.handles = restored.handles
	a.handleRoot = restored.handleRoot
	a.plans = restored.plans
	a.planByHandle = restored.planByHandle
	a.resolvedPlans = restored.resolvedPlans
	a.stats = restored.stats
	return nil
}

func decodeSnapshot(data []byte) (*HSMSlotAllocator, error) {
	if len(data) < snapshotHeaderSize || string(data[0:4]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	bodyLen := int(binary.LittleEndian.Uint32(data[4:8]))
	if bodyLen != len(data)-snapshotHeaderSize {
		return nil, ErrBadSnapshot
	}
	body := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != binary.LittleEndian.Uint32(data[8:12]) {
		return nil, ErrBadSnapshot
	}

	var payload snapshotPayload
	decoder := gob.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&payload); err != nil {
		return nil, ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	return allocatorFromSnapshot(payload)
}

func allocatorFromSnapshot(payload snapshotPayload) (*HSMSlotAllocator, error) {
	if !validHSMConfig(payload.Config) || payload.Generation == 0 || payload.NextPlan == 0 {
		return nil, ErrBadSnapshot
	}

	allocator := &HSMSlotAllocator{
		cfg:           payload.Config,
		generation:    payload.Generation,
		revision:      payload.Revision,
		round:         payload.Round,
		nextPlan:      payload.NextPlan,
		handles:       make(map[string]*Handle, len(payload.Handles)),
		plans:         make(map[string]*AllocationPlan, len(payload.Plans)),
		planByHandle:  make(map[string]string, len(payload.Plans)),
		resolvedPlans: make(map[string]struct{}, len(payload.ResolvedPlans)),
		stats:         payload.Stats,
	}

	maxSlotID := payload.Config.MaxSlots
	for _, stored := range payload.Slots {
		if stored.SlotID < 1 {
			return nil, ErrBadSnapshot
		}
		if stored.SlotID > maxSlotID {
			maxSlotID = stored.SlotID
		}
	}
	allocator.slots = make([]*slotEntry, maxSlotID+1)
	allocator.freeSlots = newFreeSlotHeap(nil)
	freeIDs := make([]int, 0)

	for _, stored := range payload.Slots {
		if stored.SlotID < 1 || stored.SlotID > maxSlotID || allocator.slots[stored.SlotID] != nil {
			return nil, ErrBadSnapshot
		}
		if !validSlotState(stored.State) {
			return nil, ErrBadSnapshot
		}
		entry := &slotEntry{
			slot: Slot{
				SlotID:   stored.SlotID,
				HandleID: stored.HandleID,
				State:    stored.State,
				Round:    stored.Round,
			},
			releaseAt:  stored.ReleaseAt,
			quarantine: stored.Quarantine,
		}
		switch stored.State {
		case SlotFree:
			if stored.HandleID != "" || stored.ReleaseAt != 0 || stored.Quarantine || stored.Round != 0 || stored.SlotID > payload.Config.MaxSlots {
				return nil, ErrBadSnapshot
			}
			freeIDs = append(freeIDs, stored.SlotID)
		case SlotReserved:
			if stored.HandleID != "" || stored.ReleaseAt != 0 || stored.Quarantine {
				return nil, ErrBadSnapshot
			}
		case SlotAllocated:
			if stored.HandleID == "" || stored.ReleaseAt != 0 || stored.Quarantine || stored.Round > payload.Round {
				return nil, ErrBadSnapshot
			}
		case SlotQuarantined:
			if stored.HandleID == "" || !stored.Quarantine || stored.ReleaseAt <= stored.Round || stored.Round > payload.Round {
				return nil, ErrBadSnapshot
			}
		}
		allocator.slots[stored.SlotID] = entry
		allocator.trackedSlots++
		if stored.State == SlotQuarantined {
			heap.Push(&allocator.quarantine, entry)
		}
	}
	if allocator.freeSlots.Len() == 0 {
		allocator.freeSlots = newFreeSlotHeap(freeIDs)
	}
	for slotID := 1; slotID <= payload.Config.MaxSlots; slotID++ {
		if slotID >= len(allocator.slots) || allocator.slots[slotID] == nil {
			return nil, ErrBadSnapshot
		}
	}

	for _, stored := range payload.Handles {
		if stored.HandleID == "" || !validHandleState(stored.State) {
			return nil, ErrBadSnapshot
		}
		if _, exists := allocator.handles[stored.HandleID]; exists {
			return nil, ErrBadSnapshot
		}
		handle := stored
		allocator.handles[stored.HandleID] = &handle
		allocator.handleRoot = insertHandleNode(allocator.handleRoot, newHandleNode(&handle))
	}

	for slotID := 1; slotID < len(allocator.slots); slotID++ {
		entry := allocator.slots[slotID]
		if entry == nil {
			continue
		}
		switch entry.slot.State {
		case SlotAllocated:
			handle, ok := allocator.handles[entry.slot.HandleID]
			if !ok || handle.State != HandleActive || handle.SlotID != slotID {
				return nil, ErrBadSnapshot
			}
		case SlotQuarantined:
			handle, ok := allocator.handles[entry.slot.HandleID]
			if !ok || handle.State != HandleReleased || handle.SlotID != slotID {
				return nil, ErrBadSnapshot
			}
		}
	}
	for _, handle := range allocator.handles {
		if handle.SlotID < 1 || handle.SlotID >= len(allocator.slots) || allocator.slots[handle.SlotID] == nil {
			return nil, ErrBadSnapshot
		}
		entry := allocator.slots[handle.SlotID]
		switch handle.State {
		case HandleActive:
			if entry.slot.State != SlotAllocated || entry.slot.HandleID != handle.HandleID {
				return nil, ErrBadSnapshot
			}
		case HandleReleased:
			if entry.slot.State != SlotQuarantined || entry.slot.HandleID != handle.HandleID {
				return nil, ErrBadSnapshot
			}
		}
	}

	reservedSlots := make(map[int]string)
	for slotID := 1; slotID < len(allocator.slots); slotID++ {
		entry := allocator.slots[slotID]
		if entry != nil && entry.slot.State == SlotReserved {
			reservedSlots[slotID] = ""
		}
	}

	for _, stored := range payload.Plans {
		if stored.PlanID == "" || stored.HandleID == "" || stored.SlotID < 1 || stored.SlotID >= len(allocator.slots) {
			return nil, ErrBadSnapshot
		}
		if _, exists := allocator.plans[stored.PlanID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := allocator.planByHandle[stored.HandleID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := allocator.handles[stored.HandleID]; exists {
			return nil, ErrBadSnapshot
		}
		entry := allocator.slots[stored.SlotID]
		if entry == nil || entry.slot.State != SlotReserved {
			return nil, ErrBadSnapshot
		}
		if _, exists := reservedSlots[stored.SlotID]; !exists {
			return nil, ErrBadSnapshot
		}
		if stored.Revision > payload.Revision {
			return nil, ErrBadSnapshot
		}
		plan := stored
		allocator.plans[stored.PlanID] = &plan
		allocator.planByHandle[stored.HandleID] = stored.PlanID
		reservedSlots[stored.SlotID] = stored.PlanID
	}
	if len(allocator.plans) != len(reservedSlots) {
		return nil, ErrBadSnapshot
	}
	for slotID, planID := range reservedSlots {
		if planID == "" {
			return nil, ErrBadSnapshot
		}
		entry := allocator.slots[slotID]
		if entry == nil || entry.slot.State != SlotReserved || entry.slot.HandleID != "" {
			return nil, ErrBadSnapshot
		}
	}

	for _, planID := range payload.ResolvedPlans {
		if planID == "" {
			return nil, ErrBadSnapshot
		}
		if _, pending := allocator.plans[planID]; pending {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := allocator.resolvedPlans[planID]; duplicate {
			return nil, ErrBadSnapshot
		}
		allocator.resolvedPlans[planID] = struct{}{}
	}

	allocator.recalcCountsLocked()
	if payload.Stats.Slots != allocator.stats.Slots ||
		payload.Stats.Allocated != allocator.stats.Allocated ||
		payload.Stats.Reserved != allocator.stats.Reserved ||
		payload.Stats.Quarantined != allocator.stats.Quarantined ||
		payload.Stats.Free != allocator.stats.Free ||
		payload.Stats.Handles != allocator.stats.Handles ||
		payload.Stats.Active != allocator.stats.Active ||
		payload.Stats.Released != allocator.stats.Released ||
		payload.Stats.Round != payload.Round ||
		payload.Stats.Generation != payload.Generation {
		return nil, ErrBadSnapshot
	}
	allocator.stats.Allocations = payload.Stats.Allocations
	allocator.stats.Releases = payload.Stats.Releases
	allocator.stats.Reclaims = payload.Stats.Reclaims
	allocator.stats.Rejected = payload.Stats.Rejected
	return allocator, nil
}

// Audit reports whether the slot table, the handle table and the pending plans
// agree, and counts the entries of each state.
func (a *HSMSlotAllocator) Audit() (SlotAudit, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	audit := SlotAudit{Generation: a.generation}
	audit.Handles = len(a.handles)
	slotCount := 0
	reservedSlots := make(map[int]string, len(a.plans))
	planSlots := make(map[int]string, len(a.plans))
	planHandles := make(map[string]string, len(a.plans))

	for _, plan := range a.plans {
		if _, duplicate := planSlots[plan.SlotID]; duplicate {
			audit.Inconsistent++
		}
		planSlots[plan.SlotID] = plan.PlanID
		if _, duplicate := planHandles[plan.HandleID]; duplicate {
			audit.Inconsistent++
		}
		planHandles[plan.HandleID] = plan.PlanID
		if _, exists := a.handles[plan.HandleID]; exists {
			audit.Inconsistent++
		}
	}

	for slotID := 1; slotID < len(a.slots); slotID++ {
		entry := a.slots[slotID]
		if entry == nil {
			continue
		}
		slotCount++
		switch entry.slot.State {
		case SlotFree:
			audit.Free++
			if entry.slot.HandleID != "" || entry.quarantine || entry.releaseAt != 0 || entry.slot.SlotID != slotID || slotID > a.cfg.MaxSlots {
				audit.Inconsistent++
			}
		case SlotReserved:
			audit.Reserved++
			planID, ok := planSlots[slotID]
			if !ok || entry.slot.HandleID != "" || entry.quarantine || entry.releaseAt != 0 || entry.slot.SlotID != slotID {
				audit.Inconsistent++
			} else {
				reservedSlots[slotID] = planID
			}
		case SlotAllocated:
			audit.Allocated++
			handle, ok := a.handles[entry.slot.HandleID]
			if !ok || handle.State != HandleActive || handle.SlotID != slotID || entry.quarantine || entry.slot.SlotID != slotID {
				audit.Inconsistent++
			}
		case SlotQuarantined:
			audit.Quarantined++
			handle, ok := a.handles[entry.slot.HandleID]
			if !ok || handle.State != HandleReleased || handle.SlotID != slotID || !entry.quarantine || entry.releaseAt <= entry.slot.Round || entry.slot.SlotID != slotID {
				audit.Inconsistent++
			}
		default:
			audit.Inconsistent++
		}
	}
	if slotCount != a.trackedSlots {
		audit.Inconsistent++
	}
	audit.Slots = slotCount

	for _, handle := range a.handles {
		if handle.HandleID == "" || !validHandleState(handle.State) || handle.SlotID < 1 || handle.SlotID >= len(a.slots) || a.slots[handle.SlotID] == nil {
			audit.Inconsistent++
			continue
		}
		entry := a.slots[handle.SlotID]
		switch handle.State {
		case HandleActive:
			if entry.slot.State != SlotAllocated || entry.slot.HandleID != handle.HandleID {
				audit.Inconsistent++
			}
		case HandleReleased:
			if entry.slot.State != SlotQuarantined || entry.slot.HandleID != handle.HandleID {
				audit.Inconsistent++
			}
		}
	}

	if len(reservedSlots) != len(a.plans) {
		audit.Inconsistent++
	}
	for slotID, planID := range reservedSlots {
		plan, ok := a.plans[planID]
		if !ok || plan.SlotID != slotID {
			audit.Inconsistent++
		}
	}
	for handleID, planID := range planHandles {
		plan, ok := a.plans[planID]
		if !ok || plan.HandleID != handleID {
			audit.Inconsistent++
		}
	}
	if audit.Free != a.freeSlots.Len() || audit.Reserved != len(a.plans) || audit.Quarantined != len(a.quarantine) {
		audit.Inconsistent++
	}
	return audit, nil
}
