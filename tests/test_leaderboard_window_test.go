package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-leaderboard-window"
)

func leaderboardTestConfig() impl.LeaderboardConfig {
	return impl.LeaderboardConfig{
		MaxPlayers:      8,
		MaxWindowSize:   4,
		WindowSize:      3,
		MaxScore:        10000,
		MaxBatch:        4,
		SeasonRetention: 1,
	}
}

func mustSubmitScore(t *testing.T, l *impl.LeaderboardWindow, playerID string, score int64) impl.ScoreRecord {
	t.Helper()
	record, err := l.SubmitScore(impl.Submission{PlayerID: playerID, Score: score})
	if err != nil {
		t.Fatalf("SubmitScore(%q, %d): %v", playerID, score, err)
	}
	return record
}

func mustRefreshWindow(t *testing.T, l *impl.LeaderboardWindow) impl.WindowReport {
	t.Helper()
	report, err := l.RefreshWindow()
	if err != nil {
		t.Fatalf("RefreshWindow: %v", err)
	}
	return report
}

func TestConfigureRejectsDegenerateLeaderboardBounds(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	if err := l.Configure(impl.LeaderboardConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	oversized := leaderboardTestConfig()
	oversized.WindowSize = 5
	if err := l.Configure(oversized); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(window above maximum) error = %v, want ErrInvalidArgument", err)
	}
	if got := l.Config(); got.MaxPlayers != 8 || got.MaxWindowSize != 4 || got.WindowSize != 3 || got.MaxScore != 10000 || got.MaxBatch != 4 || got.SeasonRetention != 1 {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
	if got := l.WindowSize(); got != 3 {
		t.Fatalf("WindowSize after rejected configure = %d, want 3", got)
	}
}

func TestConfigureAppliesNewBoundsAndKeepsScores(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 200)
	cfg := impl.LeaderboardConfig{
		MaxPlayers:      2,
		MaxWindowSize:   2,
		WindowSize:      1,
		MaxScore:        500,
		MaxBatch:        2,
		SeasonRetention: 2,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := l.Config(); got.MaxPlayers != 2 || got.MaxWindowSize != 2 || got.WindowSize != 1 || got.MaxScore != 500 || got.MaxBatch != 2 || got.SeasonRetention != 2 {
		t.Fatalf("Config after configure = %+v, want the new bounds", got)
	}
	if got := l.WindowSize(); got != 1 {
		t.Fatalf("WindowSize after configure = %d, want 1", got)
	}
	record, ok := l.PlayerScore("player-a")
	if !ok || record.Score != 100 || record.Season != 1 || record.State != impl.ScoreActive {
		t.Fatalf("player-a after configure = %+v/%v, want the stored score untouched", record, ok)
	}
	if _, err := l.SubmitScore(impl.Submission{PlayerID: "player-c", Score: 50}); !errors.Is(err, impl.ErrScoreCapacity) {
		t.Fatalf("submit at new capacity error = %v, want ErrScoreCapacity", err)
	}
	improved, err := l.SubmitScore(impl.Submission{PlayerID: "player-a", Score: 150})
	if err != nil {
		t.Fatalf("improve at capacity: %v", err)
	}
	if improved.Score != 150 || improved.PlayerID != "player-a" {
		t.Fatalf("improved record = %+v, want player-a at 150", improved)
	}
	if _, err := l.SubmitScore(impl.Submission{PlayerID: "player-b", Score: 600}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("score above new maximum error = %v, want ErrInvalidArgument", err)
	}
}

func TestRotateSeasonExpiresScoresAndAcceptsNewOnes(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 200)
	if got := l.Season(); got != 1 {
		t.Fatalf("Season = %d, want 1", got)
	}
	if got := l.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount = %d, want 2", got)
	}
	if got := l.ExpiredCount(); got != 0 {
		t.Fatalf("ExpiredCount = %d, want 0", got)
	}
	if got := l.RotateSeason(); got != 2 {
		t.Fatalf("RotateSeason = %d, want 2", got)
	}
	if got := l.Season(); got != 2 {
		t.Fatalf("Season after rotation = %d, want 2", got)
	}
	if got := l.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount after rotation = %d, want 0", got)
	}
	if got := l.ExpiredCount(); got != 2 {
		t.Fatalf("ExpiredCount after rotation = %d, want 2", got)
	}
	if got := l.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after rotation = %d, want 2", got)
	}
	stored, ok := l.PlayerScore("player-a")
	if !ok || stored.Score != 100 || stored.Season != 1 || stored.State != impl.ScoreExpired || stored.Sequence != 1 {
		t.Fatalf("player-a after rotation = %+v/%v, want an expired season one score", stored, ok)
	}
	if _, err := l.RankOf("player-a"); !errors.Is(err, impl.ErrSeasonStale) {
		t.Fatalf("rank of expired score error = %v, want ErrSeasonStale", err)
	}
	fresh := mustSubmitScore(t, l, "player-a", 50)
	if fresh.Season != 2 || fresh.State != impl.ScoreActive || fresh.Score != 50 || fresh.Sequence != 3 {
		t.Fatalf("player-a after resubmission = %+v, want an active season two score with sequence 3", fresh)
	}
	if got := l.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount after resubmission = %d, want 1", got)
	}
	if got := l.ExpiredCount(); got != 1 {
		t.Fatalf("ExpiredCount after resubmission = %d, want 1", got)
	}
	if got := l.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after resubmission = %d, want 2", got)
	}
	report := mustRefreshWindow(t, l)
	if report.Season != 2 || report.Entries != 1 {
		t.Fatalf("window report after resubmission = %+v, want one season two entry", report)
	}
}

