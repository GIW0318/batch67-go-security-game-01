package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-pvp-season-rating"
)

func arenaTestConfig() impl.ArenaConfig {
	return impl.ArenaConfig{
		MaxPlayers:      8,
		MaxMatches:      6,
		MaxBatch:        4,
		MinRating:       0,
		MaxRating:       1000,
		PlacementRating: 500,
		WinDelta:        20,
		LossDelta:       15,
		TierWidth:       100,
		MaxTop:          4,
		SeasonRetention: 1,
	}
}

func mustRegisterArenaPlayer(t *testing.T, a *impl.Arena, playerID string) impl.PlayerRecord {
	t.Helper()
	record, err := a.RegisterPlayer(playerID)
	if err != nil {
		t.Fatalf("RegisterPlayer(%q): %v", playerID, err)
	}
	return record
}

func mustSettleArenaMatch(t *testing.T, a *impl.Arena, ticketID, playerID string, won bool) impl.SettleResult {
	t.Helper()
	result, err := a.SettleMatch(impl.MatchSettlement{TicketID: ticketID, PlayerID: playerID, Won: won})
	if err != nil {
		t.Fatalf("SettleMatch(%q, %q, %v): %v", ticketID, playerID, won, err)
	}
	return result
}

func TestConfigureRejectsDegenerateArenaBounds(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	if err := a.Configure(impl.ArenaConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	badPlacement := arenaTestConfig()
	badPlacement.PlacementRating = 1001
	if err := a.Configure(badPlacement); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(placement above maximum) error = %v, want ErrInvalidArgument", err)
	}
	badTop := arenaTestConfig()
	badTop.MaxTop = 9
	if err := a.Configure(badTop); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(top above roster) error = %v, want ErrInvalidArgument", err)
	}
	got := a.Config()
	if got.MaxPlayers != 8 || got.MaxMatches != 6 || got.MaxBatch != 4 || got.MaxRating != 1000 || got.PlacementRating != 500 || got.MaxTop != 4 {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterBoundsAndKeepsRatings(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	first := mustRegisterArenaPlayer(t, a, "player-a")
	if first.Rating != 500 || first.Season != 1 || first.State != impl.RatingActive {
		t.Fatalf("registered record = %+v, want an active placement rating", first)
	}
	tight := impl.ArenaConfig{
		MaxPlayers:      8,
		MaxMatches:      6,
		MaxBatch:        2,
		MinRating:       0,
		MaxRating:       500,
		PlacementRating: 400,
		WinDelta:        10,
		LossDelta:       5,
		TierWidth:       50,
		MaxTop:          2,
		SeasonRetention: 2,
	}
	if err := a.Configure(tight); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	got := a.Config()
	if got.MaxRating != 500 || got.WinDelta != 10 || got.TierWidth != 50 || got.MaxTop != 2 || got.MaxBatch != 2 {
		t.Fatalf("Config after configure = %+v, want the tight bounds", got)
	}
	kept, ok := a.PlayerRating("player-a")
	if !ok || kept.Rating != 500 || kept.Season != 1 || kept.State != impl.RatingActive {
		t.Fatalf("player-a after configure = %+v/%v, want the rating untouched", kept, ok)
	}
	pinned := mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	if pinned.Rating != 500 || !pinned.Clamped {
		t.Fatalf("win at the new ceiling = %+v, want 500 clamped", pinned)
	}
	dropped := mustSettleArenaMatch(t, a, "ticket-2", "player-a", false)
	if dropped.Rating != 495 || dropped.Clamped {
		t.Fatalf("loss under the new delta = %+v, want 495 unclamped", dropped)
	}
}

func TestRegisterPlayerSeedsPlacementRating(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	record := mustRegisterArenaPlayer(t, a, "player-a")
	if record.PlayerID != "player-a" || record.Rating != 500 || record.Wins != 0 || record.Losses != 0 || record.Season != 1 || record.State != impl.RatingActive || record.Sequence != 1 {
		t.Fatalf("registered record = %+v, want an active 500 at sequence 1", record)
	}
	if _, err := a.RegisterPlayer("player-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate registration error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.RegisterPlayer(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty registration error = %v, want ErrInvalidArgument", err)
	}
	stats := a.Stats()
	if stats.Registrations != 1 || stats.Players != 1 || stats.Active != 1 || stats.Archived != 0 || stats.Matches != 0 || stats.TopRating != 500 {
		t.Fatalf("stats = %+v, want one active placement registration", stats)
	}
	if got := a.PlayerCount(); got != 1 {
		t.Fatalf("PlayerCount = %d, want 1", got)
	}
}

