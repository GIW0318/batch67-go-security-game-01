package task

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the edge cache.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrEntryMissing    = errors.New("cache entry is not present")
	ErrTagMissing      = errors.New("tag is not in the index")
	ErrEntryLimit      = errors.New("entry capacity reached")
	ErrTagLimit        = errors.New("tag capacity reached")
	ErrBudget          = errors.New("byte budget exhausted")
	ErrEntryBytes      = errors.New("response exceeds the entry size limit")
	ErrPurgeStale      = errors.New("tag was purged while the response was in flight")
	ErrTicketMissing   = errors.New("fetch ticket is not known")
	ErrCacheClosed     = errors.New("cache is closed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// States reported by State.
const (
	CacheOpen   = "open"
	CacheClosed = "closed"
)

// CacheConfig bounds one edge cache.
type CacheConfig struct {
	TagCapacity   int   // tags the index may hold
	EntryCapacity int   // keys one tag index entry may hold
	ByteBudget    int64 // bytes shared by the tag index and the entry table
	TagOverhead   int64 // bytes one tag index entry costs
	MaxEntryBytes int64 // largest response one entry may carry
	CompactBudget int   // tags one compaction pass may examine
}

// CacheEntry is the visible state of one cached response.
type CacheEntry struct {
	Key     string
	Tag     string
	Version uint64
	Bytes   int
	Fetches int64
}

// FetchReport is the outcome of one cache lookup that may fill the cache.
type FetchReport struct {
	Key        string
	Tag        string
	Hit        bool
	Filled     bool
	Bytes      int
	Version    uint64
	Generation uint64
}

// FetchTicket identifies one origin fetch that has not been stored yet.
type FetchTicket struct {
	ID  string
	Key string
	Tag string
}

// PurgeReport is the outcome of one accepted purge.
type PurgeReport struct {
	Tag        string
	Key        string
	Purged     int
	Bytes      int64
	Generation uint64
}

// CompactReport is the outcome of one bounded tag index compaction.
type CompactReport struct {
	Examined   int
	Removed    int
	Bytes      int64
	BudgetLeft int
	TagsBefore int
	TagsAfter  int
	Generation uint64
}

// TagStat is the visible state of one tag index entry.
type TagStat struct {
	Tag     string
	Entries int
	Bytes   int64
}

// CacheStats counts the activity of one cache.
type CacheStats struct {
	Entries       int
	Tags          int
	Bytes         int64
	Hits          int64
	Misses        int64
	Fetches       int64
	Stores        int64
	Purges        int64
	PurgedEntries int64
	Compactions   int64
	Rejected      int64
	Generation    uint64
}

// IntegrityReport reconciles the entry table, the tag index and the byte
// counter.
type IntegrityReport struct {
	Entries    int
	Tags       int
	Bytes      int64
	EntryBytes int64
	TagBytes   int64
	Expected   int64
	Consistent bool
	Generation uint64
}

// cacheEntry is one cached response plus its body.
type cacheEntry struct {
	record CacheEntry
	body   []byte
}

// tagEntry is one tag index entry plus the keys it holds.
type tagEntry struct {
	name     string
	keys     map[string]struct{}
	bytes    int64
	overhead int64
	stamp    uint64
}

// fetchTicket is one prepared origin fetch bound to the tag purge stamp and
// the entry version observed when the fetch began.
type fetchTicket struct {
	ticket   FetchTicket
	stamp    uint64
	keyStamp uint64
	version  uint64
}

const snapshotMagic = "GSBECP01"
const snapshotFormatVersion uint16 = 1
const snapshotHeaderSize = 24

type snapshotTag struct {
	Name     string   `json:"name"`
	Keys     []string `json:"keys"`
	Bytes    int64    `json:"bytes"`
	Overhead int64    `json:"overhead"`
	Stamp    uint64   `json:"stamp"`
}

type snapshotEntry struct {
	Key     string `json:"key"`
	Tag     string `json:"tag"`
	Version uint64 `json:"version"`
	Bytes   int    `json:"bytes"`
	Fetches int64  `json:"fetches"`
	Body    []byte `json:"body"`
}

type snapshotTicket struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Tag      string `json:"tag"`
	Stamp    uint64 `json:"stamp"`
	KeyStamp uint64 `json:"key_stamp"`
	Version  uint64 `json:"version"`
}

