package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch67-go-game-render-10"
)

func refractConfig() impl.RefractionConfig {
	return impl.RefractionConfig{MaxOffset: 16, MaxRetries: 2, Scale: 1, IOR: [3]float64{1.0, 1.33, 1.6}}
}

func testCamera() impl.Camera {
	return impl.Camera{ID: 7, Position: impl.Vec3{Z: 3}}
}

func gradientColors(width, height int) []impl.RGB {
	colors := make([]impl.RGB, width*height)
	for i := range colors {
		colors[i] = impl.RGB{
			R: float64(i%97) / 97,
			G: float64((i*3)%97) / 97,
			B: float64((i*7)%97) / 97,
		}
	}
	return colors
}

func flatDepths(width, height int, value float64) []float64 {
	depths := make([]float64, width*height)
	for i := range depths {
		depths[i] = value
	}
	return depths
}

func surfaceNormal() impl.Vec3 {
	return impl.Vec3{Z: 1}
}

func refractPoint(x, y int) impl.RefractPoint {
	return impl.RefractPoint{
		X:         x,
		Y:         y,
		Depth:     5,
		Normal:    surfaceNormal(),
		Incident:  impl.Vec3{X: 0.6, Z: -0.8},
		Thickness: 6,
	}
}

func mustRefractFrame(t *testing.T, g *impl.RefractionDepthGuard, frameID, width, height int, camera impl.Camera, colors []impl.RGB, depths []float64) {
	t.Helper()
	if err := g.BeginFrame(frameID, width, height, camera, colors, depths); err != nil {
		t.Fatalf("BeginFrame(%d) failed: %v", frameID, err)
	}
}

func mustRefract(t *testing.T, g *impl.RefractionDepthGuard, p impl.RefractPoint) impl.RefractResult {
	t.Helper()
	result, err := g.Refract(p)
	if err != nil {
		t.Fatalf("Refract(%+v) failed: %v", p, err)
	}
	return result
}

func TestConfigAndBeginFrameValidation(t *testing.T) {
	badConfigs := []impl.RefractionConfig{
		{MaxOffset: -1, MaxRetries: 2, Scale: 1, IOR: [3]float64{1, 1, 1}},
		{MaxOffset: 16, MaxRetries: -1, Scale: 1, IOR: [3]float64{1, 1, 1}},
		{MaxOffset: 16, MaxRetries: 2, Scale: 0, IOR: [3]float64{1, 1, 1}},
		{MaxOffset: 16, MaxRetries: 2, Scale: 1, IOR: [3]float64{0, 1, 1}},
		{MaxOffset: 16, MaxRetries: 2, Scale: 1, IOR: [3]float64{1, math.NaN(), 1}},
	}
	for i, cfg := range badConfigs {
		g := impl.NewRefractionDepthGuard(cfg)
		if err := g.BeginFrame(1, 2, 2, testCamera(), gradientColors(2, 2), flatDepths(2, 2, 10)); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("config case %d error = %v, want ErrInvalidConfig", i, err)
		}
	}
	g := impl.NewRefractionDepthGuard(refractConfig())
	if err := g.BeginFrame(-1, 2, 2, testCamera(), gradientColors(2, 2), flatDepths(2, 2, 10)); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("negative frame error = %v, want ErrInvalidFrame", err)
	}
	if err := g.BeginFrame(1, 0, 2, testCamera(), gradientColors(2, 2), flatDepths(2, 2, 10)); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("zero width error = %v, want ErrInvalidFrame", err)
	}
	if err := g.BeginFrame(1, 2, 2, testCamera(), gradientColors(2, 1), flatDepths(2, 2, 10)); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("short color plane error = %v, want ErrInvalidSource", err)
	}
	if err := g.BeginFrame(1, 2, 2, testCamera(), gradientColors(2, 2), flatDepths(2, 1, 10)); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("short depth plane error = %v, want ErrInvalidSource", err)
	}
	badColors := gradientColors(2, 2)
	badColors[3].G = math.NaN()
	if err := g.BeginFrame(1, 2, 2, testCamera(), badColors, flatDepths(2, 2, 10)); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("NaN color error = %v, want ErrInvalidSource", err)
	}
	badDepths := flatDepths(2, 2, 10)
	badDepths[0] = -1
	if err := g.BeginFrame(1, 2, 2, testCamera(), gradientColors(2, 2), badDepths); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("negative depth error = %v, want ErrInvalidSource", err)
	}
	badCamera := impl.Camera{ID: -1}
	if err := g.BeginFrame(1, 2, 2, badCamera, gradientColors(2, 2), flatDepths(2, 2, 10)); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("negative camera error = %v, want ErrInvalidSource", err)
	}
	if got := g.Generation(); got != 0 {
		t.Fatalf("Generation after rejected frames = %d, want 0", got)
	}
}

