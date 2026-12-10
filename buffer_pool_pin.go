package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"math/bits"
	"strconv"
	"sync"
	"sync/atomic"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the pinned frame pool.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPagePresent     = errors.New("page is already resident")
	ErrPageMissing     = errors.New("page is not resident")
	ErrFrameMissing    = errors.New("frame is not holding a page")
	ErrPoolFull        = errors.New("no free frame is left")
	ErrPinLimit        = errors.New("pinned page ceiling reached")
	ErrPendingLimit    = errors.New("pending pin ceiling reached")
	ErrNotPinned       = errors.New("page is not pinned")
	ErrPinOpen         = errors.New("page already has a prepared pin")
	ErrPinMissing      = errors.New("pending pin is not known")
	ErrPinStale        = errors.New("pending pin no longer matches the frame")
	ErrSnapshotReused  = errors.New("snapshot references a reused frame")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// PoolConfig bounds one pinned frame pool.
type PoolConfig struct {
	Frames      int // frames the pool holds
	FrameBytes  int // payload bytes one frame holds
	MaxPins     int // pages that may be pinned at once
	EvictBudget int // frames one eviction pass may inspect
	MaxPending  int // pin preparations that may be open at once
}

// FrameInfo is the visible state of one occupied frame.
type FrameInfo struct {
	FrameID    int
	PageID     int
	Bytes      int
	Epoch      uint64 // bumped every time the frame is filled or cleared
	Pins       int
	Generation uint64
}

// PinToken identifies one prepared pin.
type PinToken struct {
	ID      string
	PageID  int
	FrameID int
	Epoch   uint64
}

// PinReceipt is the outcome of one accepted pin or unpin.
type PinReceipt struct {
	PageID     int
	FrameID    int
	Pins       int
	Generation uint64
}

// PinStat reports the pin accounting of one page.
type PinStat struct {
	PageID  int
	FrameID int
	Pins    int
	Loads   int64
}

// EvictReport is the outcome of one bounded eviction pass.
type EvictReport struct {
	Examined      int
	Evicted       int
	Bytes         int
	PinnedSkipped int
	BudgetLeft    int
	Generation    uint64
}

// PoolStats counts the activity of one pool.
type PoolStats struct {
	Pages      int
	Pinned     int
	Frames     int
	Loads      int64
	Pins       int64
	Unpins     int64
	Evicted    int64
	Rejected   int64
	Generation uint64
}

// PoolAudit reconciles the frame table with the page table and the pin counts.
type PoolAudit struct {
	Frames     int
	Pages      int
	Pinned     int
	Pending    int
	Consistent bool
	Generation uint64
}

// frameSlot is one physical frame.
type frameSlot struct {
	page    int
	payload []byte
	epoch   uint64
}

// pageEntry is the residency and pin accounting of one page.
type pageEntry struct {
	frame int
	pins  int
	loads int64
}

// pendingPin is one prepared pin.
type pendingPin struct {
	id    string
	page  int
	frame int
	epoch uint64
}

// PinnedFramePool arbitrates the frame table, the page table, the pin counts
// and the prepared pins. Load, pin, unpin, two-phase pin and eviction all share
// one clock hand, one frame epoch sequence and one generation.
type PinnedFramePool struct {
	cfg PoolConfig

	mu            sync.Mutex
	poolID        uint64
	generation    uint64
	sequence      uint64
	clock         int
	frames        []frameSlot
	pages         map[int]*pageEntry
	pending       map[string]*pendingPin
	pendingByPage map[int]string
	occupied      frameBits
	freeFrames    freeHeap
	stats         PoolStats
}

// frameBits tracks occupied physical frames in ascending frame order.
type frameBits []uint64

// freeHeap returns the lowest-numbered free frame first.
type freeHeap []int

func (h freeHeap) Len() int           { return len(h) }
func (h freeHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h freeHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *freeHeap) Push(value any) {
	*h = append(*h, value.(int))
}

func (h *freeHeap) Pop() any {
	old := *h
	last := len(old) - 1
	value := old[last]
	*h = old[:last]
	return value
}

