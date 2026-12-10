package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"io"
	"sort"
	"strconv"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the bad block remap table.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBlockOutOfRange = errors.New("block is outside the address space")
	ErrBlockAlreadyBad = errors.New("block is already marked bad")
	ErrBlockNotBad     = errors.New("block is not marked bad")
	ErrSpareOutOfRange = errors.New("spare block is outside the spare area")
	ErrSpareBusy       = errors.New("spare block already serves another block")
	ErrMappingLimit    = errors.New("remap table is full")
	ErrHandleLimit     = errors.New("too many mapping handles are outstanding")
	ErrAlreadyRemapped = errors.New("block already has a remap entry")
	ErrNotRemapped     = errors.New("block has no remap entry")
	ErrHandleMissing   = errors.New("mapping handle is not known")
	ErrHandleStale     = errors.New("mapping handle belongs to an older mapping epoch")
	ErrTableSealed     = errors.New("remap table is sealed")
	ErrWriteTooLarge   = errors.New("payload exceeds the write limit")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// RemapConfig bounds one bad block remap table.
type RemapConfig struct {
	BlockCount  int // logical blocks the table addresses, numbered from zero
	SpareCount  int // spare blocks reserved for remapping, numbered after BlockCount
	MaxMappings int // remap entries the table may hold
	MaxHandles  int // mapping handles that may be outstanding at once
	SealBudget  int // entries one seal pass may inspect
	MaxWriteLen int // bytes one write may carry
}

// MapHandle is one prepared mapping authority. It records the mapping epoch and
// the physical block that were current when the handle was captured.
type MapHandle struct {
	ID       string
	Block    uint64
	Physical uint64
	Epoch    uint64
}

// RemapEntry is one accepted remap of a logical block onto a spare block.
type RemapEntry struct {
	Block    uint64
	Spare    uint64
	Epoch    uint64
	Sequence uint64
}

// WriteReport is the outcome of one accepted write.
type WriteReport struct {
	Block      uint64
	Physical   uint64
	Bytes      int
	Raw        bool
	ViaHandle  bool
	Epoch      uint64
	Revision   uint64
	Generation uint64
}

// MarkBadReport is the outcome of one accepted bad block registration.
type MarkBadReport struct {
	Block      uint64
	Bad        int
	Mappings   int
	Epoch      uint64
	Revision   uint64
	Generation uint64
}

// RemapReport is the outcome of one accepted remap.
type RemapReport struct {
	Block      uint64
	Spare      uint64
	Mappings   int
	Epoch      uint64
	Revision   uint64
	Generation uint64
}

// SealReport is the outcome of one bounded seal pass.
type SealReport struct {
	Examined   int // entries inspected by this pass
	Verified   int // entries whose mapping agreed with the bad block list
	Pending    int // entries still waiting for a seal pass
	BudgetLeft int
	Sealed     bool
	Generation uint64
}

// RemapStats counts the activity of one remap table.
type RemapStats struct {
	Blocks     int
	Bad        int
	Mapped     int
	SpareFree  int
	Handles    int
	Writes     int64
	Bytes      int64
	Remaps     int64
	Seals      int64
	Rejected   int64
	Epoch      uint64
	Revision   uint64
	Generation uint64
}

// RemapParity reconciles the remap table, the bad block list, the spare
// allocation and the traversal order.
type RemapParity struct {
	Mappings   int
	Bad        int
	Spares     int
	Order      []uint64
	Covered    bool // every bad block has a remap entry
	Consistent bool
	Generation uint64
}

// blockSlot holds the bytes of one physical block plus the mapping epoch it was
// last written under.
type blockSlot struct {
	data  []byte
	epoch uint64
}

// BadBlockRemapTable arbitrates bad block registration, remap entries, the
// mapping epoch and every write path that reaches a physical block.
type BadBlockRemapTable struct {
	cfg RemapConfig

	mu             sync.Mutex
	generation     uint64
	revision       uint64
	epoch          uint64
	sequence       uint64
	handleSequence uint64
	slots          map[uint64]*blockSlot
	bad            map[uint64]bool
	mappings       map[uint64]*RemapEntry
	spares         map[uint64]uint64 // spare block -> owning logical block
	handles        map[string]MapHandle
	sealed         bool
	sealQueue      []uint64 // remapped logical blocks in registration order
	sealCursor     int
	stats          RemapStats
}

