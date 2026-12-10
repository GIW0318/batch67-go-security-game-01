package task

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the fenced file store.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrOffsetOutOfRange = errors.New("offset is outside the file")
	ErrLengthOutOfRange = errors.New("range crosses the end of the file")
	ErrTokenMissing     = errors.New("write token is not known")
	ErrTokenExists      = errors.New("write token was already prepared")
	ErrTokenStale       = errors.New("write token no longer owns its range")
	ErrFenceCrossed     = errors.New("write crosses the truncation fence")
	ErrBlockBudget      = errors.New("block budget exhausted")
	ErrInflightBudget   = errors.New("in-flight write budget exhausted")
	ErrFileClosed       = errors.New("file is closed")
	ErrChecksumMismatch = errors.New("checksum mismatch")
	ErrBadSnapshot      = errors.New("malformed snapshot")
	ErrSyncPending      = errors.New("sync is blocked by uncommitted prepared writes")
)

// States reported by State.
const (
	FileOpen   = "open"
	FileClosed = "closed"
)

const (
	maxSweepExaminedPerRound = 32
	snapshotMagic            = "GSB-FTF-SNAPSHOT-V1\n"
	maxInt                   = int(^uint(0) >> 1)
)

// FileConfig bounds one fenced file store.
type FileConfig struct {
	BlockSize   int64 // allocation unit in bytes
	MaxBlocks   int   // blocks the file may hold at once
	MaxFileSize int64 // largest length the file may reach
	MaxInflight int   // writes that may be prepared at once
	SweepBudget int   // blocks one reclaim pass may inspect
}

// WriteToken identifies one prepared two-phase write.
type WriteToken struct {
	ID     string
	Offset int64
	Length int
}

// WriteReceipt is the outcome of one accepted write.
type WriteReceipt struct {
	TokenID    string
	Offset     int64
	Length     int
	Blocks     int
	Fence      uint64
	Generation uint64
}

// TruncateReport is the outcome of one accepted truncation.
type TruncateReport struct {
	Previous   int64
	Current    int64
	Released   int
	Fence      uint64
	Generation uint64
}

// SweepReport is the outcome of one bounded reclaim pass.
type SweepReport struct {
	Examined   int
	Released   int
	Bytes      int64
	BudgetLeft int
	Fence      uint64
}

// FileStats counts the activity of one file store.
type FileStats struct {
	Length       int64
	Blocks       int
	Free         int
	Pending      int
	Writes       int64
	BytesWritten int64
	Truncates    int64
	Sweeps       int64
	Reclaimed    int64
	Rejected     int64
	Fence        uint64
	Generation   uint64
}

// IntegrityReport compares the file length with the block map and counters.
type IntegrityReport struct {
	Length     int64
	Blocks     int
	Expected   int
	Free       int
	Pending    int
	Consistent bool
	Generation uint64
}

// blockRef is one allocated block plus the fence epoch under which it was
// handed out. Data is a sparse high-water prefix: bytes beyond len(Data) are
// zero. This keeps small writes from paying for a whole allocation unit.
type blockRef struct {
	offset int64
	data   []byte
	fence  uint64
}

func compactBlockData(ref *blockRef) {
	data := ref.data
	last := len(data) - 1
	for last >= 0 && data[last] == 0 {
		last--
	}
	if last < 0 {
		ref.data = nil
		return
	}
	if last+1 == len(data) {
		return
	}
	compact := make([]byte, last+1)
	copy(compact, data[:last+1])
	ref.data = compact
}

// pendingWrite is one prepared two-phase write and the blocks its range needs.
type pendingWrite struct {
	token    WriteToken
	data     []byte
	fence    uint64
	blocks   []int
	stale    bool
	staleErr error
}

type reclaimItem struct {
	block int
	fence uint64
}

type snapshotBlock struct {
	Index  int    `json:"index"`
	Offset int64  `json:"offset"`
	Fence  uint64 `json:"fence"`
	Data   []byte `json:"data"`
}

type snapshotReclaim struct {
	Block int    `json:"block"`
	Fence uint64 `json:"fence"`
}

type snapshotPending struct {
	Token      WriteToken `json:"token"`
	Fence      uint64     `json:"fence"`
	Data       []byte     `json:"data"`
	Blocks     []int      `json:"blocks"`
	Stale      bool       `json:"stale"`
	StaleFence bool       `json:"stale_fence,omitempty"`
}

type snapshotFile struct {
	Magic      string            `json:"magic"`
	Config     FileConfig        `json:"config"`
	State      string            `json:"state"`
	Generation uint64            `json:"generation"`
	Fence      uint64            `json:"fence"`
	Length     int64             `json:"length"`
	NextToken  uint64            `json:"next_token"`
	Stats      FileStats         `json:"stats"`
	Blocks     []snapshotBlock   `json:"blocks"`
	Free       []int             `json:"free"`
	Reclaim    []snapshotReclaim `json:"reclaim"`
	Pending    []snapshotPending `json:"pending"`
}

// FencedFile is a length-fenced block file. It keeps one block map, one
// truncation fence, one generation counter and the writes that were prepared
// but not committed yet.
type FencedFile struct {
	cfg FileConfig

	mu         sync.Mutex
	state      string
	generation uint64
	fence      uint64
	length     int64
	blocks     map[int]*blockRef
	free       []int
	freeIndex  map[int]int
	reclaim    *list.List
	queueIndex map[int]*list.Element
	pending    map[string]*pendingWrite
	nextToken  uint64
	stats      FileStats
}

