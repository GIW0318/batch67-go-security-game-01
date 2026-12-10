package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-battle-pass-tier-ledger"
)

func testBattlePassConfig() impl.BattlePassConfig {
	return impl.BattlePassConfig{
		MaxPlayers:     64,
		MaxTiers:       8,
		MaxXPGrant:     100,
		MaxRewardUnits: 50,
		ClaimBudget:    4,
	}
}

func newBattlePassLedger(t *testing.T) *impl.BattlePassTierLedger {
	t.Helper()
	return impl.NewBattlePassTierLedger(testBattlePassConfig())
}

func registerTier(t *testing.T, ledger *impl.BattlePassTierLedger, tier, requiredXP, rewardUnits int) impl.Tier {
	t.Helper()
	registered, err := ledger.RegisterTier(impl.TierRequest{Tier: tier, RequiredXP: requiredXP, RewardUnits: rewardUnits})
	if err != nil {
		t.Fatalf("RegisterTier(%d, %d, %d): %v", tier, requiredXP, rewardUnits, err)
	}
	return registered
}

func enrollPlayer(t *testing.T, ledger *impl.BattlePassTierLedger, playerID string, xp int) impl.Player {
	t.Helper()
	player, err := ledger.Enroll(playerID, xp)
	if err != nil {
		t.Fatalf("Enroll(%s, %d): %v", playerID, xp, err)
	}
	return player
}

func claimReward(t *testing.T, ledger *impl.BattlePassTierLedger, playerID string, tier int) impl.ClaimReport {
	t.Helper()
	report, err := ledger.ClaimReward(playerID, tier)
	if err != nil {
		t.Fatalf("ClaimReward(%s, %d): %v", playerID, tier, err)
	}
	return report
}

