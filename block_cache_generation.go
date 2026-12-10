package task

import (
	"errors"
	"sort"
	"strconv"
	"sync"
)

// ErrNotImplemented marks operations that are not supported by this build.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the versioned block cache.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrKeyMissing      = errors.New("key is not present")
	ErrValueTooLarge   = errors.New("value exceeds the value limit")
	ErrKeyLimit        = errors.New("key limit reached")
	ErrBatchTooLarge   = errors.New("prefetch batch exceeds the batch limit")
	ErrTicketMissing   = errors.New("prefetch ticket is not known")
	ErrTicketLimit     = errors.New("too many prefetch tickets are outstanding")
	ErrVersionStale    = errors.New("prefetch ticket belongs to an older version")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// CacheConfig bounds one versioned block cache.
type CacheConfig struct {
	Levels      int // levels the store may place files on, at least two
	Capacity    int // cached blocks the eviction pass may leave behind
	EvictBudget int // cache entries one evict pass may inspect
	MaxKeys     int // keys the store may hold at once
	MaxValueLen int // bytes one value may carry
	MaxTickets  int // prefetch tickets that may be outstanding at once
}

// BlockFile is one immutable file of the store.
type BlockFile struct {
	ID      uint64
	Level   int
	Keys    int
	Bytes   int
	Version uint64
}

// CacheKey is one cached block as reported by the cache key view.
type CacheKey struct {
	Key     string
	Version uint64
	Hits    int64
}

// CacheEntry is the visible state of one cached block.
type CacheEntry struct {
	Key     string
	Version uint64
	Bytes   int
	Hits    int64
	Stale   bool
}

// StoreReport is the outcome of one accepted write into the memtable.
type StoreReport struct {
	Key        string
	Version    uint64
	Level      int
	File       uint64
	Bytes      int
	Revision   uint64
	Generation uint64
}

// FlushReport is the outcome of one flush.
type FlushReport struct {
	File       uint64
	Level      int
	Keys       int
	Bytes      int
	Version    uint64
	Generation uint64
}

// CompactReport is the outcome of one compaction pass.
type CompactReport struct {
	Level       int // level the pass consumed files from
	Target      int // level the merged file was placed on
	FilesBefore int
	FilesAfter  int
	Moved       int
	Evicted     int // cached blocks dropped because their version retired
	Version     uint64
	Generation  uint64
}

// LoadReport is the outcome of one cached read.
type LoadReport struct {
	Key        string
	Version    uint64
	File       uint64
	Level      int
	Bytes      int
	Hits       int64
	Miss       bool
	Generation uint64
}

// RawReport is the outcome of one direct read that bypassed the cache.
type RawReport struct {
	Key     string
	Version uint64
	File    uint64
	Level   int
	Bytes   int
}

// PrefetchTicket is one prepared two-phase prefetch.
type PrefetchTicket struct {
	ID         string
	Keys       []string
	Version    uint64
	Generation uint64
}

// PrefetchReport is the outcome of one accepted prefetch.
type PrefetchReport struct {
	Keys       int
	Cached     int
	Version    uint64
	Generation uint64
}

// EvictReport is the outcome of one bounded eviction pass.
type EvictReport struct {
	Examined   int
	Evicted    int // entries dropped to respect the capacity
	Stale      int // entries dropped because their version retired
	Entries    int // entries still cached after the pass
	BudgetLeft int
	Generation uint64
}

// CacheStats counts the activity of one versioned block cache.
type CacheStats struct {
	Keys        int
	Files       int
	Cached      int
	Hits        int64
	Misses      int64
	Loads       int64
	Compactions int64
	Evictions   int64
	Stale       int64
	Rejected    int64
	Bytes       int64
	Version     uint64
	Revision    uint64
	Generation  uint64
}

// CacheParity reconciles the cached blocks with the current file version.
type CacheParity struct {
	Cached     int
	Keys       int
	Version    uint64
	Stale      int
	Consistent bool
	Generation uint64
}

