package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-race-checkpoint-splits"
)

func testRaceConfig() impl.RaceConfig {
	return impl.RaceConfig{
		MaxTracks:      8,
		MaxRuns:        8,
		MaxCheckpoints: 5,
		MaxLaps:        3,
	}
}

func newTestRaceLedger(t *testing.T) *impl.RaceSplitLedger {
	t.Helper()
	return impl.NewRaceSplitLedger(testRaceConfig())
}

func addTestTrack(t *testing.T, l *impl.RaceSplitLedger, id string, checkpoints, laps int) impl.Track {
	t.Helper()
	track, err := l.AddTrack(id, "circuit", checkpoints, laps)
	if err != nil {
		t.Fatalf("AddTrack(%q) failed: %v", id, err)
	}
	return track
}

func startTestRun(t *testing.T, l *impl.RaceSplitLedger, id, trackID, racer string, at int64) impl.Run {
	t.Helper()
	run, err := l.StartRun(id, trackID, racer, at)
	if err != nil {
		t.Fatalf("StartRun(%q) failed: %v", id, err)
	}
	return run
}

func passTestCheckpoint(t *testing.T, l *impl.RaceSplitLedger, id string, checkpoint int, at int64) impl.Split {
	t.Helper()
	split, err := l.PassCheckpoint(id, checkpoint, at)
	if err != nil {
		t.Fatalf("PassCheckpoint(%q, %d) failed: %v", id, checkpoint, err)
	}
	return split
}

func TestAddTrackRecordsDefinition(t *testing.T) {
	l := newTestRaceLedger(t)
	track := addTestTrack(t, l, "track-1", 2, 2)
	if track.ID != "track-1" || track.Name != "circuit" || track.Checkpoints != 2 || track.Laps != 2 {
		t.Fatalf("track = %+v, want a two-checkpoint two-lap circuit", track)
	}
	stored, ok := l.Track("track-1")
	if !ok || stored.Checkpoints != 2 || stored.Laps != 2 {
		t.Fatalf("stored track = %+v/%v, want the circuit", stored, ok)
	}
	if tracks := l.Tracks(); len(tracks) != 1 {
		t.Fatalf("tracks = %+v, want one", tracks)
	}
	if stats := l.Stats(); stats.Tracks != 1 || stats.Runs != 0 {
		t.Fatalf("stats = %+v, want one track and no runs", stats)
	}
}

func TestConfigureReplacesRaceBounds(t *testing.T) {
	l := newTestRaceLedger(t)
	cfg := impl.RaceConfig{
		MaxTracks:      12,
		MaxRuns:        12,
		MaxCheckpoints: 8,
		MaxLaps:        4,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		addTestTrack(t, l, fmt.Sprintf("track-cfg-%02d", i), 2, 1)
	}
	if stats := l.Stats(); stats.Tracks != 12 {
		t.Fatalf("stats = %+v, want twelve tracks", stats)
	}
}

func TestStartRunBeginsFirstLap(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	run := startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	if run.ID != "run-1" || run.TrackID != "track-1" || run.Racer != "alice" ||
		run.Lap != 1 || run.NextCheckpoint != 0 || run.State != impl.RunRunning ||
		run.Elapsed != 0 || run.BestLap != 0 {
		t.Fatalf("run = %+v, want a fresh run on lap one", run)
	}
	if active := l.ActiveRuns(); len(active) != 1 || active[0] != "run-1" {
		t.Fatalf("active = %+v, want run-1", active)
	}
	if stats := l.Stats(); stats.Runs != 1 || stats.Splits != 0 {
		t.Fatalf("stats = %+v, want one run with no splits", stats)
	}
}

func TestPassCheckpointRecordsSplit(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	split := passTestCheckpoint(t, l, "run-1", 0, 1010)
	if split.RunID != "run-1" || split.Lap != 1 || split.Checkpoint != 0 || split.At != 1010 || split.Split != 10 {
		t.Fatalf("split = %+v, want checkpoint zero split after ten ticks", split)
	}
	if got := l.NextCheckpoint("run-1"); got != 1 {
		t.Fatalf("next checkpoint = %d, want 1", got)
	}
	if got := l.Elapsed("run-1"); got != 10 {
		t.Fatalf("elapsed = %d, want 10", got)
	}
	stored, ok := l.SplitAt("run-1", 1, 0)
	if !ok || stored.Split != 10 {
		t.Fatalf("stored split = %+v/%v, want the ten-tick split", stored, ok)
	}
	if splits := l.Splits("run-1"); len(splits) != 1 {
		t.Fatalf("splits = %+v, want one", splits)
	}
}

