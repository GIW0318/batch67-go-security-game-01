package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-rhythm-note-judge"
)

func testRhythmConfig() impl.RhythmConfig {
	return impl.RhythmConfig{
		MaxCharts:     8,
		MaxNotes:      16,
		PerfectWindow: 10,
		GoodWindow:    30,
	}
}

func newTestJudge(t *testing.T) *impl.RhythmJudge {
	t.Helper()
	return impl.NewRhythmJudge(testRhythmConfig())
}

func loadTestChart(t *testing.T, j *impl.RhythmJudge, id string, times []int64) impl.ChartView {
	t.Helper()
	chart, err := j.LoadChart(id, times)
	if err != nil {
		t.Fatalf("LoadChart(%q) failed: %v", id, err)
	}
	return chart
}

func startTestChart(t *testing.T, j *impl.RhythmJudge, id string) impl.ChartView {
	t.Helper()
	chart, err := j.StartChart(id)
	if err != nil {
		t.Fatalf("StartChart(%q) failed: %v", id, err)
	}
	return chart
}

func TestLoadChartCreatesNotes(t *testing.T) {
	j := newTestJudge(t)
	chart := loadTestChart(t, j, "chart-1", []int64{100, 200, 300})
	if chart.ID != "chart-1" || chart.Notes != 3 || chart.Judged != 0 || chart.State != impl.ChartReady ||
		chart.Combo != 0 || chart.Score != 0 {
		t.Fatalf("chart = %+v, want a ready three-note chart", chart)
	}
	stored, ok := j.Chart("chart-1")
	if !ok || stored.Notes != 3 || stored.State != impl.ChartReady {
		t.Fatalf("stored chart = %+v/%v, want the ready chart", stored, ok)
	}
	if got := j.NoteCount("chart-1"); got != 3 {
		t.Fatalf("note count = %d, want 3", got)
	}
	if stats := j.Stats(); stats.Charts != 1 || stats.Notes != 3 {
		t.Fatalf("stats = %+v, want one chart with three notes", stats)
	}
}

func TestConfigureReplacesJudgeBounds(t *testing.T) {
	j := newTestJudge(t)
	cfg := impl.RhythmConfig{
		MaxCharts:     12,
		MaxNotes:      24,
		PerfectWindow: 8,
		GoodWindow:    24,
	}
	if err := j.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := j.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		times := make([]int64, 2)
		times[0] = 100
		times[1] = 200
		loadTestChart(t, j, fmt.Sprintf("chart-cfg-%02d", i), times)
	}
	if stats := j.Stats(); stats.Charts != 12 {
		t.Fatalf("stats = %+v, want twelve charts", stats)
	}
}

func TestStartChartBeginsPlay(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	chart := startTestChart(t, j, "chart-1")
	if chart.State != impl.ChartPlaying {
		t.Fatalf("chart = %+v, want playing", chart)
	}
	if _, err := j.StartChart("chart-1"); !errors.Is(err, impl.ErrChartRunning) {
		t.Fatalf("repeat start error = %v, want ErrChartRunning", err)
	}
}

func TestJudgePerfectNoteScores(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	startTestChart(t, j, "chart-1")
	judgement, err := j.Judge("chart-1", 0, 5)
	if err != nil {
		t.Fatalf("Judge failed: %v", err)
	}
	if judgement.ChartID != "chart-1" || judgement.Index != 0 || judgement.Offset != 5 ||
		judgement.Grade != impl.GradePerfect || judgement.Combo != 1 {
		t.Fatalf("judgement = %+v, want a perfect note at combo one", judgement)
	}
	if got := j.Score("chart-1"); got != 100 {
		t.Fatalf("score = %d, want 100", got)
	}
	if got := j.Combo("chart-1"); got != 1 {
		t.Fatalf("combo = %d, want 1", got)
	}
	if got := j.JudgedCount("chart-1"); got != 1 {
		t.Fatalf("judged count = %d, want 1", got)
	}
	if stats := j.Stats(); stats.Perfect != 1 || stats.Good != 0 {
		t.Fatalf("stats = %+v, want one perfect note", stats)
	}
}

func TestJudgeGoodNoteScoresLess(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	startTestChart(t, j, "chart-1")
	judgement, err := j.Judge("chart-1", 0, 20)
	if err != nil {
		t.Fatalf("Judge failed: %v", err)
	}
	if judgement.Grade != impl.GradeGood || judgement.Combo != 1 {
		t.Fatalf("judgement = %+v, want a good note at combo one", judgement)
	}
	if got := j.Score("chart-1"); got != 50 {
		t.Fatalf("score = %d, want 50", got)
	}
	if stats := j.Stats(); stats.Good != 1 || stats.Perfect != 0 {
		t.Fatalf("stats = %+v, want one good note", stats)
	}
}

