package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
)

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

const (
	snapshotMagic   = "gsb/batch67-go-game-av-02/multiband-dynamics-snapshot"
	snapshotVersion = 1
	minimumTaps     = 2
	zeroLevelDB     = -1000.0
)

type crossoverCoefficient struct {
	feedforward float64
	feedback    float64
}

type filterStageState struct {
	Y float64 `json:"y"`
	X float64 `json:"x"`
}

type snapshotData struct {
	Magic        string             `json:"magic"`
	Version      int                `json:"version"`
	SampleRate   float64            `json:"sample_rate"`
	BlockSize    int                `json:"block_size"`
	MaxBands     int                `json:"max_bands"`
	MaxTaps      int                `json:"max_taps"`
	ThresholdDB  float64            `json:"threshold_db"`
	Ratio        float64            `json:"ratio"`
	KneeDB       float64            `json:"knee_db"`
	MaxGainDB    float64            `json:"max_gain_db"`
	Edges        []float64          `json:"edges"`
	Plan         []BandPlan         `json:"plan"`
	FilterLeft   []filterStageState `json:"filter_left"`
	FilterRight  []filterStageState `json:"filter_right"`
	GainsDB      []float64          `json:"gains_db"`
	GainAmp      []float64          `json:"gain_amp"`
	DetectorPeak []float64          `json:"detector_peak"`
	DetectorDB   []float64          `json:"detector_db"`
	Bypassed     []bool             `json:"bypassed"`
	Limited      bool               `json:"limited"`
	Block        uint64             `json:"block"`
	Samples      uint64             `json:"samples"`
	BypassCount  int                `json:"bypass_count"`
	LimitHits    int                `json:"limit_hits"`
	PlanVersion  int                `json:"plan_version"`
}

// MultibandDynamicsSplit owns the crossover plan, the per-band filter states,
// the linked detectors and the current band gains.
type MultibandDynamicsSplit struct {
	cfg DynamicsConfig
	mu  sync.Mutex

	plan        []BandPlan
	edges       []float64
	stages      []crossoverCoefficient
	filterL     []filterStageState
	filterR     []filterStageState
	gainsDB     []float64
	gainAmp     []float64
	peakDB      []float64
	levelDB     []float64
	lastBypass  []bool
	lastLimited bool

	block       uint64
	samples     uint64
	bypassCount int
	limitHits   int
	planVersion int
}

func finiteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func cloneFloat64(values []float64) []float64 {
	if values == nil {
		return nil
	}
	return append(make([]float64, 0, len(values)), values...)
}

func cloneBool(values []bool) []bool {
	if values == nil {
		return nil
	}
	return append(make([]bool, 0, len(values)), values...)
}

func clonePlan(plan []BandPlan) []BandPlan {
	if plan == nil {
		return nil
	}
	return append(make([]BandPlan, 0, len(plan)), plan...)
}

func cloneStageStates(states []filterStageState) []filterStageState {
	if states == nil {
		return nil
	}
	return append(make([]filterStageState, 0, len(states)), states...)
}

func gainAmplitude(gainDB float64) float64 {
	if gainDB == 0 {
		return 1
	}
	return math.Pow(10, gainDB/20)
}

// buildBandPlan validates the edge order and tap budget and derives the
// complementary first-order crossover coefficients. Each split has two
// feed-forward taps; the complementary residual is used as the next band, so
// unity-gain recombination telescopes back to the input.
func buildBandPlan(sampleRate float64, edges []float64, maxBands, maxTaps int) ([]BandPlan, []float64, []crossoverCoefficient, error) {
	if !finiteFloat(sampleRate) || sampleRate <= 0 {
		return nil, nil, nil, ErrBadPlan
	}
	nyquist := sampleRate / 2
	edgeCopy := make([]float64, len(edges))
	previous := 0.0
	for index, edge := range edges {
		if !finiteFloat(edge) || edge <= 0 || edge >= nyquist || edge <= previous {
			return nil, nil, nil, ErrBadPlan
		}
		edgeCopy[index] = edge
		previous = edge
	}

	bandCount := len(edgeCopy) + 1
	if maxBands > 0 && bandCount > maxBands {
		return nil, nil, nil, ErrBadPlan
	}
	if maxTaps < minimumTaps {
		return nil, nil, nil, ErrTapBudget
	}

	plan := make([]BandPlan, bandCount)
	for index := range plan {
		lower := 0.0
		upper := nyquist
		if index > 0 {
			lower = edgeCopy[index-1]
		}
		if index < len(edgeCopy) {
			upper = edgeCopy[index]
		}
		plan[index] = BandPlan{
			Index:   index,
			LowerHz: lower,
			UpperHz: upper,
			Taps:    minimumTaps,
		}
	}

	stages := make([]crossoverCoefficient, len(edgeCopy))
	for index, edge := range edgeCopy {
		warped := math.Tan(math.Pi * edge / sampleRate)
		feedforward := warped / (1 + warped)
		feedback := (1 - warped) / (1 + warped)
		stages[index] = crossoverCoefficient{
			feedforward: feedforward,
			feedback:    feedback,
		}
	}
	return plan, edgeCopy, stages, nil
}

