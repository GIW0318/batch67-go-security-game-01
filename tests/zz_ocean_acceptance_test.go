package task

import (
	"errors"
	"math"
	"math/rand"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-render-07"
)

const oceanAcceptanceSeed int64 = 7435307

type oceanAcceptanceScene struct {
	cfg    impl.OceanConfig
	specs  []impl.CascadeSpec
	points [][2]float64
}

type oceanMissTracker struct {
	streaks []int
	maxMiss []int
}

func oceanAcceptanceConfig() impl.OceanConfig {
	return impl.OceanConfig{
		StepSeconds:           0.1,
		Gravity:               9.8,
		MaxCascades:           8,
		MaxWavesPerCascade:    16,
		MaxTransformsPerFrame: 4,
		MaxDisplacement:       1.25,
		Hysteresis:            0.1,
	}
}

func oceanAcceptancePoints(count int, min, max float64) [][2]float64 {
	points := make([][2]float64, count*count)
	for iz := 0; iz < count; iz++ {
		z := min
		if count > 1 {
			z = min + (max-min)*float64(iz)/float64(count-1)
		}
		for ix := 0; ix < count; ix++ {
			x := min
			if count > 1 {
				x = min + (max-min)*float64(ix)/float64(count-1)
			}
			points[iz*count+ix] = [2]float64{x, z}
		}
	}
	return points
}

func oceanAcceptanceLinePoints(count int, min, max float64) [][2]float64 {
	points := make([][2]float64, count)
	for i := range points {
		x := min
		if count > 1 {
			x = min + (max-min)*float64(i)/float64(count-1)
		}
		points[i] = [2]float64{x, 0}
	}
	return points
}

func newOceanAcceptanceScene(seed int64, cascadeCount, fixedWaves, grid int) *oceanAcceptanceScene {
	cfg := oceanAcceptanceConfig()
	rng := rand.New(rand.NewSource(seed))
	distances := []float64{18, 30, 46, 68, 96, 132, 178, 240}
	specs := make([]impl.CascadeSpec, 0, cascadeCount)

	for i := 0; i < cascadeCount; i++ {
		waveCount := fixedWaves
		if waveCount <= 0 {
			waveCount = 6 + rng.Intn(8)
		}
		waves := make([]impl.WaveSpec, waveCount)
		bandK := 0.28 + 0.22*float64(i)
		for w := range waves {
			k := bandK*(0.75+rng.Float64()*0.7) + 0.05*rng.Float64()
			angle := rng.Float64() * 2 * math.Pi
			waves[w] = impl.WaveSpec{
				KX:          math.Cos(angle) * k,
				KZ:          math.Sin(angle) * k,
				Amplitude:   0.10 + rng.Float64()*0.22,
				PhaseOffset: rng.Float64() * 2 * math.Pi,
			}
		}
		specs = append(specs, impl.CascadeSpec{
			Index:       i,
			PatchSize:   6 + 4*float64(i),
			MaxDistance: distances[i],
			Amplitude:   0.72 + 0.07*float64(i),
			Waves:       waves,
		})
	}

	return &oceanAcceptanceScene{
		cfg:    cfg,
		specs:  specs,
		points: oceanAcceptancePoints(grid, -12, 12),
	}
}

func oceanAcceptanceEngine(t *testing.T, scene *oceanAcceptanceScene) *impl.OceanSpectrumCascade {
	t.Helper()
	o := impl.NewOceanSpectrumCascade(scene.cfg)
	for _, spec := range scene.specs {
		if err := o.AddCascade(spec); err != nil {
			t.Fatalf("AddCascade(%d): %v", spec.Index, err)
		}
	}
	return o
}

func newOceanMissTracker(cascadeCount int) *oceanMissTracker {
	return &oceanMissTracker{
		streaks: make([]int, cascadeCount),
		maxMiss: make([]int, cascadeCount),
	}
}

func (m *oceanMissTracker) observe(index int, updated bool) {
	if updated {
		m.streaks[index] = 0
		return
	}
	m.streaks[index]++
	if m.streaks[index] > m.maxMiss[index] {
		m.maxMiss[index] = m.streaks[index]
	}
}

func oceanAcceptanceCameraDistance(frame int) float64 {
	return 2 + float64(frame)*0.18
}

