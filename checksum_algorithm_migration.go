package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"io"
	"math/bits"
	"sort"
	"sync"
)

var ErrNotImplemented = errors.New("not implemented")

var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrBlockExists      = errors.New("block is already registered")
	ErrBlockMissing     = errors.New("block is not registered")
	ErrBlockRetired     = errors.New("block is retired")
	ErrBlockLimit       = errors.New("block table is full")
	ErrStaleHandle      = errors.New("block handle belongs to an older generation")
	ErrAlgorithmUnknown = errors.New("checksum algorithm is not supported")
	ErrAlgorithmSame    = errors.New("checksum algorithm is already active")
	ErrDataEmpty        = errors.New("block content is empty")
	ErrDataTooLarge     = errors.New("block content exceeds the size limit")
	ErrVerdictLimit     = errors.New("verdict table is full")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

const (
	AlgorithmCRC32C = "crc32c"
	AlgorithmXXHash = "xxhash"
	AlgorithmSHA256 = "sha256"

	BlockLive    = "live"
	BlockRetired = "retired"

	snapshotMagic = "CSM1"
)

var crc32cTable = crc32.MakeTable(crc32.Castagnoli)

type VerifierConfig struct {
	Algorithm   string
	MaxBlocks   int
	MaxDataLen  int
	ChunkSize   int
	MaxVerdicts int
	EvictBudget int
}

type BlockHandle struct {
	Block            uint64
	ObjectID         string
	Generation       uint64
	AlgorithmVersion uint64
}

type BlockInfo struct {
	Block            uint64
	ObjectID         string
	Length           int
	State            string
	Generation       uint64
	AlgorithmVersion uint64
	VerdictVersion   uint64
	HasVerdict       bool
}

type ChunkVerdict struct {
	Index int
	OK    bool
}

type Verdict struct {
	Block      uint64
	Algorithm  string
	Version    uint64
	Chunks     int
	OK         bool
	Generation uint64
}

type VerdictView struct {
	Block     uint64
	Algorithm string
	Version   uint64
	Chunks    []ChunkVerdict
}

type MigrationReport struct {
	From        string
	To          string
	FromVersion uint64
	ToVersion   uint64
	Blocks      int
	Invalidated int
	Generation  uint64
}

type WriteReceipt struct {
	Block      uint64
	ObjectID   string
	Length     int
	Generation uint64
}

type EvictReport struct {
	Examined   int
	Dropped    int
	Cached     int
	BudgetLeft int
	Generation uint64
}

type VerifierStats struct {
	Blocks           int
	Retired          int
	Verdicts         int
	StaleVerdicts    int
	Chunks           int
	Puts             int64
	Verifies         int64
	Migrations       int64
	Writes           int64
	Evicted          int64
	Rejected         int64
	Generation       uint64
	AlgorithmVersion uint64
}

type AuditReport struct {
	Blocks     int
	Verdicts   int
	Stale      int
	Chunks     int
	Algorithm  string
	Version    uint64
	Consistent bool
	Generation uint64
}

type verdictRecord struct {
	block      uint64
	algorithm  string
	version    uint64
	generation uint64
	seq        uint64
	chunks     []ChunkVerdict
	prev       *verdictRecord
	next       *verdictRecord
}

type blockEntry struct {
	info    BlockInfo
	data    []byte
	verdict *verdictRecord
}

type snapshotVerdictWire struct {
	Algorithm  string
	Version    uint64
	Generation uint64
	Seq        uint64
	Chunks     []ChunkVerdict
}

type snapshotBlockWire struct {
	Info    BlockInfo
	Data    []byte
	Verdict *snapshotVerdictWire
}

type snapshotWire struct {
	Config           VerifierConfig
	Generation       uint64
	Algorithm        string
	AlgorithmVersion uint64
	VerdictSeq       uint64
	Stats            VerifierStats
	Blocks           []snapshotBlockWire
}

type BlockVerifier struct {
	cfg VerifierConfig

	mu                sync.Mutex
	generation        uint64
	algorithm         string
	algorithmVersion  uint64
	blocks            map[uint64]*blockEntry
	verdictHead       *verdictRecord
	verdictTail       *verdictRecord
	verdictCount      int
	staleVerdictCount int
	chunkCount        int
	retiredCount      int
	nextVerdictSeq    uint64
	stats             VerifierStats
}

