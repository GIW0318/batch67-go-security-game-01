package task

import (
	"errors"
	"math"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-render-21"
)

func defaultConfig() impl.TaaConfig {
	return impl.TaaConfig{
		Width:                8,
		Height:               8,
		HistoryLimit:         16,
		JitterPhases:         16,
		DepthTolerance:       0.02,
		NormalTolerance:      0.1,
		MaxReprojectionError: 4,
		ClampMargin:          0,
	}
}

func newGate(cfg impl.TaaConfig) *impl.TaaHistoryGate {
	return impl.NewTaaHistoryGate(cfg)
}

func solidSample(p impl.Pixel, color float64) impl.SurfaceSample {
	return impl.SurfaceSample{
		Pixel:  p,
		Color:  impl.Color{R: color, G: color, B: color},
		Depth:  1,
		Normal: impl.Vec3{Z: 1},
		Motion: impl.Vec2{},
	}
}

func approx(got, want float64) bool {
	return math.Abs(got-want) <= 1e-9
}

func colorApprox(got, want impl.Color) bool {
	return approx(got.R, want.R) && approx(got.G, want.G) && approx(got.B, want.B)
}

func gray(v float64) impl.Color {
	return impl.Color{R: v, G: v, B: v}
}

func mustSubmit(t *testing.T, g *impl.TaaHistoryGate, frame uint64, samples []impl.SurfaceSample) impl.FrameReceipt {
	t.Helper()
	receipt, err := g.SubmitFrame(impl.FrameSubmission{Frame: frame, Samples: samples})
	if err != nil {
		t.Fatalf("SubmitFrame(frame=%d, samples=%d) failed: %v", frame, len(samples), err)
	}
	return receipt
}

func mustSnapshot(t *testing.T, g *impl.TaaHistoryGate) []byte {
	t.Helper()
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	return data
}

func mustResolveFrame(t *testing.T, g *impl.TaaHistoryGate) impl.FrameResolve {
	t.Helper()
	resolved, err := g.ResolveFrame()
	if err != nil {
		t.Fatalf("ResolveFrame() failed: %v", err)
	}
	return resolved
}

func mustResolvePixel(t *testing.T, g *impl.TaaHistoryGate, p impl.Pixel) impl.ResolvedPixel {
	t.Helper()
	resolved, err := g.ResolvePixel(p)
	if err != nil {
		t.Fatalf("ResolvePixel(%+v) failed: %v", p, err)
	}
	return resolved
}

// TestSubmitFrameCommitsReceiptAndGeneration covers the normal commit path:
// one frame becomes generation one and one retained history frame.
func TestSubmitFrameCommitsReceiptAndGeneration(t *testing.T) {
	g := newGate(defaultConfig())
	samples := []impl.SurfaceSample{
		solidSample(impl.Pixel{X: 1, Y: 1}, 0.25),
		solidSample(impl.Pixel{X: 2, Y: 1}, 0.75),
	}
	receipt := mustSubmit(t, g, 7, samples)

	if receipt.Frame != 7 || receipt.Generation != 1 || receipt.Samples != 2 || receipt.HistoryLength != 1 || receipt.Evicted {
		t.Fatalf("receipt = %+v, want frame 7 generation 1 samples 2 history 1 without eviction", receipt)
	}
	if !approx(receipt.Jitter.X, 0) || !approx(receipt.Jitter.Y, -1.0/6.0) {
		t.Fatalf("jitter = %+v, want phase 1 offset (0, -1/6)", receipt.Jitter)
	}
	if g.Generation() != 1 || g.HistoryLength() != 1 {
		t.Fatalf("generation/history = %d/%d, want 1/1", g.Generation(), g.HistoryLength())
	}
	if stats := g.Stats(); stats.Accepted != 1 || stats.Rejected != 0 || stats.HistoryLength != 1 {
		t.Fatalf("stats = %+v, want one accepted and one retained frame", stats)
	}
	frame, err := g.LookupFrame(7)
	if err != nil {
		t.Fatalf("LookupFrame(7) failed: %v", err)
	}
	if frame.Generation != 1 || frame.Samples != 2 {
		t.Fatalf("lookup = %+v, want generation 1 with two samples", frame)
	}
	if history := g.History(); len(history) != 1 || history[0].Frame != 7 {
		t.Fatalf("history = %+v, want one entry for frame 7", history)
	}
}