var poolIDCounter atomic.Uint64

// NewPinnedFramePool builds an empty pool with the given bounds. The pool
// starts at generation 1, with every frame free, no resident page and no
// prepared pin.
func NewPinnedFramePool(cfg PoolConfig) *PinnedFramePool {
	frames := make([]frameSlot, cfg.Frames)
	freeFrames := make(freeHeap, cfg.Frames)
	for frameID := range freeFrames {
		freeFrames[frameID] = frameID
	}
	heap.Init(&freeFrames)
	return &PinnedFramePool{
		cfg:           cfg,
		poolID:        poolIDCounter.Add(1),
		generation:    1,
		frames:        frames,
		pages:         make(map[int]*pageEntry),
		pending:       make(map[string]*pendingPin),
		pendingByPage: make(map[int]string),
		occupied:      make(frameBits, (cfg.Frames+63)/64),
		freeFrames:    freeFrames,
		stats:         PoolStats{Generation: 1},
	}
}

// Config returns the bounds the pool was built with.
func (p *PinnedFramePool) Config() PoolConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

// Generation reports the current pool generation.
func (p *PinnedFramePool) Generation() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation
}

// FrameCount reports how many frames the pool holds.
func (p *PinnedFramePool) FrameCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.frames)
}

// UsedFrames reports how many frames hold a page.
func (p *PinnedFramePool) UsedFrames() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pages)
}

// PinnedPages reports how many distinct pages are pinned.
func (p *PinnedFramePool) PinnedPages() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats.Pinned
}

// PendingPins reports how many pins are prepared but not committed.
func (p *PinnedFramePool) PendingPins() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pending)
}

// PoolView reports every occupied frame in ascending frame order. The view is a
// copy and does not expose frame payloads.
func (p *PinnedFramePool) PoolView() []FrameInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	view := make([]FrameInfo, 0, len(p.pages))
	for frameID, frame := range p.frames {
		if frame.page == 0 {
			continue
		}
		view = append(view, p.frameInfoLocked(frameID))
	}
	return view
}

// FrameOf reports the frame that currently holds one page. It reads the frame
// table directly and never bypasses the pin accounting.
func (p *PinnedFramePool) FrameOf(pageID int) (FrameInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.pages[pageID]
	if !ok {
		return FrameInfo{}, false
	}
	return p.frameInfoLocked(entry.frame), true
}

// PageOfFrame reports the page one frame holds.
func (p *PinnedFramePool) PageOfFrame(frameID int) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if frameID < 0 || frameID >= len(p.frames) || p.frames[frameID].page == 0 {
		return 0, false
	}
	return p.frames[frameID].page, true
}

// PinStat reports the pin accounting of one page. It is the entry every
// eviction decision has to agree with.
func (p *PinnedFramePool) PinStat(pageID int) (PinStat, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.pages[pageID]
	if !ok {
		return PinStat{}, false
	}
	return PinStat{PageID: pageID, FrameID: entry.frame, Pins: entry.pins, Loads: entry.loads}, true
}