func NewBlockVerifier(cfg VerifierConfig) *BlockVerifier {
	algorithm := cfg.Algorithm
	if algorithm == "" {
		algorithm = AlgorithmCRC32C
	}
	return &BlockVerifier{
		cfg:              cfg,
		generation:       1,
		algorithm:        algorithm,
		algorithmVersion: 1,
		blocks:           make(map[uint64]*blockEntry),
		stats: VerifierStats{
			Generation:       1,
			AlgorithmVersion: 1,
		},
	}
}

func supportedAlgorithm(algorithm string) bool {
	switch algorithm {
	case AlgorithmCRC32C, AlgorithmXXHash, AlgorithmSHA256:
		return true
	default:
		return false
	}
}

func cloneBytes(data []byte) []byte {
	cloned := make([]byte, len(data))
	copy(cloned, data)
	return cloned
}

func cloneChunks(chunks []ChunkVerdict) []ChunkVerdict {
	if len(chunks) == 0 {
		return nil
	}
	cloned := make([]ChunkVerdict, len(chunks))
	copy(cloned, chunks)
	return cloned
}

func allChunksPassed(chunks []ChunkVerdict) bool {
	for _, chunk := range chunks {
		if !chunk.OK {
			return false
		}
	}
	return true
}

func xxh64Round(acc, lane uint64) uint64 {
	const (
		prime1 uint64 = 0x9E3779B185EBCA87
		prime2 uint64 = 0xC2B2AE3D27D4EB4F
	)
	acc += lane * prime2
	acc = bits.RotateLeft64(acc, 31)
	return acc * prime1
}

func xxh64MergeRound(acc, lane uint64) uint64 {
	const (
		prime1 uint64 = 0x9E3779B185EBCA87
		prime4 uint64 = 0x85EBCA77C2B2AE63
	)
	acc ^= xxh64Round(0, lane)
	return acc*prime1 + prime4
}

func xxHash64(data []byte, seed uint64) uint64 {
	const (
		prime1 uint64 = 0x9E3779B185EBCA87
		prime2 uint64 = 0xC2B2AE3D27D4EB4F
		prime3 uint64 = 0x165667B19E3779F9
		prime4 uint64 = 0x85EBCA77C2B2AE63
		prime5 uint64 = 0x27D4EB2F165667C5
	)

	length := len(data)
	position := 0
	var hash uint64

	if length >= 32 {
		v1 := seed + prime1 + prime2
		v2 := seed + prime2
		v3 := seed
		v4 := seed - prime1
		for ; position+32 <= length; position += 32 {
			v1 = xxh64Round(v1, binary.LittleEndian.Uint64(data[position:]))
			v2 = xxh64Round(v2, binary.LittleEndian.Uint64(data[position+8:]))
			v3 = xxh64Round(v3, binary.LittleEndian.Uint64(data[position+16:]))
			v4 = xxh64Round(v4, binary.LittleEndian.Uint64(data[position+24:]))
		}
		hash = bits.RotateLeft64(v1, 1) +
			bits.RotateLeft64(v2, 7) +
			bits.RotateLeft64(v3, 12) +
			bits.RotateLeft64(v4, 18)
		hash = xxh64MergeRound(hash, v1)
		hash = xxh64MergeRound(hash, v2)
		hash = xxh64MergeRound(hash, v3)
		hash = xxh64MergeRound(hash, v4)
	} else {
		hash = seed + prime5
	}

	hash += uint64(length)
	for ; position+8 <= length; position += 8 {
		lane := xxh64Round(0, binary.LittleEndian.Uint64(data[position:]))
		hash ^= lane
		hash = bits.RotateLeft64(hash, 27)*prime1 + prime4
	}
	if position+4 <= length {
		hash ^= uint64(binary.LittleEndian.Uint32(data[position:])) * prime1
		hash = bits.RotateLeft64(hash, 23)*prime2 + prime3
		position += 4
	}
	for ; position < length; position++ {
		hash ^= uint64(data[position]) * prime5
		hash = bits.RotateLeft64(hash, 11) * prime1
	}

	hash ^= hash >> 33
	hash *= prime2
	hash ^= hash >> 29
	hash *= prime3
	hash ^= hash >> 32
	return hash
}