func TestPassAllCheckpointsAdvancesLap(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	passTestCheckpoint(t, l, "run-1", 0, 1010)
	split := passTestCheckpoint(t, l, "run-1", 1, 1030)
	if split.Split != 20 || split.Lap != 1 || split.Checkpoint != 1 {
		t.Fatalf("split = %+v, want the second lap-one checkpoint after twenty ticks", split)
	}
	run, ok := l.Run("run-1")
	if !ok || run.Lap != 2 || run.NextCheckpoint != 0 || run.BestLap != 30 || run.Elapsed != 30 || run.State != impl.RunRunning {
		t.Fatalf("run = %+v/%v, want lap two with a thirty-tick best lap", run, ok)
	}
	if got := l.BestLap("run-1"); got != 30 {
		t.Fatalf("best lap = %d, want 30", got)
	}
	if got := l.Lap("run-1"); got != 2 {
		t.Fatalf("lap = %d, want 2", got)
	}
}

func TestFinishRunClosesFinalLap(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	passTestCheckpoint(t, l, "run-1", 0, 1010)
	passTestCheckpoint(t, l, "run-1", 1, 1030)
	passTestCheckpoint(t, l, "run-1", 0, 1050)
	passTestCheckpoint(t, l, "run-1", 1, 1080)
	run, ok := l.Run("run-1")
	if !ok || run.State != impl.RunReady || run.Elapsed != 80 {
		t.Fatalf("run = %+v/%v, want ready at eighty ticks", run, ok)
	}
	finished, err := l.FinishRun("run-1", 1090)
	if err != nil {
		t.Fatalf("FinishRun failed: %v", err)
	}
	if finished.State != impl.RunFinished || finished.Elapsed != 90 {
		t.Fatalf("run = %+v, want finished at ninety ticks", finished)
	}
	if got := l.TrackBest("track-1"); got != 30 {
		t.Fatalf("track best = %d, want 30", got)
	}
	if finishedRuns := l.FinishedRuns(); len(finishedRuns) != 1 || finishedRuns[0] != "run-1" {
		t.Fatalf("finished = %+v, want run-1", finishedRuns)
	}
	if stats := l.Stats(); stats.Finished != 1 || stats.Splits != 4 {
		t.Fatalf("stats = %+v, want one finished run with four splits", stats)
	}
}

func TestAbandonRunStopsWithoutBest(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	passTestCheckpoint(t, l, "run-1", 0, 1010)
	run, err := l.AbandonRun("run-1")
	if err != nil {
		t.Fatalf("AbandonRun failed: %v", err)
	}
	if run.State != impl.RunAbandoned {
		t.Fatalf("run = %+v, want abandoned", run)
	}
	if got := l.BestLap("run-1"); got != 0 {
		t.Fatalf("best lap = %d, want 0", got)
	}
	if active := l.ActiveRuns(); len(active) != 0 {
		t.Fatalf("active = %+v, want none", active)
	}
	if stats := l.Stats(); stats.Abandoned != 1 || stats.Finished != 0 {
		t.Fatalf("stats = %+v, want one abandoned run", stats)
	}
}

func TestPassCheckpointRejectsOutOfOrder(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	if _, err := l.PassCheckpoint("run-1", 1, 1010); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("out of order error = %v, want ErrOutOfOrder", err)
	}
	if got := l.NextCheckpoint("run-1"); got != 0 {
		t.Fatalf("next checkpoint = %d, want 0", got)
	}
	if splits := l.Splits("run-1"); len(splits) != 0 {
		t.Fatalf("splits = %+v, want none", splits)
	}
	passTestCheckpoint(t, l, "run-1", 0, 1010)
	if _, err := l.PassCheckpoint("run-1", 0, 1020); !errors.Is(err, impl.ErrAlreadyPassed) {
		t.Fatalf("already passed error = %v, want ErrAlreadyPassed", err)
	}
}

func TestStartRunRejectsUnknownTrack(t *testing.T) {
	l := newTestRaceLedger(t)
	if _, err := l.StartRun("run-1", "track-missing", "alice", 1000); !errors.Is(err, impl.ErrTrackNotFound) {
		t.Fatalf("unknown track error = %v, want ErrTrackNotFound", err)
	}
	if stats := l.Stats(); stats.Runs != 0 {
		t.Fatalf("stats = %+v, want no runs", stats)
	}
}