// NewBadBlockRemapTable builds an empty, usable table with the given bounds.
// The table starts at generation 1, mapping epoch 1 and revision 0, with every
// configured spare block free.
func NewBadBlockRemapTable(cfg RemapConfig) *BadBlockRemapTable {
	queueCapacity := cfg.MaxMappings
	if queueCapacity < 16 {
		queueCapacity = 16
	}
	if queueCapacity > 4096 {
		queueCapacity = 4096
	}
	return &BadBlockRemapTable{
		cfg:        cfg,
		generation: 1,
		epoch:      1,
		slots:      make(map[uint64]*blockSlot),
		bad:        make(map[uint64]bool),
		mappings:   make(map[uint64]*RemapEntry),
		spares:     make(map[uint64]uint64),
		handles:    make(map[string]MapHandle),
		sealQueue:  make([]uint64, 0, queueCapacity),
		stats:      RemapStats{Epoch: 1, Generation: 1},
	}
}

// Config returns the bounds the table was built with.
func (t *BadBlockRemapTable) Config() RemapConfig {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cfg
}

// Generation reports the configuration generation of the table.
func (t *BadBlockRemapTable) Generation() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.generation
}

// Epoch reports the current mapping epoch. The epoch advances on every accepted
// bad block registration and every accepted remap, and never moves backwards.
func (t *BadBlockRemapTable) Epoch() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.epoch
}

// Revision reports the current revision, which advances on every accepted
// write, registration and remap.
func (t *BadBlockRemapTable) Revision() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.revision
}

// Sealed reports whether a complete seal pass has frozen the mapping table.
func (t *BadBlockRemapTable) Sealed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sealed
}

// Stats returns the counters of the table.
func (t *BadBlockRemapTable) Stats() RemapStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refreshCountsLocked()
	return t.stats
}

// Blocks reports how many physical blocks currently hold bytes.
func (t *BadBlockRemapTable) Blocks() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.slots)
}

// BadBlocks reports every registered bad block in ascending block order.
func (t *BadBlockRemapTable) BadBlocks() []uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	blocks := make([]uint64, 0, len(t.bad))
	for block := range t.bad {
		blocks = append(blocks, block)
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i] < blocks[j] })
	return blocks
}

// RemapOf reports the remap entry of one logical block. The entry is a copy.
func (t *BadBlockRemapTable) RemapOf(block uint64) (RemapEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.mappings[block]
	if !ok {
		return RemapEntry{}, false
	}
	return *entry, true
}

// RemapView reports every remap entry in ascending logical block order. The
// slice and the entries it holds belong to the caller and never alias the
// table.
func (t *BadBlockRemapTable) RemapView() []RemapEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	view := make([]RemapEntry, 0, len(t.mappings))
	for _, entry := range t.mappings {
		view = append(view, *entry)
	}
	sort.Slice(view, func(i, j int) bool { return view[i].Block < view[j].Block })
	return view
}

// MapOrder reports the logical blocks that carry a remap entry, in ascending
// block order.
func (t *BadBlockRemapTable) MapOrder() []uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	order := make([]uint64, 0, len(t.mappings))
	for block := range t.mappings {
		order = append(order, block)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	return order
}

// Read returns the bytes visible at one logical block. A remapped block reads
// the spare block its entry points at.
func (t *BadBlockRemapTable) Read(block uint64) ([]byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if block >= uint64(t.cfg.BlockCount) {
		return nil, false
	}
	physical := t.resolvePhysicalLocked(block)
	slot, ok := t.slots[physical]
	if !ok {
		return nil, false
	}
	data := make([]byte, len(slot.data))
	copy(data, slot.data)
	return data, true
}

func (t *BadBlockRemapTable) resolvePhysicalLocked(block uint64) uint64 {
	if entry, ok := t.mappings[block]; ok {
		return entry.Spare
	}
	return block
}

