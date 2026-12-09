package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"sort"
	"sync"
)

// Errors reported while committing frames, resolving reprojected history and
// restoring snapshots.
var (
	ErrInvalidFrame       = errors.New("invalid frame submission")
	ErrFrameOrder         = errors.New("frame does not advance the committed watermark")
	ErrFrameNotFound      = errors.New("history frame not retained")
	ErrPixelOutOfRange    = errors.New("pixel outside the frame bounds")
	ErrPixelNotCovered    = errors.New("pixel missing from the latest frame")
	ErrDuplicatePixel     = errors.New("duplicate pixel in one frame")
	ErrInvalidSample      = errors.New("invalid surface sample")
	ErrNoHistory          = errors.New("no committed history")
	ErrInvalidResetReason = errors.New("invalid history reset reason")
	ErrBadSnapshot        = errors.New("malformed taa snapshot")
)

// Hard ceilings enforced when a gate is built. HistoryLimit is clipped to
// MaxHistoryFrames and JitterPhases to MaxJitterPhases.
const (
	MaxHistoryFrames = 16
	MaxJitterPhases  = 32
)

// History reset reasons accepted by Invalidate. Any other reason is rejected
// with ErrInvalidResetReason and leaves the gate untouched.
const (
	ResetCameraCut    = "camera_cut"
	ResetHistoryReset = "history_reset"
)

// Per-pixel history rejection reasons reported by ResolvePixel and counted by
// ResolveFrame. RejectNone means the history sample passed every check.
const (
	RejectNone         = ""
	RejectReprojection = "reprojection"
	RejectDisocclusion = "disocclusion"
	RejectNoHistory    = "no_history"
)

// Pixel is one integer screen coordinate.
type Pixel struct {
	X int
	Y int
}

// Vec2 is a screen-space offset measured in pixels.
type Vec2 struct {
	X float64
	Y float64
}

// Vec3 is a world-space surface normal. It does not need to be unit length;
// dot products are computed from normalized copies.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Color is one linear RGB triple.
type Color struct {
	R float64
	G float64
	B float64
}

// JitterOffset is one sub-pixel projection offset in view space.
type JitterOffset struct {
	X float64
	Y float64
}

// TaaConfig bounds history retention, the jitter sequence and the rejection
// tolerances of one gate. Width and Height default to 128 when not positive.
// HistoryLimit is clipped to [1, MaxHistoryFrames], JitterPhases to
// [1, MaxJitterPhases], DepthTolerance defaults to 0.02, NormalTolerance to
// 0.1, MaxReprojectionError to 4 pixels and ClampMargin to 0 when invalid.
type TaaConfig struct {
	Width                int
	Height               int
	HistoryLimit         int
	JitterPhases         int
	DepthTolerance       float64
	NormalTolerance      float64
	MaxReprojectionError float64
	ClampMargin          float64
}

// SurfaceSample is one pixel handed to the gate with the attributes required
// to validate its history. Motion is the screen-space displacement in pixels
// of this surface relative to the previous accepted frame, so the history
// position is Pixel minus Motion. Depth is positive along the view ray, Normal
// must be non-zero and Color is linear RGB.
type SurfaceSample struct {
	Pixel  Pixel
	Color  Color
	Depth  float64
	Normal Vec3
	Motion Vec2
}

// FrameSubmission is one frame handed to the gate. Frame must be strictly
// greater than the last accepted frame; gaps are allowed and consume exactly
// one generation and one jitter phase. Samples must be non-empty, must not
// repeat a pixel, and every value must be finite.
type FrameSubmission struct {
	Frame   uint64
	Samples []SurfaceSample
}

// FrameReceipt is returned for one accepted frame. Generation is the
// post-commit generation, Jitter is the deterministic offset assigned to that
// generation, and Evicted reports whether this commit dropped the oldest
// retained frame.
type FrameReceipt struct {
	Frame         uint64
	Generation    uint64
	Jitter        JitterOffset
	Samples       int
	HistoryLength int
	Evicted       bool
}

// HistoryFrame is the descriptor of one retained frame; the surface samples
// themselves stay private to the gate.
type HistoryFrame struct {
	Frame      uint64
	Generation uint64
	Jitter     JitterOffset
	Samples    int
}

// ResolvedPixel is the temporal resolve of one pixel. History is the clamped
// history color and Color is the blended output. When HistoryUsed is false the
// output equals Current and RejectReason explains why the history sample was
// dropped. Weight is the history weight in [0, 0.95].
type ResolvedPixel struct {
	Pixel         Pixel
	Color         Color
	Current       Color
	History       Color
	HistoryUsed   bool
	Clamped       bool
	RejectReason  string
	HistoryFrames int
	Weight        float64
}