func (m *MultibandDynamicsSplit) installPlanLocked(plan []BandPlan, edges []float64, stages []crossoverCoefficient) {
	bandCount := len(plan)
	stageCount := len(edges)
	m.plan = clonePlan(plan)
	m.edges = cloneFloat64(edges)
	m.stages = append(make([]crossoverCoefficient, 0, len(stages)), stages...)
	m.filterL = make([]filterStageState, stageCount)
	m.filterR = make([]filterStageState, stageCount)
	m.gainsDB = make([]float64, bandCount)
	m.gainAmp = make([]float64, bandCount)
	m.peakDB = make([]float64, bandCount)
	m.levelDB = make([]float64, bandCount)
	m.lastBypass = make([]bool, bandCount)
	m.lastLimited = false
	for index := range m.gainAmp {
		m.gainAmp[index] = 1
	}
}

// NewMultibandDynamicsSplit builds a splitter with the given configuration and
// plans the bands from the configured edges.
func NewMultibandDynamicsSplit(cfg DynamicsConfig) *MultibandDynamicsSplit {
	cfg.Edges = cloneFloat64(cfg.Edges)
	m := &MultibandDynamicsSplit{cfg: cfg}
	if plan, edges, stages, err := buildBandPlan(cfg.SampleRate, cfg.Edges, cfg.MaxBands, cfg.MaxTaps); err == nil {
		m.installPlanLocked(plan, edges, stages)
		m.planVersion = 1
	}
	return m
}

// Config returns the configuration the splitter was built with.
func (m *MultibandDynamicsSplit) Config() DynamicsConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := m.cfg
	cfg.Edges = cloneFloat64(m.cfg.Edges)
	return cfg
}

// PlanBands validates and installs a new crossover plan, resetting the filter
// states and the current gains.
func (m *MultibandDynamicsSplit) PlanBands(edges []float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	plan, edgeCopy, stages, err := buildBandPlan(m.cfg.SampleRate, edges, m.cfg.MaxBands, m.cfg.MaxTaps)
	if err != nil {
		return err
	}

	m.cfg.Edges = cloneFloat64(edgeCopy)
	m.installPlanLocked(plan, edgeCopy, stages)
	m.planVersion++
	return nil
}

// Bands returns the installed band plan in ascending frequency order.
func (m *MultibandDynamicsSplit) Bands() []BandPlan {
	m.mu.Lock()
	defer m.mu.Unlock()
	return clonePlan(m.plan)
}

func containsNonFinite(samples []float64) bool {
	for _, sample := range samples {
		if !finiteFloat(sample) {
			return true
		}
	}
	return false
}

func finiteConstantBlock(samples []float64) (float64, bool) {
	if len(samples) == 0 {
		return 0, false
	}
	first := samples[0]
	if !finiteFloat(first) {
		return 0, false
	}
	for _, sample := range samples[1:] {
		if sample != first {
			return 0, false
		}
	}
	return first, true
}

