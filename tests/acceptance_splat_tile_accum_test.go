package task

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-game-render-03"
)

func acceptanceConfig() impl.SplatConfig {
	return impl.SplatConfig{
		MaxSplats:           5000,
		TileSize:            16,
		TileCapacity:        5000,
		MaxSamplesPerPixel:  40,
		MaxSplatsPerFrame:   5000,
		TransmittanceCutoff: 0.01,
		MinVariance:         1e-12,
	}
}

func acceptanceFrame(width, height int) impl.FrameParams {
	return impl.FrameParams{
		Right:   impl.Vec3{X: 1},
		Up:      impl.Vec3{Y: 1},
		Forward: impl.Vec3{Z: 1},
		FocalX:  100,
		FocalY:  100,
		Near:    0.5,
		Width:   width,
		Height:  height,
	}
}

func acceptanceCovariance(value float64) impl.Mat3 {
	var covariance impl.Mat3
	covariance.M[0] = value
	covariance.M[4] = value
	covariance.M[8] = value
	return covariance
}

func acceptanceSplat(id string, x, y, z, opacity float64, color impl.Vec3, variance float64) impl.Splat {
	return impl.Splat{
		ID:         id,
		Center:     impl.Vec3{X: x, Y: y, Z: z},
		Covariance: acceptanceCovariance(variance),
		Opacity:    opacity,
		Color:      color,
	}
}

func acceptanceMustAdd(t *testing.T, s *impl.SplatTileAccum, splat impl.Splat) {
	t.Helper()
	if err := s.AddSplat(splat); err != nil {
		t.Fatalf("AddSplat(%q): %v", splat.ID, err)
	}
}

func acceptanceMustBuild(t *testing.T, s *impl.SplatTileAccum) impl.FrameReport {
	t.Helper()
	report, err := s.BuildFrame()
	if err != nil {
		t.Fatalf("BuildFrame: %v", err)
	}
	return report
}

type acceptanceSplatData struct {
	opacity float64
	color   impl.Vec3
}

func referencePixel(s *impl.SplatTileAccum, x, y int, projections map[string]impl.SplatProjection, splats map[string]acceptanceSplatData) (impl.PixelResult, error) {
	tileX := x / s.Config().TileSize
	tileY := y / s.Config().TileSize
	entries, err := s.TileSamples(tileX, tileY)
	if err != nil {
		return impl.PixelResult{}, err
	}

	result := impl.PixelResult{Transmittance: 1}
	transmittance := 1.0
	cutoff := s.Config().TransmittanceCutoff
	for _, entry := range entries {
		if result.Samples >= 32 {
			break
		}
		projection := projections[entry.SplatID]
		dx := float64(x) - projection.Center.X
		dy := float64(y) - projection.Center.Y
		det := projection.CovXX*projection.CovYY - projection.CovXY*projection.CovXY
		quadratic := (projection.CovYY*dx*dx - 2*projection.CovXY*dx*dy + projection.CovXX*dy*dy) / det
		if quadratic < 0 {
			quadratic = 0
		}
		weight := math.Exp(-0.5 * quadratic)
		splat := splats[entry.SplatID]
		alpha := splat.opacity * weight
		if alpha < 0 {
			alpha = 0
		}
		if alpha > 1 {
			alpha = 1
		}
		result.Samples++
		result.Color.X += transmittance * alpha * splat.color.X
		result.Color.Y += transmittance * alpha * splat.color.Y
		result.Color.Z += transmittance * alpha * splat.color.Z
		transmittance *= 1 - alpha
		if transmittance < cutoff {
			result.Truncated = true
			break
		}
	}
	result.Transmittance = transmittance
	result.Color.X = clampAcceptance(result.Color.X)
	result.Color.Y = clampAcceptance(result.Color.Y)
	result.Color.Z = clampAcceptance(result.Color.Z)
	return result, nil
}

