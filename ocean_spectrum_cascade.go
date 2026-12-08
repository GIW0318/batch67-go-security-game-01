package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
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

const (
	oceanTwoPi              = 2 * math.Pi
	oceanSnapshotMagic      = "GSB-OCEAN-SPECTRUM-CASCADE"
	oceanSnapshotVersion    = 1
	oceanMaximumFrameBudget = 4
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

type oceanWaveRuntime struct {
	spec       WaveSpec
	k          float64
	directionX float64
	directionZ float64
	phaseStep  float64
}

type oceanCascade struct {
	spec             CascadeSpec
	waves            []oceanWaveRuntime
	phases           []float64
	weight           float64
	farLatched       bool
	terminalFallback bool
	lastUpdateStep   int
	updated          bool
}

type oceanCascadeSnapshot struct {
	Spec           CascadeSpec `json:"spec"`
	Phases         []float64   `json:"phases"`
	Weight         float64     `json:"weight"`
	FarLatched     bool        `json:"far_latched"`
	Terminal       bool        `json:"terminal_fallback"`
	LastUpdateStep int         `json:"last_update_step"`
	Updated        bool        `json:"updated"`
}

type oceanSnapshot struct {
	Magic          string                 `json:"magic"`
	Version        int                    `json:"version"`
	Config         OceanConfig            `json:"config"`
	Step           int                    `json:"step"`
	PhaseStep      int                    `json:"phase_step"`
	CameraDistance float64                `json:"camera_distance"`
	Cursor         int                    `json:"schedule_cursor"`
	Advanced       bool                   `json:"advanced"`
	Stats          OceanStats             `json:"stats"`
	Cascades       []oceanCascadeSnapshot `json:"cascades"`
}

// OceanSpectrumCascade owns the cascade spectra, the phase accumulators, the
// band weights with hysteresis and the folding clamps.
type OceanSpectrumCascade struct {
	cfg      OceanConfig
	mu       sync.Mutex
	cascades []*oceanCascade
	byIndex  map[int]*oceanCascade

	step           int
	phaseStep      int
	cameraDistance float64
	cursor         int
	beginActive    bool
	advanced       bool
	stats          OceanStats
}

// NewOceanSpectrumCascade builds an empty sea state with the given step and
// limits.
func NewOceanSpectrumCascade(cfg OceanConfig) *OceanSpectrumCascade {
	return &OceanSpectrumCascade{
		cfg:     cfg,
		byIndex: make(map[int]*oceanCascade),
	}
}

// Config returns the time step and limits the sea state was built with.
func (o *OceanSpectrumCascade) Config() OceanConfig {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.cfg
}

// AddCascade validates and registers one scale band with its waves.
func (o *OceanSpectrumCascade) AddCascade(spec CascadeSpec) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := validateOceanConfig(o.cfg); err != nil {
		return err
	}
	if err := validateCascadeSpec(spec, o.cfg); err != nil {
		return err
	}
	if o.byIndex == nil {
		o.byIndex = make(map[int]*oceanCascade)
	}
	if _, exists := o.byIndex[spec.Index]; exists {
		return ErrInvalidCascade
	}
	if o.cfg.MaxCascades > 0 && len(o.cascades) >= o.cfg.MaxCascades {
		return ErrCascadeBudget
	}

	cascade := newOceanCascade(spec, o.cfg)
	o.cascades = append(o.cascades, cascade)
	o.byIndex[spec.Index] = cascade
	o.refreshTerminalLocked()
	o.refreshWeightsLocked(o.cameraDistance)
	return nil
}

