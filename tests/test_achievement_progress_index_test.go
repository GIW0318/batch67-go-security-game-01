package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-achievement-progress-index"
)

func achievementTestConfig() impl.AchievementConfig {
	return impl.AchievementConfig{
		MaxAchievements: 8,
		MaxPlayers:      8,
		MaxProgress:     32,
		MaxConditions:   3,
		MaxEventBatch:   4,
		ProbeBudget:     6,
		ReclaimBudget:   2,
	}
}

func newAchievementIndex(t *testing.T) *impl.AchievementProgressIndex {
	t.Helper()
	return impl.NewAchievementProgressIndex(achievementTestConfig())
}

func mustDefineAchievement(t *testing.T, a *impl.AchievementProgressIndex, achievementID, name string, conditions ...impl.ConditionSpec) impl.Achievement {
	t.Helper()
	achievement, err := a.Define(impl.AchievementSpec{AchievementID: achievementID, Name: name, Conditions: conditions})
	if err != nil {
		t.Fatalf("Define(%s): %v", achievementID, err)
	}
	return achievement
}

func mustApplyAchievementEvent(t *testing.T, a *impl.AchievementProgressIndex, playerID, key string, amount int64) impl.ApplyReport {
	t.Helper()
	report, err := a.Apply(impl.ProgressEvent{PlayerID: playerID, Key: key, Amount: amount})
	if err != nil {
		t.Fatalf("Apply(%s, %s, %d): %v", playerID, key, amount, err)
	}
	return report
}

