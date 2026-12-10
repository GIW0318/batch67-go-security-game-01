package task

import (
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the disk slot allocator.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrDiskMissing     = errors.New("disk is not known")
	ErrDiskExists      = errors.New("disk is already registered")
	ErrDiskMounted     = errors.New("disk is already mounted")
	ErrDiskLimit       = errors.New("disk capacity reached")
	ErrStaleDisk       = errors.New("disk generation is stale")
	ErrSlotFull        = errors.New("no free slot is left")
	ErrMountMissing    = errors.New("mount is not known")
	ErrMountStale      = errors.New("mount generation is stale")
	ErrPendingLimit    = errors.New("pending attach ceiling reached")
	ErrAttachMissing   = errors.New("pending attach is not known")
	ErrAttachStale     = errors.New("pending attach no longer matches the disk")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// SlotConfig bounds one disk slot allocator.
type SlotConfig struct {
	SlotLimit   int // slots the allocator exposes to mounts
	MaxDisks    int // disks the allocator may register
	MaxPending  int // attaches that may be prepared at once
	EvictBudget int // stale mount records one pass may reap
}

// DiskHandle names one registered disk at one generation. Registering a disk
// again after a detach bumps the generation and makes earlier handles stale.
type DiskHandle struct {
	ID         string
	Generation uint64
}

// Mount is one accepted attachment of a disk to a slot.
type Mount struct {
	Slot       int
	DiskID     string
	Generation uint64
}

// SlotInfo is the visible state of one slot.
type SlotInfo struct {
	Slot       int
	DiskID     string
	Mounted    bool
	Generation uint64
}

// DiskInfo is the visible state of one registered disk.
type DiskInfo struct {
	ID         string
	Generation uint64
	Mounted    bool
	Attaches   int64
}

// AttachToken identifies one prepared attach.
type AttachToken struct {
	ID         string
	DiskID     string
	Generation uint64
	Slot       int
}

// EvictReport is the outcome of one stale record pass.
type EvictReport struct {
	Examined   int
	Evicted    int
	BudgetLeft int
	Generation uint64
}

// SlotStats counts the activity of one allocator.
type SlotStats struct {
	Disks      int
	Mounted    int
	UsedSlots  int
	FreeSlots  int
	Attaches   int64
	Detaches   int64
	Evicted    int64
	Rejected   int64
	Generation uint64
}

// SlotAudit reconciles the slot table with the handle table.
type SlotAudit struct {
	Slots      int
	Used       int
	Mounts     int
	Detached   int
	Consistent bool
	Generation uint64
}

// diskEntry is one registered disk plus its handle generation.
type diskEntry struct {
	id         string
	generation uint64
	mounted    bool
	slot       int
	attaches   int64
	stale      bool
}

// pendingAttach is one prepared attach.
type pendingAttach struct {
	id         string
	disk       string
	generation uint64
	slot       int
}

// DiskSlotAllocator arbitrates the slot table, the registered disk table, the
// mount handles and the prepared attaches. The slot table and the disk handle
// generations share one generation, and a slot limit can shrink below the
// number of mounted disks without losing a mount.
type DiskSlotAllocator struct {
	cfg SlotConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	slots      []string
	disks      map[string]*diskEntry
	pending    map[string]*pendingAttach
	stats      SlotStats
}

// NewDiskSlotAllocator builds an empty allocator with the given bounds. The
// allocator starts at generation 1, with every slot free and no registered
// disk.
func NewDiskSlotAllocator(cfg SlotConfig) *DiskSlotAllocator {
	return &DiskSlotAllocator{
		cfg:        cfg,
		generation: 1,
		slots:      make([]string, cfg.SlotLimit),
		disks:      make(map[string]*diskEntry),
		pending:    make(map[string]*pendingAttach),
		stats:      SlotStats{Generation: 1},
	}
}

// Config returns the bounds the allocator was built with.
func (a *DiskSlotAllocator) Config() SlotConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Generation reports the current allocator generation.
func (a *DiskSlotAllocator) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// SlotLimit reports the configured slot ceiling.
func (a *DiskSlotAllocator) SlotLimit() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.SlotLimit
}

