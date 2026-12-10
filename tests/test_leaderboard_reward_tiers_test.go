package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-leaderboard-reward-tiers"
)

func leaderboardTestConfig() impl.Config {
	return impl.Config{
		MaxBands:      6,
		MaxRank:       20,
		MaxRanks:      16,
		MaxAwards:     16,
		SettleBudget:  3,
		CompactBudget: 2,
	}
}

func newLeaderboard(t *testing.T) *impl.LeaderboardRewardTiers {
	t.Helper()
	return impl.NewLeaderboardRewardTiers(leaderboardTestConfig())
}

func mustDefineBand(t *testing.T, l *impl.LeaderboardRewardTiers, bandID string, from, to int, amount int64, quota int) impl.RewardBand {
	t.Helper()
	band, err := l.DefineBand(impl.RewardBand{BandID: bandID, FromRank: from, ToRank: to, Amount: amount, Quota: quota})
	if err != nil {
		t.Fatalf("DefineBand(%s): %v", bandID, err)
	}
	return band
}

func mustRegisterRank(t *testing.T, l *impl.LeaderboardRewardTiers, rank int, playerID string) impl.RankEntry {
	t.Helper()
	entry, err := l.RegisterRank(rank, playerID)
	if err != nil {
		t.Fatalf("RegisterRank(%d, %s): %v", rank, playerID, err)
	}
	return entry
}

func mustAward(t *testing.T, l *impl.LeaderboardRewardTiers, rank int) impl.AwardReceipt {
	t.Helper()
	receipt, err := l.Award(rank)
	if err != nil {
		t.Fatalf("Award(%d): %v", rank, err)
	}
	return receipt
}