func TestNewAchievementIndexReportsEmptyState(t *testing.T) {
	a := newAchievementIndex(t)
	if got := a.Config(); got != achievementTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, achievementTestConfig())
	}
	if got := a.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := a.Sequence(); got != 0 {
		t.Fatalf("Sequence() = %d, want 0", got)
	}
	if got := len(a.Achievements()); got != 0 {
		t.Fatalf("Achievements() has %d definitions, want 0", got)
	}
	if got := a.TotalProgress(); got != 0 {
		t.Fatalf("TotalProgress() = %d, want 0", got)
	}
	if got := a.PlayerCount(); got != 0 {
		t.Fatalf("PlayerCount() = %d, want 0", got)
	}
	if _, ok := a.Achievement("ach-1"); ok {
		t.Fatal("Achievement reported a definition that was never added")
	}
	if _, ok := a.ProgressOf("alice", "ach-1"); ok {
		t.Fatal("ProgressOf reported a record that was never created")
	}
	if got := a.PlayerProgress("alice"); len(got) != 0 {
		t.Fatalf("PlayerProgress(alice) = %+v, want no records", got)
	}
	if _, err := a.Conditions("alice", "ach-1"); !errors.Is(err, impl.ErrAchievementMissing) {
		t.Fatalf("Conditions(unknown achievement) = %v, want ErrAchievementMissing", err)
	}
	hits, err := a.ConditionHits("alice", "kills")
	if err != nil {
		t.Fatalf("ConditionHits(alice, kills): %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("ConditionHits(alice, kills) = %+v, want no conditions", hits)
	}
	if got := a.Unlocked("alice"); len(got) != 0 {
		t.Fatalf("Unlocked(alice) = %+v, want no achievements", got)
	}
	if got := a.UnlockedCount("alice"); got != 0 {
		t.Fatalf("UnlockedCount(alice) = %d, want 0", got)
	}
	if a.IsUnlocked("alice", "ach-1") {
		t.Fatal("IsUnlocked reported an achievement that was never unlocked")
	}
	stats := a.Stats()
	if stats.Achievements != 0 || stats.Players != 0 || stats.ProgressRecords != 0 || stats.Unlocked != 0 {
		t.Fatalf("Stats() = %+v, want an empty index", stats)
	}
	if stats.Generation != 1 || stats.Sequence != 0 {
		t.Fatalf("Stats() = %+v, want generation 1 at sequence 0", stats)
	}
	first := mustDefineAchievement(t, a, "ach-1", "Slayer", impl.ConditionSpec{Key: "kills", Target: 10})
	if first.AchievementID != "ach-1" || first.Name != "Slayer" || first.Conditions != 1 {
		t.Fatalf("first achievement = %+v, want ach-1 with one condition", first)
	}
	if first.Unlocked != 0 || first.Retired || first.Generation != 1 {
		t.Fatalf("first achievement = %+v, want a fresh definition", first)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	a := newAchievementIndex(t)
	base := a.Config()
	invalid := []impl.AchievementConfig{
		{MaxAchievements: 0, MaxPlayers: 8, MaxProgress: 32, MaxConditions: 3, MaxEventBatch: 4, ProbeBudget: 6, ReclaimBudget: 2},
		{MaxAchievements: 8, MaxPlayers: 0, MaxProgress: 32, MaxConditions: 3, MaxEventBatch: 4, ProbeBudget: 6, ReclaimBudget: 2},
		{MaxAchievements: 8, MaxPlayers: 8, MaxProgress: 0, MaxConditions: 3, MaxEventBatch: 4, ProbeBudget: 6, ReclaimBudget: 2},
		{MaxAchievements: 8, MaxPlayers: 8, MaxProgress: 32, MaxConditions: 0, MaxEventBatch: 4, ProbeBudget: 6, ReclaimBudget: 2},
		{MaxAchievements: 8, MaxPlayers: 8, MaxProgress: 32, MaxConditions: 3, MaxEventBatch: 0, ProbeBudget: 6, ReclaimBudget: 2},
		{MaxAchievements: 8, MaxPlayers: 8, MaxProgress: 32, MaxConditions: 3, MaxEventBatch: 4, ProbeBudget: 2, ReclaimBudget: 2},
		{MaxAchievements: 8, MaxPlayers: 8, MaxProgress: 32, MaxConditions: 3, MaxEventBatch: 4, ProbeBudget: 6, ReclaimBudget: 0},
	}
	for i, cfg := range invalid {
		if err := a.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := a.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := a.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
}

func TestConfigureAppliesBoundsAndKeepsProgress(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "A", impl.ConditionSpec{Key: "kills", Target: 3})
	mustApplyAchievementEvent(t, a, "alice", "kills", 1)
	tight := impl.AchievementConfig{
		MaxAchievements: 2,
		MaxPlayers:      2,
		MaxProgress:     4,
		MaxConditions:   2,
		MaxEventBatch:   2,
		ProbeBudget:     2,
		ReclaimBudget:   1,
	}
	if err := a.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := a.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := a.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	progress, ok := a.ProgressOf("alice", "ach-a")
	if !ok || progress.Met != 0 || progress.Conditions != 1 || progress.State != impl.ProgressActive {
		t.Fatalf("ProgressOf(alice, ach-a) = %+v/%v, want the active one of one progress", progress, ok)
	}
	mustDefineAchievement(t, a, "ach-b", "B", impl.ConditionSpec{Key: "wins", Target: 1})
	if _, err := a.Define(impl.AchievementSpec{AchievementID: "ach-c", Name: "C", Conditions: []impl.ConditionSpec{{Key: "raids", Target: 1}}}); !errors.Is(err, impl.ErrAchievementLimit) {
		t.Fatalf("Define past the definition budget = %v, want ErrAchievementLimit", err)
	}
	mustApplyAchievementEvent(t, a, "bob", "wins", 1)
	if _, err := a.Apply(impl.ProgressEvent{PlayerID: "carol", Key: "kills", Amount: 1}); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Apply for a third player = %v, want ErrPlayerLimit", err)
	}
	if got := a.TotalProgress(); got != 2 {
		t.Fatalf("TotalProgress() = %d, want 2", got)
	}
}

func TestDefineRegistersConditionsInIndex(t *testing.T) {
	a := newAchievementIndex(t)
	achievement := mustDefineAchievement(t, a, "ach-1", "Collector",
		impl.ConditionSpec{Key: "kills", Target: 10},
		impl.ConditionSpec{Key: "gold", Target: 5},
	)
	if achievement.AchievementID != "ach-1" || achievement.Name != "Collector" || achievement.Conditions != 2 {
		t.Fatalf("Define = %+v, want ach-1 with two conditions", achievement)
	}
	if achievement.Unlocked != 0 || achievement.Retired || achievement.Generation != 1 {
		t.Fatalf("Define = %+v, want a fresh definition", achievement)
	}
	if got := len(a.Achievements()); got != 1 {
		t.Fatalf("Achievements() has %d definitions, want 1", got)
	}
	if stored, ok := a.Achievement("ach-1"); !ok || stored.Conditions != 2 {
		t.Fatalf("Achievement(ach-1) = %+v/%v, want the definition", stored, ok)
	}
	hits, err := a.ConditionHits("alice", "kills")
	if err != nil {
		t.Fatalf("ConditionHits(alice, kills): %v", err)
	}
	if len(hits) != 1 || hits[0].AchievementID != "ach-1" || hits[0].Key != "kills" || hits[0].Target != 10 || hits[0].Current != 0 || hits[0].Met {
		t.Fatalf("ConditionHits(alice, kills) = %+v, want ach-1 with zero progress", hits)
	}
	if _, err := a.Define(impl.AchievementSpec{AchievementID: "ach-1", Name: "Again", Conditions: []impl.ConditionSpec{{Key: "kills", Target: 1}}}); !errors.Is(err, impl.ErrAchievementExists) {
		t.Fatalf("duplicate Define = %v, want ErrAchievementExists", err)
	}
}