type cacheEntry struct {
	key     string
	version uint64
	data    string
	hits    int64
	order   uint64
	file    uint64
	level   int
	prev    *cacheEntry
	next    *cacheEntry
}

type blockFile struct {
	entry  BlockFile
	values map[string]string
}

type readLocation struct {
	file  uint64
	level int
}

// VersionedBlockCache arbitrates the memtable, immutable files, file version,
// block cache, prefetch tickets and operation counters.
type VersionedBlockCache struct {
	cfg CacheConfig

	mu         sync.Mutex
	generation uint64
	version    uint64
	revision   uint64
	nextFile   uint64
	nextTicket uint64
	nextOrder  uint64

	keyIndex  map[string]struct{}
	memtable  map[string]string
	files     map[uint64]*blockFile
	cache     map[string]*cacheEntry
	tickets   map[string]PrefetchTicket
	queueHead *cacheEntry
	queueTail *cacheEntry
	stats     CacheStats
}

// NewVersionedBlockCache builds an empty, usable cache with the given bounds.
func NewVersionedBlockCache(cfg CacheConfig) *VersionedBlockCache {
	return &VersionedBlockCache{
		cfg:        cfg,
		generation: 1,
		version:    1,
		nextFile:   1,
		nextTicket: 1,
		nextOrder:  1,
		keyIndex:   make(map[string]struct{}),
		memtable:   make(map[string]string),
		files:      make(map[uint64]*blockFile),
		cache:      make(map[string]*cacheEntry),
		tickets:    make(map[string]PrefetchTicket),
		stats:      CacheStats{Version: 1, Generation: 1},
	}
}

func validCacheConfig(cfg CacheConfig) bool {
	return cfg.Levels >= 2 &&
		cfg.Capacity > 0 &&
		cfg.EvictBudget > 0 &&
		cfg.MaxKeys > 0 &&
		cfg.MaxValueLen > 0 &&
		cfg.MaxTickets > 0
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func cloneStringMap(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func (c *VersionedBlockCache) advanceGenerationLocked() {
	c.generation++
	c.stats.Generation = c.generation
}

func (c *VersionedBlockCache) appendQueueLocked(entry *cacheEntry) {
	entry.prev = c.queueTail
	entry.next = nil
	if c.queueTail != nil {
		c.queueTail.next = entry
	} else {
		c.queueHead = entry
	}
	c.queueTail = entry
}

func (c *VersionedBlockCache) removeQueueLocked(entry *cacheEntry) {
	if entry.prev != nil {
		entry.prev.next = entry.next
	} else if c.queueHead == entry {
		c.queueHead = entry.next
	}
	if entry.next != nil {
		entry.next.prev = entry.prev
	} else if c.queueTail == entry {
		c.queueTail = entry.prev
	}
	entry.prev = nil
	entry.next = nil
}

func (c *VersionedBlockCache) deleteCacheEntryLocked(entry *cacheEntry) {
	if entry == nil {
		return
	}
	if current, ok := c.cache[entry.key]; ok && current == entry {
		delete(c.cache, entry.key)
	}
	c.removeQueueLocked(entry)
	c.stats.Cached = len(c.cache)
	c.stats.Bytes -= int64(len(entry.data))
	if c.stats.Bytes < 0 {
		c.stats.Bytes = 0
	}
}

func (c *VersionedBlockCache) storeLoadedLocked(key, value string, version uint64, location readLocation) *cacheEntry {
	if existing, ok := c.cache[key]; ok {
		if existing.version == version {
			c.stats.Bytes += int64(len(value) - len(existing.data))
			existing.data = value
			existing.version = version
			existing.file = location.file
			existing.level = location.level
			return existing
		}
		c.deleteCacheEntryLocked(existing)
	}

	entry := &cacheEntry{
		key:     key,
		version: version,
		data:    value,
		order:   c.nextOrder,
		file:    location.file,
		level:   location.level,
	}
	c.nextOrder++
	c.cache[key] = entry
	c.appendQueueLocked(entry)
	c.stats.Cached = len(c.cache)
	c.stats.Bytes += int64(len(value))
	return entry
}

func (c *VersionedBlockCache) writeThroughCacheLocked(key, value string) {
	entry, ok := c.cache[key]
	if !ok {
		return
	}
	c.stats.Bytes += int64(len(value) - len(entry.data))
	entry.data = value
	entry.version = c.version
	entry.file = 0
	entry.level = 0
	if c.stats.Bytes < 0 {
		c.stats.Bytes = 0
	}
}

func (c *VersionedBlockCache) resolveLocked(key string) (string, readLocation, error) {
	if value, ok := c.memtable[key]; ok {
		return value, readLocation{}, nil
	}

	var newest *blockFile
	for _, file := range c.files {
		if _, ok := file.values[key]; !ok {
			continue
		}
		if newest == nil || file.entry.ID > newest.entry.ID {
			newest = file
		}
	}
	if newest == nil {
		return "", readLocation{}, ErrKeyMissing
	}
	return newest.values[key], readLocation{file: newest.entry.ID, level: newest.entry.Level}, nil
}

// Config returns the bounds the cache was built with.
func (c *VersionedBlockCache) Config() CacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Generation reports the state generation of the cache.
func (c *VersionedBlockCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Version reports the current file version. Every compaction moves it forward.
func (c *VersionedBlockCache) Version() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.version
}

// Revision reports the current revision, advanced by every accepted write.
func (c *VersionedBlockCache) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Stats returns a copy of the activity counters.
func (c *VersionedBlockCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Keys reports every resolvable store key in ascending order.
func (c *VersionedBlockCache) Keys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.keyIndex))
	for key := range c.keyIndex {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// FileView reports files by ascending level and then ascending file ID.
func (c *VersionedBlockCache) FileView() []BlockFile {
	c.mu.Lock()
	defer c.mu.Unlock()
	files := make([]BlockFile, 0, len(c.files))
	for _, file := range c.files {
		files = append(files, file.entry)
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].Level != files[j].Level {
			return files[i].Level < files[j].Level
		}
		return files[i].ID < files[j].ID
	})
	return files
}