// Stats returns the counters of the pool.
func (p *PinnedFramePool) Stats() PoolStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// Reconcile compares the frame table, the page table, the pin counts and the
// prepared pins, and reports whether they agree.
func (p *PinnedFramePool) Reconcile() PoolAudit {
	p.mu.Lock()
	defer p.mu.Unlock()
	audit := PoolAudit{
		Frames:     len(p.frames),
		Pages:      len(p.pages),
		Pinned:     p.pinnedLocked(),
		Pending:    len(p.pending),
		Consistent: true,
		Generation: p.generation,
	}
	occupied := 0
	for pageID, entry := range p.pages {
		if pageID <= 0 || entry == nil || entry.frame < 0 || entry.frame >= len(p.frames) {
			audit.Consistent = false
		}
		if entry == nil || entry.pins < 0 || entry.loads <= 0 {
			audit.Consistent = false
		}
		if entry != nil && entry.frame >= 0 && entry.frame < len(p.frames) && p.frames[entry.frame].page != pageID {
			audit.Consistent = false
		}
	}
	for frameID, frame := range p.frames {
		if frame.page == 0 {
			if frame.payload != nil {
				audit.Consistent = false
			}
			continue
		}
		occupied++
		if frame.epoch == 0 || frame.payload == nil || len(frame.payload) == 0 {
			audit.Consistent = false
		}
		entry, ok := p.pages[frame.page]
		if !ok || entry == nil || entry.frame != frameID {
			audit.Consistent = false
		}
	}
	if occupied != len(p.pages) {
		audit.Consistent = false
	}
	if len(p.pending) != len(p.pendingByPage) {
		audit.Consistent = false
	}
	for tokenID, prepared := range p.pending {
		if prepared == nil || prepared.id != tokenID || prepared.page <= 0 {
			audit.Consistent = false
			continue
		}
		pageToken, ok := p.pendingByPage[prepared.page]
		if !ok || pageToken != tokenID {
			audit.Consistent = false
		}
	}
	for pageID, tokenID := range p.pendingByPage {
		prepared, ok := p.pending[tokenID]
		if !ok || prepared == nil || prepared.page != pageID {
			audit.Consistent = false
		}
	}
	if p.stats.Pages != len(p.pages) || p.stats.Frames != occupied || p.stats.Pinned != audit.Pinned || p.stats.Generation != p.generation {
		audit.Consistent = false
	}
	return audit
}

// Configure replaces the bounds without touching frames, resident pages or
// prepared pins. Every bound must be positive and the frame ceiling must not
// fall below the number of occupied frames. Shrinking the pin or budget bounds
// is accepted. A successful configuration advances the generation.
func (p *PinnedFramePool) Configure(cfg PoolConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !validPoolConfig(cfg) {
		return ErrInvalidArgument
	}
	occupied := 0
	for _, frame := range p.frames {
		if frame.page != 0 {
			occupied++
		}
	}
	if cfg.Frames < occupied {
		return ErrInvalidArgument
	}

	nextFrames := make([]frameSlot, cfg.Frames)
	copy(nextFrames, p.frames)
	p.cfg = cfg
	p.frames = nextFrames
	p.occupied, p.freeFrames = buildFrameIndexes(p.frames)
	if p.clock >= len(p.frames) {
		p.clock = 0
	}
	p.generation++
	p.stats.Generation = p.generation
	return nil
}

// Load copies one payload into the lowest free frame and makes the page
// resident. The page identifier must be positive, the payload must not be empty
// and must fit one frame, the page must not already be resident and a free
// frame must exist. Loading bumps the frame epoch and advances the generation.
func (p *PinnedFramePool) Load(pageID int, payload []byte) (FrameInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pageID <= 0 || len(payload) == 0 || len(payload) > p.cfg.FrameBytes {
		p.stats.Rejected++
		return FrameInfo{}, ErrInvalidArgument
	}
	if _, exists := p.pages[pageID]; exists {
		p.stats.Rejected++
		return FrameInfo{}, ErrPagePresent
	}
	if p.freeFrames.Len() == 0 {
		p.stats.Rejected++
		return FrameInfo{}, ErrPoolFull
	}
	frameID := heap.Pop(&p.freeFrames).(int)

	copiedPayload := make([]byte, len(payload))
	copy(copiedPayload, payload)
	frame := &p.frames[frameID]
	frame.page = pageID
	frame.payload = copiedPayload
	frame.epoch++
	frameBitsSet(p.occupied, frameID)

	p.pages[pageID] = &pageEntry{frame: frameID, pins: 0, loads: 1}
	p.generation++
	p.stats.Loads++
	p.stats.Pages = len(p.pages)
	p.stats.Frames = len(p.pages)
	p.stats.Generation = p.generation
	return p.frameInfoLocked(frameID), nil
}