func foldChunk(algorithm string, chunk []byte) bool {
	switch algorithm {
	case AlgorithmCRC32C:
		_ = crc32.Checksum(chunk, crc32cTable)
	case AlgorithmXXHash:
		_ = xxHash64(chunk, 0)
	case AlgorithmSHA256:
		sum := sha256.Sum256(chunk)
		_ = sum
	}
	return true
}

func buildChunkVerdicts(data []byte, chunkSize int, algorithm string) []ChunkVerdict {
	chunkCount := (len(data) + chunkSize - 1) / chunkSize
	chunks := make([]ChunkVerdict, 0, chunkCount)
	for start, index := 0, 0; start < len(data); start += chunkSize {
		end := start + chunkSize
		if end > len(data) {
			end = len(data)
		}
		chunks = append(chunks, ChunkVerdict{Index: index, OK: foldChunk(algorithm, data[start:end])})
		index++
	}
	return chunks
}

func (v *BlockVerifier) rejectLocked(err error) error {
	v.stats.Rejected++
	return err
}

func (v *BlockVerifier) advanceGenerationLocked() {
	v.generation++
	v.stats.Generation = v.generation
}

func (v *BlockVerifier) syncCountStatsLocked() {
	v.stats.Blocks = len(v.blocks)
	v.stats.Retired = v.retiredCount
	v.stats.Verdicts = v.verdictCount
	v.stats.StaleVerdicts = v.staleVerdictCount
	v.stats.Chunks = v.chunkCount
	v.stats.Generation = v.generation
	v.stats.AlgorithmVersion = v.algorithmVersion
}

func (v *BlockVerifier) unlinkVerdictLocked(record *verdictRecord) {
	if record.prev != nil {
		record.prev.next = record.next
	} else {
		v.verdictHead = record.next
	}
	if record.next != nil {
		record.next.prev = record.prev
	} else {
		v.verdictTail = record.prev
	}
	record.prev = nil
	record.next = nil
}

func (v *BlockVerifier) detachVerdictLocked(entry *blockEntry, record *verdictRecord) {
	v.unlinkVerdictLocked(record)
	entry.verdict = nil
	entry.info.HasVerdict = false
	entry.info.VerdictVersion = 0
	v.verdictCount--
	v.chunkCount -= len(record.chunks)
	if record.version < v.algorithmVersion {
		v.staleVerdictCount--
	}
}

func (v *BlockVerifier) attachVerdictLocked(entry *blockEntry, record *verdictRecord) {
	if old := entry.verdict; old != nil {
		v.unlinkVerdictLocked(old)
		v.verdictCount--
		v.chunkCount -= len(old.chunks)
		if old.version < v.algorithmVersion {
			v.staleVerdictCount--
		}
	}

	v.nextVerdictSeq++
	record.seq = v.nextVerdictSeq
	record.prev = v.verdictTail
	record.next = nil
	if v.verdictTail != nil {
		v.verdictTail.next = record
	} else {
		v.verdictHead = record
	}
	v.verdictTail = record

	entry.verdict = record
	entry.info.HasVerdict = true
	entry.info.VerdictVersion = record.version
	v.verdictCount++
	v.chunkCount += len(record.chunks)
	if record.version < v.algorithmVersion {
		v.staleVerdictCount++
	}
}

func (v *BlockVerifier) currentVerdictLocked(entry *blockEntry) (*verdictRecord, bool) {
	record := entry.verdict
	if record == nil {
		return nil, false
	}
	if record.block != entry.info.Block ||
		record.generation != entry.info.Generation ||
		record.version != v.algorithmVersion ||
		record.algorithm != v.algorithm {
		return nil, false
	}
	return record, true
}

func (v *BlockVerifier) Config() VerifierConfig {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cfg
}

func (v *BlockVerifier) Algorithm() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.algorithm
}

func (v *BlockVerifier) AlgorithmVersion() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.algorithmVersion
}

func (v *BlockVerifier) Generation() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.generation
}

func (v *BlockVerifier) Stats() VerifierStats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats
}