// NewFencedFile builds an empty, open file with the given bounds. The file
// starts at length 0, fence 1, generation 1 and with every configured block
// available for allocation.
func NewFencedFile(cfg FileConfig) *FencedFile {
	f := &FencedFile{
		cfg:        cfg,
		state:      FileOpen,
		generation: 1,
		fence:      1,
		blocks:     make(map[int]*blockRef),
		freeIndex:  make(map[int]int),
		reclaim:    list.New(),
		queueIndex: make(map[int]*list.Element),
		pending:    make(map[string]*pendingWrite),
		stats:      FileStats{Fence: 1, Generation: 1},
	}
	if cfg.MaxBlocks > 0 {
		f.free = make([]int, 0, cfg.MaxBlocks)
		for block := 0; block < cfg.MaxBlocks; block++ {
			f.freeIndex[block] = len(f.free)
			f.free = append(f.free, block)
		}
		f.stats.Free = cfg.MaxBlocks
	}
	return f
}

// Config returns the bounds the file was built with.
func (f *FencedFile) Config() FileConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}

// State reports whether the file is open or closed.
func (f *FencedFile) State() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

// Length reports the current file length in bytes.
func (f *FencedFile) Length() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.length
}

// BlockCount reports the number of blocks the file currently holds.
func (f *FencedFile) BlockCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.blocks)
}

// FreeBlocks reports how many configured blocks are not allocated.
func (f *FencedFile) FreeBlocks() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.free)
}

// PendingWrites reports how many two-phase writes are prepared but not
// committed.
func (f *FencedFile) PendingWrites() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pending)
}

// Fence reports the current truncation fence. The fence advances on every
// accepted truncation and on every reclaim pass that releases a block.
func (f *FencedFile) Fence() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fence
}

// Generation reports the current count generation.
func (f *FencedFile) Generation() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation
}

// Stats returns the counters of the store.
func (f *FencedFile) Stats() FileStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
}

func configValid(cfg FileConfig) bool {
	return cfg.BlockSize > 0 &&
		cfg.MaxBlocks > 0 &&
		cfg.MaxFileSize > 0 &&
		cfg.MaxInflight > 0 &&
		cfg.SweepBudget > 0 &&
		cfg.BlockSize <= cfg.MaxFileSize
}

func (f *FencedFile) rejectLocked(err error) error {
	f.stats.Rejected++
	return err
}

func (f *FencedFile) ensureOpenLocked() error {
	if f.state != FileOpen {
		return ErrFileClosed
	}
	return nil
}

func (f *FencedFile) refreshStatsLocked() {
	f.stats.Length = f.length
	f.stats.Blocks = len(f.blocks)
	f.stats.Free = len(f.free)
	f.stats.Pending = len(f.pending)
	f.stats.Fence = f.fence
	f.stats.Generation = f.generation
}

func (f *FencedFile) addFreeLocked(block int) {
	if _, exists := f.freeIndex[block]; exists {
		return
	}
	f.freeIndex[block] = len(f.free)
	f.free = append(f.free, block)
}

func (f *FencedFile) removeFreeLocked(block int) {
	position, exists := f.freeIndex[block]
	if !exists {
		return
	}
	last := len(f.free) - 1
	if position != last {
		moved := f.free[last]
		f.free[position] = moved
		f.freeIndex[moved] = position
	}
	f.free = f.free[:last]
	delete(f.freeIndex, block)
}

func (f *FencedFile) enqueueReclaimLocked(block int, fence uint64) {
	if _, exists := f.queueIndex[block]; exists {
		return
	}
	element := f.reclaim.PushBack(&reclaimItem{block: block, fence: fence})
	f.queueIndex[block] = element
}

func (f *FencedFile) cancelReclaimLocked(block int) {
	element, exists := f.queueIndex[block]
	if !exists {
		return
	}
	f.reclaim.Remove(element)
	delete(f.queueIndex, block)
}

func (f *FencedFile) isQueuedLocked(block int) bool {
	_, exists := f.queueIndex[block]
	return exists
}

func writeEnd(offset int64, data []byte) (int64, error) {
	dataLength := int64(len(data))
	if offset < 0 || dataLength < 0 || offset > int64(maxInt)-dataLength {
		return 0, ErrInvalidArgument
	}
	return offset + dataLength, nil
}

func blockSpanLocked(blockSize, offset, end int64) (int, int, error) {
	if blockSize <= 0 || offset < 0 || end <= offset {
		return 0, 0, ErrInvalidArgument
	}
	first := offset / blockSize
	last := (end - 1) / blockSize
	if first > int64(maxInt) || last > int64(maxInt) {
		return 0, 0, ErrInvalidArgument
	}
	return int(first), int(last), nil
}