type snapshotData struct {
	Format     int               `json:"format"`
	Config     CacheConfig       `json:"config"`
	Generation uint64            `json:"generation"`
	Sequence   uint64            `json:"sequence"`
	CompactPos int               `json:"compact_pos"`
	Bytes      int64             `json:"bytes"`
	Stats      CacheStats        `json:"stats"`
	Tags       []snapshotTag     `json:"tags"`
	Entries    []snapshotEntry   `json:"entries"`
	Tickets    []snapshotTicket  `json:"tickets"`
	TagStamps  map[string]uint64 `json:"tag_stamps"`
	KeyStamps  map[string]uint64 `json:"key_stamps"`
}

// TaggedCache is an edge cache with a tag index. One entry table, one tag
// index, one byte counter, one purge stamp per tag and one generation are
// shared by every fetch, store, purge and compaction pass.
type TaggedCache struct {
	cfg CacheConfig

	mu         sync.Mutex
	state      string
	generation uint64
	sequence   uint64
	compactPos int

	entries   map[string]*cacheEntry
	tags      map[string]*tagEntry
	tagOrder  []string
	bytes     int64
	tickets   map[string]*fetchTicket
	tagStamps map[string]uint64
	keyStamps map[string]uint64

	stats CacheStats
}

// NewTaggedCache builds an empty, open cache with the given bounds. The cache
// starts at generation 1 with an empty entry table, an empty tag index and no
// bytes charged against the budget.
func NewTaggedCache(cfg CacheConfig) *TaggedCache {
	return &TaggedCache{
		cfg:        cfg,
		state:      CacheOpen,
		generation: 1,
		entries:    make(map[string]*cacheEntry),
		tags:       make(map[string]*tagEntry),
		tickets:    make(map[string]*fetchTicket),
		tagStamps:  make(map[string]uint64),
		keyStamps:  make(map[string]uint64),
		stats:      CacheStats{Generation: 1},
	}
}

func validCacheConfig(cfg CacheConfig) bool {
	return cfg.TagCapacity > 0 &&
		cfg.EntryCapacity > 0 &&
		cfg.ByteBudget > 0 &&
		cfg.TagOverhead > 0 &&
		cfg.MaxEntryBytes > 0 &&
		cfg.CompactBudget > 0
}

func cloneBytes(body []byte) []byte {
	return append(make([]byte, 0, len(body)), body...)
}

func sortedStringSet(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func stringSetFromMap[V any](m map[string]V) map[string]struct{} {
	result := make(map[string]struct{}, len(m))
	for key := range m {
		result[key] = struct{}{}
	}
	return result
}

func (c *TaggedCache) ensureOpenLocked() error {
	if c.state != CacheOpen {
		return ErrCacheClosed
	}
	return nil
}

func (c *TaggedCache) advanceGenerationLocked() {
	c.generation++
	c.stats.Generation = c.generation
}

func (c *TaggedCache) currentTagStampLocked(tag string) uint64 {
	if index := c.tags[tag]; index != nil {
		return index.stamp
	}
	return c.tagStamps[tag]
}

func (c *TaggedCache) bumpKeyStampLocked(key string) {
	c.keyStamps[key]++
}

func (c *TaggedCache) removeTagOrderAtLocked(index int) {
	c.tagOrder = append(c.tagOrder[:index], c.tagOrder[index+1:]...)
}

// Config returns the bounds the cache was built with.
func (c *TaggedCache) Config() CacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// State reports whether the cache is open or closed.
func (c *TaggedCache) State() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// EntryCount reports how many entries the table holds.
func (c *TaggedCache) EntryCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// TagCount reports how many tags the index holds, including empty tags that a
// purge left behind.
func (c *TaggedCache) TagCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.tags)
}

// Bytes reports how many bytes the cache charges against the budget: every
// response plus one fixed overhead per tag index entry.
func (c *TaggedCache) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// Budget reports the configured byte budget.
func (c *TaggedCache) Budget() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.ByteBudget
}