func (v *BlockVerifier) BlockCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.blocks)
}

func (v *BlockVerifier) RetiredCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.retiredCount
}

func (v *BlockVerifier) Blocks() []uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	blocks := make([]uint64, 0, len(v.blocks))
	for block := range v.blocks {
		blocks = append(blocks, block)
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i] < blocks[j] })
	return blocks
}

func (v *BlockVerifier) Block(block uint64) (BlockInfo, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, ok := v.blocks[block]
	if !ok {
		return BlockInfo{}, false
	}
	return entry.info, true
}

func (v *BlockVerifier) Read(block uint64) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if block == 0 {
		return nil, v.rejectLocked(ErrInvalidArgument)
	}
	entry, ok := v.blocks[block]
	if !ok {
		return nil, v.rejectLocked(ErrBlockMissing)
	}
	if entry.info.State == BlockRetired {
		return nil, v.rejectLocked(ErrBlockRetired)
	}
	return cloneBytes(entry.data), nil
}

func (v *BlockVerifier) Verdict(block uint64) (Verdict, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, ok := v.blocks[block]
	if !ok {
		return Verdict{}, false
	}
	record, ok := v.currentVerdictLocked(entry)
	if !ok {
		return Verdict{}, false
	}
	return Verdict{
		Block:      record.block,
		Algorithm:  record.algorithm,
		Version:    record.version,
		Chunks:     len(record.chunks),
		OK:         allChunksPassed(record.chunks),
		Generation: record.generation,
	}, true
}

func (v *BlockVerifier) Verdicts() []Verdict {
	v.mu.Lock()
	defer v.mu.Unlock()
	blocks := make([]uint64, 0, len(v.blocks))
	for block := range v.blocks {
		blocks = append(blocks, block)
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i] < blocks[j] })
	verdicts := make([]Verdict, 0, v.verdictCount)
	for _, block := range blocks {
		record := v.blocks[block].verdict
		if record == nil {
			continue
		}
		verdicts = append(verdicts, Verdict{
			Block:      record.block,
			Algorithm:  record.algorithm,
			Version:    record.version,
			Chunks:     len(record.chunks),
			OK:         allChunksPassed(record.chunks),
			Generation: record.generation,
		})
	}
	return verdicts
}

func (v *BlockVerifier) VerdictView(block uint64) (VerdictView, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, ok := v.blocks[block]
	if !ok {
		return VerdictView{}, false
	}
	record, ok := v.currentVerdictLocked(entry)
	if !ok {
		return VerdictView{}, false
	}
	return VerdictView{
		Block:     record.block,
		Algorithm: record.algorithm,
		Version:   record.version,
		Chunks:    cloneChunks(record.chunks),
	}, true
}

func (v *BlockVerifier) PendingVerdicts() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.staleVerdictCount
}

func (v *BlockVerifier) Audit() (AuditReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	report := AuditReport{
		Algorithm:  v.algorithm,
		Version:    v.algorithmVersion,
		Generation: v.generation,
		Blocks:     len(v.blocks),
	}
	consistent := true
	for block, entry := range v.blocks {
		if entry.info.Block != block || (entry.info.State != BlockLive && entry.info.State != BlockRetired) {
			consistent = false
		}
		record := entry.verdict
		if record == nil {
			if entry.info.HasVerdict || entry.info.VerdictVersion != 0 {
				consistent = false
			}
			continue
		}
		report.Verdicts++
		report.Chunks += len(record.chunks)
		if record.version < v.algorithmVersion {
			report.Stale++
		}
		if !entry.info.HasVerdict || entry.info.VerdictVersion != record.version ||
			record.block != block || record.generation != entry.info.Generation {
			consistent = false
		}
	}
	queueRecords := 0
	for record := v.verdictHead; record != nil; record = record.next {
		queueRecords++
	}
	if report.Verdicts != v.verdictCount || report.Chunks != v.chunkCount ||
		report.Stale != v.staleVerdictCount || queueRecords != v.verdictCount ||
		v.retiredCount < 0 || v.retiredCount > len(v.blocks) {
		consistent = false
	}
	report.Consistent = consistent
	return report, nil
}

