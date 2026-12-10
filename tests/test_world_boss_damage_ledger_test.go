package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-world-boss-damage-ledger"
)

func testBossConfig() impl.BossConfig {
	return impl.BossConfig{
		MaxBosses:       8,
		MaxParticipants: 64,
		MaxHitDamage:    50,
		DamageCap:       500,
		SettleBudget:    4,
	}
}

func newBossLedger(t *testing.T) *impl.WorldBossDamageLedger {
	t.Helper()
	return impl.NewWorldBossDamageLedger(testBossConfig())
}

func registerBoss(t *testing.T, ledger *impl.WorldBossDamageLedger, bossID string, maxHP, rewardUnits int) impl.Boss {
	t.Helper()
	boss, err := ledger.RegisterBoss(impl.BossRequest{BossID: bossID, MaxHP: maxHP, RewardUnits: rewardUnits})
	if err != nil {
		t.Fatalf("RegisterBoss(%s, %d, %d): %v", bossID, maxHP, rewardUnits, err)
	}
	return boss
}

func hitBoss(t *testing.T, ledger *impl.WorldBossDamageLedger, bossID, playerID string, damage int) impl.DamageRecord {
	t.Helper()
	record, err := ledger.Hit(bossID, playerID, damage)
	if err != nil {
		t.Fatalf("Hit(%s, %s, %d): %v", bossID, playerID, damage, err)
	}
	return record
}

func settlePlayer(t *testing.T, ledger *impl.WorldBossDamageLedger, bossID, playerID string) impl.Award {
	t.Helper()
	award, err := ledger.SettlePlayer(bossID, playerID)
	if err != nil {
		t.Fatalf("SettlePlayer(%s, %s): %v", bossID, playerID, err)
	}
	return award
}