func TestDefineRejectsInvalidDefinitions(t *testing.T) {
	a := newAchievementIndex(t)
	invalid := []impl.AchievementSpec{
		{AchievementID: "", Name: "Empty ID", Conditions: []impl.ConditionSpec{{Key: "kills", Target: 1}}},
		{AchievementID: "ach-1", Name: "", Conditions: []impl.ConditionSpec{{Key: "kills", Target: 1}}},
		{AchievementID: "ach-1", Name: "No conditions"},
		{AchievementID: "ach-1", Name: "Too many", Conditions: []impl.ConditionSpec{
			{Key: "a", Target: 1}, {Key: "b", Target: 1}, {Key: "c", Target: 1}, {Key: "d", Target: 1},
		}},
		{AchievementID: "ach-1", Name: "Empty key", Conditions: []impl.ConditionSpec{{Key: "", Target: 1}}},
		{AchievementID: "ach-1", Name: "Zero target", Conditions: []impl.ConditionSpec{{Key: "kills", Target: 0}}},
		{AchievementID: "ach-1", Name: "Negative target", Conditions: []impl.ConditionSpec{{Key: "kills", Target: -1}}},
		{AchievementID: "ach-1", Name: "Repeated key", Conditions: []impl.ConditionSpec{{Key: "kills", Target: 1}, {Key: "kills", Target: 2}}},
	}
	for i, spec := range invalid {
		if _, err := a.Define(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Define(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := len(a.Achievements()); got != 0 {
		t.Fatalf("Achievements() has %d definitions after rejected defines, want 0", got)
	}
	mustDefineAchievement(t, a, "ach-1", "Valid", impl.ConditionSpec{Key: "kills", Target: 1})
}

func TestApplyAdvancesMatchingConditions(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "Slayer", impl.ConditionSpec{Key: "kills", Target: 10})
	mustDefineAchievement(t, a, "ach-b", "Winner", impl.ConditionSpec{Key: "wins", Target: 2})
	first := mustApplyAchievementEvent(t, a, "alice", "kills", 5)
	if first.PlayerID != "alice" || first.Key != "kills" || first.Updated != 1 || first.Completed != 0 || first.Sequence != 1 {
		t.Fatalf("first Apply = %+v, want one updated record at sequence 1", first)
	}
	progress, ok := a.ProgressOf("alice", "ach-a")
	if !ok || progress.State != impl.ProgressActive || progress.Met != 0 || progress.Conditions != 1 {
		t.Fatalf("ProgressOf(alice, ach-a) = %+v/%v, want an active record", progress, ok)
	}
	second := mustApplyAchievementEvent(t, a, "alice", "kills", 5)
	if second.Updated != 1 || second.Completed != 1 || second.Sequence != 2 {
		t.Fatalf("second Apply = %+v, want the record completed", second)
	}
	progress, ok = a.ProgressOf("alice", "ach-a")
	if !ok || progress.State != impl.ProgressComplete || progress.Met != 1 {
		t.Fatalf("ProgressOf(alice, ach-a) = %+v/%v, want a complete record", progress, ok)
	}
	third := mustApplyAchievementEvent(t, a, "alice", "wins", 2)
	if third.Updated != 1 || third.Completed != 1 || third.Sequence != 3 {
		t.Fatalf("third Apply = %+v, want the winner achievement completed", third)
	}
	stats := a.Stats()
	if stats.EventsTotal != 3 || stats.UpdatesTotal != 3 || stats.ProgressRecords != 2 {
		t.Fatalf("Stats() = %+v, want three events over two records", stats)
	}
}

func TestApplyOnlyTouchesIndexedAchievements(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "Slayer", impl.ConditionSpec{Key: "kills", Target: 10})
	mustDefineAchievement(t, a, "ach-b", "Winner", impl.ConditionSpec{Key: "wins", Target: 5})
	mustDefineAchievement(t, a, "ach-c", "Hunter", impl.ConditionSpec{Key: "kills", Target: 20})
	mustDefineAchievement(t, a, "ach-d", "Rich", impl.ConditionSpec{Key: "gold", Target: 1})
	report := mustApplyAchievementEvent(t, a, "alice", "kills", 7)
	if report.Updated != 2 || report.Completed != 0 {
		t.Fatalf("Apply(kills) = %+v, want two indexed records updated", report)
	}
	if _, ok := a.ProgressOf("alice", "ach-b"); ok {
		t.Fatal("Apply(kills) created progress for the wins achievement")
	}
	if _, ok := a.ProgressOf("alice", "ach-d"); ok {
		t.Fatal("Apply(kills) created progress for the gold achievement")
	}
	hits, err := a.ConditionHits("alice", "kills")
	if err != nil {
		t.Fatalf("ConditionHits(alice, kills): %v", err)
	}
	if len(hits) != 2 || hits[0].AchievementID != "ach-a" || hits[1].AchievementID != "ach-c" {
		t.Fatalf("ConditionHits(alice, kills) = %+v, want ach-a then ach-c", hits)
	}
	if hits[1].Current != 7 || hits[1].Target != 20 || hits[1].Met {
		t.Fatalf("hunter condition = %+v, want seven of twenty", hits[1])
	}
	winner := mustApplyAchievementEvent(t, a, "alice", "wins", 5)
	if winner.Updated != 1 || winner.Completed != 1 {
		t.Fatalf("Apply(wins) = %+v, want the winner achievement completed", winner)
	}
	hits, err = a.ConditionHits("alice", "kills")
	if err != nil {
		t.Fatalf("ConditionHits(alice, kills): %v", err)
	}
	if hits[1].Current != 7 {
		t.Fatalf("hunter condition after an unrelated event = %+v, want it unchanged", hits[1])
	}
	if got := a.TotalProgress(); got != 3 {
		t.Fatalf("TotalProgress() = %d, want 3", got)
	}
}

func TestConditionHitsReportsCurrentValues(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "Veteran",
		impl.ConditionSpec{Key: "kills", Target: 4},
		impl.ConditionSpec{Key: "gold", Target: 5},
	)
	mustDefineAchievement(t, a, "ach-b", "Fighter", impl.ConditionSpec{Key: "kills", Target: 2})
	mustApplyAchievementEvent(t, a, "alice", "kills", 4)
	mustApplyAchievementEvent(t, a, "alice", "gold", 2)
	hits, err := a.ConditionHits("alice", "kills")
	if err != nil {
		t.Fatalf("ConditionHits(alice, kills): %v", err)
	}
	if len(hits) != 2 || hits[0].AchievementID != "ach-a" || hits[0].Current != 4 || hits[0].Target != 4 || !hits[0].Met {
		t.Fatalf("ConditionHits(alice, kills)[0] = %+v, want ach-a met at four", hits[0])
	}
	if hits[1].AchievementID != "ach-b" || hits[1].Current != 4 || hits[1].Target != 2 || !hits[1].Met {
		t.Fatalf("ConditionHits(alice, kills)[1] = %+v, want ach-b met at four", hits[1])
	}
	gold, err := a.ConditionHits("alice", "gold")
	if err != nil {
		t.Fatalf("ConditionHits(alice, gold): %v", err)
	}
	if len(gold) != 1 || gold[0].AchievementID != "ach-a" || gold[0].Current != 2 || gold[0].Target != 5 || gold[0].Met {
		t.Fatalf("ConditionHits(alice, gold) = %+v, want ach-a at two of five", gold)
	}
	unknown, err := a.ConditionHits("bob", "kills")
	if err != nil {
		t.Fatalf("ConditionHits(unknown player, kills): %v", err)
	}
	if len(unknown) != 2 || unknown[0].Current != 0 || unknown[0].Met || unknown[1].Current != 0 {
		t.Fatalf("ConditionHits(unknown player, kills) = %+v, want zero progress", unknown)
	}
	if _, err := a.ConditionHits("", "kills"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ConditionHits(empty player) = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.ConditionHits("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ConditionHits(empty key) = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.Conditions("alice", "ach-ghost"); !errors.Is(err, impl.ErrAchievementMissing) {
		t.Fatalf("Conditions(unknown achievement) = %v, want ErrAchievementMissing", err)
	}
}

func TestUnlockRequiresAllConditions(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "Hero",
		impl.ConditionSpec{Key: "kills", Target: 10},
		impl.ConditionSpec{Key: "gold", Target: 5},
	)
	mustApplyAchievementEvent(t, a, "alice", "kills", 10)
	progress, ok := a.ProgressOf("alice", "ach-a")
	if !ok || progress.State != impl.ProgressActive || progress.Met != 1 || progress.Conditions != 2 {
		t.Fatalf("ProgressOf after one condition = %+v/%v, want one of two met", progress, ok)
	}
	if _, err := a.Unlock("alice", "ach-a"); !errors.Is(err, impl.ErrUnlockIncomplete) {
		t.Fatalf("Unlock with one condition missing = %v, want ErrUnlockIncomplete", err)
	}
	mustApplyAchievementEvent(t, a, "alice", "gold", 5)
	report, err := a.Unlock("alice", "ach-a")
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if !report.Unlocked || report.PlayerID != "alice" || report.AchievementID != "ach-a" {
		t.Fatalf("Unlock = %+v, want ach-a unlocked", report)
	}
	if report.Met != 2 || report.Conditions != 2 || report.Comparisons < 0 || report.Comparisons > achievementTestConfig().ProbeBudget {
		t.Fatalf("Unlock = %+v, want two met with at most %d comparisons", report, achievementTestConfig().ProbeBudget)
	}
	progress, ok = a.ProgressOf("alice", "ach-a")
	if !ok || progress.State != impl.ProgressUnlocked || progress.UnlockOrder != 1 {
		t.Fatalf("ProgressOf after unlock = %+v/%v, want the unlocked state", progress, ok)
	}
	achievement, ok := a.Achievement("ach-a")
	if !ok || achievement.Unlocked != 1 {
		t.Fatalf("Achievement(ach-a) = %+v/%v, want one unlock", achievement, ok)
	}
	unlocked := a.Unlocked("alice")
	if len(unlocked) != 1 || unlocked[0].AchievementID != "ach-a" {
		t.Fatalf("Unlocked(alice) = %+v, want ach-a", unlocked)
	}
	if !a.IsUnlocked("alice", "ach-a") || a.UnlockedCount("alice") != 1 {
		t.Fatalf("IsUnlocked/UnlockedCount = %v/%d, want one unlocked achievement", a.IsUnlocked("alice", "ach-a"), a.UnlockedCount("alice"))
	}
	if got := a.Stats().UnlocksTotal; got != 1 {
		t.Fatalf("UnlocksTotal = %d, want 1", got)
	}
}

