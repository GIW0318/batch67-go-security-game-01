package task

import (
	"encoding/json"
	"sort"
)

const (
	snapshotMagic  = "CSM1\n"
	snapshotFormat = "gsb-batch67-go-infra-cache-slot-migration/v1"
)

type snapshotSlot struct {
	ID         int    `json:"id"`
	State      string `json:"state"`
	Version    uint64 `json:"version"`
	Generation uint64 `json:"generation"`
}

type snapshotEntry struct {
	Key        string `json:"key"`
	Value      string `json:"value"`
	Slot       int    `json:"slot"`
	Version    uint64 `json:"version"`
	Generation uint64 `json:"generation"`
}

type snapshotMigration struct {
	From   int `json:"from"`
	To     int `json:"to"`
	Cursor int `json:"cursor"`
	Moved  int `json:"moved"`
}

type snapshotPayload struct {
	Format     string             `json:"format"`
	Config     CacheConfig        `json:"config"`
	Generation uint64             `json:"generation"`
	Sequence   uint64             `json:"sequence"`
	Stats      CacheStats         `json:"stats"`
	Slots      []snapshotSlot     `json:"slots"`
	Entries    []snapshotEntry    `json:"entries"`
	Migration  *snapshotMigration `json:"migration,omitempty"`
}

func (c *ShardCache) refreshCountsLocked() {
	open := 0
	closed := 0
	for _, record := range c.slots {
		switch record.state {
		case CacheSlotOpen:
			open++
		case CacheSlotClosed:
			closed++
		}
	}
	c.stats.Entries = len(c.index)
	c.stats.Slots = len(c.slots)
	c.stats.Open = open
	c.stats.Closed = closed
	c.stats.Version = c.sequence
	c.stats.Generation = c.generation
}

func (c *ShardCache) selectWriteSlotLocked(key string) (int, error) {
	if c.migration != nil {
		target := c.migration.to
		record, ok := c.slots[target]
		if !ok {
			return 0, ErrSlotMissing
		}
		if record.state != CacheSlotOpen {
			return 0, ErrSlotClosed
		}
		return target, nil
	}
	if entry, ok := c.index[key]; ok {
		return entry.slot, nil
	}

	var selected *cacheSlot
	for _, record := range c.slots {
		if record.state != CacheSlotOpen {
			continue
		}
		if selected == nil || len(record.entries) < len(selected.entries) ||
			(len(record.entries) == len(selected.entries) && record.id < selected.id) {
			selected = record
		}
	}
	if selected == nil {
		return 0, ErrSlotMissing
	}
	return selected.id, nil
}

func (c *ShardCache) putEntryLocked(slotID int, key, value string) (EntryReceipt, error) {
	record, ok := c.slots[slotID]
	if !ok {
		return EntryReceipt{}, ErrSlotMissing
	}
	if record.state != CacheSlotOpen {
		return EntryReceipt{}, ErrSlotClosed
	}

	entry, exists := c.index[key]
	if !exists && len(c.index) >= c.cfg.MaxEntries {
		return EntryReceipt{}, ErrCapacity
	}

	c.sequence++
	version := c.sequence
	if exists {
		oldSlotID := entry.slot
		entry.value = value
		entry.version = version
		entry.generation = c.generation
		if oldSlotID != slotID {
			if oldSlot := c.slots[oldSlotID]; oldSlot != nil {
				delete(oldSlot.entries, key)
				c.removeOrderKeyLocked(oldSlot, key)
			}
			record.entries[key] = entry
			entry.slot = slotID
			c.sortedInsertLocked(record, key)
			if c.migration != nil && oldSlotID == c.migration.from && slotID == c.migration.to {
				c.migration.moved++
			}
		} else {
			record.entries[key] = entry
		}
	} else {
		entry = &cacheEntry{
			key:        key,
			value:      value,
			slot:       slotID,
			version:    version,
			generation: c.generation,
		}
		c.index[key] = entry
		record.entries[key] = entry
		c.sortedInsertLocked(record, key)
	}

	record.version = version
	c.stats.Version = version
	c.stats.Entries = len(c.index)
	return EntryReceipt{
		Key:        key,
		Slot:       slotID,
		Version:    version,
		Generation: c.generation,
	}, nil
}

func (c *ShardCache) removeEntryLocked(entry *cacheEntry) {
	if record, ok := c.slots[entry.slot]; ok {
		delete(record.entries, entry.key)
		c.removeOrderKeyLocked(record, entry.key)
	}
	delete(c.index, entry.key)
	c.stats.Entries = len(c.index)
	c.stats.Sets--
}

func (c *ShardCache) sortedInsertLocked(record *cacheSlot, key string) {
	index := sort.SearchStrings(record.order, key)
	record.order = append(record.order, "")
	copy(record.order[index+1:], record.order[index:])
	record.order[index] = key
}

func (c *ShardCache) removeOrderKeyLocked(record *cacheSlot, key string) {
	if record.state == CacheSlotDraining {
		return
	}
	index := sort.SearchStrings(record.order, key)
	if index < len(record.order) && record.order[index] == key {
		record.order = append(record.order[:index], record.order[index+1:]...)
	}
}

func (c *ShardCache) rebuildOrderLocked(record *cacheSlot) {
	record.order = make([]string, 0, len(record.entries))
	for key := range record.entries {
		record.order = append(record.order, key)
	}
	sort.Strings(record.order)
}

func (c *ShardCache) transferMigrationEntryLocked(entry *cacheEntry, source, destination *cacheSlot) {
	key := entry.key
	delete(source.entries, key)
	destination.entries[key] = entry
	entry.slot = destination.id
	if entry.version > destination.version {
		destination.version = entry.version
	}
	c.sortedInsertLocked(destination, key)
}

