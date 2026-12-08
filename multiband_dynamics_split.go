package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while planning bands, processing blocks and moving the
// split dynamics state through snapshots.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrBadPlan        = errors.New("invalid band plan")
	ErrTapBudget      = errors.New("per-band tap budget exceeded")
	ErrBadSnapshot    = errors.New("malformed dynamics snapshot")
)

// DynamicsConfig carries the crossover edges, the static curve and the hard
// limits of the multiband splitter.
type DynamicsConfig struct {
	SampleRate  float64
	Edges       []float64
	ThresholdDB float64
	Ratio       float64
	KneeDB      float64
	MaxGainDB   float64
	BlockSize   int
	MaxBands    int
	MaxTaps     int
}

// BandPlan describes one planned frequency band.
type BandPlan struct {
	Index   int
	LowerHz float64
	UpperHz float64
	Taps    int
}

// BlockReport summarises one ProcessBlock call.
type BlockReport struct {
	Block    uint64
	GainsDB  []float64
	Bypassed []bool
	Limited  bool
}

// DynamicsStats reports the work done so far.
type DynamicsStats struct {
	Blocks      uint64
	Samples     uint64
	BypassCount int
	LimitHits   int
	PlanVersion int
}

// MultibandDynamicsSplit owns the crossover plan, the per-band filter states,
// the linked detectors and the current band gains.
type MultibandDynamicsSplit struct {
	cfg DynamicsConfig
	mu  sync.Mutex
}

// NewMultibandDynamicsSplit builds a splitter with the given configuration and
// plans the bands from the configured edges.
func NewMultibandDynamicsSplit(cfg DynamicsConfig) *MultibandDynamicsSplit {
	return &MultibandDynamicsSplit{cfg: cfg}
}

// Config returns the configuration the splitter was built with.
func (m *MultibandDynamicsSplit) Config() DynamicsConfig {
	return m.cfg
}

// PlanBands validates and installs a new crossover plan, resetting the filter
// states and the current gains.
func (m *MultibandDynamicsSplit) PlanBands(edges []float64) error {
	return errNotImplemented
}

// Bands returns the installed band plan in ascending frequency order.
func (m *MultibandDynamicsSplit) Bands() []BandPlan {
	return nil
}

// ProcessBlock splits one stereo block, updates the band gains at the block
// boundary and returns the recombined stereo block.
func (m *MultibandDynamicsSplit) ProcessBlock(left, right []float64) ([]float64, []float64, BlockReport, error) {
	return nil, nil, BlockReport{}, errNotImplemented
}

// BandGainsDB returns the gain currently applied to each band.
func (m *MultibandDynamicsSplit) BandGainsDB() []float64 {
	return nil
}

// Bypassed reports which bands were bypassed in the last block.
func (m *MultibandDynamicsSplit) Bypassed() []bool {
	return nil
}

// SetCurve updates the static curve without touching the filter states.
func (m *MultibandDynamicsSplit) SetCurve(thresholdDB, ratio, kneeDB float64) error {
	return errNotImplemented
}

// Block returns the number of blocks processed so far.
func (m *MultibandDynamicsSplit) Block() uint64 {
	return 0
}

// Stats reports blocks, samples, bypasses, attenuation holds and the plan
// version.
func (m *MultibandDynamicsSplit) Stats() DynamicsStats {
	return DynamicsStats{}
}

// Reset clears the filter states, gains, counters and the last block report.
func (m *MultibandDynamicsSplit) Reset() error {
	return errNotImplemented
}

// Snapshot exports filter states, detectors, gains and the plan version.
func (m *MultibandDynamicsSplit) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole splitter state from a snapshot.
func (m *MultibandDynamicsSplit) Restore(data []byte) error {
	return errNotImplemented
}