func clampAcceptance(value float64) float64 {
	if value < 0 || math.IsNaN(value) {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func TestAcceptanceTileAndPixelHardCapsKeepNearest(t *testing.T) {
	cfg := acceptanceConfig()
	s := impl.NewSplatTileAccum(cfg)
	frame := acceptanceFrame(64, 64)
	frame.Near = 0.5

	const total = 4200
	for i := 1; i <= total; i++ {
		depth := float64(i)
		id := fmt.Sprintf("s%04d", i)
		splat := acceptanceSplat(id, 0, 0, depth, 0.1, impl.Vec3{X: 1}, depth*depth*0.01)
		acceptanceMustAdd(t, s, splat)
	}
	if err := s.BeginFrame(frame); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	report := acceptanceMustBuild(t, s)
	if report.Projected != total || report.Culled != 0 {
		t.Fatalf("projection counters = %+v", report)
	}

	cols := (frame.Width-1)/cfg.TileSize + 1
	rows := (frame.Height-1)/cfg.TileSize + 1
	maxEntries := 0
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			entries, err := s.TileSamples(x, y)
			if err != nil {
				t.Fatalf("TileSamples(%d,%d): %v", x, y, err)
			}
			if len(entries) > 4096 {
				t.Fatalf("tile (%d,%d) holds %d entries, hard cap is 4096", x, y, len(entries))
			}
			if len(entries) > maxEntries {
				maxEntries = len(entries)
			}
		}
	}
	if maxEntries != 4096 {
		t.Fatalf("max tile entries = %d, want the 4096 hard cap to be exercised", maxEntries)
	}

	entries, err := s.TileSamples(2, 2)
	if err != nil {
		t.Fatalf("center TileSamples: %v", err)
	}
	if len(entries) != 4096 {
		t.Fatalf("center tile entries = %d, want 4096", len(entries))
	}
	for i, entry := range entries {
		wantID := fmt.Sprintf("s%04d", i+1)
		if entry.SplatID != wantID || entry.Depth != float64(i+1) {
			t.Fatalf("entry %d = %+v, want %s at depth %d", i, entry, wantID, i+1)
		}
	}
	if report.Registered != 4096 || report.Dropped != total-4096 {
		t.Fatalf("report = %+v, want 4096 registered and %d dropped", report, total-4096)
	}

	pixel, err := s.ResolvePixel(32, 32)
	if err != nil {
		t.Fatalf("ResolvePixel: %v", err)
	}
	if pixel.Samples != 32 {
		t.Fatalf("pixel samples = %d, want hard cap 32", pixel.Samples)
	}
	t.Logf("tile_entries_max=%d tile_registered=%d tile_dropped=%d pixel_samples=%d", maxEntries, report.Registered, report.Dropped, pixel.Samples)
}