func TestFinishRunRejectsIncompleteRun(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	passTestCheckpoint(t, l, "run-1", 0, 1010)
	if _, err := l.FinishRun("run-1", 1020); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("incomplete finish error = %v, want ErrNotReady", err)
	}
	if run, ok := l.Run("run-1"); !ok || run.State != impl.RunRunning || run.Lap != 1 {
		t.Fatalf("run = %+v/%v, want the untouched running run", run, ok)
	}
	if stats := l.Stats(); stats.Finished != 0 {
		t.Fatalf("stats = %+v, want no finished run", stats)
	}
}

func TestAddTrackEnforcesTrackCap(t *testing.T) {
	cfg := testRaceConfig()
	cfg.MaxTracks = 2
	l := impl.NewRaceSplitLedger(cfg)
	addTestTrack(t, l, "track-1", 2, 1)
	addTestTrack(t, l, "track-2", 2, 1)
	if _, err := l.AddTrack("track-3", "circuit", 2, 1); !errors.Is(err, impl.ErrTrackCap) {
		t.Fatalf("track cap error = %v, want ErrTrackCap", err)
	}
	if stats := l.Stats(); stats.Tracks != 2 {
		t.Fatalf("stats = %+v, want two tracks", stats)
	}
}

func TestStartRunEnforcesRunCap(t *testing.T) {
	cfg := testRaceConfig()
	cfg.MaxRuns = 2
	l := impl.NewRaceSplitLedger(cfg)
	addTestTrack(t, l, "track-1", 2, 1)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	startTestRun(t, l, "run-2", "track-1", "bob", 1000)
	if _, err := l.StartRun("run-3", "track-1", "carol", 1000); !errors.Is(err, impl.ErrRunCap) {
		t.Fatalf("run cap error = %v, want ErrRunCap", err)
	}
	if stats := l.Stats(); stats.Runs != 2 {
		t.Fatalf("stats = %+v, want two runs", stats)
	}
}

func TestSnapshotRestoresRunAndSplits(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	passTestCheckpoint(t, l, "run-1", 0, 1010)
	passTestCheckpoint(t, l, "run-1", 1, 1030)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRaceSplitLedger(testRaceConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	run, ok := restored.Run("run-1")
	if !ok || run.Lap != 2 || run.NextCheckpoint != 0 || run.BestLap != 30 || run.Elapsed != 30 {
		t.Fatalf("restored run = %+v/%v, want lap two with a thirty-tick best lap", run, ok)
	}
	first, ok := restored.SplitAt("run-1", 1, 0)
	if !ok || first.Split != 10 {
		t.Fatalf("restored split = %+v/%v, want the first ten-tick split", first, ok)
	}
	split := passTestCheckpoint(t, restored, "run-1", 0, 1050)
	if split.Split != 20 {
		t.Fatalf("split = %+v, want twenty ticks from the lap start", split)
	}
	passTestCheckpoint(t, restored, "run-1", 1, 1080)
	if _, err := restored.FinishRun("run-1", 1090); err != nil {
		t.Fatalf("FinishRun after restore failed: %v", err)
	}
	if got := restored.TrackBest("track-1"); got != 30 {
		t.Fatalf("track best = %d, want 30", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestRaceLedger(t)
	addTestTrack(t, l, "track-1", 2, 2)
	startTestRun(t, l, "run-1", "track-1", "alice", 1000)
	passTestCheckpoint(t, l, "run-1", 0, 1010)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	run, ok := l.Run("run-1")
	if !ok || run.NextCheckpoint != 1 || run.Lap != 1 {
		t.Fatalf("run after rejected restore = %+v/%v, want the untouched run", run, ok)
	}
	if splits := l.Splits("run-1"); len(splits) != 1 {
		t.Fatalf("splits after rejected restore = %+v, want one", splits)
	}
}

func TestConcurrentDistinctRunsAreIsolated(t *testing.T) {
	cfg := testRaceConfig()
	cfg.MaxRuns = 16
	l := impl.NewRaceSplitLedger(cfg)
	addTestTrack(t, l, "track-1", 2, 2)
	const workers = 8
	for i := 0; i < workers; i++ {
		startTestRun(t, l, fmt.Sprintf("run-%02d", i), "track-1", fmt.Sprintf("racer-%02d", i), 1000)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.PassCheckpoint(fmt.Sprintf("run-%02d", i), 0, 1010)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("run %d checkpoint failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		run, ok := l.Run(fmt.Sprintf("run-%02d", i))
		if !ok || run.NextCheckpoint != 1 || run.Elapsed != 10 {
			t.Fatalf("run %d = %+v/%v, want the first checkpoint passed", i, run, ok)
		}
	}
	if stats := l.Stats(); stats.Splits != workers {
		t.Fatalf("stats = %+v, want %d splits", stats, workers)
	}
}
