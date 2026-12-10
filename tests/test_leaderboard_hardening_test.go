package task

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-game-leaderboard-window"
)

func hardeningTestConfig() impl.LeaderboardConfig {
	return impl.LeaderboardConfig{
		MaxPlayers:      8,
		MaxWindowSize:   4,
		WindowSize:      3,
		MaxScore:        10000,
		MaxBatch:        4,
		SeasonRetention: 1,
	}
}

func hardeningRefreshWindow(t *testing.T, l *impl.LeaderboardWindow) impl.WindowReport {
	t.Helper()
	report, err := l.RefreshWindow()
	if err != nil {
		t.Fatalf("RefreshWindow: %v", err)
	}
	return report
}

func TestHardeningConcurrentSamePlayerSingleAccepted(t *testing.T) {
	cfg := hardeningTestConfig()
	cfg.MaxPlayers = 4
	cfg.MaxWindowSize = 4
	cfg.WindowSize = 2
	l := impl.NewLeaderboardWindow(cfg)

	const goroutines = 128
	start := make(chan struct{})
	var wg sync.WaitGroup
	var accepted int64
	var notImproved int64

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			record, err := l.SubmitScore(impl.Submission{PlayerID: "same-player", Score: 100})
			switch {
			case err == nil:
				atomic.AddInt64(&accepted, 1)
				if record.PlayerID != "same-player" || record.Score != 100 || record.Sequence != 1 {
					t.Errorf("unexpected accepted record: %+v", record)
				}
			case errors.Is(err, impl.ErrNotImproved):
				atomic.AddInt64(&notImproved, 1)
			default:
				t.Errorf("concurrent SubmitScore returned unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if accepted != 1 || notImproved != goroutines-1 {
		t.Fatalf("concurrent outcomes accepted=%d notImproved=%d, want 1 and %d", accepted, notImproved, goroutines-1)
	}
	if got := l.PlayerCount(); got != 1 {
		t.Fatalf("PlayerCount = %d, want one record", got)
	}
	stats := l.Stats()
	if stats.Accepted != 1 || stats.Rejected != goroutines-1 || stats.Submissions != goroutines {
		t.Fatalf("stats = %+v, want one accepted and %d non-improving submissions", stats, goroutines-1)
	}
	record, ok := l.PlayerScore("same-player")
	if !ok || record.Score != 100 || record.State != impl.ScoreActive {
		t.Fatalf("stored record = %+v/%v", record, ok)
	}
	report := hardeningRefreshWindow(t, l)
	if report.Entries != 1 || report.Season != 1 {
		t.Fatalf("window report = %+v, want one season-one entry", report)
	}
	if entries := l.Window(); len(entries) != 1 || entries[0].PlayerID != "same-player" || entries[0].Rank != 1 {
		t.Fatalf("window = %+v, want the single player at rank one", entries)
	}
}

func TestHardeningStaleShrunkWindowSurvivesSnapshot(t *testing.T) {
	cfg := hardeningTestConfig()
	cfg.MaxPlayers = 8
	cfg.MaxWindowSize = 5
	cfg.WindowSize = 3
	l := impl.NewLeaderboardWindow(cfg)
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 200)
	mustSubmitScore(t, l, "player-c", 300)
	mustSubmitScore(t, l, "player-d", 400)
	hardeningRefreshWindow(t, l)

	if err := l.ResizeWindow(1); err != nil {
		t.Fatalf("ResizeWindow(1): %v", err)
	}
	status := l.WindowStatus()
	if status.Size != 1 || status.Entries != 3 || status.Refreshed != true || status.Stale != true {
		t.Fatalf("status after shrink = %+v, want size one with three stale entries", status)
	}
	if entries := l.Window(); len(entries) != 3 || entries[0].PlayerID != "player-d" || entries[2].PlayerID != "player-b" {
		t.Fatalf("stale window after shrink = %+v", entries)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewLeaderboardWindow(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore stale shrunk snapshot: %v", err)
	}
	if got := restored.WindowSize(); got != 1 {
		t.Fatalf("restored WindowSize = %d, want snapshot budget one", got)
	}
	status = restored.WindowStatus()
	if status.Size != 1 || status.Entries != 3 || !status.Refreshed || !status.Stale {
		t.Fatalf("restored status = %+v, want preserved stale three-entry window", status)
	}
	entries := restored.Window()
	if len(entries) != 3 || entries[0].PlayerID != "player-d" || entries[1].PlayerID != "player-c" || entries[2].PlayerID != "player-b" {
		t.Fatalf("restored stale window = %+v", entries)
	}
	report := hardeningRefreshWindow(t, restored)
	if report.Size != 1 || report.Entries != 1 || report.Stale {
		t.Fatalf("refresh after restore = %+v, want one fresh entry", report)
	}
	entries = restored.Window()
	if len(entries) != 1 || entries[0].PlayerID != "player-d" || entries[0].Rank != 1 || entries[0].Score != 400 {
		t.Fatalf("refreshed shrunk window = %+v", entries)
	}
}

func TestHardeningEmptyRefreshSnapshotHasSeasonCounter(t *testing.T) {
	l := impl.NewLeaderboardWindow(hardeningTestConfig())
	if _, err := l.RefreshWindow(); err != nil {
		t.Fatalf("RefreshWindow empty: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := impl.NewLeaderboardWindow(hardeningTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore empty snapshot: %v", err)
	}
	if restored.Season() != 1 || restored.Stats().Season != 1 {
		t.Fatalf("restored season/stat season = %d/%d, want 1/1", restored.Season(), restored.Stats().Season)
	}
	status := restored.WindowStatus()
	if !status.Refreshed || status.Stale || status.Entries != 0 {
		t.Fatalf("restored empty window status = %+v", status)
	}
}
