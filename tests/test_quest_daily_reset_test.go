package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-quest-daily-reset"
)

func testDailyConfig() impl.QuestDailyConfig {
	return impl.QuestDailyConfig{
		MaxPlayers:    8,
		MaxActive:     4,
		MaxQuests:     8,
		ResetBudget:   16,
		CompactBudget: 16,
	}
}

func newDailyLedger(t *testing.T, cfg impl.QuestDailyConfig) *impl.QuestDailyResetLedger {
	t.Helper()
	return impl.NewQuestDailyResetLedger(cfg)
}

func defineDailyQuest(t *testing.T, ledger *impl.QuestDailyResetLedger, questID string, target, reward int) {
	t.Helper()
	if err := ledger.Define(impl.DailyQuestDef{QuestID: questID, Target: target, Reward: reward}); err != nil {
		t.Fatalf("Define(%s, %d, %d): %v", questID, target, reward, err)
	}
}

func startDailyQuest(t *testing.T, ledger *impl.QuestDailyResetLedger, playerID, questID string) impl.DailyQuestProgress {
	t.Helper()
	progress, err := ledger.Start(playerID, questID)
	if err != nil {
		t.Fatalf("Start(%s, %s): %v", playerID, questID, err)
	}
	return progress
}

func addDailyProgress(t *testing.T, ledger *impl.QuestDailyResetLedger, playerID, questID string, amount int) impl.DailyQuestProgress {
	t.Helper()
	progress, err := ledger.AddProgress(playerID, questID, amount)
	if err != nil {
		t.Fatalf("AddProgress(%s, %s, %d): %v", playerID, questID, amount, err)
	}
	return progress
}