// BeginStep opens one time step with the current camera distance, updates the
// band weights and resets the per step update flags.
func (o *OceanSpectrumCascade) BeginStep(step int, cameraDistance float64) error {
	if !oceanFinite(cameraDistance) || cameraDistance < 0 {
		return ErrInvalidDistance
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if err := validateOceanConfig(o.cfg); err != nil {
		return err
	}
	if len(o.cascades) == 0 {
		return ErrNoCascades
	}
	if step <= o.step {
		return ErrInvalidStep
	}

	o.step = step
	o.cameraDistance = cameraDistance
	o.beginActive = true
	o.advanced = false
	o.stats.Step = step
	for _, cascade := range o.cascades {
		cascade.updated = false
	}
	o.refreshWeightsLocked(cameraDistance)
	return nil
}

// Advance accumulates the phase of every cascade inside the transform budget
// and returns how many cascades were updated.
func (o *OceanSpectrumCascade) Advance() (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if !o.beginActive || o.step == 0 {
		return 0, ErrNoStep
	}
	if o.advanced {
		return 0, ErrAlreadyAdvanced
	}
	if err := validateOceanConfig(o.cfg); err != nil {
		return 0, err
	}
	if len(o.cascades) == 0 {
		return 0, ErrNoCascades
	}

	budget := o.cfg.MaxTransformsPerFrame
	if budget > oceanMaximumFrameBudget {
		budget = oceanMaximumFrameBudget
	}
	if budget <= 0 {
		return 0, ErrInvalidConfig
	}
	if budget > len(o.cascades) {
		budget = len(o.cascades)
	}

	updated := 0
	for offset := 0; offset < budget; offset++ {
		index := (o.cursor + offset) % len(o.cascades)
		cascade := o.cascades[index]
		cascade.updated = true
		o.advanceCascadeLocked(cascade, o.step)
		updated++
	}

	o.cursor = (o.cursor + budget) % len(o.cascades)
	o.advanced = true
	o.phaseStep = o.step
	o.stats.AdvanceCalls++
	o.stats.Transforms += updated
	o.stats.Skipped += len(o.cascades) - updated
	return updated, nil
}

// Sample composites the active cascades at one surface position.
func (o *OceanSpectrumCascade) Sample(x, z float64) (SurfaceSample, error) {
	if !oceanFinite(x) || !oceanFinite(z) {
		return SurfaceSample{}, ErrInvalidSample
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.cascades) == 0 {
		return SurfaceSample{}, ErrNoCascades
	}

	sample, err := o.sampleLocked(x, z)
	if err != nil {
		return SurfaceSample{}, err
	}
	o.stats.Samples++
	if sample.Folded {
		o.stats.FoldedSamples++
	}
	return sample, nil
}

// Folded reports whether the displacement field folds at one position.
func (o *OceanSpectrumCascade) Folded(x, z float64) (bool, bool) {
	if !oceanFinite(x) || !oceanFinite(z) {
		return false, false
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.cascades) == 0 {
		return false, false
	}
	sample, err := o.sampleLocked(x, z)
	if err != nil {
		return false, false
	}
	return sample.Folded, true
}

// Weight returns the band weight of one cascade for the current step.
func (o *OceanSpectrumCascade) Weight(index int) (float64, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	cascade, ok := o.byIndex[index]
	if !ok {
		return 0, false
	}
	return cascade.weight, true
}

// Phase returns the wrapped phase of one wave of one cascade.
func (o *OceanSpectrumCascade) Phase(index, wave int) (float64, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	cascade, ok := o.byIndex[index]
	if !ok || wave < 0 || wave >= len(cascade.phases) {
		return 0, false
	}
	return cascade.phases[wave], true
}

// Updated reports whether one cascade was transformed in the current step.
func (o *OceanSpectrumCascade) Updated(index int) (bool, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	cascade, ok := o.byIndex[index]
	if !ok {
		return false, false
	}
	return cascade.updated, true
}

// Cascades returns how many scale bands are registered.
func (o *OceanSpectrumCascade) Cascades() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.cascades)
}

// Step returns the last opened time step.
func (o *OceanSpectrumCascade) Step() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.step
}

// Stats reports the counters of the cascade set.
func (o *OceanSpectrumCascade) Stats() OceanStats {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.stats
}

// Snapshot exports the spectra, phase accumulators, band hysteresis states,
// step, camera distance and stats.
func (o *OceanSpectrumCascade) Snapshot() ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return json.Marshal(o.snapshotLocked())
}