func (t *BadBlockRemapTable) rejectLocked(err error) error {
	t.stats.Rejected++
	return err
}

func (t *BadBlockRemapTable) refreshCountsLocked() {
	t.stats.Blocks = len(t.slots)
	t.stats.Bad = len(t.bad)
	t.stats.Mapped = len(t.mappings)
	t.stats.SpareFree = t.cfg.SpareCount - len(t.spares)
	t.stats.Handles = len(t.handles)
	t.stats.Epoch = t.epoch
	t.stats.Revision = t.revision
	t.stats.Generation = t.generation
}

func validConfig(cfg RemapConfig) bool {
	return cfg.BlockCount > 0 && cfg.SpareCount > 0 && cfg.MaxMappings > 0 &&
		cfg.MaxHandles > 0 && cfg.SealBudget > 0 && cfg.MaxWriteLen > 0
}

// Configure replaces the bounds without touching blocks, bad registrations,
// remap entries or the mapping epoch. Every bound must be positive and the
// write limit must not shrink below one byte. A successful configuration
// advances the generation.
func (t *BadBlockRemapTable) Configure(cfg RemapConfig) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validConfig(cfg) {
		return t.rejectLocked(ErrInvalidArgument)
	}
	t.cfg = cfg
	t.generation++
	t.refreshCountsLocked()
	return nil
}

// Write stores data at one logical block. The block must lie inside the address
// space, the payload must not be empty and must not exceed the write limit. The
// bytes land on the physical block the remap table currently resolves for the
// logical block. An accepted write advances the revision.
func (t *BadBlockRemapTable) Write(block uint64, data []byte) (WriteReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writeLocked(block, data, false, false)
}

// WriteRaw is the direct write entry. It takes the same bounds as Write and
// resolves the remap table exactly like Write: a direct write to a remapped
// block lands on the spare block and replaces the bytes a cached or ordinary
// read sees. An accepted write advances the revision.
func (t *BadBlockRemapTable) WriteRaw(block uint64, data []byte) (WriteReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writeLocked(block, data, true, false)
}

func (t *BadBlockRemapTable) validateWriteLocked(block uint64, data []byte) error {
	if block >= uint64(t.cfg.BlockCount) {
		return t.rejectLocked(ErrBlockOutOfRange)
	}
	if len(data) == 0 {
		return t.rejectLocked(ErrInvalidArgument)
	}
	if len(data) > t.cfg.MaxWriteLen {
		return t.rejectLocked(ErrWriteTooLarge)
	}
	return nil
}

func (t *BadBlockRemapTable) writeLocked(block uint64, data []byte, raw, viaHandle bool) (WriteReport, error) {
	if err := t.validateWriteLocked(block, data); err != nil {
		return WriteReport{}, err
	}
	physical := t.resolvePhysicalLocked(block)
	stored := make([]byte, len(data))
	copy(stored, data)
	t.slots[physical] = &blockSlot{data: stored, epoch: t.epoch}
	t.revision++
	t.stats.Writes++
	t.stats.Bytes += int64(len(data))
	t.refreshCountsLocked()
	return WriteReport{
		Block:      block,
		Physical:   physical,
		Bytes:      len(data),
		Raw:        raw,
		ViaHandle:  viaHandle,
		Epoch:      t.epoch,
		Revision:   t.revision,
		Generation: t.generation,
	}, nil
}

// CaptureHandle records a two-phase write authority for one logical block. The
// handle carries the physical block and the mapping epoch that are current at
// capture time. More than the configured number of handles may not be
// outstanding at once, and a sealed table refuses new handles.
func (t *BadBlockRemapTable) CaptureHandle(block uint64) (MapHandle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sealed {
		return MapHandle{}, t.rejectLocked(ErrTableSealed)
	}
	if block >= uint64(t.cfg.BlockCount) {
		return MapHandle{}, t.rejectLocked(ErrBlockOutOfRange)
	}
	if len(t.handles) >= t.cfg.MaxHandles {
		return MapHandle{}, t.rejectLocked(ErrHandleLimit)
	}
	t.handleSequence++
	handle := MapHandle{
		ID:       "map-" + strconv.FormatUint(t.handleSequence, 10),
		Block:    block,
		Physical: t.resolvePhysicalLocked(block),
		Epoch:    t.epoch,
	}
	t.handles[handle.ID] = handle
	t.refreshCountsLocked()
	return handle, nil
}

