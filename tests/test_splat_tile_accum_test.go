package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-render-03"
)

func defaultSplatConfig() impl.SplatConfig {
	return impl.SplatConfig{
		MaxSplats:           32,
		TileSize:            16,
		TileCapacity:        8,
		MaxSamplesPerPixel:  8,
		MaxSplatsPerFrame:   64,
		TransmittanceCutoff: 0.01,
		MinVariance:         1e-6,
	}
}

func isoCovariance(v float64) impl.Mat3 {
	var m impl.Mat3
	m.M[0] = v
	m.M[4] = v
	m.M[8] = v
	return m
}

func centerCamera() impl.FrameParams {
	return impl.FrameParams{
		Right:   impl.Vec3{X: 1},
		Up:      impl.Vec3{Y: 1},
		Forward: impl.Vec3{Z: 1},
		FocalX:  100,
		FocalY:  100,
		Near:    1,
		Width:   200,
		Height:  200,
	}
}

func sphereSplat(id string, z, opacity float64, color impl.Vec3, variance float64) impl.Splat {
	return impl.Splat{
		ID:         id,
		Center:     impl.Vec3{Z: z},
		Covariance: isoCovariance(variance),
		Opacity:    opacity,
		Color:      color,
	}
}

func mustAddSplat(t *testing.T, s *impl.SplatTileAccum, splat impl.Splat) {
	t.Helper()
	if err := s.AddSplat(splat); err != nil {
		t.Fatalf("AddSplat(%q) failed: %v", splat.ID, err)
	}
}

func mustBeginFrame(t *testing.T, s *impl.SplatTileAccum, p impl.FrameParams) {
	t.Helper()
	if err := s.BeginFrame(p); err != nil {
		t.Fatalf("BeginFrame failed: %v", err)
	}
}

func TestAddSplatValidation(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	blank := sphereSplat(" ", 2, 1, impl.Vec3{X: 1}, 0.01)
	if err := s.AddSplat(blank); !errors.Is(err, impl.ErrInvalidSplat) {
		t.Fatalf("blank id error = %v, want ErrInvalidSplat", err)
	}
	nanCenter := sphereSplat("nan-center", 2, 1, impl.Vec3{X: 1}, 0.01)
	nanCenter.Center.Y = math.NaN()
	if err := s.AddSplat(nanCenter); !errors.Is(err, impl.ErrInvalidSplat) {
		t.Fatalf("non finite center error = %v, want ErrInvalidSplat", err)
	}
	nanCov := sphereSplat("nan-cov", 2, 1, impl.Vec3{X: 1}, 0.01)
	nanCov.Covariance.M[2] = math.Inf(1)
	if err := s.AddSplat(nanCov); !errors.Is(err, impl.ErrInvalidSplat) {
		t.Fatalf("non finite covariance error = %v, want ErrInvalidSplat", err)
	}
	zeroOpacity := sphereSplat("zero-opacity", 2, 0, impl.Vec3{X: 1}, 0.01)
	if err := s.AddSplat(zeroOpacity); !errors.Is(err, impl.ErrInvalidSplat) {
		t.Fatalf("zero opacity error = %v, want ErrInvalidSplat", err)
	}
	hotOpacity := sphereSplat("hot-opacity", 2, 1.5, impl.Vec3{X: 1}, 0.01)
	if err := s.AddSplat(hotOpacity); !errors.Is(err, impl.ErrInvalidSplat) {
		t.Fatalf("opacity above one error = %v, want ErrInvalidSplat", err)
	}
	badColor := sphereSplat("bad-color", 2, 1, impl.Vec3{X: 1.5}, 0.01)
	if err := s.AddSplat(badColor); !errors.Is(err, impl.ErrInvalidSplat) {
		t.Fatalf("color above one error = %v, want ErrInvalidSplat", err)
	}
	mustAddSplat(t, s, sphereSplat("ok", 2, 1, impl.Vec3{X: 1}, 0.01))
	if err := s.AddSplat(sphereSplat("ok", 3, 1, impl.Vec3{X: 1}, 0.01)); !errors.Is(err, impl.ErrDuplicateSplat) {
		t.Fatalf("duplicate splat error = %v, want ErrDuplicateSplat", err)
	}
	if got := s.SplatCount(); got != 1 {
		t.Fatalf("SplatCount = %d, want 1", got)
	}
	if got := s.Stats().Rejected; got != 7 {
		t.Fatalf("Rejected = %d, want 7", got)
	}
}

