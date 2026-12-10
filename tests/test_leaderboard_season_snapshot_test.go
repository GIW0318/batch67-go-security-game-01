package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-leaderboard-season-snapshot"
)

func seasonTestConfig() impl.SeasonConfig {
	return impl.SeasonConfig{
		MaxPlayers:  32,
		MaxSnapshot: 4,
		MaxArchive:  8,
		MaxScore:    10000,
		MaxBatch:    4,
		MaxSeasons:  2,
		RankBudget:  8,
	}
}

func newSeasonLeaderboard(t *testing.T) *impl.SeasonLeaderboard {
	t.Helper()
	return impl.NewSeasonLeaderboard(seasonTestConfig())
}

func mustSubmitSeasonScore(t *testing.T, l *impl.SeasonLeaderboard, playerID string, score int64) impl.RankEntry {
	t.Helper()
	entry, err := l.Submit(impl.ScoreSubmission{PlayerID: playerID, Score: score})
	if err != nil {
		t.Fatalf("Submit(%s, %d): %v", playerID, score, err)
	}
	return entry
}

func mustFreezePlayer(t *testing.T, l *impl.SeasonLeaderboard, playerID string) impl.FrozenEntry {
	t.Helper()
	entry, err := l.FreezePlayer(playerID)
	if err != nil {
		t.Fatalf("FreezePlayer(%s): %v", playerID, err)
	}
	return entry
}