func (c *ShardCache) migrationStateLocked() MigrationState {
	if c.migration == nil {
		return MigrationState{}
	}
	remaining := 0
	if source := c.slots[c.migration.from]; source != nil {
		remaining = len(source.entries)
	}
	return MigrationState{
		Active:     true,
		From:       c.migration.from,
		To:         c.migration.to,
		Copied:     c.migration.moved,
		Remaining:  remaining,
		Generation: c.generation,
	}
}

func (c *ShardCache) snapshotLocked() ([]byte, error) {
	payload := snapshotPayload{
		Format:     snapshotFormat,
		Config:     c.cfg,
		Generation: c.generation,
		Sequence:   c.sequence,
		Stats:      c.stats,
		Slots:      make([]snapshotSlot, 0, len(c.slots)),
		Entries:    make([]snapshotEntry, 0, len(c.index)),
	}

	slotIDs := make([]int, 0, len(c.slots))
	for id := range c.slots {
		slotIDs = append(slotIDs, id)
	}
	sort.Ints(slotIDs)
	for _, id := range slotIDs {
		record := c.slots[id]
		payload.Slots = append(payload.Slots, snapshotSlot{
			ID:         record.id,
			State:      record.state,
			Version:    record.version,
			Generation: record.generation,
		})
	}

	keys := make([]string, 0, len(c.index))
	for key := range c.index {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		entry := c.index[key]
		payload.Entries = append(payload.Entries, snapshotEntry{
			Key:        entry.key,
			Value:      entry.value,
			Slot:       entry.slot,
			Version:    entry.version,
			Generation: entry.generation,
		})
	}

	if c.migration != nil {
		payload.Migration = &snapshotMigration{
			From:   c.migration.from,
			To:     c.migration.to,
			Cursor: c.migration.cursor,
			Moved:  c.migration.moved,
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return append([]byte(snapshotMagic), raw...), nil
}

func (c *ShardCache) restoreLocked(data []byte) error {
	if len(data) < len(snapshotMagic) || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data[len(snapshotMagic):], &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Format != snapshotFormat {
		return ErrBadSnapshot
	}
	if payload.Config.MaxSlots <= 0 || payload.Config.MaxEntries <= 0 || payload.Config.MigrateBatch <= 0 {
		return ErrBadSnapshot
	}
	if payload.Generation == 0 || payload.Sequence != payload.Stats.Version {
		return ErrBadSnapshot
	}
	if len(payload.Slots) > payload.Config.MaxSlots || len(payload.Entries) > payload.Config.MaxEntries {
		return ErrBadSnapshot
	}

	slots := make(map[int]*cacheSlot, len(payload.Slots))
	for _, slotData := range payload.Slots {
		if _, duplicate := slots[slotData.ID]; duplicate {
			return ErrBadSnapshot
		}
		if slotData.State != CacheSlotOpen && slotData.State != CacheSlotDraining && slotData.State != CacheSlotClosed {
			return ErrBadSnapshot
		}
		slots[slotData.ID] = &cacheSlot{
			id:         slotData.ID,
			state:      slotData.State,
			version:    slotData.Version,
			generation: slotData.Generation,
			entries:    make(map[string]*cacheEntry),
			order:      make([]string, 0),
		}
	}

	index := make(map[string]*cacheEntry, len(payload.Entries))
	for _, entryData := range payload.Entries {
		if entryData.Key == "" || entryData.Value == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := index[entryData.Key]; duplicate {
			return ErrBadSnapshot
		}
		record, ok := slots[entryData.Slot]
		if !ok || record.state == CacheSlotClosed {
			return ErrBadSnapshot
		}
		entry := &cacheEntry{
			key:        entryData.Key,
			value:      entryData.Value,
			slot:       entryData.Slot,
			version:    entryData.Version,
			generation: entryData.Generation,
		}
		index[entryData.Key] = entry
		record.entries[entryData.Key] = entry
	}

	openCount := 0
	closedCount := 0
	for _, record := range slots {
		c.rebuildOrderLocked(record)
		switch record.state {
		case CacheSlotOpen:
			openCount++
		case CacheSlotClosed:
			closedCount++
			if len(record.entries) != 0 {
				return ErrBadSnapshot
			}
		}
	}
	if payload.Stats.Entries != len(index) || payload.Stats.Slots != len(slots) ||
		payload.Stats.Open != openCount || payload.Stats.Closed != closedCount ||
		payload.Stats.Generation != payload.Generation {
		return ErrBadSnapshot
	}

	var migration *cacheMigration
	if payload.Migration != nil {
		migrationData := payload.Migration
		if migrationData.From == migrationData.To || migrationData.Cursor < 0 || migrationData.Moved < 0 {
			return ErrBadSnapshot
		}
		source := slots[migrationData.From]
		destination := slots[migrationData.To]
		if source == nil || destination == nil || source.state != CacheSlotDraining || destination.state != CacheSlotOpen {
			return ErrBadSnapshot
		}
		migration = &cacheMigration{
			from:   migrationData.From,
			to:     migrationData.To,
			cursor: 0,
			moved:  migrationData.Moved,
		}
	} else {
		for _, record := range slots {
			if record.state == CacheSlotDraining {
				return ErrBadSnapshot
			}
		}
	}

	c.cfg = payload.Config
	c.generation = payload.Generation
	c.sequence = payload.Sequence
	c.slots = slots
	c.index = index
	c.migration = migration
	c.stats = payload.Stats
	c.refreshCountsLocked()
	return nil
}