func (f *FencedFile) validateDirectWriteLocked(offset int64, data []byte) (int64, int, int, error) {
	if err := f.ensureOpenLocked(); err != nil {
		return 0, 0, 0, err
	}
	if offset < 0 || len(data) == 0 {
		return 0, 0, 0, ErrInvalidArgument
	}
	end, err := writeEnd(offset, data)
	if err != nil {
		return 0, 0, 0, err
	}
	if !configValid(f.cfg) {
		return 0, 0, 0, ErrInvalidArgument
	}
	if offset > f.length {
		return 0, 0, 0, ErrOffsetOutOfRange
	}
	if end > f.cfg.MaxFileSize {
		return 0, 0, 0, ErrLengthOutOfRange
	}
	first, last, err := blockSpanLocked(f.cfg.BlockSize, offset, end)
	if err != nil {
		return 0, 0, 0, err
	}
	if last >= f.cfg.MaxBlocks {
		return 0, 0, 0, ErrBlockBudget
	}
	missing := 0
	for block := first; block <= last; block++ {
		if _, allocated := f.blocks[block]; !allocated {
			missing++
		}
	}
	if len(f.blocks)+missing > f.cfg.MaxBlocks {
		return 0, 0, 0, ErrBlockBudget
	}
	return end, first, last, nil
}

func (f *FencedFile) validateBeginWriteLocked(offset int64, data []byte) (int64, int, int, error) {
	if err := f.ensureOpenLocked(); err != nil {
		return 0, 0, 0, err
	}
	if offset < 0 || len(data) == 0 {
		return 0, 0, 0, ErrInvalidArgument
	}
	if !configValid(f.cfg) {
		return 0, 0, 0, ErrInvalidArgument
	}
	if len(f.pending) >= f.cfg.MaxInflight {
		return 0, 0, 0, ErrInflightBudget
	}
	end, err := writeEnd(offset, data)
	if err != nil {
		return 0, 0, 0, err
	}

	// Prepared ranges are part of the same address fact. A later prepare may
	// be adjacent to a range that is already reserved but not yet committed.
	admissionLimit := f.length
	for _, pending := range f.pending {
		if pending.stale {
			continue
		}
		pendingEnd := pending.token.Offset + int64(pending.token.Length)
		if pendingEnd > admissionLimit {
			admissionLimit = pendingEnd
		}
	}
	if offset > admissionLimit {
		return 0, 0, 0, ErrOffsetOutOfRange
	}
	if end > f.cfg.MaxFileSize {
		return 0, 0, 0, ErrLengthOutOfRange
	}

	first, last, err := blockSpanLocked(f.cfg.BlockSize, offset, end)
	if err != nil {
		return 0, 0, 0, err
	}
	if last >= f.cfg.MaxBlocks {
		return 0, 0, 0, ErrBlockBudget
	}

	plannedBlocks := make(map[int]struct{}, len(f.blocks)+len(f.pending)*2+(last-first+1))
	for block := range f.blocks {
		plannedBlocks[block] = struct{}{}
	}
	for _, pending := range f.pending {
		if pending.stale {
			continue
		}
		for _, block := range pending.blocks {
			plannedBlocks[block] = struct{}{}
		}
	}
	for block := first; block <= last; block++ {
		plannedBlocks[block] = struct{}{}
	}
	if len(plannedBlocks) > f.cfg.MaxBlocks {
		return 0, 0, 0, ErrBlockBudget
	}
	return end, first, last, nil
}

func (f *FencedFile) validateCommitLocked(pending *pendingWrite) error {
	if !configValid(f.cfg) {
		return ErrInvalidArgument
	}
	token := pending.token
	if token.Offset < 0 || token.Length <= 0 || len(pending.data) != token.Length {
		return ErrTokenStale
	}
	end := token.Offset + int64(token.Length)
	if end > f.cfg.MaxFileSize {
		return ErrLengthOutOfRange
	}
	first, last, err := blockSpanLocked(f.cfg.BlockSize, token.Offset, end)
	if err != nil {
		return err
	}
	if last >= f.cfg.MaxBlocks {
		return ErrBlockBudget
	}
	missing := 0
	for block := first; block <= last; block++ {
		if _, allocated := f.blocks[block]; !allocated {
			missing++
		}
	}
	if len(f.blocks)+missing > f.cfg.MaxBlocks {
		return ErrBlockBudget
	}
	return nil
}

// applyRangeLocked copies a contiguous range into the logical block map. It
// allocates only missing block records and releases any stale reclaim queue
// membership for a block that is being owned by a new write.
func (f *FencedFile) applyRangeLocked(offset int64, data []byte) int {
	end := offset + int64(len(data))
	first, last, _ := blockSpanLocked(f.cfg.BlockSize, offset, end)
	blockSize := f.cfg.BlockSize

	for block := first; block <= last; block++ {
		blockBase := int64(block) * blockSize
		segmentStart := offset
		if blockBase > segmentStart {
			segmentStart = blockBase
		}
		segmentEnd := end
		if blockBase+blockSize < segmentEnd {
			segmentEnd = blockBase + blockSize
		}
		if segmentEnd <= segmentStart {
			continue
		}

		sourceStart := int(segmentStart - offset)
		sourceLength := int(segmentEnd - segmentStart)
		relativeStart := int(segmentStart - blockBase)

		ref := f.blocks[block]
		if ref == nil {
			f.cancelReclaimLocked(block)
			f.removeFreeLocked(block)
			ref = &blockRef{offset: blockBase, fence: f.fence}
			f.blocks[block] = ref
		}
		needed := relativeStart + sourceLength
		if needed > len(ref.data) {
			grown := make([]byte, needed)
			copy(grown, ref.data)
			ref.data = grown
		}
		copy(ref.data[relativeStart:relativeStart+sourceLength], data[sourceStart:sourceStart+sourceLength])
		compactBlockData(ref)
	}
	return last - first + 1
}