func TestNewBossLedgerReportsEmptyState(t *testing.T) {
	ledger := newBossLedger(t)
	if got := ledger.Config(); got != testBossConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testBossConfig())
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh season", got)
	}
	if got := ledger.BossCount(); got != 0 {
		t.Fatalf("BossCount() = %d, want 0", got)
	}
	if got := ledger.Bosses(3); len(got) != 0 {
		t.Fatalf("Bosses(3) = %+v, want no boss", got)
	}
	if _, ok := ledger.Boss("boss-1"); ok {
		t.Fatal("Boss(boss-1) reported a boss that was never registered")
	}
	if got := ledger.Ranking("boss-1", 5); len(got) != 0 {
		t.Fatalf("Ranking(boss-1, 5) = %+v, want no standing", got)
	}
	if _, ok := ledger.Rank("boss-1", "p1"); ok {
		t.Fatal("Rank reported a standing for an unknown boss")
	}
	if _, ok := ledger.Damage("boss-1", "p1"); ok {
		t.Fatal("Damage reported a record for an unknown boss")
	}
	if got := ledger.ParticipantCount("boss-1"); got != 0 {
		t.Fatalf("ParticipantCount(boss-1) = %d, want 0", got)
	}
	if got := ledger.TotalDamage("boss-1"); got != 0 {
		t.Fatalf("TotalDamage(boss-1) = %d, want 0", got)
	}
	if got := ledger.DamageCapLeft("boss-1", "p1"); got != 0 {
		t.Fatalf("DamageCapLeft(boss-1, p1) = %d, want 0", got)
	}
	if got := ledger.Settled("boss-1"); got != 0 {
		t.Fatalf("Settled(boss-1) = %d, want 0", got)
	}
	if got := ledger.RewardsTotal("boss-1"); got != 0 {
		t.Fatalf("RewardsTotal(boss-1) = %d, want 0", got)
	}
	if _, ok := ledger.Award("boss-1", "p1"); ok {
		t.Fatal("Award reported an award that was never paid")
	}
	stats := ledger.Stats()
	if stats.Bosses != 0 || stats.Participants != 0 || stats.Damage != 0 || stats.Awards != 0 || stats.RewardUnits != 0 {
		t.Fatalf("Stats() = %+v, want an empty season", stats)
	}
	if stats.Registered != 0 || stats.Hits != 0 || stats.SettledTotal != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	boss := registerBoss(t, ledger, "boss-1", 100, 10)
	want := impl.Boss{BossID: "boss-1", MaxHP: 100, HP: 100, State: impl.BossOpen, Participants: 0, TotalDamage: 0, RewardUnits: 10, Sequence: 1, Generation: 1}
	if boss != want {
		t.Fatalf("RegisterBoss(boss-1, 100, 10) = %+v, want %+v", boss, want)
	}
	stats = ledger.Stats()
	if stats.Registered != 1 || stats.Bosses != 1 || stats.Participants != 0 {
		t.Fatalf("Stats() = %+v, want one open boss", stats)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	ledger := newBossLedger(t)
	tight := testBossConfig()
	tight.MaxBosses = 2
	tight.MaxParticipants = 2
	tight.MaxHitDamage = 10
	tight.DamageCap = 20
	tight.SettleBudget = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	first := registerBoss(t, ledger, "boss-1", 20, 1)
	second := registerBoss(t, ledger, "boss-2", 40, 2)
	if first.Sequence != 1 || second.Sequence != 2 {
		t.Fatalf("boss sequences = %d/%d, want 1/2", first.Sequence, second.Sequence)
	}
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "boss-3", MaxHP: 10, RewardUnits: 1}); !errors.Is(err, impl.ErrBossLimit) {
		t.Fatalf("RegisterBoss past the configured bosses = %v, want ErrBossLimit", err)
	}
	hitBoss(t, ledger, "boss-1", "p1", 10)
	hitBoss(t, ledger, "boss-1", "p2", 10)
	hitBoss(t, ledger, "boss-2", "p1", 10)
	hitBoss(t, ledger, "boss-2", "p2", 10)
	if _, err := ledger.Hit("boss-2", "p3", 10); !errors.Is(err, impl.ErrParticipantLimit) {
		t.Fatalf("Hit past the configured participants = %v, want ErrParticipantLimit", err)
	}
	if _, err := ledger.Hit("boss-2", "p1", 11); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Hit past the configured hit damage = %v, want ErrInvalidArgument", err)
	}
	hitBoss(t, ledger, "boss-2", "p1", 10)
	if _, err := ledger.Hit("boss-2", "p1", 1); !errors.Is(err, impl.ErrDamageCap) {
		t.Fatalf("Hit past the configured damage cap = %v, want ErrDamageCap", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 2 || stats.Bosses != 2 || stats.Participants != 4 {
		t.Fatalf("Stats() = %+v, want two bosses and four participants", stats)
	}
	if stats.Rejected != 4 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want four rejections at generation 2", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	ledger := newBossLedger(t)
	base := ledger.Config()
	invalid := []impl.BossConfig{
		{MaxBosses: 0, MaxParticipants: 64, MaxHitDamage: 50, DamageCap: 500, SettleBudget: 4},
		{MaxBosses: 8, MaxParticipants: 0, MaxHitDamage: 50, DamageCap: 500, SettleBudget: 4},
		{MaxBosses: 8, MaxParticipants: 64, MaxHitDamage: 0, DamageCap: 500, SettleBudget: 4},
		{MaxBosses: 8, MaxParticipants: 64, MaxHitDamage: 50, DamageCap: 0, SettleBudget: 4},
		{MaxBosses: 8, MaxParticipants: 64, MaxHitDamage: 50, DamageCap: 500, SettleBudget: 0},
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

func TestRegisterBossCreatesOpenBoss(t *testing.T) {
	ledger := newBossLedger(t)
	first := registerBoss(t, ledger, "boss-1", 100, 10)
	want := impl.Boss{BossID: "boss-1", MaxHP: 100, HP: 100, State: impl.BossOpen, Participants: 0, TotalDamage: 0, RewardUnits: 10, Sequence: 1, Generation: 1}
	if first != want {
		t.Fatalf("RegisterBoss(boss-1, 100, 10) = %+v, want %+v", first, want)
	}
	second := registerBoss(t, ledger, "boss-2", 50, 20)
	if second.Sequence != 2 || second.HP != 50 || second.RewardUnits != 20 {
		t.Fatalf("RegisterBoss(boss-2, 50, 20) = %+v, want sequence 2 with fifty hit points", second)
	}
	stored, ok := ledger.Boss("boss-2")
	if !ok || stored != second {
		t.Fatalf("Boss(boss-2) = %+v/%v, want the registered boss", stored, ok)
	}
	if _, ok := ledger.Boss("boss-9"); ok {
		t.Fatal("Boss(boss-9) reported a boss that was never registered")
	}
	if got := ledger.BossCount(); got != 2 {
		t.Fatalf("BossCount() = %d, want 2", got)
	}
	limited := ledger.Bosses(1)
	if len(limited) != 1 || limited[0].BossID != "boss-1" {
		t.Fatalf("Bosses(1) = %+v, want only boss-1", limited)
	}
	if got := ledger.Bosses(0); len(got) != 0 {
		t.Fatalf("Bosses(0) = %+v, want no boss", got)
	}
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "boss-1", MaxHP: 10, RewardUnits: 1}); !errors.Is(err, impl.ErrBossExists) {
		t.Fatalf("duplicate RegisterBoss = %v, want ErrBossExists", err)
	}
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "", MaxHP: 10, RewardUnits: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterBoss with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "boss-3", MaxHP: 0, RewardUnits: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterBoss with zero hit points = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "boss-3", MaxHP: 10, RewardUnits: -1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterBoss with negative rewards = %v, want ErrInvalidArgument", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 2 || stats.Bosses != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two bosses and four rejections", stats)
	}
}