func TestDuplicateAndSplatLimit(t *testing.T) {
	cfg := defaultSplatConfig()
	cfg.MaxSplats = 2
	s := impl.NewSplatTileAccum(cfg)
	mustAddSplat(t, s, sphereSplat("a", 2, 1, impl.Vec3{X: 1}, 0.01))
	mustAddSplat(t, s, sphereSplat("b", 2, 1, impl.Vec3{X: 1}, 0.01))
	if err := s.AddSplat(sphereSplat("c", 2, 1, impl.Vec3{X: 1}, 0.01)); !errors.Is(err, impl.ErrSplatLimit) {
		t.Fatalf("splat over cap error = %v, want ErrSplatLimit", err)
	}
	if got := s.SplatCount(); got != 2 {
		t.Fatalf("SplatCount = %d, want 2", got)
	}
}

func TestFrameLifecycleAndValidation(t *testing.T) {
	cfg := defaultSplatConfig()
	cfg.TileSize = 0
	s := impl.NewSplatTileAccum(cfg)
	if err := s.BeginFrame(centerCamera()); !errors.Is(err, impl.ErrBadFrame) {
		t.Fatalf("zero tile size error = %v, want ErrBadFrame", err)
	}
	good := impl.NewSplatTileAccum(defaultSplatConfig())
	badFocal := centerCamera()
	badFocal.FocalX = 0
	if err := good.BeginFrame(badFocal); !errors.Is(err, impl.ErrBadFrame) {
		t.Fatalf("zero focal error = %v, want ErrBadFrame", err)
	}
	badWidth := centerCamera()
	badWidth.Width = 0
	if err := good.BeginFrame(badWidth); !errors.Is(err, impl.ErrBadFrame) {
		t.Fatalf("zero width error = %v, want ErrBadFrame", err)
	}
	badNear := centerCamera()
	badNear.Near = 0
	if err := good.BeginFrame(badNear); !errors.Is(err, impl.ErrBadFrame) {
		t.Fatalf("zero near plane error = %v, want ErrBadFrame", err)
	}
	if got := good.FrameIndex(); got != 0 {
		t.Fatalf("FrameIndex after rejected frames = %d, want 0", got)
	}
	if _, err := good.ResolvePixel(10, 10); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("resolve before any frame error = %v, want ErrNoFrame", err)
	}
	mustBeginFrame(t, good, centerCamera())
	if got := good.FrameIndex(); got != 1 {
		t.Fatalf("FrameIndex = %d, want 1", got)
	}
	if _, err := good.TileSamples(0, 0); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("tile samples before build error = %v, want ErrNoFrame", err)
	}
	report, err := good.BuildFrame()
	if err != nil {
		t.Fatalf("BuildFrame on an empty frame failed: %v", err)
	}
	if report.Frame != 1 || report.Registered != 0 {
		t.Fatalf("empty frame report = %+v, want frame 1 without samples", report)
	}
}

func TestProjectCenterAndCovariance(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	mustAddSplat(t, s, sphereSplat("center", 2, 1, impl.Vec3{X: 1}, 0.01))
	mustBeginFrame(t, s, centerCamera())
	proj, err := s.Project("center")
	if err != nil {
		t.Fatalf("Project failed: %v", err)
	}
	if math.Abs(proj.Center.X-100) > 1e-9 || math.Abs(proj.Center.Y-100) > 1e-9 {
		t.Fatalf("screen center = %+v, want 100/100", proj.Center)
	}
	if proj.Depth != 2 {
		t.Fatalf("projected depth = %v, want 2", proj.Depth)
	}
	if math.Abs(proj.CovXX-25) > 1e-9 || math.Abs(proj.CovYY-25) > 1e-9 {
		t.Fatalf("covariance diagonal = %v/%v, want 25/25", proj.CovXX, proj.CovYY)
	}
	if proj.CovXX*proj.CovYY-proj.CovXY*proj.CovXY <= 0 {
		t.Fatalf("covariance determinant is not positive")
	}
	if proj.Bounds.MinTileX > 6 || proj.Bounds.MaxTileX < 6 || proj.Bounds.MinTileY > 6 || proj.Bounds.MaxTileY < 6 {
		t.Fatalf("bounds %+v do not contain the center tile", proj.Bounds)
	}
}