func TestApplyRejectsInvalidAndBatchIsAtomic(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "A", impl.ConditionSpec{Key: "kills", Target: 1})
	mustDefineAchievement(t, a, "ach-b", "B", impl.ConditionSpec{Key: "wins", Target: 1})
	invalid := []impl.ProgressEvent{
		{PlayerID: "", Key: "kills", Amount: 1},
		{PlayerID: "alice", Key: "", Amount: 1},
		{PlayerID: "alice", Key: "kills", Amount: 0},
		{PlayerID: "alice", Key: "kills", Amount: -1},
	}
	for i, event := range invalid {
		if _, err := a.Apply(event); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Apply(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if _, err := a.ApplyBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ApplyBatch(empty) = %v, want ErrInvalidArgument", err)
	}
	over := make([]impl.ProgressEvent, 5)
	for i := range over {
		over[i] = impl.ProgressEvent{PlayerID: "alice", Key: "kills", Amount: 1}
	}
	if _, err := a.ApplyBatch(over); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized batch = %v, want ErrBatchBudget", err)
	}
	if _, err := a.ApplyBatch([]impl.ProgressEvent{
		{PlayerID: "alice", Key: "kills", Amount: 1},
		{PlayerID: "bob", Key: "", Amount: 1},
	}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("batch with an invalid event = %v, want ErrInvalidArgument", err)
	}
	if got := a.TotalProgress(); got != 0 {
		t.Fatalf("TotalProgress() after rejected batches = %d, want 0", got)
	}
	report, err := a.ApplyBatch([]impl.ProgressEvent{
		{PlayerID: "alice", Key: "kills", Amount: 1},
		{PlayerID: "bob", Key: "wins", Amount: 1},
	})
	if err != nil {
		t.Fatalf("ApplyBatch(valid): %v", err)
	}
	if report.Applied != 2 || report.Updated != 2 || report.Completed != 2 {
		t.Fatalf("ApplyBatch(valid) = %+v, want two events completing two records", report)
	}
	for _, check := range []struct {
		playerID      string
		achievementID string
	}{
		{"alice", "ach-a"},
		{"bob", "ach-b"},
	} {
		progress, ok := a.ProgressOf(check.playerID, check.achievementID)
		if !ok || progress.State != impl.ProgressComplete {
			t.Fatalf("ProgressOf(%s, %s) = %+v/%v, want a complete record", check.playerID, check.achievementID, progress, ok)
		}
	}
	if got := a.Stats().EventsTotal; got != 2 {
		t.Fatalf("EventsTotal = %d, want 2", got)
	}
}