func TestNewDailyLedgerStartsEmpty(t *testing.T) {
	cfg := testDailyConfig()
	ledger := newDailyLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Day(); got != 0 {
		t.Fatalf("Day() = %d, want a fresh ledger at day 0", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.ResetPending(); got != 0 {
		t.Fatalf("ResetPending() = %d, want no entries due for a reset", got)
	}
	if got := ledger.Definitions(); len(got) != 0 {
		t.Fatalf("Definitions() = %+v, want no definitions", got)
	}
	if _, ok := ledger.Definition("quest-a"); ok {
		t.Fatal("Definition reported a quest that was never registered")
	}
	if _, ok := ledger.Lookup("alice", "quest-a"); ok {
		t.Fatal("Lookup reported progress that was never started")
	}
	if got := ledger.PlayerProgress("alice"); len(got) != 0 {
		t.Fatalf("PlayerProgress(alice) = %+v, want no entries", got)
	}
	if got := ledger.ActiveCount("alice"); got != 0 {
		t.Fatalf("ActiveCount(alice) = %d, want 0", got)
	}
	if got := ledger.PlayersByQuest("quest-a"); len(got) != 0 {
		t.Fatalf("PlayersByQuest(quest-a) = %+v, want no players", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyActive); len(got) != 0 {
		t.Fatalf("PlayersByState(active) = %+v, want no players", got)
	}
	stats := ledger.Stats()
	if stats.Players != 0 || stats.Quests != 0 || stats.Claims != 0 || stats.Resets != 0 || stats.Indexed != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	defineDailyQuest(t, ledger, "quest-a", 2, 50)
	definition, ok := ledger.Definition("quest-a")
	if !ok || definition.Target != 2 || definition.Reward != 50 {
		t.Fatalf("Definition(quest-a) = %+v/%v, want target 2 and reward 50", definition, ok)
	}
	if got := ledger.Definitions(); len(got) != 1 || got[0].QuestID != "quest-a" {
		t.Fatalf("Definitions() = %+v, want quest-a only", got)
	}
	first := startDailyQuest(t, ledger, "alice", "quest-a")
	if first.State != impl.QuestDailyActive || first.Progress != 0 || first.Target != 2 || first.Revision != 1 || first.Day != 0 {
		t.Fatalf("Start = %+v, want an active quest at progress 0 on day 0 and revision 1", first)
	}
	stats = ledger.Stats()
	if stats.Players != 1 || stats.Quests != 1 || stats.Active != 1 || stats.Ready != 0 || stats.Indexed != 1 {
		t.Fatalf("Stats() = %+v, want one player with one active quest", stats)
	}
	if got := ledger.PlayersByQuest("quest-a"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("PlayersByQuest(quest-a) = %+v, want alice", got)
	}
}

func TestConfigureShrinksActiveQuestHeadroom(t *testing.T) {
	cfg := testDailyConfig()
	ledger := newDailyLedger(t, cfg)
	defineDailyQuest(t, ledger, "quest-a", 5, 10)
	defineDailyQuest(t, ledger, "quest-b", 5, 20)
	defineDailyQuest(t, ledger, "quest-c", 5, 30)
	startDailyQuest(t, ledger, "alice", "quest-a")
	startDailyQuest(t, ledger, "alice", "quest-b")
	tight := cfg
	tight.MaxActive = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got < 2 {
		t.Fatalf("Generation() = %d, want an advanced generation after Configure", got)
	}
	if _, err := ledger.Start("alice", "quest-c"); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("Start beyond the configured headroom = %v, want ErrQuestLimit", err)
	}
	if got := ledger.ActiveCount("alice"); got != 2 {
		t.Fatalf("ActiveCount(alice) = %d, want the two accepted quests", got)
	}
	if err := ledger.Abandon("alice", "quest-b"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	third := startDailyQuest(t, ledger, "alice", "quest-c")
	if third.Revision != 4 || third.Target != 5 || third.State != impl.QuestDailyActive {
		t.Fatalf("Start after freeing a slot = %+v, want revision 4 and target 5", third)
	}
	stats := ledger.Stats()
	if stats.Active != 2 || stats.Abandoned != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two active quests and one abandonment", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testDailyConfig()
	ledger := newDailyLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.QuestDailyConfig
	}{
		{"zero players", impl.QuestDailyConfig{MaxPlayers: 0, MaxActive: 2, MaxQuests: 2, ResetBudget: 2, CompactBudget: 2}},
		{"negative active", impl.QuestDailyConfig{MaxPlayers: 2, MaxActive: -1, MaxQuests: 2, ResetBudget: 2, CompactBudget: 2}},
		{"zero quests", impl.QuestDailyConfig{MaxPlayers: 2, MaxActive: 2, MaxQuests: 0, ResetBudget: 2, CompactBudget: 2}},
		{"zero reset budget", impl.QuestDailyConfig{MaxPlayers: 2, MaxActive: 2, MaxQuests: 2, ResetBudget: 0, CompactBudget: 2}},
		{"negative compact budget", impl.QuestDailyConfig{MaxPlayers: 2, MaxActive: 2, MaxQuests: 2, ResetBudget: 2, CompactBudget: -3}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxPlayers = 12
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestStartAndAdvanceDailyQuest(t *testing.T) {
	ledger := newDailyLedger(t, testDailyConfig())
	defineDailyQuest(t, ledger, "quest-a", 3, 50)
	defineDailyQuest(t, ledger, "quest-b", 2, 20)
	first := startDailyQuest(t, ledger, "alice", "quest-a")
	if first.State != impl.QuestDailyActive || first.Progress != 0 || first.Target != 3 || first.Revision != 1 {
		t.Fatalf("Start = %+v, want an active quest at progress 0 and revision 1", first)
	}
	advanced := addDailyProgress(t, ledger, "alice", "quest-a", 2)
	if advanced.Progress != 2 || advanced.State != impl.QuestDailyActive || advanced.Revision != 2 {
		t.Fatalf("AddProgress = %+v, want progress 2 at revision 2", advanced)
	}
	bob := startDailyQuest(t, ledger, "bob", "quest-b")
	if bob.Revision != 3 || bob.State != impl.QuestDailyActive {
		t.Fatalf("Start for bob = %+v, want an active quest at revision 3", bob)
	}
	aliceEntries := ledger.PlayerProgress("alice")
	if len(aliceEntries) != 1 || aliceEntries[0].QuestID != "quest-a" || aliceEntries[0].Progress != 2 {
		t.Fatalf("PlayerProgress(alice) = %+v, want quest-a at progress 2", aliceEntries)
	}
	if got := ledger.PlayersByQuest("quest-a"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("PlayersByQuest(quest-a) = %+v, want alice", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyActive); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("PlayersByState(active) = %+v, want alice and bob", got)
	}
	stats := ledger.Stats()
	if stats.Players != 2 || stats.Active != 2 || stats.Ready != 0 || stats.Rejected != 0 || stats.Indexed != 2 {
		t.Fatalf("Stats() = %+v, want two active quests and no rejections", stats)
	}
	if got := ledger.ResetPending(); got != 0 {
		t.Fatalf("ResetPending() = %d, want no reset before the day changes", got)
	}
}

func TestClaimPaysDailyRewardOnce(t *testing.T) {
	ledger := newDailyLedger(t, testDailyConfig())
	defineDailyQuest(t, ledger, "quest-a", 2, 100)
	startDailyQuest(t, ledger, "alice", "quest-a")
	ready := addDailyProgress(t, ledger, "alice", "quest-a", 2)
	if ready.State != impl.QuestDailyReady || ready.Progress != 2 || ready.Revision != 2 {
		t.Fatalf("AddProgress to target = %+v, want a ready quest at revision 2", ready)
	}
	receipt, err := ledger.Claim("alice", "quest-a")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if receipt.PlayerID != "alice" || receipt.Amount != 100 || receipt.Revision != 3 || receipt.Day != 0 {
		t.Fatalf("Claim = %+v, want 100 paid at revision 3 on day 0", receipt)
	}
	stored, ok := ledger.Lookup("alice", "quest-a")
	if !ok || stored.State != impl.QuestDailyClaimed || stored.Progress != 2 {
		t.Fatalf("Lookup after claim = %+v/%v, want a claimed entry", stored, ok)
	}
	if _, err := ledger.Claim("alice", "quest-a"); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("repeated Claim = %v, want ErrQuestState", err)
	}
	if _, err := ledger.AddProgress("alice", "quest-a", 1); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("AddProgress on a claimed quest = %v, want ErrQuestState", err)
	}
	stats := ledger.Stats()
	if stats.Claims != 1 || stats.Rewards != 100 || stats.Claimed != 1 || stats.Active != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one claim and two rejections", stats)
	}
	compacted, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.EntriesBefore != 1 || compacted.EntriesAfter != 1 || compacted.Dropped != 0 || compacted.Generation != 1 {
		t.Fatalf("Compact = %+v, want the claimed entry preserved", compacted)
	}
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay: %v", err)
	}
	if got := ledger.ResetPending(); got != 1 {
		t.Fatalf("ResetPending() after the day change = %d, want 1", got)
	}
	reset, err := ledger.ResetPlayer("alice")
	if err != nil {
		t.Fatalf("ResetPlayer: %v", err)
	}
	if reset.Reset != 1 || reset.Kept != 0 || reset.Day != 1 || reset.Revision != 4 {
		t.Fatalf("ResetPlayer = %+v, want the claimed entry reset at revision 4", reset)
	}
	back, ok := ledger.Lookup("alice", "quest-a")
	if !ok || back.State != impl.QuestDailyActive || back.Progress != 0 || back.Day != 1 || back.Revision != 4 {
		t.Fatalf("Lookup after reset = %+v/%v, want an active quest at day 1", back, ok)
	}
	if _, err := ledger.Claim("alice", "quest-a"); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("Claim on a reset quest = %v, want ErrQuestState", err)
	}
	addDailyProgress(t, ledger, "alice", "quest-a", 2)
	second, err := ledger.Claim("alice", "quest-a")
	if err != nil {
		t.Fatalf("Claim after reset: %v", err)
	}
	if second.Amount != 100 || second.Revision != 6 || second.Day != 1 {
		t.Fatalf("Claim after reset = %+v, want 100 at revision 6 on day 1", second)
	}
	stats = ledger.Stats()
	if stats.Claims != 2 || stats.Rewards != 200 || stats.Resets != 1 || stats.ResetRuns != 1 {
		t.Fatalf("Stats() after the reset and second claim = %+v", stats)
	}
}

