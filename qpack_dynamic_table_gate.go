package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sort"
	"sync"
)

// errNotImplemented is retained for compatibility with the original skeleton
// declarations; every gate operation is now implemented below.
var errNotImplemented = errors.New("not implemented")

// Errors reported while inserting dynamic table entries, validating header
// block references, advancing the decode watermark and moving snapshots
// between gates.
var (
	ErrInvalidCapacity    = errors.New("invalid qpack table capacity")
	ErrEntryTooLarge      = errors.New("qpack entry larger than capacity")
	ErrInvalidHeader      = errors.New("invalid qpack header field")
	ErrIndexOutOfRange    = errors.New("qpack index out of range")
	ErrEntryEvicted       = errors.New("qpack entry already evicted")
	ErrDuplicateIndex     = errors.New("duplicate qpack index in header block")
	ErrRefNotReady        = errors.New("qpack reference not decoded yet")
	ErrDecodeOrder        = errors.New("qpack decode insert count regression")
	ErrInvalidStream      = errors.New("invalid qpack stream id")
	ErrBlockOpen          = errors.New("qpack header block already open")
	ErrBlockNotOpen       = errors.New("qpack header block not open")
	ErrBlockedStreamLimit = errors.New("qpack blocked stream limit reached")
	ErrBadSnapshot        = errors.New("malformed qpack table snapshot")
)

// Hard limits of one dynamic table gate.
const (
	MaxQpackTableCapacity     = 4096
	DefaultQpackCapacity      = 4096
	MaxQpackBlockedStreams    = 64
	DefaultQpackBlockedStream = 64

	// qpackEntryOverhead is the QPACK accounting overhead added to the name
	// and value byte lengths for every dynamic table entry.
	qpackEntryOverhead = 32
)

// QpackConfig bounds one dynamic table gate. Capacity is the byte ceiling of
// the dynamic table and is clipped to the hard ceiling of 4096 bytes when it is
// unset or above the ceiling. MaxBlockedStreams is the number of header blocks
// that may stay open at the same time and is clipped to the hard ceiling of 64.
type QpackConfig struct {
	Capacity          int
	MaxBlockedStreams int
}

// QpackEntry is one dynamic table entry. Index is the absolute insertion index,
// which is never reused inside one gate. Size follows the QPACK accounting
// rule: name length plus value length plus a fixed overhead of 32 bytes.
type QpackEntry struct {
	Index uint64
	Name  string
	Value string
	Size  int
}

// QpackTableStats reports cumulative counters and current gauges of one gate.
// Inserted, Evicted and Rejected are monotonic counters. DuplicateRefs,
// OutOfRangeRefs, EvictedRefs and NotReadyRefs classify rejected or deferred
// reference validations. BlockedStreams, Entries, UsedBytes, Capacity and the
// two watermarks describe the current state.
type QpackTableStats struct {
	Inserted       uint64
	Evicted        uint64
	Rejected       uint64
	DuplicateRefs  uint64
	OutOfRangeRefs uint64
	EvictedRefs    uint64
	NotReadyRefs   uint64
	BlockedStreams int
	PeakBlocked    int
	Entries        int
	UsedBytes      int
	Capacity       int
	InsertCount    uint64
	DecodeCount    uint64
}

// QpackDynamicTableGate owns one QPACK dynamic table, the per-block reference
// ledger, the decoder insertion watermark and the blocked-stream gate. The
// table evicts strictly in insertion order when capacity is exceeded. Every
// open header block counts as one blocked stream. A reference is accepted only
// once, only when its absolute index exists, was not evicted, and is below the
// decoder insertion watermark.
//
// All mutable state is guarded by a single mutex: insertion, eviction, index
// validation, watermark updates, block accounting and snapshot copying run in
// one critical section, so every observer sees a linearized, strongly
// consistent view of the table and its ledgers.
type QpackDynamicTableGate struct {
	cfg          QpackConfig
	mu           sync.Mutex
	entries      []QpackEntry
	usedBytes    int
	insertCount  uint64
	evictedCount uint64
	decodeCount  uint64
	blocks       map[uint64]map[uint64]struct{}
	stats        QpackTableStats
}

