package task

import (
	"errors"
	"sync"
)

// errNotImplemented is reported by every entry point whose band analysis,
// masking, scalefactor selection or bit allocation is still missing.
var errNotImplemented = errors.New("not implemented")

// Errors reported while analysing one frame and allocating its bit budget.
var (
	ErrInvalidConfig   = errors.New("invalid allocator config")
	ErrInvalidFrame    = errors.New("invalid audio frame")
	ErrFrameOrder      = errors.New("frame id out of order")
	ErrBandRange       = errors.New("band index out of range")
	ErrBadModelVersion = errors.New("unsupported masking model version")
	ErrBadSnapshot     = errors.New("malformed allocator snapshot")
)

// Hard limits of the allocator.
const (
	MaxBands     = 8
	MaxFrameBits = 4096
	MaxScale     = 7
	LinesPerBand = 2
)

// AllocConfig bounds one allocator instance. BandCount is the number of
// critical bands, FrameBits the base per-frame budget, BorrowLimit the maximum
// bits a single frame may borrow from the reserve and ReserveCap the maximum
// size of that reserve.
type AllocConfig struct {
	BandCount   int
	FrameBits   int
	BorrowLimit int
	ReserveCap  int
}

// AudioFrame carries the spectral lines of one frame. Lines and Tonal have the
// same length, BandCount*LinesPerBand, and the two lines of a band are adjacent.
// A Tonal flag separates tonal line energy from noise line energy.
type AudioFrame struct {
	FrameID int
	Lines   []int64
	Tonal   []bool
}

// BandPlan is the per-band outcome: the merged energy, the allowed noise after
// masking and the absolute threshold, the chosen scalefactor and the bits spent.
type BandPlan struct {
	Band    int
	Energy  int64
	Allowed int64
	Scale   int
	Bits    int
	Zeroed  bool
}

// AllocResult reports the allocation of one frame together with the reserve and
// debt accounting that moves to the next frame.
type AllocResult struct {
	FrameID   int
	Bands     []BandPlan
	TotalBits int
	Budget    int
	Borrowed  int
	Debt      int
	Reserve   int
	Coarsened bool
}

// AllocStats reports how much work the allocator has done.
type AllocStats struct {
	Frames       int
	BandsZeroed  int
	TotalBits    int
	Coarsenings  int
	ModelVersion int
}

// PsychoacousticBitAlloc owns the reserve, the outstanding debt and the last
// per-band plan of the frame stream.
type PsychoacousticBitAlloc struct {
	cfg AllocConfig
	mu  sync.Mutex
}

// NewPsychoacousticBitAlloc builds an allocator for the given limits. The
// configuration is validated when the first frame is submitted.
func NewPsychoacousticBitAlloc(cfg AllocConfig) *PsychoacousticBitAlloc {
	return &PsychoacousticBitAlloc{cfg: cfg}
}

// Config returns the limits the allocator was built with.
func (a *PsychoacousticBitAlloc) Config() AllocConfig {
	return a.cfg
}

// SetModelVersion selects the masking model version, from 1 to 3. The version
// is stored in snapshots so a resumed stream keeps the same model.
func (a *PsychoacousticBitAlloc) SetModelVersion(version int) error {
	return errNotImplemented
}

// ModelVersion returns the masking model version currently in use.
func (a *PsychoacousticBitAlloc) ModelVersion() int {
	return 0
}

// SubmitFrame validates one frame, merges its lines into critical bands,
// spreads the masking thresholds, selects scalefactors and allocates the frame
// budget. It performs nothing yet.
func (a *PsychoacousticBitAlloc) SubmitFrame(frame AudioFrame) (AllocResult, error) {
	return AllocResult{}, errNotImplemented
}

// LastResult returns the allocation produced for the most recent accepted
// frame.
func (a *PsychoacousticBitAlloc) LastResult() AllocResult {
	return AllocResult{}
}

// BandAlloc returns the plan of a single band of the most recent frame.
func (a *PsychoacousticBitAlloc) BandAlloc(band int) (BandPlan, error) {
	return BandPlan{}, errNotImplemented
}

// Reserve returns the bits currently held in the reserve.
func (a *PsychoacousticBitAlloc) Reserve() int {
	return 0
}

// Debt returns the bits borrowed by the previous frame that are still owed.
func (a *PsychoacousticBitAlloc) Debt() int {
	return 0
}

// Stats returns frame, zeroed-band, bit and coarsening counters.
func (a *PsychoacousticBitAlloc) Stats() AllocStats {
	return AllocStats{}
}

// Snapshot exports the reserve, debt, last scalefactors, frame cursor, model
// version and counters.
func (a *PsychoacousticBitAlloc) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole allocator state from a snapshot.
func (a *PsychoacousticBitAlloc) Restore(data []byte) error {
	return errNotImplemented
}
