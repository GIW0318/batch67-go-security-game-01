package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-av-04"
)

func baseShotConfig() impl.ShotConfig {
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

func newShotDetector() *impl.ShotBoundaryGop {
	return impl.NewShotBoundaryGop(baseShotConfig())
}

func hist2(a, b float64) []float64 {
	sum := a + b
	return []float64{a / sum, b / sum}
}

func mustAnalyze(t *testing.T, s *impl.ShotBoundaryGop, f impl.FrameMetrics) impl.FrameVerdict {
	t.Helper()
	verdict, err := s.Analyze(f)
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if verdict.Frame != s.FrameCount()-1 && !verdict.Skipped {
		t.Fatalf("verdict frame = %d, want %d", verdict.Frame, s.FrameCount()-1)
	}
	return verdict
}

func TestInvalidConfigRejected(t *testing.T) {
	cfg := baseShotConfig()
	cfg.HighThreshold = 0.2
	cfg.LowThreshold = 0.5
	s := impl.NewShotBoundaryGop(cfg)
	if _, err := s.Analyze(impl.FrameMetrics{Histogram: hist2(1, 0)}); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("invalid config error = %v, want ErrInvalidConfig", err)
	}
	if s.Config() != cfg {
		t.Fatalf("Config = %+v, want %+v", s.Config(), cfg)
	}
}

func TestSkippedFrameDoesNotParticipate(t *testing.T) {
	s := newShotDetector()
	verdict := mustAnalyze(t, s, impl.FrameMetrics{})
	if !verdict.Skipped {
		t.Fatalf("verdict = %+v, want an empty histogram skipped", verdict)
	}
	if s.FrameCount() != 1 || s.Stats().Skipped != 1 {
		t.Fatalf("frame count = %d skipped = %d, want one skipped frame", s.FrameCount(), s.Stats().Skipped)
	}
	verdict = mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	if verdict.Skipped || verdict.Score != 0 {
		t.Fatalf("first judged verdict = %+v, want score zero", verdict)
	}
	if s.Stats().Judged != 1 {
		t.Fatalf("judged = %d, want 1", s.Stats().Judged)
	}
}

func TestHardCutAboveHighThreshold(t *testing.T) {
	s := newShotDetector()
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	verdict := mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0, 1)})
	if !(verdict.Score > 0.99) {
		t.Fatalf("score = %v, want a full histogram change", verdict.Score)
	}
	if verdict.Boundary != 1 || len(s.Boundaries()) != 1 {
		t.Fatalf("verdict = %+v boundaries = %+v, want one boundary at frame 1", verdict, s.Boundaries())
	}
	if stats := s.Stats(); stats.Boundaries != 1 || stats.Judged != 2 {
		t.Fatalf("stats = %+v, want one boundary and two judged frames", stats)
	}
}

func TestStableContentProducesNoBoundary(t *testing.T) {
	s := newShotDetector()
	for i := 0; i < 5; i++ {
		mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0), EdgeRate: 0.05, Residual: 0.05})
	}
	if len(s.Boundaries()) != 0 {
		t.Fatalf("boundaries = %+v, want none for stable content", s.Boundaries())
	}
	if _, ok := s.Candidate(); ok {
		t.Fatalf("candidate window open for stable content")
	}
}

func TestCandidateRunBackfillsAtStart(t *testing.T) {
	s := newShotDetector()
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	verdict := mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	if verdict.Boundary != 1 {
		t.Fatalf("verdict = %+v, want the boundary backfilled at candidate start 1", verdict)
	}
	boundaries := s.Boundaries()
	if len(boundaries) != 1 || boundaries[0].Frame != 1 {
		t.Fatalf("boundaries = %+v, want exactly frame 1", boundaries)
	}
}

func TestKeyFrameTableTracksFlaggedFrames(t *testing.T) {
	s := newShotDetector()
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0), KeyFrame: true})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0), KeyFrame: true})
	if got, want := s.KeyFrames(), []int{0, 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("key frames = %v, want %v", got, want)
	}
}

