package task

import (
	"encoding/json"
	"errors"
	"math"
	"sync"
)

// Errors reported while opening frames, resolving glyph keys, rasterizing
// pending keys and exchanging snapshots.
var (
	ErrInvalidConfig = errors.New("invalid glyph config")
	ErrInvalidFrame  = errors.New("invalid glyph frame")
	ErrNoFrame       = errors.New("glyph frame not begun")
	ErrInvalidKey    = errors.New("invalid glyph key")
	ErrInvalidPhase  = errors.New("invalid subpixel phase")
	ErrInvalidChain  = errors.New("invalid fallback chain")
	ErrAtlasFull     = errors.New("glyph atlas full")
	ErrBadSnapshot   = errors.New("malformed glyph snapshot")
)

// GlyphConfig carries the atlas page layout and the hard limits.
type GlyphConfig struct {
	Pages              int
	SlotsPerPage       int
	MaxRastersPerFrame int
	MaxFallbackDepth   int
}

// GlyphKey is the four part key of one glyph placement.
type GlyphKey struct {
	Font   int
	Size   int
	Glyph  int
	PhaseX int
	PhaseY int
}

// SlotRef identifies one atlas slot together with its generation.
type SlotRef struct {
	Page       int
	Slot       int
	Generation uint32
}

// GlyphSource tells where a resolved glyph bitmap came from.
type GlyphSource int

// Glyph resolution sources.
const (
	SourceExact GlyphSource = iota
	SourceNearestPhase
	SourceFallback
	SourcePlaceholder
)

// ResolvedGlyph is the outcome of one glyph request.
type ResolvedGlyph struct {
	Key           GlyphKey
	Slot          SlotRef
	Source        GlyphSource
	FallbackDepth int
	HasSlot       bool
}

// GlyphStats reports the counters of the cache.
type GlyphStats struct {
	Frame        int
	Requests     int
	Hits         int
	Misses       int
	Rasterized   int
	Fallbacks    int
	Placeholders int
	Reclaimed    int
	Pending      int
}

const (
	snapshotMagic    = "gsb-glyph-cache-phase"
	snapshotVersion  = 1
	phaseBucketCount = 4
)

// glyphIdentity is the font/size/glyph part shared by every subpixel phase.
type glyphIdentity struct {
	Font  int
	Size  int
	Glyph int
}

// phasePoint is a quarter-pixel bucket pair.
type phasePoint struct {
	X int
	Y int
}

// slotRecord is one atlas slot: its published key, monotonic generation and
// the frame that owns the published bitmap.
type slotRecord struct {
	key        GlyphKey
	generation uint32
	frame      int
	occupied   bool
}

// snapshotSlot is one serialized atlas slot, including retired generation
// counters so a restored cache keeps stale references invalid.
type snapshotSlot struct {
	Page       int      `json:"page"`
	Slot       int      `json:"slot"`
	Key        GlyphKey `json:"key"`
	Generation uint32   `json:"generation"`
	Frame      int      `json:"frame"`
	Occupied   bool     `json:"occupied"`
}

// snapshotPayload is the fully detached serializable state of the cache.
type snapshotPayload struct {
	Magic     string         `json:"magic"`
	Version   int            `json:"version"`
	Config    GlyphConfig    `json:"config"`
	Frame     int            `json:"frame"`
	FrameOpen bool           `json:"frameOpen"`
	Watermark int            `json:"watermark"`
	Chains    map[int][]int  `json:"chains"`
	Slots     []snapshotSlot `json:"slots"`
	Pending   []GlyphKey     `json:"pending"`
	Stats     GlyphStats     `json:"stats"`
}