func intervalsOverlap(startA, endA, startB, endB int64) bool {
	return startA < endB && startB < endA
}

func (f *FencedFile) invalidateOverlappingPendingLocked(start, end int64) {
	for _, pending := range f.pending {
		if pending.stale {
			continue
		}
		pendingStart := pending.token.Offset
		pendingEnd := pendingStart + int64(pending.token.Length)
		if intervalsOverlap(start, end, pendingStart, pendingEnd) {
			pending.stale = true
			pending.staleErr = ErrTokenStale
		}
	}
}

func (f *FencedFile) invalidateTruncatedPendingLocked(boundary int64) {
	for _, pending := range f.pending {
		if pending.stale {
			continue
		}
		pendingEnd := pending.token.Offset + int64(pending.token.Length)
		if pendingEnd > boundary {
			pending.stale = true
			pending.staleErr = fmt.Errorf("%w: %w", ErrTokenStale, ErrFenceCrossed)
		}
	}
}

// Configure replaces the bounds without touching the length, the block map or
// the fence. The block size may not change while blocks or reclaim items exist.
// Every bound must be positive, the file size ceiling must not be smaller than
// the block size or current length, and the block cap must cover current blocks.
// A successful configuration advances the generation.
func (f *FencedFile) Configure(cfg FileConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return f.rejectLocked(err)
	}
	if !configValid(cfg) {
		return f.rejectLocked(ErrInvalidArgument)
	}
	if f.length > cfg.MaxFileSize {
		return f.rejectLocked(ErrInvalidArgument)
	}
	if cfg.MaxBlocks < len(f.blocks) {
		return f.rejectLocked(ErrInvalidArgument)
	}
	if cfg.BlockSize != f.cfg.BlockSize && (len(f.blocks) > 0 || f.reclaim.Len() > 0) {
		return f.rejectLocked(ErrInvalidArgument)
	}
	for element := f.reclaim.Front(); element != nil; element = element.Next() {
		item := element.Value.(*reclaimItem)
		if item.block >= cfg.MaxBlocks {
			return f.rejectLocked(ErrInvalidArgument)
		}
	}

	oldMaxBlocks := f.cfg.MaxBlocks
	f.cfg = cfg
	f.reconcileFreeLocked(oldMaxBlocks)
	for _, pending := range f.pending {
		end := pending.token.Offset + int64(pending.token.Length)
		first, last, spanErr := blockSpanLocked(cfg.BlockSize, pending.token.Offset, end)
		if spanErr == nil {
			blocks := make([]int, 0, last-first+1)
			for block := first; block <= last; block++ {
				blocks = append(blocks, block)
			}
			pending.blocks = blocks
		}
	}
	f.generation++
	f.refreshStatsLocked()
	return nil
}

func (f *FencedFile) reconcileFreeLocked(oldMaxBlocks int) {
	free := make([]int, 0, len(f.free)+max(0, f.cfg.MaxBlocks-oldMaxBlocks))
	index := make(map[int]int, len(f.free))
	add := func(block int) {
		if block < 0 || block >= f.cfg.MaxBlocks {
			return
		}
		if _, exists := index[block]; exists {
			return
		}
		if _, active := f.blocks[block]; active {
			return
		}
		if f.isQueuedLocked(block) {
			return
		}
		index[block] = len(free)
		free = append(free, block)
	}
	for _, block := range f.free {
		add(block)
	}
	if oldMaxBlocks < f.cfg.MaxBlocks {
		for block := oldMaxBlocks; block < f.cfg.MaxBlocks; block++ {
			add(block)
		}
	}
	f.free = free
	f.freeIndex = index
}

// Write stores data at offset in one step. The offset must not be negative and
// must not exceed the current length, the resulting length must stay within
// the file size ceiling, the data must not be empty and the blocks the range
// needs must fit the block budget. An accepted write extends the length when
// needed, advances the generation and returns a receipt.
func (f *FencedFile) Write(offset int64, data []byte) (WriteReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	end, _, _, err := f.validateDirectWriteLocked(offset, data)
	if err != nil {
		return WriteReceipt{}, f.rejectLocked(err)
	}
	blocks := f.applyRangeLocked(offset, data)
	if end > f.length {
		f.length = end
	}
	f.invalidateOverlappingPendingLocked(offset, end)
	f.generation++
	f.stats.Writes++
	f.stats.BytesWritten += int64(len(data))
	f.refreshStatsLocked()

	return WriteReceipt{
		Offset:     offset,
		Length:     len(data),
		Blocks:     blocks,
		Fence:      f.fence,
		Generation: f.generation,
	}, nil
}

