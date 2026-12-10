package task

import (
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the extent allocator.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrVolumeExists    = errors.New("volume is already attached")
	ErrVolumeMissing   = errors.New("volume is not known")
	ErrVolumeLimit     = errors.New("volume capacity reached")
	ErrStaleVolume     = errors.New("volume generation is stale")
	ErrNoSpace         = errors.New("no contiguous block run is free")
	ErrExtentMissing   = errors.New("extent is not allocated")
	ErrPendingLimit    = errors.New("pending allocation ceiling reached")
	ErrAllocMissing    = errors.New("pending allocation is not known")
	ErrAllocStale      = errors.New("pending allocation no longer matches the volume")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// ExtentConfig bounds one extent allocator.
type ExtentConfig struct {
	Blocks        int // blocks the shared bitmap covers
	MaxVolumes    int // volumes the allocator may hold
	MaxPending    int // allocations that may be prepared at once
	CompactBudget int // volumes one compaction pass may drop
	BlockBytes    int // bytes one block stands for
}

// VolumeHandle names one volume at one generation. Remounting a volume or
// attaching it again after a detach bumps the generation, and figures of an
// earlier generation stop working.
type VolumeHandle struct {
	ID         string
	Generation uint64
}

// VolumeInfo is the visible state of one volume.
type VolumeInfo struct {
	ID         string
	Generation uint64
	Attached   bool
	Extents    int
	Blocks     int
}

// ExtentRecord is one allocated run of blocks.
type ExtentRecord struct {
	Start      int
	Blocks     int
	Generation uint64 // volume generation the extent was allocated at
}

// ExtentReceipt is the outcome of one accepted allocation.
type ExtentReceipt struct {
	Volume           string
	Start            int
	Blocks           int
	VolumeGeneration uint64
	Generation       uint64
}

// FreeReceipt is the outcome of one release pass.
type FreeReceipt struct {
	Volume     string
	Freed      int // extents released
	Blocks     int // blocks released
	Generation uint64
}

// AllocToken identifies one prepared allocation.
type AllocToken struct {
	ID               string
	Volume           string
	VolumeGeneration uint64
	Blocks           int
	Start            int
}

// CompactReport is the outcome of one bounded compaction pass.
type CompactReport struct {
	Examined   int
	Dropped    int // detached and empty volumes removed
	Blocks     int // blocks the dropped volumes still held
	BudgetLeft int
	Generation uint64
}

// BitmapStat reports the shape of the shared bitmap.
type BitmapStat struct {
	Bytes      int
	Words      int
	UsedBlocks int
	FreeBlocks int
	Volumes    int
	Generation uint64
}

// ExtentStats counts the activity of one allocator.
type ExtentStats struct {
	Volumes         int
	Attached        int
	Extents         int
	AllocatedBlocks int
	Allocs          int64
	Frees           int64
	Compactions     int64
	Rejected        int64
	Generation      uint64
}

// ExtentAudit reconciles the bitmap ownership with the volume list.
type ExtentAudit struct {
	Volumes         int
	Extents         int
	AllocatedBlocks int
	BitmapUsed      int
	Consistent      bool
	Generation      uint64
}

// volumeEntry is one registered volume.
type volumeEntry struct {
	id         string
	generation uint64
	attached   bool
	extents    []ExtentRecord
	blocks     int
	allocs     int64
}

// pendingAlloc is one prepared allocation.
type pendingAlloc struct {
	id         string
	volume     string
	generation uint64
	blocks     int
	start      int
}

// ExtentBitmapAllocator arbitrates the shared block bitmap, the volume list and
// the extent ownership table. The bitmap, the owner row, the volume table, the
// prepared allocations and the counters share one generation.
type ExtentBitmapAllocator struct {
	cfg ExtentConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	bitmap     []bool
	owner      []string
	volumes    map[string]*volumeEntry
	pending    map[string]*pendingAlloc
	stats      ExtentStats
}

// NewExtentBitmapAllocator builds an empty allocator with the given bounds.
// The allocator starts at generation 1 with every block free and no volume.
func NewExtentBitmapAllocator(cfg ExtentConfig) *ExtentBitmapAllocator {
	return &ExtentBitmapAllocator{
		cfg:        cfg,
		generation: 1,
		bitmap:     make([]bool, cfg.Blocks),
		owner:      make([]string, cfg.Blocks),
		volumes:    make(map[string]*volumeEntry),
		pending:    make(map[string]*pendingAlloc),
		stats:      ExtentStats{Generation: 1},
	}
}

// Config returns the bounds the allocator was built with.
func (a *ExtentBitmapAllocator) Config() ExtentConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Generation reports the current allocator generation.
func (a *ExtentBitmapAllocator) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// BlockCount reports how many blocks the shared bitmap covers.
func (a *ExtentBitmapAllocator) BlockCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.bitmap)
}