func processChannelBlock(input, output []float64, states []filterStageState, stages []crossoverCoefficient, amplitudes, peaks []float64) {
	lastBand := len(stages)
	for sampleIndex, value := range input {
		if !finiteFloat(value) {
			value = 0
		}
		residual := value
		for stageIndex := range stages {
			coefficient := stages[stageIndex]
			state := &states[stageIndex]
			low := coefficient.feedforward*residual +
				coefficient.feedforward*state.X +
				coefficient.feedback*state.Y
			state.X = residual
			state.Y = low

			if peak := math.Abs(low); peak > peaks[stageIndex] {
				peaks[stageIndex] = peak
			}
			output[sampleIndex] += amplitudes[stageIndex] * low
			residual -= low
		}
		if peak := math.Abs(residual); peak > peaks[lastBand] {
			peaks[lastBand] = peak
		}
		output[sampleIndex] += amplitudes[lastBand] * residual
	}
}

func processConstantBlock(leftLevel, rightLevel float64, amplitudes []float64, outputL, outputR, peakL, peakR []float64, filterL, filterR []filterStageState) {
	unityBandAmplitude := amplitudes[0]
	for sampleIndex := range outputL {
		outputL[sampleIndex] = leftLevel * unityBandAmplitude
		outputR[sampleIndex] = rightLevel * unityBandAmplitude
	}
	peakL[0] = math.Abs(leftLevel)
	peakR[0] = math.Abs(rightLevel)

	if len(filterL) > 0 {
		filterL[0] = filterStageState{Y: leftLevel, X: leftLevel}
		filterR[0] = filterStageState{Y: rightLevel, X: rightLevel}
	}
	for stageIndex := 1; stageIndex < len(filterL); stageIndex++ {
		filterL[stageIndex] = filterStageState{}
		filterR[stageIndex] = filterStageState{}
	}
}

func detectorLevelDB(peak float64) float64 {
	if peak <= 0 || !finiteFloat(peak) {
		return zeroLevelDB
	}
	levelDB := 20 * math.Log10(peak)
	if !finiteFloat(levelDB) || levelDB < zeroLevelDB {
		return zeroLevelDB
	}
	return levelDB
}

// compressionGainDB implements the specified quadratic soft knee. The lower
// knee edge is threshold-knee/2 and the upper edge is threshold+knee/2.
func compressionGainDB(levelDB float64, cfg DynamicsConfig) float64 {
	if cfg.Ratio <= 1 {
		return 0
	}
	knee := math.Max(0, cfg.KneeDB)
	lowerEdge := cfg.ThresholdDB - knee/2
	upperEdge := cfg.ThresholdDB + knee/2
	if levelDB <= lowerEdge {
		return 0
	}

	compressionFactor := 1 - 1/cfg.Ratio
	var reductionDB float64
	if knee > 0 && levelDB < upperEdge {
		distance := levelDB - lowerEdge
		reductionDB = compressionFactor * distance * distance / (2 * knee)
	} else {
		reductionDB = compressionFactor * (levelDB - cfg.ThresholdDB)
	}
	if reductionDB <= 0 || !finiteFloat(reductionDB) {
		return 0
	}
	return -reductionDB
}

func validRuntimeConfig(cfg DynamicsConfig) bool {
	return finiteFloat(cfg.SampleRate) && cfg.SampleRate > 0 &&
		cfg.BlockSize > 0 &&
		finiteFloat(cfg.ThresholdDB) &&
		finiteFloat(cfg.Ratio) && cfg.Ratio >= 1 &&
		finiteFloat(cfg.KneeDB) && cfg.KneeDB >= 0 &&
		finiteFloat(cfg.MaxGainDB) && cfg.MaxGainDB >= 0
}