func oceanAcceptanceFrame(
	t *testing.T,
	o *impl.OceanSpectrumCascade,
	scene *oceanAcceptanceScene,
	step int,
	distance float64,
	points [][2]float64,
	tracker *oceanMissTracker,
) ([]impl.SurfaceSample, time.Duration) {
	t.Helper()
	start := time.Now()
	if err := o.BeginStep(step, distance); err != nil {
		t.Fatalf("BeginStep(%d,%v): %v", step, distance, err)
	}
	updated, err := o.Advance()
	if err != nil {
		t.Fatalf("Advance step %d: %v", step, err)
	}
	if updated > 4 {
		t.Fatalf("step %d transformed %d cascades, want <= 4", step, updated)
	}

	samples := make([]impl.SurfaceSample, len(points))
	for i, point := range points {
		sample, err := o.Sample(point[0], point[1])
		if err != nil {
			t.Fatalf("Sample(%v,%v) step %d: %v", point[0], point[1], step, err)
		}
		if !oceanAcceptanceFinite(sample.Height) || !oceanAcceptanceFinite(sample.DispX) ||
			!oceanAcceptanceFinite(sample.DispZ) || !oceanAcceptanceFinite(sample.Foam) {
			t.Fatalf("step %d sample %d is non-finite: %+v", step, i, sample)
		}
		samples[i] = sample
	}
	elapsed := time.Since(start)

	if tracker != nil {
		for _, spec := range scene.specs {
			updated, ok := o.Updated(spec.Index)
			if !ok {
				t.Fatalf("Updated(%d) missing", spec.Index)
			}
			tracker.observe(spec.Index, updated)
		}
	}
	return samples, elapsed
}

func oceanAcceptanceOracleHeight(scene *oceanAcceptanceScene, o *impl.OceanSpectrumCascade, step int, x, z float64) float64 {
	height := 0.0
	for _, spec := range scene.specs {
		weight, ok := o.Weight(spec.Index)
		if !ok {
			continue
		}
		for _, wave := range spec.Waves {
			k := math.Hypot(wave.KX, wave.KZ)
			phase := wave.PhaseOffset +
				math.Sqrt(scene.cfg.Gravity*k)*scene.cfg.StepSeconds*float64(step) +
				wave.KX*x + wave.KZ*z
			height += spec.Amplitude * wave.Amplitude * weight * math.Cos(phase)
		}
	}
	return height
}

func oceanAcceptanceFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func TestOceanAcceptanceSeedReplayPrecisionAndBudget(t *testing.T) {
	scene := newOceanAcceptanceScene(oceanAcceptanceSeed, 8, 0, 13)
	first := oceanAcceptanceEngine(t, scene)
	second := oceanAcceptanceEngine(t, scene)
	tracker := newOceanMissTracker(len(scene.specs))

	const frames = 240
	var maxReplayHeight, maxReplayDisp, maxOracleError float64
	var maxFrame time.Duration
	for frame := 1; frame <= frames; frame++ {
		distance := oceanAcceptanceCameraDistance(frame)
		a, elapsedA := oceanAcceptanceFrame(t, first, scene, frame, distance, scene.points, tracker)
		b, elapsedB := oceanAcceptanceFrame(t, second, scene, frame, distance, scene.points, nil)
		if elapsedA > maxFrame {
			maxFrame = elapsedA
		}
		if elapsedB > maxFrame {
			maxFrame = elapsedB
		}

		for i, point := range scene.points {
			maxReplayHeight = math.Max(maxReplayHeight, math.Abs(a[i].Height-b[i].Height))
			maxReplayDisp = math.Max(maxReplayDisp, math.Abs(a[i].DispX-b[i].DispX))
			maxReplayDisp = math.Max(maxReplayDisp, math.Abs(a[i].DispZ-b[i].DispZ))
			oracle := oceanAcceptanceOracleHeight(scene, first, frame, point[0], point[1])
			maxOracleError = math.Max(maxOracleError, math.Abs(a[i].Height-oracle))
		}
	}

	worstMiss := 0
	for _, miss := range tracker.maxMiss {
		if miss > worstMiss {
			worstMiss = miss
		}
	}
	stats := first.Stats()
	t.Logf("frames=%d points/frame=%d max_replay_height=%.3e max_replay_disp=%.3e max_oracle_height_error=%.3e worst_miss=%d max_frame=%s transforms=%d skipped=%d",
		frames, len(scene.points), maxReplayHeight, maxReplayDisp, maxOracleError, worstMiss, maxFrame, stats.Transforms, stats.Skipped)

	if maxReplayHeight > 0.001 {
		t.Fatalf("same-seed height deviation %.6f exceeds 0.001", maxReplayHeight)
	}
	if maxOracleError > 1e-8 {
		t.Fatalf("sampled height differs from absolute-time oracle by %.3e", maxOracleError)
	}
	if worstMiss > 3 {
		t.Fatalf("a cascade was unupdated for %d consecutive frames, want <= 3", worstMiss)
	}
	if maxFrame > 6*time.Millisecond {
		t.Fatalf("max frame time %s exceeds 6ms", maxFrame)
	}
	if stats.Transforms > frames*4 {
		t.Fatalf("total transforms %d exceeds frame budget %d", stats.Transforms, frames*4)
	}
}