func TestProjectBehindCameraAndCulledCount(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	mustAddSplat(t, s, sphereSplat("behind", 0.5, 1, impl.Vec3{X: 1}, 0.0001))
	mustAddSplat(t, s, sphereSplat("front", 2, 1, impl.Vec3{X: 1}, 0.01))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.Project("behind"); !errors.Is(err, impl.ErrBehindCamera) {
		t.Fatalf("behind camera projection error = %v, want ErrBehindCamera", err)
	}
	if _, err := s.Project("ghost"); !errors.Is(err, impl.ErrSplatNotFound) {
		t.Fatalf("unknown splat projection error = %v, want ErrSplatNotFound", err)
	}
	report, err := s.BuildFrame()
	if err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	if report.Culled != 1 || report.Registered != 1 {
		t.Fatalf("report = %+v, want one culled and one registered", report)
	}
}

func TestTileRegistrationAtCenter(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	mustAddSplat(t, s, sphereSplat("center", 2, 1, impl.Vec3{X: 1}, 0.01))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	entries, err := s.TileSamples(6, 6)
	if err != nil {
		t.Fatalf("TileSamples failed: %v", err)
	}
	if len(entries) != 1 || entries[0].SplatID != "center" || entries[0].Depth != 2 {
		t.Fatalf("center tile entries = %+v, want the center splat at depth 2", entries)
	}
	far, err := s.TileSamples(0, 0)
	if err != nil {
		t.Fatalf("empty tile failed: %v", err)
	}
	if len(far) != 0 {
		t.Fatalf("empty tile holds %d entries", len(far))
	}
	if _, err := s.TileSamples(13, 0); !errors.Is(err, impl.ErrTileRange) {
		t.Fatalf("tile out of range error = %v, want ErrTileRange", err)
	}
}