// WriteThrough commits the bytes of one captured handle. The handle must still
// be outstanding, must still carry the current mapping epoch of its block and
// must still resolve to the physical block recorded at capture time; otherwise
// the write is rejected and nothing changes. An accepted commit consumes the
// handle and advances the revision.
func (t *BadBlockRemapTable) WriteThrough(h MapHandle, data []byte) (WriteReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	stored, ok := t.handles[h.ID]
	if !ok {
		return WriteReport{}, t.rejectLocked(ErrHandleMissing)
	}
	if h.Block != stored.Block || h.Physical != stored.Physical || h.Epoch != stored.Epoch {
		return WriteReport{}, t.rejectLocked(ErrHandleStale)
	}
	if stored.Epoch != t.epoch || t.resolvePhysicalLocked(stored.Block) != stored.Physical {
		return WriteReport{}, t.rejectLocked(ErrHandleStale)
	}
	if err := t.validateWriteLocked(stored.Block, data); err != nil {
		return WriteReport{}, err
	}
	physical := t.resolvePhysicalLocked(stored.Block)
	storedData := make([]byte, len(data))
	copy(storedData, data)
	t.slots[physical] = &blockSlot{data: storedData, epoch: t.epoch}
	delete(t.handles, h.ID)
	t.revision++
	t.stats.Writes++
	t.stats.Bytes += int64(len(data))
	t.refreshCountsLocked()
	return WriteReport{
		Block:      stored.Block,
		Physical:   physical,
		Bytes:      len(data),
		ViaHandle:  true,
		Epoch:      t.epoch,
		Revision:   t.revision,
		Generation: t.generation,
	}, nil
}

// ReleaseHandle drops one outstanding handle. Releasing a handle that is not
// outstanding is rejected.
func (t *BadBlockRemapTable) ReleaseHandle(h MapHandle) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.handles[h.ID]; !ok {
		return t.rejectLocked(ErrHandleMissing)
	}
	delete(t.handles, h.ID)
	t.refreshCountsLocked()
	return nil
}

// MarkBad registers one logical block as bad and advances the mapping epoch.
// The block must lie inside the address space and must not already be bad. The
// registration does not create a remap entry by itself.
func (t *BadBlockRemapTable) MarkBad(block uint64) (MarkBadReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sealed {
		return MarkBadReport{}, t.rejectLocked(ErrTableSealed)
	}
	if block >= uint64(t.cfg.BlockCount) {
		return MarkBadReport{}, t.rejectLocked(ErrBlockOutOfRange)
	}
	if t.bad[block] {
		return MarkBadReport{}, t.rejectLocked(ErrBlockAlreadyBad)
	}
	t.bad[block] = true
	t.epoch++
	t.revision++
	t.refreshCountsLocked()
	return MarkBadReport{
		Block:      block,
		Bad:        len(t.bad),
		Mappings:   len(t.mappings),
		Epoch:      t.epoch,
		Revision:   t.revision,
		Generation: t.generation,
	}, nil
}