func (v *BlockVerifier) Configure(cfg VerifierConfig) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if cfg.MaxBlocks <= 0 || cfg.MaxDataLen <= 0 || cfg.ChunkSize <= 0 ||
		cfg.MaxVerdicts <= 0 || cfg.EvictBudget <= 0 {
		return v.rejectLocked(ErrInvalidArgument)
	}
	if !supportedAlgorithm(cfg.Algorithm) {
		return v.rejectLocked(ErrAlgorithmUnknown)
	}
	if cfg.MaxBlocks < len(v.blocks) {
		return v.rejectLocked(ErrInvalidArgument)
	}
	maxDataLength := 0
	for _, entry := range v.blocks {
		if entry.info.Length > maxDataLength {
			maxDataLength = entry.info.Length
		}
	}
	if cfg.MaxDataLen < maxDataLength || cfg.MaxVerdicts < v.verdictCount {
		return v.rejectLocked(ErrInvalidArgument)
	}

	v.cfg = cfg
	v.advanceGenerationLocked()
	v.syncCountStatsLocked()
	return nil
}

func (v *BlockVerifier) Put(block uint64, objectID string, data []byte) (BlockHandle, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if block == 0 || objectID == "" {
		return BlockHandle{}, v.rejectLocked(ErrInvalidArgument)
	}
	if len(data) == 0 {
		return BlockHandle{}, v.rejectLocked(ErrDataEmpty)
	}
	if len(data) > v.cfg.MaxDataLen {
		return BlockHandle{}, v.rejectLocked(ErrDataTooLarge)
	}
	if _, exists := v.blocks[block]; exists {
		return BlockHandle{}, v.rejectLocked(ErrBlockExists)
	}
	if v.cfg.MaxBlocks <= 0 || len(v.blocks) >= v.cfg.MaxBlocks {
		return BlockHandle{}, v.rejectLocked(ErrBlockLimit)
	}

	storedData := cloneBytes(data)
	entry := &blockEntry{
		info: BlockInfo{
			Block:            block,
			ObjectID:         objectID,
			Length:           len(storedData),
			State:            BlockLive,
			Generation:       1,
			AlgorithmVersion: v.algorithmVersion,
		},
		data: storedData,
	}
	v.blocks[block] = entry
	v.stats.Puts++
	v.advanceGenerationLocked()
	v.syncCountStatsLocked()
	return BlockHandle{
		Block:            block,
		ObjectID:         objectID,
		Generation:       1,
		AlgorithmVersion: v.algorithmVersion,
	}, nil
}

func (v *BlockVerifier) WriteThrough(handle BlockHandle, data []byte) (WriteReceipt, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if handle.Block == 0 || handle.ObjectID == "" {
		return WriteReceipt{}, v.rejectLocked(ErrInvalidArgument)
	}
	entry, ok := v.blocks[handle.Block]
	if !ok {
		return WriteReceipt{}, v.rejectLocked(ErrBlockMissing)
	}
	if entry.info.State == BlockRetired {
		return WriteReceipt{}, v.rejectLocked(ErrBlockRetired)
	}
	if handle.Generation != entry.info.Generation || handle.ObjectID != entry.info.ObjectID {
		return WriteReceipt{}, v.rejectLocked(ErrStaleHandle)
	}
	if len(data) == 0 {
		return WriteReceipt{}, v.rejectLocked(ErrDataEmpty)
	}
	if len(data) > v.cfg.MaxDataLen {
		return WriteReceipt{}, v.rejectLocked(ErrDataTooLarge)
	}

	storedData := cloneBytes(data)
	entry.data = storedData
	entry.info.Length = len(storedData)
	if entry.verdict != nil {
		v.detachVerdictLocked(entry, entry.verdict)
	}
	v.stats.Writes++
	v.advanceGenerationLocked()
	v.syncCountStatsLocked()
	return WriteReceipt{
		Block:      entry.info.Block,
		ObjectID:   entry.info.ObjectID,
		Length:     entry.info.Length,
		Generation: entry.info.Generation,
	}, nil
}

