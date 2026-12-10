package task

import (
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the sharded cache.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrSlotMissing      = errors.New("slot is not known")
	ErrSlotClosed       = errors.New("slot is not open")
	ErrSlotExists       = errors.New("slot already holds entries")
	ErrSlotLimit        = errors.New("slot record capacity reached")
	ErrCapacity         = errors.New("cache capacity reached")
	ErrStaleGeneration  = errors.New("generation is no longer current")
	ErrMigrationActive  = errors.New("a slot migration is already running")
	ErrNoMigration      = errors.New("no slot migration is running")
	ErrMigrationPending = errors.New("slot migration still holds entries")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Slot states kept by the cache.
const (
	CacheSlotOpen     = "open"
	CacheSlotDraining = "draining"
	CacheSlotClosed   = "closed"
)

// CacheConfig bounds one sharded cache. MaxSlots counts every slot record the
// cache may hold, open or closed; MaxEntries counts indexed entries;
// MigrateBatch is the number of keys one migration step may move.
type CacheConfig struct {
	MaxSlots     int
	MaxEntries   int
	MigrateBatch int
}

// SlotStat is the visible state of one slot record.
type SlotStat struct {
	Slot       int
	State      string
	Entries    int
	Version    uint64
	Generation uint64
}

// EntryInfo is the visible state of one cached entry.
type EntryInfo struct {
	Key        string
	Value      string
	Slot       int
	Version    uint64
	Generation uint64
}

// EntryReceipt is the outcome of one accepted write.
type EntryReceipt struct {
	Key        string
	Slot       int
	Version    uint64
	Generation uint64
}

// MoveReport is the outcome of one completed slot move.
type MoveReport struct {
	From       int
	To         int
	Moved      int
	Generation uint64
}

// MigrationState describes a slot migration that is being carried out in
// bounded steps. Remaining counts the keys still held by the source slot.
type MigrationState struct {
	Active     bool
	From       int
	To         int
	Copied     int
	Remaining  int
	Generation uint64
}

// StepReport is the outcome of one bounded migration step.
type StepReport struct {
	From       int
	To         int
	Copied     int
	Remaining  int
	Done       bool
	Generation uint64
}

// CompactReport is the outcome of one compaction pass over closed slots.
type CompactReport struct {
	SlotsBefore int
	SlotsAfter  int
	Removed     int
	Entries     int
	Generation  uint64
}

// CacheStats counts the activity of one cache.
type CacheStats struct {
	Entries     int
	Slots       int
	Open        int
	Closed      int
	Sets        int64
	Gets        int64
	Hits        int64
	Misses      int64
	Deletes     int64
	Moves       int64
	Steps       int64
	Compactions int64
	Rejected    int64
	Version     uint64
	Generation  uint64
}

// SlotAudit reconciles the slot table with the entry index.
type SlotAudit struct {
	Slots      int
	Open       int
	Entries    int
	Indexed    int
	Orphaned   int
	Consistent bool
	Generation uint64
}

// cacheEntry is one indexed value plus the slot that currently holds it.
type cacheEntry struct {
	key        string
	value      string
	slot       int
	version    uint64
	generation uint64
}

// cacheSlot is one slot record. A closed slot is kept empty until a
// compaction pass removes the record.
type cacheSlot struct {
	id         int
	state      string
	version    uint64
	generation uint64
	entries    map[string]*cacheEntry
	order      []string
}

// cacheMigration is the bookkeeping of one bounded slot migration.
type cacheMigration struct {
	from   int
	to     int
	cursor int
	moved  int
}

// ShardCache arbitrates the slot table, the entry index and the migration
// window of a sharded cache.
type ShardCache struct {
	cfg CacheConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	slots      map[int]*cacheSlot
	index      map[string]*cacheEntry
	migration  *cacheMigration
	stats      CacheStats
}

// NewShardCache builds a cache with slotCount open slots, generation 1 and no
// entries. A new key is placed in the open slot that holds the fewest entries;
// ties go to the lowest slot number.
func NewShardCache(slotCount int, cfg CacheConfig) *ShardCache {
	cache := &ShardCache{
		cfg:        cfg,
		generation: 1,
		slots:      make(map[int]*cacheSlot),
		index:      make(map[string]*cacheEntry),
	}
	for slot := 0; slot < slotCount; slot++ {
		cache.slots[slot] = &cacheSlot{
			id:         slot,
			state:      CacheSlotOpen,
			generation: 1,
			entries:    make(map[string]*cacheEntry),
			order:      make([]string, 0),
		}
	}
	cache.stats = CacheStats{
		Slots:      slotCount,
		Open:       slotCount,
		Generation: 1,
	}
	return cache
}

// Config returns the bounds the cache was built with.
func (c *ShardCache) Config() CacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Generation reports the current layout generation.
func (c *ShardCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// SlotCount reports how many slots are open.
func (c *ShardCache) SlotCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	open := 0
	for _, slot := range c.slots {
		if slot.state == CacheSlotOpen {
			open++
		}
	}
	return open
}

// SlotStat reports one slot record, including closed records that have not
// been compacted yet.
func (c *ShardCache) SlotStat(slot int) (SlotStat, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.slots[slot]
	if !ok {
		return SlotStat{}, false
	}
	return SlotStat{
		Slot:       record.id,
		State:      record.state,
		Entries:    len(record.entries),
		Version:    record.version,
		Generation: record.generation,
	}, true
}

// SlotStats reports every slot record in ascending slot order, including
// closed records that have not been compacted yet.
func (c *ShardCache) SlotStats() []SlotStat {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]int, 0, len(c.slots))
	for id := range c.slots {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	stats := make([]SlotStat, 0, len(ids))
	for _, id := range ids {
		record := c.slots[id]
		stats = append(stats, SlotStat{
			Slot:       record.id,
			State:      record.state,
			Entries:    len(record.entries),
			Version:    record.version,
			Generation: record.generation,
		})
	}
	return stats
}