// GlyphCachePhase owns the page tables, slot generations, residency map,
// pending raster table and fallback chains. Every exported method is safe for
// concurrent use; a single mutex serializes all state transitions and no
// method spawns goroutines, channels or timers.
type GlyphCachePhase struct {
	cfg GlyphConfig
	mu  sync.Mutex

	frameOpen bool
	frame     int
	watermark int

	pages [][]slotRecord

	// residency maps every exactly published five-part key to its slot ref.
	residency map[GlyphKey]SlotRef
	// phaseIndex groups resident quarter phases by font/size/glyph so the
	// nearest-phase substitute is an O(phases) lookup instead of a full scan.
	phaseIndex map[glyphIdentity]map[phasePoint]SlotRef

	// pendingSet deduplicates queued keys; pendingQueue is the FIFO raster
	// order and always mirrors pendingSet.
	pendingSet   map[GlyphKey]struct{}
	pendingQueue []GlyphKey

	chains map[int][]int

	stats GlyphStats
}

// NewGlyphCachePhase builds an empty cache with the given page layout and
// limits. The config is not validated here so callers can construct a cache
// and observe ErrInvalidConfig from BeginFrame/Rasterize.
func NewGlyphCachePhase(cfg GlyphConfig) *GlyphCachePhase {
	cache := &GlyphCachePhase{
		cfg:        cfg,
		residency:  make(map[GlyphKey]SlotRef),
		phaseIndex: make(map[glyphIdentity]map[phasePoint]SlotRef),
		pendingSet: make(map[GlyphKey]struct{}),
		chains:     make(map[int][]int),
	}
	cache.layoutPagesLocked()
	return cache
}

// Config returns the page layout and limits the cache was built with (or the
// config restored from a snapshot).
func (c *GlyphCachePhase) Config() GlyphConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func configValid(cfg GlyphConfig) bool {
	return cfg.Pages > 0 &&
		cfg.SlotsPerPage > 0 &&
		cfg.MaxRastersPerFrame > 0 &&
		cfg.MaxFallbackDepth > 0
}

// keyValid enforces the five-part key contract: non-negative font/glyph,
// positive size and quarter-bucket phase coordinates in [0,4).
func keyValid(key GlyphKey) bool {
	return key.Font >= 0 &&
		key.Size > 0 &&
		key.Glyph >= 0 &&
		key.PhaseX >= 0 && key.PhaseX < phaseBucketCount &&
		key.PhaseY >= 0 && key.PhaseY < phaseBucketCount
}

func identityOf(key GlyphKey) glyphIdentity {
	return glyphIdentity{Font: key.Font, Size: key.Size, Glyph: key.Glyph}
}

// BucketPhase maps a subpixel phase in one pixel to its quarter bucket.
// Phases in [0,1) quantize by floor(phase*4); 1.0, negative and NaN are
// invalid because the phase is a fractional pixel offset.
func (c *GlyphCachePhase) BucketPhase(phase float64) (int, error) {
	if math.IsNaN(phase) || phase < 0 || phase >= 1 {
		return 0, ErrInvalidPhase
	}
	bucket := int(phase * phaseBucketCount)
	if bucket < 0 {
		bucket = 0
	}
	if bucket >= phaseBucketCount {
		bucket = phaseBucketCount - 1
	}
	return bucket, nil
}

// BeginFrame opens one frame whose requests may reference atlas slots. Frame
// numbers must be non-negative and strictly increasing across BeginFrame
// calls.
func (c *GlyphCachePhase) BeginFrame(frame int) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !configValid(c.cfg) {
		return ErrInvalidConfig
	}
	if frame < 0 {
		return ErrInvalidFrame
	}
	if c.frameOpen && frame <= c.frame {
		return ErrInvalidFrame
	}

	c.frameOpen = true
	c.frame = frame
	c.stats.Frame = frame
	return nil
}