func TestGenerationAndCameraPublish(t *testing.T) {
	g := impl.NewRefractionDepthGuard(refractConfig())
	mustRefractFrame(t, g, 1, 4, 4, testCamera(), gradientColors(4, 4), flatDepths(4, 4, 10))
	if got := g.Generation(); got != 1 {
		t.Fatalf("Generation = %d, want 1", got)
	}
	camera, ok := g.Camera()
	if !ok || camera != testCamera() {
		t.Fatalf("Camera = %+v/%v, want %+v", camera, ok, testCamera())
	}
	mustRefractFrame(t, g, 2, 4, 4, testCamera(), gradientColors(4, 4), flatDepths(4, 4, 10))
	if got := g.Generation(); got != 2 {
		t.Fatalf("Generation after second frame = %d, want 2", got)
	}
}

func TestRefractAndOffsetRequireSource(t *testing.T) {
	g := impl.NewRefractionDepthGuard(refractConfig())
	if _, err := g.Refract(refractPoint(2, 2)); !errors.Is(err, impl.ErrNoSource) {
		t.Fatalf("Refract before frame error = %v, want ErrNoSource", err)
	}
	if _, _, err := g.Offset(refractPoint(2, 2), 0); !errors.Is(err, impl.ErrNoSource) {
		t.Fatalf("Offset before frame error = %v, want ErrNoSource", err)
	}
	if _, ok := g.Pixel(0, 0); ok {
		t.Fatalf("Pixel before frame reported a pixel")
	}
	if _, ok := g.Depth(0, 0); ok {
		t.Fatalf("Depth before frame reported a depth")
	}
}

func TestOffsetSeparatesChannels(t *testing.T) {
	g := impl.NewRefractionDepthGuard(refractConfig())
	mustRefractFrame(t, g, 1, 32, 32, testCamera(), gradientColors(32, 32), flatDepths(32, 32, 10))
	p := refractPoint(8, 12)
	offsets := make([][2]int, 3)
	for channel := 0; channel < 3; channel++ {
		ox, oy, err := g.Offset(p, channel)
		if err != nil {
			t.Fatalf("Offset(channel %d) failed: %v", channel, err)
		}
		if int(math.Abs(float64(ox))) > 16 || int(math.Abs(float64(oy))) > 16 {
			t.Fatalf("channel %d offset = %d/%d, want within the configured limit", channel, ox, oy)
		}
		offsets[channel] = [2]int{ox, oy}
	}
	if offsets[0] == offsets[1] && offsets[1] == offsets[2] {
		t.Fatalf("all channels share offset %+v, want distinct refractive indices to separate them", offsets[0])
	}
	if _, _, err := g.Offset(p, 3); !errors.Is(err, impl.ErrInvalidChannel) {
		t.Fatalf("channel 3 error = %v, want ErrInvalidChannel", err)
	}
}