func TestLowScoreClearsCandidate(t *testing.T) {
	s := newShotDetector()
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	if _, ok := s.Candidate(); !ok {
		t.Fatalf("candidate not open after one mid score")
	}
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	if _, ok := s.Candidate(); ok {
		t.Fatalf("candidate stayed open after a below-low score")
	}
	if len(s.Boundaries()) != 0 {
		t.Fatalf("boundaries = %+v, want none after the candidate was cleared", s.Boundaries())
	}
}

func TestCandidateWindowExpiryDropsCandidate(t *testing.T) {
	cfg := baseShotConfig()
	cfg.HighThreshold = 0.95
	cfg.LowThreshold = 0.1
	cfg.CandidateRun = 10
	cfg.CandidateWindow = 3
	s := impl.NewShotBoundaryGop(cfg)
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	for i := 0; i < 4; i++ {
		var h []float64
		if i%2 == 0 {
			h = hist2(0.8, 0.2)
		} else {
			h = hist2(1, 0)
		}
		mustAnalyze(t, s, impl.FrameMetrics{Histogram: h})
	}
	if stats := s.Stats(); stats.WindowDrops < 1 {
		t.Fatalf("window drops = %d, want at least one", stats.WindowDrops)
	}
	if len(s.Boundaries()) != 0 {
		t.Fatalf("boundaries = %+v, want none", s.Boundaries())
	}
}

func TestMinimumShotLengthSuppressesCloseBoundaries(t *testing.T) {
	cfg := baseShotConfig()
	cfg.MinShotFrames = 10
	s := impl.NewShotBoundaryGop(cfg)
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0, 1)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0, 1)})
	boundaries := s.Boundaries()
	if len(boundaries) != 1 || boundaries[0].Frame != 1 {
		t.Fatalf("boundaries = %+v, want only the first boundary at frame 1", boundaries)
	}
	if stats := s.Stats(); stats.Suppressed != 2 {
		t.Fatalf("suppressed = %d, want 2", stats.Suppressed)
	}
}

func TestBoundaryAlignsToEarlierKeyFrame(t *testing.T) {
	cfg := baseShotConfig()
	cfg.MinShotFrames = 1
	cfg.MaxAlignDistance = 4
	s := impl.NewShotBoundaryGop(cfg)
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0), KeyFrame: true})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	boundaries := s.Boundaries()
	if len(boundaries) != 1 {
		t.Fatalf("boundaries = %+v, want one", boundaries)
	}
	if boundaries[0].Frame != 0 || !boundaries[0].Aligned || boundaries[0].KeyFrame != 0 {
		t.Fatalf("boundary = %+v, want alignment back to key frame 0", boundaries[0])
	}
	if stats := s.Stats(); stats.Aligned != 1 {
		t.Fatalf("aligned = %d, want 1", stats.Aligned)
	}
}

func TestBoundaryKeepsPositionWhenAlignmentIsTooFar(t *testing.T) {
	cfg := baseShotConfig()
	cfg.MinShotFrames = 1
	cfg.MaxAlignDistance = 2
	s := impl.NewShotBoundaryGop(cfg)
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0), KeyFrame: true})
	for i := 0; i < 9; i++ {
		mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	}
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0, 1)})
	boundaries := s.Boundaries()
	if len(boundaries) != 1 || boundaries[0].Frame != 10 {
		t.Fatalf("boundaries = %+v, want the boundary kept at frame 10", boundaries)
	}
	if boundaries[0].Aligned {
		t.Fatalf("boundary = %+v, want no alignment beyond the distance limit", boundaries[0])
	}
}