func TestUnlockRejectsUnknownIncompleteAndRepeated(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "A", impl.ConditionSpec{Key: "kills", Target: 1})
	mustDefineAchievement(t, a, "ach-b", "B", impl.ConditionSpec{Key: "wins", Target: 1})
	if _, err := a.Unlock("alice", "ach-ghost"); !errors.Is(err, impl.ErrAchievementMissing) {
		t.Fatalf("Unlock(unknown achievement) = %v, want ErrAchievementMissing", err)
	}
	if _, err := a.Unlock("alice", "ach-a"); !errors.Is(err, impl.ErrUnlockIncomplete) {
		t.Fatalf("Unlock without progress = %v, want ErrUnlockIncomplete", err)
	}
	mustApplyAchievementEvent(t, a, "alice", "kills", 1)
	if _, err := a.Unlock("alice", "ach-a"); err != nil {
		t.Fatalf("Unlock(ach-a): %v", err)
	}
	if _, err := a.Unlock("alice", "ach-a"); !errors.Is(err, impl.ErrAlreadyUnlocked) {
		t.Fatalf("second Unlock(ach-a) = %v, want ErrAlreadyUnlocked", err)
	}
	mustApplyAchievementEvent(t, a, "alice", "wins", 1)
	if _, err := a.Retire("ach-b"); err != nil {
		t.Fatalf("Retire(ach-b): %v", err)
	}
	if _, err := a.Unlock("alice", "ach-b"); !errors.Is(err, impl.ErrAchievementState) {
		t.Fatalf("Unlock(retired achievement) = %v, want ErrAchievementState", err)
	}
	if _, err := a.Unlock("", "ach-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unlock(empty player) = %v, want ErrInvalidArgument", err)
	}
	if got := a.UnlockedCount("alice"); got != 1 {
		t.Fatalf("UnlockedCount(alice) = %d, want 1", got)
	}
}