func TestNewSeasonLeaderboardReportsEmptyState(t *testing.T) {
	l := newSeasonLeaderboard(t)
	if got := l.Config(); got != seasonTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, seasonTestConfig())
	}
	if got := l.Season(); got != 1 {
		t.Fatalf("Season() = %d, want 1", got)
	}
	if got := l.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := l.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount() = %d, want 0", got)
	}
	if got := l.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if _, ok := l.Score("player-a"); ok {
		t.Fatal("Score reported a player that never submitted")
	}
	if _, ok := l.Frozen("player-a"); ok {
		t.Fatal("Frozen reported a player that was never frozen")
	}
	entries, err := l.FrozenEntries(1)
	if err != nil {
		t.Fatalf("FrozenEntries(1): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("FrozenEntries(1) = %+v, want no entries", entries)
	}
	info, ok := l.SnapshotInfo(1)
	if !ok || info.Season != 1 || info.Entries != 0 || info.Complete || info.Generation != 1 {
		t.Fatalf("SnapshotInfo(1) = %+v/%v, want an empty incomplete snapshot", info, ok)
	}
	stats := l.Stats()
	if stats.Players != 0 || stats.Season != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty season one book", stats)
	}
	if stats.Submissions != 0 || stats.AcceptedTotal != 0 || stats.RejectedTotal != 0 || stats.FrozenTotal != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	first := mustSubmitSeasonScore(t, l, "player-a", 100)
	if first.PlayerID != "player-a" || first.Score != 100 || first.Rank != 1 || first.Season != 1 || first.Sequence != 1 {
		t.Fatalf("first entry = %+v, want player-a at rank one in season one", first)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newSeasonLeaderboard(t)
	base := l.Config()
	invalid := []impl.SeasonConfig{
		{MaxPlayers: 0, MaxSnapshot: 4, MaxArchive: 8, MaxScore: 10000, MaxBatch: 4, MaxSeasons: 2, RankBudget: 8},
		{MaxPlayers: 32, MaxSnapshot: 0, MaxArchive: 8, MaxScore: 10000, MaxBatch: 4, MaxSeasons: 2, RankBudget: 8},
		{MaxPlayers: 32, MaxSnapshot: 5, MaxArchive: 8, MaxScore: 10000, MaxBatch: 4, MaxSeasons: 2, RankBudget: 8},
		{MaxPlayers: 32, MaxSnapshot: 4, MaxArchive: 0, MaxScore: 10000, MaxBatch: 4, MaxSeasons: 2, RankBudget: 8},
		{MaxPlayers: 32, MaxSnapshot: 4, MaxArchive: 8, MaxScore: 0, MaxBatch: 4, MaxSeasons: 2, RankBudget: 8},
		{MaxPlayers: 32, MaxSnapshot: 4, MaxArchive: 8, MaxScore: 10000, MaxBatch: 0, MaxSeasons: 2, RankBudget: 8},
		{MaxPlayers: 32, MaxSnapshot: 4, MaxArchive: 8, MaxScore: 10000, MaxBatch: 4, MaxSeasons: 0, RankBudget: 8},
		{MaxPlayers: 32, MaxSnapshot: 4, MaxArchive: 8, MaxScore: 10000, MaxBatch: 4, MaxSeasons: 2, RankBudget: 0},
	}
	for i, cfg := range invalid {
		if err := l.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := l.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := l.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := l.Season(); got != 1 {
		t.Fatalf("Season() after rejected bounds = %d, want 1", got)
	}
}

func TestConfigureAppliesBoundsAndKeepsScores(t *testing.T) {
	l := newSeasonLeaderboard(t)
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-b", 200)
	tight := impl.SeasonConfig{
		MaxPlayers:  2,
		MaxSnapshot: 2,
		MaxArchive:  4,
		MaxScore:    500,
		MaxBatch:    2,
		MaxSeasons:  1,
		RankBudget:  4,
	}
	if err := l.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := l.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := l.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	stored, ok := l.Score("player-a")
	if !ok || stored.Score != 100 || stored.Rank != 2 || stored.Season != 1 {
		t.Fatalf("Score(player-a) = %+v/%v, want the stored season one score", stored, ok)
	}
	if _, err := l.Submit(impl.ScoreSubmission{PlayerID: "player-c", Score: 50}); !errors.Is(err, impl.ErrScoreCapacity) {
		t.Fatalf("Submit at the new capacity = %v, want ErrScoreCapacity", err)
	}
	if _, err := l.Submit(impl.ScoreSubmission{PlayerID: "player-b", Score: 600}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Submit above the new maximum = %v, want ErrInvalidArgument", err)
	}
	improved := mustSubmitSeasonScore(t, l, "player-a", 150)
	if improved.Score != 150 || improved.Rank != 2 || improved.Sequence != 3 {
		t.Fatalf("improved entry = %+v, want 150 at rank two with sequence 3", improved)
	}
}

func TestSubmitKeepsBestScoreAndAssignsRanks(t *testing.T) {
	l := newSeasonLeaderboard(t)
	first := mustSubmitSeasonScore(t, l, "player-a", 100)
	if first.PlayerID != "player-a" || first.Score != 100 || first.Rank != 1 || first.Season != 1 || first.Sequence != 1 {
		t.Fatalf("first entry = %+v, want player-a at rank one with sequence 1", first)
	}
	second := mustSubmitSeasonScore(t, l, "player-b", 200)
	if second.Rank != 1 || second.Sequence != 2 {
		t.Fatalf("second entry = %+v, want player-b at rank one with sequence 2", second)
	}
	improved := mustSubmitSeasonScore(t, l, "player-a", 150)
	if improved.Score != 150 || improved.Rank != 2 || improved.Sequence != 3 {
		t.Fatalf("improved entry = %+v, want 150 at rank two with sequence 3", improved)
	}
	if _, err := l.Submit(impl.ScoreSubmission{PlayerID: "player-a", Score: 120}); !errors.Is(err, impl.ErrNotImproved) {
		t.Fatalf("lower score = %v, want ErrNotImproved", err)
	}
	if _, err := l.Submit(impl.ScoreSubmission{PlayerID: "player-a", Score: 150}); !errors.Is(err, impl.ErrNotImproved) {
		t.Fatalf("equal score = %v, want ErrNotImproved", err)
	}
	stored, ok := l.Score("player-a")
	if !ok || stored.Score != 150 || stored.Rank != 2 || stored.Season != 1 {
		t.Fatalf("Score(player-a) = %+v/%v, want 150 at rank two", stored, ok)
	}
	if stored.Comparisons < 0 || stored.Comparisons > seasonTestConfig().RankBudget {
		t.Fatalf("Score(player-a) comparisons = %d, want at most %d", stored.Comparisons, seasonTestConfig().RankBudget)
	}
	top, err := l.Top(2)
	if err != nil {
		t.Fatalf("Top(2): %v", err)
	}
	if len(top) != 2 || top[0].PlayerID != "player-b" || top[0].Score != 200 || top[1].PlayerID != "player-a" || top[1].Score != 150 {
		t.Fatalf("Top(2) = %+v, want player-b then player-a", top)
	}
	stats := l.Stats()
	if stats.Players != 2 || stats.Submissions != 3 || stats.AcceptedTotal != 3 || stats.RejectedTotal != 2 {
		t.Fatalf("Stats() = %+v, want three submissions with two rejections", stats)
	}
	if stats.TopScore != 200 || stats.Season != 1 {
		t.Fatalf("Stats() = %+v, want top score 200 in season one", stats)
	}
}

func TestSubmitBatchValidatesWholeBatch(t *testing.T) {
	l := newSeasonLeaderboard(t)
	result, err := l.SubmitBatch([]impl.ScoreSubmission{
		{PlayerID: "player-a", Score: 100},
		{PlayerID: "player-b", Score: 200},
	})
	if err != nil {
		t.Fatalf("SubmitBatch(first): %v", err)
	}
	if result.Accepted != 2 || result.NotImproved != 0 {
		t.Fatalf("first batch result = %+v, want two accepted", result)
	}
	result, err = l.SubmitBatch([]impl.ScoreSubmission{
		{PlayerID: "player-a", Score: 300},
		{PlayerID: "player-b", Score: 50},
	})
	if err != nil {
		t.Fatalf("SubmitBatch(second): %v", err)
	}
	if result.Accepted != 1 || result.NotImproved != 1 {
		t.Fatalf("second batch result = %+v, want one accepted and one not improved", result)
	}
	if _, err := l.SubmitBatch([]impl.ScoreSubmission{
		{PlayerID: "player-d", Score: 10},
		{PlayerID: "player-d", Score: 20},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate player batch = %v, want ErrInvalidArgument", err)
	}
	if _, ok := l.Score("player-d"); ok {
		t.Fatal("duplicate batch applied its first entry")
	}
	over := make([]impl.ScoreSubmission, 5)
	for i := range over {
		over[i] = impl.ScoreSubmission{PlayerID: fmt.Sprintf("player-%02d", i), Score: int64(i + 1)}
	}
	if _, err := l.SubmitBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized batch = %v, want ErrBatchBudget", err)
	}
	if _, err := l.SubmitBatch([]impl.ScoreSubmission{{PlayerID: "player-e", Score: 0}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with a zero score = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.SubmitBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch = %v, want ErrInvalidArgument", err)
	}
	mustSubmitSeasonScore(t, l, "player-c", 50)
	mustSubmitSeasonScore(t, l, "player-c", 60)
	if _, err := l.SubmitBatch([]impl.ScoreSubmission{
		{PlayerID: "player-f", Score: 10},
		{PlayerID: "player-g", Score: 20},
	}); !errors.Is(err, impl.ErrScoreCapacity) {
		t.Fatalf("batch needing more slots = %v, want ErrScoreCapacity", err)
	}
	if _, ok := l.Score("player-f"); ok {
		t.Fatal("over-capacity batch applied its first entry")
	}
	stats := l.Stats()
	if stats.Players != 3 || stats.Submissions != 5 || stats.AcceptedTotal != 4 {
		t.Fatalf("Stats() = %+v, want three players and four accepted attempts", stats)
	}
}

func TestRankOfOrdersByScoreThenSubmission(t *testing.T) {
	l := newSeasonLeaderboard(t)
	mustSubmitSeasonScore(t, l, "player-a", 300)
	mustSubmitSeasonScore(t, l, "player-b", 500)
	mustSubmitSeasonScore(t, l, "player-c", 300)
	mustSubmitSeasonScore(t, l, "player-d", 500)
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
			t.Fatalf("RankOf(%s): %v", c.player, err)
		}
		if report.PlayerID != c.player || report.Rank != c.rank || report.Score != c.score || report.Season != 1 {
			t.Fatalf("RankOf(%s) = %+v, want rank %d at %d", c.player, report, c.rank, c.score)
		}
		if report.Comparisons < 0 || report.Comparisons > seasonTestConfig().RankBudget {
			t.Fatalf("RankOf(%s) comparisons = %d, want at most %d", c.player, report.Comparisons, seasonTestConfig().RankBudget)
		}
	}
	top, err := l.Top(3)
	if err != nil {
		t.Fatalf("Top(3): %v", err)
	}
	if len(top) != 3 || top[0].PlayerID != "player-b" || top[1].PlayerID != "player-d" || top[2].PlayerID != "player-a" {
		t.Fatalf("Top(3) = %+v, want player-b, player-d, player-a", top)
	}
	missing, err := l.RankOf("player-ghost")
	if !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("RankOf(unknown) = %v, want ErrPlayerNotFound", err)
	}
	if missing.Rank != 0 || missing.PlayerID != "" || missing.Score != 0 {
		t.Fatalf("RankOf(unknown) = %+v, want the zero report", missing)
	}
}