// CacheKeys reports every cached block in ascending key order. The returned
// slice and structs are independent copies.
func (c *VersionedBlockCache) CacheKeys() []CacheKey {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]CacheKey, 0, len(c.cache))
	for _, entry := range c.cache {
		keys = append(keys, CacheKey{
			Key:     entry.key,
			Version: entry.version,
			Hits:    entry.hits,
		})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Key < keys[j].Key })
	return keys
}

// CacheEntryOf reports one cached block as a value copy.
func (c *VersionedBlockCache) CacheEntryOf(key string) (CacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.cache[key]
	if !ok {
		return CacheEntry{}, false
	}
	return CacheEntry{
		Key:     entry.key,
		Version: entry.version,
		Bytes:   len(entry.data),
		Hits:    entry.hits,
		Stale:   entry.version != c.version,
	}, true
}

// Get resolves one key from the memtable first and then the newest file. It
// never touches the block cache or operation counters.
func (c *VersionedBlockCache) Get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	value, _, err := c.resolveLocked(key)
	if err != nil {
		return "", false
	}
	return value, true
}

// Configure replaces the bounds without changing stored data. Every bound
// must be positive and Levels must be at least two.
func (c *VersionedBlockCache) Configure(cfg CacheConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validCacheConfig(cfg) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.advanceGenerationLocked()
	c.stats.Version = c.version
	return nil
}