// NewQpackDynamicTableGate builds an empty gate. A zero or oversized Capacity
// is clipped to 4096 bytes; a zero, negative or oversized MaxBlockedStreams is
// clipped to 64.
func NewQpackDynamicTableGate(cfg QpackConfig) *QpackDynamicTableGate {
	if cfg.Capacity <= 0 || cfg.Capacity > MaxQpackTableCapacity {
		cfg.Capacity = DefaultQpackCapacity
	}
	if cfg.MaxBlockedStreams <= 0 || cfg.MaxBlockedStreams > MaxQpackBlockedStreams {
		cfg.MaxBlockedStreams = DefaultQpackBlockedStream
	}
	return &QpackDynamicTableGate{
		cfg:    cfg,
		blocks: make(map[uint64]map[uint64]struct{}),
	}
}

// Config returns the effective bounds of the gate. Capacity reflects the most
// recent successful capacity update.
func (g *QpackDynamicTableGate) Config() QpackConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Capacity returns the current byte ceiling of the dynamic table.
func (g *QpackDynamicTableGate) Capacity() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.Capacity
}

// UsedBytes returns the accounted bytes of all live dynamic table entries.
func (g *QpackDynamicTableGate) UsedBytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.usedBytes
}

// Len returns the number of live dynamic table entries.
func (g *QpackDynamicTableGate) Len() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.entries)
}

// InsertCount returns the number of successful insertions so far. Absolute
// indices run from zero to InsertCount minus one; evicted indices are never
// reused.
func (g *QpackDynamicTableGate) InsertCount() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.insertCount
}

// DecodeInsertCount returns the decoder insertion watermark: the number of
// dynamic table insertions the peer has acknowledged as decoded.
func (g *QpackDynamicTableGate) DecodeInsertCount() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.decodeCount
}

// BlockedCount returns the number of header blocks that are currently open and
// therefore counted as blocked streams.
func (g *QpackDynamicTableGate) BlockedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.blocks)
}

// Ready reports whether the entry at index exists, has not been evicted, and is
// below the decoder insertion watermark.
func (g *QpackDynamicTableGate) Ready(index uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := g.entryAtLocked(index); err != nil {
		return false
	}
	return index < g.decodeCount
}

// Insert appends one header field to the dynamic table. An empty name is
// rejected with ErrInvalidHeader while an empty value is allowed. The entry size
// is len(name) plus len(value) plus 32 bytes. An entry larger than the current
// capacity is rejected with ErrEntryTooLarge before any eviction. Otherwise the
// oldest entries are evicted until the new entry fits, then the entry is
// appended and its absolute index is returned.
func (g *QpackDynamicTableGate) Insert(name, value string) (QpackEntry, error) {
	entrySize := len(name) + len(value) + qpackEntryOverhead

	g.mu.Lock()
	defer g.mu.Unlock()

	if name == "" {
		g.stats.Rejected++
		return QpackEntry{}, ErrInvalidHeader
	}
	if entrySize > g.cfg.Capacity {
		g.stats.Rejected++
		return QpackEntry{}, ErrEntryTooLarge
	}

	// Evict strictly from the oldest live entry until the new entry fits.
	// Because eviction always removes the prefix of the absolute insertion
	// ledger, evicted indices are exactly [0, evictedCount) and the returned
	// absolute index is never reused.
	for g.usedBytes+entrySize > g.cfg.Capacity {
		g.evictOldestLocked()
	}

	entry := QpackEntry{
		Index: g.insertCount,
		Name:  name,
		Value: value,
		Size:  entrySize,
	}
	g.entries = append(g.entries, entry)
	g.usedBytes += entrySize
	g.insertCount++
	g.stats.Inserted++
	return entry, nil
}

