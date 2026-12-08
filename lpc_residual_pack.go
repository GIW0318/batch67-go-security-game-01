package task

import (
	"errors"
	"sync"
)

// Errors reported while encoding blocks, decoding them and committing the
// stream.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrBlockTooLong   = errors.New("block exceeds the length limit")
	ErrCommitOrder    = errors.New("block committed out of order")
	ErrTerminated     = errors.New("stream terminated")
	ErrChecksum       = errors.New("block checksum mismatch")
	ErrBadSnapshot    = errors.New("malformed pack snapshot")
)

// PackConfig carries the block geometry, predictor limits and segment budget.
type PackConfig struct {
	BlockSize   int
	MaxBlockLen int
	MaxOrder    int
	SegmentSize int
	MaxSegments int
}

// EncodedBlock is one self-contained block header plus its residual payload.
type EncodedBlock struct {
	Index     int
	Order     int
	Length    int
	Start     int32
	Raw       bool
	SegmentK  []int
	Residuals []int32
	Samples   []int32
	Coeffs    []int32
	Bytes     int
	Checksum  uint32

	// coeffShift is the power-of-two denominator for Coeffs. Zero means that
	// Coeffs are already integer predictor coefficients.
	coeffShift int
}

// BlockHeader is the committed summary of one block.
type BlockHeader struct {
	Index    int
	Order    int
	Length   int
	Raw      bool
	Bytes    int
	Checksum uint32
}

// PackStats reports encoding and stream accounting.
type PackStats struct {
	Encoded      int
	Committed    int
	RawBlocks    int
	PackedBlocks int
	Samples      int64
	Bytes        int64
	Rejected     int
}

// LpcResidualPack owns the encoder configuration, the block cursor and the
// committed stream.
type LpcResidualPack struct {
	cfg PackConfig
	mu  sync.Mutex

	nextIndex      int
	terminated     bool
	headers        []BlockHeader
	encodedCalls   int
	committedCount int
	rawBlocks      int
	packedBlocks   int
	sampleTotal    int64
	byteTotal      int64
	rejectedCount  int
}

// NewLpcResidualPack builds an empty packer with the given configuration.
func NewLpcResidualPack(cfg PackConfig) *LpcResidualPack {
	return &LpcResidualPack{cfg: cfg}
}

// Config returns the configuration the packer was built with.
func (p *LpcResidualPack) Config() PackConfig {
	return p.cfg
}