// BeginWrite prepares a two-phase write and pins the blocks its range needs
// without changing the visible length or content.
func (f *FencedFile) BeginWrite(offset int64, data []byte) (WriteToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	_, first, last, err := f.validateBeginWriteLocked(offset, data)
	if err != nil {
		return WriteToken{}, f.rejectLocked(err)
	}

	f.nextToken++
	token := WriteToken{
		ID:     fmt.Sprintf("ftf-%d-%d", f.generation, f.nextToken),
		Offset: offset,
		Length: len(data),
	}
	blocks := make([]int, 0, last-first+1)
	for block := first; block <= last; block++ {
		blocks = append(blocks, block)
	}
	copiedData := append([]byte(nil), data...)
	f.pending[token.ID] = &pendingWrite{
		token:  token,
		data:   copiedData,
		fence:  f.fence,
		blocks: blocks,
	}
	f.refreshStatsLocked()
	return token, nil
}

// CommitWrite installs the bytes prepared by BeginWrite at the offset recorded
// in the token. Stale, unknown, out-of-range and over-budget commits leave all
// visible state and counters except the rejection counter unchanged.
func (f *FencedFile) CommitWrite(token WriteToken) (WriteReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return WriteReceipt{}, f.rejectLocked(err)
	}
	pending, known := f.pending[token.ID]
	if !known {
		return WriteReceipt{}, f.rejectLocked(ErrTokenMissing)
	}
	if pending.stale {
		staleErr := pending.staleErr
		if staleErr == nil {
			staleErr = ErrTokenStale
		}
		return WriteReceipt{}, f.rejectLocked(staleErr)
	}
	if err := f.validateCommitLocked(pending); err != nil {
		return WriteReceipt{}, f.rejectLocked(err)
	}

	committedStart := pending.token.Offset
	committedEnd := committedStart + int64(pending.token.Length)
	blocks := f.applyRangeLocked(committedStart, pending.data)
	if committedEnd > f.length {
		f.length = committedEnd
	}
	f.generation++
	f.stats.Writes++
	f.stats.BytesWritten += int64(len(pending.data))

	delete(f.pending, token.ID)
	f.invalidateOverlappingPendingLocked(committedStart, committedEnd)
	f.refreshStatsLocked()

	return WriteReceipt{
		TokenID:    token.ID,
		Offset:     committedStart,
		Length:     int(f.length),
		Blocks:     blocks,
		Fence:      f.fence,
		Generation: f.generation,
	}, nil
}

// AbortWrite drops one prepared two-phase write and releases its reservation.
// Aborting a token that is not known is rejected.
func (f *FencedFile) AbortWrite(token WriteToken) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return f.rejectLocked(err)
	}
	if _, exists := f.pending[token.ID]; !exists {
		return f.rejectLocked(ErrTokenMissing)
	}
	delete(f.pending, token.ID)
	f.refreshStatsLocked()
	return nil
}

func (f *FencedFile) readRangeLocked(offset int64, length int) ([]byte, error) {
	if offset < 0 || length <= 0 {
		return nil, ErrInvalidArgument
	}
	if offset >= f.length {
		return nil, ErrOffsetOutOfRange
	}
	requested := int64(length)
	if requested > f.length-offset {
		return nil, ErrLengthOutOfRange
	}
	if f.cfg.BlockSize <= 0 {
		return nil, ErrInvalidArgument
	}

	result := make([]byte, length)
	end := offset + requested
	firstBlock := offset / f.cfg.BlockSize
	lastBlock := (end - 1) / f.cfg.BlockSize
	for block := firstBlock; block <= lastBlock; block++ {
		blockBase := block * f.cfg.BlockSize
		segmentStart := offset
		if blockBase > segmentStart {
			segmentStart = blockBase
		}
		segmentEnd := end
		if blockBase+f.cfg.BlockSize < segmentEnd {
			segmentEnd = blockBase + f.cfg.BlockSize
		}
		if segmentEnd <= segmentStart {
			continue
		}

		destination := int(segmentStart - offset)
		copyLength := int(segmentEnd - segmentStart)
		ref := f.blocks[int(block)]
		if ref == nil || len(ref.data) == 0 {
			continue
		}
		relativeStart := int(segmentStart - blockBase)
		available := len(ref.data) - relativeStart
		if available <= 0 {
			continue
		}
		if copyLength > available {
			copyLength = available
		}
		copy(result[destination:destination+copyLength], ref.data[relativeStart:relativeStart+copyLength])
	}
	return result, nil
}

// Read returns length bytes starting at offset. The whole range must lie inside
// the current length.
func (f *FencedFile) Read(offset int64, length int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return nil, f.rejectLocked(err)
	}
	data, err := f.readRangeLocked(offset, length)
	if err != nil {
		return nil, f.rejectLocked(err)
	}
	return data, nil
}

// ReadAll returns the whole visible file content.
func (f *FencedFile) ReadAll() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return nil, f.rejectLocked(err)
	}
	if f.length == 0 {
		return []byte{}, nil
	}
	if f.length > int64(maxInt) {
		return nil, f.rejectLocked(ErrInvalidArgument)
	}
	data, err := f.readRangeLocked(0, int(f.length))
	if err != nil {
		return nil, f.rejectLocked(err)
	}
	return data, nil
}