func TestAcceptanceColorAccuracy100kPixels(t *testing.T) {
	cfg := acceptanceConfig()
	cfg.MaxSplats = 96
	cfg.TileCapacity = 96
	cfg.MaxSamplesPerPixel = 32
	s := impl.NewSplatTileAccum(cfg)
	frame := acceptanceFrame(400, 250)
	frame.Near = 0.5

	const splats = 48
	metadata := make(map[string]acceptanceSplatData, splats)
	for i := 0; i < splats; i++ {
		depth := 2 + float64(i%16)*0.1
		x := float64((i%7)-3) * 0.5
		y := float64((i/7)-3) * 0.5
		opacity := 0.08 + float64(i%5)*0.01
		color := impl.Vec3{
			X: float64((i*37)%70) / 100,
			Y: float64((i*53)%70) / 100,
			Z: float64((i*71)%70) / 100,
		}
		variance := depth * depth * 0.004
		splat := acceptanceSplat(fmt.Sprintf("c%03d", i), x, y, depth, opacity, color, variance)
		metadata[splat.ID] = acceptanceSplatData{opacity: opacity, color: color}
		acceptanceMustAdd(t, s, splat)
	}
	if err := s.BeginFrame(frame); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	report := acceptanceMustBuild(t, s)
	if report.Projected != splats || report.Culled != 0 {
		t.Fatalf("report = %+v", report)
	}

	projections := make(map[string]impl.SplatProjection, splats)
	for i := 0; i < splats; i++ {
		id := fmt.Sprintf("c%03d", i)
		projection, err := s.Project(id)
		if err != nil {
			t.Fatalf("Project(%s): %v", id, err)
		}
		projections[id] = projection
	}

	pixels := 0
	maxChannelError := 0.0
	maxPixelSamples := 0
	overbright := 0
	badCutoff := 0
	for y := 0; y < frame.Height; y++ {
		for x := 0; x < frame.Width; x++ {
			got, err := s.ResolvePixel(x, y)
			if err != nil {
				t.Fatalf("ResolvePixel(%d,%d): %v", x, y, err)
			}
			want, err := referencePixel(s, x, y, projections, metadata)
			if err != nil {
				t.Fatalf("referencePixel(%d,%d): %v", x, y, err)
			}
			pixels++
			if got.Samples > 32 {
				t.Fatalf("pixel (%d,%d) used %d samples", x, y, got.Samples)
			}
			if got.Samples > maxPixelSamples {
				maxPixelSamples = got.Samples
			}
			if got.Samples != want.Samples || got.Truncated != want.Truncated {
				t.Fatalf("pixel (%d,%d) metadata got %+v want %+v", x, y, got, want)
			}
			if math.Abs(got.Transmittance-want.Transmittance) > 1e-12 {
				t.Fatalf("pixel (%d,%d) transmittance got %.16g want %.16g", x, y, got.Transmittance, want.Transmittance)
			}
			for _, delta := range []float64{
				math.Abs(got.Color.X - want.Color.X),
				math.Abs(got.Color.Y - want.Color.Y),
				math.Abs(got.Color.Z - want.Color.Z),
			} {
				if delta > maxChannelError {
					maxChannelError = delta
				}
				if delta > 1e-4 {
					t.Fatalf("pixel (%d,%d) channel error %.16g exceeds 1e-4: got %+v want %+v", x, y, delta, got, want)
				}
			}
			if got.Color.X > 1 || got.Color.Y > 1 || got.Color.Z > 1 {
				overbright++
			}
			if got.Truncated && got.Transmittance >= cfg.TransmittanceCutoff {
				badCutoff++
			}
		}
	}
	if pixels != 100000 {
		t.Fatalf("sampled pixels = %d, want 100000", pixels)
	}
	if overbright != 0 || badCutoff != 0 {
		t.Fatalf("overbright=%d badCutoff=%d", overbright, badCutoff)
	}
	if maxPixelSamples > 32 {
		t.Fatalf("max pixel samples = %d", maxPixelSamples)
	}
	t.Logf("pixels=%d max_channel_error=%.3g max_pixel_samples=%d overbright=%d bad_cutoff=%d", pixels, maxChannelError, maxPixelSamples, overbright, badCutoff)
}

func TestAcceptanceSameDepthReplay1000Frames(t *testing.T) {
	cfg := acceptanceConfig()
	cfg.MaxSplats = 8
	cfg.TileCapacity = 8
	cfg.MaxSamplesPerPixel = 8
	cfg.MaxSplatsPerFrame = 8
	s := impl.NewSplatTileAccum(cfg)
	frame := acceptanceFrame(32, 32)
	for _, splat := range []impl.Splat{
		acceptanceSplat("zeta", 0, 0, 2, 0.4, impl.Vec3{X: 0.9}, 0.02),
		acceptanceSplat("alpha", 0, 0, 2, 0.4, impl.Vec3{Y: 0.9}, 0.02),
		acceptanceSplat("mu", 0, 0, 2, 0.4, impl.Vec3{Z: 0.9}, 0.02),
	} {
		acceptanceMustAdd(t, s, splat)
	}

	wantEntries := []impl.TileEntry{
		{SplatID: "alpha", Depth: 2},
		{SplatID: "mu", Depth: 2},
		{SplatID: "zeta", Depth: 2},
	}
	var wantPixel impl.PixelResult
	jitter := 0
	for replay := 0; replay < 1000; replay++ {
		if err := s.BeginFrame(frame); err != nil {
			t.Fatalf("BeginFrame frame %d: %v", replay, err)
		}
		acceptanceMustBuild(t, s)
		entries, err := s.TileSamples(1, 1)
		if err != nil {
			t.Fatalf("TileSamples frame %d: %v", replay, err)
		}
		if !reflect.DeepEqual(entries, wantEntries) {
			jitter++
			if jitter == 1 {
				t.Logf("first order drift at frame %d: got %+v want %+v", replay, entries, wantEntries)
			}
		}
		pixel, err := s.ResolvePixel(16, 16)
		if err != nil {
			t.Fatalf("ResolvePixel frame %d: %v", replay, err)
		}
		if replay == 0 {
			wantPixel = pixel
		} else if pixel != wantPixel {
			jitter++
		}
	}
	if jitter != 0 {
		t.Fatalf("same-depth replay order/color jitter = %d, want 0", jitter)
	}
	if got := s.FrameIndex(); got != 1000 {
		t.Fatalf("FrameIndex = %d, want 1000", got)
	}
	t.Logf("replay_frames=1000 same_depth_jitter=%d order=%v", jitter, []string{"alpha", "mu", "zeta"})
}