// Entry reports one indexed entry.
func (c *ShardCache) Entry(key string) (EntryInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.index[key]
	if !ok {
		return EntryInfo{}, false
	}
	return EntryInfo{
		Key:        entry.key,
		Value:      entry.value,
		Slot:       entry.slot,
		Version:    entry.version,
		Generation: entry.generation,
	}, true
}

// Keys reports every indexed key in ascending order.
func (c *ShardCache) Keys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.index))
	for key := range c.index {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Get reports the value of one indexed entry. A key that is not indexed is a
// miss.
func (c *ShardCache) Get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats.Gets++
	entry, ok := c.index[key]
	if !ok {
		c.stats.Misses++
		return "", false
	}
	c.stats.Hits++
	return entry.value, true
}

// SlotGet reports the value of one key as held by one slot. A slot that is not
// open never reports a value.
func (c *ShardCache) SlotGet(slot int, key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.slots[slot]
	if !ok || record.state != CacheSlotOpen {
		return "", false
	}
	entry, ok := record.entries[key]
	if !ok {
		return "", false
	}
	return entry.value, true
}

// Migration reports the running slot migration, if any.
func (c *ShardCache) Migration() MigrationState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.migration == nil {
		return MigrationState{}
	}
	from := c.slots[c.migration.from]
	remaining := 0
	if from != nil {
		remaining = len(from.entries)
	}
	return MigrationState{
		Active:     true,
		From:       c.migration.from,
		To:         c.migration.to,
		Remaining:  remaining,
		Generation: c.generation,
	}
}