func TestStartRejectsInvalidAndDuplicate(t *testing.T) {
	ledger := newDailyLedger(t, testDailyConfig())
	defineDailyQuest(t, ledger, "quest-a", 2, 10)
	if _, err := ledger.Start("", "quest-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Start with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Start("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Start with an empty quest = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Start("alice", "quest-x"); !errors.Is(err, impl.ErrQuestUndefined) {
		t.Fatalf("Start with an unknown quest = %v, want ErrQuestUndefined", err)
	}
	startDailyQuest(t, ledger, "alice", "quest-a")
	if _, err := ledger.Start("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("duplicate Start = %v, want ErrQuestExists", err)
	}
	addDailyProgress(t, ledger, "alice", "quest-a", 2)
	if _, err := ledger.Start("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("Start while ready = %v, want ErrQuestExists", err)
	}
	if _, err := ledger.Claim("alice", "quest-a"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if _, err := ledger.Start("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("Start after claim = %v, want ErrQuestExists", err)
	}
	if got := ledger.ActiveCount("alice"); got != 0 {
		t.Fatalf("ActiveCount(alice) = %d, want 0 after the claim", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 6 || stats.Players != 1 || stats.Claimed != 1 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want six rejections and one claim", stats)
	}
}

func TestAddProgressRejectsInvalidInput(t *testing.T) {
	ledger := newDailyLedger(t, testDailyConfig())
	defineDailyQuest(t, ledger, "quest-a", 2, 10)
	defineDailyQuest(t, ledger, "quest-b", 1, 10)
	startDailyQuest(t, ledger, "alice", "quest-a")
	if _, err := ledger.AddProgress("alice", "quest-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddProgress with zero steps = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.AddProgress("alice", "quest-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddProgress with negative steps = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.AddProgress("alice", "quest-b", 1); !errors.Is(err, impl.ErrQuestMissing) {
		t.Fatalf("AddProgress on a defined but unstarted quest = %v, want ErrQuestMissing", err)
	}
	if _, err := ledger.AddProgress("alice", "quest-x", 1); !errors.Is(err, impl.ErrQuestUndefined) {
		t.Fatalf("AddProgress on an undefined quest = %v, want ErrQuestUndefined", err)
	}
	if _, err := ledger.AddProgress("carol", "quest-a", 1); !errors.Is(err, impl.ErrQuestMissing) {
		t.Fatalf("AddProgress for an unknown player = %v, want ErrQuestMissing", err)
	}
	ready := addDailyProgress(t, ledger, "alice", "quest-a", 2)
	if ready.State != impl.QuestDailyReady || ready.Progress != 2 || ready.Revision != 2 {
		t.Fatalf("AddProgress to target = %+v, want a ready quest at revision 2", ready)
	}
	if _, err := ledger.AddProgress("alice", "quest-a", 1); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("AddProgress on a ready quest = %v, want ErrQuestState", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 6 || stats.Active != 0 || stats.Ready != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one ready quest", stats)
	}
}

func TestAdvanceDayAndResetDueStayWithinBudget(t *testing.T) {
	cfg := testDailyConfig()
	cfg.MaxPlayers = 64
	cfg.MaxActive = 2
	cfg.MaxQuests = 4
	cfg.ResetBudget = 16
	ledger := newDailyLedger(t, cfg)
	defineDailyQuest(t, ledger, "quest-a", 1, 1)
	for i := 0; i < 40; i++ {
		startDailyQuest(t, ledger, fmt.Sprintf("player-%02d", i), "quest-a")
	}
	if err := ledger.AdvanceDay(0); !errors.Is(err, impl.ErrDayOrder) {
		t.Fatalf("AdvanceDay(0) = %v, want ErrDayOrder", err)
	}
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() = %d, want 1", got)
	}
	if got := ledger.ResetPending(); got != 40 {
		t.Fatalf("ResetPending() = %d, want all 40 entries due", got)
	}
	total := 0
	rounds := 0
	for ledger.ResetPending() > 0 && rounds < 6 {
		report, err := ledger.ResetDue()
		if err != nil {
			t.Fatalf("ResetDue round %d: %v", rounds, err)
		}
		if report.Examined < 1 || report.Examined > cfg.ResetBudget {
			t.Fatalf("ResetDue round %d examined %d entries, want between 1 and %d", rounds, report.Examined, cfg.ResetBudget)
		}
		if report.Reset != report.Examined || report.Players != report.Reset {
			t.Fatalf("ResetDue round %d = %+v, want one distinct player per reset entry", rounds, report)
		}
		if report.BudgetLeft != cfg.ResetBudget-report.Examined {
			t.Fatalf("ResetDue round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.ResetBudget-report.Examined)
		}
		if report.Generation != uint64(rounds+2) {
			t.Fatalf("ResetDue round %d generation = %d, want %d", rounds, report.Generation, rounds+2)
		}
		total += report.Reset
		rounds++
	}
	if total != 40 || rounds != 3 {
		t.Fatalf("reset %d entries over %d passes, want 40 entries over 3 bounded passes", total, rounds)
	}
	if got := ledger.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three changing reset passes", got)
	}
	stats := ledger.Stats()
	if stats.Resets != 40 || stats.ResetRuns != 3 || stats.Active != 40 {
		t.Fatalf("Stats() = %+v, want 40 resets over three passes", stats)
	}
	if got := ledger.ResetPending(); got != 0 {
		t.Fatalf("ResetPending() after the passes = %d, want 0", got)
	}
	empty, err := ledger.ResetDue()
	if err != nil {
		t.Fatalf("empty ResetDue: %v", err)
	}
	if empty.Examined != 0 || empty.Reset != 0 || empty.BudgetLeft != cfg.ResetBudget || empty.Generation != 4 {
		t.Fatalf("empty ResetDue = %+v, want no change at generation 4", empty)
	}
	stored, ok := ledger.Lookup("player-00", "quest-a")
	if !ok || stored.State != impl.QuestDailyActive || stored.Progress != 0 || stored.Day != 1 || stored.Revision <= 40 {
		t.Fatalf("Lookup(player-00) = %+v/%v, want an active quest reset on day 1", stored, ok)
	}
	if err := ledger.AdvanceDay(1); !errors.Is(err, impl.ErrDayOrder) {
		t.Fatalf("AdvanceDay to the same day = %v, want ErrDayOrder", err)
	}
}

func TestResetPlayerResetsOnlyDueEntries(t *testing.T) {
	cfg := testDailyConfig()
	ledger := newDailyLedger(t, cfg)
	defineDailyQuest(t, ledger, "quest-a", 2, 10)
	defineDailyQuest(t, ledger, "quest-b", 2, 20)
	startDailyQuest(t, ledger, "alice", "quest-a")
	startDailyQuest(t, ledger, "bob", "quest-b")
	addDailyProgress(t, ledger, "alice", "quest-a", 1)
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay: %v", err)
	}
	if got := ledger.ResetPending(); got != 2 {
		t.Fatalf("ResetPending() = %d, want 2", got)
	}
	first, err := ledger.ResetPlayer("alice")
	if err != nil {
		t.Fatalf("ResetPlayer(alice): %v", err)
	}
	if first.Reset != 1 || first.Kept != 0 || first.Day != 1 || first.Revision != 4 {
		t.Fatalf("ResetPlayer(alice) = %+v, want one reset at revision 4", first)
	}
	stored, ok := ledger.Lookup("alice", "quest-a")
	if !ok || stored.State != impl.QuestDailyActive || stored.Progress != 0 || stored.Day != 1 || stored.Revision != 4 {
		t.Fatalf("Lookup(alice) = %+v/%v, want an active quest reset on day 1", stored, ok)
	}
	again, err := ledger.ResetPlayer("alice")
	if err != nil {
		t.Fatalf("repeated ResetPlayer(alice): %v", err)
	}
	if again.Reset != 0 || again.Kept != 1 || again.Revision != 4 || again.Day != 1 {
		t.Fatalf("repeated ResetPlayer(alice) = %+v, want no change", again)
	}
	bobProgress, ok := ledger.Lookup("bob", "quest-b")
	if !ok || bobProgress.Day != 0 || bobProgress.Progress != 0 {
		t.Fatalf("Lookup(bob) before its reset = %+v/%v, want the untouched day 0 entry", bobProgress, ok)
	}
	second, err := ledger.ResetPlayer("bob")
	if err != nil {
		t.Fatalf("ResetPlayer(bob): %v", err)
	}
	if second.Reset != 1 || second.Revision != 5 || second.Day != 1 {
		t.Fatalf("ResetPlayer(bob) = %+v, want one reset at revision 5", second)
	}
	stats := ledger.Stats()
	if stats.Resets != 2 || stats.ResetRuns != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want exactly two accepted resets", stats)
	}
	if got := ledger.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two changing player resets", got)
	}
	if got := ledger.ResetPending(); got != 0 {
		t.Fatalf("ResetPending() = %d, want 0", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyActive); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("PlayersByState(active) = %+v, want alice and bob", got)
	}
}

