package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

const casMaxInt64 = int64(1<<63 - 1)

// Errors reported by the build cache.
var (
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrInvalidConfig        = errors.New("invalid config")
	ErrBadSnapshot          = errors.New("malformed snapshot")
	ErrNotFound             = errors.New("blob not found")
	ErrArtifactSizeConflict = errors.New("digest stored with a different size")
	ErrCacheByteCeiling     = errors.New("byte budget exceeded")
	ErrBudgetUnderUsed      = errors.New("budget below used bytes")
	ErrArtifactSlotsFull    = errors.New("blob table limit reached")
	ErrHolderAlreadyPinned  = errors.New("holder already pins blob")
	ErrHolderNotPinned      = errors.New("holder does not pin blob")
)

// CacheConfig bounds one cache.
type CacheConfig struct {
	MaxBytes int64
	MaxBlobs int
}

// Blob describes one content addressed build artifact.
type Blob struct {
	Digest    string
	MediaType string
	Size      int64
	Refs      int
	Pinned    bool
}

// CacheStats counts the activity of one cache.
type CacheStats struct {
	Puts      int   `json:"puts"`
	Gets      int   `json:"gets"`
	Hits      int   `json:"hits"`
	Misses    int   `json:"misses"`
	Pins      int   `json:"pins"`
	Unpins    int   `json:"unpins"`
	GCs       int   `json:"gcs"`
	Evicted   int   `json:"evicted"`
	Rejected  int   `json:"rejected"`
	Blobs     int   `json:"blobs"`
	Pinned    int   `json:"pinned"`
	BytesUsed int64 `json:"bytes_used"`
	Budget    int64 `json:"budget"`
}

// GCResult reports one mark-and-sweep pass.
type GCResult struct {
	Evicted    []string
	FreedBytes int64
	Generation uint64
	Remaining  int
}

// VerifyReport reports the recomputed accounting of the cache.
type VerifyReport struct {
	Blobs      int
	Pinned     int
	Refs       int
	BytesUsed  int64
	Budget     int64
	Generation uint64
	Consistent bool
}