func TestOceanAcceptanceCrossBoundaryHeightJump(t *testing.T) {
	scene := newOceanAcceptanceScene(oceanAcceptanceSeed+1, 8, 8, 1)
	points := oceanAcceptanceLinePoints(17, -24, 24)
	o := oceanAcceptanceEngine(t, scene)

	for frame := 1; frame <= 40; frame++ {
		if err := o.BeginStep(frame, 0); err != nil {
			t.Fatalf("warm Begin %d: %v", frame, err)
		}
		if _, err := o.Advance(); err != nil {
			t.Fatalf("warm Advance %d: %v", frame, err)
		}
	}

	nextStep := 1000
	sampleAtDistance := func(distance float64) []impl.SurfaceSample {
		step := nextStep
		nextStep++
		if err := o.BeginStep(step, distance); err != nil {
			t.Fatalf("sweep Begin step %d distance %.4f: %v", step, distance, err)
		}
		samples := make([]impl.SurfaceSample, len(points))
		for i, point := range points {
			sample, err := o.Sample(point[0], point[1])
			if err != nil {
				t.Fatalf("sweep sample %v: %v", point, err)
			}
			samples[i] = sample
		}
		return samples
	}

	const stepDistance = 0.005
	const maxDistance = 270.0
	lastIndex := int(math.Round(maxDistance / stepDistance))
	previous := sampleAtDistance(0)
	maxJump, worstDistance, worstPoint, worstFrom, worstTo := 0.0, 0.0, 0, 0.0, 0.0
	checkJump := func(direction string, index int, current []impl.SurfaceSample) {
		distance := float64(index) * stepDistance
		for i := range points {
			jump := math.Abs(current[i].Height - previous[i].Height)
			if jump > maxJump {
				maxJump = jump
				worstDistance = distance
				worstPoint = i
				worstFrom = previous[i].Height
				worstTo = current[i].Height
			}
		}
		previous = current
	}

	for index := 1; index <= lastIndex; index++ {
		checkJump("forward", index, sampleAtDistance(float64(index)*stepDistance))
	}
	for index := lastIndex - 1; index >= 0; index-- {
		checkJump("reverse", index, sampleAtDistance(float64(index)*stepDistance))
	}

	t.Logf("boundary sweep step=%.3f max_height_jump=%.6e at d=%.3f point=%d x=%.2f from=%.8f to=%.8f",
		stepDistance, maxJump, worstDistance, worstPoint, points[worstPoint][0], worstFrom, worstTo)
	if maxJump > 0.002 {
		t.Fatalf("cross-boundary height jump %.6f exceeds 0.002 at d=%.3f", maxJump, worstDistance)
	}
}