// Generation reports the current cache generation.
func (c *TaggedCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Stats returns the counters of the cache.
func (c *TaggedCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Entries = len(c.entries)
	stats.Tags = len(c.tags)
	stats.Bytes = c.bytes
	stats.Generation = c.generation
	return stats
}

// Configure replaces the bounds without touching entries, tags, bytes or the
// generation of the content. Every bound must be positive and the new budget
// may not be smaller than the bytes already charged. A successful
// configuration advances the generation.
func (c *TaggedCache) Configure(cfg CacheConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return err
	}
	if !validCacheConfig(cfg) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	if cfg.ByteBudget < c.bytes {
		c.stats.Rejected++
		return ErrBudget
	}
	c.cfg = cfg
	c.advanceGenerationLocked()
	return nil
}

// commitStoreLocked validates capacity and budget and applies one entry, tag
// membership and byte ledger change as one state transition. It does not update
// activity counters or the generation; callers own those.
func (c *TaggedCache) commitStoreLocked(key, tag string, body []byte) (CacheEntry, error) {
	bodyLength := len(body)
	newBytes := int64(bodyLength)

	existing, keyExists := c.entries[key]
	var oldBytes int64
	var oldVersion uint64
	if keyExists {
		oldBytes = int64(existing.record.Bytes)
		oldVersion = existing.record.Version
	}

	targetTag := c.tags[tag]
	newTag := targetTag == nil

	sameTag := keyExists && existing.record.Tag == tag
	if !sameTag {
		targetKeyCount := 0
		if targetTag != nil {
			targetKeyCount = len(targetTag.keys)
		}
		if targetKeyCount >= c.cfg.EntryCapacity {
			return CacheEntry{}, ErrEntryLimit
		}
	}
	if newTag && len(c.tags) >= c.cfg.TagCapacity {
		return CacheEntry{}, ErrTagLimit
	}

	projectedBytes := c.bytes + newBytes
	if keyExists {
		projectedBytes -= oldBytes
	}
	if newTag {
		projectedBytes += c.cfg.TagOverhead
	}
	if projectedBytes > c.cfg.ByteBudget {
		return CacheEntry{}, ErrBudget
	}

	if keyExists && !sameTag {
		oldTag := c.tags[existing.record.Tag]
		if oldTag != nil {
			delete(oldTag.keys, key)
			oldTag.bytes -= oldBytes
		}
	}

	nextVersion := uint64(1)
	if keyExists {
		nextVersion = oldVersion + 1
	}

	if newTag {
		targetTag = &tagEntry{
			name:     tag,
			keys:     map[string]struct{}{key: {}},
			bytes:    newBytes,
			overhead: c.cfg.TagOverhead,
			stamp:    c.tagStamps[tag],
		}
		c.tags[tag] = targetTag
		c.tagOrder = append(c.tagOrder, tag)
	} else {
		targetTag.keys[key] = struct{}{}
		if sameTag {
			targetTag.bytes += newBytes - oldBytes
		} else {
			targetTag.bytes += newBytes
		}
	}

	c.bytes = projectedBytes
	record := CacheEntry{
		Key:     key,
		Tag:     targetTag.name,
		Version: nextVersion,
		Bytes:   bodyLength,
	}
	c.entries[key] = &cacheEntry{record: record, body: cloneBytes(body)}
	return record, nil
}