// BlobSnapshotEntry is the serialized form of one blob.
type BlobSnapshotEntry struct {
	Digest    string `json:"digest"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	Refs      int    `json:"refs"`
	Pinned    bool   `json:"pinned"`
}

// PinSnapshotEntry is the serialized form of one holder lease.
type PinSnapshotEntry struct {
	Digest string `json:"digest"`
	Holder string `json:"holder"`
}

// CacheSnapshot is the serialized form written by Snapshot and accepted by
// Restore.
type CacheSnapshot struct {
	Version    int                 `json:"version"`
	Generation uint64              `json:"generation"`
	Budget     int64               `json:"budget"`
	ByteUsed   int64               `json:"byte_used"`
	Blobs      []BlobSnapshotEntry `json:"blobs"`
	Pins       []PinSnapshotEntry  `json:"pins"`
	Stats      CacheStats          `json:"stats"`
}

// CASBuildCache stores build artifacts by digest with byte and pin accounting.
type CASBuildCache struct {
	cfg        CacheConfig
	mu         sync.Mutex
	generation uint64
	blobs      map[string]*blobRecord
	pins       map[string]map[string]bool
	stats      CacheStats

	// bytesUsed mirrors the sum of blob sizes so capacity checks are O(1).
	// It is always kept in sync with blobs by every state transition.
	bytesUsed   int64
	pinnedCount int
	// unpinned indexes the blobs that currently have no holder lease. GC only
	// walks this set, so protected blobs never enter the sweep.
	unpinned map[string]struct{}
}

// blobRecord is the immutable part of one cached artifact.
type blobRecord struct {
	digest    string
	mediaType string
	size      int64
}

// NewCASBuildCache builds a usable, empty cache with the given bounds.
func NewCASBuildCache(cfg CacheConfig) *CASBuildCache {
	return &CASBuildCache{
		cfg:      cfg,
		blobs:    make(map[string]*blobRecord),
		pins:     make(map[string]map[string]bool),
		unpinned: make(map[string]struct{}),
	}
}

// blobView derives the exported view of one stored artifact. References are
// always read from the holder set, never stored as a mutable counter.
func (c *CASBuildCache) blobView(digest string) Blob {
	rec := c.blobs[digest]
	refs := len(c.pins[digest])
	return Blob{
		Digest:    rec.digest,
		MediaType: rec.mediaType,
		Size:      rec.size,
		Refs:      refs,
		Pinned:    refs > 0,
	}
}

// derivedStats returns the activity counters together with the cached
// table-derived values.
func (c *CASBuildCache) derivedStats() CacheStats {
	stats := c.stats
	stats.Blobs = len(c.blobs)
	stats.Pinned = c.pinnedCount
	stats.BytesUsed = c.bytesUsed
	stats.Budget = c.cfg.MaxBytes
	return stats
}

// Config returns the bounds the cache was built with.
func (c *CASBuildCache) Config() CacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds without dropping stored blobs.
func (c *CASBuildCache) Configure(cfg CacheConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cfg.MaxBytes <= 0 || cfg.MaxBlobs <= 0 {
		c.stats.Rejected++
		return ErrInvalidConfig
	}
	if cfg.MaxBytes < c.bytesUsed {
		c.stats.Rejected++
		return ErrInvalidConfig
	}
	if cfg.MaxBlobs < len(c.blobs) {
		c.stats.Rejected++
		return ErrInvalidConfig
	}
	c.cfg = cfg
	return nil
}

// SetBudget replaces the byte budget.
func (c *CASBuildCache) SetBudget(bytes int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if bytes <= 0 {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	if bytes < c.bytesUsed {
		c.stats.Rejected++
		return ErrBudgetUnderUsed
	}
	c.cfg.MaxBytes = bytes
	return nil
}

// Put stores one artifact and returns its accounting view.
func (c *CASBuildCache) Put(blob Blob) (Blob, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if blob.Digest == "" || blob.Size <= 0 {
		c.stats.Rejected++
		return Blob{}, ErrInvalidArgument
	}
	if rec, ok := c.blobs[blob.Digest]; ok {
		if rec.size != blob.Size {
			c.stats.Rejected++
			return Blob{}, ErrArtifactSizeConflict
		}
		c.stats.Puts++
		return c.blobView(blob.Digest), nil
	}
	if c.cfg.MaxBytes <= 0 || blob.Size > c.cfg.MaxBytes-c.bytesUsed {
		c.stats.Rejected++
		return Blob{}, ErrCacheByteCeiling
	}
	if c.cfg.MaxBlobs <= 0 || len(c.blobs) >= c.cfg.MaxBlobs {
		c.stats.Rejected++
		return Blob{}, ErrArtifactSlotsFull
	}

	c.blobs[blob.Digest] = &blobRecord{
		digest:    blob.Digest,
		mediaType: blob.MediaType,
		size:      blob.Size,
	}
	c.bytesUsed += blob.Size
	c.unpinned[blob.Digest] = struct{}{}
	c.stats.Puts++
	return c.blobView(blob.Digest), nil
}

// Get returns one stored artifact.
func (c *CASBuildCache) Get(digest string) (Blob, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Gets++
	if _, ok := c.blobs[digest]; !ok {
		c.stats.Misses++
		return Blob{}, ErrNotFound
	}
	c.stats.Hits++
	return c.blobView(digest), nil
}

// Pin registers one holder lease on a stored artifact.
func (c *CASBuildCache) Pin(digest, holder string) (Blob, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if holder == "" {
		c.stats.Rejected++
		return Blob{}, ErrInvalidArgument
	}
	if _, ok := c.blobs[digest]; !ok {
		c.stats.Rejected++
		return Blob{}, ErrNotFound
	}
	holders := c.pins[digest]
	if holders != nil && holders[holder] {
		c.stats.Rejected++
		return Blob{}, ErrHolderAlreadyPinned
	}
	if holders == nil {
		holders = make(map[string]bool)
		c.pins[digest] = holders
	}
	holders[holder] = true
	delete(c.unpinned, digest)
	if len(holders) == 1 {
		c.pinnedCount++
	}
	c.stats.Pins++
	return c.blobView(digest), nil
}

// Unpin removes one holder lease from a stored artifact.
func (c *CASBuildCache) Unpin(digest, holder string) (Blob, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.blobs[digest]; !ok {
		c.stats.Rejected++
		return Blob{}, ErrNotFound
	}
	holders := c.pins[digest]
	if !holders[holder] {
		c.stats.Rejected++
		return Blob{}, ErrHolderNotPinned
	}
	delete(holders, holder)
	c.stats.Unpins++
	if len(holders) == 0 {
		delete(c.pins, digest)
		c.unpinned[digest] = struct{}{}
		c.pinnedCount--
	}
	return c.blobView(digest), nil
}

// GC sweeps every artifact that has no holder lease.
func (c *CASBuildCache) GC() (GCResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.generation++
	evicted := make([]string, 0)
	var freed int64
	for digest := range c.unpinned {
		rec, ok := c.blobs[digest]
		if !ok {
			delete(c.unpinned, digest)
			continue
		}
		if len(c.pins[digest]) > 0 {
			// Defensive: a protected blob is never swept or charged.
			delete(c.unpinned, digest)
			continue
		}
		delete(c.blobs, digest)
		delete(c.pins, digest)
		delete(c.unpinned, digest)
		c.bytesUsed -= rec.size
		freed += rec.size
		evicted = append(evicted, digest)
	}
	sort.Strings(evicted)
	c.stats.GCs++
	c.stats.Evicted += len(evicted)
	return GCResult{
		Evicted:    evicted,
		FreedBytes: freed,
		Generation: c.generation,
		Remaining:  len(c.blobs),
	}, nil
}

// Verify recomputes the accounting from stored blobs and holder leases.
func (c *CASBuildCache) Verify() (VerifyReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := VerifyReport{
		Budget:     c.cfg.MaxBytes,
		Generation: c.generation,
		Consistent: true,
	}
	var bytesUsed int64
	for digest, rec := range c.blobs {
		report.Blobs++
		bytesUsed += rec.size
		refs := len(c.pins[digest])
		if refs > 0 {
			report.Pinned++
		}
		report.Refs += refs
	}
	report.BytesUsed = bytesUsed

	for digest, holders := range c.pins {
		if _, ok := c.blobs[digest]; !ok {
			report.Consistent = false
		}
		for holder := range holders {
			if holder == "" {
				report.Consistent = false
			}
		}
	}
	if c.bytesUsed != bytesUsed {
		report.Consistent = false
	}
	if c.pinnedCount != report.Pinned {
		report.Consistent = false
	}
	return report, nil
}

// Lookup returns one stored artifact without touching counters.
func (c *CASBuildCache) Lookup(digest string) (Blob, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.blobs[digest]; !ok {
		return Blob{}, false
	}
	return c.blobView(digest), true
}

// Stats reports the counters of the cache.
func (c *CASBuildCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.derivedStats()
}

// Generation reports the current sweep generation.
func (c *CASBuildCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Snapshot serializes budget, usage, blobs, holder leases and counters.
func (c *CASBuildCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	snap := CacheSnapshot{
		Version:    1,
		Generation: c.generation,
		Budget:     c.cfg.MaxBytes,
		Blobs:      make([]BlobSnapshotEntry, 0, len(c.blobs)),
		Pins:       make([]PinSnapshotEntry, 0),
	}
	var byteUsed int64
	pinnedCount := 0
	for digest, rec := range c.blobs {
		refs := len(c.pins[digest])
		byteUsed += rec.size
		if refs > 0 {
			pinnedCount++
		}
		snap.Blobs = append(snap.Blobs, BlobSnapshotEntry{
			Digest:    digest,
			MediaType: rec.mediaType,
			Size:      rec.size,
			Refs:      refs,
			Pinned:    refs > 0,
		})
	}
	for digest, holders := range c.pins {
		if _, ok := c.blobs[digest]; !ok {
			continue
		}
		for holder := range holders {
			snap.Pins = append(snap.Pins, PinSnapshotEntry{Digest: digest, Holder: holder})
		}
	}
	snap.ByteUsed = byteUsed
	stats := c.stats
	stats.Blobs = len(c.blobs)
	stats.Pinned = pinnedCount
	stats.BytesUsed = byteUsed
	stats.Budget = c.cfg.MaxBytes
	snap.Stats = stats
	c.mu.Unlock()

	sort.Slice(snap.Blobs, func(i, j int) bool {
		return snap.Blobs[i].Digest < snap.Blobs[j].Digest
	})
	sort.Slice(snap.Pins, func(i, j int) bool {
		if snap.Pins[i].Digest != snap.Pins[j].Digest {
			return snap.Pins[i].Digest < snap.Pins[j].Digest
		}
		return snap.Pins[i].Holder < snap.Pins[j].Holder
	})
	return json.Marshal(snap)
}

// Restore replaces the whole cache state with one snapshot atomically.
func (c *CASBuildCache) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap CacheSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != 1 || snap.Budget <= 0 {
		return ErrBadSnapshot
	}

	blobs := make(map[string]*blobRecord, len(snap.Blobs))
	refsByDigest := make(map[string]int, len(snap.Blobs))
	var byteUsed int64
	for _, entry := range snap.Blobs {
		if entry.Digest == "" || entry.Size <= 0 || entry.Refs < 0 {
			return ErrBadSnapshot
		}
		if entry.Pinned != (entry.Refs > 0) {
			return ErrBadSnapshot
		}
		if _, exists := blobs[entry.Digest]; exists {
			return ErrBadSnapshot
		}
		if byteUsed > casMaxInt64-entry.Size {
			return ErrBadSnapshot
		}
		byteUsed += entry.Size
		blobs[entry.Digest] = &blobRecord{
			digest:    entry.Digest,
			mediaType: entry.MediaType,
			size:      entry.Size,
		}
		refsByDigest[entry.Digest] = entry.Refs
	}
	if snap.ByteUsed != byteUsed || snap.ByteUsed > snap.Budget {
		return ErrBadSnapshot
	}

	pins := make(map[string]map[string]bool, len(blobs))
	for _, entry := range snap.Pins {
		if entry.Holder == "" {
			return ErrBadSnapshot
		}
		if _, ok := blobs[entry.Digest]; !ok {
			return ErrBadSnapshot
		}
		holders := pins[entry.Digest]
		if holders == nil {
			holders = make(map[string]bool)
			pins[entry.Digest] = holders
		}
		if holders[entry.Holder] {
			return ErrBadSnapshot
		}
		holders[entry.Holder] = true
	}

	unpinned := make(map[string]struct{}, len(blobs))
	pinnedCount := 0
	for digest := range blobs {
		refs := len(pins[digest])
		if refs != refsByDigest[digest] {
			return ErrBadSnapshot
		}
		if refs == 0 {
			unpinned[digest] = struct{}{}
		} else {
			pinnedCount++
		}
	}

	stats := snap.Stats
	stats.Blobs = len(blobs)
	stats.Pinned = pinnedCount
	stats.BytesUsed = byteUsed
	stats.Budget = snap.Budget

	c.mu.Lock()
	generation := c.generation
	if snap.Generation > generation {
		generation = snap.Generation
	}
	if generation == ^uint64(0) {
		c.generation = generation
	} else {
		c.generation = generation + 1
	}
	c.cfg.MaxBytes = snap.Budget
	c.blobs = blobs
	c.pins = pins
	c.unpinned = unpinned
	c.bytesUsed = byteUsed
	c.pinnedCount = pinnedCount
	c.stats = stats
	c.mu.Unlock()
	return nil
}