func TestRefractSamplesEachChannelAtItsOffset(t *testing.T) {
	const width, height = 32, 32
	g := impl.NewRefractionDepthGuard(refractConfig())
	colors := gradientColors(width, height)
	mustRefractFrame(t, g, 1, width, height, testCamera(), colors, flatDepths(width, height, 10))
	p := refractPoint(8, 12)
	result := mustRefract(t, g, p)
	if result.Source != impl.SourceOffset || result.Retries != 0 {
		t.Fatalf("result = %+v, want an offset sample without retries", result)
	}
	want := impl.RGB{}
	for channel := 0; channel < 3; channel++ {
		ox, oy, err := g.Offset(p, channel)
		if err != nil {
			t.Fatalf("Offset(channel %d) failed: %v", channel, err)
		}
		sample := colors[(p.Y+oy)*width+(p.X+ox)]
		switch channel {
		case 0:
			want.R = sample.R
		case 1:
			want.G = sample.G
		case 2:
			want.B = sample.B
		}
	}
	if math.Abs(result.Color.R-want.R) > 1e-12 || math.Abs(result.Color.G-want.G) > 1e-12 || math.Abs(result.Color.B-want.B) > 1e-12 {
		t.Fatalf("result color = %+v, want per channel samples %+v", result.Color, want)
	}
}

func TestOffsetsClampAtScreenEdge(t *testing.T) {
	const width, height = 8, 8
	g := impl.NewRefractionDepthGuard(refractConfig())
	mustRefractFrame(t, g, 1, width, height, testCamera(), gradientColors(width, height), flatDepths(width, height, 10))
	p := refractPoint(0, 0)
	p.Thickness = 100
	result := mustRefract(t, g, p)
	if result.Source != impl.SourceOffset {
		t.Fatalf("result = %+v, want an offset sample inside the screen", result)
	}
	if stats := g.Stats(); stats.ClampedOffsets == 0 {
		t.Fatalf("Stats.ClampedOffsets = 0, want the edge offsets clamped")
	}
	if _, ok := g.Pixel(0, 0); !ok {
		t.Fatalf("Pixel(0,0) missing after edge refraction")
	}
}

func TestDepthGuardFallsBackToUnoffsetSource(t *testing.T) {
	const width, height = 24, 24
	g := impl.NewRefractionDepthGuard(refractConfig())
	colors := gradientColors(width, height)
	depths := flatDepths(width, height, 1)
	depths[4*width+4] = 10
	mustRefractFrame(t, g, 1, width, height, testCamera(), colors, depths)
	p := refractPoint(4, 4)
	result := mustRefract(t, g, p)
	if result.Source != impl.SourceUnoffset {
		t.Fatalf("result source = %v, want the unoffset fallback", result.Source)
	}
	if result.Retries != refractConfig().MaxRetries {
		t.Fatalf("result retries = %d, want %d", result.Retries, refractConfig().MaxRetries)
	}
	want := colors[4*width+4]
	if result.Color != want {
		t.Fatalf("result color = %+v, want the unoffset source pixel %+v", result.Color, want)
	}
	if stats := g.Stats(); stats.Fallbacks != 1 {
		t.Fatalf("Stats.Fallbacks = %d, want 1", stats.Fallbacks)
	}
}

func TestBackgroundDepthIsAccepted(t *testing.T) {
	const width, height = 32, 32
	g := impl.NewRefractionDepthGuard(refractConfig())
	mustRefractFrame(t, g, 1, width, height, testCamera(), gradientColors(width, height), flatDepths(width, height, 10))
	result := mustRefract(t, g, refractPoint(8, 12))
	if result.Source != impl.SourceOffset || result.Retries != 0 {
		t.Fatalf("result = %+v, want an accepted offset sample", result)
	}
}