// Resolve returns the live entry at one absolute index. An index at or above
// InsertCount is rejected with ErrIndexOutOfRange. An index that was already
// evicted is rejected with ErrEntryEvicted, never conflated with an index that
// never existed.
func (g *QpackDynamicTableGate) Resolve(index uint64) (QpackEntry, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.entryAtLocked(index)
}

// SetCapacity updates the byte ceiling. Negative values and values above the
// hard ceiling of 4096 bytes are rejected with ErrInvalidCapacity and leave the
// gate untouched. A smaller capacity immediately evicts the oldest entries
// until the remaining bytes fit; capacity zero is valid and empties the table.
func (g *QpackDynamicTableGate) SetCapacity(capacity int) error {
	if capacity < 0 || capacity > MaxQpackTableCapacity {
		return ErrInvalidCapacity
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg.Capacity = capacity
	for g.usedBytes > g.cfg.Capacity {
		g.evictOldestLocked()
	}
	return nil
}

// BeginBlock opens one header block and counts it as a blocked stream. Stream
// zero is rejected with ErrInvalidStream. Reopening an already open stream is
// rejected with ErrBlockOpen. When the configured number of open blocks is
// already at the hard ceiling of 64, the call is rejected with
// ErrBlockedStreamLimit and no state changes.
func (g *QpackDynamicTableGate) BeginBlock(stream uint64) error {
	if stream == 0 {
		return ErrInvalidStream
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, open := g.blocks[stream]; open {
		return ErrBlockOpen
	}
	if len(g.blocks) >= g.cfg.MaxBlockedStreams {
		return ErrBlockedStreamLimit
	}
	g.blocks[stream] = make(map[uint64]struct{})
	if len(g.blocks) > g.stats.PeakBlocked {
		g.stats.PeakBlocked = len(g.blocks)
	}
	return nil
}

// EndBlock closes one header block and releases its blocked-stream slot.
// Ending a stream that is not open is rejected with ErrBlockNotOpen.
func (g *QpackDynamicTableGate) EndBlock(stream uint64) error {
	if stream == 0 {
		return ErrInvalidStream
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, open := g.blocks[stream]; !open {
		return ErrBlockNotOpen
	}
	delete(g.blocks, stream)
	return nil
}

// ValidateRef checks one absolute index against the open block of stream and
// records it in the per-block reference set. The classification order is the
// ledger priority: missing block, out-of-range (never existed), evicted
// (existed but removed), duplicate within this block, and finally not-yet
// decoded (deferred without consuming the reference slot).
func (g *QpackDynamicTableGate) ValidateRef(stream, index uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	refs, blockOpen := g.blocks[stream]
	if !blockOpen {
		return ErrBlockNotOpen
	}
	if index >= g.insertCount {
		g.stats.OutOfRangeRefs++
		g.stats.Rejected++
		return ErrIndexOutOfRange
	}
	if index < g.evictedCount {
		g.stats.EvictedRefs++
		g.stats.Rejected++
		return ErrEntryEvicted
	}
	if _, duplicated := refs[index]; duplicated {
		g.stats.DuplicateRefs++
		g.stats.Rejected++
		return ErrDuplicateIndex
	}
	if index >= g.decodeCount {
		// Deferred, not rejected: the index is valid and live but the decoder
		// watermark has not reached it. It must not enter the per-block set.
		g.stats.NotReadyRefs++
		return ErrRefNotReady
	}
	refs[index] = struct{}{}
	return nil
}

// SetDecodeInsertCount advances the decoder insertion watermark. The count may
// stay equal, which is idempotent, but it must never regress and must never
// exceed InsertCount; either violation returns ErrDecodeOrder and leaves the
// watermark unchanged.
func (g *QpackDynamicTableGate) SetDecodeInsertCount(count uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if count < g.decodeCount || count > g.insertCount {
		return ErrDecodeOrder
	}
	g.decodeCount = count
	return nil
}

// Stats reports the counters and current gauges of the gate.
func (g *QpackDynamicTableGate) Stats() QpackTableStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := g.stats
	stats.Inserted = g.insertCount
	stats.Evicted = g.evictedCount
	stats.BlockedStreams = len(g.blocks)
	stats.Entries = len(g.entries)
	stats.UsedBytes = g.usedBytes
	stats.Capacity = g.cfg.Capacity
	stats.InsertCount = g.insertCount
	stats.DecodeCount = g.decodeCount
	return stats
}

// evictOldestLocked removes the oldest live entry, which always sits at the
// front of the live slice, and advances the absolute eviction watermark. The
// caller must hold g.mu.
func (g *QpackDynamicTableGate) evictOldestLocked() {
	if len(g.entries) == 0 {
		return
	}
	g.usedBytes -= g.entries[0].Size
	g.entries = g.entries[1:]
	g.evictedCount++
	g.stats.Evicted++
}

// entryAtLocked resolves an absolute index against the append-only insertion
// ledger and the prefix eviction watermark. The caller must hold g.mu.
func (g *QpackDynamicTableGate) entryAtLocked(index uint64) (QpackEntry, error) {
	if index >= g.insertCount {
		return QpackEntry{}, ErrIndexOutOfRange
	}
	if index < g.evictedCount {
		return QpackEntry{}, ErrEntryEvicted
	}
	offset := index - g.evictedCount
	if offset >= uint64(len(g.entries)) {
		return QpackEntry{}, ErrEntryEvicted
	}
	return g.entries[offset], nil
}

// Snapshot exports capacity, live entries, eviction and insertion watermarks,
// the decoder watermark, open blocks with their reference sets, and all
// counters as one checksummed payload. The payload carries a magic prefix and a
// SHA-256 checksum so that any truncation or byte corruption is detectable.
func (g *QpackDynamicTableGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	var body bytes.Buffer
	writeSnapshotUint32(&body, snapshotVersion)
	writeSnapshotUint64(&body, uint64(g.cfg.Capacity))
	writeSnapshotUint32(&body, uint32(g.cfg.MaxBlockedStreams))
	writeSnapshotUint64(&body, g.insertCount)
	writeSnapshotUint64(&body, g.evictedCount)
	writeSnapshotUint64(&body, g.decodeCount)
	writeSnapshotUint64(&body, g.stats.Rejected)
	writeSnapshotUint64(&body, g.stats.DuplicateRefs)
	writeSnapshotUint64(&body, g.stats.OutOfRangeRefs)
	writeSnapshotUint64(&body, g.stats.EvictedRefs)
	writeSnapshotUint64(&body, g.stats.NotReadyRefs)
	writeSnapshotUint64(&body, uint64(g.stats.PeakBlocked))

	writeSnapshotUint32(&body, uint32(len(g.entries)))
	for _, entry := range g.entries {
		writeSnapshotString(&body, entry.Name)
		writeSnapshotString(&body, entry.Value)
	}

	streams := make([]uint64, 0, len(g.blocks))
	for stream := range g.blocks {
		streams = append(streams, stream)
	}
	sort.Slice(streams, func(i, j int) bool { return streams[i] < streams[j] })
	writeSnapshotUint32(&body, uint32(len(streams)))
	for _, stream := range streams {
		writeSnapshotUint64(&body, stream)
		refs := g.blocks[stream]
		indices := make([]uint64, 0, len(refs))
		for index := range refs {
			indices = append(indices, index)
		}
		sort.Slice(indices, func(i, j int) bool { return indices[i] < indices[j] })
		writeSnapshotUint32(&body, uint32(len(indices)))
		for _, index := range indices {
			writeSnapshotUint64(&body, index)
		}
	}

	digest := sha256.Sum256(body.Bytes())
	payload := make([]byte, 0, len(snapshotMagic)+8+body.Len()+sha256.Size)
	payload = append(payload, snapshotMagic[:]...)
	var lengthBuffer [8]byte
	binary.BigEndian.PutUint64(lengthBuffer[:], uint64(body.Len()))
	payload = append(payload, lengthBuffer[:]...)
	payload = append(payload, body.Bytes()...)
	payload = append(payload, digest[:]...)
	return payload, nil
}

// Restore validates a snapshot in full and only then replaces the gate state.
// A malformed, truncated, corrupted or semantically inconsistent payload is
// rejected with ErrBadSnapshot and leaves the gate atomically unchanged.
func (g *QpackDynamicTableGate) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = restored.cfg
	g.entries = restored.entries
	g.usedBytes = restored.usedBytes
	g.insertCount = restored.insertCount
	g.evictedCount = restored.evictedCount
	g.decodeCount = restored.decodeCount
	g.blocks = restored.blocks
	g.stats = restored.stats
	return nil
}

var snapshotMagic = [8]byte{'Q', 'P', 'A', 'C', 'K', 'G', 'T', '1'}

const snapshotVersion uint32 = 1

// decodedGate is the fully validated state reconstructed from a snapshot.
type decodedGate struct {
	cfg          QpackConfig
	entries      []QpackEntry
	usedBytes    int
	insertCount  uint64
	evictedCount uint64
	decodeCount  uint64
	blocks       map[uint64]map[uint64]struct{}
	stats        QpackTableStats
}

func writeSnapshotUint32(buffer *bytes.Buffer, value uint32) {
	var encoded [4]byte
	binary.BigEndian.PutUint32(encoded[:], value)
	buffer.Write(encoded[:])
}

func writeSnapshotUint64(buffer *bytes.Buffer, value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	buffer.Write(encoded[:])
}

func writeSnapshotString(buffer *bytes.Buffer, value string) {
	writeSnapshotUint32(buffer, uint32(len(value)))
	buffer.WriteString(value)
}

// snapshotReader is a bounds-checked big-endian reader over a snapshot body.
type snapshotReader struct {
	data []byte
	off  int
}

func (r *snapshotReader) remaining() int {
	return len(r.data) - r.off
}

func (r *snapshotReader) readUint32() (uint32, error) {
	if r.remaining() < 4 {
		return 0, ErrBadSnapshot
	}
	value := binary.BigEndian.Uint32(r.data[r.off : r.off+4])
	r.off += 4
	return value, nil
}

func (r *snapshotReader) readUint64() (uint64, error) {
	if r.remaining() < 8 {
		return 0, ErrBadSnapshot
	}
	value := binary.BigEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return value, nil
}

func (r *snapshotReader) readString() (string, error) {
	length, err := r.readUint32()
	if err != nil || uint64(length) > uint64(r.remaining()) {
		return "", ErrBadSnapshot
	}
	start := r.off
	r.off += int(length)
	return string(r.data[start:r.off]), nil
}

// decodeSnapshot performs framing, checksum, structural and semantic
// validation. It builds a fresh decodedGate and never touches the live gate, so
// a failure cannot leave a half-restored state behind.
func decodeSnapshot(data []byte) (*decodedGate, error) {
	digestSize := sha256.Size
	headerSize := len(snapshotMagic) + 8
	if len(data) < headerSize+digestSize {
		return nil, ErrBadSnapshot
	}
	if !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic[:]) {
		return nil, ErrBadSnapshot
	}
	bodyLength := binary.BigEndian.Uint64(data[len(snapshotMagic) : len(snapshotMagic)+8])
	bodyStart := headerSize
	bodyEnd := bodyStart + int(bodyLength)
	if bodyLength > uint64(len(data)-bodyStart-digestSize) || bodyEnd != len(data)-digestSize {
		return nil, ErrBadSnapshot
	}
	body := data[bodyStart:bodyEnd]
	wantDigest := sha256.Sum256(body)
	if !bytes.Equal(data[bodyEnd:], wantDigest[:]) {
		return nil, ErrBadSnapshot
	}

	reader := &snapshotReader{data: body}
	version, err := reader.readUint32()
	if err != nil || version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	capacity, err := reader.readUint64()
	if err != nil || capacity > MaxQpackTableCapacity {
		return nil, ErrBadSnapshot
	}
	maxBlocked, err := reader.readUint32()
	if err != nil || maxBlocked == 0 || maxBlocked > MaxQpackBlockedStreams {
		return nil, ErrBadSnapshot
	}
	insertCount, err := reader.readUint64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	evictedCount, err := reader.readUint64()
	if err != nil || evictedCount > insertCount {
		return nil, ErrBadSnapshot
	}
	decodeCount, err := reader.readUint64()
	if err != nil || decodeCount > insertCount {
		return nil, ErrBadSnapshot
	}
	rejected, err := reader.readUint64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	duplicateRefs, err := reader.readUint64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	outOfRangeRefs, err := reader.readUint64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	evictedRefs, err := reader.readUint64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	notReadyRefs, err := reader.readUint64()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	peakBlocked, err := reader.readUint64()
	if err != nil || peakBlocked > uint64(maxBlocked) {
		return nil, ErrBadSnapshot
	}

	liveEntryCount, err := reader.readUint32()
	if err != nil || uint64(liveEntryCount) != insertCount-evictedCount {
		return nil, ErrBadSnapshot
	}
	entries := make([]QpackEntry, 0, liveEntryCount)
	usedBytes := 0
	for i := uint32(0); i < liveEntryCount; i++ {
		name, readErr := reader.readString()
		if readErr != nil {
			return nil, ErrBadSnapshot
		}
		value, readErr := reader.readString()
		if readErr != nil {
			return nil, ErrBadSnapshot
		}
		if name == "" {
			return nil, ErrBadSnapshot
		}
		size := len(name) + len(value) + qpackEntryOverhead
		if size > int(capacity) || usedBytes > int(capacity)-size {
			return nil, ErrBadSnapshot
		}
		entries = append(entries, QpackEntry{
			Index: evictedCount + uint64(i),
			Name:  name,
			Value: value,
			Size:  size,
		})
		usedBytes += size
	}

	blockCount, err := reader.readUint32()
	if err != nil || blockCount > maxBlocked {
		return nil, ErrBadSnapshot
	}
	blocks := make(map[uint64]map[uint64]struct{}, blockCount)
	for i := uint32(0); i < blockCount; i++ {
		stream, readErr := reader.readUint64()
		if readErr != nil || stream == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := blocks[stream]; exists {
			return nil, ErrBadSnapshot
		}
		refCount, readErr := reader.readUint32()
		if readErr != nil {
			return nil, ErrBadSnapshot
		}
		refs := make(map[uint64]struct{}, refCount)
		for j := uint32(0); j < refCount; j++ {
			index, readErr := reader.readUint64()
			if readErr != nil || index >= decodeCount {
				return nil, ErrBadSnapshot
			}
			if _, duplicated := refs[index]; duplicated {
				return nil, ErrBadSnapshot
			}
			refs[index] = struct{}{}
		}
		blocks[stream] = refs
	}

	if reader.remaining() != 0 || uint64(len(blocks)) > peakBlocked {
		return nil, ErrBadSnapshot
	}

	return &decodedGate{
		cfg: QpackConfig{
			Capacity:          int(capacity),
			MaxBlockedStreams: int(maxBlocked),
		},
		entries:      entries,
		usedBytes:    usedBytes,
		insertCount:  insertCount,
		evictedCount: evictedCount,
		decodeCount:  decodeCount,
		blocks:       blocks,
		stats: QpackTableStats{
			Inserted:       insertCount,
			Evicted:        evictedCount,
			Rejected:       rejected,
			DuplicateRefs:  duplicateRefs,
			OutOfRangeRefs: outOfRangeRefs,
			EvictedRefs:    evictedRefs,
			NotReadyRefs:   notReadyRefs,
			BlockedStreams: len(blocks),
			PeakBlocked:    int(peakBlocked),
			Entries:        len(entries),
			UsedBytes:      usedBytes,
			Capacity:       int(capacity),
			InsertCount:    insertCount,
			DecodeCount:    decodeCount,
		},
	}, nil
}