// Read returns a copy of the payload of one resident page.
func (p *PinnedFramePool) Read(pageID int) ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.pages[pageID]
	if !ok {
		return nil, false
	}
	payload := make([]byte, len(p.frames[entry.frame].payload))
	copy(payload, p.frames[entry.frame].payload)
	return payload, true
}

// Pin raises the pin count of one resident page by one. The first pin of a page
// must stay within MaxPins distinct pinned pages. An accepted pin advances the
// generation.
func (p *PinnedFramePool) Pin(pageID int) (PinReceipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pageID <= 0 {
		p.stats.Rejected++
		return PinReceipt{}, ErrInvalidArgument
	}
	entry, ok := p.pages[pageID]
	if !ok {
		p.stats.Rejected++
		return PinReceipt{}, ErrPageMissing
	}
	if entry.pins == 0 && p.stats.Pinned >= p.cfg.MaxPins {
		p.stats.Rejected++
		return PinReceipt{}, ErrPinLimit
	}
	if entry.pins == 0 {
		p.stats.Pinned++
	}
	entry.pins++
	p.generation++
	p.stats.Pins++
	p.stats.Generation = p.generation
	return p.pinReceiptLocked(pageID), nil
}

// Unpin lowers the pin count of one resident page by one. A page without a
// raised pin count reports ErrNotPinned. An accepted unpin advances the
// generation.
func (p *PinnedFramePool) Unpin(pageID int) (PinReceipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pageID <= 0 {
		p.stats.Rejected++
		return PinReceipt{}, ErrInvalidArgument
	}
	entry, ok := p.pages[pageID]
	if !ok {
		p.stats.Rejected++
		return PinReceipt{}, ErrPageMissing
	}
	if entry.pins == 0 {
		p.stats.Rejected++
		return PinReceipt{}, ErrNotPinned
	}
	entry.pins--
	if entry.pins == 0 {
		p.stats.Pinned--
	}
	p.generation++
	p.stats.Unpins++
	p.stats.Generation = p.generation
	return p.pinReceiptLocked(pageID), nil
}

// BeginPin prepares a pin without changing the visible frame table or the pin
// counts: it records the frame and frame epoch the page occupies. A page may
// have only one preparation open and at most MaxPending preparations may be
// open at once. Preparation does not advance the generation.
func (p *PinnedFramePool) BeginPin(pageID int) (PinToken, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pageID <= 0 {
		p.stats.Rejected++
		return PinToken{}, ErrInvalidArgument
	}
	entry, ok := p.pages[pageID]
	if !ok {
		p.stats.Rejected++
		return PinToken{}, ErrPageMissing
	}
	if _, open := p.pendingByPage[pageID]; open {
		p.stats.Rejected++
		return PinToken{}, ErrPinOpen
	}
	if len(p.pending) >= p.cfg.MaxPending {
		p.stats.Rejected++
		return PinToken{}, ErrPendingLimit
	}

	p.sequence++
	tokenID := "pin-" + strconv.FormatUint(p.sequence, 10)
	prepared := &pendingPin{
		id:    tokenID,
		page:  pageID,
		frame: entry.frame,
		epoch: p.frames[entry.frame].epoch,
	}
	p.pending[tokenID] = prepared
	p.pendingByPage[pageID] = tokenID
	return PinToken{
		ID:      tokenID,
		PageID:  pageID,
		FrameID: entry.frame,
		Epoch:   prepared.epoch,
	}, nil
}