func TestSubmitScoreKeepsBestScoreForPlayer(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	first := mustSubmitScore(t, l, "player-a", 100)
	if first.PlayerID != "player-a" || first.Score != 100 || first.Season != 1 || first.State != impl.ScoreActive || first.Sequence != 1 {
		t.Fatalf("first record = %+v, want an active 100 at sequence 1", first)
	}
	second := mustSubmitScore(t, l, "player-a", 250)
	if second.Score != 250 || second.Sequence != 2 || second.Season != 1 {
		t.Fatalf("second record = %+v, want 250 at sequence 2", second)
	}
	if _, err := l.SubmitScore(impl.Submission{PlayerID: "player-a", Score: 200}); !errors.Is(err, impl.ErrNotImproved) {
		t.Fatalf("lower score error = %v, want ErrNotImproved", err)
	}
	stored, ok := l.PlayerScore("player-a")
	if !ok || stored.Score != 250 || stored.Sequence != 2 {
		t.Fatalf("stored record = %+v/%v, want 250 at sequence 2", stored, ok)
	}
	stats := l.Stats()
	if stats.Submissions != 3 || stats.Accepted != 2 || stats.Rejected != 1 || stats.Players != 1 || stats.TopScore != 250 {
		t.Fatalf("stats = %+v, want three submissions with two accepted", stats)
	}
}

func TestRankOfOrdersByScoreThenEarlierSequence(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	mustSubmitScore(t, l, "player-a", 300)
	mustSubmitScore(t, l, "player-b", 500)
	mustSubmitScore(t, l, "player-c", 300)
	mustSubmitScore(t, l, "player-d", 500)
	cases := []struct {
		player string
		rank   int
		score  int64
	}{
		{"player-b", 1, 500},
		{"player-d", 2, 500},
		{"player-a", 3, 300},
		{"player-c", 4, 300},
	}
	for _, c := range cases {
		report, err := l.RankOf(c.player)
		if err != nil {
			t.Fatalf("RankOf(%q): %v", c.player, err)
		}
		if report.PlayerID != c.player || report.Rank != c.rank || report.Score != c.score || report.Season != 1 {
			t.Fatalf("RankOf(%q) = %+v, want rank %d at %d", c.player, report, c.rank, c.score)
		}
	}
	top, err := l.Top(2)
	if err != nil {
		t.Fatalf("Top(2): %v", err)
	}
	if len(top) != 2 || top[0].PlayerID != "player-b" || top[0].Rank != 1 || top[1].PlayerID != "player-d" || top[1].Rank != 2 {
		t.Fatalf("Top(2) = %+v, want player-b then player-d", top)
	}
	records := l.Players()
	if len(records) != 4 {
		t.Fatalf("Players length = %d, want 4", len(records))
	}
	order := []string{"player-b", "player-d", "player-a", "player-c"}
	for i, playerID := range order {
		if records[i].PlayerID != playerID {
			t.Fatalf("Players[%d] = %q, want %q", i, records[i].PlayerID, playerID)
		}
	}
}