// TestJitterSequenceIsDeterministicHalton covers the deterministic jitter
// sequence: frame gaps consume exactly one generation and one phase.
func TestJitterSequenceIsDeterministicHalton(t *testing.T) {
	g := newGate(defaultConfig())
	frames := []uint64{1, 5, 99}
	want := []impl.JitterOffset{
		{X: 0, Y: -1.0 / 6.0},
		{X: -0.25, Y: 1.0 / 6.0},
		{X: 0.25, Y: -7.0 / 18.0},
	}
	for i, frame := range frames {
		receipt := mustSubmit(t, g, frame, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)})
		if receipt.Generation != uint64(i+1) {
			t.Fatalf("receipt[%d].Generation = %d, want %d", i, receipt.Generation, i+1)
		}
		if !approx(receipt.Jitter.X, want[i].X) || !approx(receipt.Jitter.Y, want[i].Y) {
			t.Fatalf("receipt[%d].Jitter = %+v, want %+v", i, receipt.Jitter, want[i])
		}
	}
	sequence := g.JitterSequence()
	if len(sequence) != 16 {
		t.Fatalf("JitterSequence length = %d, want 16", len(sequence))
	}
	for i := range want {
		if !approx(sequence[i].X, want[i].X) || !approx(sequence[i].Y, want[i].Y) {
			t.Fatalf("JitterSequence[%d] = %+v, want %+v", i, sequence[i], want[i])
		}
	}
}

// TestJitterSequenceWrapsAtPhaseCount covers the jitter period boundary.
func TestJitterSequenceWrapsAtPhaseCount(t *testing.T) {
	cfg := defaultConfig()
	cfg.JitterPhases = 4
	g := newGate(cfg)
	receipts := make([]impl.FrameReceipt, 0, 5)
	for frame := uint64(1); frame <= 5; frame++ {
		receipts = append(receipts, mustSubmit(t, g, frame, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)}))
	}
	if !approx(receipts[4].Jitter.X, receipts[0].Jitter.X) || !approx(receipts[4].Jitter.Y, receipts[0].Jitter.Y) {
		t.Fatalf("phase 5 jitter = %+v, want wrap to %+v", receipts[4].Jitter, receipts[0].Jitter)
	}
	if receipts[4].Generation != 5 {
		t.Fatalf("generation = %d, want 5", receipts[4].Generation)
	}
	if sequence := g.JitterSequence(); len(sequence) != 4 {
		t.Fatalf("JitterSequence length = %d, want 4", len(sequence))
	}
	if g.HistoryLength() != 5 {
		t.Fatalf("HistoryLength = %d, want 5", g.HistoryLength())
	}
}

// TestHistoryLengthSaturatesAtSixteen covers the hard history cap and eviction
// accounting.
func TestHistoryLengthSaturatesAtSixteen(t *testing.T) {
	g := newGate(defaultConfig())
	var receipts []impl.FrameReceipt
	for frame := uint64(1); frame <= 20; frame++ {
		receipts = append(receipts, mustSubmit(t, g, frame, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)}))
	}
	if g.HistoryLimit() != 16 || g.HistoryLength() != 16 || g.Generation() != 20 {
		t.Fatalf("limit/history/generation = %d/%d/%d, want 16/16/20", g.HistoryLimit(), g.HistoryLength(), g.Generation())
	}
	if stats := g.Stats(); stats.Accepted != 20 || stats.Evicted != 4 {
		t.Fatalf("stats = %+v, want 20 accepted and 4 evicted", stats)
	}
	if !receipts[16].Evicted || receipts[16].HistoryLength != 16 {
		t.Fatalf("receipt for frame 17 = %+v, want eviction at capacity", receipts[16])
	}
	if receipts[15].Evicted {
		t.Fatalf("receipt for frame 16 unexpectedly evicted: %+v", receipts[15])
	}
}

// TestHistoryEvictsOldestAndLookup covers ring order and lookup after
// eviction.
func TestHistoryEvictsOldestAndLookup(t *testing.T) {
	g := newGate(defaultConfig())
	for frame := uint64(1); frame <= 18; frame++ {
		mustSubmit(t, g, frame, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)})
	}
	history := g.History()
	if len(history) != 16 {
		t.Fatalf("History length = %d, want 16", len(history))
	}
	for i, frame := range history {
		wantFrame := uint64(i + 3)
		if frame.Frame != wantFrame || frame.Generation != wantFrame || frame.Samples != 1 {
			t.Fatalf("history[%d] = %+v, want frame/generation %d with one sample", i, frame, wantFrame)
		}
	}
	if _, err := g.LookupFrame(2); !errors.Is(err, impl.ErrFrameNotFound) {
		t.Fatalf("LookupFrame(2) error = %v, want ErrFrameNotFound", err)
	}
	if frame, err := g.LookupFrame(18); err != nil || frame.Frame != 18 {
		t.Fatalf("LookupFrame(18) = %+v, %v, want frame 18", frame, err)
	}
	if _, err := g.LookupFrame(19); !errors.Is(err, impl.ErrFrameNotFound) {
		t.Fatalf("LookupFrame(19) error = %v, want ErrFrameNotFound", err)
	}
}