func TestSamplesSortedByDepth(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	mustAddSplat(t, s, sphereSplat("far", 3, 1, impl.Vec3{X: 1}, 0.01))
	mustAddSplat(t, s, sphereSplat("near", 1, 1, impl.Vec3{X: 1}, 0.01))
	mustAddSplat(t, s, sphereSplat("mid", 2, 1, impl.Vec3{X: 1}, 0.01))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	entries, err := s.TileSamples(6, 6)
	if err != nil {
		t.Fatalf("TileSamples failed: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("tile holds %d samples, want 3", len(entries))
	}
	for i := 1; i < len(entries); i++ {
		if entries[i].Depth < entries[i-1].Depth {
			t.Fatalf("tile samples are not ordered by depth: %+v", entries)
		}
	}
	if entries[0].SplatID != "near" || entries[2].SplatID != "far" {
		t.Fatalf("tile order = %+v, want near first and far last", entries)
	}
}

func TestTileCapacityKeepsNearest(t *testing.T) {
	cfg := defaultSplatConfig()
	cfg.TileCapacity = 4
	s := impl.NewSplatTileAccum(cfg)
	for i, depth := range []float64{5, 4, 3, 2, 1} {
		id := string(rune('a' + i))
		mustAddSplat(t, s, sphereSplat(id, depth, 1, impl.Vec3{X: 1}, 0.01))
	}
	mustBeginFrame(t, s, centerCamera())
	report, err := s.BuildFrame()
	if err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	if report.Dropped != 1 {
		t.Fatalf("dropped = %d, want the evicted farthest sample", report.Dropped)
	}
	entries, err := s.TileSamples(6, 6)
	if err != nil {
		t.Fatalf("TileSamples failed: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("tile holds %d samples, want 4", len(entries))
	}
	if entries[0].Depth != 1 || entries[3].Depth != 4 {
		t.Fatalf("kept depths = %+v, want 1 through 4", entries)
	}
	for _, entry := range entries {
		if entry.Depth == 5 {
			t.Fatalf("the farthest sample survived the capacity limit")
		}
	}
}

func TestOpaqueSampleTruncates(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	mustAddSplat(t, s, sphereSplat("solid", 2, 1, impl.Vec3{X: 1, Y: 0.5, Z: 0.25}, 1))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	result, err := s.ResolvePixel(100, 100)
	if err != nil {
		t.Fatalf("ResolvePixel failed: %v", err)
	}
	if result.Samples != 1 || !result.Truncated {
		t.Fatalf("opaque result = %+v, want a single truncated sample", result)
	}
	if result.Transmittance >= 0.01 {
		t.Fatalf("transmittance = %v, want below the cutoff", result.Transmittance)
	}
	if math.Abs(result.Color.X-1) > 1e-3 || math.Abs(result.Color.Y-0.5) > 1e-3 || math.Abs(result.Color.Z-0.25) > 1e-3 {
		t.Fatalf("color = %+v, want the splat color", result.Color)
	}
}

func TestTransmittanceBounded(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	mustAddSplat(t, s, sphereSplat("red", 2, 0.9, impl.Vec3{X: 1}, 1))
	mustAddSplat(t, s, sphereSplat("green", 3, 0.9, impl.Vec3{Y: 1}, 1))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	result, err := s.ResolvePixel(100, 100)
	if err != nil {
		t.Fatalf("ResolvePixel failed: %v", err)
	}
	if result.Samples != 2 {
		t.Fatalf("samples = %d, want 2", result.Samples)
	}
	if result.Color.X > 1+1e-9 || result.Color.Y > 1+1e-9 || result.Color.Z > 1+1e-9 {
		t.Fatalf("accumulated color %+v exceeds unit radiance", result.Color)
	}
	if result.Color.X <= result.Color.Y {
		t.Fatalf("nearer red sample did not dominate: %+v", result.Color)
	}
	if result.Transmittance >= 1 {
		t.Fatalf("transmittance = %v, want it reduced by the samples", result.Transmittance)
	}
}

func TestPerPixelSampleCap(t *testing.T) {
	cfg := defaultSplatConfig()
	cfg.MaxSamplesPerPixel = 2
	s := impl.NewSplatTileAccum(cfg)
	mustAddSplat(t, s, sphereSplat("a", 1, 0.5, impl.Vec3{X: 1}, 1))
	mustAddSplat(t, s, sphereSplat("b", 2, 0.5, impl.Vec3{Y: 1}, 1))
	mustAddSplat(t, s, sphereSplat("c", 3, 0.5, impl.Vec3{Z: 1}, 1))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	result, err := s.ResolvePixel(100, 100)
	if err != nil {
		t.Fatalf("ResolvePixel failed: %v", err)
	}
	if result.Samples != 2 {
		t.Fatalf("samples = %d, want the cap of 2", result.Samples)
	}
	if result.Transmittance <= 0 {
		t.Fatalf("transmittance = %v, want a positive remainder", result.Transmittance)
	}
	if result.Color.Z != 0 {
		t.Fatalf("the third sample was accumulated despite the cap: %+v", result.Color)
	}
}

func TestFrameIsolation(t *testing.T) {
	s := impl.NewSplatTileAccum(defaultSplatConfig())
	mustAddSplat(t, s, sphereSplat("center", 2, 1, impl.Vec3{X: 1}, 0.01))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("first BuildFrame failed: %v", err)
	}
	first, err := s.TileSamples(6, 6)
	if err != nil || len(first) != 1 {
		t.Fatalf("first frame samples = %v/%v, want one", first, err)
	}
	flipped := centerCamera()
	flipped.Forward = impl.Vec3{Z: -1}
	mustBeginFrame(t, s, flipped)
	if _, err := s.TileSamples(6, 6); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("tile samples after BeginFrame error = %v, want ErrNoFrame", err)
	}
	if _, err := s.ResolvePixel(100, 100); !errors.Is(err, impl.ErrNoFrame) {
		t.Fatalf("resolve after BeginFrame error = %v, want ErrNoFrame", err)
	}
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("second BuildFrame failed: %v", err)
	}
	second, err := s.TileSamples(6, 6)
	if err != nil {
		t.Fatalf("second TileSamples failed: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("second frame kept %d stale samples", len(second))
	}
}