func TestNewBattlePassLedgerReportsEmptyState(t *testing.T) {
	ledger := newBattlePassLedger(t)
	if got := ledger.Config(); got != testBattlePassConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testBattlePassConfig())
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh season", got)
	}
	if got := ledger.TierCount(); got != 0 {
		t.Fatalf("TierCount() = %d, want 0", got)
	}
	if got := ledger.Tiers(); len(got) != 0 {
		t.Fatalf("Tiers() = %+v, want no tier", got)
	}
	if got := ledger.Track(5); len(got) != 0 {
		t.Fatalf("Track(5) = %+v, want no tier", got)
	}
	if got := ledger.TrackFrom(1, 5); len(got) != 0 {
		t.Fatalf("TrackFrom(1, 5) = %+v, want no tier", got)
	}
	if _, ok := ledger.Tier(1); ok {
		t.Fatal("Tier(1) reported a tier that was never registered")
	}
	if _, ok := ledger.Player("p1"); ok {
		t.Fatal("Player(p1) reported a player that was never enrolled")
	}
	if got := ledger.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount() = %d, want 0", got)
	}
	if got := ledger.PlayerClaims("p1"); len(got) != 0 {
		t.Fatalf("PlayerClaims(p1) = %+v, want no claim", got)
	}
	if got := ledger.ClaimedCount("p1"); got != 0 {
		t.Fatalf("ClaimedCount(p1) = %d, want 0", got)
	}
	if got := ledger.RewardTotal("p1"); got != 0 {
		t.Fatalf("RewardTotal(p1) = %d, want 0", got)
	}
	if _, ok := ledger.Claim("p1", 1); ok {
		t.Fatal("Claim(p1, 1) reported a claim that was never made")
	}
	stats := ledger.Stats()
	if stats.Players != 0 || stats.Tiers != 0 || stats.ClaimedTiers != 0 || stats.RewardUnits != 0 {
		t.Fatalf("Stats() = %+v, want an empty season", stats)
	}
	if stats.Enrolled != 0 || stats.Registered != 0 || stats.Revised != 0 || stats.Grants != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Promotions != 0 || stats.Claims != 0 || stats.Repaired != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	tier := registerTier(t, ledger, 1, 0, 5)
	wantTier := impl.Tier{Tier: 1, RequiredXP: 0, RewardUnits: 5, Version: 1, Sequence: 1, Generation: 1}
	if tier != wantTier {
		t.Fatalf("RegisterTier(1, 0, 5) = %+v, want %+v", tier, wantTier)
	}
	player := enrollPlayer(t, ledger, "p1", 0)
	wantPlayer := impl.Player{PlayerID: "p1", XP: 0, Tier: 1, Claimed: 0, Rewards: 0, Sequence: 2, Generation: 1}
	if player != wantPlayer {
		t.Fatalf("Enroll(p1, 0) = %+v, want %+v", player, wantPlayer)
	}
	stats = ledger.Stats()
	if stats.Registered != 1 || stats.Enrolled != 1 || stats.Tiers != 1 || stats.Players != 1 {
		t.Fatalf("Stats() = %+v, want one tier and one player", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	ledger := newBattlePassLedger(t)
	tight := testBattlePassConfig()
	tight.MaxPlayers = 2
	tight.MaxTiers = 2
	tight.MaxXPGrant = 10
	tight.MaxRewardUnits = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	first := registerTier(t, ledger, 1, 0, 1)
	second := registerTier(t, ledger, 2, 10, 2)
	if first.Tier != 1 || second.Tier != 2 {
		t.Fatalf("registered tiers = %+v/%+v, want tier 1 then tier 2", first, second)
	}
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 3, RequiredXP: 20, RewardUnits: 1}); !errors.Is(err, impl.ErrTierLimit) {
		t.Fatalf("RegisterTier past the configured track = %v, want ErrTierLimit", err)
	}
	if _, err := ledger.ReviseTier(1, 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseTier past the configured units = %v, want ErrInvalidArgument", err)
	}
	enrollPlayer(t, ledger, "p1", 10)
	enrollPlayer(t, ledger, "p2", 10)
	if _, err := ledger.Enroll("p3", 0); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Enroll past the configured players = %v, want ErrPlayerLimit", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 2 || stats.Enrolled != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two tiers, two players and three rejections", stats)
	}
	if stats.Generation != 2 {
		t.Fatalf("Stats().Generation = %d, want 2", stats.Generation)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	ledger := newBattlePassLedger(t)
	base := ledger.Config()
	invalid := []impl.BattlePassConfig{
		{MaxPlayers: 0, MaxTiers: 8, MaxXPGrant: 100, MaxRewardUnits: 50, ClaimBudget: 4},
		{MaxPlayers: 64, MaxTiers: 0, MaxXPGrant: 100, MaxRewardUnits: 50, ClaimBudget: 4},
		{MaxPlayers: 64, MaxTiers: 8, MaxXPGrant: 0, MaxRewardUnits: 50, ClaimBudget: 4},
		{MaxPlayers: 64, MaxTiers: 8, MaxXPGrant: 100, MaxRewardUnits: 0, ClaimBudget: 4},
		{MaxPlayers: 64, MaxTiers: 8, MaxXPGrant: 100, MaxRewardUnits: 50, ClaimBudget: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := ledger.Stats().Generation; got != 1 {
		t.Fatalf("Stats().Generation after rejected bounds = %d, want 1", got)
	}
}

func TestRegisterTierBuildsRewardTrack(t *testing.T) {
	ledger := newBattlePassLedger(t)
	first := registerTier(t, ledger, 1, 0, 5)
	second := registerTier(t, ledger, 2, 10, 8)
	third := registerTier(t, ledger, 3, 20, 12)
	if first.Sequence != 1 || second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("tier sequences = %d/%d/%d, want 1/2/3", first.Sequence, second.Sequence, third.Sequence)
	}
	if first.Version != 1 || second.Version != 1 || third.Version != 1 {
		t.Fatalf("tier versions = %d/%d/%d, want 1/1/1", first.Version, second.Version, third.Version)
	}
	stored, ok := ledger.Tier(2)
	if !ok || stored != second {
		t.Fatalf("Tier(2) = %+v/%v, want the registered tier", stored, ok)
	}
	if _, ok := ledger.Tier(4); ok {
		t.Fatal("Tier(4) reported a tier that was never registered")
	}
	if got := ledger.TierCount(); got != 3 {
		t.Fatalf("TierCount() = %d, want 3", got)
	}
	track := ledger.Track(2)
	if len(track) != 2 || track[0].Tier != 1 || track[1].Tier != 2 {
		t.Fatalf("Track(2) = %+v, want tier 1 then tier 2", track)
	}
	if got := ledger.Track(0); len(got) != 0 {
		t.Fatalf("Track(0) = %+v, want no tier", got)
	}
	from := ledger.TrackFrom(2, 2)
	if len(from) != 2 || from[0].Tier != 2 || from[1].Tier != 3 {
		t.Fatalf("TrackFrom(2, 2) = %+v, want tier 2 then tier 3", from)
	}
	if got := ledger.TrackFrom(4, 2); len(got) != 0 {
		t.Fatalf("TrackFrom(4, 2) = %+v, want no tier", got)
	}
	if got := ledger.TrackFrom(0, 2); len(got) != 0 {
		t.Fatalf("TrackFrom(0, 2) = %+v, want no tier", got)
	}
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 1, RequiredXP: 30, RewardUnits: 1}); !errors.Is(err, impl.ErrTierExists) {
		t.Fatalf("duplicate RegisterTier = %v, want ErrTierExists", err)
	}
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 5, RequiredXP: 30, RewardUnits: 1}); !errors.Is(err, impl.ErrTierOrder) {
		t.Fatalf("RegisterTier out of track order = %v, want ErrTierOrder", err)
	}
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 4, RequiredXP: 15, RewardUnits: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTier with falling required XP = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 3 || stats.Rejected != 3 || stats.Tiers != 3 {
		t.Fatalf("Stats() = %+v, want three tiers and three rejections", stats)
	}
}