// TestResolveFirstFrameUsesCurrentOnly covers the no-history resolve path.
func TestResolveFirstFrameUsesCurrentOnly(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{
		solidSample(impl.Pixel{X: 0, Y: 0}, 0.2),
		solidSample(impl.Pixel{X: 1, Y: 0}, 0.6),
	})
	resolved := mustResolveFrame(t, g)
	if resolved.Frame != 1 || resolved.Pixels != 2 || resolved.HistoryUsed != 0 || resolved.HistoryLength != 1 {
		t.Fatalf("resolve = %+v, want frame 1 with two pixels and no history use", resolved)
	}
	if resolved.MissingHistory != 2 || resolved.Disoccluded != 0 || resolved.ReprojectionRejected != 0 || resolved.Clamped != 0 {
		t.Fatalf("resolve counters = %+v, want two missing history pixels", resolved)
	}
	if !colorApprox(resolved.MeanColor, gray(0.4)) {
		t.Fatalf("mean color = %+v, want 0.4 gray", resolved.MeanColor)
	}
	pixel := mustResolvePixel(t, g, impl.Pixel{X: 0, Y: 0})
	if pixel.HistoryUsed || pixel.Weight != 0 || pixel.RejectReason != impl.RejectNoHistory || pixel.HistoryFrames != 1 {
		t.Fatalf("pixel resolve = %+v, want current color with no history", pixel)
	}
	if !colorApprox(pixel.Color, gray(0.2)) || !colorApprox(pixel.Current, gray(0.2)) {
		t.Fatalf("pixel colors = %+v, want current color 0.2", pixel)
	}
}

// TestResolveBlendsClampedHistory covers the normal reprojection and blend
// path with a history color inside the neighborhood interval.
func TestResolveBlendsClampedHistory(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})
	mustSubmit(t, g, 2, []impl.SurfaceSample{
		solidSample(impl.Pixel{X: 0, Y: 1}, 0.1),
		solidSample(impl.Pixel{X: 1, Y: 1}, 0.6),
		solidSample(impl.Pixel{X: 2, Y: 1}, 0.9),
	})
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 1, Y: 1})
	if !resolved.HistoryUsed || resolved.Clamped || resolved.RejectReason != impl.RejectNone {
		t.Fatalf("pixel resolve = %+v, want accepted unclamped history", resolved)
	}
	if !approx(resolved.Weight, 2.0/3.0) || !colorApprox(resolved.History, gray(0.2)) {
		t.Fatalf("weight/history = %v/%+v, want 2/3 and 0.2", resolved.Weight, resolved.History)
	}
	if !colorApprox(resolved.Color, gray(1.0/3.0)) {
		t.Fatalf("blended color = %+v, want 1/3 gray", resolved.Color)
	}
	frame := mustResolveFrame(t, g)
	if frame.HistoryUsed != 1 || frame.MissingHistory != 2 || frame.Pixels != 3 {
		t.Fatalf("frame resolve = %+v, want one history pixel and two missing", frame)
	}
	if !colorApprox(frame.MeanColor, gray((0.1+0.9+1.0/3.0)/3.0)) {
		t.Fatalf("mean color = %+v, want blended mean", frame.MeanColor)
	}
}

// TestResolveDepthMismatchRejectsHistory covers disocclusion by depth.
func TestResolveDepthMismatchRejectsHistory(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})
	moved := solidSample(impl.Pixel{X: 1, Y: 1}, 0.6)
	moved.Depth = 1.5
	mustSubmit(t, g, 2, []impl.SurfaceSample{moved})
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 1, Y: 1})
	if resolved.HistoryUsed || resolved.RejectReason != impl.RejectDisocclusion {
		t.Fatalf("pixel resolve = %+v, want depth disocclusion", resolved)
	}
	if !colorApprox(resolved.Color, gray(0.6)) {
		t.Fatalf("color = %+v, want current 0.6", resolved.Color)
	}
	if frame := mustResolveFrame(t, g); frame.Disoccluded != 1 || frame.HistoryUsed != 0 {
		t.Fatalf("frame resolve = %+v, want one disoccluded pixel", frame)
	}
}

// TestResolveNormalMismatchRejectsHistory covers disocclusion by normal.
func TestResolveNormalMismatchRejectsHistory(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})
	turned := solidSample(impl.Pixel{X: 1, Y: 1}, 0.6)
	turned.Normal = impl.Vec3{X: 1}
	mustSubmit(t, g, 2, []impl.SurfaceSample{turned})
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 1, Y: 1})
	if resolved.HistoryUsed || resolved.RejectReason != impl.RejectDisocclusion {
		t.Fatalf("pixel resolve = %+v, want normal disocclusion", resolved)
	}
	if frame := mustResolveFrame(t, g); frame.Disoccluded != 1 {
		t.Fatalf("frame resolve = %+v, want one disoccluded pixel", frame)
	}
}