func TestRegisterBatchRejectsDuplicatesAndEmptyIdentities(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	if _, err := a.RegisterBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.RegisterBatch([]string{"player-a", "player-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate player batch error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.RegisterBatch([]string{"player-a", ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identity batch error = %v, want ErrInvalidArgument", err)
	}
	over := []string{"player-a", "player-b", "player-c", "player-d", "player-e"}
	if _, err := a.RegisterBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("over batch limit error = %v, want ErrBatchBudget", err)
	}
	result, err := a.RegisterBatch([]string{"player-a", "player-b", "player-c"})
	if err != nil {
		t.Fatalf("RegisterBatch(valid): %v", err)
	}
	if result.Accepted != 3 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three accepted", result)
	}
	if got := a.PlayerCount(); got != 3 {
		t.Fatalf("PlayerCount after batch = %d, want 3", got)
	}
	for _, playerID := range []string{"player-a", "player-b", "player-c"} {
		record, ok := a.PlayerRating(playerID)
		if !ok || record.Rating != 500 || record.State != impl.RatingActive {
			t.Fatalf("%s after batch = %+v/%v, want an active placement rating", playerID, record, ok)
		}
	}
	if _, err := a.RegisterBatch([]string{"player-d", "player-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with an active player error = %v, want ErrInvalidArgument", err)
	}
	if got := a.PlayerCount(); got != 3 {
		t.Fatalf("PlayerCount after rejected batch = %d, want 3", got)
	}
}

func TestSettleMatchRaisesRatingAndCountsWin(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	mustRegisterArenaPlayer(t, a, "player-a")
	won := mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	if won.TicketID != "ticket-1" || won.PlayerID != "player-a" || won.Rating != 520 || !won.Won || won.Season != 1 || won.Sequence != 2 || won.Clamped {
		t.Fatalf("won settlement = %+v, want 520 at sequence 2", won)
	}
	lost := mustSettleArenaMatch(t, a, "ticket-2", "player-a", false)
	if lost.Rating != 505 || lost.Won || lost.Sequence != 3 || lost.Clamped {
		t.Fatalf("lost settlement = %+v, want 505 at sequence 3", lost)
	}
	record, ok := a.PlayerRating("player-a")
	if !ok || record.Rating != 505 || record.Wins != 1 || record.Losses != 1 || record.Sequence != 3 || record.State != impl.RatingActive {
		t.Fatalf("player-a record = %+v/%v, want one win and one loss", record, ok)
	}
	stats := a.Stats()
	if stats.Settlements != 2 || stats.Rejections != 0 || stats.Matches != 2 || stats.TopRating != 520 {
		t.Fatalf("stats = %+v, want two accepted settlements", stats)
	}
	if got := a.MatchCount(); got != 2 {
		t.Fatalf("MatchCount = %d, want 2", got)
	}
}