// Fetch serves one request. A present key is a hit and returns the stored
// response. A missing key is a miss: the canonical origin response for the
// key is stored under the given tag and returned.
func (c *TaggedCache) Fetch(key, tag string) ([]byte, FetchReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return nil, FetchReport{}, err
	}
	if key == "" || tag == "" {
		c.stats.Rejected++
		return nil, FetchReport{}, ErrInvalidArgument
	}

	if entry, ok := c.entries[key]; ok {
		c.stats.Fetches++
		c.stats.Hits++
		entry.record.Fetches++
		return cloneBytes(entry.body), FetchReport{
			Key:        entry.record.Key,
			Tag:        entry.record.Tag,
			Hit:        true,
			Bytes:      entry.record.Bytes,
			Version:    entry.record.Version,
			Generation: c.generation,
		}, nil
	}

	c.stats.Fetches++
	c.stats.Misses++
	originBody := []byte("origin:" + key)
	if int64(len(originBody)) > c.cfg.MaxEntryBytes {
		c.stats.Rejected++
		return nil, FetchReport{}, ErrEntryBytes
	}

	entry, err := c.commitStoreLocked(key, tag, originBody)
	if err != nil {
		c.stats.Rejected++
		return nil, FetchReport{}, err
	}
	c.stats.Stores++
	c.advanceGenerationLocked()

	return originBody, FetchReport{
		Key:        entry.Key,
		Tag:        entry.Tag,
		Filled:     true,
		Bytes:      entry.Bytes,
		Version:    entry.Version,
		Generation: c.generation,
	}, nil
}

// FetchIfPresent serves one request without ever filling the cache.
func (c *TaggedCache) FetchIfPresent(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	entry.record.Fetches++
	return cloneBytes(entry.body), true
}

// BeginFetch prepares one origin fetch and binds it to the current purge stamp.
func (c *TaggedCache) BeginFetch(key, tag string) (FetchTicket, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return FetchTicket{}, err
	}
	if key == "" || tag == "" {
		c.stats.Rejected++
		return FetchTicket{}, ErrInvalidArgument
	}

	c.sequence++
	ticket := FetchTicket{ID: fmt.Sprintf("fetch-%d", c.sequence), Key: key, Tag: tag}
	var observedVersion uint64
	if entry, ok := c.entries[key]; ok {
		observedVersion = entry.record.Version
	}
	c.tickets[ticket.ID] = &fetchTicket{
		ticket:   ticket,
		stamp:    c.currentTagStampLocked(tag),
		keyStamp: c.keyStamps[key],
		version:  observedVersion,
	}
	return ticket, nil
}

// CompleteFetch stores a prepared origin response unless its tag or key was
// cleared after the fetch began.
func (c *TaggedCache) CompleteFetch(ticket FetchTicket, body []byte) (CacheEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return CacheEntry{}, err
	}
	prepared, ok := c.tickets[ticket.ID]
	if !ok {
		c.stats.Rejected++
		return CacheEntry{}, ErrTicketMissing
	}
	if len(body) == 0 {
		c.stats.Rejected++
		return CacheEntry{}, ErrInvalidArgument
	}
	if int64(len(body)) > c.cfg.MaxEntryBytes {
		c.stats.Rejected++
		return CacheEntry{}, ErrEntryBytes
	}

	if prepared.stamp != c.currentTagStampLocked(prepared.ticket.Tag) ||
		prepared.keyStamp != c.keyStamps[prepared.ticket.Key] {
		delete(c.tickets, ticket.ID)
		c.stats.Rejected++
		return CacheEntry{}, ErrPurgeStale
	}

	entry, err := c.commitStoreLocked(prepared.ticket.Key, prepared.ticket.Tag, body)
	if err != nil {
		c.stats.Rejected++
		return CacheEntry{}, err
	}
	delete(c.tickets, ticket.ID)
	c.stats.Stores++
	c.advanceGenerationLocked()
	return entry, nil
}

// Store inserts or replaces one response under one tag.
func (c *TaggedCache) Store(key, tag string, body []byte) (CacheEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return CacheEntry{}, err
	}
	if key == "" || tag == "" {
		c.stats.Rejected++
		return CacheEntry{}, ErrInvalidArgument
	}
	if len(body) == 0 {
		c.stats.Rejected++
		return CacheEntry{}, ErrInvalidArgument
	}
	if int64(len(body)) > c.cfg.MaxEntryBytes {
		c.stats.Rejected++
		return CacheEntry{}, ErrEntryBytes
	}

	entry, err := c.commitStoreLocked(key, tag, body)
	if err != nil {
		c.stats.Rejected++
		return CacheEntry{}, err
	}
	c.stats.Stores++
	c.advanceGenerationLocked()
	return entry, nil
}