// Restore replaces the whole sea state from a snapshot.
func (o *OceanSpectrumCascade) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot oceanSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateOceanSnapshot(&snapshot); err != nil {
		return err
	}

	cascades := make([]*oceanCascade, 0, len(snapshot.Cascades))
	byIndex := make(map[int]*oceanCascade, len(snapshot.Cascades))
	for _, item := range snapshot.Cascades {
		cascade := newOceanCascade(item.Spec, snapshot.Config)
		copy(cascade.phases, item.Phases)
		cascade.weight = item.Weight
		cascade.farLatched = item.FarLatched
		cascade.terminalFallback = item.Terminal
		cascade.lastUpdateStep = item.LastUpdateStep
		cascade.updated = item.Updated
		cascades = append(cascades, cascade)
		byIndex[item.Spec.Index] = cascade
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	o.cfg = snapshot.Config
	o.cascades = cascades
	o.byIndex = byIndex
	o.step = snapshot.Step
	o.phaseStep = snapshot.PhaseStep
	o.cameraDistance = snapshot.CameraDistance
	o.cursor = snapshot.Cursor
	o.beginActive = snapshot.Step > 0
	o.advanced = snapshot.Advanced
	o.stats = snapshot.Stats
	return nil
}

// Reset drops the cascades, phases, weights, step and stats but keeps the
// configured step length and limits.
func (o *OceanSpectrumCascade) Reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cascades = nil
	o.byIndex = make(map[int]*oceanCascade)
	o.step = 0
	o.phaseStep = 0
	o.cameraDistance = 0
	o.cursor = 0
	o.beginActive = false
	o.advanced = false
	o.stats = OceanStats{}
}

func newOceanCascade(spec CascadeSpec, cfg OceanConfig) *oceanCascade {
	cascade := &oceanCascade{
		spec:   spec,
		waves:  make([]oceanWaveRuntime, len(spec.Waves)),
		phases: make([]float64, len(spec.Waves)),
		weight: 1,
	}
	for i, wave := range spec.Waves {
		cascade.phases[i] = wrapOceanAngle(wave.PhaseOffset)
		k := math.Hypot(wave.KX, wave.KZ)
		runtimeWave := oceanWaveRuntime{
			spec:      wave,
			k:         k,
			phaseStep: math.Sqrt(cfg.Gravity*k) * cfg.StepSeconds,
		}
		if k > 0 {
			runtimeWave.directionX = wave.KX / k
			runtimeWave.directionZ = wave.KZ / k
		}
		cascade.waves[i] = runtimeWave
	}
	return cascade
}

func (o *OceanSpectrumCascade) refreshTerminalLocked() {
	terminal := -1
	for i, cascade := range o.cascades {
		if terminal == -1 || cascade.spec.MaxDistance >= o.cascades[terminal].spec.MaxDistance {
			terminal = i
		}
	}
	for i, cascade := range o.cascades {
		cascade.terminalFallback = i == terminal
	}
}

func (o *OceanSpectrumCascade) refreshWeightsLocked(distance float64) {
	for _, cascade := range o.cascades {
		if cascade.terminalFallback {
			cascade.weight = 1
			cascade.farLatched = false
			continue
		}
		cascade.weight = oceanBandWeight(cascade.spec.MaxDistance, distance, o.cfg.Hysteresis, &cascade.farLatched)
	}
}

func (o *OceanSpectrumCascade) advanceCascadeLocked(cascade *oceanCascade, step int) {
	for i, wave := range cascade.waves {
		cascade.phases[i] = wrapOceanAngle(wave.spec.PhaseOffset + wave.phaseStep*float64(step))
	}
	cascade.lastUpdateStep = step
}