func TestSettleMatchRejectsConsumedTicket(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	mustRegisterArenaPlayer(t, a, "player-a")
	mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	if _, err := a.SettleMatch(impl.MatchSettlement{TicketID: "ticket-1", PlayerID: "player-a", Won: true}); !errors.Is(err, impl.ErrTicketConsumed) {
		t.Fatalf("replayed ticket error = %v, want ErrTicketConsumed", err)
	}
	if _, err := a.SettleMatch(impl.MatchSettlement{TicketID: "", PlayerID: "player-a", Won: true}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty ticket error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.SettleMatch(impl.MatchSettlement{TicketID: "ticket-2", PlayerID: "", Won: true}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty player error = %v, want ErrInvalidArgument", err)
	}
	record, ok := a.PlayerRating("player-a")
	if !ok || record.Rating != 520 || record.Sequence != 2 || record.Wins != 1 {
		t.Fatalf("player-a after rejected replays = %+v/%v, want the first settlement intact", record, ok)
	}
	stats := a.Stats()
	if stats.Settlements != 1 || stats.Rejections != 3 || stats.Matches != 1 {
		t.Fatalf("stats = %+v, want one accepted settlement and three rejections", stats)
	}
}

func TestSettleMatchRejectsUnknownAndArchivedPlayers(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	if _, err := a.SettleMatch(impl.MatchSettlement{TicketID: "ticket-1", PlayerID: "player-ghost", Won: true}); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("unknown player error = %v, want ErrPlayerNotFound", err)
	}
	mustRegisterArenaPlayer(t, a, "player-a")
	if got := a.RotateSeason(); got != 2 {
		t.Fatalf("RotateSeason = %d, want 2", got)
	}
	if _, err := a.SettleMatch(impl.MatchSettlement{TicketID: "ticket-2", PlayerID: "player-a", Won: true}); !errors.Is(err, impl.ErrSeasonStale) {
		t.Fatalf("archived player settlement error = %v, want ErrSeasonStale", err)
	}
	if _, err := a.RankOf("player-a"); !errors.Is(err, impl.ErrSeasonStale) {
		t.Fatalf("archived rank error = %v, want ErrSeasonStale", err)
	}
	if _, err := a.TierOf("player-a"); !errors.Is(err, impl.ErrSeasonStale) {
		t.Fatalf("archived tier error = %v, want ErrSeasonStale", err)
	}
	stats := a.Stats()
	if stats.Settlements != 0 || stats.Rejections != 2 || stats.Matches != 0 {
		t.Fatalf("stats = %+v, want no accepted settlement", stats)
	}
}

func TestSettleBatchEnforcesTicketAndBatchBudgets(t *testing.T) {
	cfg := arenaTestConfig()
	cfg.MaxBatch = 3
	cfg.MaxMatches = 4
	a := impl.NewArena(cfg)
	for _, playerID := range []string{"player-a", "player-b", "player-c"} {
		mustRegisterArenaPlayer(t, a, playerID)
	}
	over := []impl.MatchSettlement{
		{TicketID: "ticket-1", PlayerID: "player-a", Won: true},
		{TicketID: "ticket-2", PlayerID: "player-b", Won: true},
		{TicketID: "ticket-3", PlayerID: "player-c", Won: true},
		{TicketID: "ticket-4", PlayerID: "player-a", Won: true},
	}
	if _, err := a.SettleBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("over batch limit error = %v, want ErrBatchBudget", err)
	}
	duplicated := []impl.MatchSettlement{
		{TicketID: "ticket-1", PlayerID: "player-a", Won: true},
		{TicketID: "ticket-1", PlayerID: "player-b", Won: true},
	}
	if _, err := a.SettleBatch(duplicated); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate ticket batch error = %v, want ErrInvalidArgument", err)
	}
	unknown := []impl.MatchSettlement{
		{TicketID: "ticket-1", PlayerID: "player-a", Won: true},
		{TicketID: "ticket-2", PlayerID: "player-ghost", Won: true},
	}
	if _, err := a.SettleBatch(unknown); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("unknown player batch error = %v, want ErrPlayerNotFound", err)
	}
	if got := a.MatchCount(); got != 0 {
		t.Fatalf("MatchCount after rejected batches = %d, want 0", got)
	}
	result, err := a.SettleBatch([]impl.MatchSettlement{
		{TicketID: "ticket-1", PlayerID: "player-a", Won: true},
		{TicketID: "ticket-2", PlayerID: "player-b", Won: true},
		{TicketID: "ticket-3", PlayerID: "player-c", Won: true},
	})
	if err != nil {
		t.Fatalf("SettleBatch(valid): %v", err)
	}
	if result.Accepted != 3 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three accepted", result)
	}
	if got := a.MatchCount(); got != 3 {
		t.Fatalf("MatchCount after batch = %d, want 3", got)
	}
	noRoom := []impl.MatchSettlement{
		{TicketID: "ticket-4", PlayerID: "player-a", Won: true},
		{TicketID: "ticket-5", PlayerID: "player-b", Won: true},
	}
	if _, err := a.SettleBatch(noRoom); !errors.Is(err, impl.ErrTicketCapacity) {
		t.Fatalf("over ticket capacity batch error = %v, want ErrTicketCapacity", err)
	}
	if got := a.MatchCount(); got != 3 {
		t.Fatalf("MatchCount after rejected capacity batch = %d, want 3", got)
	}
	for _, playerID := range []string{"player-a", "player-b", "player-c"} {
		record, ok := a.PlayerRating(playerID)
		if !ok || record.Rating != 520 {
			t.Fatalf("%s after rejected capacity batch = %+v/%v, want 520", playerID, record, ok)
		}
	}
	single := mustSettleArenaMatch(t, a, "ticket-4", "player-a", true)
	if single.Rating != 540 {
		t.Fatalf("single settlement after capacity batch = %+v, want 540", single)
	}
	if _, err := a.SettleMatch(impl.MatchSettlement{TicketID: "ticket-5", PlayerID: "player-b", Won: true}); !errors.Is(err, impl.ErrTicketCapacity) {
		t.Fatalf("full ledger error = %v, want ErrTicketCapacity", err)
	}
	stats := a.Stats()
	if stats.Settlements != 4 || stats.Rejections != 5 || stats.Matches != 4 {
		t.Fatalf("stats = %+v, want four settlements and five rejections", stats)
	}
}

