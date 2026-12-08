package task

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

const (
	snapshotMagic             = "LPCP"
	snapshotVersion    uint16 = 1
	snapshotRecordSize        = 40
)

// EncodeBlock selects a predictor, packs the residuals into segments and falls
// back to raw storage when packing would not shorten the block.
func (p *LpcResidualPack) EncodeBlock(index int, samples []int32) (EncodedBlock, error) {
	if index < 0 {
		return EncodedBlock{}, ErrInvalidRequest
	}
	if len(samples) == 0 {
		return EncodedBlock{}, ErrInvalidRequest
	}

	limits := normalizeLimits(p.cfg)
	if len(samples) > limits.MaxBlockLen {
		return EncodedBlock{}, ErrBlockTooLong
	}
	segmentCount := (len(samples) + limits.SegmentSize - 1) / limits.SegmentSize
	if limits.MaxSegments > 0 && segmentCount > limits.MaxSegments {
		return EncodedBlock{}, fmt.Errorf("%w: segment budget exceeded", ErrBlockTooLong)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	block := encodeSamples(index, samples, limits)
	p.encodedCalls++
	return block, nil
}

// DecodeBlock reconstructs the original samples of one block and verifies its
// checksum.
func (p *LpcResidualPack) DecodeBlock(block EncodedBlock) ([]int32, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.terminated {
		return nil, ErrTerminated
	}

	limits := normalizeLimits(p.cfg)
	if err := validateEncodedHeader(block, limits); err != nil {
		return nil, err
	}

	var decoded []int32
	if block.Raw {
		decoded = cloneInt32s(block.Samples)
	} else {
		reconstructed, err := reconstructPacked(block)
		if err != nil {
			return nil, err
		}
		decoded = reconstructed
	}

	if checksumSamples(decoded) != block.Checksum {
		p.terminated = true
		p.rejectedCount++
		return nil, fmt.Errorf("%w: block %d", ErrChecksum, block.Index)
	}
	return decoded, nil
}

func validateEncodedHeader(block EncodedBlock, limits packLimits) error {
	if block.Length <= 0 || block.Length > limits.MaxBlockLen {
		return ErrInvalidRequest
	}
	if block.Raw {
		if len(block.Samples) != block.Length {
			return ErrInvalidRequest
		}
		if block.Order < 0 || block.Order > limits.MaxOrder {
			return ErrInvalidRequest
		}
		return nil
	}
	if block.Order < 1 || block.Order > limits.MaxOrder || block.Order > block.Length {
		return ErrInvalidRequest
	}
	if len(block.Coeffs) != block.Order || len(block.Residuals) != block.Length {
		return ErrInvalidRequest
	}
	if block.coeffShift < 0 || block.coeffShift > 24 {
		return ErrInvalidRequest
	}
	return nil
}

// Commit appends one encoded block to the stream in block order.
func (p *LpcResidualPack) Commit(block EncodedBlock) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.terminated {
		p.rejectedCount++
		return ErrTerminated
	}
	if block.Index != p.nextIndex {
		p.rejectedCount++
		return fmt.Errorf("%w: expected index %d, got %d", ErrCommitOrder, p.nextIndex, block.Index)
	}

	limits := normalizeLimits(p.cfg)
	if err := validateEncodedHeader(block, limits); err != nil {
		p.rejectedCount++
		return err
	}

	p.headers = append(p.headers, BlockHeader{
		Index:    block.Index,
		Order:    block.Order,
		Length:   block.Length,
		Raw:      block.Raw,
		Bytes:    block.Bytes,
		Checksum: block.Checksum,
	})
	p.nextIndex = block.Index + 1
	p.committedCount++
	if block.Raw {
		p.rawBlocks++
	} else {
		p.packedBlocks++
	}
	p.sampleTotal += int64(block.Length)
	p.byteTotal += int64(block.Bytes)
	return nil
}

// Blocks returns the committed block headers in stream order.
func (p *LpcResidualPack) Blocks() []BlockHeader {
	p.mu.Lock()
	defer p.mu.Unlock()
	headers := make([]BlockHeader, len(p.headers))
	copy(headers, p.headers)
	return headers
}