// FrameResolve summarizes one whole-frame resolve. Pixels is the number of
// samples in the latest retained frame; the rejection counters partition the
// remaining pixels by the first failed check.
type FrameResolve struct {
	Frame                uint64
	Pixels               int
	HistoryUsed          int
	Clamped              int
	Disoccluded          int
	ReprojectionRejected int
	MissingHistory       int
	MeanColor            Color
	HistoryLength        int
}

// TaaStats reports the ledger counters of one gate. Generation equals Accepted
// at all times; Rejected counts refused submissions.
type TaaStats struct {
	Generation    uint64
	Accepted      uint64
	Rejected      uint64
	Evicted       uint64
	Invalidations uint64
	HistoryLength int
}

// TaaHistoryGate keeps the committed frame ring of one temporal antialiasing
// pass. Every accepted frame advances Generation exactly once, appends one
// history frame and assigns the next deterministic jitter offset; a rejected
// frame changes no state. The ring retains at most MaxHistoryFrames entries
// and drops the oldest frame first.
type TaaHistoryGate struct {
	cfg           TaaConfig
	mu            sync.Mutex
	configVersion uint64
	generation    uint64
	lastFrame     uint64
	accepted      uint64
	rejected      uint64
	evicted       uint64
	invalidations uint64
	history       []historyEntry
}

// historyEntry is the private record of one retained frame.
type historyEntry struct {
	frame      uint64
	generation uint64
	jitter     JitterOffset
	samples    map[Pixel]SurfaceSample
}

// NewTaaHistoryGate builds an empty gate. The configuration is normalized as
// described on TaaConfig; the history ring starts empty and Generation is 0.
func NewTaaHistoryGate(cfg TaaConfig) *TaaHistoryGate {
	return &TaaHistoryGate{cfg: normalizeConfig(cfg)}
}

// Config returns the normalized configuration the gate was built with.
func (g *TaaHistoryGate) Config() TaaConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// HistoryLimit returns the effective history ring capacity, which never
// exceeds MaxHistoryFrames.
func (g *TaaHistoryGate) HistoryLimit() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.HistoryLimit
}

// JitterPhases returns the effective number of jitter phases in one sequence
// period, which never exceeds MaxJitterPhases.
func (g *TaaHistoryGate) JitterPhases() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.JitterPhases
}

// JitterSequence returns a fresh copy of the deterministic jitter table in
// phase order, phase 1 first. Phase n uses Halton(n, 2) minus 0.5 for X and
// Halton(n, 3) minus 0.5 for Y, so every offset lies inside [-0.5, 0.5).
func (g *TaaHistoryGate) JitterSequence() []JitterOffset {
	g.mu.Lock()
	phases := g.cfg.JitterPhases
	g.mu.Unlock()

	sequence := make([]JitterOffset, phases)
	for phase := 1; phase <= phases; phase++ {
		sequence[phase-1] = jitterForPhase(phase)
	}
	return sequence
}

// SubmitFrame linearizes one frame commit. The frame must be non-zero,
// strictly greater than the last accepted frame, carry at least one sample and
// repeat no pixel; every color, depth, normal and motion value must be finite,
// the normal must be non-zero and the depth must not be negative. On success
// Generation advances exactly once, the jitter offset for the new generation
// is assigned, the frame joins the ring and the oldest frame is evicted when
// the ring exceeds HistoryLimit. On any error no state changes except the
// rejected counter.
func (g *TaaHistoryGate) SubmitFrame(sub FrameSubmission) (FrameReceipt, error) {
	g.mu.Lock()
	cfg := g.cfg
	configVersion := g.configVersion
	g.mu.Unlock()

	samples, sampleErr := buildFrameSamples(cfg, sub.Samples)

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.configVersion != configVersion {
		samples, sampleErr = buildFrameSamples(g.cfg, sub.Samples)
	}
	if sub.Frame == 0 {
		g.rejected++
		return FrameReceipt{}, ErrInvalidFrame
	}
	if sub.Frame <= g.lastFrame {
		g.rejected++
		return FrameReceipt{}, ErrFrameOrder
	}
	if len(sub.Samples) == 0 {
		g.rejected++
		return FrameReceipt{}, ErrInvalidFrame
	}
	if sampleErr != nil {
		g.rejected++
		return FrameReceipt{}, sampleErr
	}

	generation := g.generation + 1
	jitter := jitterForGeneration(generation, g.cfg.JitterPhases)

	evicted := false
	if len(g.history) >= g.cfg.HistoryLimit {
		copy(g.history, g.history[1:])
		g.history = g.history[:len(g.history)-1]
		g.evicted++
		evicted = true
	}
	g.history = append(g.history, historyEntry{
		frame:      sub.Frame,
		generation: generation,
		jitter:     jitter,
		samples:    samples,
	})
	g.generation = generation
	g.accepted = generation
	g.lastFrame = sub.Frame

	return FrameReceipt{
		Frame:         sub.Frame,
		Generation:    generation,
		Jitter:        jitter,
		Samples:       len(samples),
		HistoryLength: len(g.history),
		Evicted:       evicted,
	}, nil
}

