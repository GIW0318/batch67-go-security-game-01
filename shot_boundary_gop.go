package task

import (
	"encoding/json"
	"errors"
	"math"
	"sync"
)

// Errors reported while analysing frames, moving through snapshots and
// validating the shot detector configuration.
var (
	ErrInvalidConfig  = errors.New("invalid detector config")
	ErrBadSnapshot    = errors.New("malformed shot snapshot")
	ErrInvalidMetrics = errors.New("invalid frame metrics")
)

const (
	snapshotVersion  = 1
	snapshotMagic    = "shot-boundary-gop"
	stableEpsilon    = 1e-9
	motionHighValue  = 0.50
	motionSpikeDelta = 0.20
	motionRelease    = 0.25
)

type candidateKind uint8

const (
	candidateNone candidateKind = iota
	candidateAdjacent
	candidateGradual
)

// ShotConfig carries the hysteresis thresholds and the hard limits of the shot
// boundary detector.
type ShotConfig struct {
	HighThreshold    float64
	LowThreshold     float64
	CandidateRun     int
	CandidateWindow  int
	MinShotFrames    int
	MaxAlignDistance int
	MaxBins          int
}

// FrameMetrics is one frame of evidence handed to the detector.
type FrameMetrics struct {
	Histogram []float64
	EdgeRate  float64
	Residual  float64
	KeyFrame  bool
}

// FrameVerdict summarises one Analyze call.
type FrameVerdict struct {
	Frame          int
	Score          float64
	Candidate      bool
	CandidateStart int
	Boundary       int
	Aligned        bool
	Skipped        bool
}

// Boundary is one detected shot boundary after alignment.
type Boundary struct {
	Frame    int
	KeyFrame int
	Aligned  bool
}

// ShotStats reports the work done so far.
type ShotStats struct {
	Frames      int
	Judged      int
	Skipped     int
	Candidates  int
	WindowDrops int
	Boundaries  int
	Suppressed  int
	Aligned     int
}

type frameSample struct {
	hist     []float64
	edgeRate float64
	residual float64
}

// ShotBoundaryGop owns the per-frame metric history, the candidate window, the
// boundary list and the key frame table.
type ShotBoundaryGop struct {
	cfg ShotConfig
	mu  sync.Mutex

	frames      int
	judged      int
	skipped     int
	candidates  int
	windowDrops int
	suppressed  int
	aligned     int
	lastScore   float64

	prev   *frameSample
	anchor *frameSample

	candidateOpen  bool
	candidateStart int
	candidateRun   int
	candidatePath  float64
	candidateMode  candidateKind

	settling   bool
	motionHold bool

	pendingHigh  bool
	pendingStart int
	pendingPrev  []float64

	boundaries []Boundary
	keyFrames  []int
}

// NewShotBoundaryGop builds an empty detector with the given configuration.
func NewShotBoundaryGop(cfg ShotConfig) *ShotBoundaryGop {
	return &ShotBoundaryGop{cfg: cfg}
}

// Config returns the configuration the detector was built with.
func (s *ShotBoundaryGop) Config() ShotConfig {
	if s == nil {
		return ShotConfig{}
	}
	return s.cfg
}