func TestOceanAcceptanceConcurrentMixedWorkload(t *testing.T) {
	scene := newOceanAcceptanceScene(oceanAcceptanceSeed+2, 8, 10, 5)
	o := oceanAcceptanceEngine(t, scene)

	var panics, writerErrors, snapshotErrors, sampleErrors int64
	var wg sync.WaitGroup
	recoverPanic := func(worker string) {
		if recovered := recover(); recovered != nil {
			atomic.AddInt64(&panics, 1)
			t.Errorf("worker %s panic: %v", worker, recovered)
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer recoverPanic("writer")
		for frame := 1; frame <= 500; frame++ {
			distance := oceanAcceptanceCameraDistance(frame)
			if err := o.BeginStep(frame, distance); err != nil {
				atomic.AddInt64(&writerErrors, 1)
				continue
			}
			if _, err := o.Advance(); err != nil {
				atomic.AddInt64(&writerErrors, 1)
			}
			if frame%11 == 0 {
				if _, err := o.Sample(float64(frame%32-16), float64(frame%29-14)); err != nil {
					atomic.AddInt64(&sampleErrors, 1)
				}
			}
		}
	}()

	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer recoverPanic(fmtSprint(workerID))
			rng := rand.New(rand.NewSource(oceanAcceptanceSeed + int64(workerID)))
			for iteration := 0; iteration < 1200; iteration++ {
				switch iteration % 9 {
				case 0:
					_, _ = o.Sample(rng.NormFloat64()*20, rng.NormFloat64()*20)
				case 1:
					_, _ = o.Weight(rng.Intn(9))
				case 2:
					_, _ = o.Phase(rng.Intn(8), rng.Intn(16))
				case 3:
					_, _ = o.Updated(rng.Intn(9))
				case 4:
					_ = o.Stats()
					_ = o.Config()
					_ = o.Cascades()
					_ = o.Step()
				case 5:
					_, _ = o.Folded(rng.NormFloat64()*20, rng.NormFloat64()*20)
				case 6:
					data, err := o.Snapshot()
					if err != nil || len(data) == 0 {
						atomic.AddInt64(&snapshotErrors, 1)
					}
				case 7:
					_, err := o.Sample(math.Inf(1), 0)
					if err == nil {
						atomic.AddInt64(&sampleErrors, 1)
					}
				default:
					_, _ = o.Sample(rng.Float64()*40-20, rng.Float64()*40-20)
				}
			}
		}(worker)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer recoverPanic("snapshot-restore")
		for iteration := 0; iteration < 120; iteration++ {
			data, err := o.Snapshot()
			if err != nil {
				atomic.AddInt64(&snapshotErrors, 1)
				continue
			}
			if err := o.Restore(data); err != nil {
				atomic.AddInt64(&snapshotErrors, 1)
			}
		}
	}()

	wg.Wait()
	runtime.GC()
	t.Logf("concurrent workload panics=%d writer_errors=%d snapshot_errors=%d sample_errors=%d goroutines=%d",
		atomic.LoadInt64(&panics), atomic.LoadInt64(&writerErrors), atomic.LoadInt64(&snapshotErrors),
		atomic.LoadInt64(&sampleErrors), runtime.NumGoroutine())
	if atomic.LoadInt64(&panics) != 0 || atomic.LoadInt64(&snapshotErrors) != 0 {
		t.Fatalf("concurrent stability failure: panics=%d snapshot_errors=%d", panics, snapshotErrors)
	}
}

func TestOceanAcceptanceBoundaryAndMalformedSnapshot(t *testing.T) {
	cfg := oceanAcceptanceConfig()
	o := impl.NewOceanSpectrumCascade(cfg)
	spec := impl.CascadeSpec{
		Index:       0,
		PatchSize:   1,
		MaxDistance: 100,
		Amplitude:   1,
		Waves:       []impl.WaveSpec{{KX: 1, KZ: 0.25, Amplitude: 0.8, PhaseOffset: 0.4}},
	}
	if err := o.AddCascade(spec); err != nil {
		t.Fatalf("AddCascade: %v", err)
	}
	if err := o.BeginStep(1, 12.5); err != nil {
		t.Fatalf("BeginStep: %v", err)
	}
	if _, err := o.Advance(); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	before, err := o.Sample(1.5, -0.75)
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}

	for _, data := range [][]byte{nil, []byte("not-an-ocean-snapshot"), []byte(`{"magic":"bad"}`), []byte(`{"magic":"GSB-OCEAN-SPECTRUM-CASCADE","version":2}`)} {
		if err := o.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error=%v, want ErrBadSnapshot", data, err)
		}
	}
	after, err := o.Sample(1.5, -0.75)
	if err != nil || after != before {
		t.Fatalf("state changed after malformed restore: before=%+v after=%+v err=%v", before, after, err)
	}

	if _, ok := o.Weight(-1); ok {
		t.Fatal("Weight(-1) reported ok")
	}
	if _, ok := o.Weight(99); ok {
		t.Fatal("Weight(99) reported ok")
	}
	if _, ok := o.Phase(0, -1); ok {
		t.Fatal("Phase wave -1 reported ok")
	}
	if _, ok := o.Phase(0, 99); ok {
		t.Fatal("Phase wave 99 reported ok")
	}
	if _, ok := o.Updated(7); ok {
		t.Fatal("Updated cascade 7 reported ok")
	}
	if _, err := o.Sample(math.NaN(), 0); !errors.Is(err, impl.ErrInvalidSample) {
		t.Fatalf("NaN Sample error=%v, want ErrInvalidSample", err)
	}
	if _, err := o.Sample(0, math.Inf(1)); !errors.Is(err, impl.ErrInvalidSample) {
		t.Fatalf("Inf Sample error=%v, want ErrInvalidSample", err)
	}
}