// TestResolveMotionBeyondThresholdRejects covers the reprojection error
// threshold.
func TestResolveMotionBeyondThresholdRejects(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 4, Y: 4}, 0.2)})
	fast := solidSample(impl.Pixel{X: 4, Y: 4}, 0.6)
	fast.Motion = impl.Vec2{X: 5, Y: 0}
	mustSubmit(t, g, 2, []impl.SurfaceSample{fast})
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 4, Y: 4})
	if resolved.HistoryUsed || resolved.RejectReason != impl.RejectReprojection {
		t.Fatalf("pixel resolve = %+v, want reprojection rejection", resolved)
	}
	if frame := mustResolveFrame(t, g); frame.ReprojectionRejected != 1 {
		t.Fatalf("frame resolve = %+v, want one reprojection rejection", frame)
	}
}

// TestResolveOffscreenReprojectionRejects covers a reprojected position that
// leaves the frame.
func TestResolveOffscreenReprojectionRejects(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 0, Y: 0}, 0.2)})
	edge := solidSample(impl.Pixel{X: 0, Y: 0}, 0.6)
	edge.Motion = impl.Vec2{X: 2, Y: 0}
	mustSubmit(t, g, 2, []impl.SurfaceSample{edge})
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 0, Y: 0})
	if resolved.HistoryUsed || resolved.RejectReason != impl.RejectDisocclusion {
		t.Fatalf("pixel resolve = %+v, want offscreen disocclusion", resolved)
	}
}

// TestResolveMissingHistorySampleRejects covers an older frame that does not
// cover the reprojected position.
func TestResolveMissingHistorySampleRejects(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 5, Y: 5}, 0.2)})
	mustSubmit(t, g, 2, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.6)})
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 1, Y: 1})
	if resolved.HistoryUsed || resolved.RejectReason != impl.RejectNoHistory {
		t.Fatalf("pixel resolve = %+v, want missing history", resolved)
	}
	if frame := mustResolveFrame(t, g); frame.MissingHistory != 1 {
		t.Fatalf("frame resolve = %+v, want one missing history pixel", frame)
	}
}

// TestResolveColorClampAndMargin covers neighborhood color clamping and the
// clamp margin escape.
func TestResolveColorClampAndMargin(t *testing.T) {
	cases := []struct {
		name       string
		margin     float64
		history    float64
		wantClamp  bool
		wantHist   float64
		wantOutput float64
	}{
		{
			name:       "clamped to neighborhood",
			margin:     0,
			history:    0.9,
			wantClamp:  true,
			wantHist:   0.3,
			wantOutput: 0.3*2.0/3.0 + 0.2/3.0,
		},
		{
			name:       "margin keeps nearby color",
			margin:     0.5,
			history:    0.7,
			wantClamp:  false,
			wantHist:   0.7,
			wantOutput: 0.7*2.0/3.0 + 0.2/3.0,
		},
	}
	for _, tt := range cases {
		cfg := defaultConfig()
		cfg.ClampMargin = tt.margin
		g := newGate(cfg)
		mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, tt.history)})
		mustSubmit(t, g, 2, []impl.SurfaceSample{
			solidSample(impl.Pixel{X: 0, Y: 1}, 0.0),
			solidSample(impl.Pixel{X: 1, Y: 1}, 0.2),
			solidSample(impl.Pixel{X: 2, Y: 1}, 0.3),
		})
		resolved := mustResolvePixel(t, g, impl.Pixel{X: 1, Y: 1})
		if !resolved.HistoryUsed {
			t.Fatalf("%s: history was rejected: %+v", tt.name, resolved)
		}
		if resolved.Clamped != tt.wantClamp {
			t.Fatalf("%s: Clamped = %v, want %v (%+v)", tt.name, resolved.Clamped, tt.wantClamp, resolved)
		}
		if !approx(resolved.History.R, tt.wantHist) {
			t.Fatalf("%s: history color = %+v, want %v", tt.name, resolved.History, tt.wantHist)
		}
		if !approx(resolved.Color.R, tt.wantOutput) {
			t.Fatalf("%s: output color = %+v, want %v", tt.name, resolved.Color, tt.wantOutput)
		}
	}
}

// TestSubmitZeroFrameRejected covers the frame-zero rejection path.
func TestSubmitZeroFrameRejected(t *testing.T) {
	g := newGate(defaultConfig())
	_, err := g.SubmitFrame(impl.FrameSubmission{
		Frame:   0,
		Samples: []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)},
	})
	if !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("SubmitFrame(frame=0) error = %v, want ErrInvalidFrame", err)
	}
	if g.Generation() != 0 || g.HistoryLength() != 0 {
		t.Fatalf("generation/history = %d/%d, want 0/0", g.Generation(), g.HistoryLength())
	}
	if stats := g.Stats(); stats.Rejected != 1 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, want one rejected submission", stats)
	}
}

// TestSubmitDuplicateFrameRejected covers the duplicate frame watermark.
func TestSubmitDuplicateFrameRejected(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)})
	_, err := g.SubmitFrame(impl.FrameSubmission{
		Frame:   1,
		Samples: []impl.SurfaceSample{solidSample(impl.Pixel{X: 2, Y: 2}, 0.5)},
	})
	if !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("duplicate frame error = %v, want ErrFrameOrder", err)
	}
	if g.Generation() != 1 || g.HistoryLength() != 1 {
		t.Fatalf("generation/history = %d/%d, want 1/1", g.Generation(), g.HistoryLength())
	}
	if stats := g.Stats(); stats.Accepted != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one accepted and one rejected", stats)
	}
}