func TestMissBreaksCombo(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200, 300})
	startTestChart(t, j, "chart-1")
	if _, err := j.Judge("chart-1", 0, 0); err != nil {
		t.Fatalf("first judge failed: %v", err)
	}
	judgement, err := j.Miss("chart-1", 1)
	if err != nil {
		t.Fatalf("Miss failed: %v", err)
	}
	if judgement.Grade != impl.GradeMiss || judgement.Combo != 0 {
		t.Fatalf("judgement = %+v, want a miss resetting the combo", judgement)
	}
	if got := j.Combo("chart-1"); got != 0 {
		t.Fatalf("combo = %d, want 0", got)
	}
	if got := j.MaxCombo("chart-1"); got != 1 {
		t.Fatalf("max combo = %d, want 1", got)
	}
	if got := j.Score("chart-1"); got != 100 {
		t.Fatalf("score = %d, want the previous 100", got)
	}
	if stats := j.Stats(); stats.Miss != 1 || stats.Perfect != 1 {
		t.Fatalf("stats = %+v, want one miss and one perfect", stats)
	}
}

func TestFullJudgementFinishesChart(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	startTestChart(t, j, "chart-1")
	if _, err := j.Judge("chart-1", 0, 0); err != nil {
		t.Fatalf("first judge failed: %v", err)
	}
	if _, err := j.Judge("chart-1", 1, 2); err != nil {
		t.Fatalf("second judge failed: %v", err)
	}
	chart, ok := j.Chart("chart-1")
	if !ok || chart.State != impl.ChartFinished || chart.Judged != 2 || chart.MaxCombo != 2 {
		t.Fatalf("chart = %+v/%v, want a finished chart with a two-note combo", chart, ok)
	}
	if got := j.Accuracy("chart-1"); got != 100 {
		t.Fatalf("accuracy = %d, want 100", got)
	}
	if _, err := j.Judge("chart-1", 0, 0); !errors.Is(err, impl.ErrChartFinished) {
		t.Fatalf("judge after finish error = %v, want ErrChartFinished", err)
	}
}

func TestJudgeRejectsDuplicate(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	startTestChart(t, j, "chart-1")
	if _, err := j.Judge("chart-1", 0, 0); err != nil {
		t.Fatalf("first judge failed: %v", err)
	}
	if _, err := j.Judge("chart-1", 0, 5); !errors.Is(err, impl.ErrAlreadyJudged) {
		t.Fatalf("duplicate judge error = %v, want ErrAlreadyJudged", err)
	}
	if got := j.Score("chart-1"); got != 100 {
		t.Fatalf("score = %d, want 100 after the rejected duplicate", got)
	}
	if got := j.MaxCombo("chart-1"); got != 1 {
		t.Fatalf("max combo = %d, want 1", got)
	}
}

func TestJudgeRejectsOutsideWindow(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	startTestChart(t, j, "chart-1")
	if _, err := j.Judge("chart-1", 0, 31); !errors.Is(err, impl.ErrOutOfWindow) {
		t.Fatalf("outside window error = %v, want ErrOutOfWindow", err)
	}
	if _, err := j.Judge("chart-1", 0, -31); !errors.Is(err, impl.ErrOutOfWindow) {
		t.Fatalf("negative outside window error = %v, want ErrOutOfWindow", err)
	}
	if got := j.JudgedCount("chart-1"); got != 0 {
		t.Fatalf("judged count = %d, want 0", got)
	}
	if got := j.Score("chart-1"); got != 0 {
		t.Fatalf("score = %d, want 0", got)
	}
}

func TestJudgeRejectsUnknownNote(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	startTestChart(t, j, "chart-1")
	if _, err := j.Judge("chart-1", 5, 0); !errors.Is(err, impl.ErrNoteNotFound) {
		t.Fatalf("unknown note error = %v, want ErrNoteNotFound", err)
	}
	if _, err := j.Miss("chart-1", -1); !errors.Is(err, impl.ErrNoteNotFound) {
		t.Fatalf("negative note error = %v, want ErrNoteNotFound", err)
	}
	if _, err := j.Judge("chart-missing", 0, 0); !errors.Is(err, impl.ErrChartNotFound) {
		t.Fatalf("unknown chart error = %v, want ErrChartNotFound", err)
	}
	if stats := j.Stats(); stats.Rejections != 3 || stats.Perfect != 0 || stats.Miss != 0 {
		t.Fatalf("stats = %+v, want three rejections and no outcomes", stats)
	}
}