// UsedBlocks reports how many blocks are allocated.
func (a *ExtentBitmapAllocator) UsedBlocks() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.usedLocked()
}

// FreeBlocks reports how many blocks are free.
func (a *ExtentBitmapAllocator) FreeBlocks() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.bitmap) - a.usedLocked()
}

// VolumeCount reports how many volumes the allocator holds.
func (a *ExtentBitmapAllocator) VolumeCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.volumes)
}

// Volumes reports every volume identifier in ascending order.
func (a *ExtentBitmapAllocator) Volumes() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]string, 0, len(a.volumes))
	for id := range a.volumes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Volume reports one volume.
func (a *ExtentBitmapAllocator) Volume(volumeID string) (VolumeInfo, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	volume, ok := a.volumes[volumeID]
	if !ok {
		return VolumeInfo{}, false
	}
	return VolumeInfo{
		ID:         volume.id,
		Generation: volume.generation,
		Attached:   volume.attached,
		Extents:    len(volume.extents),
		Blocks:     volume.blocks,
	}, true
}

// Extents reports the allocated runs of one volume in ascending start order.
func (a *ExtentBitmapAllocator) Extents(volumeID string) []ExtentRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	volume, ok := a.volumes[volumeID]
	if !ok {
		return nil
	}
	extents := make([]ExtentRecord, len(volume.extents))
	copy(extents, volume.extents)
	return extents
}

// PendingAllocs reports how many allocations are prepared but not committed.
func (a *ExtentBitmapAllocator) PendingAllocs() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

// BitmapStat reports the shape of the shared bitmap.
func (a *ExtentBitmapAllocator) BitmapStat() BitmapStat {
	a.mu.Lock()
	defer a.mu.Unlock()
	used := a.usedLocked()
	words := (len(a.bitmap) + 63) / 64
	return BitmapStat{
		Bytes:      (len(a.bitmap) + 7) / 8,
		Words:      words,
		UsedBlocks: used,
		FreeBlocks: len(a.bitmap) - used,
		Volumes:    len(a.volumes),
		Generation: a.generation,
	}
}

// BitmapView reports the blocks one volume owns as bitmap words. The words are
// a copy: rewriting them leaves the allocator untouched.
func (a *ExtentBitmapAllocator) BitmapView(volumeID string) []uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.volumes[volumeID]; !ok {
		return nil
	}
	words := make([]uint64, (len(a.bitmap)+63)/64)
	for block, owned := range a.bitmap {
		if !owned || a.owner[block] != volumeID {
			continue
		}
		words[block/64] |= 1 << uint(block%64)
	}
	return words
}

// Stats returns the counters of the allocator.
func (a *ExtentBitmapAllocator) Stats() ExtentStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

// Reconcile compares the block bitmap, the ownership row and the volume list,
// and reports whether they agree.
func (a *ExtentBitmapAllocator) Reconcile() ExtentAudit {
	a.mu.Lock()
	defer a.mu.Unlock()
	audit := ExtentAudit{
		Volumes:         len(a.volumes),
		Extents:         a.extentCountLocked(),
		AllocatedBlocks: a.ownedBlocksLocked(),
		BitmapUsed:      a.usedLocked(),
		Consistent:      true,
		Generation:      a.generation,
	}
	covered := make([]bool, len(a.bitmap))
	for id, volume := range a.volumes {
		last := -1
		for _, extent := range volume.extents {
			if extent.Start <= last || extent.Blocks <= 0 || extent.Start+extent.Blocks > len(a.bitmap) {
				audit.Consistent = false
				continue
			}
			last = extent.Start + extent.Blocks - 1
			for block := extent.Start; block < extent.Start+extent.Blocks; block++ {
				if !a.bitmap[block] || a.owner[block] != id {
					audit.Consistent = false
				}
				covered[block] = true
			}
		}
	}
	for block, owned := range a.bitmap {
		if owned && !covered[block] {
			audit.Consistent = false
		}
		if !owned && a.owner[block] != "" {
			audit.Consistent = false
		}
	}
	return audit
}

// Configure replaces the bounds without touching the bitmap, the ownership row
// or the volume list. Every bound must be positive and the block ceiling must
// not fall below the number of allocated blocks. Shrinking the volume, pending
// or compaction bounds is accepted. A successful configuration advances the
// generation.
func (a *ExtentBitmapAllocator) Configure(cfg ExtentConfig) error {
	return errNotImplemented
}