// Lookup reports one cached entry without serving its body.
func (c *TaggedCache) Lookup(key string) (CacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return CacheEntry{}, false
	}
	return entry.record, true
}

// PurgeTag clears every response cached under one tag while retaining the
// empty tag index entry until compaction.
func (c *TaggedCache) PurgeTag(tag string) (PurgeReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return PurgeReport{}, err
	}
	if tag == "" {
		c.stats.Rejected++
		return PurgeReport{}, ErrInvalidArgument
	}
	index := c.tags[tag]
	if index == nil {
		c.stats.Rejected++
		return PurgeReport{}, ErrTagMissing
	}

	removed := 0
	var released int64
	for key := range index.keys {
		if entry, ok := c.entries[key]; ok {
			released += int64(entry.record.Bytes)
		}
		delete(c.entries, key)
		c.bumpKeyStampLocked(key)
		removed++
	}

	c.bytes -= released
	index.bytes = 0
	index.keys = make(map[string]struct{})

	stamp := c.tagStamps[index.name] + 1
	c.tagStamps[index.name] = stamp
	index.stamp = stamp

	c.stats.Purges++
	c.stats.PurgedEntries += int64(removed)
	c.advanceGenerationLocked()

	return PurgeReport{
		Tag:        index.name,
		Purged:     removed,
		Bytes:      released,
		Generation: c.generation,
	}, nil
}

// PurgeKey clears one response and removes it from its tag index entry.
func (c *TaggedCache) PurgeKey(key string) (PurgeReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return PurgeReport{}, err
	}
	if key == "" {
		c.stats.Rejected++
		return PurgeReport{}, ErrInvalidArgument
	}
	entry, ok := c.entries[key]
	if !ok {
		c.stats.Rejected++
		return PurgeReport{}, ErrEntryMissing
	}

	tagName := entry.record.Tag
	released := int64(entry.record.Bytes)
	delete(c.entries, key)
	if index := c.tags[tagName]; index != nil {
		delete(index.keys, key)
		index.bytes -= released
	}
	c.bytes -= released
	c.bumpKeyStampLocked(key)

	c.stats.Purges++
	c.stats.PurgedEntries++
	c.advanceGenerationLocked()

	return PurgeReport{
		Tag:        tagName,
		Key:        key,
		Purged:     1,
		Bytes:      released,
		Generation: c.generation,
	}, nil
}

// TagStat reports one tag index entry, including an empty purged tag.
func (c *TaggedCache) TagStat(tag string) (TagStat, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	index, ok := c.tags[tag]
	if !ok {
		return TagStat{}, false
	}
	return TagStat{Tag: index.name, Entries: len(index.keys), Bytes: index.bytes}, true
}

// TagKeys reports the keys held by one tag in ascending order.
func (c *TaggedCache) TagKeys(tag string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	index, ok := c.tags[tag]
	if !ok {
		return nil
	}
	return sortedStringSet(index.keys)
}

// Tags reports every tag in the index in ascending order.
func (c *TaggedCache) Tags() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedStringSet(stringSetFromMap(c.tags))
}

// Keys reports every cached key in ascending order.
func (c *TaggedCache) Keys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedStringSet(stringSetFromMap(c.entries))
}

// Compact examines at most CompactBudget tags and reclaims empty tag records.
func (c *TaggedCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return CompactReport{}, err
	}

	tagsBefore := len(c.tags)
	examinationBudget := c.cfg.CompactBudget
	passLimit := examinationBudget
	if passLimit > tagsBefore {
		passLimit = tagsBefore
	}
	if passLimit < 0 {
		passLimit = 0
	}

	examined := 0
	removed := 0
	var releasedBytes int64
	for examined < passLimit && len(c.tagOrder) > 0 {
		index := c.compactPos % len(c.tagOrder)
		name := c.tagOrder[index]
		tag := c.tags[name]
		examined++

		if tag == nil {
			c.removeTagOrderAtLocked(index)
			continue
		}
		if len(tag.keys) == 0 && tag.bytes == 0 {
			releasedBytes += tag.overhead
			c.bytes -= tag.overhead
			delete(c.tags, name)
			c.removeTagOrderAtLocked(index)
			removed++
			continue
		}
		c.compactPos = (index + 1) % len(c.tagOrder)
	}

	c.stats.Compactions++
	report := CompactReport{
		Examined:   examined,
		Removed:    removed,
		Bytes:      releasedBytes,
		BudgetLeft: examinationBudget - examined,
		TagsBefore: tagsBefore,
		TagsAfter:  len(c.tags),
		Generation: c.generation,
	}
	if removed > 0 {
		c.advanceGenerationLocked()
		report.Generation = c.generation
	}
	return report, nil
}