func TestRemoveShiftsRanksAndFreesSlot(t *testing.T) {
	l := newSeasonLeaderboard(t)
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-b", 300)
	mustSubmitSeasonScore(t, l, "player-c", 200)
	if err := l.Remove("player-a"); err != nil {
		t.Fatalf("Remove(player-a): %v", err)
	}
	if got := l.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after removal = %d, want 2", got)
	}
	if _, ok := l.Score("player-a"); ok {
		t.Fatal("Score returned a removed player")
	}
	report, err := l.RankOf("player-b")
	if err != nil {
		t.Fatalf("RankOf(player-b): %v", err)
	}
	if report.Rank != 1 {
		t.Fatalf("player-b rank after removal = %d, want 1", report.Rank)
	}
	report, err = l.RankOf("player-c")
	if err != nil {
		t.Fatalf("RankOf(player-c): %v", err)
	}
	if report.Rank != 2 {
		t.Fatalf("player-c rank after removal = %d, want 2", report.Rank)
	}
	if err := l.Remove("player-a"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("second Remove(player-a) = %v, want ErrPlayerNotFound", err)
	}
	if err := l.Remove("player-ghost"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("Remove(unknown) = %v, want ErrPlayerNotFound", err)
	}
	if got := l.Stats().RemovedTotal; got != 1 {
		t.Fatalf("RemovedTotal = %d, want 1", got)
	}
	fresh := mustSubmitSeasonScore(t, l, "player-a", 50)
	if fresh.Rank != 3 || fresh.Sequence != 4 || fresh.Season != 1 {
		t.Fatalf("resubmitted entry = %+v, want rank three with sequence 4", fresh)
	}
	top, err := l.Top(3)
	if err != nil {
		t.Fatalf("Top(3): %v", err)
	}
	if len(top) != 3 || top[0].PlayerID != "player-b" || top[1].PlayerID != "player-c" || top[2].PlayerID != "player-a" {
		t.Fatalf("Top(3) = %+v, want player-b, player-c, player-a", top)
	}
}