// AttachVolume registers one volume and returns its handle. The identifier must
// not be empty, a new volume must stay within MaxVolumes and a volume that is
// already attached reports ErrVolumeExists. Attaching a previously detached
// volume bumps its generation. An accepted attach advances the generation.
func (a *ExtentBitmapAllocator) AttachVolume(volumeID string) (VolumeHandle, error) {
	return VolumeHandle{}, errNotImplemented
}

// Remount re-opens one attached volume at a new generation and returns the new
// handle. The handle must be of the current generation. The extents of the
// volume are kept. An accepted remount advances the generation.
func (a *ExtentBitmapAllocator) Remount(handle VolumeHandle) (VolumeHandle, error) {
	return VolumeHandle{}, errNotImplemented
}

// Detach closes one attached volume. The handle must be of the current
// generation. The extents of the volume are kept and the volume stops accepting
// allocations. An accepted detach advances the generation.
func (a *ExtentBitmapAllocator) DetachVolume(handle VolumeHandle) error {
	return errNotImplemented
}

// Allocate reserves the lowest contiguous free run of the given length for one
// volume. The handle must be current and attached, Blocks must be positive and
// must not exceed the block count, and a run of that length must be free. An
// accepted allocation advances the generation.
func (a *ExtentBitmapAllocator) Allocate(handle VolumeHandle, blocks int) (ExtentReceipt, error) {
	return ExtentReceipt{}, errNotImplemented
}

// BeginAlloc prepares one allocation: it finds the lowest contiguous free run
// and records the volume generation it saw, without marking any block. The
// handle must be current and attached, Blocks must be positive and must not
// exceed the block count, a run must be free and at most MaxPending
// preparations may be open. Preparation does not advance the generation.
func (a *ExtentBitmapAllocator) BeginAlloc(handle VolumeHandle, blocks int) (AllocToken, error) {
	return AllocToken{}, errNotImplemented
}

// CommitAlloc applies one prepared allocation. The volume must still be
// attached at the generation the preparation saw and the prepared run must
// still be free; otherwise the commit is rejected with ErrAllocStale and the
// allocator is left untouched. An accepted commit advances the generation.
func (a *ExtentBitmapAllocator) CommitAlloc(token AllocToken) (ExtentReceipt, error) {
	return ExtentReceipt{}, errNotImplemented
}

// AbortAlloc drops one prepared allocation and releases its slot.
func (a *ExtentBitmapAllocator) AbortAlloc(token AllocToken) error {
	return errNotImplemented
}

// FreeThrough releases every extent of one volume that starts at or before
// Through, in ascending start order. The handle must be current and attached.
// A pass that releases at least one extent advances the generation.
func (a *ExtentBitmapAllocator) FreeThrough(handle VolumeHandle, through int) (FreeReceipt, error) {
	return FreeReceipt{}, errNotImplemented
}

// Compact drops detached volumes that hold no extent, oldest identifier first
// and at most CompactBudget per pass. A pass that drops at least one volume
// advances the generation.
func (a *ExtentBitmapAllocator) Compact() (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// Reset drops every volume, every extent, every block, every preparation and
// every counter, and returns the allocator to an empty state. The generation
// advances.
func (a *ExtentBitmapAllocator) Reset() error {
	return errNotImplemented
}

// Snapshot exports the whole allocator as opaque bytes. The payload carries the
// bounds, the bitmap, the ownership row, the volume generations and extents,
// and the counters.
func (a *ExtentBitmapAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole allocator state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A well-formed but
// inconsistent payload is rejected with the same error, so a restored allocator
// always has bitmap ownership that matches the volume list. Every rejected
// restore leaves the live allocator untouched.
func (a *ExtentBitmapAllocator) Restore(data []byte) error {
	return errNotImplemented
}

// usedLocked counts the allocated blocks. The caller holds a.mu.
func (a *ExtentBitmapAllocator) usedLocked() int {
	used := 0
	for _, owned := range a.bitmap {
		if owned {
			used++
		}
	}
	return used
}

// ownedBlocksLocked sums the extents recorded in the volume list. The caller
// holds a.mu.
func (a *ExtentBitmapAllocator) ownedBlocksLocked() int {
	total := 0
	for _, volume := range a.volumes {
		total += volume.blocks
	}
	return total
}

// extentCountLocked counts the extents recorded in the volume list. The caller
// holds a.mu.
func (a *ExtentBitmapAllocator) extentCountLocked() int {
	total := 0
	for _, volume := range a.volumes {
		total += len(volume.extents)
	}
	return total
}