// Put writes one key into the memtable. Existing keys may be overwritten.
func (c *VersionedBlockCache) Put(key, value string) (StoreReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if key == "" {
		c.stats.Rejected++
		return StoreReport{}, ErrInvalidArgument
	}
	if value == "" {
		c.stats.Rejected++
		return StoreReport{}, ErrInvalidArgument
	}
	if len(value) > c.cfg.MaxValueLen {
		c.stats.Rejected++
		return StoreReport{}, ErrValueTooLarge
	}
	if _, exists := c.keyIndex[key]; !exists && len(c.keyIndex) >= c.cfg.MaxKeys {
		c.stats.Rejected++
		return StoreReport{}, ErrKeyLimit
	}

	c.keyIndex[key] = struct{}{}
	c.memtable[key] = value
	c.revision++
	c.stats.Keys = len(c.keyIndex)
	c.stats.Revision = c.revision
	c.writeThroughCacheLocked(key, value)

	return StoreReport{
		Key:        key,
		Version:    c.version,
		Level:      0,
		File:       0,
		Bytes:      len(value),
		Revision:   c.revision,
		Generation: c.generation,
	}, nil
}

// Flush turns the non-empty memtable into one immutable level-zero file.
func (c *VersionedBlockCache) Flush() (FlushReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.memtable) == 0 {
		return FlushReport{Version: c.version, Generation: c.generation}, nil
	}

	values := cloneStringMap(c.memtable)
	bytes := 0
	for _, value := range values {
		bytes += len(value)
	}
	fileID := c.nextFile
	c.nextFile++
	file := &blockFile{
		entry: BlockFile{
			ID:      fileID,
			Level:   0,
			Keys:    len(values),
			Bytes:   bytes,
			Version: c.version,
		},
		values: values,
	}
	c.files[fileID] = file
	c.memtable = make(map[string]string)

	for key := range values {
		if entry, ok := c.cache[key]; ok && entry.version == c.version {
			entry.file = fileID
			entry.level = 0
		}
	}

	c.stats.Files = len(c.files)
	c.advanceGenerationLocked()
	return FlushReport{
		File:       fileID,
		Level:      0,
		Keys:       len(values),
		Bytes:      bytes,
		Version:    c.version,
		Generation: c.generation,
	}, nil
}