// CommitPin applies one prepared pin. The page must still be resident in the
// recorded frame at the recorded epoch; a page that was evicted or reloaded
// since the preparation is rejected with ErrPinStale and the pool is left
// untouched. An accepted commit advances the generation.
func (p *PinnedFramePool) CommitPin(token PinToken) (PinReceipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prepared, ok := p.pending[token.ID]
	if !ok {
		p.stats.Rejected++
		return PinReceipt{}, ErrPinMissing
	}

	entry, pageResident := p.pages[prepared.page]
	frameCurrent := prepared.frame >= 0 && prepared.frame < len(p.frames)
	frameMatches := false
	if frameCurrent {
		frame := p.frames[prepared.frame]
		frameMatches = frame.page == prepared.page && frame.epoch == prepared.epoch
	}
	if !pageResident || entry == nil || entry.frame != prepared.frame || !frameMatches {
		p.stats.Rejected++
		return PinReceipt{}, ErrPinStale
	}
	if entry.pins == 0 && p.stats.Pinned >= p.cfg.MaxPins {
		p.stats.Rejected++
		return PinReceipt{}, ErrPinLimit
	}

	delete(p.pending, token.ID)
	delete(p.pendingByPage, prepared.page)
	if entry.pins == 0 {
		p.stats.Pinned++
	}
	entry.pins++
	p.generation++
	p.stats.Pins++
	p.stats.Generation = p.generation
	return p.pinReceiptLocked(prepared.page), nil
}

// AbortPin drops one prepared pin and releases its slot.
func (p *PinnedFramePool) AbortPin(token PinToken) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	prepared, ok := p.pending[token.ID]
	if !ok {
		p.stats.Rejected++
		return ErrPinMissing
	}
	delete(p.pending, token.ID)
	delete(p.pendingByPage, prepared.page)
	return nil
}

// Evict inspects at most EvictBudget occupied frames starting at the clock
// hand and clears every frame that holds no pin. Pinned frames are skipped and
// counted. Clearing a frame bumps its epoch and moves the clock hand. A pass
// that clears at least one frame advances the generation once. A prepared pin
// does not protect a frame; its commit has to re-check the frame afterwards.
func (p *PinnedFramePool) Evict() (EvictReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	report := EvictReport{Generation: p.generation, BudgetLeft: p.cfg.EvictBudget}
	if p.cfg.EvictBudget <= 0 || len(p.frames) == 0 {
		return report, ErrInvalidArgument
	}

	inspectLimit := p.cfg.EvictBudget
	if resident := len(p.pages); inspectLimit > resident {
		inspectLimit = resident
	}
	cursor := p.clock
	for examined := 0; examined < inspectLimit; examined++ {
		frameID, ok := nextOccupiedFrame(p.occupied, cursor)
		if !ok {
			frameID, ok = firstOccupiedFrame(p.occupied)
		}
		if !ok {
			break
		}

		report.Examined++
		frame := &p.frames[frameID]
		pageID := frame.page
		entry := p.pages[pageID]
		if entry != nil && entry.pins > 0 {
			report.PinnedSkipped++
		} else {
			evictedBytes := len(frame.payload)
			delete(p.pages, pageID)
			frame.page = 0
			frame.payload = nil
			frame.epoch++
			frameBitsClear(p.occupied, frameID)
			heap.Push(&p.freeFrames, frameID)
			report.Evicted++
			report.Bytes += evictedBytes
			p.stats.Evicted++
		}

		cursor = (frameID + 1) % len(p.frames)
		p.clock = cursor
	}

	report.BudgetLeft = p.cfg.EvictBudget - report.Examined
	if report.Evicted > 0 {
		p.generation++
		p.stats.Generation = p.generation
		p.stats.Pages = len(p.pages)
		p.stats.Frames = len(p.pages)
	}
	report.Generation = p.generation
	return report, nil
}

// Reset drops every frame, every resident page, every pin, every preparation
// and every counter, and returns the pool to an empty state. The generation
// advances.
func (p *PinnedFramePool) Reset() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation++
	p.sequence = 0
	p.clock = 0
	p.frames = make([]frameSlot, p.cfg.Frames)
	p.pages = make(map[int]*pageEntry)
	p.pending = make(map[string]*pendingPin)
	p.pendingByPage = make(map[int]string)
	p.occupied = make(frameBits, (p.cfg.Frames+63)/64)
	p.freeFrames = make(freeHeap, p.cfg.Frames)
	for frameID := range p.freeFrames {
		p.freeFrames[frameID] = frameID
	}
	heap.Init(&p.freeFrames)
	p.stats = PoolStats{Generation: p.generation}
	return nil
}