// Analyze folds one frame of metrics into the hysteresis state and reports any
// boundary that was settled by this frame.
func (s *ShotBoundaryGop) Analyze(f FrameMetrics) (FrameVerdict, error) {
	if s == nil {
		return FrameVerdict{}, ErrInvalidConfig
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := validateConfig(s.cfg); err != nil {
		return FrameVerdict{}, err
	}

	idx := s.frames
	if !isFinite(f.EdgeRate) || !isFinite(f.Residual) ||
		f.EdgeRate < 0 || f.Residual < 0 {
		return FrameVerdict{}, ErrInvalidMetrics
	}
	sample, skipped, err := newFrameSample(f.Histogram, s.cfg.MaxBins)
	if err != nil {
		return FrameVerdict{}, err
	}

	s.frames++
	if f.KeyFrame {
		s.keyFrames = append(s.keyFrames, idx)
	}

	if skipped {
		s.skipped++
		return FrameVerdict{
			Frame:          idx,
			Candidate:      s.candidateOpen,
			CandidateStart: s.candidateStart,
			Skipped:        true,
		}, nil
	}

	s.judged++
	sample.edgeRate = f.EdgeRate
	sample.residual = f.Residual

	if s.prev == nil {
		s.lastScore = 0
		s.prev = sample
		s.anchor = sample
		return FrameVerdict{Frame: idx}, nil
	}

	score := histogramDistance(s.prev.hist, sample.hist)
	s.lastScore = score

	cumScore := histogramDistance(s.anchor.hist, sample.hist)
	verdict := FrameVerdict{Frame: idx, Score: score}

	if s.pendingHigh {
		return s.handlePendingHigh(sample, score, verdict), nil
	}

	if s.motionHold {
		if sample.edgeRate >= motionRelease || sample.residual >= motionRelease {
			if score >= s.cfg.HighThreshold {
				// A hard cut taking place while the camera is still moving has
				// to be confirmed: it may also be the next frame of a pan.
				s.beginPendingHigh(idx, s.anchor.hist)
				s.motionHold = false
				s.prev = sample
				return verdict, nil
			}
			s.prev = sample
			return verdict, nil
		}
		s.motionHold = false
		s.anchor = sample
	}

	if motionSpike(s.prev, sample) && score > stableEpsilon {
		if score >= s.cfg.HighThreshold {
			s.beginPendingHigh(idx, s.prev.hist)
			s.prev = sample
			return verdict, nil
		}
		// A fast pan has a large motion change without a matching scene change.
		// Hold the candidate until the camera motion settles down again.
		if s.candidateOpen {
			s.closeCandidate()
		}
		s.settling = false
		s.motionHold = true
		s.anchor = sample
		s.prev = sample
		return verdict, nil
	}
	if score >= s.cfg.HighThreshold && motionHigh(sample) {
		s.beginPendingHigh(idx, s.prev.hist)
		s.prev = sample
		return verdict, nil
	}

	// A hard cut is settled immediately. This is the only path that may emit a
	// boundary on the very frame that produced the evidence.
	if score >= s.cfg.HighThreshold {
		if s.candidateOpen {
			s.closeCandidate()
		}
		s.settling = false
		boundary, aligned, accepted := s.settleBoundary(idx)
		s.anchor = sample
		if accepted {
			verdict.Boundary = boundary
			verdict.Aligned = aligned
		}
		s.prev = sample
		return verdict, nil
	}

	if s.settling {
		// A candidate boundary was just emitted in the middle of a gradual
		// transition. Absorb the remaining drift until the new shot becomes
		// stable, otherwise one dissolve would be reported as several shots.
		if score <= stableEpsilon {
			s.settling = false
			s.anchor = sample
		}
		s.prev = sample
		return verdict, nil
	}

	if s.candidateOpen {
		keep := false
		switch s.candidateMode {
		case candidateAdjacent:
			if score >= s.cfg.LowThreshold && score > stableEpsilon {
				keep = true
			} else if score > stableEpsilon && cumScore >= s.cfg.LowThreshold {
				// The transition slowed down, but it is still accumulating in
				// the same direction. Keep the same candidate instead of
				// starting a second segment.
				s.candidateMode = candidateGradual
				keep = true
			}
		case candidateGradual:
			if score > stableEpsilon && cumScore >= s.cfg.LowThreshold {
				keep = true
			} else if score >= s.cfg.LowThreshold && score > stableEpsilon {
				s.candidateMode = candidateAdjacent
				keep = true
			}
		}

		if !keep {
			s.closeCandidate()
			s.anchor = sample
			s.prev = sample
			return verdict, nil
		}

		s.candidateRun++
		s.candidatePath += score

		if s.candidateCanSettle(cumScore, score) {
			start := s.candidateStart
			s.closeCandidate()
			boundary, aligned, accepted := s.settleBoundary(start)
			if accepted {
				verdict.Boundary = boundary
				verdict.Aligned = aligned
				verdict.Candidate = true
				verdict.CandidateStart = start
				if cumScore >= s.cfg.LowThreshold {
					s.settling = true
				} else {
					s.anchor = sample
				}
			} else {
				s.anchor = sample
			}
			s.prev = sample
			return verdict, nil
		}

		if idx-s.candidateStart >= s.cfg.CandidateWindow {
			s.windowDrops++
			s.closeCandidate()
			s.anchor = sample
			s.prev = sample
			return verdict, nil
		}

		verdict.Candidate = true
		verdict.CandidateStart = s.candidateStart
		s.prev = sample
		return verdict, nil
	}

	if score >= s.cfg.LowThreshold && score > stableEpsilon {
		s.candidateOpen = true
		s.candidateStart = idx
		s.candidateRun = 1
		s.candidatePath = score
		s.candidateMode = candidateAdjacent
		s.candidates++
		verdict.Candidate = true
		verdict.CandidateStart = idx

		if s.candidateCanSettle(cumScore, score) {
			start := s.candidateStart
			s.closeCandidate()
			boundary, aligned, accepted := s.settleBoundary(start)
			if accepted {
				verdict.Boundary = boundary
				verdict.Aligned = aligned
				verdict.Candidate = true
				verdict.CandidateStart = start
				if cumScore >= s.cfg.LowThreshold {
					s.settling = true
				} else {
					s.anchor = sample
				}
			} else {
				s.anchor = sample
			}
		}

		s.prev = sample
		return verdict, nil
	}

	if score > stableEpsilon && cumScore >= s.cfg.LowThreshold {
		// The per-frame change is below the candidate threshold, but the
		// distance from the last stable shot has crossed it. This is the
		// cumulative path through a slow dissolve.
		s.candidateOpen = true
		s.candidateStart = idx
		s.candidateRun = 1
		s.candidatePath = cumScore
		s.candidateMode = candidateGradual
		s.candidates++
		verdict.Candidate = true
		verdict.CandidateStart = idx
		s.prev = sample
		return verdict, nil
	}

	s.prev = sample
	return verdict, nil
}

func (s *ShotBoundaryGop) beginPendingHigh(frame int, previous []float64) {
	if s.candidateOpen {
		s.closeCandidate()
	}
	s.settling = false
	s.pendingHigh = true
	s.pendingStart = frame
	s.pendingPrev = append([]float64(nil), previous...)
}

func (s *ShotBoundaryGop) handlePendingHigh(sample *frameSample, score float64, verdict FrameVerdict) FrameVerdict {
	returnsToPrevious := histogramDistance(sample.hist, s.pendingPrev)
	if returnsToPrevious <= s.cfg.LowThreshold && returnsToPrevious <= score {
		// The previous frame was a one-frame flash, not a new shot.
		s.pendingHigh = false
		s.pendingStart = 0
		s.pendingPrev = nil
		s.motionHold = false
		s.anchor = sample
		s.prev = sample
		return verdict
	}

	if score >= s.cfg.HighThreshold && motionHigh(sample) {
		// The scene keeps changing under heavy motion: this is a pan, not a
		// cut. Keep absorbing until the motion drops.
		s.pendingHigh = false
		s.pendingStart = 0
		s.pendingPrev = nil
		s.motionHold = true
		s.anchor = sample
		s.prev = sample
		return verdict
	}

	start := s.pendingStart
	s.pendingHigh = false
	s.pendingStart = 0
	s.pendingPrev = nil
	boundary, aligned, accepted := s.settleBoundary(start)
	s.motionHold = false
	s.anchor = sample
	if accepted {
		verdict.Boundary = boundary
		verdict.Aligned = aligned
	}
	s.prev = sample
	return verdict
}

func motionHigh(sample *frameSample) bool {
	return sample.edgeRate >= motionHighValue || sample.residual >= motionHighValue
}

func motionSpike(previous, current *frameSample) bool {
	if previous == nil || current == nil {
		return false
	}
	edgeSpike := current.edgeRate >= motionHighValue &&
		current.edgeRate-previous.edgeRate >= motionSpikeDelta
	residualSpike := current.residual >= motionHighValue &&
		current.residual-previous.residual >= motionSpikeDelta
	return edgeSpike || residualSpike
}

func (s *ShotBoundaryGop) candidateCanSettle(cumScore, score float64) bool {
	if s.candidateRun < s.cfg.CandidateRun {
		return false
	}

	switch s.candidateMode {
	case candidateAdjacent:
		return s.candidatePath >= s.cfg.LowThreshold
	case candidateGradual:
		// The displacement from the last stable shot has already crossed the
		// low threshold (that is what opened the window) and CandidateRun has
		// been met. Waiting for the high threshold or the end of the dissolve
		// would spend the latency budget.
		return cumScore >= s.cfg.LowThreshold && s.candidatePath >= s.cfg.LowThreshold
	default:
		return false
	}
}

func (s *ShotBoundaryGop) closeCandidate() {
	s.candidateOpen = false
	s.candidateStart = 0
	s.candidateRun = 0
	s.candidatePath = 0
	s.candidateMode = candidateNone
}

func (s *ShotBoundaryGop) settleBoundary(rawFrame int) (int, bool, bool) {
	finalFrame := rawFrame
	keyFrame := 0
	aligned := false

	// Key frames are GOP-aligned: only an earlier key frame can absorb the
	// boundary position, and only when it is inside the configured distance.
	for i := len(s.keyFrames) - 1; i >= 0; i-- {
		key := s.keyFrames[i]
		if key > rawFrame {
			continue
		}
		if rawFrame-key > s.cfg.MaxAlignDistance {
			break
		}
		keyFrame = key
		finalFrame = key
		aligned = true
		break
	}

	if len(s.boundaries) > 0 {
		last := s.boundaries[len(s.boundaries)-1].Frame
		if finalFrame <= last || finalFrame-last < s.cfg.MinShotFrames {
			s.suppressed++
			return 0, false, false
		}
	}

	s.boundaries = append(s.boundaries, Boundary{
		Frame:    finalFrame,
		KeyFrame: keyFrame,
		Aligned:  aligned,
	})
	if aligned {
		s.aligned++
	}
	return finalFrame, aligned, true
}

// Boundaries returns the detected shot boundaries in frame order.
func (s *ShotBoundaryGop) Boundaries() []Boundary {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Boundary(nil), s.boundaries...)
}