// TestSubmitStaleFrameRejected covers a frame number below the watermark.
func TestSubmitStaleFrameRejected(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 5, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)})
	_, err := g.SubmitFrame(impl.FrameSubmission{
		Frame:   4,
		Samples: []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)},
	})
	if !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("stale frame error = %v, want ErrFrameOrder", err)
	}
	if g.HistoryLength() != 1 || g.Generation() != 1 {
		t.Fatalf("generation/history = %d/%d, want 1/1", g.Generation(), g.HistoryLength())
	}
}

// TestSubmitEmptySamplesRejected covers the empty submission boundary.
func TestSubmitEmptySamplesRejected(t *testing.T) {
	g := newGate(defaultConfig())
	_, err := g.SubmitFrame(impl.FrameSubmission{Frame: 1})
	if !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("empty submission error = %v, want ErrInvalidFrame", err)
	}
	if g.Generation() != 0 || g.HistoryLength() != 0 || len(g.History()) != 0 {
		t.Fatalf("gate changed on empty submission: generation=%d history=%d", g.Generation(), g.HistoryLength())
	}
}

// TestSubmitPixelOutOfRangeRejected covers every out-of-bounds direction.
func TestSubmitPixelOutOfRangeRejected(t *testing.T) {
	g := newGate(defaultConfig())
	pixels := []impl.Pixel{{X: -1, Y: 0}, {X: 8, Y: 0}, {X: 0, Y: 8}, {X: 0, Y: -1}}
	for _, p := range pixels {
		_, err := g.SubmitFrame(impl.FrameSubmission{
			Frame:   1,
			Samples: []impl.SurfaceSample{solidSample(p, 0.5)},
		})
		if !errors.Is(err, impl.ErrPixelOutOfRange) {
			t.Fatalf("SubmitFrame(pixel=%+v) error = %v, want ErrPixelOutOfRange", p, err)
		}
	}
	if g.Generation() != 0 || g.HistoryLength() != 0 {
		t.Fatalf("gate changed on rejected submissions: generation=%d history=%d", g.Generation(), g.HistoryLength())
	}
}

// TestSubmitDuplicatePixelRejected covers duplicate pixels inside one frame.
func TestSubmitDuplicatePixelRejected(t *testing.T) {
	g := newGate(defaultConfig())
	_, err := g.SubmitFrame(impl.FrameSubmission{
		Frame: 1,
		Samples: []impl.SurfaceSample{
			solidSample(impl.Pixel{X: 1, Y: 1}, 0.5),
			solidSample(impl.Pixel{X: 1, Y: 1}, 0.6),
		},
	})
	if !errors.Is(err, impl.ErrDuplicatePixel) {
		t.Fatalf("duplicate pixel error = %v, want ErrDuplicatePixel", err)
	}
	if g.Generation() != 0 || g.HistoryLength() != 0 {
		t.Fatalf("gate changed on duplicate pixel: generation=%d history=%d", g.Generation(), g.HistoryLength())
	}
}

// TestSubmitNonFiniteSampleRejected covers non-finite and degenerate surface
// attributes.
func TestSubmitNonFiniteSampleRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*impl.SurfaceSample)
	}{
		{name: "nan color", mutate: func(s *impl.SurfaceSample) { s.Color.R = math.NaN() }},
		{name: "infinite depth", mutate: func(s *impl.SurfaceSample) { s.Depth = math.Inf(1) }},
		{name: "zero normal", mutate: func(s *impl.SurfaceSample) { s.Normal = impl.Vec3{} }},
		{name: "nan motion", mutate: func(s *impl.SurfaceSample) { s.Motion.X = math.NaN() }},
		{name: "negative depth", mutate: func(s *impl.SurfaceSample) { s.Depth = -1 }},
	}
	for _, tt := range cases {
		g := newGate(defaultConfig())
		sample := solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)
		tt.mutate(&sample)
		_, err := g.SubmitFrame(impl.FrameSubmission{
			Frame:   1,
			Samples: []impl.SurfaceSample{sample},
		})
		if !errors.Is(err, impl.ErrInvalidSample) {
			t.Fatalf("%s: SubmitFrame error = %v, want ErrInvalidSample", tt.name, err)
		}
		if g.Generation() != 0 || g.HistoryLength() != 0 {
			t.Fatalf("%s: gate changed on invalid sample: generation=%d history=%d", tt.name, g.Generation(), g.HistoryLength())
		}
	}
}