// Request resolves one glyph key, queueing a raster task on a miss. The
// deterministic resolution order is:
//  1. exact resident key            -> SourceExact
//  2. exact key already queued       -> SourcePlaceholder (queued once)
//  3. nearest resident phase bucket  -> SourceNearestPhase (no new task)
//  4. exact key in a fallback font   -> SourceFallback (depth 1-based)
//  5. otherwise enqueue once         -> SourcePlaceholder
func (c *GlyphCachePhase) Request(key GlyphKey) (ResolvedGlyph, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.frameOpen {
		return ResolvedGlyph{}, ErrNoFrame
	}
	if !keyValid(key) {
		return ResolvedGlyph{}, ErrInvalidKey
	}

	c.stats.Requests++

	if ref, ok := c.residency[key]; ok {
		c.stats.Hits++
		return ResolvedGlyph{Key: key, Slot: ref, Source: SourceExact, HasSlot: true}, nil
	}

	if _, queued := c.pendingSet[key]; queued {
		c.stats.Misses++
		c.stats.Placeholders++
		return ResolvedGlyph{Key: key, Source: SourcePlaceholder}, nil
	}

	if ref, ok := c.nearestPhaseLocked(key); ok {
		c.stats.Misses++
		return ResolvedGlyph{Key: key, Slot: ref, Source: SourceNearestPhase, HasSlot: true}, nil
	}

	if depth, ref, ok := c.fallbackLocked(key); ok {
		c.stats.Misses++
		c.stats.Fallbacks++
		return ResolvedGlyph{
			Key:           key,
			Slot:          ref,
			Source:        SourceFallback,
			FallbackDepth: depth,
			HasSlot:       true,
		}, nil
	}

	c.pendingSet[key] = struct{}{}
	c.pendingQueue = append(c.pendingQueue, key)
	c.stats.Misses++
	c.stats.Placeholders++
	return ResolvedGlyph{Key: key, Source: SourcePlaceholder}, nil
}

// nearestPhaseLocked returns the resident quarter-phase bucket closest to
// key for the same font/size/glyph. Distance is squared bucket Euclidean
// distance; ties resolve to the lexicographically smallest point so
// substitution is deterministic and matches the independent oracle. The
// caller must hold c.mu.
func (c *GlyphCachePhase) nearestPhaseLocked(key GlyphKey) (SlotRef, bool) {
	candidates := c.phaseIndex[identityOf(key)]
	if len(candidates) == 0 {
		return SlotRef{}, false
	}

	bestRef := SlotRef{}
	bestPoint := phasePoint{}
	bestDistance := 0
	have := false

	for point, ref := range candidates {
		dx := point.X - key.PhaseX
		dy := point.Y - key.PhaseY
		distance := dx*dx + dy*dy
		switch {
		case !have:
			have = true
		case distance < bestDistance:
		case distance > bestDistance:
			continue
		case point.X > bestPoint.X || (point.X == bestPoint.X && point.Y > bestPoint.Y):
			continue
		}
		bestDistance = distance
		bestPoint = point
		bestRef = ref
	}
	return bestRef, have
}

// fallbackLocked resolves key through the installed font chain using the
// exact size/glyph/phase. The returned depth is 1-based and the first chain
// font with an exact resident glyph wins. The caller must hold c.mu.
func (c *GlyphCachePhase) fallbackLocked(key GlyphKey) (int, SlotRef, bool) {
	for index, font := range c.chains[key.Font] {
		candidate := key
		candidate.Font = font
		if ref, ok := c.residency[candidate]; ok {
			return index + 1, ref, true
		}
	}
	return 0, SlotRef{}, false
}

// Rasterize publishes queued glyphs inside the per-call raster budget. It
// walks the FIFO queue and stops at the first allocation failure; the
// blocked head key and every later key remain queued for the next call.
func (c *GlyphCachePhase) Rasterize() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.frameOpen {
		return 0, ErrNoFrame
	}
	if !configValid(c.cfg) {
		return 0, ErrInvalidConfig
	}
	if len(c.pages) == 0 {
		c.layoutPagesLocked()
	}

	published := 0
	for published < c.cfg.MaxRastersPerFrame && len(c.pendingQueue) > 0 {
		key := c.pendingQueue[0]
		ref, err := c.allocateSlotLocked(key)
		if err != nil {
			return published, err
		}
		c.publishLocked(key, ref)

		c.pendingQueue = c.pendingQueue[1:]
		delete(c.pendingSet, key)
		c.stats.Rasterized++
		published++
	}
	return published, nil
}

