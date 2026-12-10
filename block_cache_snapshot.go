package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"hash/crc32"
	"sort"
)

const snapshotFormatVersion = 1

var snapshotMagic = []byte("BCG1-BLOCK-CACHE")

type snapshotFileRecord struct {
	Block  BlockFile
	Values map[string]string
}

type snapshotCacheRecord struct {
	Key     string
	Version uint64
	Data    string
	Bytes   int
	Hits    int64
	Order   uint64
	File    uint64
	Level   int
}

type snapshotPayload struct {
	Format     int
	Config     CacheConfig
	Generation uint64
	Version    uint64
	Revision   uint64
	NextFile   uint64
	NextTicket uint64
	NextOrder  uint64

	Keys     map[string]bool
	Memtable map[string]string
	Files    []snapshotFileRecord
	Cache    []snapshotCacheRecord
	Tickets  map[string]PrefetchTicket
	Stats    CacheStats
}

func snapshotHeaderSize() int {
	return len(snapshotMagic) + 8
}

// Snapshot exports the complete state as an opaque, checksummed payload.
func (c *VersionedBlockCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Generation = c.generation
	c.stats.Version = c.version
	c.stats.Revision = c.revision

	payload := snapshotPayload{
		Format:     snapshotFormatVersion,
		Config:     c.cfg,
		Generation: c.generation,
		Version:    c.version,
		Revision:   c.revision,
		NextFile:   c.nextFile,
		NextTicket: c.nextTicket,
		NextOrder:  c.nextOrder,
		Keys:       make(map[string]bool, len(c.keyIndex)),
		Memtable:   cloneStringMap(c.memtable),
		Files:      make([]snapshotFileRecord, 0, len(c.files)),
		Cache:      make([]snapshotCacheRecord, 0, len(c.cache)),
		Tickets:    make(map[string]PrefetchTicket, len(c.tickets)),
		Stats:      c.stats,
	}
	for key := range c.keyIndex {
		payload.Keys[key] = true
	}
	for _, file := range c.files {
		payload.Files = append(payload.Files, snapshotFileRecord{
			Block:  file.entry,
			Values: cloneStringMap(file.values),
		})
	}
	sort.Slice(payload.Files, func(i, j int) bool {
		if payload.Files[i].Block.Level != payload.Files[j].Block.Level {
			return payload.Files[i].Block.Level < payload.Files[j].Block.Level
		}
		return payload.Files[i].Block.ID < payload.Files[j].Block.ID
	})
	for _, entry := range c.cache {
		payload.Cache = append(payload.Cache, snapshotCacheRecord{
			Key:     entry.key,
			Version: entry.version,
			Data:    entry.data,
			Bytes:   len(entry.data),
			Hits:    entry.hits,
			Order:   entry.order,
			File:    entry.file,
			Level:   entry.level,
		})
	}
	sort.Slice(payload.Cache, func(i, j int) bool {
		return payload.Cache[i].Order < payload.Cache[j].Order
	})
	for id, ticket := range c.tickets {
		ticket.Keys = cloneStrings(ticket.Keys)
		payload.Tickets[id] = ticket
	}

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(&payload); err != nil {
		return nil, err
	}
	encoded := body.Bytes()

	data := make([]byte, 0, snapshotHeaderSize()+len(encoded))
	data = append(data, snapshotMagic...)
	var field [4]byte
	binary.LittleEndian.PutUint32(field[:], uint32(len(encoded)))
	data = append(data, field[:]...)
	binary.LittleEndian.PutUint32(field[:], crc32.ChecksumIEEE(encoded))
	data = append(data, field[:]...)
	data = append(data, encoded...)
	return data, nil
}

func decodeSnapshot(data []byte) (*snapshotPayload, error) {
	headerSize := snapshotHeaderSize()
	if len(data) < headerSize || !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic) {
		return nil, ErrBadSnapshot
	}
	bodyLength := int(binary.LittleEndian.Uint32(data[len(snapshotMagic) : len(snapshotMagic)+4]))
	expectedCRC := binary.LittleEndian.Uint32(data[len(snapshotMagic)+4 : headerSize])
	body := data[headerSize:]
	if bodyLength != len(body) || crc32.ChecksumIEEE(body) != expectedCRC {
		return nil, ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&payload); err != nil {
		return nil, ErrBadSnapshot
	}
	if payload.Format != snapshotFormatVersion {
		return nil, ErrBadSnapshot
	}
	return &payload, nil
}