// NextIndex returns the index expected by the next Commit call.
func (p *LpcResidualPack) NextIndex() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nextIndex
}

// Terminated reports whether a checksum failure stopped the stream.
func (p *LpcResidualPack) Terminated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.terminated
}

// Checksum returns the block checksum of the given samples.
func (p *LpcResidualPack) Checksum(samples []int32) uint32 {
	return checksumSamples(samples)
}

// Stats reports encoded, committed, raw, packed, sample and byte totals.
func (p *LpcResidualPack) Stats() PackStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return PackStats{
		Encoded:      p.encodedCalls,
		Committed:    p.committedCount,
		RawBlocks:    p.rawBlocks,
		PackedBlocks: p.packedBlocks,
		Samples:      p.sampleTotal,
		Bytes:        p.byteTotal,
		Rejected:     p.rejectedCount,
	}
}

// ResetStream clears the committed blocks, the cursor and the counters.
func (p *LpcResidualPack) ResetStream() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextIndex = 0
	p.terminated = false
	p.headers = nil
	p.encodedCalls = 0
	p.committedCount = 0
	p.rawBlocks = 0
	p.packedBlocks = 0
	p.sampleTotal = 0
	p.byteTotal = 0
	p.rejectedCount = 0
	return nil
}

// Snapshot exports the cursor, the terminated flag and the committed headers.
func (p *LpcResidualPack) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	var buffer bytes.Buffer
	buffer.WriteString(snapshotMagic)
	_ = binary.Write(&buffer, binary.BigEndian, snapshotVersion)

	var flags uint16
	if p.terminated {
		flags |= 1
	}
	_ = binary.Write(&buffer, binary.BigEndian, flags)

	counters := []int64{
		int64(p.nextIndex),
		int64(p.committedCount),
		int64(p.rawBlocks),
		int64(p.packedBlocks),
		p.sampleTotal,
		p.byteTotal,
		int64(p.rejectedCount),
	}
	for _, counter := range counters {
		_ = binary.Write(&buffer, binary.BigEndian, counter)
	}
	_ = binary.Write(&buffer, binary.BigEndian, uint32(len(p.headers)))

	for _, header := range p.headers {
		_ = binary.Write(&buffer, binary.BigEndian, int64(header.Index))
		_ = binary.Write(&buffer, binary.BigEndian, int64(header.Order))
		_ = binary.Write(&buffer, binary.BigEndian, int64(header.Length))
		_ = binary.Write(&buffer, binary.BigEndian, int64(header.Bytes))
		_ = binary.Write(&buffer, binary.BigEndian, header.Checksum)
		if header.Raw {
			buffer.WriteByte(1)
		} else {
			buffer.WriteByte(0)
		}
		buffer.Write(make([]byte, 3))
	}

	_ = binary.Write(&buffer, binary.BigEndian, crc32.ChecksumIEEE(buffer.Bytes()))
	return buffer.Bytes(), nil
}

type snapshotState struct {
	nextIndex      int
	terminated     bool
	headers        []BlockHeader
	committedCount int
	rawBlocks      int
	packedBlocks   int
	sampleTotal    int64
	byteTotal      int64
	rejectedCount  int
}

// Restore replaces the whole packer stream state from a snapshot.
func (p *LpcResidualPack) Restore(data []byte) error {
	state, err := parseSnapshot(data)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextIndex = state.nextIndex
	p.terminated = state.terminated
	p.headers = state.headers
	p.committedCount = state.committedCount
	p.rawBlocks = state.rawBlocks
	p.packedBlocks = state.packedBlocks
	p.sampleTotal = state.sampleTotal
	p.byteTotal = state.byteTotal
	p.rejectedCount = state.rejectedCount
	return nil
}