func TestRefreshWindowMaterializesTopScores(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.WindowSize = 2
	l := impl.NewLeaderboardWindow(cfg)
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 300)
	mustSubmitScore(t, l, "player-c", 200)
	if entries := l.Window(); len(entries) != 0 {
		t.Fatalf("Window before refresh = %+v, want no entries", entries)
	}
	status := l.WindowStatus()
	if status.Season != 1 || status.Size != 2 || status.Entries != 0 || status.Refreshed || !status.Stale {
		t.Fatalf("WindowStatus before refresh = %+v, want a stale unrefreshed window", status)
	}
	report := mustRefreshWindow(t, l)
	if report.Season != 1 || report.Size != 2 || report.Entries != 2 || !report.Refreshed || report.Stale {
		t.Fatalf("RefreshWindow report = %+v, want two fresh entries", report)
	}
	entries := l.Window()
	if len(entries) != 2 || entries[0].PlayerID != "player-b" || entries[0].Rank != 1 || entries[1].PlayerID != "player-c" || entries[1].Rank != 2 {
		t.Fatalf("Window after refresh = %+v, want player-b then player-c", entries)
	}
	mustSubmitScore(t, l, "player-d", 400)
	status = l.WindowStatus()
	if !status.Stale || !status.Refreshed || status.Entries != 2 || status.Size != 2 {
		t.Fatalf("WindowStatus after a new score = %+v, want the previous window marked stale", status)
	}
	entries = l.Window()
	if len(entries) != 2 || entries[0].PlayerID != "player-b" {
		t.Fatalf("Window while stale = %+v, want the previous entries", entries)
	}
	mustRefreshWindow(t, l)
	entries = l.Window()
	if len(entries) != 2 || entries[0].PlayerID != "player-d" || entries[1].PlayerID != "player-b" {
		t.Fatalf("Window after second refresh = %+v, want player-d then player-b", entries)
	}
	if got := l.Stats().Refreshes; got != 2 {
		t.Fatalf("Refreshes = %d, want 2", got)
	}
}

func TestRemoveScoreDropsPlayerFromWindow(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.WindowSize = 2
	l := impl.NewLeaderboardWindow(cfg)
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 200)
	mustRefreshWindow(t, l)
	if err := l.RemoveScore("player-a"); err != nil {
		t.Fatalf("RemoveScore(player-a): %v", err)
	}
	if _, ok := l.PlayerScore("player-a"); ok {
		t.Fatal("PlayerScore returned a record after removal")
	}
	if got := l.PlayerCount(); got != 1 {
		t.Fatalf("PlayerCount after removal = %d, want 1", got)
	}
	if got := l.Stats().Removals; got != 1 {
		t.Fatalf("Removals = %d, want 1", got)
	}
	if status := l.WindowStatus(); !status.Stale || status.Entries != 2 {
		t.Fatalf("WindowStatus after removal = %+v, want the previous entries marked stale", status)
	}
	mustRefreshWindow(t, l)
	entries := l.Window()
	if len(entries) != 1 || entries[0].PlayerID != "player-b" {
		t.Fatalf("Window after removal refresh = %+v, want only player-b", entries)
	}
	if err := l.RemoveScore("player-a"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("second removal error = %v, want ErrPlayerNotFound", err)
	}
	if err := l.RemoveScore("player-ghost"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("unknown removal error = %v, want ErrPlayerNotFound", err)
	}
	again := mustSubmitScore(t, l, "player-a", 50)
	if again.Sequence != 3 || again.Score != 50 || again.State != impl.ScoreActive {
		t.Fatalf("resubmitted record = %+v, want a fresh 50 at sequence 3", again)
	}
	if got := l.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after resubmission = %d, want 2", got)
	}
}