func validateSnapshot(payload *snapshotPayload) error {
	if payload == nil || !validCacheConfig(payload.Config) || payload.Generation == 0 || payload.Version == 0 {
		return ErrBadSnapshot
	}
	if payload.Keys == nil {
		payload.Keys = make(map[string]bool)
	}
	if payload.Memtable == nil {
		payload.Memtable = make(map[string]string)
	}
	if payload.Tickets == nil {
		payload.Tickets = make(map[string]PrefetchTicket)
	}

	storeKeys := make(map[string]bool, len(payload.Keys))
	for key, value := range payload.Memtable {
		if key == "" || value == "" {
			return ErrBadSnapshot
		}
		storeKeys[key] = true
	}

	seenFiles := make(map[uint64]struct{}, len(payload.Files))
	for _, file := range payload.Files {
		if file.Block.ID == 0 || file.Block.Version == 0 ||
			file.Block.Level < 0 || file.Block.Level >= payload.Config.Levels {
			return ErrBadSnapshot
		}
		if _, duplicate := seenFiles[file.Block.ID]; duplicate {
			return ErrBadSnapshot
		}
		seenFiles[file.Block.ID] = struct{}{}
		if file.Block.Keys != len(file.Values) {
			return ErrBadSnapshot
		}
		bytesTotal := 0
		for key, value := range file.Values {
			if key == "" || value == "" {
				return ErrBadSnapshot
			}
			bytesTotal += len(value)
			storeKeys[key] = true
		}
		if file.Block.Bytes != bytesTotal {
			return ErrBadSnapshot
		}
	}
	if len(storeKeys) != len(payload.Keys) {
		return ErrBadSnapshot
	}
	for key := range payload.Keys {
		if !storeKeys[key] {
			return ErrBadSnapshot
		}
	}

	seenCacheKeys := make(map[string]struct{}, len(payload.Cache))
	seenOrders := make(map[uint64]struct{}, len(payload.Cache))
	for _, entry := range payload.Cache {
		if entry.Key == "" || entry.Version != payload.Version || entry.Bytes != len(entry.Data) ||
			entry.Hits < 0 || entry.Order == 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := seenCacheKeys[entry.Key]; duplicate {
			return ErrBadSnapshot
		}
		if _, duplicate := seenOrders[entry.Order]; duplicate {
			return ErrBadSnapshot
		}
		if !payload.Keys[entry.Key] {
			return ErrBadSnapshot
		}
		seenCacheKeys[entry.Key] = struct{}{}
		seenOrders[entry.Order] = struct{}{}
	}

	for id, ticket := range payload.Tickets {
		if ticket.ID != id || ticket.Version == 0 || len(ticket.Keys) == 0 {
			return ErrBadSnapshot
		}
		for _, key := range ticket.Keys {
			if key == "" {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}

// Restore validates the complete payload and atomically replaces the state.
// Malformed or inconsistent payloads leave the receiver untouched.
func (c *VersionedBlockCache) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(payload); err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if payload.Version < c.version {
		return ErrBadSnapshot
	}

	c.cfg = payload.Config
	c.generation = payload.Generation
	c.version = payload.Version
	c.revision = payload.Revision
	c.nextFile = payload.NextFile
	c.nextTicket = payload.NextTicket
	c.nextOrder = payload.NextOrder

	c.keyIndex = make(map[string]struct{}, len(payload.Keys))
	for key := range payload.Keys {
		c.keyIndex[key] = struct{}{}
	}
	c.memtable = payload.Memtable

	c.files = make(map[uint64]*blockFile, len(payload.Files))
	for _, record := range payload.Files {
		c.files[record.Block.ID] = &blockFile{
			entry:  record.Block,
			values: record.Values,
		}
	}

	c.cache = make(map[string]*cacheEntry, len(payload.Cache))
	var head, tail *cacheEntry
	for _, record := range payload.Cache {
		entry := &cacheEntry{
			key:     record.Key,
			version: record.Version,
			data:    record.Data,
			hits:    record.Hits,
			order:   record.Order,
			file:    record.File,
			level:   record.Level,
		}
		c.cache[entry.key] = entry
		if tail == nil {
			head = entry
		} else {
			tail.next = entry
			entry.prev = tail
		}
		tail = entry
	}
	c.queueHead = head
	c.queueTail = tail

	// Tickets are in-flight credentials. A restore replaces the durable
	// state but must not make credentials issued before the restore usable.
	c.tickets = make(map[string]PrefetchTicket)

	c.stats = payload.Stats
	c.stats.Generation = c.generation
	c.stats.Version = c.version
	c.stats.Revision = c.revision
	c.stats.Keys = len(c.keyIndex)
	c.stats.Files = len(c.files)
	c.stats.Cached = len(c.cache)
	c.stats.Bytes = 0
	for _, entry := range c.cache {
		c.stats.Bytes += int64(len(entry.data))
	}
	return nil
}