func parseSnapshot(data []byte) (snapshotState, error) {
	var state snapshotState
	const prefixSize = 4 + 2 + 2 + 7*8 + 4
	const minimumSize = prefixSize + 4
	if len(data) < minimumSize || string(data[:4]) != snapshotMagic {
		return state, ErrBadSnapshot
	}

	checksumOffset := len(data) - 4
	if crc32.ChecksumIEEE(data[:checksumOffset]) != binary.BigEndian.Uint32(data[checksumOffset:]) {
		return state, ErrBadSnapshot
	}

	reader := bytes.NewReader(data[len(snapshotMagic):])
	var version uint16
	if err := binary.Read(reader, binary.BigEndian, &version); err != nil || version != snapshotVersion {
		return state, ErrBadSnapshot
	}
	var flags uint16
	if err := binary.Read(reader, binary.BigEndian, &flags); err != nil || flags&^uint16(1) != 0 {
		return state, ErrBadSnapshot
	}
	state.terminated = flags&1 != 0

	var counters [7]int64
	for i := range counters {
		if err := binary.Read(reader, binary.BigEndian, &counters[i]); err != nil {
			return state, ErrBadSnapshot
		}
	}
	state.nextIndex = int(counters[0])
	state.committedCount = int(counters[1])
	state.rawBlocks = int(counters[2])
	state.packedBlocks = int(counters[3])
	state.sampleTotal = counters[4]
	state.byteTotal = counters[5]
	state.rejectedCount = int(counters[6])
	if state.nextIndex < 0 || state.committedCount < 0 || state.rawBlocks < 0 ||
		state.packedBlocks < 0 || state.sampleTotal < 0 || state.byteTotal < 0 || state.rejectedCount < 0 {
		return state, ErrBadSnapshot
	}

	var headerCount uint32
	if err := binary.Read(reader, binary.BigEndian, &headerCount); err != nil {
		return state, ErrBadSnapshot
	}
	expectedSize := prefixSize + int(headerCount)*snapshotRecordSize + 4
	if uint64(expectedSize) != uint64(len(data)) {
		return state, ErrBadSnapshot
	}

	state.headers = make([]BlockHeader, 0, headerCount)
	var rawCount int
	for i := uint32(0); i < headerCount; i++ {
		var index, order, length, blockBytes int64
		var checksum uint32
		var rawFlag byte
		var reserved [3]byte
		if err := binary.Read(reader, binary.BigEndian, &index); err != nil {
			return state, ErrBadSnapshot
		}
		if err := binary.Read(reader, binary.BigEndian, &order); err != nil {
			return state, ErrBadSnapshot
		}
		if err := binary.Read(reader, binary.BigEndian, &length); err != nil {
			return state, ErrBadSnapshot
		}
		if err := binary.Read(reader, binary.BigEndian, &blockBytes); err != nil {
			return state, ErrBadSnapshot
		}
		if err := binary.Read(reader, binary.BigEndian, &checksum); err != nil {
			return state, ErrBadSnapshot
		}
		if err := binary.Read(reader, binary.BigEndian, &rawFlag); err != nil {
			return state, ErrBadSnapshot
		}
		if _, err := reader.Read(reserved[:]); err != nil {
			return state, ErrBadSnapshot
		}
		if index != int64(i) || length <= 0 || blockBytes <= 0 || rawFlag > 1 {
			return state, ErrBadSnapshot
		}
		raw := rawFlag == 1
		if raw {
			rawCount++
		}
		state.headers = append(state.headers, BlockHeader{
			Index:    int(index),
			Order:    int(order),
			Length:   int(length),
			Raw:      raw,
			Bytes:    int(blockBytes),
			Checksum: checksum,
		})
	}

	if state.nextIndex != len(state.headers) ||
		state.committedCount != len(state.headers) ||
		state.rawBlocks != rawCount ||
		state.rawBlocks+state.packedBlocks != state.committedCount {
		return state, ErrBadSnapshot
	}
	var sampleTotal int64
	var byteTotal int64
	for _, header := range state.headers {
		sampleTotal += int64(header.Length)
		byteTotal += int64(header.Bytes)
	}
	if sampleTotal != state.sampleTotal || byteTotal != state.byteTotal {
		return state, ErrBadSnapshot
	}
	return state, nil
}