func TestCompactReclaimsExpiredSeasonsAndReportsCounts(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 200)
	if got := l.RotateSeason(); got != 2 {
		t.Fatalf("first rotation = %d, want 2", got)
	}
	mustSubmitScore(t, l, "player-c", 300)
	if got := l.RotateSeason(); got != 3 {
		t.Fatalf("second rotation = %d, want 3", got)
	}
	status, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if status.Applied != 2 || status.Pending != 1 || status.Season != 3 {
		t.Fatalf("compaction status = %+v, want two reclaimed and one retained at season 3", status)
	}
	if got := l.PlayerCount(); got != 1 {
		t.Fatalf("PlayerCount after compaction = %d, want 1", got)
	}
	if got := l.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount after compaction = %d, want 0", got)
	}
	if got := l.ExpiredCount(); got != 1 {
		t.Fatalf("ExpiredCount after compaction = %d, want 1", got)
	}
	if _, ok := l.PlayerScore("player-a"); ok {
		t.Fatal("PlayerScore returned a reclaimed record")
	}
	if _, ok := l.PlayerScore("player-c"); !ok {
		t.Fatal("PlayerScore dropped a record still inside the retention window")
	}
	stats := l.Stats()
	if stats.Compactions != 1 || stats.Reclaimed != 2 {
		t.Fatalf("stats after compaction = %+v, want one pass reclaiming two records", stats)
	}
	last := l.Compaction()
	if last.Applied != 2 || last.Pending != 1 || last.Season != 3 {
		t.Fatalf("Compaction = %+v, want the latest pass", last)
	}
	second, err := l.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Applied != 0 || second.Pending != 1 {
		t.Fatalf("second compaction = %+v, want nothing reclaimed", second)
	}
	if got := l.RotateSeason(); got != 4 {
		t.Fatalf("third rotation = %d, want 4", got)
	}
	third, err := l.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.Applied != 1 || third.Pending != 0 {
		t.Fatalf("third compaction = %+v, want the retained record reclaimed at season 4", third)
	}
	if got := l.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount after third compaction = %d, want 0", got)
	}
}

func TestSubmitRejectsEmptyNonPositiveAndOversized(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	bad := []impl.Submission{
		{PlayerID: "", Score: 10},
		{PlayerID: "player-a", Score: 0},
		{PlayerID: "player-b", Score: -5},
		{PlayerID: "player-c", Score: 10001},
	}
	for _, submission := range bad {
		if _, err := l.SubmitScore(submission); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("SubmitScore(%+v) error = %v, want ErrInvalidArgument", submission, err)
		}
	}
	if got := l.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount after rejected submissions = %d, want 0", got)
	}
	if got := l.Stats().Submissions; got != 0 {
		t.Fatalf("Submissions after rejected submissions = %d, want 0", got)
	}
	if _, err := l.SubmitBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch error = %v, want ErrInvalidArgument", err)
	}
	tooMany := []impl.Submission{
		{PlayerID: "player-a", Score: 10},
		{PlayerID: "player-b", Score: 20},
		{PlayerID: "player-c", Score: 30},
		{PlayerID: "player-d", Score: 40},
		{PlayerID: "player-e", Score: 50},
	}
	if _, err := l.SubmitBatch(tooMany); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized batch error = %v, want ErrBatchBudget", err)
	}
	duplicated := []impl.Submission{
		{PlayerID: "player-a", Score: 10},
		{PlayerID: "player-a", Score: 20},
	}
	if _, err := l.SubmitBatch(duplicated); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate player batch error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.SubmitBatch([]impl.Submission{{PlayerID: "player-a", Score: 0}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with a zero score error = %v, want ErrInvalidArgument", err)
	}
	if got := l.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount after rejected batches = %d, want 0", got)
	}
	result, err := l.SubmitBatch([]impl.Submission{
		{PlayerID: "player-x", Score: 10},
		{PlayerID: "player-y", Score: 20},
	})
	if err != nil {
		t.Fatalf("SubmitBatch(valid): %v", err)
	}
	if result.Accepted != 2 || result.NotImproved != 0 {
		t.Fatalf("batch result = %+v, want two accepted", result)
	}
	if got := l.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after a valid batch = %d, want 2", got)
	}
	if got := l.Stats().Submissions; got != 2 {
		t.Fatalf("Submissions after a valid batch = %d, want 2", got)
	}
}