func TestNewLeaderboardReportsEmptyState(t *testing.T) {
	l := newLeaderboard(t)
	if got := l.Config(); got != leaderboardTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, leaderboardTestConfig())
	}
	if got := l.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := l.Season(); got != 1 {
		t.Fatalf("Season() = %d, want 1", got)
	}
	if got := l.Sequence(); got != 0 {
		t.Fatalf("Sequence() = %d, want 0", got)
	}
	if got := len(l.Bands()); got != 0 {
		t.Fatalf("Bands() has %d definitions, want 0", got)
	}
	if got := len(l.BandsInSeason(1)); got != 0 {
		t.Fatalf("BandsInSeason(1) has %d definitions, want 0", got)
	}
	if got := len(l.Ranks()); got != 0 {
		t.Fatalf("Ranks() has %d entries, want 0", got)
	}
	if got := len(l.RanksInSeason(1)); got != 0 {
		t.Fatalf("RanksInSeason(1) has %d entries, want 0", got)
	}
	if got := l.TotalRanks(); got != 0 {
		t.Fatalf("TotalRanks() = %d, want 0", got)
	}
	if _, ok := l.Band("band-1"); ok {
		t.Fatal("Band reported a band that was never defined")
	}
	if _, ok := l.BandForRank(1); ok {
		t.Fatal("BandForRank reported a band that was never defined")
	}
	if _, ok := l.Rank(1); ok {
		t.Fatal("Rank reported an entry that was never registered")
	}
	if _, ok := l.RankInSeason(1, 1); ok {
		t.Fatal("RankInSeason reported an entry that was never registered")
	}
	if _, ok := l.RankOf("alice"); ok {
		t.Fatal("RankOf reported an entry that was never registered")
	}
	if _, ok := l.LookupAward(1); ok {
		t.Fatal("LookupAward reported an award that was never paid")
	}
	if _, ok := l.LookupAwardInSeason(1, 1); ok {
		t.Fatal("LookupAwardInSeason reported an award that was never paid")
	}
	if _, ok := l.PlayerAward("alice"); ok {
		t.Fatal("PlayerAward reported an award that was never paid")
	}
	if got := l.BandAwardCount("band-1"); got != 0 {
		t.Fatalf("BandAwardCount(unknown) = %d, want 0", got)
	}
	if got := l.BandPaid("band-1"); got != 0 {
		t.Fatalf("BandPaid(unknown) = %d, want 0", got)
	}
	if got := l.BandRemaining("band-1"); got != 0 {
		t.Fatalf("BandRemaining(unknown) = %d, want 0", got)
	}
	if got := l.PendingAwards(); got != 0 {
		t.Fatalf("PendingAwards() = %d, want 0", got)
	}
	stats := l.Stats()
	if stats.Bands != 0 || stats.Ranks != 0 || stats.Pending != 0 || stats.Awards != 0 || stats.Paid != 0 {
		t.Fatalf("Stats() = %+v, want an empty index", stats)
	}
	if stats.Generation != 1 || stats.Season != 1 || stats.Sequence != 0 {
		t.Fatalf("Stats() = %+v, want generation 1 in season 1 at sequence 0", stats)
	}
	band := mustDefineBand(t, l, "band-1", 1, 3, 100, 2)
	if band.BandID != "band-1" || band.Season != 1 || band.FromRank != 1 || band.ToRank != 3 {
		t.Fatalf("first band = %+v, want band-1 over ranks 1 through 3", band)
	}
	if band.Amount != 100 || band.Quota != 2 || band.Sequence != 1 {
		t.Fatalf("first band = %+v, want amount 100, quota 2 and sequence 1", band)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newLeaderboard(t)
	base := l.Config()
	invalid := []impl.Config{
		{MaxBands: 0, MaxRank: 20, MaxRanks: 16, MaxAwards: 16, SettleBudget: 3, CompactBudget: 2},
		{MaxBands: 6, MaxRank: 0, MaxRanks: 16, MaxAwards: 16, SettleBudget: 3, CompactBudget: 2},
		{MaxBands: 6, MaxRank: 20, MaxRanks: 0, MaxAwards: 16, SettleBudget: 3, CompactBudget: 2},
		{MaxBands: 6, MaxRank: 20, MaxRanks: 16, MaxAwards: 0, SettleBudget: 3, CompactBudget: 2},
		{MaxBands: 6, MaxRank: 20, MaxRanks: 16, MaxAwards: 16, SettleBudget: 0, CompactBudget: 2},
		{MaxBands: 6, MaxRank: 20, MaxRanks: 16, MaxAwards: 16, SettleBudget: 3, CompactBudget: 0},
		{MaxBands: -1, MaxRank: 20, MaxRanks: 16, MaxAwards: 16, SettleBudget: 3, CompactBudget: 2},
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
}

func TestConfigureAppliesBoundsAndKeepsState(t *testing.T) {
	l := newLeaderboard(t)
	mustDefineBand(t, l, "band-a", 1, 5, 10, 5)
	mustRegisterRank(t, l, 1, "alice")
	mustAward(t, l, 1)
	tight := impl.Config{
		MaxBands:      1,
		MaxRank:       10,
		MaxRanks:      2,
		MaxAwards:     1,
		SettleBudget:  1,
		CompactBudget: 1,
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
	if _, ok := l.Band("band-a"); !ok {
		t.Fatal("Band(band-a) disappeared after reconfiguration")
	}
	if entry, ok := l.Rank(1); !ok || entry.PlayerID != "alice" || !entry.Awarded {
		t.Fatalf("Rank(1) = %+v/%v, want the awarded entry", entry, ok)
	}
	if _, ok := l.LookupAward(1); !ok {
		t.Fatal("LookupAward(1) disappeared after reconfiguration")
	}
	if _, err := l.DefineBand(impl.RewardBand{BandID: "band-b", FromRank: 6, ToRank: 6, Amount: 1, Quota: 1}); !errors.Is(err, impl.ErrBandLimit) {
		t.Fatalf("DefineBand past the band budget = %v, want ErrBandLimit", err)
	}
	mustRegisterRank(t, l, 2, "bob")
	if _, err := l.RegisterRank(3, "carol"); !errors.Is(err, impl.ErrRankLimit) {
		t.Fatalf("RegisterRank past the rank budget = %v, want ErrRankLimit", err)
	}
	if _, err := l.Award(2); !errors.Is(err, impl.ErrAwardLimit) {
		t.Fatalf("Award past the award budget = %v, want ErrAwardLimit", err)
	}
	if got := l.TotalRanks(); got != 2 {
		t.Fatalf("TotalRanks() = %d, want 2", got)
	}
}

func TestDefineBandRegistersRankRanges(t *testing.T) {
	l := newLeaderboard(t)
	first := mustDefineBand(t, l, "band-1", 1, 3, 100, 3)
	second := mustDefineBand(t, l, "band-2", 4, 10, 50, 7)
	if first.Season != 1 || first.Sequence != 1 || first.Amount != 100 || first.Quota != 3 {
		t.Fatalf("first band = %+v, want season 1, sequence 1, amount 100 and quota 3", first)
	}
	if second.Season != 1 || second.Sequence != 2 || second.Amount != 50 || second.Quota != 7 {
		t.Fatalf("second band = %+v, want season 1, sequence 2, amount 50 and quota 7", second)
	}
	bands := l.Bands()
	if len(bands) != 2 || bands[0].BandID != "band-1" || bands[1].BandID != "band-2" {
		t.Fatalf("Bands() = %+v, want band-1 then band-2", bands)
	}
	if got := l.BandsInSeason(1); len(got) != 2 {
		t.Fatalf("BandsInSeason(1) = %+v, want two bands", got)
	}
	if stored, ok := l.Band("band-2"); !ok || stored.FromRank != 4 || stored.ToRank != 10 {
		t.Fatalf("Band(band-2) = %+v/%v, want the second band", stored, ok)
	}
	for _, check := range []struct {
		rank   int
		bandID string
	}{
		{1, "band-1"},
		{3, "band-1"},
		{4, "band-2"},
		{10, "band-2"},
	} {
		band, ok := l.BandForRank(check.rank)
		if !ok || band.BandID != check.bandID {
			t.Fatalf("BandForRank(%d) = %+v/%v, want %s", check.rank, band, ok, check.bandID)
		}
	}
	if _, ok := l.BandForRank(0); ok {
		t.Fatal("BandForRank(0) reported a band")
	}
	if _, ok := l.BandForRank(11); ok {
		t.Fatal("BandForRank(11) reported a band")
	}
	if _, err := l.DefineBand(impl.RewardBand{BandID: "band-1", FromRank: 11, ToRank: 12, Amount: 1, Quota: 1}); !errors.Is(err, impl.ErrBandExists) {
		t.Fatalf("duplicate DefineBand = %v, want ErrBandExists", err)
	}
}

func TestDefineBandRejectsInvalidDefinitions(t *testing.T) {
	l := newLeaderboard(t)
	mustDefineBand(t, l, "band-1", 5, 8, 10, 2)
	invalid := []struct {
		band impl.RewardBand
		want error
	}{
		{impl.RewardBand{BandID: "", FromRank: 1, ToRank: 2, Amount: 1, Quota: 1}, impl.ErrInvalidArgument},
		{impl.RewardBand{BandID: "band-x", FromRank: 0, ToRank: 2, Amount: 1, Quota: 1}, impl.ErrInvalidArgument},
		{impl.RewardBand{BandID: "band-x", FromRank: 5, ToRank: 4, Amount: 1, Quota: 1}, impl.ErrInvalidArgument},
		{impl.RewardBand{BandID: "band-x", FromRank: 19, ToRank: 21, Amount: 1, Quota: 1}, impl.ErrInvalidArgument},
		{impl.RewardBand{BandID: "band-x", FromRank: 9, ToRank: 10, Amount: 0, Quota: 1}, impl.ErrInvalidArgument},
		{impl.RewardBand{BandID: "band-x", FromRank: 9, ToRank: 10, Amount: -5, Quota: 1}, impl.ErrInvalidArgument},
		{impl.RewardBand{BandID: "band-x", FromRank: 9, ToRank: 10, Amount: 1, Quota: 0}, impl.ErrInvalidArgument},
		{impl.RewardBand{BandID: "band-x", FromRank: 8, ToRank: 10, Amount: 1, Quota: 1}, impl.ErrBandOverlap},
		{impl.RewardBand{BandID: "band-x", FromRank: 1, ToRank: 5, Amount: 1, Quota: 1}, impl.ErrBandOverlap},
		{impl.RewardBand{BandID: "band-1", FromRank: 15, ToRank: 16, Amount: 1, Quota: 1}, impl.ErrBandExists},
	}
	for i, test := range invalid {
		if _, err := l.DefineBand(test.band); !errors.Is(err, test.want) {
			t.Fatalf("DefineBand(invalid %d) = %v, want %v", i, err, test.want)
		}
	}
	if got := len(l.Bands()); got != 1 {
		t.Fatalf("Bands() has %d definitions after rejected bands, want 1", got)
	}
	if got := l.Sequence(); got != 1 {
		t.Fatalf("Sequence() = %d after rejected bands, want 1", got)
	}
}

func TestRegisterRankIndexesPlayers(t *testing.T) {
	l := newLeaderboard(t)
	entry := mustRegisterRank(t, l, 2, "alice")
	if entry.Season != 1 || entry.Rank != 2 || entry.PlayerID != "alice" || entry.Awarded {
		t.Fatalf("RegisterRank(2, alice) = %+v, want a pending season 1 entry", entry)
	}
	if entry.Sequence != 1 {
		t.Fatalf("RegisterRank(2, alice) sequence = %d, want 1", entry.Sequence)
	}
	mustRegisterRank(t, l, 1, "bob")
	ranks := l.Ranks()
	if len(ranks) != 2 || ranks[0].Rank != 1 || ranks[0].PlayerID != "bob" || ranks[1].Rank != 2 {
		t.Fatalf("Ranks() = %+v, want bob at rank 1 then alice at rank 2", ranks)
	}
	if got, ok := l.RankOf("alice"); !ok || got.Rank != 2 {
		t.Fatalf("RankOf(alice) = %+v/%v, want rank 2", got, ok)
	}
	if got, ok := l.RankInSeason(1, 2); !ok || got.PlayerID != "alice" {
		t.Fatalf("RankInSeason(1, 2) = %+v/%v, want alice", got, ok)
	}
	if _, ok := l.RankInSeason(2, 2); ok {
		t.Fatal("RankInSeason(2, 2) reported a future season entry")
	}
	if got := l.TotalRanks(); got != 2 {
		t.Fatalf("TotalRanks() = %d, want 2", got)
	}
	if _, err := l.RegisterRank(2, "carol"); !errors.Is(err, impl.ErrRankExists) {
		t.Fatalf("duplicate rank = %v, want ErrRankExists", err)
	}
	if _, err := l.RegisterRank(3, "alice"); !errors.Is(err, impl.ErrPlayerRanked) {
		t.Fatalf("duplicate player = %v, want ErrPlayerRanked", err)
	}
	if _, err := l.RegisterRank(0, "dave"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterRank(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterRank(21, "dave"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterRank above MaxRank = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterRank(3, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterRank with an empty player = %v, want ErrInvalidArgument", err)
	}
	if got := l.TotalRanks(); got != 2 {
		t.Fatalf("TotalRanks() after rejected entries = %d, want 2", got)
	}
}

func TestAwardPaysRankedPlayer(t *testing.T) {
	l := newLeaderboard(t)
	mustDefineBand(t, l, "band-1", 1, 3, 100, 2)
	mustRegisterRank(t, l, 2, "alice")
	receipt := mustAward(t, l, 2)
	if receipt.Season != 1 || receipt.Rank != 2 || receipt.PlayerID != "alice" || receipt.BandID != "band-1" {
		t.Fatalf("Award(2) = %+v, want alice in band-1", receipt)
	}
	if receipt.Amount != 100 || receipt.Sequence != 3 {
		t.Fatalf("Award(2) = %+v, want amount 100 at sequence 3", receipt)
	}
	if entry, ok := l.Rank(2); !ok || !entry.Awarded {
		t.Fatalf("Rank(2) = %+v/%v, want it awarded", entry, ok)
	}
	record, ok := l.LookupAward(2)
	if !ok || record.PlayerID != "alice" || record.Amount != 100 || record.BandID != "band-1" {
		t.Fatalf("LookupAward(2) = %+v/%v, want the award", record, ok)
	}
	if got, ok := l.PlayerAward("alice"); !ok || got.Rank != 2 || got.Amount != 100 {
		t.Fatalf("PlayerAward(alice) = %+v/%v, want the same award", got, ok)
	}
	if got := l.BandAwardCount("band-1"); got != 1 {
		t.Fatalf("BandAwardCount(band-1) = %d, want 1", got)
	}
	if got := l.BandPaid("band-1"); got != 100 {
		t.Fatalf("BandPaid(band-1) = %d, want 100", got)
	}
	if got := l.BandRemaining("band-1"); got != 1 {
		t.Fatalf("BandRemaining(band-1) = %d, want 1", got)
	}
	if got := l.PendingAwards(); got != 0 {
		t.Fatalf("PendingAwards() = %d, want 0", got)
	}
	stats := l.Stats()
	if stats.Bands != 1 || stats.Ranks != 1 || stats.Pending != 0 || stats.Awards != 1 || stats.Paid != 100 {
		t.Fatalf("Stats() = %+v, want one award over one rank", stats)
	}
	if stats.Season != 1 || stats.Sequence != 3 {
		t.Fatalf("Stats() = %+v, want season 1 at sequence 3", stats)
	}
	mustRegisterRank(t, l, 3, "bob")
	second := mustAward(t, l, 3)
	if second.Amount != 100 || second.Sequence != 5 {
		t.Fatalf("Award(3) = %+v, want amount 100 at sequence 5", second)
	}
	if got := l.BandPaid("band-1"); got != 200 {
		t.Fatalf("BandPaid(band-1) = %d, want 200", got)
	}
	if got := l.BandRemaining("band-1"); got != 0 {
		t.Fatalf("BandRemaining(band-1) = %d, want 0", got)
	}
}

func TestAwardRejectsUnknownUnbandedAndRepeated(t *testing.T) {
	l := newLeaderboard(t)
	mustDefineBand(t, l, "band-1", 1, 2, 10, 1)
	mustRegisterRank(t, l, 3, "carol")
	mustRegisterRank(t, l, 1, "alice")
	if _, err := l.Award(9); !errors.Is(err, impl.ErrRankMissing) {
		t.Fatalf("Award(unknown rank) = %v, want ErrRankMissing", err)
	}
	if _, err := l.Award(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Award(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.Award(3); !errors.Is(err, impl.ErrBandMissing) {
		t.Fatalf("Award(rank without a band) = %v, want ErrBandMissing", err)
	}
	mustAward(t, l, 1)
	if _, err := l.Award(1); !errors.Is(err, impl.ErrAlreadyAwarded) {
		t.Fatalf("repeated Award(1) = %v, want ErrAlreadyAwarded", err)
	}
	if _, err := l.AwardForPlayer("ghost"); !errors.Is(err, impl.ErrRankMissing) {
		t.Fatalf("AwardForPlayer(unknown player) = %v, want ErrRankMissing", err)
	}
	mustRegisterRank(t, l, 2, "bob")
	if _, err := l.Award(2); !errors.Is(err, impl.ErrBandQuota) {
		t.Fatalf("Award beyond the band quota = %v, want ErrBandQuota", err)
	}
	if got := l.BandAwardCount("band-1"); got != 1 {
		t.Fatalf("BandAwardCount(band-1) = %d, want 1", got)
	}
	if got := l.PendingAwards(); got != 2 {
		t.Fatalf("PendingAwards() = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.Awards != 1 || stats.Paid != 10 {
		t.Fatalf("Stats() = %+v, want one award worth ten", stats)
	}
}

func TestAwardBudgetLimitsRecords(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.MaxAwards = 2
	l := impl.NewLeaderboardRewardTiers(cfg)
	mustDefineBand(t, l, "band-1", 1, 5, 20, 5)
	for rank, playerID := range []string{"alice", "bob", "carol"} {
		mustRegisterRank(t, l, rank+1, playerID)
	}
	mustAward(t, l, 1)
	mustAward(t, l, 2)
	if _, err := l.Award(3); !errors.Is(err, impl.ErrAwardLimit) {
		t.Fatalf("Award past the award budget = %v, want ErrAwardLimit", err)
	}
	if got := l.PendingAwards(); got != 1 {
		t.Fatalf("PendingAwards() = %d, want 1", got)
	}
	if got := l.BandRemaining("band-1"); got != 3 {
		t.Fatalf("BandRemaining(band-1) = %d, want 3", got)
	}
	stats := l.Stats()
	if stats.Awards != 2 || stats.Paid != 40 {
		t.Fatalf("Stats() = %+v, want two awards worth forty", stats)
	}
}

func TestBandAndRankCapacityLimits(t *testing.T) {
	cfg := impl.Config{
		MaxBands:      2,
		MaxRank:       10,
		MaxRanks:      3,
		MaxAwards:     5,
		SettleBudget:  1,
		CompactBudget: 1,
	}
	l := impl.NewLeaderboardRewardTiers(cfg)
	mustDefineBand(t, l, "band-1", 1, 2, 10, 1)
	mustDefineBand(t, l, "band-2", 3, 4, 20, 1)
	if _, err := l.DefineBand(impl.RewardBand{BandID: "band-3", FromRank: 5, ToRank: 6, Amount: 30, Quota: 1}); !errors.Is(err, impl.ErrBandLimit) {
		t.Fatalf("DefineBand past the band budget = %v, want ErrBandLimit", err)
	}
	mustRegisterRank(t, l, 1, "alice")
	mustRegisterRank(t, l, 2, "bob")
	mustRegisterRank(t, l, 3, "carol")
	if _, err := l.RegisterRank(4, "dave"); !errors.Is(err, impl.ErrRankLimit) {
		t.Fatalf("RegisterRank past the rank budget = %v, want ErrRankLimit", err)
	}
	if got := l.TotalRanks(); got != 3 {
		t.Fatalf("TotalRanks() = %d, want 3", got)
	}
	if got := len(l.Bands()); got != 2 {
		t.Fatalf("Bands() has %d definitions, want 2", got)
	}
	if got := l.Sequence(); got != 5 {
		t.Fatalf("Sequence() = %d, want 5", got)
	}
}

func TestSettleBandPaysWithinBudget(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.SettleBudget = 2
	l := impl.NewLeaderboardRewardTiers(cfg)
	mustDefineBand(t, l, "band-1", 1, 6, 10, 6)
	mustRegisterRank(t, l, 3, "carol")
	mustRegisterRank(t, l, 1, "alice")
	mustRegisterRank(t, l, 2, "bob")
	first, err := l.SettleBand("band-1")
	if err != nil {
		t.Fatalf("SettleBand(first): %v", err)
	}
	if first.Season != 1 || first.BandID != "band-1" {
		t.Fatalf("first settlement = %+v, want band-1 of season 1", first)
	}
	if first.Examined != 2 || first.Paid != 2 || first.Amount != 20 || first.Remaining != 1 || first.BudgetLeft != 0 {
		t.Fatalf("first settlement = %+v, want two paid, one remaining and no budget left", first)
	}
	if entry, ok := l.Rank(1); !ok || !entry.Awarded {
		t.Fatalf("Rank(1) after settlement = %+v/%v, want it awarded", entry, ok)
	}
	if entry, ok := l.Rank(2); !ok || !entry.Awarded {
		t.Fatalf("Rank(2) after settlement = %+v/%v, want it awarded", entry, ok)
	}
	if entry, ok := l.Rank(3); !ok || entry.Awarded {
		t.Fatalf("Rank(3) after settlement = %+v/%v, want it pending", entry, ok)
	}
	second, err := l.SettleBand("band-1")
	if err != nil {
		t.Fatalf("SettleBand(second): %v", err)
	}
	if second.Examined != 1 || second.Paid != 1 || second.Amount != 10 || second.Remaining != 0 || second.BudgetLeft != 1 {
		t.Fatalf("second settlement = %+v, want one paid and no remaining", second)
	}
	third, err := l.SettleBand("band-1")
	if err != nil {
		t.Fatalf("SettleBand(third): %v", err)
	}
	if third.Examined != 0 || third.Paid != 0 || third.Remaining != 0 {
		t.Fatalf("third settlement = %+v, want an empty pass", third)
	}
	if _, err := l.SettleBand("band-ghost"); !errors.Is(err, impl.ErrBandMissing) {
		t.Fatalf("SettleBand(unknown) = %v, want ErrBandMissing", err)
	}
	mustDefineBand(t, l, "band-2", 7, 12, 5, 2)
	mustRegisterRank(t, l, 7, "dave")
	mustRegisterRank(t, l, 8, "erin")
	mustRegisterRank(t, l, 9, "frank")
	quota, err := l.SettleBand("band-2")
	if err != nil {
		t.Fatalf("SettleBand(band-2): %v", err)
	}
	if quota.Examined != 2 || quota.Paid != 2 || quota.Amount != 10 || quota.Remaining != 1 {
		t.Fatalf("band-2 settlement = %+v, want two paid and one remaining", quota)
	}
	if _, err := l.SettleBand("band-2"); !errors.Is(err, impl.ErrBandQuota) {
		t.Fatalf("SettleBand with an exhausted quota = %v, want ErrBandQuota", err)
	}
}

func TestAdvanceSeasonResetsSlotsAndKeepsHistory(t *testing.T) {
	l := newLeaderboard(t)
	mustDefineBand(t, l, "band-s1", 1, 3, 100, 3)
	mustRegisterRank(t, l, 1, "alice")
	mustAward(t, l, 1)
	if got := l.AdvanceSeason(); got != 2 {
		t.Fatalf("AdvanceSeason() = %d, want 2", got)
	}
	if got := l.Season(); got != 2 {
		t.Fatalf("Season() = %d, want 2", got)
	}
	if _, ok := l.Rank(1); ok {
		t.Fatal("Rank(1) still reports the rank of the closed season")
	}
	if entry, ok := l.RankInSeason(1, 1); !ok || entry.PlayerID != "alice" || !entry.Awarded {
		t.Fatalf("RankInSeason(1, 1) = %+v/%v, want the awarded season 1 entry", entry, ok)
	}
	if _, ok := l.LookupAward(1); ok {
		t.Fatal("LookupAward(1) reported a season 1 award in season 2")
	}
	if record, ok := l.LookupAwardInSeason(1, 1); !ok || record.Amount != 100 {
		t.Fatalf("LookupAwardInSeason(1, 1) = %+v/%v, want the season 1 award", record, ok)
	}
	mustDefineBand(t, l, "band-s2", 1, 3, 50, 3)
	fresh := mustRegisterRank(t, l, 1, "alice")
	if fresh.Season != 2 || fresh.Awarded {
		t.Fatalf("season 2 Rank(1) = %+v, want a fresh pending entry", fresh)
	}
	receipt := mustAward(t, l, 1)
	if receipt.Season != 2 || receipt.Amount != 50 {
		t.Fatalf("season 2 Award(1) = %+v, want amount 50", receipt)
	}
	if got, ok := l.PlayerAward("alice"); !ok || got.Season != 2 || got.Amount != 50 {
		t.Fatalf("PlayerAward(alice) = %+v/%v, want the latest season 2 award", got, ok)
	}
	if got := l.BandPaid("band-s1"); got != 100 {
		t.Fatalf("BandPaid(band-s1) = %d, want 100", got)
	}
	if got := l.BandPaid("band-s2"); got != 50 {
		t.Fatalf("BandPaid(band-s2) = %d, want 50", got)
	}
	if got := len(l.BandsInSeason(1)); got != 1 {
		t.Fatalf("BandsInSeason(1) has %d bands, want 1", got)
	}
	if got := len(l.BandsInSeason(2)); got != 1 {
		t.Fatalf("BandsInSeason(2) has %d bands, want 1", got)
	}
	if got := l.TotalRanks(); got != 2 {
		t.Fatalf("TotalRanks() = %d, want 2", got)
	}
}

func TestCompactRemovesClosedSeasonRanksWithinBudget(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.CompactBudget = 1
	l := impl.NewLeaderboardRewardTiers(cfg)
	mustDefineBand(t, l, "band-s1", 1, 3, 100, 3)
	mustRegisterRank(t, l, 1, "alice")
	mustRegisterRank(t, l, 2, "bob")
	mustAward(t, l, 1)
	l.AdvanceSeason()
	mustDefineBand(t, l, "band-s2", 1, 3, 50, 2)
	mustRegisterRank(t, l, 1, "carol")
	if got := l.TotalRanks(); got != 3 {
		t.Fatalf("TotalRanks() = %d, want 3", got)
	}
	first, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact(first): %v", err)
	}
	if first.Removed != 1 || first.Remaining != 1 {
		t.Fatalf("first Compact = %+v, want one removed and one remaining", first)
	}
	if got := l.LastCompact(); got != first {
		t.Fatalf("LastCompact() = %+v, want the first pass", got)
	}
	if got := l.TotalRanks(); got != 2 {
		t.Fatalf("TotalRanks() after first compact = %d, want 2", got)
	}
	if _, ok := l.RankInSeason(1, 1); ok {
		t.Fatal("RankInSeason(1, 1) survived the first compaction pass")
	}
	if _, ok := l.RankInSeason(1, 2); !ok {
		t.Fatal("RankInSeason(1, 2) disappeared before its compaction pass")
	}
	if _, ok := l.LookupAwardInSeason(1, 1); !ok {
		t.Fatal("LookupAwardInSeason(1, 1) disappeared with its rank entry")
	}
	if entry, ok := l.Rank(1); !ok || entry.PlayerID != "carol" {
		t.Fatalf("Rank(1) after compaction = %+v/%v, want the current season entry", entry, ok)
	}
	second, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact(second): %v", err)
	}
	if second.Removed != 1 || second.Remaining != 0 {
		t.Fatalf("second Compact = %+v, want the last stale entry removed", second)
	}
	if got := l.TotalRanks(); got != 1 {
		t.Fatalf("TotalRanks() after second compact = %d, want 1", got)
	}
	third, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact(third): %v", err)
	}
	if third.Removed != 0 || third.Remaining != 0 {
		t.Fatalf("third Compact = %+v, want an empty pass", third)
	}
	if got := l.Stats().Reclaimed; got != 2 {
		t.Fatalf("Reclaimed = %d, want 2", got)
	}
}

func TestSnapshotRestorePreservesBandsRanksAwards(t *testing.T) {
	l := newLeaderboard(t)
	mustDefineBand(t, l, "band-s1", 1, 2, 100, 2)
	mustRegisterRank(t, l, 1, "alice")
	mustAward(t, l, 1)
	l.AdvanceSeason()
	mustDefineBand(t, l, "band-s2", 1, 2, 50, 2)
	mustRegisterRank(t, l, 1, "bob")
	mustRegisterRank(t, l, 2, "carol")
	sequence := l.Sequence()
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewLeaderboardRewardTiers(impl.Config{
		MaxBands:      1,
		MaxRank:       1,
		MaxRanks:      1,
		MaxAwards:     1,
		SettleBudget:  1,
		CompactBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != leaderboardTestConfig() {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Season(); got != 2 {
		t.Fatalf("Season() after restore = %d, want 2", got)
	}
	if got := fresh.Sequence(); got != sequence {
		t.Fatalf("Sequence() after restore = %d, want %d", got, sequence)
	}
	if got := len(fresh.Bands()); got != 2 {
		t.Fatalf("Bands() after restore has %d definitions, want 2", got)
	}
	if band, ok := fresh.BandForRank(1); !ok || band.BandID != "band-s2" {
		t.Fatalf("BandForRank(1) after restore = %+v/%v, want band-s2", band, ok)
	}
	if entry, ok := fresh.Rank(1); !ok || entry.PlayerID != "bob" || entry.Awarded {
		t.Fatalf("Rank(1) after restore = %+v/%v, want the pending bob entry", entry, ok)
	}
	if entry, ok := fresh.RankInSeason(1, 1); !ok || entry.PlayerID != "alice" || !entry.Awarded {
		t.Fatalf("RankInSeason(1, 1) after restore = %+v/%v, want the awarded alice entry", entry, ok)
	}
	if record, ok := fresh.LookupAwardInSeason(1, 1); !ok || record.Amount != 100 {
		t.Fatalf("LookupAwardInSeason(1, 1) after restore = %+v/%v, want amount 100", record, ok)
	}
	if _, ok := fresh.LookupAward(1); ok {
		t.Fatal("LookupAward(1) after restore reported an unpaid current season rank")
	}
	if got, ok := fresh.PlayerAward("alice"); !ok || got.Season != 1 || got.Amount != 100 {
		t.Fatalf("PlayerAward(alice) after restore = %+v/%v, want the season 1 award", got, ok)
	}
	if got := fresh.TotalRanks(); got != 3 {
		t.Fatalf("TotalRanks() after restore = %d, want 3", got)
	}
	receipt := mustAward(t, fresh, 1)
	if receipt.Season != 2 || receipt.Amount != 50 {
		t.Fatalf("Award after restore = %+v, want the season 2 reward", receipt)
	}
	if _, err := fresh.AwardForPlayer("carol"); err != nil {
		t.Fatalf("AwardForPlayer(carol) after restore: %v", err)
	}
	if got := fresh.Stats().Awards; got != 3 {
		t.Fatalf("Awards after restore and two awards = %d, want 3", got)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.TotalRanks(); got != 3 {
		t.Fatalf("TotalRanks after rejected restore = %d, want 3", got)
	}
	if got := fresh.Season(); got != 2 {
		t.Fatalf("Season after rejected restore = %d, want 2", got)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.Stats().Awards; got != 3 {
		t.Fatalf("Awards after rejected restores = %d, want 3", got)
	}
}

func TestConcurrentAwardDistinctRanks(t *testing.T) {
	cfg := leaderboardTestConfig()
	cfg.MaxAwards = 8
	l := impl.NewLeaderboardRewardTiers(cfg)
	mustDefineBand(t, l, "band-1", 1, 8, 10, 8)
	const count = 6
	for i := 0; i < count; i++ {
		mustRegisterRank(t, l, i+1, fmt.Sprintf("player-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(rank int) {
			defer wg.Done()
			receipt, err := l.Award(rank)
			if err != nil {
				failures <- fmt.Errorf("Award(%d): %w", rank, err)
				return
			}
			if receipt.Amount != 10 || receipt.Rank != rank {
				failures <- fmt.Errorf("Award(%d) = %+v, want rank %d worth ten", rank, receipt, rank)
			}
		}(i + 1)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent award: %v", err)
	}
	if got := l.BandAwardCount("band-1"); got != count {
		t.Fatalf("BandAwardCount(band-1) = %d, want %d", got, count)
	}
	if got := l.BandPaid("band-1"); got != 60 {
		t.Fatalf("BandPaid(band-1) = %d, want 60", got)
	}
	if got := l.PendingAwards(); got != 0 {
		t.Fatalf("PendingAwards() = %d, want 0", got)
	}
	if got := l.Stats().Awards; got != count {
		t.Fatalf("Awards = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		record, ok := l.LookupAward(i + 1)
		if !ok || record.PlayerID != fmt.Sprintf("player-%d", i) || record.Amount != 10 {
			t.Fatalf("LookupAward(%d) = %+v/%v, want the matching award", i+1, record, ok)
		}
	}
}