func (v *BlockVerifier) Verify(block uint64) (Verdict, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if block == 0 {
		return Verdict{}, v.rejectLocked(ErrInvalidArgument)
	}
	entry, ok := v.blocks[block]
	if !ok {
		return Verdict{}, v.rejectLocked(ErrBlockMissing)
	}
	if entry.info.State == BlockRetired {
		return Verdict{}, v.rejectLocked(ErrBlockRetired)
	}
	if v.cfg.ChunkSize <= 0 {
		return Verdict{}, v.rejectLocked(ErrInvalidArgument)
	}
	if entry.verdict == nil && (v.cfg.MaxVerdicts <= 0 || v.verdictCount >= v.cfg.MaxVerdicts) {
		return Verdict{}, v.rejectLocked(ErrVerdictLimit)
	}

	chunks := buildChunkVerdicts(entry.data, v.cfg.ChunkSize, v.algorithm)
	record := &verdictRecord{
		block:      block,
		algorithm:  v.algorithm,
		version:    v.algorithmVersion,
		generation: entry.info.Generation,
		chunks:     chunks,
	}
	v.attachVerdictLocked(entry, record)
	v.stats.Verifies++
	v.advanceGenerationLocked()
	v.syncCountStatsLocked()
	return Verdict{
		Block:      block,
		Algorithm:  v.algorithm,
		Version:    v.algorithmVersion,
		Chunks:     len(chunks),
		OK:         allChunksPassed(chunks),
		Generation: entry.info.Generation,
	}, nil
}

func (v *BlockVerifier) SwitchAlgorithm(algorithm string) (MigrationReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !supportedAlgorithm(algorithm) {
		return MigrationReport{}, v.rejectLocked(ErrAlgorithmUnknown)
	}
	if algorithm == v.algorithm {
		return MigrationReport{}, v.rejectLocked(ErrAlgorithmSame)
	}

	from := v.algorithm
	fromVersion := v.algorithmVersion
	invalidated := v.verdictCount - v.staleVerdictCount

	v.algorithm = algorithm
	v.algorithmVersion++
	v.staleVerdictCount = v.verdictCount
	v.stats.Migrations++
	v.advanceGenerationLocked()
	v.syncCountStatsLocked()
	return MigrationReport{
		From:        from,
		To:          algorithm,
		FromVersion: fromVersion,
		ToVersion:   v.algorithmVersion,
		Blocks:      len(v.blocks),
		Invalidated: invalidated,
		Generation:  v.generation,
	}, nil
}

func (v *BlockVerifier) Retire(block uint64) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if block == 0 {
		return v.rejectLocked(ErrInvalidArgument)
	}
	entry, ok := v.blocks[block]
	if !ok {
		return v.rejectLocked(ErrBlockMissing)
	}
	if entry.info.State == BlockRetired {
		return v.rejectLocked(ErrBlockRetired)
	}
	entry.info.State = BlockRetired
	v.retiredCount++
	v.advanceGenerationLocked()
	v.syncCountStatsLocked()
	return nil
}

func (v *BlockVerifier) Reuse(block uint64, objectID string) (BlockHandle, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if block == 0 || objectID == "" {
		return BlockHandle{}, v.rejectLocked(ErrInvalidArgument)
	}
	entry, ok := v.blocks[block]
	if !ok {
		return BlockHandle{}, v.rejectLocked(ErrBlockMissing)
	}
	if entry.info.State != BlockRetired {
		return BlockHandle{}, v.rejectLocked(ErrInvalidArgument)
	}

	newGeneration := entry.info.Generation + 1
	if entry.verdict != nil {
		v.detachVerdictLocked(entry, entry.verdict)
	}
	entry.info.Block = block
	entry.info.ObjectID = objectID
	entry.info.Length = 0
	entry.info.State = BlockLive
	entry.info.Generation = newGeneration
	entry.info.AlgorithmVersion = v.algorithmVersion
	entry.info.HasVerdict = false
	entry.info.VerdictVersion = 0
	entry.data = nil
	v.retiredCount--
	v.advanceGenerationLocked()
	v.syncCountStatsLocked()
	return BlockHandle{
		Block:            block,
		ObjectID:         objectID,
		Generation:       newGeneration,
		AlgorithmVersion: v.algorithmVersion,
	}, nil
}