func TestGrantXPPromotesPlayer(t *testing.T) {
	ledger := newBattlePassLedger(t)
	registerTier(t, ledger, 1, 0, 2)
	registerTier(t, ledger, 2, 10, 3)
	registerTier(t, ledger, 3, 20, 4)
	registerTier(t, ledger, 4, 30, 5)
	p1 := enrollPlayer(t, ledger, "p1", 0)
	if p1.Tier != 1 || p1.XP != 0 {
		t.Fatalf("Enroll(p1, 0) = %+v, want tier 1 at zero XP", p1)
	}
	first, err := ledger.GrantXP("p1", 10)
	if err != nil {
		t.Fatalf("GrantXP(p1, 10): %v", err)
	}
	if first.PlayerID != "p1" || first.Added != 10 || first.XP != 10 {
		t.Fatalf("GrantXP(p1, 10) = %+v, want ten XP", first)
	}
	if first.FromTier != 1 || first.ToTier != 2 || first.Generation != 1 {
		t.Fatalf("GrantXP(p1, 10) = %+v, want tier 1 promoted to tier 2", first)
	}
	second, err := ledger.GrantXP("p1", 50)
	if err != nil {
		t.Fatalf("GrantXP(p1, 50): %v", err)
	}
	if second.Added != 50 || second.XP != 60 || second.FromTier != 2 || second.ToTier != 4 {
		t.Fatalf("GrantXP(p1, 50) = %+v, want 60 XP at tier 4", second)
	}
	stored, ok := ledger.Player("p1")
	if !ok || stored.XP != 60 || stored.Tier != 4 {
		t.Fatalf("Player(p1) = %+v/%v, want 60 XP at tier 4", stored, ok)
	}
	p2 := enrollPlayer(t, ledger, "p2", 25)
	if p2.XP != 25 || p2.Tier != 3 {
		t.Fatalf("Enroll(p2, 25) = %+v, want tier 3", p2)
	}
	if _, err := ledger.GrantXP("ghost", 10); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("GrantXP of an unknown player = %v, want ErrPlayerMissing", err)
	}
	if _, err := ledger.GrantXP("p2", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GrantXP(p2, 0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.GrantXP("p2", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GrantXP(p2, -5) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.GrantXP("p2", 101); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("GrantXP(p2, 101) = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Grants != 2 || stats.Promotions != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two grants, two promotions and four rejections", stats)
	}
}

func TestClaimRewardOncePerTier(t *testing.T) {
	ledger := newBattlePassLedger(t)
	registerTier(t, ledger, 1, 0, 5)
	registerTier(t, ledger, 2, 10, 7)
	registerTier(t, ledger, 3, 20, 9)
	enrollPlayer(t, ledger, "p1", 20)
	report := claimReward(t, ledger, "p1", 2)
	want := impl.ClaimReport{PlayerID: "p1", Tier: 2, RewardUnits: 7, Claimed: 1, Rewards: 7, Generation: 1}
	if report != want {
		t.Fatalf("ClaimReward(p1, 2) = %+v, want %+v", report, want)
	}
	if _, err := ledger.ClaimReward("p1", 2); !errors.Is(err, impl.ErrTierClaimed) {
		t.Fatalf("repeated ClaimReward(p1, 2) = %v, want ErrTierClaimed", err)
	}
	claim, ok := ledger.Claim("p1", 2)
	if !ok || claim.PlayerID != "p1" || claim.Tier != 2 || claim.RewardUnits != 7 {
		t.Fatalf("Claim(p1, 2) = %+v/%v, want the accepted claim", claim, ok)
	}
	if _, ok := ledger.Claim("p1", 1); ok {
		t.Fatal("Claim(p1, 1) reported a claim that was never made")
	}
	if got := ledger.ClaimedCount("p1"); got != 1 {
		t.Fatalf("ClaimedCount(p1) = %d, want 1", got)
	}
	if got := ledger.RewardTotal("p1"); got != 7 {
		t.Fatalf("RewardTotal(p1) = %d, want 7", got)
	}
	claims := ledger.PlayerClaims("p1")
	if len(claims) != 1 || claims[0].Tier != 2 {
		t.Fatalf("PlayerClaims(p1) = %+v, want one claim on tier 2", claims)
	}
	stored, ok := ledger.Player("p1")
	if !ok || stored.Claimed != 1 || stored.Rewards != 7 {
		t.Fatalf("Player(p1) = %+v/%v, want one claim worth seven units", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Claims != 1 || stats.ClaimedTiers != 1 || stats.RewardUnits != 7 {
		t.Fatalf("Stats() = %+v, want one claim worth seven units", stats)
	}
	if stats.Rejected != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", stats.Rejected)
	}
}

func TestClaimRewardAcrossTiers(t *testing.T) {
	ledger := newBattlePassLedger(t)
	registerTier(t, ledger, 1, 0, 2)
	registerTier(t, ledger, 2, 10, 3)
	registerTier(t, ledger, 3, 20, 4)
	enrollPlayer(t, ledger, "p1", 20)
	first := claimReward(t, ledger, "p1", 1)
	if first.Claimed != 1 || first.Rewards != 2 {
		t.Fatalf("ClaimReward(p1, 1) = %+v, want one claim worth two units", first)
	}
	third := claimReward(t, ledger, "p1", 3)
	if third.Claimed != 2 || third.Rewards != 6 {
		t.Fatalf("ClaimReward(p1, 3) = %+v, want two claims worth six units", third)
	}
	second := claimReward(t, ledger, "p1", 2)
	if second.Claimed != 3 || second.Rewards != 9 {
		t.Fatalf("ClaimReward(p1, 2) = %+v, want three claims worth nine units", second)
	}
	claims := ledger.PlayerClaims("p1")
	if len(claims) != 3 {
		t.Fatalf("PlayerClaims(p1) has %d claims, want 3", len(claims))
	}
	if claims[0].Tier != 1 || claims[1].Tier != 3 || claims[2].Tier != 2 {
		t.Fatalf("PlayerClaims(p1) = %+v, want tier 1 then tier 3 then tier 2", claims)
	}
	if got := ledger.ClaimedCount("p1"); got != 3 {
		t.Fatalf("ClaimedCount(p1) = %d, want 3", got)
	}
	if got := ledger.RewardTotal("p1"); got != 9 {
		t.Fatalf("RewardTotal(p1) = %d, want 9", got)
	}
	stats := ledger.Stats()
	if stats.Claims != 3 || stats.ClaimedTiers != 3 || stats.RewardUnits != 9 {
		t.Fatalf("Stats() = %+v, want three claims worth nine units", stats)
	}
}

func TestReviseTierAffectsLaterClaims(t *testing.T) {
	ledger := newBattlePassLedger(t)
	registerTier(t, ledger, 1, 0, 5)
	registerTier(t, ledger, 2, 10, 7)
	revised, err := ledger.ReviseTier(1, 9)
	if err != nil {
		t.Fatalf("ReviseTier(1, 9): %v", err)
	}
	if revised.Tier != 1 || revised.RewardUnits != 9 || revised.Version != 2 {
		t.Fatalf("ReviseTier(1, 9) = %+v, want tier 1 version 2 worth nine units", revised)
	}
	if revised.Sequence != 3 {
		t.Fatalf("ReviseTier(1, 9).Sequence = %d, want 3", revised.Sequence)
	}
	enrollPlayer(t, ledger, "p1", 10)
	first := claimReward(t, ledger, "p1", 1)
	if first.RewardUnits != 9 {
		t.Fatalf("ClaimReward(p1, 1) = %+v, want the revised nine units", first)
	}
	second := claimReward(t, ledger, "p1", 2)
	if second.RewardUnits != 7 || second.Rewards != 16 {
		t.Fatalf("ClaimReward(p1, 2) = %+v, want seven units and sixteen in total", second)
	}
	revisedAgain, err := ledger.ReviseTier(2, 4)
	if err != nil {
		t.Fatalf("ReviseTier(2, 4): %v", err)
	}
	if revisedAgain.Version != 2 || revisedAgain.RewardUnits != 4 {
		t.Fatalf("ReviseTier(2, 4) = %+v, want tier 2 version 2 worth four units", revisedAgain)
	}
	stood, ok := ledger.Claim("p1", 2)
	if !ok || stood.RewardUnits != 7 {
		t.Fatalf("Claim(p1, 2) after revision = %+v/%v, want the earlier seven units to stand", stood, ok)
	}
	if _, err := ledger.ClaimReward("p1", 2); !errors.Is(err, impl.ErrTierClaimed) {
		t.Fatalf("ClaimReward after revision = %v, want the earlier claim to stand", err)
	}
	if _, err := ledger.ClaimReward("p1", 1); !errors.Is(err, impl.ErrTierClaimed) {
		t.Fatalf("repeated ClaimReward(p1, 1) = %v, want ErrTierClaimed", err)
	}
	if _, err := ledger.ReviseTier(9, 1); !errors.Is(err, impl.ErrTierMissing) {
		t.Fatalf("ReviseTier of an unknown tier = %v, want ErrTierMissing", err)
	}
	if _, err := ledger.ReviseTier(1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseTier with zero units = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Revised != 2 || stats.Claims != 2 || stats.RewardUnits != 16 {
		t.Fatalf("Stats() = %+v, want two revisions and two claims worth sixteen units", stats)
	}
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", stats.Rejected)
	}
}

func TestRegisterTierRejectsMisorderedTier(t *testing.T) {
	cfg := testBattlePassConfig()
	cfg.MaxTiers = 3
	cfg.MaxRewardUnits = 5
	ledger := impl.NewBattlePassTierLedger(cfg)
	invalid := []impl.TierRequest{
		{Tier: 0, RequiredXP: 0, RewardUnits: 1},
		{Tier: 1, RequiredXP: -1, RewardUnits: 1},
		{Tier: 1, RequiredXP: 0, RewardUnits: 0},
		{Tier: 1, RequiredXP: 0, RewardUnits: 6},
	}
	for i, req := range invalid {
		if _, err := ledger.RegisterTier(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterTier(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 2, RequiredXP: 5, RewardUnits: 1}); !errors.Is(err, impl.ErrTierOrder) {
		t.Fatalf("RegisterTier(2) before tier 1 = %v, want ErrTierOrder", err)
	}
	registerTier(t, ledger, 1, 0, 5)
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 1, RequiredXP: 10, RewardUnits: 1}); !errors.Is(err, impl.ErrTierExists) {
		t.Fatalf("duplicate RegisterTier(1) = %v, want ErrTierExists", err)
	}
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 2, RequiredXP: 0, RewardUnits: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterTier(2) with flat required XP = %v, want ErrInvalidArgument", err)
	}
	registerTier(t, ledger, 2, 5, 5)
	registerTier(t, ledger, 3, 10, 5)
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 4, RequiredXP: 15, RewardUnits: 1}); !errors.Is(err, impl.ErrTierLimit) {
		t.Fatalf("RegisterTier past the configured track = %v, want ErrTierLimit", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 3 || stats.Rejected != 8 || stats.Tiers != 3 {
		t.Fatalf("Stats() = %+v, want three tiers and eight rejections", stats)
	}
}

func TestEnrollRejectsInvalidPlayer(t *testing.T) {
	cfg := testBattlePassConfig()
	cfg.MaxPlayers = 2
	cfg.MaxTiers = 2
	ledger := impl.NewBattlePassTierLedger(cfg)
	registerTier(t, ledger, 1, 0, 1)
	registerTier(t, ledger, 2, 10, 1)
	if _, err := ledger.Enroll("", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Enroll("p1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with negative XP = %v, want ErrInvalidArgument", err)
	}
	p1 := enrollPlayer(t, ledger, "p1", 0)
	if p1.Tier != 1 || p1.XP != 0 {
		t.Fatalf("Enroll(p1, 0) = %+v, want tier 1 at zero XP", p1)
	}
	if _, err := ledger.Enroll("p1", 0); !errors.Is(err, impl.ErrPlayerExists) {
		t.Fatalf("duplicate Enroll(p1) = %v, want ErrPlayerExists", err)
	}
	p2 := enrollPlayer(t, ledger, "p2", 10)
	if p2.Tier != 2 {
		t.Fatalf("Enroll(p2, 10) = %+v, want tier 2", p2)
	}
	if _, err := ledger.Enroll("p3", 0); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Enroll past the configured players = %v, want ErrPlayerLimit", err)
	}
	stats := ledger.Stats()
	if stats.Enrolled != 2 || stats.Players != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two players and four rejections", stats)
	}
}