// Compact merges all files in the shallowest compactable level into the next
// level, advances the file version and removes retired cache blocks.
func (c *VersionedBlockCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var sourceLevel int
	var sourceIDs []uint64
	for level := 0; level+1 < c.cfg.Levels; level++ {
		ids := make([]uint64, 0)
		for id, file := range c.files {
			if file.entry.Level == level {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			sourceLevel = level
			sourceIDs = ids
			break
		}
	}
	if sourceIDs == nil {
		return CompactReport{Version: c.version, Generation: c.generation}, nil
	}

	filesBefore := len(c.files)
	merged := make(map[string]string)
	mergedBytes := 0
	for _, fileID := range sourceIDs {
		file := c.files[fileID]
		for key, value := range file.values {
			if previous, ok := merged[key]; ok {
				mergedBytes -= len(previous)
			}
			merged[key] = value
			mergedBytes += len(value)
		}
	}

	newVersion := c.version + 1
	newFileID := c.nextFile
	c.nextFile++
	c.files[newFileID] = &blockFile{
		entry: BlockFile{
			ID:      newFileID,
			Level:   sourceLevel + 1,
			Keys:    len(merged),
			Bytes:   mergedBytes,
			Version: newVersion,
		},
		values: merged,
	}
	for _, fileID := range sourceIDs {
		delete(c.files, fileID)
	}

	stale := 0
	for _, entry := range c.cache {
		if entry.version != newVersion {
			stale++
			c.deleteCacheEntryLocked(entry)
		}
	}

	c.version = newVersion
	c.stats.Version = c.version
	c.stats.Files = len(c.files)
	c.stats.Cached = len(c.cache)
	c.stats.Stale += int64(stale)
	c.stats.Compactions++
	c.advanceGenerationLocked()

	return CompactReport{
		Level:       sourceLevel,
		Target:      sourceLevel + 1,
		FilesBefore: filesBefore,
		FilesAfter:  len(c.files),
		Moved:       len(sourceIDs),
		Evicted:     stale,
		Version:     c.version,
		Generation:  c.generation,
	}, nil
}

// Read returns a value through the versioned block cache.
func (c *VersionedBlockCache) Read(key string) (string, LoadReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if key == "" {
		c.stats.Rejected++
		return "", LoadReport{}, ErrInvalidArgument
	}

	if entry, ok := c.cache[key]; ok && entry.version == c.version {
		entry.hits++
		c.stats.Hits++
		return entry.data, LoadReport{
			Key:        key,
			Version:    entry.version,
			File:       entry.file,
			Level:      entry.level,
			Bytes:      len(entry.data),
			Hits:       entry.hits,
			Miss:       false,
			Generation: c.generation,
		}, nil
	}

	value, location, err := c.resolveLocked(key)
	if err != nil {
		c.stats.Rejected++
		return "", LoadReport{}, err
	}

	entry := c.storeLoadedLocked(key, value, c.version, location)
	c.stats.Misses++
	c.stats.Loads++
	return value, LoadReport{
		Key:        key,
		Version:    entry.version,
		File:       entry.file,
		Level:      entry.level,
		Bytes:      len(value),
		Hits:       0,
		Miss:       true,
		Generation: c.generation,
	}, nil
}

// ReadRaw reads the current value directly and never fills the cache.
func (c *VersionedBlockCache) ReadRaw(key string) (string, RawReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if key == "" {
		c.stats.Rejected++
		return "", RawReport{}, ErrInvalidArgument
	}
	value, location, err := c.resolveLocked(key)
	if err != nil {
		c.stats.Rejected++
		return "", RawReport{}, err
	}
	return value, RawReport{
		Key:     key,
		Version: c.version,
		File:    location.file,
		Level:   location.level,
		Bytes:   len(value),
	}, nil
}

// BeginPrefetch records a batch bound to the current file version.
func (c *VersionedBlockCache) BeginPrefetch(keys []string) (PrefetchTicket, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(keys) == 0 {
		c.stats.Rejected++
		return PrefetchTicket{}, ErrInvalidArgument
	}
	if len(keys) > c.cfg.MaxKeys {
		c.stats.Rejected++
		return PrefetchTicket{}, ErrBatchTooLarge
	}
	for _, key := range keys {
		if key == "" {
			c.stats.Rejected++
			return PrefetchTicket{}, ErrInvalidArgument
		}
	}
	if len(c.tickets) >= c.cfg.MaxTickets {
		c.stats.Rejected++
		return PrefetchTicket{}, ErrTicketLimit
	}

	id := strconv.FormatUint(c.nextTicket, 10)
	c.nextTicket++
	storedKeys := cloneStrings(keys)
	ticket := PrefetchTicket{
		ID:         id,
		Keys:       cloneStrings(keys),
		Version:    c.version,
		Generation: c.generation,
	}
	c.tickets[id] = PrefetchTicket{
		ID:         id,
		Keys:       storedKeys,
		Version:    c.version,
		Generation: c.generation,
	}
	return ticket, nil
}

// CommitPrefetch loads a still-current ticket's unique keys into the cache.
func (c *VersionedBlockCache) CommitPrefetch(ticket PrefetchTicket) (PrefetchReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stored, ok := c.tickets[ticket.ID]
	if !ok {
		c.stats.Rejected++
		return PrefetchReport{}, ErrTicketMissing
	}
	if stored.Version != c.version {
		c.stats.Rejected++
		return PrefetchReport{}, ErrVersionStale
	}

	uniqueKeys := uniqueStrings(stored.Keys)
	type loadedValue struct {
		key      string
		value    string
		location readLocation
	}
	loaded := make([]loadedValue, 0, len(uniqueKeys))
	for _, key := range uniqueKeys {
		if key == "" {
			c.stats.Rejected++
			return PrefetchReport{}, ErrInvalidArgument
		}
		value, location, err := c.resolveLocked(key)
		if err != nil {
			c.stats.Rejected++
			return PrefetchReport{}, err
		}
		loaded = append(loaded, loadedValue{key: key, value: value, location: location})
	}

	for _, item := range loaded {
		c.storeLoadedLocked(item.key, item.value, c.version, item.location)
	}
	delete(c.tickets, stored.ID)

	return PrefetchReport{
		Keys:       len(stored.Keys),
		Cached:     len(loaded),
		Version:    c.version,
		Generation: c.generation,
	}, nil
}

// AbortPrefetch removes one outstanding ticket.
func (c *VersionedBlockCache) AbortPrefetch(ticket PrefetchTicket) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.tickets[ticket.ID]; !ok {
		c.stats.Rejected++
		return ErrTicketMissing
	}
	delete(c.tickets, ticket.ID)
	return nil
}