// ProcessBlock splits one stereo block, updates the band gains at the block
// boundary and returns the recombined stereo block.
func (m *MultibandDynamicsSplit) ProcessBlock(left, right []float64) ([]float64, []float64, BlockReport, error) {
	if len(left) == 0 || len(right) == 0 || len(left) != len(right) {
		return nil, nil, BlockReport{}, ErrInvalidRequest
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cfg.BlockSize <= 0 || len(left) > m.cfg.BlockSize {
		return nil, nil, BlockReport{}, ErrInvalidRequest
	}
	if len(m.plan) == 0 || len(m.gainsDB) != len(m.plan) || !validRuntimeConfig(m.cfg) {
		return nil, nil, BlockReport{}, ErrBadPlan
	}

	blockLength := len(left)
	bandCount := len(m.plan)
	nextBlock := m.block + 1

	appliedGains := cloneFloat64(m.gainsDB)
	reportBypassed := make([]bool, bandCount)
	safetyBypass := containsNonFinite(left) || containsNonFinite(right)
	appliedAmplitudes := m.gainAmp
	reportGains := appliedGains

	if safetyBypass {
		for bandIndex := range reportBypassed {
			reportBypassed[bandIndex] = true
		}
		appliedAmplitudes = make([]float64, bandCount)
		for bandIndex := range appliedAmplitudes {
			appliedAmplitudes[bandIndex] = 1
		}
		reportGains = make([]float64, bandCount)
	}

	outputL := make([]float64, blockLength)
	outputR := make([]float64, blockLength)
	peakL := make([]float64, bandCount)
	peakR := make([]float64, bandCount)

	usedConstantFastPath := false
	if !safetyBypass {
		if constantLeft, leftConstant := finiteConstantBlock(left); leftConstant {
			if constantRight, rightConstant := finiteConstantBlock(right); rightConstant {
				processConstantBlock(constantLeft, constantRight, appliedAmplitudes,
					outputL, outputR, peakL, peakR, m.filterL, m.filterR)
				usedConstantFastPath = true
			}
		}
	}
	if !usedConstantFastPath {
		processChannelBlock(left, outputL, m.filterL, m.stages, appliedAmplitudes, peakL)
		processChannelBlock(right, outputR, m.filterR, m.stages, appliedAmplitudes, peakR)
	}

	peaks := make([]float64, bandCount)
	levelDBs := make([]float64, bandCount)
	for bandIndex := range peaks {
		peaks[bandIndex] = math.Max(peakL[bandIndex], peakR[bandIndex])
		levelDBs[bandIndex] = detectorLevelDB(peaks[bandIndex])
	}

	reportLimited := false
	limitHits := 0
	if safetyBypass {
		for bandIndex := range m.gainsDB {
			m.gainsDB[bandIndex] = 0
			m.gainAmp[bandIndex] = 1
		}
		m.bypassCount += bandCount
		m.lastLimited = false
	} else {
		nextGainsDB := make([]float64, bandCount)
		nextAmplitudes := make([]float64, bandCount)
		maxAttenuation := m.cfg.MaxGainDB
		for bandIndex := range levelDBs {
			targetGainDB := compressionGainDB(levelDBs[bandIndex], m.cfg)
			if targetGainDB < -maxAttenuation {
				// A hard attenuation limit holds the previous boundary gain
				// instead of moving to an unsafe deeper reduction.
				nextGainsDB[bandIndex] = m.gainsDB[bandIndex]
				nextAmplitudes[bandIndex] = m.gainAmp[bandIndex]
				reportLimited = true
				limitHits++
				continue
			}
			if targetGainDB > 0 || !finiteFloat(targetGainDB) {
				targetGainDB = 0
			}
			if targetGainDB == 0 {
				targetGainDB = 0
			}
			nextGainsDB[bandIndex] = targetGainDB
			nextAmplitudes[bandIndex] = gainAmplitude(targetGainDB)
		}
		m.gainsDB = nextGainsDB
		m.gainAmp = nextAmplitudes
		m.limitHits += limitHits
		m.lastLimited = reportLimited
	}

	m.peakDB = peaks
	m.levelDB = levelDBs
	m.lastBypass = reportBypassed
	m.block = nextBlock
	m.samples += uint64(blockLength)

	report := BlockReport{
		Block:    nextBlock,
		GainsDB:  reportGains,
		Bypassed: cloneBool(reportBypassed),
		Limited:  reportLimited,
	}
	return outputL, outputR, report, nil
}

// BandGainsDB returns the gain currently applied to each band.
func (m *MultibandDynamicsSplit) BandGainsDB() []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneFloat64(m.gainsDB)
}

// Bypassed reports which bands were bypassed in the last block.
func (m *MultibandDynamicsSplit) Bypassed() []bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneBool(m.lastBypass)
}