func TestFreezePlayerCapturesRank(t *testing.T) {
	l := newSeasonLeaderboard(t)
	mustSubmitSeasonScore(t, l, "player-b", 300)
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-c", 200)
	mustSubmitSeasonScore(t, l, "player-d", 50)
	mustSubmitSeasonScore(t, l, "player-e", 25)
	frozen := mustFreezePlayer(t, l, "player-b")
	if frozen.PlayerID != "player-b" || frozen.Score != 300 || frozen.Rank != 1 || frozen.Season != 1 {
		t.Fatalf("FreezePlayer(player-b) = %+v, want rank one at 300", frozen)
	}
	stored, ok := l.Frozen("player-b")
	if !ok || stored.Rank != 1 || stored.Score != 300 {
		t.Fatalf("Frozen(player-b) = %+v/%v, want the locked row", stored, ok)
	}
	if got := l.FrozenCount(1); got != 1 {
		t.Fatalf("FrozenCount(1) = %d, want 1", got)
	}
	if got := l.Stats().FrozenTotal; got != 1 {
		t.Fatalf("FrozenTotal = %d, want 1", got)
	}
	if _, err := l.FreezePlayer("player-b"); !errors.Is(err, impl.ErrAlreadyFrozen) {
		t.Fatalf("second FreezePlayer(player-b) = %v, want ErrAlreadyFrozen", err)
	}
	if _, err := l.FreezePlayer("player-ghost"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("FreezePlayer(unknown) = %v, want ErrPlayerNotFound", err)
	}
	if _, err := l.FreezePlayer("player-e"); !errors.Is(err, impl.ErrSnapshotWindow) {
		t.Fatalf("FreezePlayer(rank five) = %v, want ErrSnapshotWindow", err)
	}
	if _, err := l.FreezePlayer("player-a"); err != nil {
		t.Fatalf("FreezePlayer(player-a): %v", err)
	}
	entries, err := l.FrozenEntries(1)
	if err != nil {
		t.Fatalf("FrozenEntries(1): %v", err)
	}
	if len(entries) != 2 || entries[0].PlayerID != "player-b" || entries[1].PlayerID != "player-a" {
		t.Fatalf("FrozenEntries(1) = %+v, want player-b then player-a", entries)
	}
	mustSubmitSeasonScore(t, l, "player-f", 400)
	stored, ok = l.Frozen("player-a")
	if !ok || stored.Rank != 2 {
		t.Fatalf("Frozen(player-a) after a new leader = %+v/%v, want the locked rank two", stored, ok)
	}
}