func TestTotalInternalReflectionUsesEnvironment(t *testing.T) {
	cfg := refractConfig()
	cfg.IOR = [3]float64{1.0, 1.0, 2.5}
	g := impl.NewRefractionDepthGuard(cfg)
	cube := [6]impl.RGB{
		{R: 0.1}, {R: 0.2}, {G: 0.3}, {G: 0.4}, {B: 0.5}, {B: 0.6},
	}
	if err := g.SetEnvironment(cube); err != nil {
		t.Fatalf("SetEnvironment failed: %v", err)
	}
	mustRefractFrame(t, g, 1, 32, 32, testCamera(), gradientColors(32, 32), flatDepths(32, 32, 10))
	p := refractPoint(8, 12)
	p.Incident = impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)}
	if _, _, err := g.Offset(p, 2); !errors.Is(err, impl.ErrTotalInternalReflection) {
		t.Fatalf("Offset on the critical channel error = %v, want ErrTotalInternalReflection", err)
	}
	result := mustRefract(t, g, p)
	if result.Source != impl.SourceEnvironment {
		t.Fatalf("result source = %v, want the environment fallback", result.Source)
	}
	if result.Color != cube[0] {
		t.Fatalf("environment color = %+v, want the positive X face %+v", result.Color, cube[0])
	}
	if stats := g.Stats(); stats.Environment != 1 {
		t.Fatalf("Stats.Environment = %d, want 1", stats.Environment)
	}
}

func TestModerateIncidenceStaysOnScreen(t *testing.T) {
	cfg := refractConfig()
	cfg.IOR = [3]float64{1.0, 1.0, 2.5}
	g := impl.NewRefractionDepthGuard(cfg)
	mustRefractFrame(t, g, 1, 32, 32, testCamera(), gradientColors(32, 32), flatDepths(32, 32, 10))
	p := refractPoint(8, 12)
	p.Incident = impl.Vec3{X: 0.2, Z: -math.Sqrt(1 - 0.04)}
	result := mustRefract(t, g, p)
	if result.Source != impl.SourceOffset {
		t.Fatalf("result source = %v, want an on screen sample below the critical angle", result.Source)
	}
}

func TestPixelAndDepthAccessors(t *testing.T) {
	const width, height = 16, 16
	g := impl.NewRefractionDepthGuard(refractConfig())
	colors := gradientColors(width, height)
	mustRefractFrame(t, g, 1, width, height, testCamera(), colors, flatDepths(width, height, 10))
	result := mustRefract(t, g, refractPoint(2, 3))
	color, ok := g.Pixel(2, 3)
	if !ok || color != result.Color {
		t.Fatalf("Pixel(2,3) = %+v/%v, want %+v", color, ok, result.Color)
	}
	depth, ok := g.Depth(2, 3)
	if !ok || depth != 10 {
		t.Fatalf("Depth(2,3) = %v/%v, want 10", depth, ok)
	}
	if _, ok := g.Pixel(99, 99); ok {
		t.Fatalf("out of range Pixel reported a pixel")
	}
	if _, ok := g.Depth(-1, 0); ok {
		t.Fatalf("out of range Depth reported a depth")
	}
}

func TestRefractionIsDeterministic(t *testing.T) {
	build := func() *impl.RefractionDepthGuard {
		g := impl.NewRefractionDepthGuard(refractConfig())
		mustRefractFrame(t, g, 1, 32, 32, testCamera(), gradientColors(32, 32), flatDepths(32, 32, 10))
		return g
	}
	first := build()
	second := build()
	points := []impl.RefractPoint{refractPoint(4, 4), refractPoint(8, 12), refractPoint(20, 20)}
	for _, p := range points {
		a := mustRefract(t, first, p)
		b := mustRefract(t, second, p)
		if a != b {
			t.Fatalf("identical inputs produced different results: %+v vs %+v", a, b)
		}
	}
}