// Remap points one bad logical block at a spare block. The block must be bad
// and must not already be remapped, the spare must lie inside the spare area
// and must not already serve another block, and the table must have room for
// one more entry. An accepted remap advances the mapping epoch and moves the
// visible bytes of the block to the spare.
func (t *BadBlockRemapTable) Remap(block, spare uint64) (RemapReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sealed {
		return RemapReport{}, t.rejectLocked(ErrTableSealed)
	}
	if block >= uint64(t.cfg.BlockCount) {
		return RemapReport{}, t.rejectLocked(ErrBlockOutOfRange)
	}
	if !t.bad[block] {
		return RemapReport{}, t.rejectLocked(ErrBlockNotBad)
	}
	if _, ok := t.mappings[block]; ok {
		return RemapReport{}, t.rejectLocked(ErrAlreadyRemapped)
	}
	spareEnd := uint64(t.cfg.BlockCount) + uint64(t.cfg.SpareCount)
	if spare < uint64(t.cfg.BlockCount) || spare >= spareEnd {
		return RemapReport{}, t.rejectLocked(ErrSpareOutOfRange)
	}
	if _, ok := t.spares[spare]; ok {
		return RemapReport{}, t.rejectLocked(ErrSpareBusy)
	}
	if len(t.mappings) >= t.cfg.MaxMappings {
		return RemapReport{}, t.rejectLocked(ErrMappingLimit)
	}

	t.epoch++
	t.sequence++
	entry := &RemapEntry{
		Block:    block,
		Spare:    spare,
		Epoch:    t.epoch,
		Sequence: t.sequence,
	}
	t.mappings[block] = entry
	t.spares[spare] = block
	if source, ok := t.slots[block]; ok {
		t.slots[spare] = &blockSlot{data: source.data, epoch: t.epoch}
		delete(t.slots, block)
	} else {
		delete(t.slots, spare)
	}
	t.sealQueue = append(t.sealQueue, block)
	t.revision++
	t.stats.Remaps++
	t.refreshCountsLocked()
	return RemapReport{
		Block:      block,
		Spare:      spare,
		Mappings:   len(t.mappings),
		Epoch:      t.epoch,
		Revision:   t.revision,
		Generation: t.generation,
	}, nil
}

// Seal inspects at most SealBudget remap entries, oldest registration first,
// and verifies that each entry still names a bad block and a reserved spare.
// A pass that leaves entries uninspected changes neither the generation nor the
// sealed flag. The pass that inspects the last pending entry seals the table,
// advances the generation and refuses further bad registrations and remaps.
func (t *BadBlockRemapTable) Seal() (SealReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sealed {
		return SealReport{
			Pending:    0,
			BudgetLeft: t.cfg.SealBudget,
			Sealed:     true,
			Generation: t.generation,
		}, nil
	}

	remaining := len(t.sealQueue) - t.sealCursor
	examined := t.cfg.SealBudget
	if examined > maxSealExamination {
		examined = maxSealExamination
	}
	if examined > remaining {
		examined = remaining
	}
	verified := 0
	for index := 0; index < examined; index++ {
		block := t.sealQueue[t.sealCursor+index]
		entry, ok := t.mappings[block]
		if !ok {
			continue
		}
		if t.bad[block] && t.spares[entry.Spare] == block {
			verified++
		}
	}
	t.sealCursor += examined
	pending := len(t.sealQueue) - t.sealCursor
	budgetLeft := t.cfg.SealBudget - examined
	if pending == 0 {
		t.sealed = true
		t.generation++
		t.stats.Seals++
	}
	t.refreshCountsLocked()
	return SealReport{
		Examined:   examined,
		Verified:   verified,
		Pending:    pending,
		BudgetLeft: budgetLeft,
		Sealed:     t.sealed,
		Generation: t.generation,
	}, nil
}

// Parity reconciles the remap table, the bad block list, the spare allocation
// and the traversal order, and reports whether they agree.
func (t *BadBlockRemapTable) Parity() (RemapParity, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	order := make([]uint64, 0, len(t.mappings))
	for block := range t.mappings {
		order = append(order, block)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })

	consistent := len(t.spares) == len(t.mappings)
	covered := true
	for block := range t.bad {
		if _, ok := t.mappings[block]; !ok {
			covered = false
		}
	}
	spareEnd := uint64(t.cfg.BlockCount) + uint64(t.cfg.SpareCount)
	for block, entry := range t.mappings {
		if !t.bad[block] || entry.Block != block ||
			entry.Spare < uint64(t.cfg.BlockCount) || entry.Spare >= spareEnd ||
			t.spares[entry.Spare] != block {
			consistent = false
		}
	}
	if len(t.spares) != len(t.mappings) {
		consistent = false
	}
	return RemapParity{
		Mappings:   len(t.mappings),
		Bad:        len(t.bad),
		Spares:     len(t.spares),
		Order:      order,
		Covered:    covered,
		Consistent: consistent,
		Generation: t.generation,
	}, nil
}