// Candidate returns the start frame of the open candidate window.
func (s *ShotBoundaryGop) Candidate() (int, bool) {
	if s == nil {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.candidateStart, s.candidateOpen
}

// KeyFrames returns the recorded key frame indices.
func (s *ShotBoundaryGop) KeyFrames() []int {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.keyFrames...)
}

// FrameCount returns the number of frames seen so far.
func (s *ShotBoundaryGop) FrameCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frames
}

// LastScore returns the combined score of the last judged frame.
func (s *ShotBoundaryGop) LastScore() float64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastScore
}

// Stats reports frames, judged frames, skips, candidates, window drops,
// boundaries, suppressions and alignments.
func (s *ShotBoundaryGop) Stats() ShotStats {
	if s == nil {
		return ShotStats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return ShotStats{
		Frames:      s.frames,
		Judged:      s.judged,
		Skipped:     s.skipped,
		Candidates:  s.candidates,
		WindowDrops: s.windowDrops,
		Boundaries:  len(s.boundaries),
		Suppressed:  s.suppressed,
		Aligned:     s.aligned,
	}
}

// Reset clears the metric history, candidate window, boundaries and counters.
func (s *ShotBoundaryGop) Reset() error {
	if s == nil {
		return ErrInvalidConfig
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = 0
	s.judged = 0
	s.skipped = 0
	s.candidates = 0
	s.windowDrops = 0
	s.suppressed = 0
	s.aligned = 0
	s.lastScore = 0
	s.prev = nil
	s.anchor = nil
	s.closeCandidate()
	s.settling = false
	s.motionHold = false
	s.pendingHigh = false
	s.pendingStart = 0
	s.pendingPrev = nil
	s.boundaries = nil
	s.keyFrames = nil
	return nil
}

type dispatchSnapshot struct {
	Magic   string `json:"magic"`
	Version int    `json:"version"`

	Frames      int     `json:"frames"`
	Judged      int     `json:"judged"`
	Skipped     int     `json:"skipped"`
	Candidates  int     `json:"candidates"`
	WindowDrops int     `json:"window_drops"`
	Suppressed  int     `json:"suppressed"`
	Aligned     int     `json:"aligned"`
	LastScore   float64 `json:"last_score"`

	Prev   *sampleSnapshot `json:"prev"`
	Anchor *sampleSnapshot `json:"anchor"`

	CandidateOpen  bool          `json:"candidate_open"`
	CandidateStart int           `json:"candidate_start"`
	CandidateRun   int           `json:"candidate_run"`
	CandidatePath  float64       `json:"candidate_path"`
	CandidateMode  candidateKind `json:"candidate_mode"`
	Settling       bool          `json:"settling"`
	MotionHold     bool          `json:"motion_hold"`

	PendingHigh  bool      `json:"pending_high"`
	PendingStart int       `json:"pending_start"`
	PendingPrev  []float64 `json:"pending_prev"`

	Boundaries []Boundary `json:"boundaries"`
	KeyFrames  []int      `json:"key_frames"`
}

type sampleSnapshot struct {
	Histogram []float64 `json:"histogram"`
	EdgeRate  float64   `json:"edge_rate"`
	Residual  float64   `json:"residual"`
}

// Snapshot exports the history, candidate window, boundaries and key frames.
func (s *ShotBoundaryGop) Snapshot() ([]byte, error) {
	if s == nil {
		return nil, ErrBadSnapshot
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	snap := dispatchSnapshot{
		Magic:          snapshotMagic,
		Version:        snapshotVersion,
		Frames:         s.frames,
		Judged:         s.judged,
		Skipped:        s.skipped,
		Candidates:     s.candidates,
		WindowDrops:    s.windowDrops,
		Suppressed:     s.suppressed,
		Aligned:        s.aligned,
		LastScore:      s.lastScore,
		Prev:           exportSample(s.prev),
		Anchor:         exportSample(s.anchor),
		CandidateOpen:  s.candidateOpen,
		CandidateStart: s.candidateStart,
		CandidateRun:   s.candidateRun,
		CandidatePath:  s.candidatePath,
		CandidateMode:  s.candidateMode,
		Settling:       s.settling,
		MotionHold:     s.motionHold,
		PendingHigh:    s.pendingHigh,
		PendingStart:   s.pendingStart,
		PendingPrev:    append([]float64(nil), s.pendingPrev...),
		Boundaries:     append([]Boundary(nil), s.boundaries...),
		KeyFrames:      append([]int(nil), s.keyFrames...),
	}
	return json.Marshal(snap)
}

func exportSample(sample *frameSample) *sampleSnapshot {
	if sample == nil {
		return nil
	}
	return &sampleSnapshot{
		Histogram: append([]float64(nil), sample.hist...),
		EdgeRate:  sample.edgeRate,
		Residual:  sample.residual,
	}
}

// Restore replaces the whole detector state from a snapshot.
func (s *ShotBoundaryGop) Restore(data []byte) error {
	if s == nil || len(data) == 0 {
		return ErrBadSnapshot
	}

	var snap dispatchSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Magic != snapshotMagic || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	prev, err := importSample(snap.Prev)
	if err != nil {
		return ErrBadSnapshot
	}
	anchor, err := importSample(snap.Anchor)
	if err != nil {
		return ErrBadSnapshot
	}
	if err := validateImportedState(snap, prev, anchor); err != nil {
		return ErrBadSnapshot
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.frames = snap.Frames
	s.judged = snap.Judged
	s.skipped = snap.Skipped
	s.candidates = snap.Candidates
	s.windowDrops = snap.WindowDrops
	s.suppressed = snap.Suppressed
	s.aligned = snap.Aligned
	s.lastScore = snap.LastScore
	s.prev = prev
	s.anchor = anchor
	s.candidateOpen = snap.CandidateOpen
	s.candidateStart = snap.CandidateStart
	s.candidateRun = snap.CandidateRun
	s.candidatePath = snap.CandidatePath
	s.candidateMode = snap.CandidateMode
	s.settling = snap.Settling
	s.motionHold = snap.MotionHold
	s.pendingHigh = snap.PendingHigh
	s.pendingStart = snap.PendingStart
	s.pendingPrev = append([]float64(nil), snap.PendingPrev...)
	s.boundaries = append([]Boundary(nil), snap.Boundaries...)
	s.keyFrames = append([]int(nil), snap.KeyFrames...)
	return nil
}

func importSample(snap *sampleSnapshot) (*frameSample, error) {
	if snap == nil {
		return nil, nil
	}
	if len(snap.Histogram) == 0 {
		return nil, ErrBadSnapshot
	}
	for _, value := range snap.Histogram {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return nil, ErrBadSnapshot
		}
	}
	if !isFinite(snap.EdgeRate) || !isFinite(snap.Residual) {
		return nil, ErrBadSnapshot
	}
	return &frameSample{
		hist:     append([]float64(nil), snap.Histogram...),
		edgeRate: snap.EdgeRate,
		residual: snap.Residual,
	}, nil
}

func validateImportedState(snap dispatchSnapshot, prev, anchor *frameSample) error {
	if snap.Frames < 0 || snap.Judged < 0 || snap.Skipped < 0 ||
		snap.Candidates < 0 || snap.WindowDrops < 0 ||
		snap.Suppressed < 0 || snap.Aligned < 0 {
		return ErrBadSnapshot
	}
	if snap.Judged+snap.Skipped != snap.Frames {
		return ErrBadSnapshot
	}
	if !isFinite(snap.LastScore) || snap.LastScore < 0 {
		return ErrBadSnapshot
	}
	if !isFinite(snap.CandidatePath) || snap.CandidatePath < 0 {
		return ErrBadSnapshot
	}

	if prev == nil && snap.Judged > 0 {
		return ErrBadSnapshot
	}
	if prev != nil && snap.Judged == 0 {
		return ErrBadSnapshot
	}
	if anchor == nil && prev != nil {
		return ErrBadSnapshot
	}

	if snap.PendingHigh {
		if snap.PendingStart < 0 || snap.PendingStart >= snap.Frames ||
			len(snap.PendingPrev) == 0 {
			return ErrBadSnapshot
		}
		for _, value := range snap.PendingPrev {
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				return ErrBadSnapshot
			}
		}
	} else if snap.PendingStart != 0 || len(snap.PendingPrev) != 0 {
		return ErrBadSnapshot
	}

	if snap.CandidateOpen {
		if snap.CandidateRun < 1 || snap.CandidateStart < 0 ||
			snap.CandidateStart >= snap.Frames ||
			(snap.CandidateMode != candidateAdjacent && snap.CandidateMode != candidateGradual) {
			return ErrBadSnapshot
		}
	} else if snap.CandidateStart != 0 || snap.CandidateRun != 0 ||
		snap.CandidatePath != 0 || snap.CandidateMode != candidateNone {
		return ErrBadSnapshot
	}

	lastKey := -1
	for _, key := range snap.KeyFrames {
		if key < 0 || key >= snap.Frames || key <= lastKey {
			return ErrBadSnapshot
		}
		lastKey = key
	}

	lastBoundary := -1
	for _, boundary := range snap.Boundaries {
		if boundary.Frame < 0 || boundary.Frame <= lastBoundary ||
			boundary.Frame >= snap.Frames {
			return ErrBadSnapshot
		}
		if boundary.Aligned && boundary.KeyFrame < 0 {
			return ErrBadSnapshot
		}
		if boundary.Aligned && boundary.KeyFrame > boundary.Frame {
			return ErrBadSnapshot
		}
		if !boundary.Aligned && boundary.KeyFrame != 0 {
			return ErrBadSnapshot
		}
		lastBoundary = boundary.Frame
	}
	if len(snap.Boundaries) > snap.Frames {
		return ErrBadSnapshot
	}
	return nil
}

func validateConfig(cfg ShotConfig) error {
	if !isFinite(cfg.HighThreshold) || !isFinite(cfg.LowThreshold) ||
		math.IsNaN(cfg.HighThreshold) || math.IsNaN(cfg.LowThreshold) ||
		cfg.HighThreshold < 0 || cfg.LowThreshold < 0 ||
		cfg.HighThreshold <= cfg.LowThreshold ||
		cfg.CandidateRun <= 0 || cfg.CandidateWindow <= 0 ||
		cfg.MinShotFrames < 0 || cfg.MaxAlignDistance < 0 ||
		cfg.MaxBins <= 0 {
		return ErrInvalidConfig
	}
	return nil
}

func isFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func newFrameSample(histogram []float64, maxBins int) (*frameSample, bool, error) {
	if len(histogram) == 0 {
		return nil, true, nil
	}

	total := 0.0
	for _, value := range histogram {
		if !isFinite(value) || value < 0 {
			return nil, false, ErrInvalidMetrics
		}
		total += value
	}
	if !isFinite(total) {
		return nil, false, ErrInvalidMetrics
	}
	if total == 0 {
		return nil, true, nil
	}

	normalized := make([]float64, len(histogram))
	for i, value := range histogram {
		normalized[i] = value / total
	}
	if len(normalized) > maxBins {
		normalized = resampleHistogram(normalized, maxBins)
	}
	return &frameSample{hist: normalized}, false, nil
}

func histogramDistance(a, b []float64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	left := a
	right := b
	if len(left) != len(right) {
		common := len(left)
		if len(right) > common {
			common = len(right)
		}
		left = resampleHistogram(left, common)
		right = resampleHistogram(right, common)
	}

	diff := 0.0
	for i := range left {
		diff += math.Abs(left[i] - right[i])
	}
	score := diff / 2
	if score > 1 {
		score = 1
	}
	return score
}

func resampleHistogram(histogram []float64, bins int) []float64 {
	if bins <= 0 {
		return nil
	}
	if len(histogram) == bins {
		return append([]float64(nil), histogram...)
	}

	result := make([]float64, bins)
	for target := 0; target < bins; target++ {
		lo := float64(target) / float64(bins)
		hi := float64(target+1) / float64(bins)
		for source, value := range histogram {
			sourceLo := float64(source) / float64(len(histogram))
			sourceHi := float64(source+1) / float64(len(histogram))
			overlapLo := math.Max(lo, sourceLo)
			overlapHi := math.Min(hi, sourceHi)
			if overlapHi <= overlapLo {
				continue
			}
			width := sourceHi - sourceLo
			result[target] += value * (overlapHi - overlapLo) / width
		}
	}

	total := 0.0
	for _, value := range result {
		total += value
	}
	if total > 0 {
		for i := range result {
			result[i] /= total
		}
	}
	return result
}