// History returns the retained frame descriptors from oldest to newest.
func (g *TaaHistoryGate) History() []HistoryFrame {
	g.mu.Lock()
	defer g.mu.Unlock()

	history := make([]HistoryFrame, len(g.history))
	for i, entry := range g.history {
		history[i] = HistoryFrame{
			Frame:      entry.frame,
			Generation: entry.generation,
			Jitter:     entry.jitter,
			Samples:    len(entry.samples),
		}
	}
	return history
}

// HistoryLength returns the number of retained history frames.
func (g *TaaHistoryGate) HistoryLength() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.history)
}

// LookupFrame resolves one retained frame by its frame number. Frames already
// evicted from the ring are reported as ErrFrameNotFound.
func (g *TaaHistoryGate) LookupFrame(frame uint64) (HistoryFrame, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	for i := len(g.history) - 1; i >= 0; i-- {
		entry := g.history[i]
		if entry.frame == frame {
			return HistoryFrame{
				Frame:      entry.frame,
				Generation: entry.generation,
				Jitter:     entry.jitter,
				Samples:    len(entry.samples),
			}, nil
		}
	}
	return HistoryFrame{}, ErrFrameNotFound
}

// ResolveFrame resolves every pixel of the latest retained frame in row-major
// order without mutating gate state. For each pixel the newest older frame
// that contains the reprojected position is used; the history color is
// clamped to the current 3x3 neighborhood interval expanded by ClampMargin and
// blended with weight min(0.95, n/(n+1)), where n is the number of retained
// history frames. An empty ring reports ErrNoHistory.
func (g *TaaHistoryGate) ResolveFrame() (FrameResolve, error) {
	view := g.snapshotView()
	if len(view.history) == 0 {
		return FrameResolve{}, ErrNoHistory
	}

	latest := &view.history[len(view.history)-1]
	ordered := orderedSamples(latest.samples)
	resolved := FrameResolve{
		Frame:         latest.frame,
		Pixels:        len(ordered),
		HistoryLength: len(view.history),
	}
	if len(ordered) == 0 {
		return resolved, nil
	}

	var total Color
	for _, current := range ordered {
		pixel, err := resolvePixelFromView(view, current.Pixel)
		if err != nil {
			return FrameResolve{}, err
		}
		total.R += pixel.Color.R
		total.G += pixel.Color.G
		total.B += pixel.Color.B

		switch pixel.RejectReason {
		case RejectNone:
			resolved.HistoryUsed++
			if pixel.Clamped {
				resolved.Clamped++
			}
		case RejectDisocclusion:
			resolved.Disoccluded++
		case RejectReprojection:
			resolved.ReprojectionRejected++
		case RejectNoHistory:
			resolved.MissingHistory++
		}
	}
	resolved.MeanColor = Color{
		R: total.R / float64(len(ordered)),
		G: total.G / float64(len(ordered)),
		B: total.B / float64(len(ordered)),
	}
	return resolved, nil
}

// ResolvePixel resolves one pixel of the latest retained frame. The checks run
// in this order: pixel bounds, retained history, latest-frame coverage, motion
// magnitude against MaxReprojectionError, reprojected position bounds, history
// sample presence, relative depth tolerance and normal dot tolerance. A failed
// history check returns the current color with HistoryUsed false and the
// matching RejectReason; ErrNoHistory, ErrPixelOutOfRange and
// ErrPixelNotCovered are reported as errors.
func (g *TaaHistoryGate) ResolvePixel(p Pixel) (ResolvedPixel, error) {
	view := g.snapshotView()
	return resolvePixelFromView(view, p)
}

// Invalidate clears the history ring and increments the invalidation counter.
// The accepted-frame count, the generation watermark and the last accepted
// frame are preserved, so the next submission must still advance the frame
// number and continues the jitter sequence. Only ResetCameraCut and
// ResetHistoryReset are accepted; any other reason reports
// ErrInvalidResetReason and changes nothing.
func (g *TaaHistoryGate) Invalidate(reason string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	switch reason {
	case ResetCameraCut, ResetHistoryReset:
		g.history = nil
		g.invalidations++
		return nil
	default:
		return ErrInvalidResetReason
	}
}