func TestAcceptanceConcurrentOnlineStability(t *testing.T) {
	cfg := acceptanceConfig()
	cfg.MaxSplats = 512
	cfg.TileCapacity = 256
	cfg.MaxSamplesPerPixel = 32
	cfg.MaxSplatsPerFrame = 512
	s := impl.NewSplatTileAccum(cfg)
	frame := acceptanceFrame(64, 64)

	errs := make(chan error, 32)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 32; i++ {
				id := fmt.Sprintf("w%d-%d", worker, i)
				splat := acceptanceSplat(id, float64(worker), float64(i%4), 2+float64(i%8)*0.1, 0.2, impl.Vec3{X: 0.8}, 0.02)
				if err := s.AddSplat(splat); err != nil {
					errs <- fmt.Errorf("AddSplat %s: %w", id, err)
					return
				}
			}
		}(worker)
	}

	cycleDone := make(chan struct{})
	go func() {
		defer close(cycleDone)
		for i := 0; i < 200; i++ {
			if err := s.BeginFrame(frame); err != nil {
				errs <- fmt.Errorf("BeginFrame: %w", err)
				return
			}
			if _, err := s.BuildFrame(); err != nil {
				errs <- fmt.Errorf("BuildFrame: %w", err)
				return
			}
			for _, xy := range [][2]int{{0, 0}, {31, 31}, {63, 63}} {
				if _, err := s.ResolvePixel(xy[0], xy[1]); err != nil {
					errs <- fmt.Errorf("ResolvePixel: %w", err)
					return
				}
			}
			snapshot, err := s.Snapshot()
			if err != nil {
				errs <- fmt.Errorf("Snapshot: %w", err)
				return
			}
			if err := s.Restore(snapshot); err != nil {
				errs <- fmt.Errorf("Restore: %w", err)
				return
			}
			if _, err := s.BuildFrame(); err != nil {
				errs <- fmt.Errorf("BuildFrame after restore: %w", err)
				return
			}
		}
	}()

	wg.Wait()
	select {
	case <-cycleDone:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent online cycle did not finish: possible deadlock")
	}
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent failure: %v", err)
	}
	if got := s.SplatCount(); got > cfg.MaxSplats {
		t.Fatalf("SplatCount = %d exceeds %d", got, cfg.MaxSplats)
	}
	t.Logf("concurrent_workers=8 adds=256 frame_cycles=200 status=stable")
}