func TestHitAccumulatesDamage(t *testing.T) {
	ledger := newBossLedger(t)
	registerBoss(t, ledger, "boss-1", 100, 10)
	first := hitBoss(t, ledger, "boss-1", "p1", 30)
	want := impl.DamageRecord{BossID: "boss-1", PlayerID: "p1", Damage: 30, Hits: 1, Sequence: 2, Generation: 1}
	if first != want {
		t.Fatalf("Hit(boss-1, p1, 30) = %+v, want %+v", first, want)
	}
	second := hitBoss(t, ledger, "boss-1", "p1", 20)
	if second.Damage != 50 || second.Hits != 2 || second.Sequence != 2 {
		t.Fatalf("Hit(boss-1, p1, 20) = %+v, want fifty damage over two hits", second)
	}
	bossed, ok := ledger.Boss("boss-1")
	if !ok || bossed.HP != 50 || bossed.State != impl.BossOpen || bossed.Participants != 1 || bossed.TotalDamage != 50 {
		t.Fatalf("Boss(boss-1) = %+v/%v, want fifty hit points left after fifty damage", bossed, ok)
	}
	third := hitBoss(t, ledger, "boss-1", "p2", 50)
	if third.Damage != 50 || third.Hits != 1 || third.Sequence != 3 {
		t.Fatalf("Hit(boss-1, p2, 50) = %+v, want a fresh fifty damage record", third)
	}
	bossed, ok = ledger.Boss("boss-1")
	if !ok || bossed.HP != 0 || bossed.State != impl.BossDefeated || bossed.Participants != 2 || bossed.TotalDamage != 100 {
		t.Fatalf("Boss(boss-1) = %+v/%v, want a defeated boss with two participants", bossed, ok)
	}
	stored, ok := ledger.Damage("boss-1", "p1")
	if !ok || stored != second {
		t.Fatalf("Damage(boss-1, p1) = %+v/%v, want the accumulated record", stored, ok)
	}
	if got := ledger.DamageCapLeft("boss-1", "p1"); got != 450 {
		t.Fatalf("DamageCapLeft(boss-1, p1) = %d, want 450", got)
	}
	if got := ledger.TotalDamage("boss-1"); got != 100 {
		t.Fatalf("TotalDamage(boss-1) = %d, want 100", got)
	}
	if got := ledger.ParticipantCount("boss-1"); got != 2 {
		t.Fatalf("ParticipantCount(boss-1) = %d, want 2", got)
	}
	if _, err := ledger.Hit("boss-1", "p2", 1); !errors.Is(err, impl.ErrBossClosed) {
		t.Fatalf("Hit on a defeated boss = %v, want ErrBossClosed", err)
	}
	ranking := ledger.Ranking("boss-1", 5)
	if len(ranking) != 2 || ranking[0].PlayerID != "p1" || ranking[0].Position != 1 || ranking[1].PlayerID != "p2" || ranking[1].Position != 2 {
		t.Fatalf("Ranking(boss-1, 5) = %+v, want p1 before p2 on the tie", ranking)
	}
	stats := ledger.Stats()
	if stats.Hits != 3 || stats.Damage != 100 || stats.Participants != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three hits worth one hundred damage", stats)
	}
}