func TestSnapshotRestoreFrame(t *testing.T) {
	cfg := defaultSplatConfig()
	s := impl.NewSplatTileAccum(cfg)
	mustAddSplat(t, s, sphereSplat("red", 2, 0.7, impl.Vec3{X: 1}, 1))
	mustAddSplat(t, s, sphereSplat("green", 3, 0.7, impl.Vec3{Y: 1}, 1))
	mustBeginFrame(t, s, centerCamera())
	if _, err := s.BuildFrame(); err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	entries, err := s.TileSamples(6, 6)
	if err != nil {
		t.Fatalf("TileSamples failed: %v", err)
	}
	pixel, err := s.ResolvePixel(100, 100)
	if err != nil {
		t.Fatalf("ResolvePixel failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSplatTileAccum(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.FrameIndex(); got != 1 {
		t.Fatalf("restored frame index = %d, want 1", got)
	}
	restoredEntries, err := restored.TileSamples(6, 6)
	if err != nil {
		t.Fatalf("restored TileSamples failed: %v", err)
	}
	if !reflect.DeepEqual(entries, restoredEntries) {
		t.Fatalf("restored tile samples = %+v, want %+v", restoredEntries, entries)
	}
	restoredPixel, err := restored.ResolvePixel(100, 100)
	if err != nil {
		t.Fatalf("restored ResolvePixel failed: %v", err)
	}
	if !reflect.DeepEqual(pixel, restoredPixel) {
		t.Fatalf("restored pixel = %+v, want %+v", restoredPixel, pixel)
	}
	if err := restored.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if after, err := restored.TileSamples(6, 6); err != nil || !reflect.DeepEqual(after, entries) {
		t.Fatalf("state changed after a rejected restore")
	}
}

func TestConcurrentAddSplat(t *testing.T) {
	cfg := defaultSplatConfig()
	cfg.MaxSplats = 64
	s := impl.NewSplatTileAccum(cfg)
	const workers = 20
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			errs <- s.AddSplat(sphereSplat(
				string(rune('a'+index)),
				float64(index+1),
				1,
				impl.Vec3{X: 1},
				0.01,
			))
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent AddSplat failed: %v", err)
		}
	}
	if got := s.SplatCount(); got != workers {
		t.Fatalf("SplatCount = %d, want %d", got, workers)
	}
	if got := s.Stats().Splats; got != workers {
		t.Fatalf("Stats.Splats = %d, want %d", got, workers)
	}
}

func TestSplatsPerFrameBudget(t *testing.T) {
	cfg := defaultSplatConfig()
	cfg.MaxSplatsPerFrame = 2
	s := impl.NewSplatTileAccum(cfg)
	mustAddSplat(t, s, sphereSplat("a", 2, 1, impl.Vec3{X: 1}, 0.01))
	mustAddSplat(t, s, sphereSplat("b", 3, 1, impl.Vec3{X: 1}, 0.01))
	mustAddSplat(t, s, sphereSplat("c", 4, 1, impl.Vec3{X: 1}, 0.01))
	mustBeginFrame(t, s, centerCamera())
	report, err := s.BuildFrame()
	if err != nil {
		t.Fatalf("BuildFrame failed: %v", err)
	}
	if report.Registered != 2 || report.Dropped != 1 {
		t.Fatalf("report = %+v, want two registered and one dropped", report)
	}
	entries, err := s.TileSamples(6, 6)
	if err != nil {
		t.Fatalf("TileSamples failed: %v", err)
	}
	if len(entries) != 2 || entries[0].SplatID != "a" || entries[1].SplatID != "b" {
		t.Fatalf("registered samples = %+v, want a and b", entries)
	}
}