func TestClaimRewardRejectsInvalidRequest(t *testing.T) {
	ledger := newBattlePassLedger(t)
	registerTier(t, ledger, 1, 0, 5)
	registerTier(t, ledger, 2, 10, 7)
	registerTier(t, ledger, 3, 20, 9)
	enrollPlayer(t, ledger, "p1", 5)
	enrollPlayer(t, ledger, "p2", 20)
	if _, err := ledger.ClaimReward("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ClaimReward with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.ClaimReward("p1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ClaimReward with tier 0 = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.ClaimReward("ghost", 1); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("ClaimReward of an unknown player = %v, want ErrPlayerMissing", err)
	}
	if _, err := ledger.ClaimReward("p1", 9); !errors.Is(err, impl.ErrTierMissing) {
		t.Fatalf("ClaimReward of an unknown tier = %v, want ErrTierMissing", err)
	}
	if _, err := ledger.ClaimReward("p1", 2); !errors.Is(err, impl.ErrTierLocked) {
		t.Fatalf("ClaimReward before the tier is reached = %v, want ErrTierLocked", err)
	}
	claimReward(t, ledger, "p1", 1)
	if _, err := ledger.ClaimReward("p1", 1); !errors.Is(err, impl.ErrTierClaimed) {
		t.Fatalf("repeated ClaimReward(p1, 1) = %v, want ErrTierClaimed", err)
	}
	claimReward(t, ledger, "p2", 3)
	stats := ledger.Stats()
	if stats.Claims != 2 || stats.ClaimedTiers != 2 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want two claims and six rejections", stats)
	}
	if got := ledger.ClaimedCount("p1"); got != 1 {
		t.Fatalf("ClaimedCount(p1) = %d, want 1", got)
	}
	if got := ledger.RewardTotal("p1"); got != 5 {
		t.Fatalf("RewardTotal(p1) = %d, want 5", got)
	}
}