func TestAcceptanceBoundaryStateMachine(t *testing.T) {
	s := impl.NewSplatTileAccum(acceptanceConfig())
	if _, err := s.BuildFrame(); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("BuildFrame before BeginFrame = %v", err)
	}
	if _, err := s.Project("missing"); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("Project before BeginFrame = %v", err)
	}
	before, err := s.Snapshot()
	if err != nil {
		t.Fatalf("empty Snapshot: %v", err)
	}
	if err := s.Restore(before); err != nil {
		t.Fatalf("empty Restore: %v", err)
	}
	if err := s.Restore([]byte("tampered")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("tampered Restore = %v", err)
	}
	if err := s.BeginFrame(acceptanceFrame(16, 16)); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	if _, err := s.ResolvePixel(-1, 0); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("ResolvePixel before BuildFrame = %v", err)
	}
	report, err := s.BuildFrame()
	if err != nil {
		t.Fatalf("empty BuildFrame: %v", err)
	}
	if report.Registered != 0 || report.Dropped != 0 {
		t.Fatalf("empty report = %+v", report)
	}
	pixel, err := s.ResolvePixel(0, 0)
	if err != nil {
		t.Fatalf("empty ResolvePixel: %v", err)
	}
	if pixel.Samples != 0 || pixel.Transmittance != 1 || pixel.Color != (impl.Vec3{}) {
		t.Fatalf("empty pixel = %+v", pixel)
	}
	if _, err := s.TileSamples(-1, 0); !errors.Is(err, impl.ErrTileRange) {
		t.Fatalf("negative tile = %v", err)
	}
	if _, err := s.TileSamples(1000, 0); !errors.Is(err, impl.ErrTileRange) {
		t.Fatalf("large tile = %v", err)
	}
	if _, err := s.ResolvePixel(-1, 0); !errors.Is(err, impl.ErrPixelRange) {
		t.Fatalf("negative pixel = %v", err)
	}
	if _, err := s.ResolvePixel(16, 0); !errors.Is(err, impl.ErrPixelRange) {
		t.Fatalf("large pixel = %v", err)
	}

	offscreen := acceptanceSplat("offscreen", 100000, 0, 2, 1, impl.Vec3{X: 1}, 0.01)
	acceptanceMustAdd(t, s, offscreen)
	projection, err := s.Project("offscreen")
	if err != nil {
		t.Fatalf("Project offscreen: %v", err)
	}
	if projection.Bounds.MaxTileX >= projection.Bounds.MinTileX {
		t.Fatalf("offscreen bounds = %+v, want empty bounds", projection.Bounds)
	}
	if err := s.BeginFrame(acceptanceFrame(16, 16)); err != nil {
		t.Fatalf("BeginFrame offscreen: %v", err)
	}
	report = acceptanceMustBuild(t, s)
	if report.Projected != 1 || report.Registered != 0 || report.Dropped != 1 {
		t.Fatalf("offscreen report = %+v", report)
	}

	nan := acceptanceSplat("nan", 0, 0, 2, 1, impl.Vec3{X: 1}, 0.01)
	nan.Center.X = math.NaN()
	if err := s.AddSplat(nan); !errors.Is(err, impl.ErrInvalidSplat) {
		t.Fatalf("NaN splat = %v", err)
	}
	if err := s.AddSplat(acceptanceSplat("nan", 0, 0, 2, 1, impl.Vec3{X: 1}, 0.01)); err != nil {
		t.Fatalf("valid add after rejected add: %v", err)
	}
	if err := s.AddSplat(acceptanceSplat("nan", 0, 0, 2, 1, impl.Vec3{X: 1}, 0.01)); !errors.Is(err, impl.ErrDuplicateSplat) {
		t.Fatalf("duplicate splat = %v", err)
	}

	cutoff := impl.NewSplatTileAccum(acceptanceConfig())
	cutoffSplat := acceptanceSplat("opaque", 0, 0, 2, 1, impl.Vec3{X: 0.8, Y: 0.4, Z: 0.2}, 1)
	acceptanceMustAdd(t, cutoff, cutoffSplat)
	if err := cutoff.BeginFrame(acceptanceFrame(32, 32)); err != nil {
		t.Fatalf("BeginFrame cutoff: %v", err)
	}
	acceptanceMustBuild(t, cutoff)
	result, err := cutoff.ResolvePixel(16, 16)
	if err != nil {
		t.Fatalf("ResolvePixel cutoff: %v", err)
	}
	if !result.Truncated || result.Transmittance >= 0.01 || result.Samples != 1 {
		t.Fatalf("cutoff result = %+v", result)
	}

	emptyCaps := acceptanceConfig()
	emptyCaps.MaxSplats = 1
	emptyCaps.TileCapacity = 0
	emptyCaps.MaxSamplesPerPixel = 0
	emptyCaps.MaxSplatsPerFrame = 0
	emptyCaps.MinVariance = 0
	emptyCaps.TransmittanceCutoff = 0
	zero := impl.NewSplatTileAccum(emptyCaps)
	zeroSplat := acceptanceSplat("zero-cap", 0, 0, 1, 1, impl.Vec3{X: 1}, 0.01)
	acceptanceMustAdd(t, zero, zeroSplat)
	if err := zero.BeginFrame(acceptanceFrame(1, 1)); err != nil {
		t.Fatalf("BeginFrame zero caps: %v", err)
	}
	zeroReport := acceptanceMustBuild(t, zero)
	if zeroReport.Registered != 0 || zeroReport.Dropped != 1 || zeroReport.Tiles != 0 {
		t.Fatalf("zero-cap report = %+v", zeroReport)
	}
	zeroPixel, err := zero.ResolvePixel(0, 0)
	if err != nil {
		t.Fatalf("ResolvePixel zero caps: %v", err)
	}
	if zeroPixel.Samples != 0 || zeroPixel.Transmittance != 1 {
		t.Fatalf("zero-cap pixel = %+v", zeroPixel)
	}
}