// Snapshot exports the whole pool as opaque bytes. The payload carries the
// bounds, the clock hand, the frame contents and epochs, the pin counts and the
// counters.
func (p *PinnedFramePool) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	snapshot := snapshotData{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		PoolID:     p.poolID,
		Config:     p.cfg,
		Generation: p.generation,
		Sequence:   p.sequence,
		Clock:      p.clock,
		Stats:      p.stats,
		Frames:     make([]snapshotFrame, len(p.frames)),
		Pages:      make([]snapshotPage, 0, len(p.pages)),
		Pending:    make([]snapshotPending, 0, len(p.pending)),
	}
	for frameID, frame := range p.frames {
		snapshot.Frames[frameID] = snapshotFrame{
			PageID: frame.page,
			Epoch:  frame.epoch,
			Bytes:  append([]byte(nil), frame.payload...),
		}
	}
	for pageID, entry := range p.pages {
		snapshot.Pages = append(snapshot.Pages, snapshotPage{
			PageID: pageID,
			Frame:  entry.frame,
			Pins:   entry.pins,
			Loads:  entry.loads,
		})
	}
	for _, prepared := range p.pending {
		snapshot.Pending = append(snapshot.Pending, snapshotPending{
			ID:      prepared.id,
			PageID:  prepared.page,
			FrameID: prepared.frame,
			Epoch:   prepared.epoch,
		})
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return append([]byte(snapshotMagic), raw...), nil
}

// Restore replaces the whole pool state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A snapshot that names a
// page in a frame whose live epoch has moved past the recorded epoch is
// rejected with ErrSnapshotReused because the frame has been reused since the
// snapshot. Every rejected restore leaves the live pool untouched.
func (p *PinnedFramePool) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	restored, err := buildRestoredState(snapshot)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if snapshot.PoolID != 0 && snapshot.PoolID == p.poolID {
		for frameID, recorded := range snapshot.Frames {
			if recorded.PageID == 0 {
				continue
			}
			if frameID >= len(p.frames) || p.frames[frameID].epoch > recorded.Epoch {
				return ErrSnapshotReused
			}
		}
	}

	p.cfg = restored.cfg
	p.poolID = restored.poolID
	p.generation = restored.generation
	p.sequence = restored.sequence
	p.clock = restored.clock
	p.frames = restored.frames
	p.pages = restored.pages
	p.pending = restored.pending
	p.pendingByPage = restored.pendingByPage
	p.occupied = restored.occupied
	p.freeFrames = restored.freeFrames
	p.stats = restored.stats
	return nil
}

// pinnedLocked counts the distinct pages with a raised pin count. The caller
// holds p.mu.
func (p *PinnedFramePool) pinnedLocked() int {
	pinned := 0
	for _, entry := range p.pages {
		if entry.pins > 0 {
			pinned++
		}
	}
	return pinned
}

// frameInfoLocked builds the visible state of one occupied frame. The caller
// holds p.mu.
func (p *PinnedFramePool) frameInfoLocked(frameID int) FrameInfo {
	frame := p.frames[frameID]
	info := FrameInfo{
		FrameID:    frameID,
		PageID:     frame.page,
		Bytes:      len(frame.payload),
		Epoch:      frame.epoch,
		Generation: p.generation,
	}
	if entry, ok := p.pages[frame.page]; ok {
		info.Pins = entry.pins
	}
	return info
}

func (p *PinnedFramePool) pinReceiptLocked(pageID int) PinReceipt {
	entry := p.pages[pageID]
	return PinReceipt{
		PageID:     pageID,
		FrameID:    entry.frame,
		Pins:       entry.pins,
		Generation: p.generation,
	}
}

func validPoolConfig(cfg PoolConfig) bool {
	return cfg.Frames > 0 &&
		cfg.FrameBytes > 0 &&
		cfg.MaxPins > 0 &&
		cfg.EvictBudget > 0 &&
		cfg.MaxPending > 0
}