// Snapshot exports the whole table as opaque bytes.
func (t *BadBlockRemapTable) Snapshot() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refreshCountsLocked()

	state := snapshotState{
		Config:         t.cfg,
		Generation:     t.generation,
		Revision:       t.revision,
		Epoch:          t.epoch,
		Sequence:       t.sequence,
		HandleSequence: t.handleSequence,
		Sealed:         t.sealed,
		SealCursor:     t.sealCursor,
		Stats:          t.stats,
	}

	state.Slots = make([]snapshotSlot, 0, len(t.slots))
	for physical, slot := range t.slots {
		data := make([]byte, len(slot.data))
		copy(data, slot.data)
		state.Slots = append(state.Slots, snapshotSlot{
			Physical: physical,
			Data:     data,
			Epoch:    slot.epoch,
		})
	}
	sort.Slice(state.Slots, func(i, j int) bool { return state.Slots[i].Physical < state.Slots[j].Physical })

	state.Bad = make([]uint64, 0, len(t.bad))
	for block := range t.bad {
		state.Bad = append(state.Bad, block)
	}
	sort.Slice(state.Bad, func(i, j int) bool { return state.Bad[i] < state.Bad[j] })

	state.Mappings = make([]RemapEntry, 0, len(t.mappings))
	for _, entry := range t.mappings {
		state.Mappings = append(state.Mappings, *entry)
	}
	sort.Slice(state.Mappings, func(i, j int) bool {
		if state.Mappings[i].Sequence != state.Mappings[j].Sequence {
			return state.Mappings[i].Sequence < state.Mappings[j].Sequence
		}
		return state.Mappings[i].Block < state.Mappings[j].Block
	})

	state.Handles = make([]MapHandle, 0, len(t.handles))
	for _, handle := range t.handles {
		state.Handles = append(state.Handles, handle)
	}
	sort.Slice(state.Handles, func(i, j int) bool { return state.Handles[i].ID < state.Handles[j].ID })

	body, err := encodeSnapshot(state)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(body)
	const headerLen = 52
	payload := make([]byte, headerLen+len(body))
	copy(payload[:8], snapshotMagic[:])
	binary.BigEndian.PutUint32(payload[8:12], snapshotVersion)
	binary.BigEndian.PutUint64(payload[12:20], uint64(len(body)))
	copy(payload[20:52], digest[:])
	copy(payload[headerLen:], body)
	return payload, nil
}

// Restore replaces the whole table state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// restored mapping epoch and the sealed flag never move backwards.
func (t *BadBlockRemapTable) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.rejectLocked(ErrBadSnapshot)
	}
	if err := validateSnapshot(&state); err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.rejectLocked(ErrBadSnapshot)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	generation := state.Generation
	if generation < t.generation {
		generation = t.generation
	}
	epoch := state.Epoch
	if epoch < t.epoch {
		epoch = t.epoch
	}
	sealed := state.Sealed || t.sealed

	slots := make(map[uint64]*blockSlot, len(state.Slots))
	for _, item := range state.Slots {
		data := make([]byte, len(item.Data))
		copy(data, item.Data)
		slots[item.Physical] = &blockSlot{data: data, epoch: item.Epoch}
	}
	bad := make(map[uint64]bool, len(state.Bad))
	for _, block := range state.Bad {
		bad[block] = true
	}
	mappings := make(map[uint64]*RemapEntry, len(state.Mappings))
	spares := make(map[uint64]uint64, len(state.Mappings))
	queue := make([]uint64, 0, len(state.Mappings))
	for _, item := range state.Mappings {
		entry := item
		mappings[entry.Block] = &entry
		spares[entry.Spare] = entry.Block
		queue = append(queue, entry.Block)
	}
	handles := make(map[string]MapHandle, len(state.Handles))
	for _, handle := range state.Handles {
		handles[handle.ID] = handle
	}

	cursor := state.SealCursor
	if sealed && !state.Sealed {
		cursor = len(queue)
	}
	t.cfg = state.Config
	t.generation = generation
	t.revision = state.Revision
	t.epoch = epoch
	t.sequence = state.Sequence
	t.handleSequence = state.HandleSequence
	t.slots = slots
	t.bad = bad
	t.mappings = mappings
	t.spares = spares
	t.handles = handles
	t.sealed = sealed
	t.sealQueue = queue
	t.sealCursor = cursor
	t.stats = state.Stats
	if t.sealed && !state.Sealed && t.stats.Seals == 0 {
		t.stats.Seals = 1
	}
	t.refreshCountsLocked()
	return nil
}