func TestRankingOrdersParticipants(t *testing.T) {
	ledger := newBossLedger(t)
	registerBoss(t, ledger, "boss-1", 1000, 1)
	hitBoss(t, ledger, "boss-1", "p1", 30)
	hitBoss(t, ledger, "boss-1", "p2", 50)
	hitBoss(t, ledger, "boss-1", "p3", 50)
	hitBoss(t, ledger, "boss-1", "p4", 30)
	ranking := ledger.Ranking("boss-1", 10)
	if len(ranking) != 4 {
		t.Fatalf("Ranking(boss-1, 10) has %d standings, want 4", len(ranking))
	}
	want := []struct {
		player   string
		position int
		damage   int
	}{
		{"p2", 1, 50},
		{"p3", 2, 50},
		{"p1", 3, 30},
		{"p4", 4, 30},
	}
	for i, entry := range want {
		if ranking[i].PlayerID != entry.player || ranking[i].Position != entry.position || ranking[i].Damage != entry.damage {
			t.Fatalf("Ranking[%d] = %+v, want %s at position %d with %d damage", i, ranking[i], entry.player, entry.position, entry.damage)
		}
	}
	top := ledger.Ranking("boss-1", 2)
	if len(top) != 2 || top[0].PlayerID != "p2" || top[1].PlayerID != "p3" {
		t.Fatalf("Ranking(boss-1, 2) = %+v, want the two leaders", top)
	}
	if got := ledger.Ranking("boss-1", 0); len(got) != 0 {
		t.Fatalf("Ranking(boss-1, 0) = %+v, want no standing", got)
	}
	if got := ledger.Ranking("boss-9", 5); len(got) != 0 {
		t.Fatalf("Ranking(boss-9, 5) = %+v, want no standing", got)
	}
	standing, ok := ledger.Rank("boss-1", "p4")
	if !ok || standing.Position != 4 || standing.Damage != 30 {
		t.Fatalf("Rank(boss-1, p4) = %+v/%v, want position 4", standing, ok)
	}
	if _, ok := ledger.Rank("boss-1", "ghost"); ok {
		t.Fatal("Rank reported a standing for a player that never hit the boss")
	}
	boss, _ := ledger.Boss("boss-1")
	if boss.TotalDamage != 160 || boss.Participants != 4 {
		t.Fatalf("Boss(boss-1) = %+v, want four participants worth one hundred sixty damage", boss)
	}
}

func TestDefeatAndSettlePlayer(t *testing.T) {
	cfg := testBossConfig()
	cfg.MaxHitDamage = 100
	ledger := impl.NewWorldBossDamageLedger(cfg)
	registerBoss(t, ledger, "boss-1", 100, 10)
	hitBoss(t, ledger, "boss-1", "p1", 60)
	hitBoss(t, ledger, "boss-1", "p2", 40)
	award := settlePlayer(t, ledger, "boss-1", "p1")
	want := impl.Award{BossID: "boss-1", PlayerID: "p1", RewardUnits: 10, Position: 1, Sequence: 4, Generation: 1}
	if award != want {
		t.Fatalf("SettlePlayer(boss-1, p1) = %+v, want %+v", award, want)
	}
	if _, err := ledger.SettlePlayer("boss-1", "p1"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("repeated SettlePlayer(boss-1, p1) = %v, want ErrAlreadySettled", err)
	}
	second := settlePlayer(t, ledger, "boss-1", "p2")
	if second.Position != 2 || second.RewardUnits != 10 || second.Sequence != 5 {
		t.Fatalf("SettlePlayer(boss-1, p2) = %+v, want position 2 worth ten units", second)
	}
	stored, ok := ledger.Award("boss-1", "p1")
	if !ok || stored != award {
		t.Fatalf("Award(boss-1, p1) = %+v/%v, want the paid award", stored, ok)
	}
	if got := ledger.Settled("boss-1"); got != 2 {
		t.Fatalf("Settled(boss-1) = %d, want 2", got)
	}
	if got := ledger.RewardsTotal("boss-1"); got != 20 {
		t.Fatalf("RewardsTotal(boss-1) = %d, want 20", got)
	}
	stats := ledger.Stats()
	if stats.Awards != 2 || stats.RewardUnits != 20 || stats.SettledTotal != 2 {
		t.Fatalf("Stats() = %+v, want two awards worth twenty units", stats)
	}
	if stats.Rejected != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", stats.Rejected)
	}
}