func buildFrameIndexes(frames []frameSlot) (frameBits, freeHeap) {
	occupied := make(frameBits, (len(frames)+63)/64)
	free := make(freeHeap, 0, len(frames))
	for frameID, frame := range frames {
		if frame.page == 0 {
			free = append(free, frameID)
		} else {
			frameBitsSet(occupied, frameID)
		}
	}
	heap.Init(&free)
	return occupied, free
}

func frameBitsSet(bits frameBits, frameID int) {
	bits[frameID>>6] |= 1 << uint(frameID&63)
}

func frameBitsClear(bits frameBits, frameID int) {
	bits[frameID>>6] &^= 1 << uint(frameID&63)
}

func nextOccupiedFrame(bitWords frameBits, from int) (int, bool) {
	if from < 0 {
		from = 0
	}
	wordIndex := from >> 6
	if wordIndex >= len(bitWords) {
		return 0, false
	}
	shift := uint(from & 63)
	var lowerMask uint64
	if shift > 0 {
		lowerMask = (uint64(1) << shift) - 1
	}
	word := bitWords[wordIndex] &^ lowerMask
	if word != 0 {
		return wordIndex*64 + bits.TrailingZeros64(word), true
	}
	for wordIndex++; wordIndex < len(bitWords); wordIndex++ {
		if bitWords[wordIndex] != 0 {
			return wordIndex*64 + bits.TrailingZeros64(bitWords[wordIndex]), true
		}
	}
	return 0, false
}

func firstOccupiedFrame(bitWords frameBits) (int, bool) {
	for wordIndex, word := range bitWords {
		if word != 0 {
			return wordIndex*64 + bits.TrailingZeros64(word), true
		}
	}
	return 0, false
}

const (
	snapshotMagic   = "BPPIN-POOL-PIN/1\n"
	snapshotVersion = 1
)

type snapshotData struct {
	Magic      string            `json:"magic"`
	Version    int               `json:"version"`
	PoolID     uint64            `json:"pool_id"`
	Config     PoolConfig        `json:"config"`
	Generation uint64            `json:"generation"`
	Sequence   uint64            `json:"sequence"`
	Clock      int               `json:"clock"`
	Stats      PoolStats         `json:"stats"`
	Frames     []snapshotFrame   `json:"frames"`
	Pages      []snapshotPage    `json:"pages"`
	Pending    []snapshotPending `json:"pending"`
}

type snapshotFrame struct {
	PageID int    `json:"page_id"`
	Epoch  uint64 `json:"epoch"`
	Bytes  []byte `json:"payload"`
}

type snapshotPage struct {
	PageID int   `json:"page_id"`
	Frame  int   `json:"frame"`
	Pins   int   `json:"pins"`
	Loads  int64 `json:"loads"`
}

type snapshotPending struct {
	ID      string `json:"id"`
	PageID  int    `json:"page_id"`
	FrameID int    `json:"frame"`
	Epoch   uint64 `json:"epoch"`
}

type restoredState struct {
	cfg           PoolConfig
	poolID        uint64
	generation    uint64
	sequence      uint64
	clock         int
	frames        []frameSlot
	pages         map[int]*pageEntry
	pending       map[string]*pendingPin
	pendingByPage map[int]string
	occupied      frameBits
	freeFrames    freeHeap
	stats         PoolStats
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	if len(data) < len(snapshotMagic) || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	var snapshot snapshotData
	if err := json.Unmarshal(data[len(snapshotMagic):], &snapshot); err != nil {
		return nil, ErrBadSnapshot
	}
	if snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	return &snapshot, nil
}