// Stats returns the counters of the cache.
func (c *ShardCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Configure replaces the bounds without touching slots, entries or the running
// migration. Every bound must be positive, MaxSlots must not be smaller than
// the number of retained slot records and MaxEntries must not be smaller than
// the number of indexed entries. Growing or shrinking a bound is accepted. A
// successful configuration advances the generation.
func (c *ShardCache) Configure(cfg CacheConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cfg.MaxSlots <= 0 || cfg.MaxEntries <= 0 || cfg.MigrateBatch <= 0 ||
		cfg.MaxSlots < len(c.slots) || cfg.MaxEntries < len(c.index) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.generation++
	c.stats.Generation = c.generation
	return nil
}

// Set stores one value under one key. The key and the value must not be empty,
// a new key must stay within MaxEntries, a running migration sends the write
// to the destination slot and an accepted write advances the entry version.
func (c *ShardCache) Set(key, value string) (EntryReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key == "" || value == "" {
		c.stats.Rejected++
		return EntryReceipt{}, ErrInvalidArgument
	}
	slotID, err := c.selectWriteSlotLocked(key)
	if err != nil {
		c.stats.Rejected++
		return EntryReceipt{}, err
	}
	receipt, err := c.putEntryLocked(slotID, key, value)
	if err != nil {
		c.stats.Rejected++
		return EntryReceipt{}, err
	}
	c.stats.Sets++
	return receipt, nil
}

// Delete removes one indexed entry. The key must not be empty. A key that is
// not indexed reports false and does not change the cache.
func (c *ShardCache) Delete(key string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key == "" {
		c.stats.Rejected++
		return false, ErrInvalidArgument
	}
	entry, ok := c.index[key]
	if !ok {
		return false, nil
	}
	c.removeEntryLocked(entry)
	c.stats.Deletes++
	return true, nil
}

// SlotSet stores one value in an explicit open slot under an explicit
// generation. The generation must equal the current generation, the slot must
// be open, the key and value must not be empty and a new key must stay within
// MaxEntries.
func (c *ShardCache) SlotSet(slot int, key, value string, generation uint64) (EntryReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key == "" || value == "" {
		c.stats.Rejected++
		return EntryReceipt{}, ErrInvalidArgument
	}
	if generation != c.generation {
		c.stats.Rejected++
		return EntryReceipt{}, ErrStaleGeneration
	}
	receipt, err := c.putEntryLocked(slot, key, value)
	if err != nil {
		c.stats.Rejected++
		return EntryReceipt{}, err
	}
	c.stats.Sets++
	return receipt, nil
}

// SlotDelete removes one key from an explicit open slot under an explicit
// generation. The generation must equal the current generation and the slot
// must be open. A key that the slot does not hold reports false.
func (c *ShardCache) SlotDelete(slot int, key string, generation uint64) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key == "" {
		c.stats.Rejected++
		return false, ErrInvalidArgument
	}
	if generation != c.generation {
		c.stats.Rejected++
		return false, ErrStaleGeneration
	}
	record, ok := c.slots[slot]
	if !ok {
		c.stats.Rejected++
		return false, ErrSlotMissing
	}
	if record.state != CacheSlotOpen {
		c.stats.Rejected++
		return false, ErrSlotClosed
	}
	entry, ok := record.entries[key]
	if !ok {
		return false, nil
	}
	c.removeEntryLocked(entry)
	c.stats.Deletes++
	return true, nil
}

// MoveSlot moves every entry of one open source slot to a destination slot,
// closes the source slot and advances the generation. The destination must not
// be open, slot records must stay within MaxSlots and the source and the
// destination must differ. Checks run in this order: the two slot numbers
// differ, the source exists, the source is open, the destination is not open,
// the slot record ceiling. The closed source record stays empty until a
// compaction pass removes it.
func (c *ShardCache) MoveSlot(from, to int) (MoveReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.migration != nil {
		c.stats.Rejected++
		return MoveReport{}, ErrMigrationActive
	}
	if from == to {
		c.stats.Rejected++
		return MoveReport{}, ErrInvalidArgument
	}
	source, ok := c.slots[from]
	if !ok {
		c.stats.Rejected++
		return MoveReport{}, ErrSlotMissing
	}
	if source.state != CacheSlotOpen {
		c.stats.Rejected++
		return MoveReport{}, ErrSlotClosed
	}
	destination, exists := c.slots[to]
	if exists && destination.state == CacheSlotOpen {
		c.stats.Rejected++
		return MoveReport{}, ErrSlotExists
	}
	if !exists && len(c.slots) >= c.cfg.MaxSlots {
		c.stats.Rejected++
		return MoveReport{}, ErrSlotLimit
	}
	if !exists {
		destination = &cacheSlot{
			id:      to,
			state:   CacheSlotOpen,
			entries: make(map[string]*cacheEntry),
			order:   make([]string, 0),
		}
		c.slots[to] = destination
	} else if destination.entries == nil {
		destination.entries = make(map[string]*cacheEntry)
	}

	moved := len(source.entries)
	maxVersion := uint64(0)
	for key, entry := range source.entries {
		delete(source.entries, key)
		entry.slot = to
		if entry.version > maxVersion {
			maxVersion = entry.version
		}
		destination.entries[key] = entry
	}
	if len(source.order) == moved {
		destination.order = source.order
	} else {
		c.rebuildOrderLocked(destination)
	}
	source.order = nil
	source.state = CacheSlotClosed
	destination.state = CacheSlotOpen
	if maxVersion > destination.version {
		destination.version = maxVersion
	}

	c.generation++
	c.stats.Generation = c.generation
	source.generation = c.generation
	destination.generation = c.generation
	c.stats.Moves++
	c.refreshCountsLocked()
	return MoveReport{From: from, To: to, Moved: moved, Generation: c.generation}, nil
}