// Integrity reconciles the entry table, tag index and byte counter.
func (c *TaggedCache) Integrity() (IntegrityReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return IntegrityReport{}, err
	}

	entryBytes := int64(0)
	tagResponseBytes := make(map[string]int64, len(c.tags))
	for key, entry := range c.entries {
		entryBytes += int64(entry.record.Bytes)
		if int64(len(entry.body)) == int64(entry.record.Bytes) && entry.record.Key == key {
			tagResponseBytes[entry.record.Tag] += int64(entry.record.Bytes)
		}
	}

	tagOverhead := int64(0)
	consistent := true
	for name, index := range c.tags {
		tagOverhead += index.overhead
		if index.name != name || index.bytes != tagResponseBytes[name] {
			consistent = false
		}
		for key := range index.keys {
			entry, ok := c.entries[key]
			if !ok || entry.record.Tag != name {
				consistent = false
			}
		}
	}
	for key, entry := range c.entries {
		index, ok := c.tags[entry.record.Tag]
		if !ok {
			consistent = false
			continue
		}
		if _, ok := index.keys[key]; !ok {
			consistent = false
		}
		if int64(len(entry.body)) != int64(entry.record.Bytes) {
			consistent = false
		}
	}

	expected := entryBytes + tagOverhead
	if c.bytes != expected {
		consistent = false
	}
	return IntegrityReport{
		Entries:    len(c.entries),
		Tags:       len(c.tags),
		Bytes:      c.bytes,
		EntryBytes: entryBytes,
		TagBytes:   tagOverhead,
		Expected:   expected,
		Consistent: consistent,
		Generation: c.generation,
	}, nil
}

// Reset drops every entry, tag, ticket and counter and returns to an empty
// state. The generation advances.
func (c *TaggedCache) Reset() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return err
	}

	c.entries = make(map[string]*cacheEntry)
	c.tags = make(map[string]*tagEntry)
	c.tagOrder = nil
	c.bytes = 0
	c.tickets = make(map[string]*fetchTicket)
	c.tagStamps = make(map[string]uint64)
	c.keyStamps = make(map[string]uint64)
	c.compactPos = 0
	c.sequence = 0
	c.stats = CacheStats{}
	c.advanceGenerationLocked()
	return nil
}

// Close marks the cache closed. Closing twice is rejected.
func (c *TaggedCache) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == CacheClosed {
		c.stats.Rejected++
		return ErrCacheClosed
	}
	c.state = CacheClosed
	return nil
}