func buildRestoredState(snapshot *snapshotData) (*restoredState, error) {
	cfg := snapshot.Config
	if !validPoolConfig(cfg) || snapshot.Config.Frames != len(snapshot.Frames) {
		return nil, ErrBadSnapshot
	}
	if snapshot.Generation == 0 || snapshot.Stats.Generation != snapshot.Generation {
		return nil, ErrBadSnapshot
	}
	if snapshot.Clock < 0 || snapshot.Clock >= cfg.Frames {
		return nil, ErrBadSnapshot
	}

	frames := make([]frameSlot, len(snapshot.Frames))
	occupiedFrames := 0
	framePageIDs := make(map[int]struct{}, len(snapshot.Frames))
	for frameID, recorded := range snapshot.Frames {
		if recorded.PageID == 0 {
			if len(recorded.Bytes) != 0 {
				return nil, ErrBadSnapshot
			}
			frames[frameID] = frameSlot{page: 0, payload: nil, epoch: recorded.Epoch}
			continue
		}
		if recorded.PageID <= 0 || recorded.Epoch == 0 {
			return nil, ErrBadSnapshot
		}
		if len(recorded.Bytes) == 0 || len(recorded.Bytes) > cfg.FrameBytes {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := framePageIDs[recorded.PageID]; duplicate {
			return nil, ErrBadSnapshot
		}
		framePageIDs[recorded.PageID] = struct{}{}
		occupiedFrames++
		payload := append([]byte(nil), recorded.Bytes...)
		frames[frameID] = frameSlot{page: recorded.PageID, payload: payload, epoch: recorded.Epoch}
	}

	if len(snapshot.Pages) != occupiedFrames {
		return nil, ErrBadSnapshot
	}
	pages := make(map[int]*pageEntry, len(snapshot.Pages))
	for _, recordedPage := range snapshot.Pages {
		if recordedPage.PageID <= 0 || recordedPage.Frame < 0 || recordedPage.Frame >= len(frames) {
			return nil, ErrBadSnapshot
		}
		frame := frames[recordedPage.Frame]
		if frame.page != recordedPage.PageID || recordedPage.Pins < 0 || recordedPage.Loads <= 0 {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := pages[recordedPage.PageID]; duplicate {
			return nil, ErrBadSnapshot
		}
		pages[recordedPage.PageID] = &pageEntry{
			frame: recordedPage.Frame,
			pins:  recordedPage.Pins,
			loads: recordedPage.Loads,
		}
	}
	for pageID := range framePageIDs {
		if _, ok := pages[pageID]; !ok {
			return nil, ErrBadSnapshot
		}
	}

	pending := make(map[string]*pendingPin, len(snapshot.Pending))
	pendingByPage := make(map[int]string, len(snapshot.Pending))
	if len(snapshot.Pending) > cfg.MaxPending {
		return nil, ErrBadSnapshot
	}
	for _, recordedPending := range snapshot.Pending {
		if recordedPending.ID == "" || recordedPending.PageID <= 0 || recordedPending.FrameID < 0 || recordedPending.FrameID >= len(frames) {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := pending[recordedPending.ID]; duplicate {
			return nil, ErrBadSnapshot
		}
		if existingID, duplicatePage := pendingByPage[recordedPending.PageID]; duplicatePage && existingID != recordedPending.ID {
			return nil, ErrBadSnapshot
		}
		pending[recordedPending.ID] = &pendingPin{
			id:    recordedPending.ID,
			page:  recordedPending.PageID,
			frame: recordedPending.FrameID,
			epoch: recordedPending.Epoch,
		}
		pendingByPage[recordedPending.PageID] = recordedPending.ID
	}

	stats := snapshot.Stats
	stats.Pages = len(pages)
	stats.Frames = occupiedFrames
	stats.Pinned = 0
	for _, entry := range pages {
		if entry.pins > 0 {
			stats.Pinned++
		}
	}
	stats.Generation = snapshot.Generation
	if stats.Loads < 0 || stats.Pins < 0 || stats.Unpins < 0 || stats.Evicted < 0 || stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}

	occupiedBits, freeFrames := buildFrameIndexes(frames)
	return &restoredState{
		cfg:           cfg,
		poolID:        snapshot.PoolID,
		generation:    snapshot.Generation,
		sequence:      snapshot.Sequence,
		clock:         snapshot.Clock,
		frames:        frames,
		pages:         pages,
		pending:       pending,
		pendingByPage: pendingByPage,
		occupied:      occupiedBits,
		freeFrames:    freeFrames,
		stats:         stats,
	}, nil
}