func TestPlayerAndProgressCapacityLimits(t *testing.T) {
	cfg := impl.AchievementConfig{
		MaxAchievements: 4,
		MaxPlayers:      2,
		MaxProgress:     3,
		MaxConditions:   2,
		MaxEventBatch:   3,
		ProbeBudget:     2,
		ReclaimBudget:   1,
	}
	a := impl.NewAchievementProgressIndex(cfg)
	mustDefineAchievement(t, a, "ach-a", "A", impl.ConditionSpec{Key: "k1", Target: 1})
	mustDefineAchievement(t, a, "ach-b", "B", impl.ConditionSpec{Key: "k2", Target: 1})
	mustDefineAchievement(t, a, "ach-c", "C", impl.ConditionSpec{Key: "k3", Target: 1})
	mustApplyAchievementEvent(t, a, "alice", "k1", 1)
	mustApplyAchievementEvent(t, a, "bob", "k2", 1)
	if _, err := a.Apply(impl.ProgressEvent{PlayerID: "carol", Key: "k1", Amount: 1}); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Apply for a third player = %v, want ErrPlayerLimit", err)
	}
	if got := a.TotalProgress(); got != 2 {
		t.Fatalf("TotalProgress() = %d, want 2", got)
	}
	mustApplyAchievementEvent(t, a, "alice", "k2", 1)
	mustApplyAchievementEvent(t, a, "alice", "k3", 1)
	mustApplyAchievementEvent(t, a, "alice", "k1", 1)
	if _, err := a.Apply(impl.ProgressEvent{PlayerID: "bob", Key: "k3", Amount: 1}); !errors.Is(err, impl.ErrProgressLimit) {
		t.Fatalf("Apply past the progress budget = %v, want ErrProgressLimit", err)
	}
	if _, ok := a.ProgressOf("bob", "ach-c"); ok {
		t.Fatal("ProgressOf reported a record whose creation was rejected")
	}
	if got := a.TotalProgress(); got != 3 {
		t.Fatalf("TotalProgress() = %d, want 3", got)
	}
	if got := a.PlayerCount(); got != 2 {
		t.Fatalf("PlayerCount() = %d, want 2", got)
	}
}