func (c *GlyphCachePhase) layoutPagesLocked() {
	c.pages = make([][]slotRecord, c.cfg.Pages)
	for page := range c.pages {
		c.pages[page] = make([]slotRecord, c.cfg.SlotsPerPage)
	}
}

// allocateSlotLocked hands out a never-used free slot first (page-major,
// slot-minor), then reclaims the lowest-index occupied slot whose owning
// frame has been released by the watermark. Reclamation is lazy: Release only
// advances the watermark and actual eviction happens here, exactly one slot
// per allocation.
func (c *GlyphCachePhase) allocateSlotLocked(key GlyphKey) (SlotRef, error) {
	for page := 0; page < c.cfg.Pages; page++ {
		for slot := 0; slot < c.cfg.SlotsPerPage; slot++ {
			if !c.pages[page][slot].occupied {
				return c.bindSlotLocked(page, slot, key), nil
			}
		}
	}

	for page := 0; page < c.cfg.Pages; page++ {
		for slot := 0; slot < c.cfg.SlotsPerPage; slot++ {
			record := &c.pages[page][slot]
			if record.occupied && record.frame <= c.watermark {
				c.evictSlotLocked(page, slot)
				return c.bindSlotLocked(page, slot, key), nil
			}
		}
	}

	return SlotRef{}, ErrAtlasFull
}

// bindSlotLocked publishes key into a slot and advances its generation, so
// every reuse invalidates every older SlotRef for that coordinate.
func (c *GlyphCachePhase) bindSlotLocked(page, slot int, key GlyphKey) SlotRef {
	record := &c.pages[page][slot]
	record.generation++
	record.key = key
	record.frame = c.frame
	record.occupied = true
	return SlotRef{Page: page, Slot: slot, Generation: record.generation}
}

// evictSlotLocked removes the published key from every index and marks the
// slot free. The generation is deliberately retained so the next bind gives
// the slot a fresh generation.
func (c *GlyphCachePhase) evictSlotLocked(page, slot int) {
	record := &c.pages[page][slot]
	if !record.occupied {
		return
	}

	oldKey := record.key
	delete(c.residency, oldKey)
	if points, ok := c.phaseIndex[identityOf(oldKey)]; ok {
		delete(points, phasePoint{X: oldKey.PhaseX, Y: oldKey.PhaseY})
		if len(points) == 0 {
			delete(c.phaseIndex, identityOf(oldKey))
		}
	}

	record.occupied = false
	record.key = GlyphKey{}
	record.frame = 0
	c.stats.Reclaimed++
}

// publishLocked inserts a freshly rasterized key into the exact residency and
// the phase index.
func (c *GlyphCachePhase) publishLocked(key GlyphKey, ref SlotRef) {
	c.residency[key] = ref
	identity := identityOf(key)
	points, ok := c.phaseIndex[identity]
	if !ok {
		points = make(map[phasePoint]SlotRef)
		c.phaseIndex[identity] = points
	}
	points[phasePoint{X: key.PhaseX, Y: key.PhaseY}] = ref
}

// Residency returns the slot of one exactly resident glyph key.
func (c *GlyphCachePhase) Residency(key GlyphKey) (SlotRef, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ref, ok := c.residency[key]
	return ref, ok
}

// SlotKey returns the key and generation of one atlas slot coordinate.
func (c *GlyphCachePhase) SlotKey(page, slot int) (GlyphKey, uint32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if page < 0 || page >= len(c.pages) || slot < 0 || slot >= c.cfg.SlotsPerPage {
		return GlyphKey{}, 0, false
	}
	record := c.pages[page][slot]
	if !record.occupied {
		return GlyphKey{}, 0, false
	}
	return record.key, record.generation, true
}