func TestSnapshotRestoreKeepsSourceAndOutput(t *testing.T) {
	const width, height = 32, 32
	g := impl.NewRefractionDepthGuard(refractConfig())
	cube := [6]impl.RGB{{R: 0.1}, {R: 0.2}, {G: 0.3}, {G: 0.4}, {B: 0.5}, {B: 0.6}}
	if err := g.SetEnvironment(cube); err != nil {
		t.Fatalf("SetEnvironment failed: %v", err)
	}
	mustRefractFrame(t, g, 3, width, height, testCamera(), gradientColors(width, height), flatDepths(width, height, 10))
	first := mustRefract(t, g, refractPoint(8, 12))
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRefractionDepthGuard(impl.RefractionConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != refractConfig() {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), refractConfig())
	}
	if restored.Generation() != g.Generation() {
		t.Fatalf("restored generation = %d, want %d", restored.Generation(), g.Generation())
	}
	if camera, ok := restored.Camera(); !ok || camera != testCamera() {
		t.Fatalf("restored camera = %+v/%v, want %+v", camera, ok, testCamera())
	}
	color, ok := restored.Pixel(8, 12)
	if !ok || color != first.Color {
		t.Fatalf("restored Pixel(8,12) = %+v/%v, want %+v", color, ok, first.Color)
	}
	original := mustRefract(t, g, refractPoint(20, 20))
	afterRestore := mustRefract(t, restored, refractPoint(20, 20))
	if original != afterRestore {
		t.Fatalf("refraction after restore = %+v, want %+v", afterRestore, original)
	}
	if cubeAfter, ok := restored.Environment(); !ok || cubeAfter != cube {
		t.Fatalf("restored environment = %+v/%v, want %+v", cubeAfter, ok, cube)
	}
	if restored.Stats() != g.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", restored.Stats(), g.Stats())
	}
}

func TestMalformedSnapshotAndReset(t *testing.T) {
	const width, height = 16, 16
	g := impl.NewRefractionDepthGuard(refractConfig())
	mustRefractFrame(t, g, 1, width, height, testCamera(), gradientColors(width, height), flatDepths(width, height, 10))
	result := mustRefract(t, g, refractPoint(2, 3))
	if err := g.Restore([]byte("not-a-refraction-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	color, ok := g.Pixel(2, 3)
	if !ok || color != result.Color {
		t.Fatalf("Pixel after malformed restore = %+v/%v, want %+v", color, ok, result.Color)
	}
	g.Reset()
	if got := g.Generation(); got != 0 {
		t.Fatalf("Generation after Reset = %d, want 0", got)
	}
	if _, ok := g.Camera(); ok {
		t.Fatalf("Camera after Reset still reports a source")
	}
	if _, err := g.Refract(refractPoint(1, 1)); !errors.Is(err, impl.ErrNoSource) {
		t.Fatalf("Refract after Reset error = %v, want ErrNoSource", err)
	}
	if got := g.Stats(); got != (impl.RefractStats{}) {
		t.Fatalf("Stats after Reset = %+v, want zero", got)
	}
	if got := g.Config(); got != refractConfig() {
		t.Fatalf("Config after Reset = %+v, want %+v", got, refractConfig())
	}
	if _, ok := g.Environment(); ok {
		t.Fatalf("Environment after Reset still reports a cube")
	}
}

func TestStatsCountsSamplesAndFallbacks(t *testing.T) {
	cfg := refractConfig()
	cfg.IOR = [3]float64{1.0, 1.0, 2.5}
	g := impl.NewRefractionDepthGuard(cfg)
	mustRefractFrame(t, g, 1, 32, 32, testCamera(), gradientColors(32, 32), flatDepths(32, 32, 10))
	mustRefract(t, g, refractPoint(8, 12))
	stats := g.Stats()
	if stats.Frames != 1 || stats.Points != 1 || stats.ChannelSamples != 3 || stats.Fallbacks != 0 || stats.Environment != 0 {
		t.Fatalf("Stats after one offset sample = %+v, want one point with three channel samples", stats)
	}
	tir := refractPoint(16, 12)
	tir.Incident = impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)}
	mustRefract(t, g, tir)
	stats = g.Stats()
	if stats.Points != 2 || stats.Environment != 1 {
		t.Fatalf("Stats after a total internal reflection point = %+v, want two points and one environment sample", stats)
	}
	reflection, ok := g.Pixel(16, 12)
	if !ok {
		t.Fatalf("Pixel(16,12) missing after the environment sample")
	}
	if reflection != (impl.RGB{}) {
		t.Fatalf("Pixel(16,12) = %+v, want the default black environment face", reflection)
	}
}