// SlotCount reports how many slot entries the view exposes. Mounts that sit
// above the configured ceiling keep their entry.
func (a *DiskSlotAllocator) SlotCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.slotCountLocked()
}

// UsedSlots reports how many disks are mounted.
func (a *DiskSlotAllocator) UsedSlots() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.usedLocked()
}

// FreeSlots reports how many slots below the configured ceiling are still free.
func (a *DiskSlotAllocator) FreeSlots() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	free := a.cfg.SlotLimit - a.usedLocked()
	if free < 0 {
		return 0
	}
	return free
}

// Disks reports every registered disk identifier in ascending order.
func (a *DiskSlotAllocator) Disks() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]string, 0, len(a.disks))
	for id := range a.disks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Disk reports one registered disk.
func (a *DiskSlotAllocator) Disk(diskID string) (DiskInfo, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	disk, ok := a.disks[diskID]
	if !ok {
		return DiskInfo{}, false
	}
	return DiskInfo{
		ID:         disk.id,
		Generation: disk.generation,
		Mounted:    disk.mounted,
		Attaches:   disk.attaches,
	}, true
}

// SlotView reports every slot entry in ascending slot order, including free
// slots below the ceiling and mounted slots above it. The view is a copy:
// rewriting it leaves the allocator untouched.
func (a *DiskSlotAllocator) SlotView() []SlotInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	view := make([]SlotInfo, 0, a.slotCountLocked())
	for slot := 0; slot < a.slotCountLocked(); slot++ {
		info := SlotInfo{Slot: slot}
		if slot < len(a.slots) && a.slots[slot] != "" {
			info.DiskID = a.slots[slot]
			info.Mounted = true
			if disk, ok := a.disks[info.DiskID]; ok {
				info.Generation = disk.generation
			}
		}
		view = append(view, info)
	}
	return view
}

// Mounts reports every mount in ascending slot order.
func (a *DiskSlotAllocator) Mounts() []Mount {
	a.mu.Lock()
	defer a.mu.Unlock()
	mounts := make([]Mount, 0, a.usedLocked())
	for slot, diskID := range a.slots {
		if diskID == "" {
			continue
		}
		generation := uint64(0)
		if disk, ok := a.disks[diskID]; ok {
			generation = disk.generation
		}
		mounts = append(mounts, Mount{Slot: slot, DiskID: diskID, Generation: generation})
	}
	return mounts
}

// MountOf reports the mount of one disk.
func (a *DiskSlotAllocator) MountOf(diskID string) (Mount, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	disk, ok := a.disks[diskID]
	if !ok || !disk.mounted {
		return Mount{}, false
	}
	return Mount{Slot: disk.slot, DiskID: disk.id, Generation: disk.generation}, true
}

// PendingAttaches reports how many attaches are prepared but not committed.
func (a *DiskSlotAllocator) PendingAttaches() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

// Stats returns the counters of the allocator.
func (a *DiskSlotAllocator) Stats() SlotStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

// Reconcile compares the slot table with the disk handle table and reports
// whether they agree.
func (a *DiskSlotAllocator) Reconcile() SlotAudit {
	a.mu.Lock()
	defer a.mu.Unlock()
	audit := SlotAudit{
		Slots:      a.slotCountLocked(),
		Used:       a.usedLocked(),
		Mounts:     0,
		Detached:   0,
		Consistent: true,
		Generation: a.generation,
	}
	seen := make(map[string]bool)
	for slot, diskID := range a.slots {
		if diskID == "" {
			continue
		}
		disk, ok := a.disks[diskID]
		if !ok || !disk.mounted || disk.slot != slot || seen[diskID] {
			audit.Consistent = false
			continue
		}
		seen[diskID] = true
		audit.Mounts++
	}
	for id, disk := range a.disks {
		if disk.mounted && !seen[id] {
			audit.Consistent = false
		}
		if !disk.mounted {
			audit.Detached++
		}
	}
	if audit.Mounts != audit.Used {
		audit.Consistent = false
	}
	return audit
}