// TestConfigClampsHistoryLimitAndJitterPhases covers configuration
// normalization, including the 16-frame history ceiling.
func TestConfigClampsHistoryLimitAndJitterPhases(t *testing.T) {
	g := newGate(impl.TaaConfig{
		Width:                0,
		Height:               0,
		HistoryLimit:         99,
		JitterPhases:         99,
		DepthTolerance:       0,
		NormalTolerance:      0,
		MaxReprojectionError: 0,
		ClampMargin:          -1,
	})
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 0, Y: 0}, 0.5)})
	cfg := g.Config()
	if cfg.Width != 128 || cfg.Height != 128 {
		t.Fatalf("size = %dx%d, want 128x128 defaults", cfg.Width, cfg.Height)
	}
	if cfg.HistoryLimit != 16 || cfg.JitterPhases != 32 {
		t.Fatalf("history/jitter limits = %d/%d, want 16/32", cfg.HistoryLimit, cfg.JitterPhases)
	}
	if !approx(cfg.DepthTolerance, 0.02) || !approx(cfg.NormalTolerance, 0.1) ||
		!approx(cfg.MaxReprojectionError, 4) || !approx(cfg.ClampMargin, 0) {
		t.Fatalf("tolerances = %+v, want defaults 0.02/0.1/4/0", cfg)
	}
	if g.HistoryLimit() != 16 || g.JitterPhases() != 32 {
		t.Fatalf("getters = %d/%d, want 16/32", g.HistoryLimit(), g.JitterPhases())
	}
}

// TestHistoryLimitOneHasNoUsableHistory covers a ring that retains only the
// latest frame.
func TestHistoryLimitOneHasNoUsableHistory(t *testing.T) {
	cfg := defaultConfig()
	cfg.HistoryLimit = 1
	g := newGate(cfg)
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})
	mustSubmit(t, g, 2, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.6)})
	if g.HistoryLength() != 1 {
		t.Fatalf("HistoryLength = %d, want 1", g.HistoryLength())
	}
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 1, Y: 1})
	if resolved.HistoryUsed || resolved.RejectReason != impl.RejectNoHistory {
		t.Fatalf("pixel resolve = %+v, want no usable history", resolved)
	}
	if !colorApprox(resolved.Color, gray(0.6)) {
		t.Fatalf("color = %+v, want current 0.6", resolved.Color)
	}
	if _, err := g.LookupFrame(1); !errors.Is(err, impl.ErrFrameNotFound) {
		t.Fatalf("LookupFrame(1) error = %v, want ErrFrameNotFound", err)
	}
}

// TestResolvePixelBoundaryErrors covers out-of-range, uncovered and empty
// history errors.
func TestResolvePixelBoundaryErrors(t *testing.T) {
	g := newGate(defaultConfig())
	if _, err := g.ResolveFrame(); !errors.Is(err, impl.ErrNoHistory) {
		t.Fatalf("ResolveFrame() error = %v, want ErrNoHistory", err)
	}
	if _, err := g.ResolvePixel(impl.Pixel{X: 0, Y: 0}); !errors.Is(err, impl.ErrNoHistory) {
		t.Fatalf("ResolvePixel without history error = %v, want ErrNoHistory", err)
	}
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)})
	if _, err := g.ResolvePixel(impl.Pixel{X: -1, Y: 0}); !errors.Is(err, impl.ErrPixelOutOfRange) {
		t.Fatalf("negative pixel error = %v, want ErrPixelOutOfRange", err)
	}
	if _, err := g.ResolvePixel(impl.Pixel{X: 8, Y: 0}); !errors.Is(err, impl.ErrPixelOutOfRange) {
		t.Fatalf("pixel at width error = %v, want ErrPixelOutOfRange", err)
	}
	if _, err := g.ResolvePixel(impl.Pixel{X: 2, Y: 2}); !errors.Is(err, impl.ErrPixelNotCovered) {
		t.Fatalf("uncovered pixel error = %v, want ErrPixelNotCovered", err)
	}
	if _, err := g.ResolvePixel(impl.Pixel{X: 1, Y: 1}); err != nil {
		t.Fatalf("covered pixel error = %v, want nil", err)
	}
}

// TestInvalidateClearsHistoryKeepsGeneration covers a camera cut reset.
func TestInvalidateClearsHistoryKeepsGeneration(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})
	mustSubmit(t, g, 2, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.6)})
	if err := g.Invalidate(impl.ResetCameraCut); err != nil {
		t.Fatalf("Invalidate(camera cut) failed: %v", err)
	}
	if g.HistoryLength() != 0 || len(g.History()) != 0 {
		t.Fatalf("history after invalidate = %d, want empty", g.HistoryLength())
	}
	if g.Generation() != 2 {
		t.Fatalf("generation after invalidate = %d, want 2", g.Generation())
	}
	if stats := g.Stats(); stats.Invalidations != 1 || stats.Accepted != 2 {
		t.Fatalf("stats = %+v, want one invalidation and two accepted", stats)
	}
	if _, err := g.ResolveFrame(); !errors.Is(err, impl.ErrNoHistory) {
		t.Fatalf("ResolveFrame after invalidate error = %v, want ErrNoHistory", err)
	}
	receipt := mustSubmit(t, g, 3, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.4)})
	if receipt.Generation != 3 || receipt.HistoryLength != 1 {
		t.Fatalf("receipt after invalidate = %+v, want generation 3 with one history frame", receipt)
	}
}