// Generation returns the number of accepted frames since construction. It
// advances exactly once per successful SubmitFrame and never advances on a
// rejected submission or on Invalidate.
func (g *TaaHistoryGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Stats reports the ledger counters of the gate.
func (g *TaaHistoryGate) Stats() TaaStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return TaaStats{
		Generation:    g.generation,
		Accepted:      g.accepted,
		Rejected:      g.rejected,
		Evicted:       g.evicted,
		Invalidations: g.invalidations,
		HistoryLength: len(g.history),
	}
}

// Snapshot serializes the normalized configuration, the generation and frame
// watermarks, the counters and every retained history frame behind a magic,
// version, length and checksum header. The whole state is validated before the
// bytes are returned.
func (g *TaaHistoryGate) Snapshot() ([]byte, error) {
	state := g.snapshotState()
	payload := encodeSnapshotPayload(state)

	checksum := sha256.Sum256(payload)
	header := make([]byte, snapshotHeaderSize)
	copy(header[:len(snapshotMagic)], snapshotMagic)
	binary.BigEndian.PutUint32(header[8:12], snapshotVersion)
	binary.BigEndian.PutUint64(header[12:20], uint64(len(payload)))
	copy(header[20:], checksum[:])

	data := make([]byte, snapshotHeaderSize+len(payload))
	copy(data, header)
	copy(data[snapshotHeaderSize:], payload)
	return data, nil
}