func TestRankOfOrdersByRatingThenEarlierSequence(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	mustRegisterArenaPlayer(t, a, "player-a")
	mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	mustRegisterArenaPlayer(t, a, "player-b")
	mustSettleArenaMatch(t, a, "ticket-2", "player-b", true)
	mustSettleArenaMatch(t, a, "ticket-3", "player-b", true)
	mustRegisterArenaPlayer(t, a, "player-c")
	mustSettleArenaMatch(t, a, "ticket-4", "player-c", true)
	mustRegisterArenaPlayer(t, a, "player-d")
	mustSettleArenaMatch(t, a, "ticket-5", "player-d", true)
	mustSettleArenaMatch(t, a, "ticket-6", "player-d", true)
	cases := []struct {
		player string
		rank   int
		rating int64
	}{
		{"player-b", 1, 540},
		{"player-d", 2, 540},
		{"player-a", 3, 520},
		{"player-c", 4, 520},
	}
	for _, c := range cases {
		report, err := a.RankOf(c.player)
		if err != nil {
			t.Fatalf("RankOf(%q): %v", c.player, err)
		}
		if report.PlayerID != c.player || report.Rank != c.rank || report.Rating != c.rating || report.Season != 1 {
			t.Fatalf("RankOf(%q) = %+v, want rank %d at %d", c.player, report, c.rank, c.rating)
		}
	}
	top, err := a.TopRated(2)
	if err != nil {
		t.Fatalf("TopRated(2): %v", err)
	}
	if len(top) != 2 || top[0].PlayerID != "player-b" || top[0].Rank != 1 || top[1].PlayerID != "player-d" || top[1].Rank != 2 {
		t.Fatalf("TopRated(2) = %+v, want player-b then player-d", top)
	}
}

func TestTopRatedEnforcesCeilingBudget(t *testing.T) {
	cfg := arenaTestConfig()
	cfg.MaxTop = 3
	a := impl.NewArena(cfg)
	for i := 1; i <= 5; i++ {
		playerID := fmt.Sprintf("player-%d", i)
		mustRegisterArenaPlayer(t, a, playerID)
		mustSettleArenaMatch(t, a, fmt.Sprintf("ticket-%d", i), playerID, true)
	}
	for _, limit := range []int{0, -1} {
		if _, err := a.TopRated(limit); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("TopRated(%d) error = %v, want ErrInvalidArgument", limit, err)
		}
	}
	if _, err := a.TopRated(4); !errors.Is(err, impl.ErrTopBudget) {
		t.Fatalf("TopRated(4) error = %v, want ErrTopBudget", err)
	}
	top, err := a.TopRated(3)
	if err != nil {
		t.Fatalf("TopRated(3): %v", err)
	}
	if len(top) != 3 || top[0].PlayerID != "player-5" || top[1].PlayerID != "player-4" || top[2].PlayerID != "player-3" {
		t.Fatalf("TopRated(3) = %+v, want player-5, player-4, player-3", top)
	}
	for i, entry := range top {
		if entry.Rank != i+1 || entry.Rating != 520 {
			t.Fatalf("TopRated(3)[%d] = %+v, want rank %d at 520", i, entry, i+1)
		}
	}
}

