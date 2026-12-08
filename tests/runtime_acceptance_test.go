package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-av-04"
)

func testConfig() impl.ShotConfig {
	return impl.ShotConfig{
		HighThreshold:    0.8,
		LowThreshold:     0.3,
		CandidateRun:     3,
		CandidateWindow:  6,
		MinShotFrames:    5,
		MaxAlignDistance: 4,
		MaxBins:          8,
	}
}

func twoBin(a float64) []float64 {
	if a < 0 {
		a = 0
	}
	if a > 1 {
		a = 1
	}
	return []float64{a, 1 - a}
}

func analyzeRuntime(t testing.TB, s *impl.ShotBoundaryGop, metrics impl.FrameMetrics) impl.FrameVerdict {
	t.Helper()
	verdict, err := s.Analyze(metrics)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	return verdict
}

func TestRuntimeGradualTransitionIsOneEarlyBoundary(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	const prefix = 6
	const dissolve = 12
	const suffix = 12

	for i := 0; i < prefix; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1)})
	}

	crossFrame := -1
	lowCrossFrame := -1
	detectedFrame := -1
	previous := twoBin(1)
	for step := 1; step <= dissolve; step++ {
		histogram := twoBin(float64(dissolve-step) / dissolve)
		verdict := analyzeRuntime(t, s, impl.FrameMetrics{Histogram: histogram})
		difference := 0.0
		for i := range histogram {
			difference += math.Abs(previous[i] - histogram[i])
		}
		cumulative := 1 - float64(dissolve-step)/dissolve
		if crossFrame < 0 && cumulative >= testConfig().HighThreshold {
			crossFrame = s.FrameCount() - 1
		}
		if lowCrossFrame < 0 && cumulative >= testConfig().LowThreshold {
			lowCrossFrame = s.FrameCount() - 1
		}
		if detectedFrame < 0 && verdict.Boundary != 0 {
			detectedFrame = s.FrameCount() - 1
		}
		_ = difference
		previous = histogram
	}
	for i := 0; i < suffix; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(0)})
	}

	if crossFrame < 0 {
		t.Fatal("test did not cross the high threshold")
	}
	if lowCrossFrame < 0 {
		t.Fatal("test did not cross the low threshold")
	}
	if detectedFrame < 0 {
		t.Fatal("gradual transition produced no boundary")
	}
	if detectedFrame-crossFrame > 4 {
		t.Fatalf("detected at frame %d, crossing at %d: latency %d > 4", detectedFrame, crossFrame, detectedFrame-crossFrame)
	}
	if detectedFrame-lowCrossFrame > 4 {
		t.Fatalf("detected at frame %d, low crossing at %d: latency %d > 4", detectedFrame, lowCrossFrame, detectedFrame-lowCrossFrame)
	}
	boundaries := s.Boundaries()
	if len(boundaries) != 1 {
		t.Fatalf("boundaries = %+v, want exactly one for one dissolve", boundaries)
	}
	if got := s.Stats().Boundaries; got != 1 {
		t.Fatalf("stats boundaries = %d, want 1", got)
	}
}

func TestRuntimeGradualTransitionWithHighButStableMotion(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	const prefix = 6
	const dissolve = 12
	const suffix = 12

	for i := 0; i < prefix; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1), EdgeRate: 0.9, Residual: 0.9})
	}
	detected := false
	for step := 1; step <= dissolve; step++ {
		verdict := analyzeRuntime(t, s, impl.FrameMetrics{
			Histogram: twoBin(float64(dissolve-step) / dissolve),
			EdgeRate:  0.9,
			Residual:  0.9,
		})
		detected = detected || verdict.Boundary != 0
	}
	for i := 0; i < suffix; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(0), EdgeRate: 0.9, Residual: 0.9})
	}
	if !detected {
		t.Fatal("high but stable motion suppressed a genuine dissolve")
	}
	if boundaries := s.Boundaries(); len(boundaries) != 1 {
		t.Fatalf("boundaries = %+v, want exactly one", boundaries)
	}
}

func TestRuntimeSingleFrameFlashDoesNotCreateShot(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	for i := 0; i < 10; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1)})
	}
	analyzeRuntime(t, s, impl.FrameMetrics{Histogram: []float64{0.5, 0.5}, EdgeRate: 0.7, Residual: 0.7})
	for i := 0; i < 10; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1)})
	}
	if boundaries := s.Boundaries(); len(boundaries) != 0 {
		t.Fatalf("boundaries = %+v, want none for a one frame flash", boundaries)
	}
}