// TestInvalidateRejectsUnknownReason covers the reset reason rejection path.
func TestInvalidateRejectsUnknownReason(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)})
	for _, reason := range []string{"resolution_change", "", "CAMERA_CUT"} {
		if err := g.Invalidate(reason); !errors.Is(err, impl.ErrInvalidResetReason) {
			t.Fatalf("Invalidate(%q) error = %v, want ErrInvalidResetReason", reason, err)
		}
	}
	if g.HistoryLength() != 1 || g.Generation() != 1 {
		t.Fatalf("generation/history = %d/%d, want 1/1", g.Generation(), g.HistoryLength())
	}
	if stats := g.Stats(); stats.Invalidations != 0 {
		t.Fatalf("Invalidations = %d, want 0", stats.Invalidations)
	}
}

// TestInvalidateKeepsFrameOrderWatermark covers the watermark and jitter
// continuation after a reset.
func TestInvalidateKeepsFrameOrderWatermark(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 5, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)})
	if err := g.Invalidate(impl.ResetHistoryReset); err != nil {
		t.Fatalf("Invalidate(history reset) failed: %v", err)
	}
	_, err := g.SubmitFrame(impl.FrameSubmission{
		Frame:   5,
		Samples: []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.5)},
	})
	if !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("submit at watermark error = %v, want ErrFrameOrder", err)
	}
	receipt := mustSubmit(t, g, 6, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.7)})
	if receipt.Generation != 2 || receipt.HistoryLength != 1 {
		t.Fatalf("receipt = %+v, want generation 2 with one history frame", receipt)
	}
	if !approx(receipt.Jitter.X, -0.25) || !approx(receipt.Jitter.Y, 1.0/6.0) {
		t.Fatalf("jitter after reset = %+v, want phase 2", receipt.Jitter)
	}
}

// TestSnapshotRoundTripRestoresState covers snapshot export and restore.
func TestSnapshotRoundTripRestoresState(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 0, Y: 0}, 0.1)})
	mustSubmit(t, g, 2, []impl.SurfaceSample{solidSample(impl.Pixel{X: 0, Y: 0}, 0.2)})
	mustSubmit(t, g, 3, []impl.SurfaceSample{solidSample(impl.Pixel{X: 0, Y: 0}, 0.3)})
	snapshot := mustSnapshot(t, g)
	mustSubmit(t, g, 4, []impl.SurfaceSample{solidSample(impl.Pixel{X: 0, Y: 0}, 0.4)})

	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if g.Generation() != 3 || g.HistoryLength() != 3 {
		t.Fatalf("generation/history = %d/%d, want 3/3", g.Generation(), g.HistoryLength())
	}
	if stats := g.Stats(); stats.Accepted != 3 || stats.Evicted != 0 {
		t.Fatalf("stats = %+v, want three accepted without eviction", stats)
	}
	if _, err := g.LookupFrame(4); !errors.Is(err, impl.ErrFrameNotFound) {
		t.Fatalf("LookupFrame(4) error = %v, want ErrFrameNotFound", err)
	}
	frame := mustResolveFrame(t, g)
	if frame.Frame != 3 || frame.Pixels != 1 {
		t.Fatalf("resolve after restore = %+v, want frame 3", frame)
	}
	resolved := mustResolvePixel(t, g, impl.Pixel{X: 0, Y: 0})
	if !resolved.HistoryUsed {
		t.Fatalf("history not usable after restore: %+v", resolved)
	}
}

// TestSnapshotCorruptionRollsBackAtomically covers malformed snapshot
// rejection with an unchanged live state.
func TestSnapshotCorruptionRollsBackAtomically(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})
	mustSubmit(t, g, 2, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.6)})
	snapshot := mustSnapshot(t, g)
	if len(snapshot) < 8 {
		t.Fatalf("snapshot length = %d, want at least 8 bytes", len(snapshot))
	}
	corruptions := []struct {
		name string
		data []byte
	}{
		{name: "bad magic", data: flipByte(snapshot, 0)},
		{name: "truncated", data: append([]byte(nil), snapshot[:len(snapshot)/2]...)},
		{name: "bad checksum", data: flipByte(snapshot, len(snapshot)-1)},
		{name: "empty", data: nil},
	}
	for _, tt := range corruptions {
		if err := g.Restore(tt.data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("%s: Restore error = %v, want ErrBadSnapshot", tt.name, err)
		}
		if g.Generation() != 2 || g.HistoryLength() != 2 {
			t.Fatalf("%s: state after failed restore = %d/%d, want 2/2", tt.name, g.Generation(), g.HistoryLength())
		}
		if stats := g.Stats(); stats.Accepted != 2 {
			t.Fatalf("%s: accepted after failed restore = %d, want 2", tt.name, stats.Accepted)
		}
		if _, err := g.LookupFrame(2); err != nil {
			t.Fatalf("%s: LookupFrame(2) after failed restore failed: %v", tt.name, err)
		}
		if frame := mustResolveFrame(t, g); frame.Pixels != 1 {
			t.Fatalf("%s: resolve after failed restore = %+v, want one pixel", tt.name, frame)
		}
	}
}