func TestFreezeSeasonCapturesSnapshotWindow(t *testing.T) {
	l := newSeasonLeaderboard(t)
	mustSubmitSeasonScore(t, l, "player-b", 300)
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-c", 200)
	mustSubmitSeasonScore(t, l, "player-d", 50)
	mustSubmitSeasonScore(t, l, "player-e", 25)
	report, err := l.FreezeSeason()
	if err != nil {
		t.Fatalf("FreezeSeason: %v", err)
	}
	if report.Season != 1 || report.Frozen != 4 || report.Skipped != 1 || report.Entries != 4 || !report.Complete {
		t.Fatalf("FreezeSeason = %+v, want four rows and one skipped", report)
	}
	if got := l.LastFreeze(); got != report {
		t.Fatalf("LastFreeze() = %+v, want the latest pass", got)
	}
	entries, err := l.FrozenEntries(1)
	if err != nil {
		t.Fatalf("FrozenEntries(1): %v", err)
	}
	want := []string{"player-b", "player-c", "player-a", "player-d"}
	if len(entries) != len(want) {
		t.Fatalf("FrozenEntries(1) has %d rows, want %d", len(entries), len(want))
	}
	for i, playerID := range want {
		if entries[i].PlayerID != playerID || entries[i].Rank != i+1 {
			t.Fatalf("FrozenEntries(1)[%d] = %+v, want %s at rank %d", i, entries[i], playerID, i+1)
		}
	}
	if _, ok := l.Frozen("player-e"); ok {
		t.Fatal("Frozen reported a player outside the snapshot window")
	}
	info, ok := l.SnapshotInfo(1)
	if !ok || info.Entries != 4 || !info.Complete || info.Generation != 1 {
		t.Fatalf("SnapshotInfo(1) = %+v/%v, want a complete snapshot of four rows", info, ok)
	}
	again, err := l.FreezeSeason()
	if err != nil {
		t.Fatalf("second FreezeSeason: %v", err)
	}
	if again.Frozen != 0 || again.Skipped != 5 || again.Entries != 4 || !again.Complete {
		t.Fatalf("second FreezeSeason = %+v, want no new rows", again)
	}
	if got := l.Stats().Snapshots; got != 1 {
		t.Fatalf("Snapshots = %d, want 1", got)
	}
	if got := l.Stats().FrozenTotal; got != 4 {
		t.Fatalf("FrozenTotal = %d, want 4", got)
	}
}