func TestRuntimeFastPanDoesNotCreateShot(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	for i := 0; i < 20; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1), EdgeRate: 0.05, Residual: 0.05})
	}
	for i := 0; i < 20; i++ {
		histogram := twoBin(1 + 0.01*math.Sin(float64(i)))
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: histogram, EdgeRate: 0.95, Residual: 0.95})
	}
	for i := 0; i < 20; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1), EdgeRate: 0.05, Residual: 0.05})
	}
	if boundaries := s.Boundaries(); len(boundaries) != 0 {
		t.Fatalf("boundaries = %+v, want none for fast pan", boundaries)
	}
}

func TestRuntimeMonotonicPanDriftDoesNotCreateShot(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	for i := 0; i < 20; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1), EdgeRate: 0.05, Residual: 0.05})
	}
	for i := 1; i <= 12; i++ {
		histogram := twoBin(1 - 0.04*float64(i))
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: histogram, EdgeRate: 0.9, Residual: 0.9})
	}
	for i := 0; i < 20; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(0.52), EdgeRate: 0.05, Residual: 0.05})
	}
	if boundaries := s.Boundaries(); len(boundaries) != 0 {
		t.Fatalf("boundaries = %+v, want none for a monotonic pan drift", boundaries)
	}
}

func TestRuntimeFullFlashWithMotionSignatureIsRejected(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	for i := 0; i < 10; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1)})
	}
	analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(0), EdgeRate: 0.95, Residual: 0.95})
	for i := 0; i < 10; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1)})
	}
	if boundaries := s.Boundaries(); len(boundaries) != 0 {
		t.Fatalf("boundaries = %+v, want none for a full-frame flash", boundaries)
	}
}

func TestRuntimeHardCutWithMotionConfirmsOnNextFrame(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	for i := 0; i < 10; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1), EdgeRate: 0.05, Residual: 0.05})
	}
	analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(0), EdgeRate: 0.9, Residual: 0.9})
	verdict := analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(0), EdgeRate: 0.9, Residual: 0.9})
	if verdict.Boundary != 10 {
		t.Fatalf("verdict = %+v, want boundary backfilled to frame 10", verdict)
	}
	for i := 0; i < 10; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(0), EdgeRate: 0.05, Residual: 0.05})
	}
	boundaries := s.Boundaries()
	if len(boundaries) != 1 || boundaries[0].Frame != 10 {
		t.Fatalf("boundaries = %+v, want exactly frame 10", boundaries)
	}
}

func TestRuntimeFiftyHardCutsRemainExact(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	const totalFrames = 2000
	const cutCount = 50

	cutFrames := make(map[int]bool, cutCount)
	cutSpacing := totalFrames / (cutCount + 1)
	for i := 1; i <= cutCount; i++ {
		cutFrames[20+i*cutSpacing] = true
	}

	shot := 0
	for frame := 0; frame < totalFrames; frame++ {
		if cutFrames[frame] {
			shot++
		}
		histogram := twoBin(float64(shot % 2))
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: histogram})
	}

	boundaries := s.Boundaries()
	if len(boundaries) != cutCount {
		t.Fatalf("boundaries = %d, want %d", len(boundaries), cutCount)
	}
	for i, boundary := range boundaries {
		want := 20 + (i+1)*cutSpacing
		if boundary.Frame != want {
			t.Fatalf("boundary %d frame = %d, want %d", i, boundary.Frame, want)
		}
	}
	if stats := s.Stats(); stats.Frames != totalFrames || stats.Judged != totalFrames {
		t.Fatalf("stats = %+v, want every frame judged", stats)
	}
}