func TestLoadChartEnforcesChartCap(t *testing.T) {
	cfg := testRhythmConfig()
	cfg.MaxCharts = 2
	j := impl.NewRhythmJudge(cfg)
	loadTestChart(t, j, "chart-1", []int64{100})
	loadTestChart(t, j, "chart-2", []int64{100})
	if _, err := j.LoadChart("chart-3", []int64{100}); !errors.Is(err, impl.ErrChartCap) {
		t.Fatalf("chart cap error = %v, want ErrChartCap", err)
	}
	if stats := j.Stats(); stats.Charts != 2 {
		t.Fatalf("stats = %+v, want two charts", stats)
	}
}

func TestLoadChartEnforcesNoteCap(t *testing.T) {
	cfg := testRhythmConfig()
	cfg.MaxNotes = 2
	j := impl.NewRhythmJudge(cfg)
	if _, err := j.LoadChart("chart-1", []int64{100, 200, 300}); !errors.Is(err, impl.ErrNoteCap) {
		t.Fatalf("note cap error = %v, want ErrNoteCap", err)
	}
	if got := j.NoteCount("chart-1"); got != 0 {
		t.Fatalf("note count = %d, want 0 after the rejected chart", got)
	}
}

func TestSnapshotRestoresJudgements(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200, 300})
	startTestChart(t, j, "chart-1")
	if _, err := j.Judge("chart-1", 0, 0); err != nil {
		t.Fatalf("perfect judge failed: %v", err)
	}
	if _, err := j.Miss("chart-1", 1); err != nil {
		t.Fatalf("miss failed: %v", err)
	}
	data, err := j.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRhythmJudge(testRhythmConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	chart, ok := restored.Chart("chart-1")
	if !ok || chart.Judged != 2 || chart.Score != 100 || chart.State != impl.ChartPlaying {
		t.Fatalf("restored chart = %+v/%v, want two judged notes and 100 score", chart, ok)
	}
	if got := restored.MaxCombo("chart-1"); got != 1 {
		t.Fatalf("max combo = %d, want 1", got)
	}
	if _, err := restored.Judge("chart-1", 2, 20); err != nil {
		t.Fatalf("judge after restore failed: %v", err)
	}
	if chart, ok := restored.Chart("chart-1"); !ok || chart.State != impl.ChartFinished {
		t.Fatalf("chart after final judge = %+v/%v, want finished", chart, ok)
	}
	if got := restored.Accuracy("chart-1"); got != 50 {
		t.Fatalf("accuracy = %d, want 50 from one perfect, one miss and one good", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	j := newTestJudge(t)
	loadTestChart(t, j, "chart-1", []int64{100, 200})
	startTestChart(t, j, "chart-1")
	if _, err := j.Judge("chart-1", 0, 0); err != nil {
		t.Fatalf("judge failed: %v", err)
	}
	data, err := j.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := j.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := j.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := j.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	chart, ok := j.Chart("chart-1")
	if !ok || chart.Judged != 1 || chart.Score != 100 || chart.State != impl.ChartPlaying {
		t.Fatalf("chart after rejected restore = %+v/%v, want the untouched judged note", chart, ok)
	}
}

func TestConcurrentDistinctChartsAreIsolated(t *testing.T) {
	cfg := testRhythmConfig()
	cfg.MaxCharts = 16
	j := impl.NewRhythmJudge(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		loadTestChart(t, j, fmt.Sprintf("chart-%02d", i), []int64{100})
		startTestChart(t, j, fmt.Sprintf("chart-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = j.Judge(fmt.Sprintf("chart-%02d", i), 0, 0)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("chart %d judge failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		chart, ok := j.Chart(fmt.Sprintf("chart-%02d", i))
		if !ok || chart.State != impl.ChartFinished || chart.Score != 100 || chart.MaxCombo != 1 {
			t.Fatalf("chart %d = %+v/%v, want a finished perfect chart", i, chart, ok)
		}
	}
	if stats := j.Stats(); stats.Perfect != workers || stats.Good != 0 || stats.Miss != 0 {
		t.Fatalf("stats = %+v, want %d perfect notes", stats, workers)
	}
}
