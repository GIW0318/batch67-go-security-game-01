package task

import (
	"errors"
	"sync"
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

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	clock      int
	frames     []frameSlot
	pages      map[int]*pageEntry
	pending    map[string]*pendingPin
	stats      PoolStats
}

// NewPinnedFramePool builds an empty pool with the given bounds. The pool
// starts at generation 1, with every frame free, no resident page and no
// prepared pin.
func NewPinnedFramePool(cfg PoolConfig) *PinnedFramePool {
	frames := make([]frameSlot, cfg.Frames)
	return &PinnedFramePool{
		cfg:        cfg,
		generation: 1,
		frames:     frames,
		pages:      make(map[int]*pageEntry),
		pending:    make(map[string]*pendingPin),
		stats:      PoolStats{Generation: 1},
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
	used := 0
	for _, frame := range p.frames {
		if frame.page > 0 {
			used++
		}
	}
	return used
}

// PinnedPages reports how many distinct pages are pinned.
func (p *PinnedFramePool) PinnedPages() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pinnedLocked()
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
	view := make([]FrameInfo, 0, len(p.frames))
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
	for pageID, entry := range p.pages {
		if entry.frame < 0 || entry.frame >= len(p.frames) || p.frames[entry.frame].page != pageID {
			audit.Consistent = false
		}
		if entry.pins < 0 {
			audit.Consistent = false
		}
	}
	for _, frame := range p.frames {
		if frame.page == 0 {
			continue
		}
		if _, ok := p.pages[frame.page]; !ok {
			audit.Consistent = false
		}
	}
	return audit
}

// Configure replaces the bounds without touching frames, resident pages or
// prepared pins. Every bound must be positive and the frame ceiling must not
// fall below the number of occupied frames. Shrinking the pin or budget bounds
// is accepted. A successful configuration advances the generation.
func (p *PinnedFramePool) Configure(cfg PoolConfig) error {
	return errNotImplemented
}

// Load copies one payload into the lowest free frame and makes the page
// resident. The page identifier must be positive, the payload must not be empty
// and must fit one frame, the page must not already be resident and a free
// frame must exist. Loading bumps the frame epoch and advances the generation.
func (p *PinnedFramePool) Load(pageID int, payload []byte) (FrameInfo, error) {
	return FrameInfo{}, errNotImplemented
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
	return PinReceipt{}, errNotImplemented
}

// Unpin lowers the pin count of one resident page by one. A page without a
// raised pin count reports ErrNotPinned. An accepted unpin advances the
// generation.
func (p *PinnedFramePool) Unpin(pageID int) (PinReceipt, error) {
	return PinReceipt{}, errNotImplemented
}

// BeginPin prepares a pin without changing the visible frame table or the pin
// counts: it records the frame and frame epoch the page occupies. A page may
// have only one preparation open and at most MaxPending preparations may be
// open at once. Preparation does not advance the generation.
func (p *PinnedFramePool) BeginPin(pageID int) (PinToken, error) {
	return PinToken{}, errNotImplemented
}

// CommitPin applies one prepared pin. The page must still be resident in the
// recorded frame at the recorded epoch; a page that was evicted or reloaded
// since the preparation is rejected with ErrPinStale and the pool is left
// untouched. An accepted commit advances the generation.
func (p *PinnedFramePool) CommitPin(token PinToken) (PinReceipt, error) {
	return PinReceipt{}, errNotImplemented
}

// AbortPin drops one prepared pin and releases its slot.
func (p *PinnedFramePool) AbortPin(token PinToken) error {
	return errNotImplemented
}

// Evict inspects at most EvictBudget occupied frames starting at the clock
// hand and clears every frame that holds no pin. Pinned frames are skipped and
// counted. Clearing a frame bumps its epoch and moves the clock hand. A pass
// that clears at least one frame advances the generation once. A prepared pin
// does not protect a frame; its commit has to re-check the frame afterwards.
func (p *PinnedFramePool) Evict() (EvictReport, error) {
	return EvictReport{}, errNotImplemented
}

// Reset drops every frame, every resident page, every pin, every preparation
// and every counter, and returns the pool to an empty state. The generation
// advances.
func (p *PinnedFramePool) Reset() error {
	return errNotImplemented
}

// Snapshot exports the whole pool as opaque bytes. The payload carries the
// bounds, the clock hand, the frame contents and epochs, the pin counts and the
// counters.
func (p *PinnedFramePool) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole pool state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot. A snapshot that names a
// page in a frame whose live epoch has moved past the recorded epoch is
// rejected with ErrSnapshotReused because the frame has been reused since the
// snapshot. Every rejected restore leaves the live pool untouched.
func (p *PinnedFramePool) Restore(data []byte) error {
	return errNotImplemented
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