// Restore validates a snapshot in full, including the header, checksum,
// generation continuity, frame ordering, ring capacity, jitter assignment and
// sample bounds, and only then replaces the gate state. A malformed snapshot
// reports ErrBadSnapshot and leaves the gate untouched.
func (g *TaaHistoryGate) Restore(data []byte) error {
	if len(data) < snapshotHeaderSize {
		return ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	if binary.BigEndian.Uint32(data[8:12]) != snapshotVersion {
		return ErrBadSnapshot
	}
	payloadLength := binary.BigEndian.Uint64(data[12:20])
	if payloadLength != uint64(len(data)-snapshotHeaderSize) {
		return ErrBadSnapshot
	}
	payload := data[snapshotHeaderSize:]
	checksum := sha256.Sum256(payload)
	if !bytes.Equal(checksum[:], data[20:snapshotHeaderSize]) {
		return ErrBadSnapshot
	}

	state, err := decodeSnapshotPayload(payload)
	if err != nil {
		return ErrBadSnapshot
	}
	if err := validateRestoredState(state); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.configVersion++
	g.cfg = state.cfg
	g.generation = state.generation
	g.lastFrame = state.lastFrame
	g.accepted = state.accepted
	g.rejected = state.rejected
	g.evicted = state.evicted
	g.invalidations = state.invalidations
	g.history = state.history
	return nil
}

const (
	snapshotMagic              = "TAAHGAT1"
	snapshotVersion     uint32 = 1
	snapshotHeaderSize         = 8 + 4 + 8 + sha256.Size
	snapshotSampleBytes        = 8 + 8 + 8*3 + 8 + 8*3 + 8*2
)

type gateView struct {
	cfg     TaaConfig
	history []historyEntry
}

type gateState struct {
	cfg           TaaConfig
	generation    uint64
	lastFrame     uint64
	accepted      uint64
	rejected      uint64
	evicted       uint64
	invalidations uint64
	history       []historyEntry
}

func normalizeConfig(cfg TaaConfig) TaaConfig {
	if cfg.Width <= 0 {
		cfg.Width = 128
	}
	if cfg.Height <= 0 {
		cfg.Height = 128
	}
	if cfg.HistoryLimit <= 0 {
		cfg.HistoryLimit = 1
	} else if cfg.HistoryLimit > MaxHistoryFrames {
		cfg.HistoryLimit = MaxHistoryFrames
	}
	if cfg.JitterPhases <= 0 {
		cfg.JitterPhases = 1
	} else if cfg.JitterPhases > MaxJitterPhases {
		cfg.JitterPhases = MaxJitterPhases
	}
	if !finiteNumber(cfg.DepthTolerance) || cfg.DepthTolerance <= 0 {
		cfg.DepthTolerance = 0.02
	}
	if !finiteNumber(cfg.NormalTolerance) || cfg.NormalTolerance <= 0 {
		cfg.NormalTolerance = 0.1
	}
	if !finiteNumber(cfg.MaxReprojectionError) || cfg.MaxReprojectionError <= 0 {
		cfg.MaxReprojectionError = 4
	}
	if !finiteNumber(cfg.ClampMargin) || cfg.ClampMargin < 0 {
		cfg.ClampMargin = 0
	}
	return cfg
}

func finiteNumber(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func validSurfaceSample(sample SurfaceSample) bool {
	if !finiteNumber(sample.Color.R) || !finiteNumber(sample.Color.G) || !finiteNumber(sample.Color.B) {
		return false
	}
	if !finiteNumber(sample.Depth) || sample.Depth < 0 {
		return false
	}
	if !finiteNumber(sample.Normal.X) || !finiteNumber(sample.Normal.Y) || !finiteNumber(sample.Normal.Z) {
		return false
	}
	if sample.Normal.X == 0 && sample.Normal.Y == 0 && sample.Normal.Z == 0 {
		return false
	}
	if !finiteNumber(sample.Motion.X) || !finiteNumber(sample.Motion.Y) {
		return false
	}
	return true
}

func buildFrameSamples(cfg TaaConfig, submission []SurfaceSample) (map[Pixel]SurfaceSample, error) {
	samples := make(map[Pixel]SurfaceSample, len(submission))
	for _, sample := range submission {
		if sample.Pixel.X < 0 || sample.Pixel.X >= cfg.Width ||
			sample.Pixel.Y < 0 || sample.Pixel.Y >= cfg.Height {
			return nil, ErrPixelOutOfRange
		}
		if _, exists := samples[sample.Pixel]; exists {
			return nil, ErrDuplicatePixel
		}
		if !validSurfaceSample(sample) {
			return nil, ErrInvalidSample
		}
		samples[sample.Pixel] = sample
	}
	return samples, nil
}

func halton(index, base int) float64 {
	result := 0.0
	factor := 1.0
	for index > 0 {
		factor /= float64(base)
		result += factor * float64(index%base)
		index /= base
	}
	return result
}

func jitterForPhase(phase int) JitterOffset {
	return JitterOffset{
		X: halton(phase, 2) - 0.5,
		Y: halton(phase, 3) - 0.5,
	}
}

func jitterForGeneration(generation uint64, phases int) JitterOffset {
	if phases <= 0 {
		phases = 1
	}
	phase := int(generation % uint64(phases))
	if phase == 0 {
		phase = phases
	}
	return jitterForPhase(phase)
}

func orderedSamples(samples map[Pixel]SurfaceSample) []SurfaceSample {
	ordered := make([]SurfaceSample, 0, len(samples))
	for _, sample := range samples {
		ordered = append(ordered, sample)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Pixel.Y != ordered[j].Pixel.Y {
			return ordered[i].Pixel.Y < ordered[j].Pixel.Y
		}
		return ordered[i].Pixel.X < ordered[j].Pixel.X
	})
	return ordered
}

func (g *TaaHistoryGate) snapshotView() gateView {
	g.mu.Lock()
	defer g.mu.Unlock()

	view := gateView{cfg: g.cfg, history: make([]historyEntry, len(g.history))}
	copy(view.history, g.history)
	return view
}

func (g *TaaHistoryGate) snapshotState() gateState {
	g.mu.Lock()
	defer g.mu.Unlock()

	state := gateState{
		cfg:           g.cfg,
		generation:    g.generation,
		lastFrame:     g.lastFrame,
		accepted:      g.accepted,
		rejected:      g.rejected,
		evicted:       g.evicted,
		invalidations: g.invalidations,
		history:       make([]historyEntry, len(g.history)),
	}
	copy(state.history, g.history)
	return state
}

func resolvePixelFromView(view gateView, p Pixel) (ResolvedPixel, error) {
	if p.X < 0 || p.X >= view.cfg.Width || p.Y < 0 || p.Y >= view.cfg.Height {
		return ResolvedPixel{}, ErrPixelOutOfRange
	}
	if len(view.history) == 0 {
		return ResolvedPixel{}, ErrNoHistory
	}

	latest := view.history[len(view.history)-1]
	current, ok := latest.samples[p]
	if !ok {
		return ResolvedPixel{}, ErrPixelNotCovered
	}

	resolved := ResolvedPixel{
		Pixel:         p,
		Color:         current.Color,
		Current:       current.Color,
		RejectReason:  RejectNoHistory,
		HistoryFrames: len(view.history),
	}

	if math.Hypot(current.Motion.X, current.Motion.Y) > view.cfg.MaxReprojectionError {
		resolved.RejectReason = RejectReprojection
		return resolved, nil
	}

	reprojectedX := math.Round(float64(p.X) - current.Motion.X)
	reprojectedY := math.Round(float64(p.Y) - current.Motion.Y)
	if reprojectedX < 0 || reprojectedX >= float64(view.cfg.Width) ||
		reprojectedY < 0 || reprojectedY >= float64(view.cfg.Height) {
		resolved.RejectReason = RejectDisocclusion
		return resolved, nil
	}
	historyPixel := Pixel{X: int(reprojectedX), Y: int(reprojectedY)}

	var historySample SurfaceSample
	found := false
	for i := len(view.history) - 2; i >= 0; i-- {
		if sample, exists := view.history[i].samples[historyPixel]; exists {
			historySample = sample
			found = true
			break
		}
	}
	if !found {
		return resolved, nil
	}

	if !depthWithinTolerance(current.Depth, historySample.Depth, view.cfg.DepthTolerance) ||
		!normalsWithinTolerance(current.Normal, historySample.Normal, view.cfg.NormalTolerance) {
		resolved.RejectReason = RejectDisocclusion
		return resolved, nil
	}

	minimum, maximum := neighborhoodColorInterval(latest.samples, p, view.cfg.ClampMargin)
	clampedHistory, changed := clampColor(historySample.Color, minimum, maximum)
	resolved.History = clampedHistory
	resolved.Clamped = changed

	historyWeight := float64(len(view.history)) / float64(len(view.history)+1)
	if historyWeight > 0.95 {
		historyWeight = 0.95
	}
	resolved.Weight = historyWeight
	resolved.Color = Color{
		R: clampedHistory.R*historyWeight + current.Color.R*(1-historyWeight),
		G: clampedHistory.G*historyWeight + current.Color.G*(1-historyWeight),
		B: clampedHistory.B*historyWeight + current.Color.B*(1-historyWeight),
	}
	resolved.HistoryUsed = true
	resolved.RejectReason = RejectNone
	return resolved, nil
}

func depthWithinTolerance(current, history, tolerance float64) bool {
	denominator := math.Max(math.Abs(current), math.Abs(history))
	if denominator == 0 {
		return true
	}
	return math.Abs(current-history)/denominator <= tolerance
}

func normalsWithinTolerance(current, history Vec3, tolerance float64) bool {
	currentLength := math.Hypot(math.Hypot(current.X, current.Y), current.Z)
	historyLength := math.Hypot(math.Hypot(history.X, history.Y), history.Z)
	if currentLength == 0 || historyLength == 0 {
		return false
	}
	dot := (current.X*history.X + current.Y*history.Y + current.Z*history.Z) /
		(currentLength * historyLength)
	return dot >= tolerance
}

func neighborhoodColorInterval(samples map[Pixel]SurfaceSample, p Pixel, margin float64) (Color, Color) {
	minimum := Color{R: math.Inf(1), G: math.Inf(1), B: math.Inf(1)}
	maximum := Color{R: math.Inf(-1), G: math.Inf(-1), B: math.Inf(-1)}
	for y := p.Y - 1; y <= p.Y+1; y++ {
		for x := p.X - 1; x <= p.X+1; x++ {
			sample, ok := samples[Pixel{X: x, Y: y}]
			if !ok {
				continue
			}
			minimum.R = math.Min(minimum.R, sample.Color.R)
			minimum.G = math.Min(minimum.G, sample.Color.G)
			minimum.B = math.Min(minimum.B, sample.Color.B)
			maximum.R = math.Max(maximum.R, sample.Color.R)
			maximum.G = math.Max(maximum.G, sample.Color.G)
			maximum.B = math.Max(maximum.B, sample.Color.B)
		}
	}
	return Color{
			R: minimum.R - margin,
			G: minimum.G - margin,
			B: minimum.B - margin,
		}, Color{
			R: maximum.R + margin,
			G: maximum.G + margin,
			B: maximum.B + margin,
		}
}

func clampColor(color, minimum, maximum Color) (Color, bool) {
	clamped := Color{
		R: clampChannel(color.R, minimum.R, maximum.R),
		G: clampChannel(color.G, minimum.G, maximum.G),
		B: clampChannel(color.B, minimum.B, maximum.B),
	}
	changed := clamped.R != color.R || clamped.G != color.G || clamped.B != color.B
	return clamped, changed
}

func clampChannel(value, minimum, maximum float64) float64 {
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

type snapshotWriter struct {
	bytes.Buffer
}

func (w *snapshotWriter) u32(value uint32) {
	var data [4]byte
	binary.BigEndian.PutUint32(data[:], value)
	w.Write(data[:])
}

func (w *snapshotWriter) u64(value uint64) {
	var data [8]byte
	binary.BigEndian.PutUint64(data[:], value)
	w.Write(data[:])
}

func (w *snapshotWriter) i64(value int64) {
	w.u64(uint64(value))
}

func (w *snapshotWriter) f64(value float64) {
	w.u64(math.Float64bits(value))
}

type snapshotReader struct {
	data []byte
	off  int
}

func (r *snapshotReader) remaining() int {
	return len(r.data) - r.off
}

func (r *snapshotReader) u32() (uint32, error) {
	if r.remaining() < 4 {
		return 0, ErrBadSnapshot
	}
	value := binary.BigEndian.Uint32(r.data[r.off : r.off+4])
	r.off += 4
	return value, nil
}

func (r *snapshotReader) u64() (uint64, error) {
	if r.remaining() < 8 {
		return 0, ErrBadSnapshot
	}
	value := binary.BigEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return value, nil
}

func (r *snapshotReader) i64() (int64, error) {
	value, err := r.u64()
	return int64(value), err
}

func (r *snapshotReader) f64() (float64, error) {
	value, err := r.u64()
	return math.Float64frombits(value), err
}

func encodeSnapshotPayload(state gateState) []byte {
	var writer snapshotWriter
	writer.u64(uint64(state.cfg.Width))
	writer.u64(uint64(state.cfg.Height))
	writer.u32(uint32(state.cfg.HistoryLimit))
	writer.u32(uint32(state.cfg.JitterPhases))
	writer.f64(state.cfg.DepthTolerance)
	writer.f64(state.cfg.NormalTolerance)
	writer.f64(state.cfg.MaxReprojectionError)
	writer.f64(state.cfg.ClampMargin)
	writer.u64(state.generation)
	writer.u64(state.lastFrame)
	writer.u64(state.accepted)
	writer.u64(state.rejected)
	writer.u64(state.evicted)
	writer.u64(state.invalidations)
	writer.u32(uint32(len(state.history)))

	for _, entry := range state.history {
		writer.u64(entry.frame)
		writer.u64(entry.generation)
		writer.f64(entry.jitter.X)
		writer.f64(entry.jitter.Y)
		ordered := orderedSamples(entry.samples)
		writer.u32(uint32(len(ordered)))
		for _, sample := range ordered {
			writer.i64(int64(sample.Pixel.X))
			writer.i64(int64(sample.Pixel.Y))
			writer.f64(sample.Color.R)
			writer.f64(sample.Color.G)
			writer.f64(sample.Color.B)
			writer.f64(sample.Depth)
			writer.f64(sample.Normal.X)
			writer.f64(sample.Normal.Y)
			writer.f64(sample.Normal.Z)
			writer.f64(sample.Motion.X)
			writer.f64(sample.Motion.Y)
		}
	}
	return writer.Bytes()
}

func decodeSnapshotPayload(payload []byte) (gateState, error) {
	reader := snapshotReader{data: payload}
	widthValue, err := reader.u64()
	if err != nil {
		return gateState{}, err
	}
	heightValue, err := reader.u64()
	if err != nil {
		return gateState{}, err
	}
	maxInt := uint64(^uint(0) >> 1)
	if widthValue > maxInt || heightValue > maxInt {
		return gateState{}, ErrBadSnapshot
	}

	historyLimit, err := reader.u32()
	if err != nil {
		return gateState{}, err
	}
	jitterPhases, err := reader.u32()
	if err != nil {
		return gateState{}, err
	}
	depthTolerance, err := reader.f64()
	if err != nil {
		return gateState{}, err
	}
	normalTolerance, err := reader.f64()
	if err != nil {
		return gateState{}, err
	}
	maxReprojectionError, err := reader.f64()
	if err != nil {
		return gateState{}, err
	}
	clampMargin, err := reader.f64()
	if err != nil {
		return gateState{}, err
	}

	state := gateState{cfg: TaaConfig{
		Width:                int(widthValue),
		Height:               int(heightValue),
		HistoryLimit:         int(historyLimit),
		JitterPhases:         int(jitterPhases),
		DepthTolerance:       depthTolerance,
		NormalTolerance:      normalTolerance,
		MaxReprojectionError: maxReprojectionError,
		ClampMargin:          clampMargin,
	}}
	if state.generation, err = reader.u64(); err != nil {
		return gateState{}, err
	}
	if state.lastFrame, err = reader.u64(); err != nil {
		return gateState{}, err
	}
	if state.accepted, err = reader.u64(); err != nil {
		return gateState{}, err
	}
	if state.rejected, err = reader.u64(); err != nil {
		return gateState{}, err
	}
	if state.evicted, err = reader.u64(); err != nil {
		return gateState{}, err
	}
	if state.invalidations, err = reader.u64(); err != nil {
		return gateState{}, err
	}
	historyCount, err := reader.u32()
	if err != nil {
		return gateState{}, err
	}
	if historyCount > MaxHistoryFrames {
		return gateState{}, ErrBadSnapshot
	}

	state.history = make([]historyEntry, 0, int(historyCount))
	for i := uint32(0); i < historyCount; i++ {
		var entry historyEntry
		if entry.frame, err = reader.u64(); err != nil {
			return gateState{}, err
		}
		if entry.generation, err = reader.u64(); err != nil {
			return gateState{}, err
		}
		if entry.jitter.X, err = reader.f64(); err != nil {
			return gateState{}, err
		}
		if entry.jitter.Y, err = reader.f64(); err != nil {
			return gateState{}, err
		}
		sampleCount, err := reader.u32()
		if err != nil {
			return gateState{}, err
		}
		if sampleCount > uint32(reader.remaining()/snapshotSampleBytes) {
			return gateState{}, ErrBadSnapshot
		}
		entry.samples = make(map[Pixel]SurfaceSample, int(sampleCount))
		for j := uint32(0); j < sampleCount; j++ {
			x, err := reader.i64()
			if err != nil {
				return gateState{}, err
			}
			y, err := reader.i64()
			if err != nil {
				return gateState{}, err
			}
			pixel := Pixel{X: int(x), Y: int(y)}
			var sample SurfaceSample
			sample.Pixel = pixel
			if sample.Color.R, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Color.G, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Color.B, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Depth, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Normal.X, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Normal.Y, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Normal.Z, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Motion.X, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if sample.Motion.Y, err = reader.f64(); err != nil {
				return gateState{}, err
			}
			if _, duplicate := entry.samples[pixel]; duplicate {
				return gateState{}, ErrBadSnapshot
			}
			entry.samples[pixel] = sample
		}
		state.history = append(state.history, entry)
	}
	if reader.remaining() != 0 {
		return gateState{}, ErrBadSnapshot
	}
	return state, nil
}

func validateRestoredState(state gateState) error {
	cfg := state.cfg
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return ErrBadSnapshot
	}
	if cfg.HistoryLimit < 1 || cfg.HistoryLimit > MaxHistoryFrames {
		return ErrBadSnapshot
	}
	if cfg.JitterPhases < 1 || cfg.JitterPhases > MaxJitterPhases {
		return ErrBadSnapshot
	}
	if !finiteNumber(cfg.DepthTolerance) || cfg.DepthTolerance <= 0 ||
		!finiteNumber(cfg.NormalTolerance) || cfg.NormalTolerance <= 0 ||
		!finiteNumber(cfg.MaxReprojectionError) || cfg.MaxReprojectionError <= 0 ||
		!finiteNumber(cfg.ClampMargin) || cfg.ClampMargin < 0 {
		return ErrBadSnapshot
	}
	if state.generation != state.accepted || state.evicted > state.accepted {
		return ErrBadSnapshot
	}
	if state.accepted == 0 {
		if state.lastFrame != 0 || state.evicted != 0 || len(state.history) != 0 {
			return ErrBadSnapshot
		}
		return nil
	}
	if state.lastFrame == 0 || len(state.history) > cfg.HistoryLimit || len(state.history) > int(state.accepted) {
		return ErrBadSnapshot
	}
	if len(state.history) == 0 {
		if state.invalidations == 0 {
			return ErrBadSnapshot
		}
		return nil
	}
	if state.invalidations == 0 {
		expected := state.accepted
		if expected > uint64(cfg.HistoryLimit) {
			expected = uint64(cfg.HistoryLimit)
		}
		if uint64(len(state.history)) != expected {
			return ErrBadSnapshot
		}
	}

	last := state.history[len(state.history)-1]
	if last.frame != state.lastFrame || last.generation != state.generation {
		return ErrBadSnapshot
	}
	firstGeneration := state.generation - uint64(len(state.history)) + 1
	if state.history[0].generation != firstGeneration {
		return ErrBadSnapshot
	}
	for i, entry := range state.history {
		if entry.frame == 0 || entry.generation == 0 || len(entry.samples) == 0 {
			return ErrBadSnapshot
		}
		if i > 0 {
			previous := state.history[i-1]
			if entry.frame <= previous.frame || entry.generation != previous.generation+1 {
				return ErrBadSnapshot
			}
		}
		if jitterForGeneration(entry.generation, cfg.JitterPhases) != entry.jitter {
			return ErrBadSnapshot
		}
		for pixel, sample := range entry.samples {
			if pixel.X < 0 || pixel.X >= cfg.Width || pixel.Y < 0 || pixel.Y >= cfg.Height {
				return ErrBadSnapshot
			}
			if sample.Pixel != pixel || !validSurfaceSample(sample) {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}