// Truncate sets the file length. Shrinking removes blocks beyond the new
// boundary into the bounded reclaim queue and advances the fence. Growing only
// changes the visible length; missing blocks remain sparse until written.
func (f *FencedFile) Truncate(length int64) (TruncateReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return TruncateReport{}, f.rejectLocked(err)
	}
	if length < 0 {
		return TruncateReport{}, f.rejectLocked(ErrInvalidArgument)
	}
	if !configValid(f.cfg) {
		return TruncateReport{}, f.rejectLocked(ErrInvalidArgument)
	}
	if length > f.cfg.MaxFileSize {
		return TruncateReport{}, f.rejectLocked(ErrLengthOutOfRange)
	}

	previous := f.length
	released := 0
	if length < previous {
		blockSize := f.cfg.BlockSize
		boundaryBlock := length / blockSize
		relativeBoundary := length % blockSize
		if relativeBoundary > 0 {
			if ref := f.blocks[int(boundaryBlock)]; ref != nil {
				keep := int(relativeBoundary)
				if len(ref.data) > keep {
					trimmed := make([]byte, keep)
					copy(trimmed, ref.data[:keep])
					ref.data = trimmed
				}
			}
		}

		detachStart := length / blockSize
		if length%blockSize != 0 {
			detachStart++
		}
		for block := range f.blocks {
			if int64(block) >= detachStart {
				delete(f.blocks, block)
				f.enqueueReclaimLocked(block, f.fence)
				released++
			}
		}
		f.invalidateTruncatedPendingLocked(length)
	}

	f.fence++
	f.generation++
	f.length = length
	f.stats.Truncates++
	f.refreshStatsLocked()

	return TruncateReport{
		Previous:   previous,
		Current:    length,
		Released:   released,
		Fence:      f.fence,
		Generation: f.generation,
	}, nil
}

// Sweep inspects at most the configured budget (and never more than 32 blocks
// in one round), removes processed entries from the queue and returns released
// blocks to the free table.
func (f *FencedFile) Sweep() (SweepReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return SweepReport{}, f.rejectLocked(err)
	}
	if !configValid(f.cfg) {
		return SweepReport{}, f.rejectLocked(ErrInvalidArgument)
	}

	scanLimit := f.cfg.SweepBudget
	if scanLimit > maxSweepExaminedPerRound {
		scanLimit = maxSweepExaminedPerRound
	}

	examined := 0
	released := 0
	var bytesReclaimed int64
	for element := f.reclaim.Front(); element != nil && examined < scanLimit; {
		next := element.Next()
		item := element.Value.(*reclaimItem)
		examined++

		f.reclaim.Remove(element)
		delete(f.queueIndex, item.block)

		_, active := f.blocks[item.block]
		_, alreadyFree := f.freeIndex[item.block]
		if active || alreadyFree {
			element = next
			continue
		}

		f.addFreeLocked(item.block)
		released++
		bytesReclaimed += f.cfg.BlockSize
		f.stats.Reclaimed++
		element = next
	}

	f.stats.Sweeps++
	if released > 0 {
		f.fence++
		f.generation++
	}
	f.refreshStatsLocked()

	return SweepReport{
		Examined:   examined,
		Released:   released,
		Bytes:      bytesReclaimed,
		BudgetLeft: f.cfg.SweepBudget - examined,
		Fence:      f.fence,
	}, nil
}

// BlockIndex reports the logical block index that contains offset and whether
// that block is currently in the active map.
func (f *FencedFile) BlockIndex(offset int64) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if offset < 0 || f.cfg.BlockSize <= 0 {
		return 0, false
	}
	index := int(offset / f.cfg.BlockSize)
	_, exists := f.blocks[index]
	return index, exists
}

// Checksum folds the bytes of one visible range into a 64-bit FNV-1a value.
func (f *FencedFile) Checksum(offset int64, length int) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return 0, f.rejectLocked(err)
	}
	data, err := f.readRangeLocked(offset, length)
	if err != nil {
		return 0, f.rejectLocked(err)
	}
	hash := fnv.New64a()
	_, _ = hash.Write(data)
	return hash.Sum64(), nil
}

// Integrity reconciles the length, block map, free list, reclaim queue, pending
// writes and counters.
func (f *FencedFile) Integrity() (IntegrityReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return IntegrityReport{}, f.rejectLocked(err)
	}
	if !configValid(f.cfg) {
		return IntegrityReport{}, f.rejectLocked(ErrInvalidArgument)
	}

	expected := 0
	if f.length > 0 {
		expected = int((f.length + f.cfg.BlockSize - 1) / f.cfg.BlockSize)
	}
	report := IntegrityReport{
		Length:     f.length,
		Blocks:     len(f.blocks),
		Expected:   expected,
		Free:       len(f.free),
		Pending:    len(f.pending),
		Generation: f.generation,
	}
	consistent := f.stats.Length == f.length &&
		f.stats.Blocks == len(f.blocks) &&
		f.stats.Free == len(f.free) &&
		f.stats.Pending == len(f.pending) &&
		f.stats.Fence == f.fence &&
		f.stats.Generation == f.generation &&
		len(f.freeIndex) == len(f.free) &&
		len(f.queueIndex) == f.reclaim.Len()

	seen := make(map[int]int)
	markBlock := func(block int) {
		if block < 0 || block >= f.cfg.MaxBlocks {
			consistent = false
		}
		seen[block]++
		if seen[block] > 1 {
			consistent = false
		}
	}

	for block, ref := range f.blocks {
		markBlock(block)
		if ref == nil || ref.offset != int64(block)*f.cfg.BlockSize || int64(len(ref.data)) > f.cfg.BlockSize {
			consistent = false
		}
		if int64(block)*f.cfg.BlockSize >= f.length {
			consistent = false
		}
	}
	for _, block := range f.free {
		markBlock(block)
	}
	for element := f.reclaim.Front(); element != nil; element = element.Next() {
		item := element.Value.(*reclaimItem)
		markBlock(item.block)
	}
	if len(seen) != f.cfg.MaxBlocks {
		consistent = false
	}

	for id, pending := range f.pending {
		if pending.token.ID != id || pending.token.Length != len(pending.data) {
			consistent = false
		}
		end := pending.token.Offset + int64(pending.token.Length)
		if pending.token.Offset < 0 || pending.token.Length <= 0 || end > f.cfg.MaxFileSize {
			consistent = false
		}
	}

	report.Consistent = consistent
	return report, nil
}