func TestRuntimeMixedFlashPanAndHardCuts(t *testing.T) {
	s := impl.NewShotBoundaryGop(testConfig())
	const totalFrames = 2000
	const cutCount = 50

	cutFrames := make(map[int]bool, cutCount)
	cutSpacing := totalFrames / (cutCount + 1)
	for i := 1; i <= cutCount; i++ {
		cutFrames[20+i*cutSpacing] = true
	}
	flashFrames := map[int]bool{40: true, 420: true, 1010: true, 1600: true}

	shot := 0
	for frame := 0; frame < totalFrames; frame++ {
		if cutFrames[frame] {
			shot++
		}
		base := float64(shot % 2)
		metrics := impl.FrameMetrics{Histogram: twoBin(base), EdgeRate: 0.05, Residual: 0.05}

		switch {
		case flashFrames[frame]:
			metrics.Histogram = twoBin(1 - base)
			metrics.EdgeRate = 0.95
			metrics.Residual = 0.95
		case frame >= 200 && frame < 214:
			step := frame - 200
			metrics.Histogram = twoBin(base - 0.02*float64(step))
			metrics.EdgeRate = 0.90
			metrics.Residual = 0.90
		case frame >= 1200 && frame < 1215:
			step := frame - 1200
			metrics.Histogram = twoBin(base - 0.015*float64(step))
			metrics.EdgeRate = 0.90
			metrics.Residual = 0.90
		}
		analyzeRuntime(t, s, metrics)
	}

	boundaries := s.Boundaries()
	if len(boundaries) != cutCount {
		t.Fatalf("boundaries = %d, want %d: %+v", len(boundaries), cutCount, boundaries)
	}
	for i, boundary := range boundaries {
		want := 20 + (i+1)*cutSpacing
		if boundary.Frame != want {
			t.Fatalf("boundary %d frame = %d, want %d", i, boundary.Frame, want)
		}
	}
}

func TestRuntimeConcurrentDetectorsAndSharedInstance(t *testing.T) {
	const workers = 16
	expected := func() []impl.Boundary {
		s := impl.NewShotBoundaryGop(testConfig())
		for i := 0; i < 400; i++ {
			if i > 0 && i%40 == 0 {
				analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(float64((i / 40) % 2))})
			} else {
				analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(float64((i / 40) % 2))})
			}
		}
		return s.Boundaries()
	}()

	var wg sync.WaitGroup
	problems := make(chan string, workers)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := impl.NewShotBoundaryGop(testConfig())
			for i := 0; i < 400; i++ {
				histogram := twoBin(float64((i / 40) % 2))
				if _, err := s.Analyze(impl.FrameMetrics{Histogram: histogram}); err != nil {
					problems <- err.Error()
					return
				}
			}
			if got := s.Boundaries(); !reflect.DeepEqual(got, expected) {
				problems <- "concurrent replay diverged"
			}
		}()
	}
	wg.Wait()
	close(problems)
	for message := range problems {
		t.Fatal(message)
	}

	shared := impl.NewShotBoundaryGop(testConfig())
	sharedProblems := make(chan string, workers)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 400; i++ {
				histogram := twoBin(float64((i / 40) % 2))
				_, err := shared.Analyze(impl.FrameMetrics{Histogram: histogram})
				if err != nil {
					sharedProblems <- err.Error()
					return
				}
				_, _ = shared.Candidate()
				_, _ = shared.Snapshot()
			}
		}()
	}
	wg.Wait()
	close(sharedProblems)
	for message := range sharedProblems {
		t.Fatal(message)
	}
	if shared.FrameCount() != workers*400 {
		t.Fatalf("shared frame count = %d, want %d", shared.FrameCount(), workers*400)
	}
}