func TestAcceptanceSnapshotRoundTripRotatedFrame(t *testing.T) {
	cfg := acceptanceConfig()
	cfg.MaxSplats = 8
	cfg.TileCapacity = 8
	cfg.MaxSamplesPerPixel = 8
	cfg.MaxSplatsPerFrame = 8
	s := impl.NewSplatTileAccum(cfg)
	diagonal := 1 / math.Sqrt2
	frame := impl.FrameParams{
		Right:   impl.Vec3{X: diagonal, Y: diagonal},
		Up:      impl.Vec3{X: diagonal, Y: -diagonal},
		Forward: impl.Vec3{Z: 1},
		FocalX:  90,
		FocalY:  110,
		Near:    0.75,
		Width:   64,
		Height:  48,
	}

	var covariance impl.Mat3
	covariance.M[0] = 0.012
	covariance.M[1] = 0.003
	covariance.M[3] = 0.003
	covariance.M[4] = 0.018
	covariance.M[8] = 0.01
	for i := 0; i < 4; i++ {
		splat := impl.Splat{
			ID:         fmt.Sprintf("rot%d", i),
			Center:     impl.Vec3{X: float64(i) * 0.4, Y: float64(i%2) * 0.3, Z: 2 + float64(i)*0.2},
			Covariance: covariance,
			Opacity:    0.3,
			Color:      impl.Vec3{X: 0.6, Y: 0.4, Z: 0.2},
		}
		if err := s.AddSplat(splat); err != nil {
			t.Fatalf("AddSplat: %v", err)
		}
	}
	if err := s.BeginFrame(frame); err != nil {
		t.Fatalf("BeginFrame: %v", err)
	}
	acceptanceMustBuild(t, s)
	beforeSnapshot, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewSplatTileAccum(cfg)
	if err := restored.Restore(beforeSnapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	cols := (frame.Width-1)/cfg.TileSize + 1
	rows := (frame.Height-1)/cfg.TileSize + 1
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			before, err := s.TileSamples(x, y)
			if err != nil {
				t.Fatalf("TileSamples before: %v", err)
			}
			after, err := restored.TileSamples(x, y)
			if err != nil {
				t.Fatalf("TileSamples after: %v", err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("tile (%d,%d) changed across restore: before %+v after %+v", x, y, before, after)
			}
		}
	}
	for y := 0; y < frame.Height; y++ {
		for x := 0; x < frame.Width; x++ {
			before, err := s.ResolvePixel(x, y)
			if err != nil {
				t.Fatalf("ResolvePixel before: %v", err)
			}
			after, err := restored.ResolvePixel(x, y)
			if err != nil {
				t.Fatalf("ResolvePixel after: %v", err)
			}
			if before != after {
				t.Fatalf("pixel (%d,%d) changed across restore: before %+v after %+v", x, y, before, after)
			}
		}
	}
}

func BenchmarkAcceptanceResolve100kPixels(b *testing.B) {
	cfg := acceptanceConfig()
	cfg.MaxSplats = 96
	cfg.TileCapacity = 96
	cfg.MaxSamplesPerPixel = 32
	s := impl.NewSplatTileAccum(cfg)
	frame := acceptanceFrame(400, 250)
	for i := 0; i < 48; i++ {
		depth := 2 + float64(i%16)*0.1
		splat := acceptanceSplat(fmt.Sprintf("b%03d", i), float64((i%7)-3)*0.5, float64((i/7)-3)*0.5,
			depth, 0.1, impl.Vec3{X: 0.7, Y: 0.5, Z: 0.3}, depth*depth*0.004)
		if err := s.AddSplat(splat); err != nil {
			b.Fatal(err)
		}
	}
	if err := s.BeginFrame(frame); err != nil {
		b.Fatal(err)
	}
	if _, err := s.BuildFrame(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		for y := 0; y < frame.Height; y++ {
			for x := 0; x < frame.Width; x++ {
				if _, err := s.ResolvePixel(x, y); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
}