// Validate reports whether a slot reference still names the currently
// published generation of its coordinate.
func (c *GlyphCachePhase) Validate(ref SlotRef) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ref.Page < 0 || ref.Page >= len(c.pages) || ref.Slot < 0 || ref.Slot >= c.cfg.SlotsPerPage {
		return false
	}
	record := c.pages[ref.Page][ref.Slot]
	return record.occupied && record.generation == ref.Generation
}

// SetFallbackChain installs the fallback font order for one primary font. The
// primary font must be non-negative and the chain length must not exceed
// MaxFallbackDepth. The chain is copied so later caller mutation cannot reach
// the cache; a nil/empty chain disables fallback for that font.
func (c *GlyphCachePhase) SetFallbackChain(font int, chain []int) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if font < 0 {
		return ErrInvalidChain
	}
	if len(chain) > c.cfg.MaxFallbackDepth {
		return ErrInvalidChain
	}

	copied := make([]int, len(chain))
	copy(copied, chain)
	c.chains[font] = copied
	return nil
}

// Release retires every frame up to the given frame so their slots become
// reclaimable. It only advances the monotonic watermark; slots are evicted
// lazily when allocation needs room.
func (c *GlyphCachePhase) Release(frame int) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if frame < 0 {
		return ErrInvalidFrame
	}
	if frame > c.watermark {
		c.watermark = frame
	}
	return nil
}

// Pending returns how many distinct keys wait for rasterization.
func (c *GlyphCachePhase) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pendingSet)
}

// Stats reports the counters of the cache, with the live pending count.
func (c *GlyphCachePhase) Stats() GlyphStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Pending = len(c.pendingSet)
	return stats
}