func (o *OceanSpectrumCascade) sampleLocked(x, z float64) (SurfaceSample, error) {
	var height, displacementX, displacementZ, weightSum float64
	var jacobianXX, jacobianXZ, jacobianZZ float64
	phaseTarget := o.phaseStep

	for _, cascade := range o.cascades {
		weight := cascade.weight
		weightSum += weight
		if weight == 0 {
			continue
		}

		projectionSteps := phaseTarget - cascade.lastUpdateStep
		if projectionSteps < 0 {
			projectionSteps = 0
		}

		for waveIndex, wave := range cascade.waves {
			if wave.spec.Amplitude == 0 {
				continue
			}
			amplitude := cascade.spec.Amplitude * wave.spec.Amplitude * weight
			if amplitude == 0 || !oceanFinite(amplitude) {
				continue
			}

			phase := cascade.phases[waveIndex]
			if projectionSteps > 0 {
				phase += wave.phaseStep * float64(projectionSteps)
			}
			theta := wave.spec.KX*x + wave.spec.KZ*z + phase
			if !oceanFinite(theta) {
				return SurfaceSample{}, ErrInvalidSample
			}

			sinPhase, cosPhase := math.Sincos(theta)
			height += amplitude * cosPhase
			displacementX -= amplitude * wave.directionX * sinPhase
			displacementZ -= amplitude * wave.directionZ * sinPhase

			convergence := amplitude * wave.k * cosPhase
			jacobianXX += convergence * wave.directionX * wave.directionX
			jacobianXZ += convergence * wave.directionX * wave.directionZ
			jacobianZZ += convergence * wave.directionZ * wave.directionZ
		}
	}

	determinant := (1-jacobianXX)*(1-jacobianZZ) - jacobianXZ*jacobianXZ
	folded := determinant <= 0
	foam := 0.0
	if folded {
		severity := 0.0
		if determinant < 0 {
			depth := -determinant
			severity = depth / (1 + depth)
		}
		foam = 0.25 + 0.75*severity
		if foam > 1 {
			foam = 1
		}
		if foam < 1e-6 {
			foam = 1e-6
		}
	}

	maxDisplacement := o.cfg.MaxDisplacement
	magnitude := math.Hypot(displacementX, displacementZ)
	if oceanFinite(maxDisplacement) && maxDisplacement > 0 && magnitude > maxDisplacement && magnitude > 0 {
		scale := maxDisplacement / magnitude
		displacementX *= scale
		displacementZ *= scale
	}

	if !oceanFinite(height) || !oceanFinite(displacementX) || !oceanFinite(displacementZ) || !oceanFinite(foam) {
		return SurfaceSample{}, ErrInvalidSample
	}

	return SurfaceSample{
		Height: height,
		DispX:  displacementX,
		DispZ:  displacementZ,
		Foam:   foam,
		Folded: folded,
		Weight: weightSum,
	}, nil
}

func (o *OceanSpectrumCascade) snapshotLocked() oceanSnapshot {
	snapshot := oceanSnapshot{
		Magic:          oceanSnapshotMagic,
		Version:        oceanSnapshotVersion,
		Config:         o.cfg,
		Step:           o.step,
		PhaseStep:      o.phaseStep,
		CameraDistance: o.cameraDistance,
		Cursor:         o.cursor,
		Advanced:       o.advanced,
		Stats:          o.stats,
		Cascades:       make([]oceanCascadeSnapshot, 0, len(o.cascades)),
	}
	for _, cascade := range o.cascades {
		snapshot.Cascades = append(snapshot.Cascades, oceanCascadeSnapshot{
			Spec:           cascade.spec,
			Phases:         append([]float64(nil), cascade.phases...),
			Weight:         cascade.weight,
			FarLatched:     cascade.farLatched,
			Terminal:       cascade.terminalFallback,
			LastUpdateStep: cascade.lastUpdateStep,
			Updated:        cascade.updated,
		})
	}
	return snapshot
}

func validateOceanConfig(config OceanConfig) error {
	if !oceanFinite(config.StepSeconds) || config.StepSeconds <= 0 {
		return ErrInvalidConfig
	}
	if !oceanFinite(config.Gravity) || config.Gravity <= 0 {
		return ErrInvalidConfig
	}
	if config.MaxCascades <= 0 || config.MaxWavesPerCascade <= 0 || config.MaxTransformsPerFrame <= 0 {
		return ErrInvalidConfig
	}
	if !oceanFinite(config.MaxDisplacement) || config.MaxDisplacement <= 0 {
		return ErrInvalidConfig
	}
	if !oceanFinite(config.Hysteresis) || config.Hysteresis <= 0 || config.Hysteresis >= 1 {
		return ErrInvalidConfig
	}
	return nil
}