func TestRosterCapacityCountsArchivedPlayers(t *testing.T) {
	cfg := arenaTestConfig()
	cfg.MaxPlayers = 3
	cfg.MaxBatch = 2
	cfg.MaxMatches = 5
	a := impl.NewArena(cfg)
	for _, playerID := range []string{"player-a", "player-b", "player-c"} {
		mustRegisterArenaPlayer(t, a, playerID)
	}
	if _, err := a.RegisterPlayer("player-d"); !errors.Is(err, impl.ErrRosterCapacity) {
		t.Fatalf("over roster capacity error = %v, want ErrRosterCapacity", err)
	}
	if _, err := a.RegisterPlayer("player-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("re-registration error = %v, want ErrInvalidArgument", err)
	}
	mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	if got := a.RotateSeason(); got != 2 {
		t.Fatalf("RotateSeason = %d, want 2", got)
	}
	if got := a.ArchivedCount(); got != 3 {
		t.Fatalf("ArchivedCount = %d, want 3", got)
	}
	if _, err := a.RegisterPlayer("player-d"); !errors.Is(err, impl.ErrRosterCapacity) {
		t.Fatalf("new player with archived roster error = %v, want ErrRosterCapacity", err)
	}
	reactivated := mustRegisterArenaPlayer(t, a, "player-a")
	if reactivated.Rating != 500 || reactivated.Season != 2 || reactivated.State != impl.RatingActive {
		t.Fatalf("reactivated record = %+v, want an active placement rating in season 2", reactivated)
	}
	if got := a.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount after reactivation = %d, want 1", got)
	}
	if got := a.ArchivedCount(); got != 2 {
		t.Fatalf("ArchivedCount after reactivation = %d, want 2", got)
	}
	if err := a.RemovePlayer("player-b"); err != nil {
		t.Fatalf("RemovePlayer(player-b): %v", err)
	}
	if got := a.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after removal = %d, want 2", got)
	}
	added := mustRegisterArenaPlayer(t, a, "player-d")
	if added.Rating != 500 || added.State != impl.RatingActive {
		t.Fatalf("registration after freeing a slot = %+v, want an active placement rating", added)
	}
	if got := a.PlayerCount(); got != 3 {
		t.Fatalf("PlayerCount after refill = %d, want 3", got)
	}
	stats := a.Stats()
	if stats.Removals != 1 || stats.Rotations != 1 || stats.Players != 3 || stats.Active != 2 || stats.Archived != 1 {
		t.Fatalf("stats = %+v, want one removal and one rotation", stats)
	}
}

func TestRotateSeasonArchivesRatingsAndTickets(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	mustRegisterArenaPlayer(t, a, "player-a")
	mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	mustRegisterArenaPlayer(t, a, "player-b")
	mustSettleArenaMatch(t, a, "ticket-2", "player-b", false)
	if got := a.RotateSeason(); got != 2 {
		t.Fatalf("RotateSeason = %d, want 2", got)
	}
	if got := a.Season(); got != 2 {
		t.Fatalf("Season = %d, want 2", got)
	}
	if got := a.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount = %d, want 0", got)
	}
	if got := a.ArchivedCount(); got != 2 {
		t.Fatalf("ArchivedCount = %d, want 2", got)
	}
	if got := a.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount = %d, want 2", got)
	}
	if got := a.MatchCount(); got != 2 {
		t.Fatalf("MatchCount = %d, want the settled tickets retained", got)
	}
	archived, ok := a.PlayerRating("player-a")
	if !ok || archived.Rating != 520 || archived.Season != 1 || archived.State != impl.RatingArchived || archived.Wins != 1 {
		t.Fatalf("player-a after rotation = %+v/%v, want an archived season one rating", archived, ok)
	}
	if _, err := a.RankOf("player-a"); !errors.Is(err, impl.ErrSeasonStale) {
		t.Fatalf("archived rank error = %v, want ErrSeasonStale", err)
	}
	for _, count := range a.TierDistribution() {
		if count.Players != 0 {
			t.Fatalf("tier distribution after rotation contains %+v, want every tier empty", count)
		}
	}
	reactivated := mustRegisterArenaPlayer(t, a, "player-a")
	if reactivated.Rating != 500 || reactivated.Season != 2 || reactivated.Wins != 0 || reactivated.Losses != 0 {
		t.Fatalf("reactivated record = %+v, want a fresh placement in season 2", reactivated)
	}
	fresh := mustSettleArenaMatch(t, a, "ticket-3", "player-a", true)
	if fresh.Rating != 520 || fresh.Season != 2 {
		t.Fatalf("season two settlement = %+v, want 520 in season 2", fresh)
	}
	tier, err := a.TierOf("player-a")
	if err != nil {
		t.Fatalf("TierOf(player-a): %v", err)
	}
	if tier.Tier != 6 || tier.Floor != 500 || tier.Ceiling != 599 || tier.Rating != 520 {
		t.Fatalf("TierOf(player-a) = %+v, want tier 6 over 500..599", tier)
	}
	if got := a.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount after resubmission = %d, want 1", got)
	}
	if got := a.ArchivedCount(); got != 1 {
		t.Fatalf("ArchivedCount after resubmission = %d, want 1", got)
	}
}