func TestStatsAndReset(t *testing.T) {
	s := newShotDetector()
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0), KeyFrame: true})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0, 1)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	if stats := s.Stats(); stats.Frames != 3 || stats.Judged != 3 || stats.Boundaries != 1 {
		t.Fatalf("stats = %+v, want three frames, three judged and one boundary", stats)
	}
	if s.FrameCount() != 3 || len(s.Boundaries()) != 1 {
		t.Fatalf("frame count = %d boundaries = %+v, want three frames and one boundary", s.FrameCount(), s.Boundaries())
	}
	if err := s.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if s.FrameCount() != 0 || s.Stats() != (impl.ShotStats{}) {
		t.Fatalf("state after reset = frame %d stats %+v, want zero", s.FrameCount(), s.Stats())
	}
	if len(s.Boundaries()) != 0 || len(s.KeyFrames()) != 0 || s.LastScore() != 0 {
		t.Fatalf("reset left boundaries=%+v key frames=%+v score=%v", s.Boundaries(), s.KeyFrames(), s.LastScore())
	}
	if _, ok := s.Candidate(); ok {
		t.Fatalf("reset left the candidate window open")
	}
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	if s.FrameCount() != 1 || s.Stats().Judged != 1 {
		t.Fatalf("detector did not resume after reset")
	}
}

func TestSnapshotRestoreContinuesCandidateWindow(t *testing.T) {
	s := newShotDetector()
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newShotDetector()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.FrameCount() != s.FrameCount() {
		t.Fatalf("restored frames = %d, want %d", restored.FrameCount(), s.FrameCount())
	}
	if start, ok := restored.Candidate(); !ok || start != 1 {
		t.Fatalf("restored candidate = %d/%v, want start 1", start, ok)
	}
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	mustAnalyze(t, restored, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	if got, want := restored.Boundaries(), s.Boundaries(); !reflect.DeepEqual(got, want) {
		t.Fatalf("boundaries after restore = %+v, want %+v", got, want)
	}
	if got, want := restored.Stats(), s.Stats(); got != want {
		t.Fatalf("stats after restore = %+v, want %+v", got, want)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	s := newShotDetector()
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	before := s.Stats()
	if err := s.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := s.Restore([]byte("junk")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("junk restore error = %v, want ErrBadSnapshot", err)
	}
	if s.Stats() != before {
		t.Fatalf("stats changed after a rejected snapshot")
	}
	mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(1, 0)})
	verdict := mustAnalyze(t, s, impl.FrameMetrics{Histogram: hist2(0.6, 0.4)})
	if verdict.Boundary != 1 {
		t.Fatalf("verdict after rejected restore = %+v, want the candidate closed at frame 1", verdict)
	}
}

func TestReplayIsDeterministic(t *testing.T) {
	first := newShotDetector()
	second := newShotDetector()
	sequence := []impl.FrameMetrics{
		{Histogram: hist2(1, 0)},
		{Histogram: hist2(0.6, 0.4)},
		{Histogram: hist2(1, 0)},
		{Histogram: hist2(0.6, 0.4)},
		{Histogram: hist2(1, 0)},
		{Histogram: hist2(0, 1)},
		{Histogram: hist2(1, 0), EdgeRate: 0.2, Residual: 0.1},
	}
	for _, frame := range sequence {
		mustAnalyze(t, first, frame)
		mustAnalyze(t, second, frame)
	}
	if got, want := second.Boundaries(), first.Boundaries(); !reflect.DeepEqual(got, want) {
		t.Fatalf("boundaries diverged: %+v vs %+v", got, want)
	}
	if got, want := second.Stats(), first.Stats(); got != want {
		t.Fatalf("stats diverged: %+v vs %+v", got, want)
	}
	if second.FrameCount() != first.FrameCount() {
		t.Fatalf("frame counts diverged: %d vs %d", second.FrameCount(), first.FrameCount())
	}
	if second.LastScore() != first.LastScore() {
		t.Fatalf("last scores diverged: %v vs %v", second.LastScore(), first.LastScore())
	}
	if got, want := second.KeyFrames(), first.KeyFrames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("key frames diverged: %v vs %v", got, want)
	}
}