// Sync succeeds when no prepared write is still uncommitted. All committed
// state is already held in the single locked state.
func (f *FencedFile) Sync() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return f.rejectLocked(err)
	}
	if len(f.pending) > 0 {
		return f.rejectLocked(ErrSyncPending)
	}
	return nil
}

// Reset drops every byte, block, free entry, prepared write and counter and
// returns the file to an empty open state. The fence and generation advance.
func (f *FencedFile) Reset() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return f.rejectLocked(err)
	}
	cfg := f.cfg
	f.length = 0
	f.blocks = make(map[int]*blockRef)
	f.pending = make(map[string]*pendingWrite)
	f.reclaim = list.New()
	f.queueIndex = make(map[int]*list.Element)
	f.freeIndex = make(map[int]int)
	f.free = nil
	f.nextToken = 0
	if cfg.MaxBlocks > 0 {
		f.free = make([]int, 0, cfg.MaxBlocks)
		for block := 0; block < cfg.MaxBlocks; block++ {
			f.freeIndex[block] = len(f.free)
			f.free = append(f.free, block)
		}
	}
	f.generation++
	f.fence++
	f.state = FileOpen
	f.stats = FileStats{Fence: f.fence, Generation: f.generation, Free: len(f.free)}
	return nil
}

// Close marks the file closed. Closing twice is rejected. A closed file rejects
// mutating and data operations while observability getters remain available.
func (f *FencedFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == FileClosed {
		return f.rejectLocked(ErrFileClosed)
	}
	f.state = FileClosed
	return nil
}

// Snapshot exports the whole file state as an opaque, checksummed payload.
func (f *FencedFile) Snapshot() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return nil, f.rejectLocked(err)
	}

	snap := snapshotFile{
		Magic:      snapshotMagic,
		Config:     f.cfg,
		State:      f.state,
		Generation: f.generation,
		Fence:      f.fence,
		Length:     f.length,
		NextToken:  f.nextToken,
		Stats:      f.stats,
	}
	for index, ref := range f.blocks {
		snap.Blocks = append(snap.Blocks, snapshotBlock{
			Index:  index,
			Offset: ref.offset,
			Fence:  ref.fence,
			Data:   append([]byte(nil), ref.data...),
		})
	}
	snap.Free = append([]int(nil), f.free...)
	for element := f.reclaim.Front(); element != nil; element = element.Next() {
		item := element.Value.(*reclaimItem)
		snap.Reclaim = append(snap.Reclaim, snapshotReclaim{Block: item.block, Fence: item.fence})
	}
	for _, pending := range f.pending {
		snap.Pending = append(snap.Pending, snapshotPending{
			Token:      pending.token,
			Fence:      pending.fence,
			Data:       append([]byte(nil), pending.data...),
			Blocks:     append([]int(nil), pending.blocks...),
			Stale:      pending.stale,
			StaleFence: errors.Is(pending.staleErr, ErrFenceCrossed),
		})
	}

	payload, err := json.Marshal(snap)
	if err != nil {
		return nil, f.rejectLocked(err)
	}
	checksum := sha256.Sum256(payload)
	result := make([]byte, 0, len(snapshotMagic)+len(payload)+sha256.Size)
	result = append(result, []byte(snapshotMagic)...)
	result = append(result, payload...)
	result = append(result, checksum[:]...)
	return result, nil
}