func TestSubmitRejectsNonImprovingScoresWithoutChangingIndex(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	first := mustSubmitScore(t, l, "player-a", 100)
	if _, err := l.SubmitScore(impl.Submission{PlayerID: "player-a", Score: 100}); !errors.Is(err, impl.ErrNotImproved) {
		t.Fatalf("equal score error = %v, want ErrNotImproved", err)
	}
	if _, err := l.SubmitScore(impl.Submission{PlayerID: "player-a", Score: 40}); !errors.Is(err, impl.ErrNotImproved) {
		t.Fatalf("lower score error = %v, want ErrNotImproved", err)
	}
	stored, ok := l.PlayerScore("player-a")
	if !ok || stored.Score != 100 || stored.Sequence != first.Sequence || stored.Season != 1 || stored.State != impl.ScoreActive {
		t.Fatalf("stored record = %+v/%v, want the original 100 at sequence %d", stored, ok, first.Sequence)
	}
	stats := l.Stats()
	if stats.Submissions != 3 || stats.Accepted != 1 || stats.Rejected != 2 || stats.TopScore != 100 {
		t.Fatalf("stats = %+v, want one accepted out of three submissions", stats)
	}
}

func TestRankOfRejectsUnknownAndRemovedPlayers(t *testing.T) {
	l := impl.NewLeaderboardWindow(leaderboardTestConfig())
	missing, err := l.RankOf("player-ghost")
	if !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("RankOf(unknown) error = %v, want ErrPlayerNotFound", err)
	}
	if missing.Rank != 0 || missing.PlayerID != "" || missing.Score != 0 {
		t.Fatalf("RankOf(unknown) = %+v, want the zero report", missing)
	}
	mustSubmitScore(t, l, "player-a", 100)
	report, err := l.RankOf("player-a")
	if err != nil {
		t.Fatalf("RankOf(player-a): %v", err)
	}
	if report.Rank != 1 || report.Score != 100 || report.Season != 1 {
		t.Fatalf("RankOf(player-a) = %+v, want rank 1", report)
	}
	if err := l.RemoveScore("player-a"); err != nil {
		t.Fatalf("RemoveScore(player-a): %v", err)
	}
	if _, err := l.RankOf("player-a"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("RankOf(removed) error = %v, want ErrPlayerNotFound", err)
	}
}

func TestScoreIndexCapacityStopsAtConfiguredLimit(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.MaxPlayers = 3
	cfg.MaxBatch = 2
	l := impl.NewLeaderboardWindow(cfg)
	mustSubmitScore(t, l, "player-a", 10)
	result, err := l.SubmitBatch([]impl.Submission{
		{PlayerID: "player-b", Score: 20},
		{PlayerID: "player-c", Score: 30},
	})
	if err != nil {
		t.Fatalf("SubmitBatch(fill): %v", err)
	}
	if result.Accepted != 2 {
		t.Fatalf("fill result = %+v, want two accepted", result)
	}
	if got := l.PlayerCount(); got != 3 {
		t.Fatalf("PlayerCount = %d, want 3", got)
	}
	if _, err := l.SubmitBatch([]impl.Submission{
		{PlayerID: "player-d", Score: 40},
		{PlayerID: "player-e", Score: 50},
	}); !errors.Is(err, impl.ErrScoreCapacity) {
		t.Fatalf("over-capacity batch error = %v, want ErrScoreCapacity", err)
	}
	if _, ok := l.PlayerScore("player-d"); ok {
		t.Fatal("over-capacity batch applied its first entry")
	}
	if _, ok := l.PlayerScore("player-e"); ok {
		t.Fatal("over-capacity batch applied its second entry")
	}
	if got := l.PlayerCount(); got != 3 {
		t.Fatalf("PlayerCount after rejected batch = %d, want 3", got)
	}
	if _, err := l.SubmitScore(impl.Submission{PlayerID: "player-d", Score: 40}); !errors.Is(err, impl.ErrScoreCapacity) {
		t.Fatalf("over-capacity submit error = %v, want ErrScoreCapacity", err)
	}
	improved, err := l.SubmitScore(impl.Submission{PlayerID: "player-a", Score: 15})
	if err != nil {
		t.Fatalf("improve at capacity: %v", err)
	}
	if improved.Score != 15 {
		t.Fatalf("improved score = %d, want 15", improved.Score)
	}
	if err := l.RemoveScore("player-b"); err != nil {
		t.Fatalf("RemoveScore(player-b): %v", err)
	}
	if _, err := l.SubmitScore(impl.Submission{PlayerID: "player-d", Score: 40}); err != nil {
		t.Fatalf("submit after freeing a slot: %v", err)
	}
	if got := l.PlayerCount(); got != 3 {
		t.Fatalf("PlayerCount after refill = %d, want 3", got)
	}
}