func validateCascadeSpec(spec CascadeSpec, config OceanConfig) error {
	if spec.Index < 0 {
		return ErrInvalidCascade
	}
	if !oceanFinite(spec.PatchSize) || spec.PatchSize <= 0 {
		return ErrInvalidCascade
	}
	if !oceanFinite(spec.MaxDistance) || spec.MaxDistance <= 0 {
		return ErrInvalidCascade
	}
	if !oceanFinite(spec.Amplitude) || spec.Amplitude <= 0 {
		return ErrInvalidCascade
	}
	if len(spec.Waves) == 0 || len(spec.Waves) > config.MaxWavesPerCascade {
		return ErrInvalidCascade
	}
	for _, wave := range spec.Waves {
		if !oceanFinite(wave.KX) || !oceanFinite(wave.KZ) ||
			!oceanFinite(wave.Amplitude) || wave.Amplitude < 0 ||
			!oceanFinite(wave.PhaseOffset) {
			return ErrInvalidCascade
		}
	}
	return nil
}

func validateOceanSnapshot(snapshot *oceanSnapshot) error {
	if snapshot.Magic != oceanSnapshotMagic || snapshot.Version != oceanSnapshotVersion {
		return ErrBadSnapshot
	}
	if err := validateOceanConfig(snapshot.Config); err != nil {
		return ErrBadSnapshot
	}
	if !oceanFinite(snapshot.CameraDistance) || snapshot.CameraDistance < 0 {
		return ErrBadSnapshot
	}
	if snapshot.Step < 0 || snapshot.PhaseStep < 0 || snapshot.PhaseStep > snapshot.Step {
		return ErrBadSnapshot
	}
	if snapshot.Cursor < 0 || snapshot.Cursor > len(snapshot.Cascades) {
		return ErrBadSnapshot
	}
	if snapshot.Stats.Step != snapshot.Step {
		return ErrBadSnapshot
	}
	if snapshot.Stats.AdvanceCalls < 0 || snapshot.Stats.Transforms < 0 ||
		snapshot.Stats.Skipped < 0 || snapshot.Stats.Samples < 0 ||
		snapshot.Stats.FoldedSamples < 0 {
		return ErrBadSnapshot
	}

	seenIndexes := make(map[int]struct{}, len(snapshot.Cascades))
	for i := range snapshot.Cascades {
		cascade := &snapshot.Cascades[i]
		if err := validateCascadeSpec(cascade.Spec, snapshot.Config); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := seenIndexes[cascade.Spec.Index]; exists {
			return ErrBadSnapshot
		}
		seenIndexes[cascade.Spec.Index] = struct{}{}
		if len(cascade.Phases) != len(cascade.Spec.Waves) {
			return ErrBadSnapshot
		}
		for _, phase := range cascade.Phases {
			if !oceanFinite(phase) || phase < 0 || phase >= oceanTwoPi {
				return ErrBadSnapshot
			}
		}
		if !oceanFinite(cascade.Weight) || cascade.Weight < 0 || cascade.Weight > 1.000000001 {
			return ErrBadSnapshot
		}
		if cascade.LastUpdateStep < 0 || cascade.LastUpdateStep > snapshot.Step {
			return ErrBadSnapshot
		}
	}
	if snapshot.Advanced && snapshot.Step == 0 {
		return ErrBadSnapshot
	}
	return nil
}

func oceanBandWeight(maxDistance, distance, hysteresis float64, farLatched *bool) float64 {
	lower := maxDistance * (1 - hysteresis)
	upper := maxDistance * (1 + hysteresis)

	if distance <= lower {
		*farLatched = false
		return 1
	}
	if distance >= upper {
		*farLatched = true
		return 0
	}

	if *farLatched {
		if distance <= maxDistance {
			return clampOcean01((1 - distance/maxDistance) / hysteresis)
		}
		return 0
	}

	if distance <= maxDistance {
		return 1
	}
	return clampOcean01(((1 + hysteresis) - distance/maxDistance) / hysteresis)
}

func clampOcean01(value float64) float64 {
	if math.IsNaN(value) {
		return 0
	}
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func wrapOceanAngle(value float64) float64 {
	if !oceanFinite(value) {
		return 0
	}
	wrapped := math.Mod(value, oceanTwoPi)
	if wrapped < 0 {
		wrapped += oceanTwoPi
	}
	if wrapped >= oceanTwoPi {
		wrapped = 0
	}
	return wrapped
}

func oceanFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