// Snapshot exports the page tables, slot generations, residency map, pending
// table, watermark, fallback chains and stats as a self-describing JSON
// document. All state is copied into a detached DTO under the lock; encoding
// happens outside the lock so JSON cost never blocks the request hot path.
func (c *GlyphCachePhase) Snapshot() ([]byte, error) {
	c.mu.Lock()
	payload := c.buildSnapshotLocked()
	c.mu.Unlock()

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// buildSnapshotLocked copies the live state into a serializable DTO. The
// caller must hold c.mu.
func (c *GlyphCachePhase) buildSnapshotLocked() snapshotPayload {
	payload := snapshotPayload{
		Magic:     snapshotMagic,
		Version:   snapshotVersion,
		Config:    c.cfg,
		Frame:     c.frame,
		FrameOpen: c.frameOpen,
		Watermark: c.watermark,
		Chains:    make(map[int][]int, len(c.chains)),
		Slots:     make([]snapshotSlot, 0, c.cfg.Pages*c.cfg.SlotsPerPage),
		Pending:   append([]GlyphKey(nil), c.pendingQueue...),
		Stats:     c.stats,
	}
	payload.Stats.Pending = len(c.pendingSet)

	for font, chain := range c.chains {
		payload.Chains[font] = append([]int(nil), chain...)
	}
	for page := range c.pages {
		for slot := range c.pages[page] {
			record := c.pages[page][slot]
			payload.Slots = append(payload.Slots, snapshotSlot{
				Page:       page,
				Slot:       slot,
				Key:        record.key,
				Generation: record.generation,
				Frame:      record.frame,
				Occupied:   record.occupied,
			})
		}
	}
	return payload
}

// Restore replaces the whole cache state from a snapshot. The document is
// decoded and fully validated into fresh local structures before the live
// state is touched, so a malformed snapshot leaves the cache unchanged.
func (c *GlyphCachePhase) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Magic != snapshotMagic ||
		payload.Version != snapshotVersion ||
		!configValid(payload.Config) ||
		payload.Frame < 0 ||
		payload.Watermark < 0 {
		return ErrBadSnapshot
	}

	slotCount := payload.Config.Pages * payload.Config.SlotsPerPage
	if len(payload.Slots) != slotCount {
		return ErrBadSnapshot
	}

	pages := make([][]slotRecord, payload.Config.Pages)
	for page := range pages {
		pages[page] = make([]slotRecord, payload.Config.SlotsPerPage)
	}

	residency := make(map[GlyphKey]SlotRef)
	phaseIndex := make(map[glyphIdentity]map[phasePoint]SlotRef)
	slotCoords := make(map[[2]int]struct{}, len(payload.Slots))

	for _, slot := range payload.Slots {
		if slot.Page < 0 || slot.Page >= payload.Config.Pages ||
			slot.Slot < 0 || slot.Slot >= payload.Config.SlotsPerPage ||
			slot.Frame < 0 {
			return ErrBadSnapshot
		}
		coordinate := [2]int{slot.Page, slot.Slot}
		if _, duplicate := slotCoords[coordinate]; duplicate {
			return ErrBadSnapshot
		}
		slotCoords[coordinate] = struct{}{}

		if slot.Occupied {
			if !keyValid(slot.Key) || slot.Generation == 0 {
				return ErrBadSnapshot
			}
			ref := SlotRef{Page: slot.Page, Slot: slot.Slot, Generation: slot.Generation}
			if _, exists := residency[slot.Key]; exists {
				return ErrBadSnapshot
			}
			residency[slot.Key] = ref

			identity := identityOf(slot.Key)
			points, ok := phaseIndex[identity]
			if !ok {
				points = make(map[phasePoint]SlotRef)
				phaseIndex[identity] = points
			}
			points[phasePoint{X: slot.Key.PhaseX, Y: slot.Key.PhaseY}] = ref
		}

		pages[slot.Page][slot.Slot] = slotRecord{
			key:        slot.Key,
			generation: slot.Generation,
			frame:      slot.Frame,
			occupied:   slot.Occupied,
		}
	}

	pendingSet := make(map[GlyphKey]struct{}, len(payload.Pending))
	pendingQueue := make([]GlyphKey, 0, len(payload.Pending))
	pendingSeen := make(map[GlyphKey]struct{}, len(payload.Pending))
	for _, key := range payload.Pending {
		if !keyValid(key) {
			return ErrBadSnapshot
		}
		if _, duplicate := pendingSeen[key]; duplicate {
			return ErrBadSnapshot
		}
		pendingSeen[key] = struct{}{}
		if _, resident := residency[key]; resident {
			continue
		}
		pendingSet[key] = struct{}{}
		pendingQueue = append(pendingQueue, key)
	}

	chains := make(map[int][]int, len(payload.Chains))
	for font, chain := range payload.Chains {
		if font < 0 || len(chain) > payload.Config.MaxFallbackDepth {
			return ErrBadSnapshot
		}
		copied := make([]int, len(chain))
		copy(copied, chain)
		chains[font] = copied
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = payload.Config
	c.frameOpen = payload.FrameOpen
	c.frame = payload.Frame
	c.watermark = payload.Watermark
	c.pages = pages
	c.residency = residency
	c.phaseIndex = phaseIndex
	c.pendingSet = pendingSet
	c.pendingQueue = pendingQueue
	c.chains = chains
	c.stats = payload.Stats
	return nil
}

// Reset drops the frame, page tables, residency, pending keys and stats but
// keeps the configured layout and limits and the installed fallback policy.
func (c *GlyphCachePhase) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.frameOpen = false
	c.frame = 0
	c.watermark = 0
	c.layoutPagesLocked()
	c.residency = make(map[GlyphKey]SlotRef)
	c.phaseIndex = make(map[glyphIdentity]map[phasePoint]SlotRef)
	c.pendingSet = make(map[GlyphKey]struct{})
	c.pendingQueue = nil
	c.stats = GlyphStats{}
}