func TestCompactReclaimsRetiredProgressWithinBudget(t *testing.T) {
	cfg := achievementTestConfig()
	cfg.ReclaimBudget = 1
	a := impl.NewAchievementProgressIndex(cfg)
	mustDefineAchievement(t, a, "ach-a", "A", impl.ConditionSpec{Key: "k1", Target: 1})
	mustDefineAchievement(t, a, "ach-b", "B", impl.ConditionSpec{Key: "k2", Target: 1})
	mustApplyAchievementEvent(t, a, "alice", "k1", 1)
	mustApplyAchievementEvent(t, a, "bob", "k2", 1)
	if _, err := a.Retire("ach-a"); err != nil {
		t.Fatalf("Retire(ach-a): %v", err)
	}
	if _, err := a.Retire("ach-b"); err != nil {
		t.Fatalf("Retire(ach-b): %v", err)
	}
	if achievement, ok := a.Achievement("ach-a"); !ok || !achievement.Retired {
		t.Fatalf("Achievement(ach-a) = %+v/%v, want it retired", achievement, ok)
	}
	if _, ok := a.ProgressOf("alice", "ach-a"); !ok {
		t.Fatal("ProgressOf dropped a retired achievement before compaction")
	}
	report := mustApplyAchievementEvent(t, a, "alice", "k1", 1)
	if report.Updated != 0 || report.Completed != 0 {
		t.Fatalf("Apply against a retired achievement = %+v, want no updates", report)
	}
	first, err := a.Compact()
	if err != nil {
		t.Fatalf("Compact(first): %v", err)
	}
	if first.Removed != 1 || first.Remaining != 1 || first.Generation != 1 {
		t.Fatalf("first Compact = %+v, want one removed and one remaining", first)
	}
	if got := a.LastCompact(); got != first {
		t.Fatalf("LastCompact() = %+v, want the first pass", got)
	}
	if _, ok := a.Achievement("ach-a"); ok {
		t.Fatal("Achievement(ach-a) survived after its last progress record was removed")
	}
	if got := a.TotalProgress(); got != 1 {
		t.Fatalf("TotalProgress() after first compact = %d, want 1", got)
	}
	second, err := a.Compact()
	if err != nil {
		t.Fatalf("Compact(second): %v", err)
	}
	if second.Removed != 1 || second.Remaining != 0 {
		t.Fatalf("second Compact = %+v, want the last record removed", second)
	}
	if got := len(a.Achievements()); got != 0 {
		t.Fatalf("Achievements() has %d definitions after compaction, want 0", got)
	}
	if got := a.TotalProgress(); got != 0 {
		t.Fatalf("TotalProgress() after compaction = %d, want 0", got)
	}
	if hits, err := a.ConditionHits("alice", "k1"); err != nil || len(hits) != 0 {
		t.Fatalf("ConditionHits(alice, k1) after compaction = %+v/%v, want no conditions", hits, err)
	}
	if got := a.Stats().ReclaimedTotal; got != 2 {
		t.Fatalf("ReclaimedTotal = %d, want 2", got)
	}
}