func TestCapacityIsSharedPerSeason(t *testing.T) {
	cfg := testBattlePassConfig()
	cfg.MaxPlayers = 3
	cfg.MaxTiers = 2
	ledger := impl.NewBattlePassTierLedger(cfg)
	registerTier(t, ledger, 1, 0, 2)
	registerTier(t, ledger, 2, 10, 3)
	enrollPlayer(t, ledger, "p1", 10)
	enrollPlayer(t, ledger, "p2", 10)
	enrollPlayer(t, ledger, "p3", 0)
	if _, err := ledger.Enroll("p4", 0); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Enroll past the player capacity = %v, want ErrPlayerLimit", err)
	}
	if _, err := ledger.RegisterTier(impl.TierRequest{Tier: 3, RequiredXP: 20, RewardUnits: 1}); !errors.Is(err, impl.ErrTierLimit) {
		t.Fatalf("RegisterTier past the tier capacity = %v, want ErrTierLimit", err)
	}
	claimReward(t, ledger, "p1", 2)
	if got := ledger.ClaimedCount("p1"); got != 1 {
		t.Fatalf("ClaimedCount(p1) = %d, want 1", got)
	}
	if got := ledger.RewardTotal("p1"); got != 3 {
		t.Fatalf("RewardTotal(p1) = %d, want 3", got)
	}
	stats := ledger.Stats()
	if stats.Players != 3 || stats.Tiers != 2 || stats.Enrolled != 3 || stats.Registered != 2 {
		t.Fatalf("Stats() = %+v, want three players on two tiers", stats)
	}
	if stats.Claims != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one claim and two rejections", stats)
	}
}

