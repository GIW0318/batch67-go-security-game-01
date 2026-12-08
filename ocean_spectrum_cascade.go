package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering cascades, stepping the sea state,
// advancing phases and exchanging snapshots.
var (
	ErrInvalidConfig   = errors.New("invalid ocean config")
	ErrInvalidCascade  = errors.New("invalid cascade spec")
	ErrCascadeBudget   = errors.New("cascade budget exceeded")
	ErrNoCascades      = errors.New("no cascades registered")
	ErrInvalidStep     = errors.New("invalid time step")
	ErrInvalidDistance = errors.New("invalid camera distance")
	ErrNoStep          = errors.New("time step not begun")
	ErrAlreadyAdvanced = errors.New("time step already advanced")
	ErrInvalidSample   = errors.New("invalid surface sample")
	ErrBadSnapshot     = errors.New("malformed ocean snapshot")
)

// OceanConfig carries the time step, the dispersion constants and the hard
// limits of the cascade set.
type OceanConfig struct {
	StepSeconds           float64
	Gravity               float64
	MaxCascades           int
	MaxWavesPerCascade    int
	MaxTransformsPerFrame int
	MaxDisplacement       float64
	Hysteresis            float64
}

// WaveSpec is one discretized spectral component.
type WaveSpec struct {
	KX          float64
	KZ          float64
	Amplitude   float64
	PhaseOffset float64
}

// CascadeSpec describes one scale band of the sea surface.
type CascadeSpec struct {
	Index       int
	PatchSize   float64
	MaxDistance float64
	Amplitude   float64
	Waves       []WaveSpec
}

// SurfaceSample is one composited sea surface sample.
type SurfaceSample struct {
	Height float64
	DispX  float64
	DispZ  float64
	Foam   float64
	Folded bool
	Weight float64
}

// OceanStats reports the counters of the cascade set.
type OceanStats struct {
	Step          int
	AdvanceCalls  int
	Transforms    int
	Skipped       int
	Samples       int
	FoldedSamples int
}

// OceanSpectrumCascade owns the cascade spectra, the phase accumulators, the
// band weights with hysteresis and the folding clamps.
type OceanSpectrumCascade struct {
	cfg OceanConfig
	mu  sync.Mutex
}

// NewOceanSpectrumCascade builds an empty sea state with the given step and
// limits.
func NewOceanSpectrumCascade(cfg OceanConfig) *OceanSpectrumCascade {
	return &OceanSpectrumCascade{cfg: cfg}
}

// Config returns the time step and limits the sea state was built with.
func (o *OceanSpectrumCascade) Config() OceanConfig {
	return o.cfg
}

// AddCascade validates and registers one scale band with its waves.
func (o *OceanSpectrumCascade) AddCascade(spec CascadeSpec) error {
	return errNotImplemented
}

// BeginStep opens one time step with the current camera distance, updates the
// band weights and resets the per step update flags.
func (o *OceanSpectrumCascade) BeginStep(step int, cameraDistance float64) error {
	return errNotImplemented
}

// Advance accumulates the phase of every cascade inside the transform budget
// and returns how many cascades were updated.
func (o *OceanSpectrumCascade) Advance() (int, error) {
	return 0, errNotImplemented
}

// Sample composites the active cascades at one surface position.
func (o *OceanSpectrumCascade) Sample(x, z float64) (SurfaceSample, error) {
	return SurfaceSample{}, errNotImplemented
}

// Folded reports whether the displacement field folds at one position.
func (o *OceanSpectrumCascade) Folded(x, z float64) (bool, bool) {
	return false, false
}

// Weight returns the band weight of one cascade for the current step.
func (o *OceanSpectrumCascade) Weight(index int) (float64, bool) {
	return 0, false
}

// Phase returns the wrapped phase of one wave of one cascade.
func (o *OceanSpectrumCascade) Phase(index, wave int) (float64, bool) {
	return 0, false
}

// Updated reports whether one cascade was transformed in the current step.
func (o *OceanSpectrumCascade) Updated(index int) (bool, bool) {
	return false, false
}

// Cascades returns how many scale bands are registered.
func (o *OceanSpectrumCascade) Cascades() int {
	return 0
}

// Step returns the last opened time step.
func (o *OceanSpectrumCascade) Step() int {
	return 0
}

// Stats reports the counters of the cascade set.
func (o *OceanSpectrumCascade) Stats() OceanStats {
	return OceanStats{}
}

// Snapshot exports the spectra, phase accumulators, band hysteresis states,
// step, camera distance and stats.
func (o *OceanSpectrumCascade) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole sea state from a snapshot.
func (o *OceanSpectrumCascade) Restore(data []byte) error {
	return errNotImplemented
}

// Reset drops the cascades, phases, weights, step and stats but keeps the
// configured step length and limits.
func (o *OceanSpectrumCascade) Reset() {}