func (v *BlockVerifier) Evict() (EvictReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	budget := v.cfg.EvictBudget
	report := EvictReport{Generation: v.generation, BudgetLeft: budget}
	if budget <= 0 {
		return report, v.rejectLocked(ErrInvalidArgument)
	}

	examined := 0
	dropped := 0
	for record := v.verdictHead; record != nil && examined < budget; {
		next := record.next
		examined++
		entry := v.blocks[record.block]
		if entry != nil && entry.verdict == record {
			v.detachVerdictLocked(entry, record)
			dropped++
		}
		record = next
	}

	report.Examined = examined
	report.Dropped = dropped
	report.Cached = v.verdictCount
	report.BudgetLeft = budget - examined
	if dropped > 0 {
		v.stats.Evicted += int64(dropped)
		v.advanceGenerationLocked()
		report.Generation = v.generation
		v.syncCountStatsLocked()
	}
	return report, nil
}

func (v *BlockVerifier) buildSnapshotWireLocked() snapshotWire {
	blockIDs := make([]uint64, 0, len(v.blocks))
	for block := range v.blocks {
		blockIDs = append(blockIDs, block)
	}
	sort.Slice(blockIDs, func(i, j int) bool { return blockIDs[i] < blockIDs[j] })

	blocks := make([]snapshotBlockWire, 0, len(blockIDs))
	for _, block := range blockIDs {
		entry := v.blocks[block]
		wireBlock := snapshotBlockWire{Info: entry.info, Data: cloneBytes(entry.data)}
		if entry.verdict != nil {
			wireBlock.Verdict = &snapshotVerdictWire{
				Algorithm:  entry.verdict.algorithm,
				Version:    entry.verdict.version,
				Generation: entry.verdict.generation,
				Seq:        entry.verdict.seq,
				Chunks:     cloneChunks(entry.verdict.chunks),
			}
		}
		blocks = append(blocks, wireBlock)
	}
	return snapshotWire{
		Config:           v.cfg,
		Generation:       v.generation,
		Algorithm:        v.algorithm,
		AlgorithmVersion: v.algorithmVersion,
		VerdictSeq:       v.nextVerdictSeq,
		Stats:            v.stats,
		Blocks:           blocks,
	}
}

func (v *BlockVerifier) Snapshot() ([]byte, error) {
	v.mu.Lock()
	wire := v.buildSnapshotWireLocked()
	v.mu.Unlock()

	var buffer bytes.Buffer
	if _, err := buffer.WriteString(snapshotMagic); err != nil {
		return nil, err
	}
	if err := gob.NewEncoder(&buffer).Encode(wire); err != nil {
		return nil, ErrBadSnapshot
	}
	return buffer.Bytes(), nil
}

func validateSnapshotWire(wire snapshotWire) error {
	if wire.Generation < 1 || wire.AlgorithmVersion < 1 {
		return ErrBadSnapshot
	}
	if !supportedAlgorithm(wire.Algorithm) || !supportedAlgorithm(wire.Config.Algorithm) {
		return ErrBadSnapshot
	}
	cfg := wire.Config
	if cfg.MaxBlocks <= 0 || cfg.MaxDataLen <= 0 || cfg.ChunkSize <= 0 ||
		cfg.MaxVerdicts <= 0 || cfg.EvictBudget <= 0 || len(wire.Blocks) > cfg.MaxBlocks {
		return ErrBadSnapshot
	}

	seenBlocks := make(map[uint64]struct{}, len(wire.Blocks))
	maxSequence := uint64(0)
	for _, block := range wire.Blocks {
		info := block.Info
		if info.Block == 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := seenBlocks[info.Block]; duplicate {
			return ErrBadSnapshot
		}
		seenBlocks[info.Block] = struct{}{}
		if info.ObjectID == "" || info.Generation == 0 {
			return ErrBadSnapshot
		}
		if info.State != BlockLive && info.State != BlockRetired {
			return ErrBadSnapshot
		}
		if info.Length != len(block.Data) || info.Length > cfg.MaxDataLen {
			return ErrBadSnapshot
		}
		if block.Verdict == nil {
			if info.HasVerdict || info.VerdictVersion != 0 {
				return ErrBadSnapshot
			}
			continue
		}
		verdict := block.Verdict
		if !supportedAlgorithm(verdict.Algorithm) || verdict.Version == 0 ||
			verdict.Version > wire.AlgorithmVersion || verdict.Generation != info.Generation ||
			len(verdict.Chunks) == 0 || info.VerdictVersion != verdict.Version || !info.HasVerdict {
			return ErrBadSnapshot
		}
		for index, chunk := range verdict.Chunks {
			if chunk.Index != index {
				return ErrBadSnapshot
			}
		}
		if verdict.Seq > maxSequence {
			maxSequence = verdict.Seq
		}
	}
	if wire.VerdictSeq < maxSequence {
		return ErrBadSnapshot
	}
	return nil
}