func TestProgressIndexTracksEveryState(t *testing.T) {
	ledger := newDailyLedger(t, testDailyConfig())
	defineDailyQuest(t, ledger, "quest-a", 2, 10)
	defineDailyQuest(t, ledger, "quest-b", 1, 5)
	startDailyQuest(t, ledger, "alice", "quest-a")
	startDailyQuest(t, ledger, "bob", "quest-a")
	startDailyQuest(t, ledger, "alice", "quest-b")
	if got := ledger.PlayersByQuest("quest-a"); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("PlayersByQuest(quest-a) = %+v, want alice and bob", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyActive); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("PlayersByState(active) = %+v, want alice once and bob", got)
	}
	addDailyProgress(t, ledger, "alice", "quest-b", 1)
	if got := ledger.PlayersByState(impl.QuestDailyReady); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("PlayersByState(ready) = %+v, want alice", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyActive); len(got) != 2 {
		t.Fatalf("PlayersByState(active) = %+v, want alice and bob while alice keeps quest-a", got)
	}
	if _, err := ledger.Claim("alice", "quest-b"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if got := ledger.PlayersByState(impl.QuestDailyClaimed); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("PlayersByState(claimed) = %+v, want alice", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyReady); len(got) != 0 {
		t.Fatalf("PlayersByState(ready) = %+v, want none", got)
	}
	if err := ledger.Abandon("bob", "quest-a"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	if got := ledger.PlayersByState(impl.QuestDailyAbandoned); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("PlayersByState(abandoned) = %+v, want bob", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyActive); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("PlayersByState(active) = %+v, want alice only", got)
	}
	if got := ledger.PlayersByQuest("quest-a"); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("PlayersByQuest(quest-a) before compaction = %+v, want the abandoned entry still indexed", got)
	}
	compacted, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.EntriesBefore != 3 || compacted.EntriesAfter != 2 || compacted.Dropped != 1 || compacted.Generation != 2 {
		t.Fatalf("Compact = %+v, want the abandoned entry dropped at generation 2", compacted)
	}
	if got := ledger.PlayersByQuest("quest-a"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("PlayersByQuest(quest-a) after compaction = %+v, want alice", got)
	}
	if got := ledger.PlayersByState(impl.QuestDailyAbandoned); len(got) != 0 {
		t.Fatalf("PlayersByState(abandoned) after compaction = %+v, want none", got)
	}
	if got := ledger.PlayersByState("unknown"); len(got) != 0 {
		t.Fatalf("PlayersByState(unknown) = %+v, want none", got)
	}
	stats := ledger.Stats()
	if stats.Players != 1 || stats.Active != 1 || stats.Claimed != 1 || stats.Abandoned != 0 || stats.Indexed != 2 {
		t.Fatalf("Stats() = %+v, want alice's two remaining entries", stats)
	}
}