const snapshotVersion uint32 = 1

const maxSealExamination = 32

var snapshotMagic = [8]byte{'B', 'B', 'R', 'T', 'S', 'N', 'P', '1'}

type snapshotSlot struct {
	Physical uint64
	Data     []byte
	Epoch    uint64
}

type snapshotState struct {
	Config         RemapConfig
	Generation     uint64
	Revision       uint64
	Epoch          uint64
	Sequence       uint64
	HandleSequence uint64
	Sealed         bool
	SealCursor     int
	Stats          RemapStats
	Slots          []snapshotSlot
	Bad            []uint64
	Mappings       []RemapEntry
	Handles        []MapHandle
}

func encodeSnapshot(state snapshotState) ([]byte, error) {
	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(state); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	const headerLen = 52
	if len(data) < headerLen || !bytes.Equal(data[:8], snapshotMagic[:]) ||
		binary.BigEndian.Uint32(data[8:12]) != snapshotVersion {
		return snapshotState{}, ErrBadSnapshot
	}
	bodyLen := binary.BigEndian.Uint64(data[12:20])
	if bodyLen != uint64(len(data)-headerLen) {
		return snapshotState{}, ErrBadSnapshot
	}
	digest := sha256.Sum256(data[headerLen:])
	if !bytes.Equal(data[20:52], digest[:]) {
		return snapshotState{}, ErrBadSnapshot
	}
	var state snapshotState
	decoder := gob.NewDecoder(bytes.NewReader(data[headerLen:]))
	if err := decoder.Decode(&state); err != nil {
		return snapshotState{}, ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return snapshotState{}, ErrBadSnapshot
	}
	return state, nil
}

func validateSnapshot(state *snapshotState) error {
	if !validConfig(state.Config) || state.Generation == 0 || state.Epoch == 0 || state.SealCursor < 0 {
		return ErrBadSnapshot
	}
	if state.SealCursor > len(state.Mappings) {
		return ErrBadSnapshot
	}
	slots := make(map[uint64]bool, len(state.Slots))
	for _, slot := range state.Slots {
		if slots[slot.Physical] {
			return ErrBadSnapshot
		}
		slots[slot.Physical] = true
	}
	bad := make(map[uint64]bool, len(state.Bad))
	for _, block := range state.Bad {
		if bad[block] {
			return ErrBadSnapshot
		}
		bad[block] = true
	}
	blocks := make(map[uint64]bool, len(state.Mappings))
	spares := make(map[uint64]bool, len(state.Mappings))
	sequences := make(map[uint64]bool, len(state.Mappings))
	for _, entry := range state.Mappings {
		if blocks[entry.Block] || spares[entry.Spare] || sequences[entry.Sequence] || entry.Sequence == 0 || !bad[entry.Block] {
			return ErrBadSnapshot
		}
		blocks[entry.Block] = true
		spares[entry.Spare] = true
		sequences[entry.Sequence] = true
		if entry.Sequence > state.Sequence {
			state.Sequence = entry.Sequence
		}
	}
	handles := make(map[string]bool, len(state.Handles))
	for _, handle := range state.Handles {
		if handle.ID == "" || handles[handle.ID] {
			return ErrBadSnapshot
		}
		handles[handle.ID] = true
	}
	return nil
}