func TestCompactReclaimsArchivedRecordsAndTickets(t *testing.T) {
	cfg := arenaTestConfig()
	cfg.MaxBatch = 2
	a := impl.NewArena(cfg)
	mustRegisterArenaPlayer(t, a, "player-a")
	mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	mustRegisterArenaPlayer(t, a, "player-b")
	mustSettleArenaMatch(t, a, "ticket-2", "player-b", true)
	if got := a.RotateSeason(); got != 2 {
		t.Fatalf("first rotation = %d, want 2", got)
	}
	mustRegisterArenaPlayer(t, a, "player-c")
	mustSettleArenaMatch(t, a, "ticket-3", "player-c", true)
	first, err := a.Compact()
	if err != nil {
		t.Fatalf("Compact at season 2: %v", err)
	}
	if first.Records != 0 || first.Tickets != 0 || first.Pending != 2 || first.Season != 2 {
		t.Fatalf("compaction at season 2 = %+v, want everything retained", first)
	}
	if got := a.RotateSeason(); got != 3 {
		t.Fatalf("second rotation = %d, want 3", got)
	}
	second, err := a.Compact()
	if err != nil {
		t.Fatalf("Compact at season 3: %v", err)
	}
	if second.Records != 2 || second.Tickets != 2 || second.Pending != 1 || second.Season != 3 {
		t.Fatalf("compaction at season 3 = %+v, want two records and two tickets reclaimed", second)
	}
	if got := a.PlayerCount(); got != 1 {
		t.Fatalf("PlayerCount after compaction = %d, want 1", got)
	}
	if got := a.MatchCount(); got != 1 {
		t.Fatalf("MatchCount after compaction = %d, want 1", got)
	}
	if _, ok := a.PlayerRating("player-a"); ok {
		t.Fatal("PlayerRating returned a reclaimed record")
	}
	if _, ok := a.PlayerRating("player-c"); !ok {
		t.Fatal("PlayerRating dropped a record inside the retention window")
	}
	last := a.Compaction()
	if last.Records != 2 || last.Tickets != 2 || last.Pending != 1 || last.Season != 3 {
		t.Fatalf("Compaction = %+v, want the latest pass", last)
	}
	if got := a.RotateSeason(); got != 4 {
		t.Fatalf("third rotation = %d, want 4", got)
	}
	third, err := a.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.Records != 1 || third.Tickets != 1 || third.Pending != 0 {
		t.Fatalf("third compaction = %+v, want the retained record reclaimed", third)
	}
	if got := a.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount after third compaction = %d, want 0", got)
	}
	if got := a.MatchCount(); got != 0 {
		t.Fatalf("MatchCount after third compaction = %d, want 0", got)
	}
	stats := a.Stats()
	if stats.Compactions != 3 || stats.Reclaimed != 3 || stats.TicketsReclaimed != 3 {
		t.Fatalf("stats after compactions = %+v, want three passes reclaiming three records and tickets", stats)
	}
}