func TestSettleBatchPaysEachOnce(t *testing.T) {
	cfg := testBossConfig()
	cfg.SettleBudget = 2
	ledger := impl.NewWorldBossDamageLedger(cfg)
	registerBoss(t, ledger, "boss-1", 150, 5)
	hitBoss(t, ledger, "boss-1", "p1", 34)
	hitBoss(t, ledger, "boss-1", "p2", 33)
	hitBoss(t, ledger, "boss-1", "p3", 33)
	hitBoss(t, ledger, "boss-1", "p4", 50)
	first, err := ledger.Settle("boss-1")
	if err != nil {
		t.Fatalf("Settle round 1: %v", err)
	}
	if first.Examined != 2 || first.Settled != 2 || first.Retained != 0 || first.BudgetLeft != 0 {
		t.Fatalf("Settle round 1 = %+v, want two settled participants", first)
	}
	second, err := ledger.Settle("boss-1")
	if err != nil {
		t.Fatalf("Settle round 2: %v", err)
	}
	if second.Examined != 2 || second.Settled != 2 || second.Retained != 0 || second.BudgetLeft != 0 {
		t.Fatalf("Settle round 2 = %+v, want the last two participants settled", second)
	}
	if got := ledger.Settled("boss-1"); got != 4 {
		t.Fatalf("Settled(boss-1) = %d, want 4", got)
	}
	if got := ledger.RewardsTotal("boss-1"); got != 20 {
		t.Fatalf("RewardsTotal(boss-1) = %d, want 20", got)
	}
	wantPositions := map[string]int{"p4": 1, "p1": 2, "p2": 3, "p3": 4}
	for playerID, position := range wantPositions {
		award, ok := ledger.Award("boss-1", playerID)
		if !ok || award.Position != position || award.RewardUnits != 5 {
			t.Fatalf("Award(boss-1, %s) = %+v/%v, want position %d worth five units", playerID, award, ok, position)
		}
	}
	third, err := ledger.Settle("boss-1")
	if err != nil {
		t.Fatalf("Settle round 3: %v", err)
	}
	if third.Examined != 2 || third.Settled != 0 || third.Retained != 2 {
		t.Fatalf("Settle round 3 = %+v, want two already settled participants retained", third)
	}
	if _, err := ledger.SettlePlayer("boss-1", "p1"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("SettlePlayer after the batch = %v, want ErrAlreadySettled", err)
	}
	stats := ledger.Stats()
	if stats.SettledTotal != 4 || stats.Awards != 4 || stats.RewardUnits != 20 {
		t.Fatalf("Stats() = %+v, want four awards worth twenty units", stats)
	}
}

func TestRegisterBossRejectsInvalidRequest(t *testing.T) {
	cfg := testBossConfig()
	cfg.MaxBosses = 2
	ledger := impl.NewWorldBossDamageLedger(cfg)
	invalid := []impl.BossRequest{
		{BossID: "", MaxHP: 10, RewardUnits: 1},
		{BossID: "boss-1", MaxHP: 0, RewardUnits: 1},
		{BossID: "boss-1", MaxHP: -1, RewardUnits: 1},
		{BossID: "boss-1", MaxHP: 10, RewardUnits: 0},
		{BossID: "boss-1", MaxHP: 10, RewardUnits: -1},
	}
	for i, req := range invalid {
		if _, err := ledger.RegisterBoss(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterBoss(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	registerBoss(t, ledger, "boss-1", 10, 1)
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "boss-1", MaxHP: 20, RewardUnits: 1}); !errors.Is(err, impl.ErrBossExists) {
		t.Fatalf("duplicate RegisterBoss = %v, want ErrBossExists", err)
	}
	registerBoss(t, ledger, "boss-2", 10, 1)
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "boss-3", MaxHP: 10, RewardUnits: 1}); !errors.Is(err, impl.ErrBossLimit) {
		t.Fatalf("RegisterBoss past the configured bosses = %v, want ErrBossLimit", err)
	}
	stats := ledger.Stats()
	if stats.Registered != 2 || stats.Bosses != 2 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want two bosses and seven rejections", stats)
	}
}