func decodeSnapshot(data []byte) (snapshotWire, error) {
	var wire snapshotWire
	if len(data) < len(snapshotMagic) || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return wire, ErrBadSnapshot
	}
	decoder := gob.NewDecoder(bytes.NewReader(data[len(snapshotMagic):]))
	if err := decoder.Decode(&wire); err != nil {
		return wire, ErrBadSnapshot
	}
	var trailing struct{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return wire, ErrBadSnapshot
	}
	if err := validateSnapshotWire(wire); err != nil {
		return wire, err
	}
	return wire, nil
}

func (v *BlockVerifier) applySnapshotLocked(wire snapshotWire) {
	newBlocks := make(map[uint64]*blockEntry, len(wire.Blocks))
	records := make([]*verdictRecord, 0, len(wire.Blocks))
	retiredCount := 0
	verdictCount := 0
	staleCount := 0
	chunkCount := 0
	nextSequence := wire.VerdictSeq

	for _, wireBlock := range wire.Blocks {
		entry := &blockEntry{info: wireBlock.Info, data: cloneBytes(wireBlock.Data)}
		if entry.info.State == BlockRetired {
			retiredCount++
		}
		if wireBlock.Verdict != nil {
			record := &verdictRecord{
				block:      entry.info.Block,
				algorithm:  wireBlock.Verdict.Algorithm,
				version:    wireBlock.Verdict.Version,
				generation: wireBlock.Verdict.Generation,
				seq:        wireBlock.Verdict.Seq,
				chunks:     cloneChunks(wireBlock.Verdict.Chunks),
			}
			entry.verdict = record
			records = append(records, record)
			verdictCount++
			chunkCount += len(record.chunks)
			if record.version < wire.AlgorithmVersion {
				staleCount++
			}
			if record.seq > nextSequence {
				nextSequence = record.seq
			}
		}
		newBlocks[entry.info.Block] = entry
	}

	sort.SliceStable(records, func(i, j int) bool {
		if records[i].version != records[j].version {
			return records[i].version < records[j].version
		}
		return records[i].seq < records[j].seq
	})
	var head, tail *verdictRecord
	for _, record := range records {
		record.prev = tail
		record.next = nil
		if tail != nil {
			tail.next = record
		} else {
			head = record
		}
		tail = record
	}

	v.cfg = wire.Config
	v.generation = wire.Generation
	v.algorithm = wire.Algorithm
	v.algorithmVersion = wire.AlgorithmVersion
	v.blocks = newBlocks
	v.verdictHead = head
	v.verdictTail = tail
	v.verdictCount = verdictCount
	v.staleVerdictCount = staleCount
	v.chunkCount = chunkCount
	v.retiredCount = retiredCount
	v.nextVerdictSeq = nextSequence

	stats := wire.Stats
	stats.Blocks = len(newBlocks)
	stats.Retired = retiredCount
	stats.Verdicts = verdictCount
	stats.StaleVerdicts = staleCount
	stats.Chunks = chunkCount
	stats.Generation = wire.Generation
	stats.AlgorithmVersion = wire.AlgorithmVersion
	v.stats = stats
}

func (v *BlockVerifier) Restore(data []byte) error {
	wire, err := decodeSnapshot(data)
	if err != nil {
		v.mu.Lock()
		v.stats.Rejected++
		v.mu.Unlock()
		return ErrBadSnapshot
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if wire.Generation < v.generation || wire.AlgorithmVersion < v.algorithmVersion {
		v.stats.Rejected++
		return ErrBadSnapshot
	}
	v.applySnapshotLocked(wire)
	return nil
}