func (c *TaggedCache) buildSnapshotLocked() snapshotData {
	tags := make([]snapshotTag, 0, len(c.tagOrder))
	for _, name := range c.tagOrder {
		index := c.tags[name]
		if index == nil {
			continue
		}
		keys := make([]string, 0, len(index.keys))
		for key := range index.keys {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		tags = append(tags, snapshotTag{
			Name:     index.name,
			Keys:     keys,
			Bytes:    index.bytes,
			Overhead: index.overhead,
			Stamp:    index.stamp,
		})
	}

	entryKeys := make([]string, 0, len(c.entries))
	for key := range c.entries {
		entryKeys = append(entryKeys, key)
	}
	sort.Strings(entryKeys)
	entries := make([]snapshotEntry, 0, len(entryKeys))
	for _, key := range entryKeys {
		entry := c.entries[key]
		entries = append(entries, snapshotEntry{
			Key:     entry.record.Key,
			Tag:     entry.record.Tag,
			Version: entry.record.Version,
			Bytes:   entry.record.Bytes,
			Fetches: entry.record.Fetches,
			Body:    entry.body,
		})
	}

	ticketIDs := make([]string, 0, len(c.tickets))
	for id := range c.tickets {
		ticketIDs = append(ticketIDs, id)
	}
	sort.Strings(ticketIDs)
	tickets := make([]snapshotTicket, 0, len(ticketIDs))
	for _, id := range ticketIDs {
		prepared := c.tickets[id]
		tickets = append(tickets, snapshotTicket{
			ID:       prepared.ticket.ID,
			Key:      prepared.ticket.Key,
			Tag:      prepared.ticket.Tag,
			Stamp:    prepared.stamp,
			KeyStamp: prepared.keyStamp,
			Version:  prepared.version,
		})
	}

	tagStamps := make(map[string]uint64, len(c.tagStamps))
	for tag, stamp := range c.tagStamps {
		tagStamps[tag] = stamp
	}
	keyStamps := make(map[string]uint64, len(c.keyStamps))
	for key, stamp := range c.keyStamps {
		keyStamps[key] = stamp
	}

	stats := c.stats
	stats.Generation = c.generation
	return snapshotData{
		Format:     int(snapshotFormatVersion),
		Config:     c.cfg,
		Generation: c.generation,
		Sequence:   c.sequence,
		CompactPos: c.compactPos,
		Bytes:      c.bytes,
		Stats:      stats,
		Tags:       tags,
		Entries:    entries,
		Tickets:    tickets,
		TagStamps:  tagStamps,
		KeyStamps:  keyStamps,
	}
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	if len(data) < snapshotHeaderSize || string(data[:8]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	if binary.LittleEndian.Uint16(data[8:10]) != snapshotFormatVersion {
		return nil, ErrBadSnapshot
	}
	bodyLength := int(binary.LittleEndian.Uint32(data[12:16]))
	if bodyLength != len(data)-snapshotHeaderSize {
		return nil, ErrBadSnapshot
	}
	expectedCRC := binary.LittleEndian.Uint32(data[16:20])
	body := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != expectedCRC {
		return nil, ErrBadSnapshot
	}

	var payload snapshotData
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, ErrBadSnapshot
	}
	if payload.Format != int(snapshotFormatVersion) {
		return nil, ErrBadSnapshot
	}
	return &payload, nil
}

func validateRestoredSnapshot(payload *snapshotData) (
	map[string]*cacheEntry,
	map[string]*tagEntry,
	[]string,
	map[string]*fetchTicket,
	map[string]uint64,
	map[string]uint64,
	int,
	error,
) {
	if !validCacheConfig(payload.Config) || payload.Generation == 0 || payload.Bytes < 0 || payload.CompactPos < 0 {
		return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
	}

	entries := make(map[string]*cacheEntry, len(payload.Entries))
	for _, restored := range payload.Entries {
		if restored.Key == "" || restored.Tag == "" || len(restored.Body) == 0 ||
			restored.Version == 0 || restored.Bytes != len(restored.Body) {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := entries[restored.Key]; exists {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		entries[restored.Key] = &cacheEntry{
			record: CacheEntry{
				Key:     restored.Key,
				Tag:     restored.Tag,
				Version: restored.Version,
				Bytes:   restored.Bytes,
				Fetches: restored.Fetches,
			},
			body: cloneBytes(restored.Body),
		}
	}

	tags := make(map[string]*tagEntry, len(payload.Tags))
	order := make([]string, 0, len(payload.Tags))
	for _, restoredTag := range payload.Tags {
		if restoredTag.Name == "" || restoredTag.Bytes < 0 || restoredTag.Overhead < 0 {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := tags[restoredTag.Name]; exists {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		keys := make(map[string]struct{}, len(restoredTag.Keys))
		var responseBytes int64
		for _, key := range restoredTag.Keys {
			if key == "" {
				return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
			}
			if _, duplicate := keys[key]; duplicate {
				return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
			}
			keys[key] = struct{}{}
			entry, exists := entries[key]
			if !exists || entry.record.Tag != restoredTag.Name {
				return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
			}
			responseBytes += int64(entry.record.Bytes)
		}
		if responseBytes != restoredTag.Bytes {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		tags[restoredTag.Name] = &tagEntry{
			name:     restoredTag.Name,
			keys:     keys,
			bytes:    restoredTag.Bytes,
			overhead: restoredTag.Overhead,
			stamp:    restoredTag.Stamp,
		}
		order = append(order, restoredTag.Name)
	}

	for key, entry := range entries {
		index, exists := tags[entry.record.Tag]
		if !exists {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := index.keys[key]; !exists {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
	}

	var entryBytes, overheadBytes int64
	for _, entry := range entries {
		entryBytes += int64(entry.record.Bytes)
	}
	for _, index := range tags {
		overheadBytes += index.overhead
	}
	if payload.Bytes != entryBytes+overheadBytes {
		return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
	}

	tagStamps := make(map[string]uint64, len(payload.TagStamps)+len(tags))
	for tag, stamp := range payload.TagStamps {
		if tag == "" {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		tagStamps[tag] = stamp
	}
	for name, index := range tags {
		if stamp, exists := tagStamps[name]; exists && stamp != index.stamp {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		tagStamps[name] = index.stamp
	}

	keyStamps := make(map[string]uint64, len(payload.KeyStamps))
	for key, stamp := range payload.KeyStamps {
		if key == "" {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		keyStamps[key] = stamp
	}

	tickets := make(map[string]*fetchTicket, len(payload.Tickets))
	for _, restoredTicket := range payload.Tickets {
		if restoredTicket.ID == "" || restoredTicket.Key == "" || restoredTicket.Tag == "" {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := tickets[restoredTicket.ID]; exists {
			return nil, nil, nil, nil, nil, nil, 0, ErrBadSnapshot
		}
		tickets[restoredTicket.ID] = &fetchTicket{
			ticket:   FetchTicket{ID: restoredTicket.ID, Key: restoredTicket.Key, Tag: restoredTicket.Tag},
			stamp:    restoredTicket.Stamp,
			keyStamp: restoredTicket.KeyStamp,
			version:  restoredTicket.Version,
		}
	}

	compactPos := payload.CompactPos
	if len(order) > 0 {
		compactPos %= len(order)
	} else {
		compactPos = 0
	}
	return entries, tags, order, tickets, tagStamps, keyStamps, compactPos, nil
}

// Snapshot exports the whole cache state as opaque bytes.
func (c *TaggedCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return nil, err
	}

	payload := c.buildSnapshotLocked()
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	output := make([]byte, snapshotHeaderSize+len(body))
	copy(output[0:8], snapshotMagic)
	binary.LittleEndian.PutUint16(output[8:10], snapshotFormatVersion)
	binary.LittleEndian.PutUint16(output[10:12], 0)
	binary.LittleEndian.PutUint32(output[12:16], uint32(len(body)))
	binary.LittleEndian.PutUint32(output[16:20], crc32.ChecksumIEEE(body))
	binary.LittleEndian.PutUint32(output[20:24], 0)
	copy(output[snapshotHeaderSize:], body)
	return output, nil
}

// Restore replaces the whole cache state with one snapshot atomically.
func (c *TaggedCache) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureOpenLocked(); err != nil {
		c.stats.Rejected++
		return err
	}
	payload, err := decodeSnapshot(data)
	if err != nil {
		c.stats.Rejected++
		return ErrBadSnapshot
	}
	entries, tags, order, tickets, tagStamps, keyStamps, compactPos, err := validateRestoredSnapshot(payload)
	if err != nil {
		c.stats.Rejected++
		return ErrBadSnapshot
	}

	c.cfg = payload.Config
	c.generation = payload.Generation
	c.sequence = payload.Sequence
	c.compactPos = compactPos
	c.entries = entries
	c.tags = tags
	c.tagOrder = order
	c.bytes = payload.Bytes
	c.tickets = tickets
	c.tagStamps = tagStamps
	c.keyStamps = keyStamps
	c.stats = payload.Stats
	c.stats.Generation = payload.Generation
	return nil
}