func TestRuntimeEdgeCasesDoNotRegress(t *testing.T) {
	cfg := testConfig()
	s := impl.NewShotBoundaryGop(cfg)

	skipped := analyzeRuntime(t, s, impl.FrameMetrics{})
	if !skipped.Skipped {
		t.Fatalf("empty histogram verdict = %+v, want skipped", skipped)
	}
	analyzeRuntime(t, s, impl.FrameMetrics{Histogram: []float64{0, 0}})
	analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1)})
	for i := 0; i < 4; i++ {
		analyzeRuntime(t, s, impl.FrameMetrics{Histogram: twoBin(1)})
	}
	if len(s.Boundaries()) != 0 {
		t.Fatalf("duplicates produced boundaries: %+v", s.Boundaries())
	}

	before := s.Stats()
	for _, histogram := range [][]float64{{math.NaN(), 1}, {-1, 2}, {math.Inf(1), 1}} {
		if _, err := s.Analyze(impl.FrameMetrics{Histogram: histogram}); !errors.Is(err, impl.ErrInvalidMetrics) {
			t.Fatalf("invalid metrics error = %v, want ErrInvalidMetrics", err)
		}
	}
	if s.Stats() != before {
		t.Fatalf("invalid metrics mutated state: %+v -> %+v", before, s.Stats())
	}

	badConfigs := []impl.ShotConfig{
		{},
		{HighThreshold: math.NaN(), LowThreshold: 0.1, CandidateRun: 1, CandidateWindow: 1, MaxBins: 1},
		{HighThreshold: 0.8, LowThreshold: 0.3, CandidateRun: 0, CandidateWindow: 1, MaxBins: 1},
		{HighThreshold: 0.8, LowThreshold: 0.3, CandidateRun: 1, CandidateWindow: 0, MaxBins: 1},
		{HighThreshold: 0.8, LowThreshold: 0.3, CandidateRun: 1, CandidateWindow: 1, MaxBins: 0},
	}
	for _, cfg := range badConfigs {
		if _, err := impl.NewShotBoundaryGop(cfg).Analyze(impl.FrameMetrics{Histogram: twoBin(1)}); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("config %+v error = %v, want ErrInvalidConfig", cfg, err)
		}
	}

	restored := impl.NewShotBoundaryGop(cfg)
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v", err)
	}
	if err := restored.Restore([]byte(`{"version":1}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty snapshot error = %v", err)
	}

	legacy := impl.NewShotBoundaryGop(cfg)
	analyzeRuntime(t, legacy, impl.FrameMetrics{Histogram: twoBin(1)})
	analyzeRuntime(t, legacy, impl.FrameMetrics{Histogram: twoBin(0)})
	data, err := legacy.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored = impl.NewShotBoundaryGop(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore boundary state: %v", err)
	}
	if !reflect.DeepEqual(restored.Boundaries(), legacy.Boundaries()) {
		t.Fatalf("restored boundaries = %+v, want %+v", restored.Boundaries(), legacy.Boundaries())
	}
}

func TestRuntimeSnapshotRestoreMatchesLiveReplay(t *testing.T) {
	cfg := testConfig()
	live := impl.NewShotBoundaryGop(cfg)
	restored := impl.NewShotBoundaryGop(cfg)

	state := uint64(0x12345678)
	next := func() float64 {
		state = state*6364136223846793005 + 1442695040888963407
		return float64((state >> 33) % 1000)
	}

	for frame := 0; frame < 600; frame++ {
		metrics := impl.FrameMetrics{
			Histogram: []float64{next() + 1, next() + 1, next() + 1, next() + 1},
			EdgeRate:  next() / 1000,
			Residual:  next() / 1000,
			KeyFrame:  next() < 40,
		}
		if frame%37 == 0 {
			metrics.EdgeRate = 0.95
			metrics.Residual = 0.95
		}
		if frame%53 == 0 {
			metrics.Histogram = []float64{1, 0, 0, 0}
		}

		liveSnapshot, err := live.Snapshot()
		if err != nil {
			t.Fatalf("snapshot at %d: %v", frame, err)
		}
		if err := restored.Restore(liveSnapshot); err != nil {
			t.Fatalf("restore at %d: %v", frame, err)
		}

		liveVerdict, liveErr := live.Analyze(metrics)
		restoredVerdict, restoredErr := restored.Analyze(metrics)
		if liveErr != nil || restoredErr != nil {
			t.Fatalf("analyze at %d: live %v restored %v", frame, liveErr, restoredErr)
		}
		if liveVerdict != restoredVerdict {
			t.Fatalf("verdict at %d: live %+v restored %+v", frame, liveVerdict, restoredVerdict)
		}
		if live.Stats() != restored.Stats() || live.LastScore() != restored.LastScore() ||
			live.FrameCount() != restored.FrameCount() {
			t.Fatalf("state mismatch at %d: live %+v restored %+v", frame, live.Stats(), restored.Stats())
		}
		if !reflect.DeepEqual(live.Boundaries(), restored.Boundaries()) ||
			!reflect.DeepEqual(live.KeyFrames(), restored.KeyFrames()) {
			t.Fatalf("boundary/key frame mismatch at %d", frame)
		}
		liveCandidate, liveOpen := live.Candidate()
		restoredCandidate, restoredOpen := restored.Candidate()
		if liveCandidate != restoredCandidate || liveOpen != restoredOpen {
			t.Fatalf("candidate mismatch at %d: %d/%v vs %d/%v", frame, liveCandidate, liveOpen, restoredCandidate, restoredOpen)
		}
	}
}