func TestCompactDropsAbandonedEntries(t *testing.T) {
	ledger := newDailyLedger(t, testDailyConfig())
	defineDailyQuest(t, ledger, "quest-a", 1, 5)
	defineDailyQuest(t, ledger, "quest-b", 1, 10)
	defineDailyQuest(t, ledger, "quest-c", 3, 15)
	startDailyQuest(t, ledger, "alice", "quest-a")
	startDailyQuest(t, ledger, "alice", "quest-b")
	startDailyQuest(t, ledger, "alice", "quest-c")
	addDailyProgress(t, ledger, "alice", "quest-a", 1)
	if _, err := ledger.Claim("alice", "quest-a"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if err := ledger.Abandon("alice", "quest-b"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	compacted, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.EntriesBefore != 3 || compacted.EntriesAfter != 2 || compacted.Dropped != 1 || compacted.Generation != 2 {
		t.Fatalf("Compact = %+v, want the abandoned entry dropped at generation 2", compacted)
	}
	if stored, ok := ledger.Lookup("alice", "quest-a"); !ok || stored.State != impl.QuestDailyClaimed {
		t.Fatalf("Lookup(quest-a) after compaction = %+v/%v, want the claimed entry preserved", stored, ok)
	}
	if _, ok := ledger.Lookup("alice", "quest-b"); ok {
		t.Fatal("Lookup(quest-b) after compaction succeeded, want the abandoned entry removed")
	}
	if stored, ok := ledger.Lookup("alice", "quest-c"); !ok || stored.State != impl.QuestDailyActive {
		t.Fatalf("Lookup(quest-c) after compaction = %+v/%v, want the active entry preserved", stored, ok)
	}
	next := startDailyQuest(t, ledger, "alice", "quest-b")
	if next.Revision != 7 || next.State != impl.QuestDailyActive || next.Progress != 0 {
		t.Fatalf("Start after compaction = %+v, want a fresh quest at revision 7", next)
	}
	if got := ledger.ActiveCount("alice"); got != 2 {
		t.Fatalf("ActiveCount(alice) = %d, want quest-b and quest-c", got)
	}
	stats := ledger.Stats()
	if stats.Active != 2 || stats.Claimed != 1 || stats.Abandoned != 0 || stats.Players != 1 {
		t.Fatalf("Stats() = %+v, want two active quests and one claim", stats)
	}
	again, err := ledger.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if again.EntriesBefore != 2 || again.EntriesAfter != 2 || again.Dropped != 0 || again.Generation != 2 {
		t.Fatalf("empty Compact = %+v, want no change", again)
	}
}

func TestActiveLimitAndPlayerCapacity(t *testing.T) {
	cfg := testDailyConfig()
	cfg.MaxPlayers = 2
	cfg.MaxActive = 2
	cfg.MaxQuests = 4
	ledger := newDailyLedger(t, cfg)
	for _, questID := range []string{"quest-a", "quest-b", "quest-c", "quest-d"} {
		defineDailyQuest(t, ledger, questID, 1, 5)
	}
	startDailyQuest(t, ledger, "alice", "quest-a")
	startDailyQuest(t, ledger, "alice", "quest-b")
	if _, err := ledger.Start("alice", "quest-c"); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("Start at the active limit = %v, want ErrQuestLimit", err)
	}
	startDailyQuest(t, ledger, "bob", "quest-a")
	if _, err := ledger.Start("carol", "quest-a"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Start for a third player = %v, want ErrPlayerLimit", err)
	}
	addDailyProgress(t, ledger, "alice", "quest-a", 1)
	if _, err := ledger.Claim("alice", "quest-a"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	third := startDailyQuest(t, ledger, "alice", "quest-c")
	if third.Revision != 6 || third.State != impl.QuestDailyActive {
		t.Fatalf("Start after a claim freed a slot = %+v, want revision 6", third)
	}
	if got := ledger.ActiveCount("alice"); got != 2 {
		t.Fatalf("ActiveCount(alice) = %d, want 2", got)
	}
	if got := ledger.ActiveCount("bob"); got != 1 {
		t.Fatalf("ActiveCount(bob) = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Players != 2 || stats.Active != 3 || stats.Claimed != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want three active quests and two rejections", stats)
	}
	if got := ledger.PlayersByState(impl.QuestDailyActive); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("PlayersByState(active) = %+v, want alice and bob", got)
	}
}

func TestSnapshotRoundTripKeepsDailyProgress(t *testing.T) {
	cfg := testDailyConfig()
	cfg.ResetBudget = 4
	ledger := newDailyLedger(t, cfg)
	defineDailyQuest(t, ledger, "quest-a", 2, 100)
	defineDailyQuest(t, ledger, "quest-b", 1, 20)
	startDailyQuest(t, ledger, "alice", "quest-a")
	addDailyProgress(t, ledger, "alice", "quest-a", 1)
	startDailyQuest(t, ledger, "bob", "quest-b")
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay: %v", err)
	}
	reset, err := ledger.ResetPlayer("alice")
	if err != nil {
		t.Fatalf("ResetPlayer: %v", err)
	}
	if reset.Reset != 1 || reset.Revision != 4 {
		t.Fatalf("ResetPlayer = %+v, want one reset at revision 4", reset)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewQuestDailyResetLedger(impl.QuestDailyConfig{
		MaxPlayers:    2,
		MaxActive:     2,
		MaxQuests:     2,
		ResetBudget:   1,
		CompactBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Day(); got != 1 {
		t.Fatalf("Day() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	aliceProgress, ok := fresh.Lookup("alice", "quest-a")
	if !ok || aliceProgress.State != impl.QuestDailyActive || aliceProgress.Progress != 0 || aliceProgress.Day != 1 || aliceProgress.Revision != 4 {
		t.Fatalf("Lookup(alice, quest-a) after restore = %+v/%v, want the reset entry at revision 4", aliceProgress, ok)
	}
	bobProgress, ok := fresh.Lookup("bob", "quest-b")
	if !ok || bobProgress.State != impl.QuestDailyActive || bobProgress.Day != 0 || bobProgress.Revision != 3 {
		t.Fatalf("Lookup(bob, quest-b) after restore = %+v/%v, want the day 0 entry at revision 3", bobProgress, ok)
	}
	if got := fresh.ResetPending(); got != 1 {
		t.Fatalf("ResetPending() after restore = %d, want Bob's entry", got)
	}
	if got := fresh.PlayersByQuest("quest-a"); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("PlayersByQuest(quest-a) after restore = %+v, want alice", got)
	}
	if got := fresh.PlayersByState(impl.QuestDailyActive); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("PlayersByState(active) after restore = %+v, want alice and bob", got)
	}
	ready := addDailyProgress(t, fresh, "alice", "quest-a", 2)
	if ready.State != impl.QuestDailyReady || ready.Revision != 5 {
		t.Fatalf("AddProgress after restore = %+v, want a ready quest at revision 5", ready)
	}
	receipt, err := fresh.Claim("alice", "quest-a")
	if err != nil {
		t.Fatalf("Claim after restore: %v", err)
	}
	if receipt.Amount != 100 || receipt.Revision != 6 {
		t.Fatalf("Claim after restore = %+v, want 100 at revision 6", receipt)
	}
	bobReset, err := fresh.ResetPlayer("bob")
	if err != nil {
		t.Fatalf("ResetPlayer(bob) after restore: %v", err)
	}
	if bobReset.Reset != 1 || bobReset.Revision != 7 {
		t.Fatalf("ResetPlayer(bob) after restore = %+v, want one reset at revision 7", bobReset)
	}
	next := startDailyQuest(t, fresh, "bob", "quest-a")
	if next.Revision != 8 || next.State != impl.QuestDailyActive {
		t.Fatalf("Start after restore = %+v, want a new active quest at revision 8", next)
	}
	stats := fresh.Stats()
	if stats.Players != 2 || stats.Active != 2 || stats.Claimed != 1 || stats.Claims != 1 || stats.Rewards != 100 || stats.Resets != 2 {
		t.Fatalf("Stats() after restore = %+v, want two players, one claim and two resets", stats)
	}
}

func TestRestoreRejectsUnreadableDailyPayload(t *testing.T) {
	ledger := newDailyLedger(t, testDailyConfig())
	defineDailyQuest(t, ledger, "quest-a", 3, 10)
	defineDailyQuest(t, ledger, "quest-b", 1, 20)
	startDailyQuest(t, ledger, "alice", "quest-a")
	addDailyProgress(t, ledger, "alice", "quest-a", 1)
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-daily-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if stored, ok := ledger.Lookup("alice", "quest-a"); !ok || stored.Progress != 1 || stored.State != impl.QuestDailyActive {
			t.Fatalf("Lookup after rejected payload %d = %+v/%v, want the live progress", i, stored, ok)
		}
		if got := ledger.Day(); got != 0 {
			t.Fatalf("Day() after rejected payload %d = %d, want 0", i, got)
		}
		if got := ledger.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	next := startDailyQuest(t, ledger, "alice", "quest-b")
	if next.State != impl.QuestDailyActive || next.Revision != 3 {
		t.Fatalf("Start after rejected payloads = %+v, want a fresh quest at revision 3", next)
	}
	stats := ledger.Stats()
	if stats.Players != 1 || stats.Active != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live entries untouched", stats)
	}
}

func TestParallelPlayersStartAndResetSeparateQuests(t *testing.T) {
	cfg := testDailyConfig()
	cfg.MaxPlayers = 16
	cfg.MaxActive = 2
	ledger := newDailyLedger(t, cfg)
	defineDailyQuest(t, ledger, "quest-a", 2, 10)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%d", index)
			if _, err := ledger.Start(playerID, "quest-a"); err != nil {
				failures <- fmt.Errorf("Start(%s): %w", playerID, err)
				return
			}
			if _, err := ledger.AddProgress(playerID, "quest-a", 1); err != nil {
				failures <- fmt.Errorf("AddProgress(%s): %w", playerID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel player: %v", err)
	}
	for i := 0; i < 6; i++ {
		playerID := fmt.Sprintf("player-%d", i)
		stored, ok := ledger.Lookup(playerID, "quest-a")
		if !ok || stored.Progress != 1 || stored.State != impl.QuestDailyActive || stored.Revision != 2 {
			t.Fatalf("Lookup(%s) = %+v/%v, want progress 1 at revision 2", playerID, stored, ok)
		}
	}
	stats := ledger.Stats()
	if stats.Players != 6 || stats.Active != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent players", stats)
	}
	if err := ledger.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay: %v", err)
	}
	if got := ledger.ResetPending(); got != 6 {
		t.Fatalf("ResetPending() = %d, want six entries", got)
	}
	resetFailures := make(chan error, 6)
	totalReset := make(chan int, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%d", index)
			report, err := ledger.ResetPlayer(playerID)
			if err != nil {
				resetFailures <- fmt.Errorf("ResetPlayer(%s): %w", playerID, err)
				return
			}
			if report.Reset != 1 || report.Day != 2 {
				resetFailures <- fmt.Errorf("ResetPlayer(%s) = %+v, want one reset on day 2", playerID, report)
				return
			}
			totalReset <- report.Reset
		}(i)
	}
	wg.Wait()
	close(resetFailures)
	close(totalReset)
	for err := range resetFailures {
		t.Fatalf("parallel reset: %v", err)
	}
	sum := 0
	for count := range totalReset {
		sum += count
	}
	if sum != 6 {
		t.Fatalf("parallel resets counted %d entries, want 6", sum)
	}
	stats = ledger.Stats()
	if stats.Resets != 6 || stats.ResetRuns != 6 || stats.Active != 6 {
		t.Fatalf("Stats() after parallel resets = %+v, want six counted resets", stats)
	}
	if got := ledger.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six changing player resets", got)
	}
	for i := 0; i < 6; i++ {
		playerID := fmt.Sprintf("player-%d", i)
		stored, ok := ledger.Lookup(playerID, "quest-a")
		if !ok || stored.State != impl.QuestDailyActive || stored.Progress != 0 || stored.Day != 2 || stored.Revision <= 2 {
			t.Fatalf("Lookup(%s) after reset = %+v/%v, want a reset active quest", playerID, stored, ok)
		}
	}
}