func TestWindowBudgetRejectsOversizedRequests(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.WindowSize = 2
	cfg.MaxWindowSize = 3
	l := impl.NewLeaderboardWindow(cfg)
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 200)
	mustSubmitScore(t, l, "player-c", 300)
	mustSubmitScore(t, l, "player-d", 400)
	for _, limit := range []int{0, -1} {
		if _, err := l.Top(limit); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Top(%d) error = %v, want ErrInvalidArgument", limit, err)
		}
	}
	if _, err := l.Top(4); !errors.Is(err, impl.ErrWindowBudget) {
		t.Fatalf("Top(4) error = %v, want ErrWindowBudget", err)
	}
	top, err := l.Top(3)
	if err != nil {
		t.Fatalf("Top(3): %v", err)
	}
	if len(top) != 3 || top[0].PlayerID != "player-d" || top[1].PlayerID != "player-c" || top[2].PlayerID != "player-b" {
		t.Fatalf("Top(3) = %+v, want player-d, player-c, player-b", top)
	}
	if err := l.ResizeWindow(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ResizeWindow(0) error = %v, want ErrInvalidArgument", err)
	}
	if err := l.ResizeWindow(4); !errors.Is(err, impl.ErrWindowBudget) {
		t.Fatalf("ResizeWindow(4) error = %v, want ErrWindowBudget", err)
	}
	if got := l.WindowSize(); got != 2 {
		t.Fatalf("WindowSize after rejected resizes = %d, want 2", got)
	}
	if err := l.ResizeWindow(3); err != nil {
		t.Fatalf("ResizeWindow(3): %v", err)
	}
	if got := l.WindowSize(); got != 3 {
		t.Fatalf("WindowSize after resize = %d, want 3", got)
	}
	if status := l.WindowStatus(); !status.Stale || status.Size != 3 {
		t.Fatalf("WindowStatus after resize = %+v, want a stale window of size 3", status)
	}
	report := mustRefreshWindow(t, l)
	if report.Size != 3 || report.Entries != 3 {
		t.Fatalf("window report after resize = %+v, want three entries", report)
	}
	entries := l.Window()
	if len(entries) != 3 || entries[0].PlayerID != "player-d" {
		t.Fatalf("Window after resize = %+v, want three entries led by player-d", entries)
	}
}