func validateSnapshot(snap *snapshotFile) error {
	if snap == nil || snap.Magic != snapshotMagic || !configValid(snap.Config) {
		return ErrBadSnapshot
	}
	if snap.State != FileOpen && snap.State != FileClosed {
		return ErrBadSnapshot
	}
	if snap.Generation == 0 || snap.Fence == 0 || snap.Length < 0 || snap.Length > snap.Config.MaxFileSize {
		return ErrBadSnapshot
	}

	blockIDs := make(map[int]struct{}, len(snap.Blocks))
	for _, block := range snap.Blocks {
		if block.Index < 0 || block.Index >= snap.Config.MaxBlocks {
			return ErrBadSnapshot
		}
		if _, exists := blockIDs[block.Index]; exists {
			return ErrBadSnapshot
		}
		blockIDs[block.Index] = struct{}{}
		if block.Offset != int64(block.Index)*snap.Config.BlockSize {
			return ErrBadSnapshot
		}
		if int64(len(block.Data)) > snap.Config.BlockSize {
			return ErrBadSnapshot
		}
	}

	freeIDs := make(map[int]struct{}, len(snap.Free))
	for _, block := range snap.Free {
		if block < 0 || block >= snap.Config.MaxBlocks {
			return ErrBadSnapshot
		}
		if _, exists := freeIDs[block]; exists {
			return ErrBadSnapshot
		}
		freeIDs[block] = struct{}{}
		if _, active := blockIDs[block]; active {
			return ErrBadSnapshot
		}
	}

	queueIDs := make(map[int]struct{}, len(snap.Reclaim))
	for _, item := range snap.Reclaim {
		if item.Block < 0 || item.Block >= snap.Config.MaxBlocks {
			return ErrBadSnapshot
		}
		if _, exists := queueIDs[item.Block]; exists {
			return ErrBadSnapshot
		}
		queueIDs[item.Block] = struct{}{}
		if _, active := blockIDs[item.Block]; active {
			return ErrBadSnapshot
		}
		if _, free := freeIDs[item.Block]; free {
			return ErrBadSnapshot
		}
	}

	tokenIDs := make(map[string]struct{}, len(snap.Pending))
	for _, pending := range snap.Pending {
		token := pending.Token
		if token.ID == "" || token.Offset < 0 || token.Length <= 0 || len(pending.Data) != token.Length {
			return ErrBadSnapshot
		}
		if _, exists := tokenIDs[token.ID]; exists {
			return ErrBadSnapshot
		}
		tokenIDs[token.ID] = struct{}{}
		end := token.Offset + int64(token.Length)
		if end > snap.Config.MaxFileSize {
			return ErrBadSnapshot
		}
		first, last, err := blockSpanLocked(snap.Config.BlockSize, token.Offset, end)
		if err != nil || last >= snap.Config.MaxBlocks {
			return ErrBadSnapshot
		}
		for _, block := range pending.Blocks {
			if block < first || block > last {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}

// Restore replaces the whole file state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (f *FencedFile) Restore(data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.ensureOpenLocked(); err != nil {
		return f.rejectLocked(err)
	}
	magicLength := len(snapshotMagic)
	if len(data) < magicLength+sha256.Size || string(data[:magicLength]) != snapshotMagic {
		return f.rejectLocked(ErrBadSnapshot)
	}
	payload := data[magicLength : len(data)-sha256.Size]
	checksum := data[len(data)-sha256.Size:]
	expectedChecksum := sha256.Sum256(payload)
	if !bytes.Equal(checksum, expectedChecksum[:]) {
		return f.rejectLocked(ErrBadSnapshot)
	}

	var snap snapshotFile
	if err := json.Unmarshal(payload, &snap); err != nil {
		return f.rejectLocked(ErrBadSnapshot)
	}
	if err := validateSnapshot(&snap); err != nil {
		return f.rejectLocked(ErrBadSnapshot)
	}

	restoredBlocks := make(map[int]*blockRef, len(snap.Blocks))
	for _, block := range snap.Blocks {
		restoredBlocks[block.Index] = &blockRef{
			offset: block.Offset,
			data:   append([]byte(nil), block.Data...),
			fence:  block.Fence,
		}
	}

	restoredFree := append([]int(nil), snap.Free...)
	restoredFreeIndex := make(map[int]int, len(restoredFree))
	for position, block := range restoredFree {
		restoredFreeIndex[block] = position
	}

	restoredReclaim := list.New()
	restoredQueueIndex := make(map[int]*list.Element, len(snap.Reclaim))
	for _, item := range snap.Reclaim {
		element := restoredReclaim.PushBack(&reclaimItem{block: item.Block, fence: item.Fence})
		restoredQueueIndex[item.Block] = element
	}

	restoredPending := make(map[string]*pendingWrite, len(snap.Pending))
	for _, pending := range snap.Pending {
		end := pending.Token.Offset + int64(pending.Token.Length)
		first, last, _ := blockSpanLocked(snap.Config.BlockSize, pending.Token.Offset, end)
		blocks := make([]int, 0, last-first+1)
		for block := first; block <= last; block++ {
			blocks = append(blocks, block)
		}
		restoredPending[pending.Token.ID] = &pendingWrite{
			token:    pending.Token,
			data:     append([]byte(nil), pending.Data...),
			fence:    pending.Fence,
			blocks:   blocks,
			stale:    pending.Stale,
			staleErr: pendingStaleError(pending),
		}
	}

	f.cfg = snap.Config
	f.state = snap.State
	f.generation = snap.Generation
	f.fence = snap.Fence
	f.length = snap.Length
	f.blocks = restoredBlocks
	f.free = restoredFree
	f.freeIndex = restoredFreeIndex
	f.reclaim = restoredReclaim
	f.queueIndex = restoredQueueIndex
	f.pending = restoredPending
	f.nextToken = snap.NextToken
	f.stats = snap.Stats
	f.refreshStatsLocked()
	return nil
}

func pendingStaleError(pending snapshotPending) error {
	if !pending.Stale {
		return nil
	}
	if pending.StaleFence {
		return fmt.Errorf("%w: %w", ErrTokenStale, ErrFenceCrossed)
	}
	return ErrTokenStale
}