func TestHitRejectsInvalidHit(t *testing.T) {
	cfg := testBossConfig()
	cfg.MaxHitDamage = 10
	cfg.DamageCap = 20
	cfg.MaxParticipants = 2
	ledger := impl.NewWorldBossDamageLedger(cfg)
	registerBoss(t, ledger, "boss-1", 20, 1)
	registerBoss(t, ledger, "boss-2", 30, 1)
	hitBoss(t, ledger, "boss-1", "p1", 10)
	hitBoss(t, ledger, "boss-1", "p1", 10)
	hitBoss(t, ledger, "boss-2", "p1", 10)
	hitBoss(t, ledger, "boss-2", "p1", 10)
	invalid := []struct {
		bossID   string
		playerID string
		damage   int
	}{
		{"", "p1", 1},
		{"boss-1", "", 1},
		{"boss-1", "p1", 0},
		{"boss-1", "p1", -1},
		{"boss-1", "p1", 11},
	}
	for i, entry := range invalid {
		if _, err := ledger.Hit(entry.bossID, entry.playerID, entry.damage); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Hit(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if _, err := ledger.Hit("boss-9", "p1", 1); !errors.Is(err, impl.ErrBossMissing) {
		t.Fatalf("Hit on an unknown boss = %v, want ErrBossMissing", err)
	}
	if _, err := ledger.Hit("boss-1", "p1", 1); !errors.Is(err, impl.ErrBossClosed) {
		t.Fatalf("Hit on a defeated boss = %v, want ErrBossClosed", err)
	}
	if _, err := ledger.Hit("boss-2", "p1", 1); !errors.Is(err, impl.ErrDamageCap) {
		t.Fatalf("Hit past the damage cap = %v, want ErrDamageCap", err)
	}
	stats := ledger.Stats()
	if stats.Hits != 4 || stats.Damage != 40 || stats.Participants != 2 {
		t.Fatalf("Stats() = %+v, want four hits worth forty damage", stats)
	}
	if stats.Rejected != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", stats.Rejected)
	}
}

func TestSettlePlayerRejectsInvalidRequest(t *testing.T) {
	ledger := newBossLedger(t)
	if _, err := ledger.SettlePlayer("", "p1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SettlePlayer with an empty boss = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.SettlePlayer("boss-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SettlePlayer with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.SettlePlayer("boss-9", "p1"); !errors.Is(err, impl.ErrBossMissing) {
		t.Fatalf("SettlePlayer on an unknown boss = %v, want ErrBossMissing", err)
	}
	registerBoss(t, ledger, "boss-1", 100, 5)
	if _, err := ledger.SettlePlayer("boss-1", "p1"); !errors.Is(err, impl.ErrBossNotDefeated) {
		t.Fatalf("SettlePlayer before the boss is defeated = %v, want ErrBossNotDefeated", err)
	}
	hitBoss(t, ledger, "boss-1", "p1", 50)
	hitBoss(t, ledger, "boss-1", "p1", 50)
	settlePlayer(t, ledger, "boss-1", "p1")
	if _, err := ledger.SettlePlayer("boss-1", "p1"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("repeated SettlePlayer = %v, want ErrAlreadySettled", err)
	}
	if _, err := ledger.SettlePlayer("boss-1", "ghost"); !errors.Is(err, impl.ErrParticipantMissing) {
		t.Fatalf("SettlePlayer for a player that never joined = %v, want ErrParticipantMissing", err)
	}
	stats := ledger.Stats()
	if stats.Awards != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one award and six rejections", stats)
	}
}

func TestParticipantCapacityIsSharedPerBoss(t *testing.T) {
	cfg := testBossConfig()
	cfg.MaxBosses = 2
	cfg.MaxParticipants = 2
	ledger := impl.NewWorldBossDamageLedger(cfg)
	registerBoss(t, ledger, "boss-1", 100, 1)
	registerBoss(t, ledger, "boss-2", 100, 2)
	hitBoss(t, ledger, "boss-1", "p1", 1)
	hitBoss(t, ledger, "boss-1", "p2", 1)
	if _, err := ledger.Hit("boss-1", "p3", 1); !errors.Is(err, impl.ErrParticipantLimit) {
		t.Fatalf("Hit past boss-1 capacity = %v, want ErrParticipantLimit", err)
	}
	hitBoss(t, ledger, "boss-2", "p3", 1)
	hitBoss(t, ledger, "boss-2", "p4", 1)
	if _, err := ledger.Hit("boss-2", "p5", 1); !errors.Is(err, impl.ErrParticipantLimit) {
		t.Fatalf("Hit past boss-2 capacity = %v, want ErrParticipantLimit", err)
	}
	if _, err := ledger.RegisterBoss(impl.BossRequest{BossID: "boss-3", MaxHP: 10, RewardUnits: 1}); !errors.Is(err, impl.ErrBossLimit) {
		t.Fatalf("RegisterBoss past the boss capacity = %v, want ErrBossLimit", err)
	}
	if got := ledger.ParticipantCount("boss-1"); got != 2 {
		t.Fatalf("ParticipantCount(boss-1) = %d, want 2", got)
	}
	if got := ledger.ParticipantCount("boss-2"); got != 2 {
		t.Fatalf("ParticipantCount(boss-2) = %d, want 2", got)
	}
	if got := ledger.TotalDamage("boss-1"); got != 2 {
		t.Fatalf("TotalDamage(boss-1) = %d, want 2", got)
	}
	stats := ledger.Stats()
	if stats.Participants != 4 || stats.Damage != 4 || stats.Bosses != 2 {
		t.Fatalf("Stats() = %+v, want four participants worth four damage", stats)
	}
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
}

func TestSettleStaysWithinBudget(t *testing.T) {
	cfg := testBossConfig()
	cfg.MaxBosses = 1
	cfg.MaxParticipants = 100
	cfg.MaxHitDamage = 10
	cfg.DamageCap = 10
	cfg.SettleBudget = 16
	ledger := impl.NewWorldBossDamageLedger(cfg)
	registerBoss(t, ledger, "boss-1", 40, 2)
	for i := 0; i < 40; i++ {
		hitBoss(t, ledger, "boss-1", fmt.Sprintf("player-%02d", i), 1)
	}
	settled := 0
	rounds := 0
	for settled < 40 && rounds < 8 {
		report, err := ledger.Settle("boss-1")
		if err != nil {
			t.Fatalf("Settle round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.SettleBudget {
			t.Fatalf("Settle round %d examined %d participants, want at most %d", rounds, report.Examined, cfg.SettleBudget)
		}
		if report.Retained != report.Examined-report.Settled {
			t.Fatalf("Settle round %d = %+v, want consistent counts", rounds, report)
		}
		if report.BudgetLeft != cfg.SettleBudget-report.Examined {
			t.Fatalf("Settle round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.SettleBudget-report.Examined)
		}
		settled += report.Settled
		rounds++
	}
	if settled != 40 {
		t.Fatalf("settled %d participants over %d passes, want 40", settled, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 participants were settled in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := ledger.Settled("boss-1"); got != 40 {
		t.Fatalf("Settled(boss-1) = %d, want 40", got)
	}
	if got := ledger.RewardsTotal("boss-1"); got != 80 {
		t.Fatalf("RewardsTotal(boss-1) = %d, want 80", got)
	}
	extra, err := ledger.Settle("boss-1")
	if err != nil {
		t.Fatalf("Settle after every participant was paid: %v", err)
	}
	if extra.Examined != 16 || extra.Settled != 0 || extra.Retained != 16 {
		t.Fatalf("Settle after every participant was paid = %+v, want sixteen retained", extra)
	}
	stats := ledger.Stats()
	if stats.SettledTotal != 40 || stats.Awards != 40 || stats.RewardUnits != 80 {
		t.Fatalf("Stats() = %+v, want forty awards worth eighty units", stats)
	}
	if stats.Participants != 40 || stats.Damage != 40 {
		t.Fatalf("Stats() = %+v, want forty participants worth forty damage", stats)
	}
}

func TestSnapshotRestoresLedger(t *testing.T) {
	cfg := testBossConfig()
	cfg.MaxHitDamage = 100
	ledger := impl.NewWorldBossDamageLedger(cfg)
	registerBoss(t, ledger, "boss-1", 100, 10)
	hitBoss(t, ledger, "boss-1", "p1", 60)
	hitBoss(t, ledger, "boss-1", "p2", 40)
	settlePlayer(t, ledger, "boss-1", "p1")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewWorldBossDamageLedger(impl.BossConfig{
		MaxBosses:       1,
		MaxParticipants: 1,
		MaxHitDamage:    1,
		DamageCap:       1,
		SettleBudget:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.BossCount(); got != 1 {
		t.Fatalf("BossCount() after restore = %d, want 1", got)
	}
	boss, ok := fresh.Boss("boss-1")
	if !ok || boss.State != impl.BossDefeated || boss.HP != 0 || boss.Participants != 2 || boss.TotalDamage != 100 || boss.RewardUnits != 10 {
		t.Fatalf("Boss(boss-1) after restore = %+v/%v, want the checkpointed defeat", boss, ok)
	}
	ranking := fresh.Ranking("boss-1", 5)
	if len(ranking) != 2 || ranking[0].PlayerID != "p1" || ranking[0].Position != 1 || ranking[1].PlayerID != "p2" || ranking[1].Position != 2 {
		t.Fatalf("Ranking(boss-1, 5) after restore = %+v, want p1 then p2", ranking)
	}
	damage, ok := fresh.Damage("boss-1", "p1")
	if !ok || damage.Damage != 60 || damage.Hits != 1 {
		t.Fatalf("Damage(boss-1, p1) after restore = %+v/%v, want sixty damage", damage, ok)
	}
	award, ok := fresh.Award("boss-1", "p1")
	if !ok || award.RewardUnits != 10 || award.Position != 1 {
		t.Fatalf("Award(boss-1, p1) after restore = %+v/%v, want the paid award", award, ok)
	}
	if got := fresh.Settled("boss-1"); got != 1 {
		t.Fatalf("Settled(boss-1) after restore = %d, want 1", got)
	}
	if got := fresh.RewardsTotal("boss-1"); got != 10 {
		t.Fatalf("RewardsTotal(boss-1) after restore = %d, want 10", got)
	}
	stats := fresh.Stats()
	if stats.Bosses != 1 || stats.Participants != 2 || stats.Damage != 100 {
		t.Fatalf("Stats() after restore = %+v, want one boss with two participants", stats)
	}
	if stats.Awards != 1 || stats.RewardUnits != 10 || stats.SettledTotal != 1 {
		t.Fatalf("Stats() after restore = %+v, want one paid award", stats)
	}
	continued := settlePlayer(t, fresh, "boss-1", "p2")
	if continued.Position != 2 || continued.RewardUnits != 10 {
		t.Fatalf("SettlePlayer after restore = %+v, want the season to continue", continued)
	}
	if got := fresh.Settled("boss-1"); got != 2 {
		t.Fatalf("Settled(boss-1) after continuing = %d, want 2", got)
	}
}

func TestParallelHitsForSeparateBosses(t *testing.T) {
	ledger := newBossLedger(t)
	const bosses = 6
	for i := 0; i < bosses; i++ {
		registerBoss(t, ledger, fmt.Sprintf("boss-%d", i), 10, 1)
	}
	var wg sync.WaitGroup
	hitFailures := make(chan error, bosses)
	for i := 0; i < bosses; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			if _, err := ledger.Hit(fmt.Sprintf("boss-%d", index), fmt.Sprintf("player-%d", index), 10); err != nil {
				hitFailures <- err
			}
		}(i)
	}
	wg.Wait()
	close(hitFailures)
	for err := range hitFailures {
		t.Fatalf("Hit: %v", err)
	}
	for i := 0; i < bosses; i++ {
		boss, ok := ledger.Boss(fmt.Sprintf("boss-%d", i))
		if !ok || boss.State != impl.BossDefeated || boss.HP != 0 {
			t.Fatalf("Boss(boss-%d) = %+v/%v, want a defeated boss", i, boss, ok)
		}
	}
	awards := make(chan impl.Award, bosses)
	settleFailures := make(chan error, bosses)
	for i := 0; i < bosses; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			award, err := ledger.SettlePlayer(fmt.Sprintf("boss-%d", index), fmt.Sprintf("player-%d", index))
			if err != nil {
				settleFailures <- err
				return
			}
			awards <- award
		}(i)
	}
	wg.Wait()
	close(awards)
	close(settleFailures)
	for err := range settleFailures {
		t.Fatalf("SettlePlayer: %v", err)
	}
	seen := make(map[string]bool)
	for award := range awards {
		if award.Position != 1 || award.RewardUnits != 1 {
			t.Fatalf("parallel award = %+v, want first place worth one unit", award)
		}
		if seen[award.BossID] {
			t.Fatalf("duplicate award for boss %s", award.BossID)
		}
		seen[award.BossID] = true
	}
	if len(seen) != bosses {
		t.Fatalf("collected %d awards, want %d", len(seen), bosses)
	}
	stats := ledger.Stats()
	if stats.Bosses != bosses || stats.Participants != bosses || stats.Damage != bosses*10 {
		t.Fatalf("Stats() = %+v, want %d defeated bosses", stats, bosses)
	}
	if stats.Awards != bosses || stats.RewardUnits != bosses || stats.SettledTotal != bosses {
		t.Fatalf("Stats() = %+v, want %d awards", stats, bosses)
	}
	if stats.Rejected != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", stats.Rejected)
	}
}