func TestSnapshotRestorePreservesScoresWindowAndSeason(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.WindowSize = 2
	l := impl.NewLeaderboardWindow(cfg)
	mustSubmitScore(t, l, "player-a", 100)
	mustSubmitScore(t, l, "player-b", 200)
	mustRefreshWindow(t, l)
	if got := l.RotateSeason(); got != 2 {
		t.Fatalf("RotateSeason = %d, want 2", got)
	}
	mustSubmitScore(t, l, "player-c", 300)
	mustRefreshWindow(t, l)
	before := l.Stats()
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewLeaderboardWindow(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Season(); got != 2 {
		t.Fatalf("restored season = %d, want 2", got)
	}
	if got := restored.PlayerCount(); got != 3 {
		t.Fatalf("restored PlayerCount = %d, want 3", got)
	}
	if got := restored.ActiveCount(); got != 1 {
		t.Fatalf("restored ActiveCount = %d, want 1", got)
	}
	if got := restored.ExpiredCount(); got != 2 {
		t.Fatalf("restored ExpiredCount = %d, want 2", got)
	}
	expired, ok := restored.PlayerScore("player-a")
	if !ok || expired.Score != 100 || expired.Season != 1 || expired.State != impl.ScoreExpired {
		t.Fatalf("restored player-a = %+v/%v, want an expired season one score", expired, ok)
	}
	active, ok := restored.PlayerScore("player-c")
	if !ok || active.Score != 300 || active.Season != 2 || active.State != impl.ScoreActive {
		t.Fatalf("restored player-c = %+v/%v, want an active season two score", active, ok)
	}
	rank, err := restored.RankOf("player-c")
	if err != nil {
		t.Fatalf("RankOf(player-c) after restore: %v", err)
	}
	if rank.Rank != 1 || rank.Score != 300 {
		t.Fatalf("rank after restore = %+v, want rank 1 at 300", rank)
	}
	entries := restored.Window()
	if len(entries) != 1 || entries[0].PlayerID != "player-c" || entries[0].Rank != 1 {
		t.Fatalf("restored window = %+v, want player-c alone", entries)
	}
	status := restored.WindowStatus()
	if status.Season != 2 || status.Size != 2 || status.Entries != 1 || !status.Refreshed || status.Stale {
		t.Fatalf("restored window status = %+v, want the snapshotted window", status)
	}
	fresh := mustSubmitScore(t, restored, "player-d", 400)
	if fresh.Sequence != 4 || fresh.Season != 2 {
		t.Fatalf("submission after restore = %+v, want sequence 4 in season 2", fresh)
	}
	stats := restored.Stats()
	if stats.Submissions != before.Submissions+1 || stats.Accepted != before.Accepted+1 || stats.Players != 4 {
		t.Fatalf("stats after restore = %+v, want the snapshotted counters plus one submission", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.PlayerCount(); got != 4 {
		t.Fatalf("PlayerCount after rejected restore = %d, want 4", got)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Season(); got != 2 {
		t.Fatalf("Season after rejected restores = %d, want 2", got)
	}
}

func TestConcurrentSubmitDistinctPlayers(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.MaxPlayers = 12
	cfg.WindowSize = 4
	l := impl.NewLeaderboardWindow(cfg)
	const count = 12
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%02d", index)
			score := int64(10 * (index + 1))
			record, err := l.SubmitScore(impl.Submission{PlayerID: playerID, Score: score})
			if err != nil {
				failures <- fmt.Errorf("SubmitScore(%q): %w", playerID, err)
				return
			}
			if record.Score != score || record.State != impl.ScoreActive {
				failures <- fmt.Errorf("SubmitScore(%q) record = %+v", playerID, record)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent submit: %v", err)
	}
	if got := l.PlayerCount(); got != count {
		t.Fatalf("PlayerCount = %d, want %d", got, count)
	}
	stats := l.Stats()
	if stats.Submissions != count || stats.Accepted != count || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want %d accepted submissions", stats, count)
	}
	report := mustRefreshWindow(t, l)
	if report.Entries != 4 {
		t.Fatalf("window entries = %d, want 4", report.Entries)
	}
	entries := l.Window()
	if len(entries) != 4 || entries[0].Score != 120 || entries[3].Score != 90 {
		t.Fatalf("window = %+v, want the four highest distinct players", entries)
	}
	for _, entry := range entries {
		report, err := l.RankOf(entry.PlayerID)
		if err != nil {
			t.Fatalf("RankOf(%q): %v", entry.PlayerID, err)
		}
		if report.Rank != entry.Rank {
			t.Fatalf("RankOf(%q) = %d, want window rank %d", entry.PlayerID, report.Rank, entry.Rank)
		}
	}
}