func flipByte(data []byte, index int) []byte {
	if index < 0 || index >= len(data) {
		return []byte{}
	}
	copied := append([]byte(nil), data...)
	copied[index] ^= 0xff
	return copied
}

// TestConcurrentSameFrameSingleWinner covers 128-way concurrent submission of
// one frame: exactly one goroutine may commit it.
func TestConcurrentSameFrameSingleWinner(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})

	const workers = 128
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes := 0
	orderErrors := 0
	var other []error

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := g.SubmitFrame(impl.FrameSubmission{
				Frame:   2,
				Samples: []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.6)},
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				successes++
			case errors.Is(err, impl.ErrFrameOrder):
				orderErrors++
			default:
				other = append(other, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if len(other) != 0 {
		t.Fatalf("unexpected concurrent submission errors: %v", other)
	}
	if successes != 1 || orderErrors != workers-1 {
		t.Fatalf("successes/order errors = %d/%d, want 1/%d", successes, orderErrors, workers-1)
	}
	if g.Generation() != 2 || g.HistoryLength() != 2 {
		t.Fatalf("generation/history = %d/%d, want 2/2", g.Generation(), g.HistoryLength())
	}
	if stats := g.Stats(); stats.Accepted != 2 || stats.Rejected != 127 {
		t.Fatalf("stats = %+v, want two accepted and 127 rejected", stats)
	}
}

// TestConcurrentDistinctFramesLinearizeAndP99 covers 128-way concurrent
// submission of distinct frames: the generation ledger must equal the number
// of successful commits, history stays ordered, and the p99 commit latency
// stays within 5 milliseconds.
func TestConcurrentDistinctFramesLinearizeAndP99(t *testing.T) {
	g := newGate(defaultConfig())
	mustSubmit(t, g, 1, []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, 0.2)})

	const workers = 128
	durations := make([]time.Duration, 0, workers)
	receipts := make([]impl.FrameReceipt, 0, workers)
	failures := 0
	var other []error
	var mu sync.Mutex
	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		frame := uint64(i + 2)
		color := float64(i%8) / 10.0
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			begin := time.Now()
			receipt, err := g.SubmitFrame(impl.FrameSubmission{
				Frame:   frame,
				Samples: []impl.SurfaceSample{solidSample(impl.Pixel{X: 1, Y: 1}, color)},
			})
			elapsed := time.Since(begin)
			mu.Lock()
			defer mu.Unlock()
			durations = append(durations, elapsed)
			switch {
			case err == nil:
				receipts = append(receipts, receipt)
			case errors.Is(err, impl.ErrFrameOrder):
				failures++
			default:
				other = append(other, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if len(other) != 0 {
		t.Fatalf("unexpected concurrent submission errors: %v", other)
	}
	if len(durations) != workers {
		t.Fatalf("recorded %d latencies, want %d", len(durations), workers)
	}
	wantGeneration := uint64(1 + len(receipts))
	if g.Generation() != wantGeneration {
		t.Fatalf("generation = %d, want %d (one base plus %d successes)", g.Generation(), wantGeneration, len(receipts))
	}
	if stats := g.Stats(); stats.Accepted != wantGeneration || uint64(stats.Rejected) != uint64(failures) {
		t.Fatalf("stats = %+v, want accepted %d and rejected %d", stats, wantGeneration, failures)
	}
	wantHistory := int(wantGeneration)
	if wantHistory > 16 {
		wantHistory = 16
	}
	if g.HistoryLength() != wantHistory {
		t.Fatalf("HistoryLength = %d, want %d", g.HistoryLength(), wantHistory)
	}
	sort.Slice(receipts, func(i, j int) bool { return receipts[i].Generation < receipts[j].Generation })
	for i := 1; i < len(receipts); i++ {
		if receipts[i].Generation <= receipts[i-1].Generation {
			t.Fatalf("receipt generations not unique and increasing at %d: %+v", i, receipts)
		}
		if receipts[i].Frame <= receipts[i-1].Frame {
			t.Fatalf("accepted frames not increasing at %d: %d then %d", i, receipts[i-1].Frame, receipts[i].Frame)
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[len(durations)-1]
	if index := int(math.Ceil(0.99*float64(len(durations)))) - 1; index >= 0 && index < len(durations) {
		p99 = durations[index]
	}
	if p99 > 5*time.Millisecond {
		t.Fatalf("p99 commit latency = %v, want <= 5ms", p99)
	}
}