func TestAdvanceSeasonArchivesSnapshotAndStartsFresh(t *testing.T) {
	l := newSeasonLeaderboard(t)
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-b", 300)
	mustSubmitSeasonScore(t, l, "player-c", 200)
	mustFreezePlayer(t, l, "player-a")
	rotation, err := l.AdvanceSeason()
	if err != nil {
		t.Fatalf("AdvanceSeason: %v", err)
	}
	if rotation.From != 1 || rotation.To != 2 || rotation.Frozen != 2 || rotation.Entries != 3 || rotation.Generation != 1 {
		t.Fatalf("AdvanceSeason = %+v, want season two with three archived rows", rotation)
	}
	if got := l.Season(); got != 2 {
		t.Fatalf("Season() = %d, want 2", got)
	}
	if got := l.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount() = %d, want a fresh active index", got)
	}
	if got := l.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if _, ok := l.Score("player-a"); ok {
		t.Fatal("Score reported a previous season record as active")
	}
	if _, ok := l.Frozen("player-a"); ok {
		t.Fatal("Frozen reported a previous season row in the current season")
	}
	entries, err := l.FrozenEntries(1)
	if err != nil {
		t.Fatalf("FrozenEntries(1): %v", err)
	}
	if len(entries) != 3 || entries[0].PlayerID != "player-b" || entries[1].PlayerID != "player-a" || entries[2].PlayerID != "player-c" {
		t.Fatalf("FrozenEntries(1) = %+v, want player-b, player-a, player-c", entries)
	}
	info, ok := l.SnapshotInfo(1)
	if !ok || !info.Complete || info.Entries != 3 {
		t.Fatalf("SnapshotInfo(1) = %+v/%v, want a complete archived snapshot", info, ok)
	}
	fresh := mustSubmitSeasonScore(t, l, "player-a", 50)
	if fresh.Season != 2 || fresh.Rank != 1 || fresh.Sequence != 4 {
		t.Fatalf("season two entry = %+v, want season two rank one with sequence 4", fresh)
	}
	second, err := l.AdvanceSeason()
	if err != nil {
		t.Fatalf("second AdvanceSeason: %v", err)
	}
	if second.From != 2 || second.To != 3 || second.Frozen != 1 || second.Entries != 1 {
		t.Fatalf("second AdvanceSeason = %+v, want season three with one archived row", second)
	}
	entries, err = l.FrozenEntries(2)
	if err != nil {
		t.Fatalf("FrozenEntries(2): %v", err)
	}
	if len(entries) != 1 || entries[0].PlayerID != "player-a" || entries[0].Score != 50 {
		t.Fatalf("FrozenEntries(2) = %+v, want player-a at 50", entries)
	}
}