// Configure replaces the bounds without touching the slot table, the mounts or
// the disk handles. Every bound must be positive. A slot ceiling below the
// number of mounted disks is accepted: every mount is kept, slots above the new
// ceiling stay visible in the view and no new attach may push the used count to
// or past the ceiling. A successful configuration advances the generation.
func (a *DiskSlotAllocator) Configure(cfg SlotConfig) error {
	return errNotImplemented
}

// Register registers one disk and returns its handle. The identifier must not
// be empty, the allocator must stay within MaxDisks and a mounted disk reports
// ErrDiskMounted. Registering a detached disk again bumps its generation. An
// accepted register advances the generation.
func (a *DiskSlotAllocator) Register(diskID string) (DiskHandle, error) {
	return DiskHandle{}, errNotImplemented
}

// Attach mounts one registered disk in the lowest free slot below the ceiling.
// The handle must be of the current disk generation, the disk must not already
// be mounted and a free slot must exist. An accepted attach advances the
// generation.
func (a *DiskSlotAllocator) Attach(handle DiskHandle) (Mount, error) {
	return Mount{}, errNotImplemented
}

// BeginAttach prepares one attach: it records the disk generation and the
// lowest free slot without occupying anything. The handle must be current, the
// disk must not be mounted, a free slot must exist and at most MaxPending
// preparations may be open. Preparation does not advance the generation.
func (a *DiskSlotAllocator) BeginAttach(handle DiskHandle) (AttachToken, error) {
	return AttachToken{}, errNotImplemented
}

// CommitAttach applies one prepared attach. The disk must still be registered
// at the generation the preparation saw, must not be mounted and the recorded
// slot must still be free; otherwise the commit is rejected with
// ErrAttachStale and the allocator is left untouched. An accepted commit
// advances the generation.
func (a *DiskSlotAllocator) CommitAttach(token AttachToken) (Mount, error) {
	return Mount{}, errNotImplemented
}

// AbortAttach drops one prepared attach and releases its slot.
func (a *DiskSlotAllocator) AbortAttach(token AttachToken) error {
	return errNotImplemented
}

// Detach unmounts one disk and frees its slot. The mount must match the current
// mount of the disk and its generation must be current. Detaching bumps the
// disk generation, leaves a stale handle record for Evict and advances the
// allocator generation.
func (a *DiskSlotAllocator) Detach(mount Mount) error {
	return errNotImplemented
}

// Evict reaps at most EvictBudget stale mount records, oldest first. A pass
// that reaps at least one record advances the generation.
func (a *DiskSlotAllocator) Evict() (EvictReport, error) {
	return EvictReport{}, errNotImplemented
}

// Reset drops every slot, every disk, every mount, every preparation, every
// stale record and every counter, and returns the allocator to an empty state.
// The generation advances.
func (a *DiskSlotAllocator) Reset() error {
	return errNotImplemented
}

// Snapshot exports the whole allocator as opaque bytes. The payload carries the
// bounds, the slot table, the disk handle generations, the mounts and the
// counters.
func (a *DiskSlotAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole allocator state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A snapshot whose mounted
// count exceeds its slot ceiling is accepted: every mount is kept and the
// ceiling only limits later attaches. Every rejected restore leaves the live
// allocator untouched.
func (a *DiskSlotAllocator) Restore(data []byte) error {
	return errNotImplemented
}

// slotCountLocked reports how many slot entries the view exposes. The caller
// holds a.mu.
func (a *DiskSlotAllocator) slotCountLocked() int {
	if len(a.slots) > a.cfg.SlotLimit {
		return len(a.slots)
	}
	return a.cfg.SlotLimit
}

// usedLocked counts the mounted disks. The caller holds a.mu.
func (a *DiskSlotAllocator) usedLocked() int {
	used := 0
	for _, diskID := range a.slots {
		if diskID != "" {
			used++
		}
	}
	return used
}