func TestOceanAcceptanceSoakNoMetricDrift(t *testing.T) {
	frames := 2000
	if raw := os.Getenv("OCEAN_SOAK_FRAMES"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			t.Fatalf("invalid OCEAN_SOAK_FRAMES=%q", raw)
		}
		frames = parsed
	}
	scene := newOceanAcceptanceScene(oceanAcceptanceSeed+3, 8, 12, 5)
	o := oceanAcceptanceEngine(t, scene)
	tracker := newOceanMissTracker(len(scene.specs))
	points := scene.points
	var maxOracleError float64
	var maxFrameDuration time.Duration
	var nonFiniteSamples int64

	for frame := 1; frame <= frames; frame++ {
		distance := 4 + float64(frame)*0.08
		samples, elapsed := oceanAcceptanceFrame(t, o, scene, frame, distance, points, tracker)
		if elapsed > maxFrameDuration {
			maxFrameDuration = elapsed
		}
		for i, point := range points {
			oracleHeight := oceanAcceptanceOracleHeight(scene, o, frame, point[0], point[1])
			if oracleError := math.Abs(samples[i].Height - oracleHeight); oracleError > maxOracleError {
				maxOracleError = oracleError
			}
			if !oceanAcceptanceFinite(samples[i].Height) {
				atomic.AddInt64(&nonFiniteSamples, 1)
			}
		}
	}

	worstMiss := 0
	for _, miss := range tracker.maxMiss {
		if miss > worstMiss {
			worstMiss = miss
		}
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	t.Logf("soak frames=%d max_oracle_error=%.3e worst_miss=%d max_frame=%s nonfinite=%d heap_alloc=%dMiB goroutines=%d",
		frames, maxOracleError, worstMiss, maxFrameDuration, nonFiniteSamples, memory.HeapAlloc>>20, runtime.NumGoroutine())
	if worstMiss > 3 || nonFiniteSamples != 0 || maxFrameDuration > 6*time.Millisecond {
		t.Fatalf("soak threshold failed: miss=%d nonfinite=%d max_frame=%s", worstMiss, nonFiniteSamples, maxFrameDuration)
	}
}

func BenchmarkOceanAcceptanceFrameGrid169(b *testing.B) {
	scene := newOceanAcceptanceScene(oceanAcceptanceSeed+4, 8, 12, 13)
	o := impl.NewOceanSpectrumCascade(scene.cfg)
	for _, spec := range scene.specs {
		if err := o.AddCascade(spec); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		step := i + 1
		distance := float64(i%240) * 0.1
		if err := o.BeginStep(step, distance); err != nil {
			b.Fatal(err)
		}
		if _, err := o.Advance(); err != nil {
			b.Fatal(err)
		}
		for _, point := range scene.points {
			if _, err := o.Sample(point[0], point[1]); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkOceanAcceptanceFrameWorstGrid1024Waves128(b *testing.B) {
	scene := newOceanAcceptanceScene(oceanAcceptanceSeed+5, 8, 16, 32)
	o := impl.NewOceanSpectrumCascade(scene.cfg)
	for _, spec := range scene.specs {
		if err := o.AddCascade(spec); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		step := i + 1
		distance := float64(i%240) * 0.1
		if err := o.BeginStep(step, distance); err != nil {
			b.Fatal(err)
		}
		if _, err := o.Advance(); err != nil {
			b.Fatal(err)
		}
		for _, point := range scene.points {
			if _, err := o.Sample(point[0], point[1]); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func fmtSprint(workerID int) string {
	return "reader-" + strconv.Itoa(workerID)
}