func TestAuditStaysWithinBudget(t *testing.T) {
	cfg := testBattlePassConfig()
	cfg.MaxPlayers = 100
	cfg.MaxTiers = 2
	cfg.ClaimBudget = 16
	ledger := impl.NewBattlePassTierLedger(cfg)
	registerTier(t, ledger, 1, 0, 1)
	registerTier(t, ledger, 2, 10, 2)
	for i := 0; i < 40; i++ {
		playerID := fmt.Sprintf("player-%02d", i)
		enrollPlayer(t, ledger, playerID, 10)
		claimReward(t, ledger, playerID, 1)
		claimReward(t, ledger, playerID, 2)
	}
	examined := 0
	rounds := 0
	for examined < 40 && rounds < 8 {
		report, err := ledger.Audit()
		if err != nil {
			t.Fatalf("Audit round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ClaimBudget {
			t.Fatalf("Audit round %d examined %d players, want at most %d", rounds, report.Examined, cfg.ClaimBudget)
		}
		if report.Repaired != 0 || report.Retained != report.Examined {
			t.Fatalf("Audit round %d = %+v, want every examined player retained", rounds, report)
		}
		if report.BudgetLeft != cfg.ClaimBudget-report.Examined {
			t.Fatalf("Audit round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.ClaimBudget-report.Examined)
		}
		examined += report.Examined
		rounds++
	}
	if examined != 40 {
		t.Fatalf("audited %d players over %d passes, want 40", examined, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 players were audited in %d passes, want at least 3 bounded passes", rounds)
	}
	stats := ledger.Stats()
	if stats.Repaired != 0 || stats.Claims != 80 || stats.ClaimedTiers != 80 {
		t.Fatalf("Stats() = %+v, want 80 claims and no repair", stats)
	}
	if got := ledger.ClaimedCount("player-00"); got != 2 {
		t.Fatalf("ClaimedCount(player-00) = %d, want 2 after the audit", got)
	}
	if got := ledger.RewardTotal("player-39"); got != 3 {
		t.Fatalf("RewardTotal(player-39) = %d, want 3 after the audit", got)
	}
}

func TestSnapshotRestoresLedger(t *testing.T) {
	ledger := newBattlePassLedger(t)
	registerTier(t, ledger, 1, 0, 5)
	registerTier(t, ledger, 2, 10, 7)
	registerTier(t, ledger, 3, 20, 9)
	enrollPlayer(t, ledger, "p1", 20)
	enrollPlayer(t, ledger, "p2", 10)
	claimReward(t, ledger, "p1", 1)
	claimReward(t, ledger, "p1", 3)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBattlePassTierLedger(impl.BattlePassConfig{
		MaxPlayers:     1,
		MaxTiers:       1,
		MaxXPGrant:     1,
		MaxRewardUnits: 1,
		ClaimBudget:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testBattlePassConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.TierCount(); got != 3 {
		t.Fatalf("TierCount() after restore = %d, want 3", got)
	}
	tier, ok := fresh.Tier(3)
	if !ok || tier.RequiredXP != 20 || tier.RewardUnits != 9 || tier.Version != 1 {
		t.Fatalf("Tier(3) after restore = %+v/%v, want the checkpointed tier", tier, ok)
	}
	player, ok := fresh.Player("p1")
	if !ok || player.XP != 20 || player.Tier != 3 || player.Claimed != 2 || player.Rewards != 14 {
		t.Fatalf("Player(p1) after restore = %+v/%v, want two claims worth fourteen units", player, ok)
	}
	claims := fresh.PlayerClaims("p1")
	if len(claims) != 2 || claims[0].Tier != 1 || claims[1].Tier != 3 {
		t.Fatalf("PlayerClaims(p1) after restore = %+v, want tier 1 then tier 3", claims)
	}
	if got := fresh.Track(2); len(got) != 2 || got[0].Tier != 1 || got[1].Tier != 2 {
		t.Fatalf("Track(2) after restore = %+v, want tier 1 then tier 2", got)
	}
	stats := fresh.Stats()
	if stats.Registered != 3 || stats.Enrolled != 2 || stats.Claims != 2 {
		t.Fatalf("Stats() after restore = %+v, want three tiers, two players and two claims", stats)
	}
	if stats.ClaimedTiers != 2 || stats.RewardUnits != 14 || stats.Generation != 1 {
		t.Fatalf("Stats() after restore = %+v, want two claims worth fourteen units", stats)
	}
	granted, err := fresh.GrantXP("p2", 15)
	if err != nil {
		t.Fatalf("GrantXP after restore: %v", err)
	}
	if granted.XP != 25 || granted.ToTier != 3 {
		t.Fatalf("GrantXP after restore = %+v, want 25 XP at tier 3", granted)
	}
	continued := claimReward(t, fresh, "p2", 3)
	if continued.RewardUnits != 9 || continued.Claimed != 1 {
		t.Fatalf("ClaimReward after restore = %+v, want the season to continue", continued)
	}
}

func TestParallelClaimsForSeparatePlayers(t *testing.T) {
	ledger := newBattlePassLedger(t)
	registerTier(t, ledger, 1, 0, 2)
	registerTier(t, ledger, 2, 10, 3)
	registerTier(t, ledger, 3, 20, 4)
	registerTier(t, ledger, 4, 30, 5)
	const players = 6
	for i := 0; i < players; i++ {
		enrollPlayer(t, ledger, fmt.Sprintf("player-%d", i), 30)
	}
	var wg sync.WaitGroup
	results := make(chan impl.ClaimReport, players)
	failures := make(chan error, players)
	for i := 0; i < players; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			report, err := ledger.ClaimReward(fmt.Sprintf("player-%d", index), index%4+1)
			if err != nil {
				failures <- err
				return
			}
			results <- report
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("ClaimReward: %v", err)
	}
	seen := make(map[string]bool)
	for report := range results {
		if report.Claimed != 1 {
			t.Fatalf("parallel claim = %+v, want the first claim on the tier", report)
		}
		if report.RewardUnits != report.Tier+1 {
			t.Fatalf("parallel claim = %+v, want the units of the claimed tier", report)
		}
		if seen[report.PlayerID] {
			t.Fatalf("duplicate claim for player %s", report.PlayerID)
		}
		seen[report.PlayerID] = true
	}
	if len(seen) != players {
		t.Fatalf("collected %d claims, want %d", len(seen), players)
	}
	for i := 0; i < players; i++ {
		playerID := fmt.Sprintf("player-%d", i)
		if got := ledger.ClaimedCount(playerID); got != 1 {
			t.Fatalf("ClaimedCount(%s) = %d, want 1", playerID, got)
		}
		if got := ledger.RewardTotal(playerID); got != i%4+2 {
			t.Fatalf("RewardTotal(%s) = %d, want %d", playerID, got, i%4+2)
		}
	}
	stats := ledger.Stats()
	if stats.Claims != players || stats.ClaimedTiers != players {
		t.Fatalf("Stats() = %+v, want %d claims", stats, players)
	}
	if stats.Rejected != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", stats.Rejected)
	}
}