// SetCurve updates the static curve without touching the filter states.
func (m *MultibandDynamicsSplit) SetCurve(thresholdDB, ratio, kneeDB float64) error {
	if !finiteFloat(thresholdDB) || !finiteFloat(ratio) || !finiteFloat(kneeDB) ||
		ratio < 1 || kneeDB < 0 {
		return ErrInvalidRequest
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg.ThresholdDB = thresholdDB
	m.cfg.Ratio = ratio
	m.cfg.KneeDB = kneeDB
	return nil
}

// Block returns the number of blocks processed so far.
func (m *MultibandDynamicsSplit) Block() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.block
}

// Stats reports blocks, samples, bypasses, attenuation holds and the plan
// version.
func (m *MultibandDynamicsSplit) Stats() DynamicsStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return DynamicsStats{
		Blocks:      m.block,
		Samples:     m.samples,
		BypassCount: m.bypassCount,
		LimitHits:   m.limitHits,
		PlanVersion: m.planVersion,
	}
}

// Reset clears the filter states, gains, counters and the last block report.
func (m *MultibandDynamicsSplit) Reset() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.plan) == 0 {
		plan, edges, stages, err := buildBandPlan(m.cfg.SampleRate, m.cfg.Edges, m.cfg.MaxBands, m.cfg.MaxTaps)
		if err != nil {
			return err
		}
		m.installPlanLocked(plan, edges, stages)
	} else {
		m.installPlanLocked(m.plan, m.edges, m.stages)
	}

	m.block = 0
	m.samples = 0
	m.bypassCount = 0
	m.limitHits = 0
	m.planVersion = 0
	m.lastLimited = false
	return nil
}

func snapshotFromState(m *MultibandDynamicsSplit) snapshotData {
	return snapshotData{
		Magic:        snapshotMagic,
		Version:      snapshotVersion,
		SampleRate:   m.cfg.SampleRate,
		BlockSize:    m.cfg.BlockSize,
		MaxBands:     m.cfg.MaxBands,
		MaxTaps:      m.cfg.MaxTaps,
		ThresholdDB:  m.cfg.ThresholdDB,
		Ratio:        m.cfg.Ratio,
		KneeDB:       m.cfg.KneeDB,
		MaxGainDB:    m.cfg.MaxGainDB,
		Edges:        cloneFloat64(m.edges),
		Plan:         clonePlan(m.plan),
		FilterLeft:   cloneStageStates(m.filterL),
		FilterRight:  cloneStageStates(m.filterR),
		GainsDB:      cloneFloat64(m.gainsDB),
		GainAmp:      cloneFloat64(m.gainAmp),
		DetectorPeak: cloneFloat64(m.peakDB),
		DetectorDB:   cloneFloat64(m.levelDB),
		Bypassed:     cloneBool(m.lastBypass),
		Limited:      m.lastLimited,
		Block:        m.block,
		Samples:      m.samples,
		BypassCount:  m.bypassCount,
		LimitHits:    m.limitHits,
		PlanVersion:  m.planVersion,
	}
}