func TestSnapshotRestorePreservesRatingsTicketsAndSeason(t *testing.T) {
	a := impl.NewArena(arenaTestConfig())
	mustRegisterArenaPlayer(t, a, "player-a")
	mustSettleArenaMatch(t, a, "ticket-1", "player-a", true)
	if got := a.RotateSeason(); got != 2 {
		t.Fatalf("RotateSeason = %d, want 2", got)
	}
	mustRegisterArenaPlayer(t, a, "player-c")
	mustSettleArenaMatch(t, a, "ticket-2", "player-c", true)
	before := a.Stats()
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewArena(arenaTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Season(); got != 2 {
		t.Fatalf("restored season = %d, want 2", got)
	}
	if got := restored.PlayerCount(); got != 2 {
		t.Fatalf("restored PlayerCount = %d, want 2", got)
	}
	if got := restored.ActiveCount(); got != 1 {
		t.Fatalf("restored ActiveCount = %d, want 1", got)
	}
	if got := restored.ArchivedCount(); got != 1 {
		t.Fatalf("restored ArchivedCount = %d, want 1", got)
	}
	if got := restored.MatchCount(); got != 2 {
		t.Fatalf("restored MatchCount = %d, want 2", got)
	}
	archived, ok := restored.PlayerRating("player-a")
	if !ok || archived.Rating != 520 || archived.Season != 1 || archived.State != impl.RatingArchived {
		t.Fatalf("restored player-a = %+v/%v, want an archived season one rating", archived, ok)
	}
	active, ok := restored.PlayerRating("player-c")
	if !ok || active.Rating != 520 || active.Season != 2 || active.State != impl.RatingActive {
		t.Fatalf("restored player-c = %+v/%v, want an active season two rating", active, ok)
	}
	rank, err := restored.RankOf("player-c")
	if err != nil {
		t.Fatalf("RankOf(player-c) after restore: %v", err)
	}
	if rank.Rank != 1 || rank.Rating != 520 {
		t.Fatalf("rank after restore = %+v, want rank 1 at 520", rank)
	}
	next := mustSettleArenaMatch(t, restored, "ticket-3", "player-c", true)
	if next.Rating != 540 || next.Season != 2 {
		t.Fatalf("settlement after restore = %+v, want 540 in season 2", next)
	}
	stats := restored.Stats()
	if stats.Settlements != before.Settlements+1 || stats.Players != 2 {
		t.Fatalf("stats after restore = %+v, want the snapshotted counters plus one settlement", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Season(); got != 2 {
		t.Fatalf("Season after rejected restore = %d, want 2", got)
	}
	if got := restored.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount after rejected restore = %d, want 2", got)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentSettleDistinctPlayers(t *testing.T) {
	cfg := arenaTestConfig()
	cfg.MaxPlayers = 12
	cfg.MaxMatches = 12
	cfg.MaxTop = 4
	a := impl.NewArena(cfg)
	const count = 12
	for i := 0; i < count; i++ {
		mustRegisterArenaPlayer(t, a, fmt.Sprintf("player-%02d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%02d", index)
			ticketID := fmt.Sprintf("ticket-%02d", index)
			result, err := a.SettleMatch(impl.MatchSettlement{TicketID: ticketID, PlayerID: playerID, Won: true})
			if err != nil {
				failures <- fmt.Errorf("SettleMatch(%q): %w", playerID, err)
				return
			}
			if result.Rating != 520 || result.Season != 1 || !result.Won {
				failures <- fmt.Errorf("SettleMatch(%q) result = %+v", playerID, result)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent settlement: %v", err)
	}
	stats := a.Stats()
	if stats.Settlements != count || stats.Rejections != 0 || stats.Matches != count || stats.Active != count {
		t.Fatalf("stats = %+v, want %d accepted settlements", stats, count)
	}
	if got := a.MatchCount(); got != count {
		t.Fatalf("MatchCount = %d, want %d", got, count)
	}
	ranks := make(map[int]struct{}, count)
	for i := 0; i < count; i++ {
		playerID := fmt.Sprintf("player-%02d", i)
		record, ok := a.PlayerRating(playerID)
		if !ok || record.Rating != 520 || record.State != impl.RatingActive {
			t.Fatalf("%s = %+v/%v, want an active 520", playerID, record, ok)
		}
		report, err := a.RankOf(playerID)
		if err != nil {
			t.Fatalf("RankOf(%q): %v", playerID, err)
		}
		if report.Rating != 520 || report.Rank < 1 || report.Rank > count {
			t.Fatalf("RankOf(%q) = %+v, want a rank between 1 and %d", playerID, report, count)
		}
		ranks[report.Rank] = struct{}{}
	}
	if len(ranks) != count {
		t.Fatalf("ranks = %v, want %d distinct ranks", ranks, count)
	}
	top, err := a.TopRated(4)
	if err != nil {
		t.Fatalf("TopRated(4): %v", err)
	}
	if len(top) != 4 {
		t.Fatalf("TopRated(4) length = %d, want 4", len(top))
	}
	for _, entry := range top {
		if entry.Rating != 520 {
			t.Fatalf("TopRated(4) entry = %+v, want 520", entry)
		}
	}
}