// BeginMigration opens a bounded migration from one open slot to a fresh
// destination and advances the generation. While it runs, writes to keys still
// held by the source slot land in the destination slot.
func (c *ShardCache) BeginMigration(from, to int) (MigrationState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.migration != nil {
		c.stats.Rejected++
		return MigrationState{}, ErrMigrationActive
	}
	if from == to {
		c.stats.Rejected++
		return MigrationState{}, ErrInvalidArgument
	}
	source, ok := c.slots[from]
	if !ok {
		c.stats.Rejected++
		return MigrationState{}, ErrSlotMissing
	}
	if source.state != CacheSlotOpen {
		c.stats.Rejected++
		return MigrationState{}, ErrSlotClosed
	}
	destination, exists := c.slots[to]
	if exists && destination.state == CacheSlotOpen {
		c.stats.Rejected++
		return MigrationState{}, ErrSlotExists
	}
	if exists && destination.state == CacheSlotDraining {
		c.stats.Rejected++
		return MigrationState{}, ErrMigrationActive
	}
	if !exists && len(c.slots) >= c.cfg.MaxSlots {
		c.stats.Rejected++
		return MigrationState{}, ErrSlotLimit
	}
	if len(source.order) == 0 && len(source.entries) > 0 {
		c.rebuildOrderLocked(source)
	}
	if !exists {
		destination = &cacheSlot{
			id:      to,
			state:   CacheSlotOpen,
			entries: make(map[string]*cacheEntry),
			order:   make([]string, 0),
		}
		c.slots[to] = destination
	} else {
		destination.state = CacheSlotOpen
		if destination.entries == nil {
			destination.entries = make(map[string]*cacheEntry)
		}
		destination.order = make([]string, 0, len(destination.entries))
	}

	source.state = CacheSlotDraining
	c.migration = &cacheMigration{from: from, to: to}
	c.generation++
	c.stats.Generation = c.generation
	source.generation = c.generation
	destination.generation = c.generation
	c.refreshCountsLocked()
	return c.migrationStateLocked(), nil
}

// StepMigration moves at most MigrateBatch keys from the source slot of the
// running migration to its destination. Steps are taken in ascending key
// order.
func (c *ShardCache) StepMigration() (StepReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	migration := c.migration
	if migration == nil {
		c.stats.Rejected++
		return StepReport{}, ErrNoMigration
	}
	source := c.slots[migration.from]
	destination := c.slots[migration.to]
	if source == nil || destination == nil || source.state != CacheSlotDraining || destination.state != CacheSlotOpen {
		c.stats.Rejected++
		return StepReport{}, ErrMigrationPending
	}
	batch := c.cfg.MigrateBatch
	if batch <= 0 {
		c.stats.Rejected++
		return StepReport{}, ErrInvalidArgument
	}

	order := source.order
	if len(order) == 0 && len(source.entries) > 0 {
		c.rebuildOrderLocked(source)
		order = source.order
	}
	end := migration.cursor + batch
	if end > len(order) {
		end = len(order)
	}
	copied := 0
	for ; migration.cursor < end; migration.cursor++ {
		key := order[migration.cursor]
		entry := source.entries[key]
		if entry == nil {
			continue
		}
		c.transferMigrationEntryLocked(entry, source, destination)
		migration.moved++
		copied++
	}

	report := StepReport{
		From:       migration.from,
		To:         migration.to,
		Copied:     copied,
		Remaining:  len(source.entries),
		Done:       len(source.entries) == 0,
		Generation: c.generation,
	}
	c.stats.Steps++
	return report, nil
}