// Evict performs one bounded oldest-first pass: retired blocks first, then
// capacity overflow.
func (c *VersionedBlockCache) Evict() (EvictReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	budget := c.cfg.EvictBudget
	if budget < 0 {
		budget = 0
	}
	report := EvictReport{BudgetLeft: budget, Generation: c.generation, Entries: len(c.cache)}
	if len(c.cache) == 0 {
		return report, nil
	}
	if len(c.cache) <= c.cfg.Capacity {
		return report, nil
	}

	limit := budget
	if limit > len(c.cache) {
		limit = len(c.cache)
	}
	window := make([]*cacheEntry, 0, limit)
	for entry := c.queueHead; entry != nil && len(window) < limit; entry = entry.next {
		window = append(window, entry)
	}
	report.Examined = len(window)

	stale := 0
	for _, entry := range window {
		if entry.version != c.version {
			c.deleteCacheEntryLocked(entry)
			stale++
			c.stats.Stale++
		}
	}

	evicted := 0
	for _, entry := range window {
		if entry.version != c.version {
			continue
		}
		if len(c.cache) <= c.cfg.Capacity {
			break
		}
		if _, ok := c.cache[entry.key]; !ok {
			continue
		}
		c.deleteCacheEntryLocked(entry)
		evicted++
		c.stats.Evictions++
	}

	if stale+evicted > 0 {
		c.advanceGenerationLocked()
	}
	report.Evicted = evicted
	report.Stale = stale
	report.Entries = len(c.cache)
	report.BudgetLeft = budget - report.Examined
	report.Generation = c.generation
	return report, nil
}

// Verify reconciles cache map, key index, byte counter, versions and capacity.
func (c *VersionedBlockCache) Verify() (CacheParity, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stale := 0
	bytesTotal := int64(0)
	consistent := c.stats.Cached == len(c.cache) &&
		c.stats.Keys == len(c.keyIndex) &&
		c.stats.Version == c.version &&
		len(c.cache) <= c.cfg.Capacity

	for key, entry := range c.cache {
		bytesTotal += int64(len(entry.data))
		if entry.version != c.version {
			stale++
		}
		if entry.key != key || c.cache[key] != entry {
			consistent = false
		}
	}
	if c.stats.Bytes != bytesTotal {
		consistent = false
	}
	if stale != 0 {
		consistent = false
	}

	storeKeys := make(map[string]struct{}, len(c.keyIndex))
	for key := range c.memtable {
		storeKeys[key] = struct{}{}
	}
	for _, file := range c.files {
		for key := range file.values {
			storeKeys[key] = struct{}{}
		}
	}
	if len(storeKeys) != len(c.keyIndex) {
		consistent = false
	} else {
		for key := range c.keyIndex {
			if _, ok := storeKeys[key]; !ok {
				consistent = false
				break
			}
		}
	}

	return CacheParity{
		Cached:     len(c.cache),
		Keys:       len(c.keyIndex),
		Version:    c.version,
		Stale:      stale,
		Consistent: consistent,
		Generation: c.generation,
	}, nil
}