func validateSnapshotData(snapshot *snapshotData) error {
	if snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion {
		return fmt.Errorf("%w: bad snapshot header", ErrBadSnapshot)
	}
	if !finiteFloat(snapshot.SampleRate) || snapshot.SampleRate <= 0 ||
		snapshot.BlockSize <= 0 || snapshot.MaxBands <= 0 || snapshot.MaxTaps < minimumTaps ||
		!finiteFloat(snapshot.ThresholdDB) ||
		!finiteFloat(snapshot.Ratio) || snapshot.Ratio < 1 ||
		!finiteFloat(snapshot.KneeDB) || snapshot.KneeDB < 0 ||
		!finiteFloat(snapshot.MaxGainDB) || snapshot.MaxGainDB < 0 {
		return fmt.Errorf("%w: invalid configuration", ErrBadSnapshot)
	}
	if snapshot.BypassCount < 0 || snapshot.LimitHits < 0 || snapshot.PlanVersion < 0 ||
		snapshot.Samples < snapshot.Block {
		return fmt.Errorf("%w: invalid counters", ErrBadSnapshot)
	}

	bandCount := len(snapshot.Plan)
	stageCount := len(snapshot.Edges)
	if bandCount != stageCount+1 {
		return fmt.Errorf("%w: plan shape", ErrBadSnapshot)
	}
	if len(snapshot.FilterLeft) != stageCount || len(snapshot.FilterRight) != stageCount ||
		len(snapshot.GainsDB) != bandCount || len(snapshot.GainAmp) != bandCount ||
		len(snapshot.DetectorPeak) != bandCount || len(snapshot.DetectorDB) != bandCount ||
		len(snapshot.Bypassed) != bandCount {
		return fmt.Errorf("%w: state length", ErrBadSnapshot)
	}
	for index, stage := range snapshot.FilterLeft {
		if !finiteFloat(stage.Y) || !finiteFloat(stage.X) {
			return fmt.Errorf("%w: left filter state %d", ErrBadSnapshot, index)
		}
	}
	for index, stage := range snapshot.FilterRight {
		if !finiteFloat(stage.Y) || !finiteFloat(stage.X) {
			return fmt.Errorf("%w: right filter state %d", ErrBadSnapshot, index)
		}
	}
	for index, gain := range snapshot.GainsDB {
		if !finiteFloat(gain) {
			return fmt.Errorf("%w: gain %d", ErrBadSnapshot, index)
		}
	}
	for index, amplitude := range snapshot.GainAmp {
		if !finiteFloat(amplitude) || amplitude <= 0 {
			return fmt.Errorf("%w: amplitude %d", ErrBadSnapshot, index)
		}
	}
	for index, peak := range snapshot.DetectorPeak {
		if !finiteFloat(peak) || peak < 0 {
			return fmt.Errorf("%w: detector peak %d", ErrBadSnapshot, index)
		}
	}
	for index, level := range snapshot.DetectorDB {
		if !finiteFloat(level) {
			return fmt.Errorf("%w: detector level %d", ErrBadSnapshot, index)
		}
	}
	return nil
}

func sameBandPlan(expected, actual []BandPlan) bool {
	if len(expected) != len(actual) {
		return false
	}
	for index := range expected {
		if expected[index] != actual[index] {
			return false
		}
	}
	return true
}

// Snapshot exports filter states, detectors, gains and the plan version.
func (m *MultibandDynamicsSplit) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.plan) == 0 {
		return nil, fmt.Errorf("snapshot unavailable: %w", ErrBadPlan)
	}
	data, err := json.Marshal(snapshotFromState(m))
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the whole splitter state from a snapshot.
func (m *MultibandDynamicsSplit) Restore(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: decode: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshotData(&snapshot); err != nil {
		return err
	}
	plan, edges, stages, err := buildBandPlan(snapshot.SampleRate, snapshot.Edges, snapshot.MaxBands, snapshot.MaxTaps)
	if err != nil || !sameBandPlan(plan, snapshot.Plan) {
		return fmt.Errorf("%w: plan mismatch", ErrBadSnapshot)
	}

	m.cfg = DynamicsConfig{
		SampleRate:  snapshot.SampleRate,
		Edges:       cloneFloat64(snapshot.Edges),
		ThresholdDB: snapshot.ThresholdDB,
		Ratio:       snapshot.Ratio,
		KneeDB:      snapshot.KneeDB,
		MaxGainDB:   snapshot.MaxGainDB,
		BlockSize:   snapshot.BlockSize,
		MaxBands:    snapshot.MaxBands,
		MaxTaps:     snapshot.MaxTaps,
	}
	m.plan = clonePlan(snapshot.Plan)
	m.edges = cloneFloat64(edges)
	m.stages = stages
	m.filterL = cloneStageStates(snapshot.FilterLeft)
	m.filterR = cloneStageStates(snapshot.FilterRight)
	m.gainsDB = cloneFloat64(snapshot.GainsDB)
	m.gainAmp = cloneFloat64(snapshot.GainAmp)
	m.peakDB = cloneFloat64(snapshot.DetectorPeak)
	m.levelDB = cloneFloat64(snapshot.DetectorDB)
	m.lastBypass = cloneBool(snapshot.Bypassed)
	m.lastLimited = snapshot.Limited
	m.block = snapshot.Block
	m.samples = snapshot.Samples
	m.bypassCount = snapshot.BypassCount
	m.limitHits = snapshot.LimitHits
	m.planVersion = snapshot.PlanVersion
	return nil
}