// FinishMigration closes the source slot of a migration that holds no more
// keys, advances the generation and reports how many keys were moved.
func (c *ShardCache) FinishMigration() (MoveReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	migration := c.migration
	if migration == nil {
		c.stats.Rejected++
		return MoveReport{}, ErrNoMigration
	}
	source := c.slots[migration.from]
	destination := c.slots[migration.to]
	if source == nil || destination == nil {
		c.stats.Rejected++
		return MoveReport{}, ErrMigrationPending
	}
	if len(source.entries) > 0 {
		c.stats.Rejected++
		return MoveReport{}, ErrMigrationPending
	}
	moved := migration.moved
	source.state = CacheSlotClosed
	source.order = nil
	c.migration = nil

	c.generation++
	c.stats.Generation = c.generation
	source.generation = c.generation
	destination.generation = c.generation
	c.stats.Moves++
	c.refreshCountsLocked()
	return MoveReport{From: migration.from, To: migration.to, Moved: moved, Generation: c.generation}, nil
}

// Compact removes every closed slot record and its leftover index entries. A
// pass that removes nothing leaves the generation unchanged.
func (c *ShardCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	before := len(c.slots)
	removedSlots := 0
	removedEntries := 0
	for id, record := range c.slots {
		if record.state != CacheSlotClosed {
			continue
		}
		for key, entry := range record.entries {
			if current, ok := c.index[key]; ok && current == entry {
				delete(c.index, key)
			}
			delete(record.entries, key)
			removedEntries++
		}
		delete(c.slots, id)
		removedSlots++
	}
	c.stats.Compactions++
	if removedSlots > 0 {
		c.generation++
		c.stats.Generation = c.generation
	}
	c.refreshCountsLocked()
	return CompactReport{
		SlotsBefore: before,
		SlotsAfter:  len(c.slots),
		Removed:     removedSlots,
		Entries:     removedEntries,
		Generation:  c.generation,
	}, nil
}

// Audit reconciles the slot table with the entry index: every indexed entry
// must be held by exactly one open slot and every closed slot must hold no
// entries.
func (c *ShardCache) Audit() (SlotAudit, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	audit := SlotAudit{Slots: len(c.slots), Generation: c.generation}
	for _, record := range c.slots {
		if record.state == CacheSlotOpen {
			audit.Open++
		}
		audit.Entries += len(record.entries)
	}
	audit.Indexed = len(c.index)

	orphaned := 0
	for key, entry := range c.index {
		if entry == nil || entry.key != key {
			orphaned++
			continue
		}
		record := c.slots[entry.slot]
		if record == nil || record.id != entry.slot || record.entries[key] != entry {
			orphaned++
		}
	}
	for id, record := range c.slots {
		if record == nil || record.id != id {
			orphaned++
			continue
		}
		for key, entry := range record.entries {
			if entry == nil || entry.key != key || entry.slot != id || c.index[key] != entry {
				orphaned++
			}
		}
		if record.state == CacheSlotClosed && len(record.entries) != 0 {
			orphaned += len(record.entries)
		}
	}
	if c.stats.Entries != len(c.index) {
		orphaned++
	}
	if c.migration != nil && (c.slots[c.migration.from] == nil || c.slots[c.migration.to] == nil) {
		orphaned++
	}

	audit.Orphaned = orphaned
	audit.Consistent = orphaned == 0 && audit.Entries == audit.Indexed
	return audit, nil
}

// Snapshot exports the cache as opaque bytes.
func (c *ShardCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

// Restore replaces the whole cache state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (c *ShardCache) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.restoreLocked(data)
}