func TestArchiveBudgetAndPruneSeasons(t *testing.T) {
	cfg := seasonTestConfig()
	cfg.MaxPlayers = 8
	cfg.MaxSnapshot = 4
	cfg.MaxArchive = 3
	cfg.MaxSeasons = 1
	l := impl.NewSeasonLeaderboard(cfg)
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-b", 200)
	mustSubmitSeasonScore(t, l, "player-c", 300)
	mustSubmitSeasonScore(t, l, "player-d", 50)
	report, err := l.FreezeSeason()
	if err != nil {
		t.Fatalf("FreezeSeason: %v", err)
	}
	if report.Frozen != 3 || report.Skipped != 1 || report.Entries != 3 || !report.Complete {
		t.Fatalf("FreezeSeason = %+v, want three rows within the archive budget", report)
	}
	if _, err := l.FreezePlayer("player-d"); !errors.Is(err, impl.ErrArchiveBudget) {
		t.Fatalf("FreezePlayer beyond the archive budget = %v, want ErrArchiveBudget", err)
	}
	if _, err := l.AdvanceSeason(); err != nil {
		t.Fatalf("AdvanceSeason: %v", err)
	}
	mustSubmitSeasonScore(t, l, "player-e", 10)
	report, err = l.FreezeSeason()
	if err != nil {
		t.Fatalf("FreezeSeason with a full archive: %v", err)
	}
	if report.Frozen != 0 || report.Skipped != 1 || report.Entries != 0 || !report.Complete {
		t.Fatalf("FreezeSeason with a full archive = %+v, want no new rows", report)
	}
	if _, err := l.AdvanceSeason(); err != nil {
		t.Fatalf("second AdvanceSeason: %v", err)
	}
	mustSubmitSeasonScore(t, l, "player-f", 20)
	pruned, err := l.PruneSeasons()
	if err != nil {
		t.Fatalf("PruneSeasons: %v", err)
	}
	if pruned.Removed != 1 || pruned.Entries != 3 || pruned.Retained != 1 || pruned.Generation != 1 {
		t.Fatalf("PruneSeasons = %+v, want season one removed with three rows", pruned)
	}
	if _, err := l.FrozenEntries(1); !errors.Is(err, impl.ErrSeasonNotFound) {
		t.Fatalf("FrozenEntries(1) after prune = %v, want ErrSeasonNotFound", err)
	}
	entries, err := l.FrozenEntries(2)
	if err != nil {
		t.Fatalf("FrozenEntries(2) after prune: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("FrozenEntries(2) = %+v, want the retained empty snapshot", entries)
	}
	frozen := mustFreezePlayer(t, l, "player-f")
	if frozen.Rank != 1 || frozen.Season != 3 {
		t.Fatalf("FreezePlayer after prune = %+v, want rank one in season three", frozen)
	}
	stats := l.Stats()
	if stats.PrunedSeasons != 1 || stats.PrunedEntries != 3 || stats.FrozenTotal != 1 {
		t.Fatalf("Stats() = %+v, want one pruned season and one frozen row", stats)
	}
}

func TestSubmitRejectsInvalidScoresAndUnknownLookups(t *testing.T) {
	l := newSeasonLeaderboard(t)
	bad := []impl.ScoreSubmission{
		{PlayerID: "", Score: 10},
		{PlayerID: "player-a", Score: 0},
		{PlayerID: "player-b", Score: -5},
		{PlayerID: "player-c", Score: 10001},
	}
	for i, submission := range bad {
		if _, err := l.Submit(submission); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Submit(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := l.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount after rejected submissions = %d, want 0", got)
	}
	if got := l.Stats().Submissions; got != 0 {
		t.Fatalf("Submissions after invalid attempts = %d, want 0", got)
	}
	mustSubmitSeasonScore(t, l, "player-a", 100)
	if _, err := l.Submit(impl.ScoreSubmission{PlayerID: "player-a", Score: 100}); !errors.Is(err, impl.ErrNotImproved) {
		t.Fatalf("equal score = %v, want ErrNotImproved", err)
	}
	if _, err := l.Submit(impl.ScoreSubmission{PlayerID: "player-a", Score: 40}); !errors.Is(err, impl.ErrNotImproved) {
		t.Fatalf("lower score = %v, want ErrNotImproved", err)
	}
	if got := l.Stats().Submissions; got != 3 {
		t.Fatalf("Submissions = %d, want three validated attempts", got)
	}
	if got := l.Stats().RejectedTotal; got != 6 {
		t.Fatalf("RejectedTotal = %d, want six rejected attempts", got)
	}
	if _, err := l.RankOf("player-ghost"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("RankOf(unknown) = %v, want ErrPlayerNotFound", err)
	}
	if _, err := l.FrozenEntries(9); !errors.Is(err, impl.ErrSeasonNotFound) {
		t.Fatalf("FrozenEntries(unknown) = %v, want ErrSeasonNotFound", err)
	}
	if _, ok := l.SnapshotInfo(9); ok {
		t.Fatal("SnapshotInfo reported an unknown season")
	}
}

func TestTopRejectsLimitsOutsideSnapshotWindow(t *testing.T) {
	cfg := seasonTestConfig()
	cfg.MaxSnapshot = 3
	l := impl.NewSeasonLeaderboard(cfg)
	for i, limit := range []int{0, -1, -5} {
		if _, err := l.Top(limit); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Top(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-b", 400)
	mustSubmitSeasonScore(t, l, "player-c", 300)
	mustSubmitSeasonScore(t, l, "player-d", 200)
	if _, err := l.Top(4); !errors.Is(err, impl.ErrSnapshotWindow) {
		t.Fatalf("Top(4) = %v, want ErrSnapshotWindow", err)
	}
	top, err := l.Top(3)
	if err != nil {
		t.Fatalf("Top(3): %v", err)
	}
	if len(top) != 3 || top[0].PlayerID != "player-b" || top[1].PlayerID != "player-c" || top[2].PlayerID != "player-d" {
		t.Fatalf("Top(3) = %+v, want player-b, player-c, player-d", top)
	}
	if got := l.FrozenCount(1); got != 0 {
		t.Fatalf("FrozenCount(1) = %d, want 0 before any freeze", got)
	}
}

func TestSnapshotRestorePreservesScoresAndArchive(t *testing.T) {
	l := newSeasonLeaderboard(t)
	mustSubmitSeasonScore(t, l, "player-a", 100)
	mustSubmitSeasonScore(t, l, "player-b", 300)
	mustSubmitSeasonScore(t, l, "player-c", 200)
	mustFreezePlayer(t, l, "player-a")
	if _, err := l.FreezeSeason(); err != nil {
		t.Fatalf("FreezeSeason: %v", err)
	}
	if _, err := l.AdvanceSeason(); err != nil {
		t.Fatalf("AdvanceSeason: %v", err)
	}
	mustSubmitSeasonScore(t, l, "player-d", 50)
	mustFreezePlayer(t, l, "player-d")
	before := l.Stats()
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewSeasonLeaderboard(impl.SeasonConfig{
		MaxPlayers:  2,
		MaxSnapshot: 1,
		MaxArchive:  1,
		MaxScore:    10,
		MaxBatch:    1,
		MaxSeasons:  1,
		RankBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != seasonTestConfig() {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Season(); got != 2 {
		t.Fatalf("Season() after restore = %d, want 2", got)
	}
	if got := fresh.PlayerCount(); got != 1 {
		t.Fatalf("PlayerCount() after restore = %d, want 1", got)
	}
	active, ok := fresh.Score("player-d")
	if !ok || active.Score != 50 || active.Rank != 1 || active.Season != 2 {
		t.Fatalf("Score(player-d) after restore = %+v/%v, want season two rank one", active, ok)
	}
	entries, err := fresh.FrozenEntries(1)
	if err != nil {
		t.Fatalf("FrozenEntries(1) after restore: %v", err)
	}
	if len(entries) != 3 || entries[0].PlayerID != "player-b" || entries[1].PlayerID != "player-a" || entries[2].PlayerID != "player-c" {
		t.Fatalf("FrozenEntries(1) after restore = %+v, want the season one rows", entries)
	}
	info, ok := fresh.SnapshotInfo(1)
	if !ok || !info.Complete || info.Entries != 3 {
		t.Fatalf("SnapshotInfo(1) after restore = %+v/%v, want the archived snapshot", info, ok)
	}
	frozen, ok := fresh.Frozen("player-d")
	if !ok || frozen.Rank != 1 || frozen.Season != 2 {
		t.Fatalf("Frozen(player-d) after restore = %+v/%v, want the season two row", frozen, ok)
	}
	stats := fresh.Stats()
	if stats.Players != before.Players || stats.FrozenTotal != before.FrozenTotal || stats.AcceptedTotal != before.AcceptedTotal {
		t.Fatalf("Stats() after restore = %+v, want %+v", stats, before)
	}
	if stats.Snapshots != before.Snapshots || stats.Submissions != before.Submissions {
		t.Fatalf("Stats() after restore = %+v, want %+v", stats, before)
	}
	next := mustSubmitSeasonScore(t, fresh, "player-e", 75)
	if next.Season != 2 || next.Rank != 1 || next.Sequence != 5 {
		t.Fatalf("submission after restore = %+v, want season two rank one with sequence 5", next)
	}
	if got := fresh.FrozenCount(2); got != 1 {
		t.Fatalf("FrozenCount(2) after restore = %d, want 1", got)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after rejected restore = %d, want 2", got)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.Season(); got != 2 {
		t.Fatalf("Season after rejected restores = %d, want 2", got)
	}
}

func TestConcurrentSubmitDistinctPlayers(t *testing.T) {
	cfg := seasonTestConfig()
	cfg.MaxPlayers = 16
	l := impl.NewSeasonLeaderboard(cfg)
	const count = 8
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%02d", index)
			score := int64(10 * (index + 1))
			entry, err := l.Submit(impl.ScoreSubmission{PlayerID: playerID, Score: score})
			if err != nil {
				failures <- fmt.Errorf("Submit(%s): %w", playerID, err)
				return
			}
			if entry.PlayerID != playerID || entry.Score != score || entry.Season != 1 {
				failures <- fmt.Errorf("Submit(%s) entry = %+v", playerID, entry)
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
	if stats.Submissions != count || stats.AcceptedTotal != count || stats.RejectedTotal != 0 {
		t.Fatalf("Stats() = %+v, want %d accepted submissions", stats, count)
	}
	ranks := make(map[int]string, count)
	for i := 0; i < count; i++ {
		playerID := fmt.Sprintf("player-%02d", i)
		report, err := l.RankOf(playerID)
		if err != nil {
			t.Fatalf("RankOf(%s): %v", playerID, err)
		}
		if report.Rank < 1 || report.Rank > count {
			t.Fatalf("RankOf(%s) = %d, want a rank within one through %d", playerID, report.Rank, count)
		}
		if other, ok := ranks[report.Rank]; ok {
			t.Fatalf("players %s and %s share rank %d", other, playerID, report.Rank)
		}
		ranks[report.Rank] = playerID
	}
	top, err := l.Top(4)
	if err != nil {
		t.Fatalf("Top(4): %v", err)
	}
	if len(top) != 4 || top[0].Score != 80 || top[1].Score != 70 || top[2].Score != 60 || top[3].Score != 50 {
		t.Fatalf("Top(4) = %+v, want the four highest scores", top)
	}
}