func TestSnapshotRestorePreservesProgressAndIndex(t *testing.T) {
	a := newAchievementIndex(t)
	mustDefineAchievement(t, a, "ach-a", "A", impl.ConditionSpec{Key: "k1", Target: 2})
	mustDefineAchievement(t, a, "ach-b", "B", impl.ConditionSpec{Key: "k2", Target: 1})
	mustApplyAchievementEvent(t, a, "alice", "k1", 1)
	mustApplyAchievementEvent(t, a, "alice", "k1", 1)
	mustApplyAchievementEvent(t, a, "alice", "k2", 1)
	if _, err := a.Unlock("alice", "ach-a"); err != nil {
		t.Fatalf("Unlock(ach-a): %v", err)
	}
	if _, err := a.Retire("ach-b"); err != nil {
		t.Fatalf("Retire(ach-b): %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewAchievementProgressIndex(impl.AchievementConfig{
		MaxAchievements: 1,
		MaxPlayers:      1,
		MaxProgress:     1,
		MaxConditions:   1,
		MaxEventBatch:   1,
		ProbeBudget:     1,
		ReclaimBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != achievementTestConfig() {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Sequence(); got != 3 {
		t.Fatalf("Sequence() after restore = %d, want 3", got)
	}
	if got := len(fresh.Achievements()); got != 2 {
		t.Fatalf("Achievements() after restore has %d definitions, want 2", got)
	}
	achievement, ok := fresh.Achievement("ach-b")
	if !ok || !achievement.Retired {
		t.Fatalf("Achievement(ach-b) after restore = %+v/%v, want it retired", achievement, ok)
	}
	unlocked, ok := fresh.ProgressOf("alice", "ach-a")
	if !ok || unlocked.State != impl.ProgressUnlocked || unlocked.Met != 1 || unlocked.Conditions != 1 {
		t.Fatalf("ProgressOf(alice, ach-a) after restore = %+v/%v, want the unlocked record", unlocked, ok)
	}
	complete, ok := fresh.ProgressOf("alice", "ach-b")
	if !ok || complete.State != impl.ProgressComplete {
		t.Fatalf("ProgressOf(alice, ach-b) after restore = %+v/%v, want the complete record", complete, ok)
	}
	if got := fresh.Unlocked("alice"); len(got) != 1 || got[0].AchievementID != "ach-a" {
		t.Fatalf("Unlocked(alice) after restore = %+v, want ach-a", got)
	}
	hits, err := fresh.ConditionHits("alice", "k2")
	if err != nil {
		t.Fatalf("ConditionHits(alice, k2) after restore: %v", err)
	}
	if len(hits) != 1 || hits[0].AchievementID != "ach-b" || !hits[0].Met {
		t.Fatalf("ConditionHits(alice, k2) after restore = %+v, want ach-b met", hits)
	}
	applied := mustApplyAchievementEvent(t, fresh, "bob", "k1", 1)
	if applied.Updated != 1 || applied.Sequence != 4 {
		t.Fatalf("Apply after restore = %+v, want sequence 4", applied)
	}
	if _, err := fresh.Unlock("bob", "ach-a"); !errors.Is(err, impl.ErrUnlockIncomplete) {
		t.Fatalf("Unlock after restore with incomplete progress = %v, want ErrUnlockIncomplete", err)
	}
	if _, err := fresh.Unlock("alice", "ach-b"); !errors.Is(err, impl.ErrAchievementState) {
		t.Fatalf("Unlock of a restored retired achievement = %v, want ErrAchievementState", err)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.TotalProgress(); got != 3 {
		t.Fatalf("TotalProgress after rejected restore = %d, want 3", got)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.Sequence(); got != 4 {
		t.Fatalf("Sequence after rejected restores = %d, want 4", got)
	}
}

func TestConcurrentUnlockDistinctAchievements(t *testing.T) {
	a := newAchievementIndex(t)
	const count = 6
	for i := 0; i < count; i++ {
		achievementID := fmt.Sprintf("ach-%d", i)
		key := fmt.Sprintf("key-%d", i)
		mustDefineAchievement(t, a, achievementID, "A", impl.ConditionSpec{Key: key, Target: 1})
		mustApplyAchievementEvent(t, a, "alice", key, 1)
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			achievementID := fmt.Sprintf("ach-%d", index)
			report, err := a.Unlock("alice", achievementID)
			if err != nil {
				failures <- fmt.Errorf("Unlock(%s): %w", achievementID, err)
				return
			}
			if !report.Unlocked {
				failures <- fmt.Errorf("Unlock(%s) = %+v, want unlocked", achievementID, report)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent unlock: %v", err)
	}
	if got := a.UnlockedCount("alice"); got != count {
		t.Fatalf("UnlockedCount(alice) = %d, want %d", got, count)
	}
	if got := len(a.Unlocked("alice")); got != count {
		t.Fatalf("Unlocked(alice) has %d rows, want %d", got, count)
	}
	if got := a.Stats().UnlocksTotal; got != count {
		t.Fatalf("UnlocksTotal = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		achievementID := fmt.Sprintf("ach-%d", i)
		achievement, ok := a.Achievement(achievementID)
		if !ok || achievement.Unlocked != 1 {
			t.Fatalf("Achievement(%s) = %+v/%v, want one unlock", achievementID, achievement, ok)
		}
		if !a.IsUnlocked("alice", achievementID) {
			t.Fatalf("IsUnlocked(alice, %s) = false, want true", achievementID)
		}
	}
}
