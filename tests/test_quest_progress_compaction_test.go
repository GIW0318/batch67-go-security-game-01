package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-quest-progress-compaction"
)

func testQuestConfig() impl.QuestConfig {
	return impl.QuestConfig{
		MaxPlayers:       8,
		MaxActiveQuests:  4,
		MaxSteps:         10,
		ProgressBudget:   32,
		CheckpointBudget: 32,
	}
}

func newQuestCompactor(t *testing.T, cfg impl.QuestConfig) *impl.QuestCheckpointCompactor {
	t.Helper()
	return impl.NewQuestCheckpointCompactor(cfg)
}

func defineQuest(t *testing.T, compactor *impl.QuestCheckpointCompactor, questID string, target, reward int) {
	t.Helper()
	if err := compactor.Define(impl.QuestDef{QuestID: questID, Target: target, Reward: reward}); err != nil {
		t.Fatalf("Define(%s, %d, %d): %v", questID, target, reward, err)
	}
}

func beginQuest(t *testing.T, compactor *impl.QuestCheckpointCompactor, playerID, questID string) impl.QuestProgress {
	t.Helper()
	progress, err := compactor.Begin(playerID, questID)
	if err != nil {
		t.Fatalf("Begin(%s, %s): %v", playerID, questID, err)
	}
	return progress
}

func advanceQuest(t *testing.T, compactor *impl.QuestCheckpointCompactor, playerID, questID string, steps int) impl.QuestProgress {
	t.Helper()
	progress, err := compactor.Advance(playerID, questID, steps)
	if err != nil {
		t.Fatalf("Advance(%s, %s, %d): %v", playerID, questID, steps, err)
	}
	return progress
}

func TestNewQuestCompactorStartsEmpty(t *testing.T) {
	cfg := testQuestConfig()
	compactor := newQuestCompactor(t, cfg)
	if got := compactor.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := compactor.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 for a fresh compactor", got)
	}
	if got := compactor.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh compactor", got)
	}
	if got := compactor.Uncheckpointed(); got != 0 {
		t.Fatalf("Uncheckpointed() = %d, want no pending records", got)
	}
	if got := compactor.Definitions(); len(got) != 0 {
		t.Fatalf("Definitions() = %+v, want no definitions", got)
	}
	if _, ok := compactor.Definition("quest-a"); ok {
		t.Fatal("Definition reported a quest that was never registered")
	}
	if _, ok := compactor.Lookup("alice", "quest-a"); ok {
		t.Fatal("Lookup reported progress that was never started")
	}
	if got := compactor.PlayerProgress("alice"); len(got) != 0 {
		t.Fatalf("PlayerProgress(alice) = %+v, want no entries", got)
	}
	if got := compactor.ActiveCount("alice"); got != 0 {
		t.Fatalf("ActiveCount(alice) = %d, want 0", got)
	}
	stats := compactor.Stats()
	if stats.Players != 0 || stats.Active != 0 || stats.Ready != 0 || stats.Claimed != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty compactor at generation 1", stats)
	}
	defineQuest(t, compactor, "quest-a", 2, 50)
	definition, ok := compactor.Definition("quest-a")
	if !ok || definition.Target != 2 || definition.Reward != 50 {
		t.Fatalf("Definition(quest-a) = %+v/%v, want target 2 and reward 50", definition, ok)
	}
	if got := compactor.Definitions(); len(got) != 1 || got[0].QuestID != "quest-a" {
		t.Fatalf("Definitions() = %+v, want quest-a only", got)
	}
	first := beginQuest(t, compactor, "alice", "quest-a")
	if first.State != impl.QuestActive || first.Progress != 0 || first.Target != 2 || first.Revision != 1 || first.Cycle != 0 {
		t.Fatalf("Begin = %+v, want an active quest at progress 0 and revision 1", first)
	}
	stats = compactor.Stats()
	if stats.Players != 1 || stats.Active != 1 || stats.Ready != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one active quest", stats)
	}
	if got := compactor.Uncheckpointed(); got != 1 {
		t.Fatalf("Uncheckpointed() = %d, want one record from the accepted begin", got)
	}
}

func TestConfigureShrinksActiveQuestHeadroom(t *testing.T) {
	cfg := testQuestConfig()
	compactor := newQuestCompactor(t, cfg)
	defineQuest(t, compactor, "quest-a", 5, 10)
	defineQuest(t, compactor, "quest-b", 5, 20)
	defineQuest(t, compactor, "quest-c", 5, 30)
	beginQuest(t, compactor, "alice", "quest-a")
	beginQuest(t, compactor, "alice", "quest-b")
	tight := cfg
	tight.MaxActiveQuests = 2
	if err := compactor.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := compactor.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if _, err := compactor.Begin("alice", "quest-c"); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("Begin beyond the configured headroom = %v, want ErrQuestLimit", err)
	}
	if got := compactor.ActiveCount("alice"); got != 2 {
		t.Fatalf("ActiveCount(alice) = %d, want the two accepted quests", got)
	}
	if stats := compactor.Stats(); stats.Active != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two active quests and one rejection", stats)
	}
	if err := compactor.Abandon("alice", "quest-b"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	third := beginQuest(t, compactor, "alice", "quest-c")
	if third.Revision != 4 || third.Target != 5 {
		t.Fatalf("Begin after freeing a slot = %+v, want revision 4 and target 5", third)
	}
	if stats := compactor.Stats(); stats.Active != 2 || stats.Abandoned != 1 {
		t.Fatalf("Stats() = %+v, want two active quests after the swap", stats)
	}
}

func TestConfigureWidensPlayerCapacity(t *testing.T) {
	cfg := testQuestConfig()
	cfg.MaxPlayers = 1
	compactor := newQuestCompactor(t, cfg)
	defineQuest(t, compactor, "quest-a", 2, 10)
	beginQuest(t, compactor, "alice", "quest-a")
	if _, err := compactor.Begin("bob", "quest-a"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Begin for a second player = %v, want ErrPlayerLimit", err)
	}
	wider := cfg
	wider.MaxPlayers = 3
	if err := compactor.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := compactor.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	bob := beginQuest(t, compactor, "bob", "quest-a")
	if bob.Revision != 2 || bob.State != impl.QuestActive {
		t.Fatalf("Begin after widening = %+v, want an active quest at revision 2", bob)
	}
	stats := compactor.Stats()
	if stats.Players != 2 || stats.Active != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two players and one rejection", stats)
	}
}

func TestBeginRegistersActiveQuest(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 3, 60)
	defineQuest(t, compactor, "quest-b", 2, 40)
	first := beginQuest(t, compactor, "alice", "quest-a")
	second := beginQuest(t, compactor, "alice", "quest-b")
	if first.Revision != 1 || second.Revision != 2 {
		t.Fatalf("begin revisions = %d/%d, want 1/2", first.Revision, second.Revision)
	}
	if first.State != impl.QuestActive || second.State != impl.QuestActive {
		t.Fatalf("begin states = %s/%s, want active", first.State, second.State)
	}
	if got := compactor.ActiveCount("alice"); got != 2 {
		t.Fatalf("ActiveCount(alice) = %d, want 2", got)
	}
	entries := compactor.PlayerProgress("alice")
	if len(entries) != 2 || entries[0].QuestID != "quest-a" || entries[1].QuestID != "quest-b" {
		t.Fatalf("PlayerProgress(alice) = %+v, want quest-a then quest-b", entries)
	}
	stored, ok := compactor.Lookup("alice", "quest-b")
	if !ok || stored.State != impl.QuestActive || stored.Progress != 0 || stored.Target != 2 {
		t.Fatalf("Lookup(alice, quest-b) = %+v/%v, want an active quest with target 2", stored, ok)
	}
	definitions := compactor.Definitions()
	if len(definitions) != 2 || definitions[0].QuestID != "quest-a" || definitions[1].QuestID != "quest-b" {
		t.Fatalf("Definitions() = %+v, want both quests in order", definitions)
	}
	stats := compactor.Stats()
	if stats.Players != 1 || stats.Active != 2 || stats.Claimed != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one player with two active quests", stats)
	}
	if got := compactor.Uncheckpointed(); got != 2 {
		t.Fatalf("Uncheckpointed() = %d, want one record per accepted begin", got)
	}
}

func TestAdvanceAndCheckpointStayWithinBudget(t *testing.T) {
	cfg := testQuestConfig()
	cfg.CheckpointBudget = 2
	compactor := newQuestCompactor(t, cfg)
	defineQuest(t, compactor, "quest-a", 3, 100)
	beginQuest(t, compactor, "alice", "quest-a")
	advanceQuest(t, compactor, "alice", "quest-a", 1)
	second := advanceQuest(t, compactor, "alice", "quest-a", 1)
	if second.Progress != 2 || second.State != impl.QuestActive || second.Revision != 3 {
		t.Fatalf("Advance = %+v, want progress 2 at revision 3", second)
	}
	report, err := compactor.Checkpoint("alice")
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	if report.PlayerID != "alice" || report.Folded != 2 || report.Retained != 1 || report.Checkpoints != 1 || report.Generation != 2 {
		t.Fatalf("Checkpoint = %+v, want two folded, one retained at generation 2", report)
	}
	if got := compactor.Uncheckpointed(); got != 1 {
		t.Fatalf("Uncheckpointed() after the first checkpoint = %d, want 1", got)
	}
	report, err = compactor.Checkpoint("alice")
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	if report.Folded != 1 || report.Retained != 0 || report.Checkpoints != 2 || report.Generation != 3 {
		t.Fatalf("second Checkpoint = %+v, want the last record folded at generation 3", report)
	}
	report, err = compactor.Checkpoint("alice")
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	if report.Folded != 0 || report.Retained != 0 || report.Checkpoints != 2 || report.Generation != 3 {
		t.Fatalf("empty Checkpoint = %+v, want no change", report)
	}
	ready := advanceQuest(t, compactor, "alice", "quest-a", 1)
	if ready.Progress != 3 || ready.State != impl.QuestReady || ready.Revision != 4 {
		t.Fatalf("Advance to target = %+v, want a ready quest at revision 4", ready)
	}
	stored, ok := compactor.Lookup("alice", "quest-a")
	if !ok || stored.State != impl.QuestReady || stored.Progress != 3 {
		t.Fatalf("Lookup after checkpointing = %+v/%v, want the ready quest", stored, ok)
	}
	stats := compactor.Stats()
	if stats.Folded != 3 || stats.CheckpointRuns != 2 || stats.Active != 0 || stats.Ready != 1 {
		t.Fatalf("Stats() = %+v, want three folded records and one ready quest", stats)
	}
	if got := compactor.Uncheckpointed(); got != 1 {
		t.Fatalf("Uncheckpointed() after the final advance = %d, want 1", got)
	}
}

func TestClaimPaysRewardOnce(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 2, 100)
	beginQuest(t, compactor, "alice", "quest-a")
	advanceQuest(t, compactor, "alice", "quest-a", 2)
	receipt, err := compactor.Claim("alice", "quest-a")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if receipt.PlayerID != "alice" || receipt.QuestID != "quest-a" || receipt.Amount != 100 || receipt.Revision != 3 || receipt.Cycle != 0 {
		t.Fatalf("Claim = %+v, want 100 paid at revision 3", receipt)
	}
	stored, ok := compactor.Lookup("alice", "quest-a")
	if !ok || stored.State != impl.QuestClaimed {
		t.Fatalf("Lookup after claim = %+v/%v, want a claimed entry", stored, ok)
	}
	if _, err := compactor.Claim("alice", "quest-a"); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("repeated Claim = %v, want ErrQuestState", err)
	}
	if _, err := compactor.Begin("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("Begin before compaction = %v, want ErrQuestExists", err)
	}
	if got := compactor.ActiveCount("alice"); got != 0 {
		t.Fatalf("ActiveCount(alice) = %d, want the claimed quest released", got)
	}
	stats := compactor.Stats()
	if stats.Claims != 1 || stats.Rewards != 100 || stats.Claimed != 1 || stats.Active != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one claim and two rejections", stats)
	}
	report, err := compactor.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.EntriesBefore != 1 || report.EntriesAfter != 0 || report.Dropped != 1 || report.RecordsDropped != 2 || report.Generation != 2 {
		t.Fatalf("Compact = %+v, want the claimed entry removed with two records", report)
	}
	if got := compactor.Uncheckpointed(); got != 0 {
		t.Fatalf("Uncheckpointed() after compaction = %d, want 0", got)
	}
	if stats := compactor.Stats(); stats.Players != 0 || stats.Claimed != 0 {
		t.Fatalf("Stats() after compaction = %+v, want the terminal entry gone", stats)
	}
	next := beginQuest(t, compactor, "alice", "quest-a")
	if next.Revision != 4 || next.Progress != 0 || next.State != impl.QuestActive {
		t.Fatalf("Begin after compaction = %+v, want a fresh active quest at revision 4", next)
	}
	if stats := compactor.Stats(); stats.Players != 1 || stats.Active != 1 {
		t.Fatalf("Stats() after the new begin = %+v, want one active quest", stats)
	}
}

func TestAbandonReleasesQuestSlot(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 3, 60)
	beginQuest(t, compactor, "alice", "quest-a")
	advanceQuest(t, compactor, "alice", "quest-a", 1)
	if err := compactor.Abandon("alice", "quest-a"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	stored, ok := compactor.Lookup("alice", "quest-a")
	if !ok || stored.State != impl.QuestAbandoned || stored.Progress != 1 {
		t.Fatalf("Lookup after abandon = %+v/%v, want an abandoned entry at progress 1", stored, ok)
	}
	if got := compactor.ActiveCount("alice"); got != 0 {
		t.Fatalf("ActiveCount(alice) = %d, want the abandoned quest released", got)
	}
	if err := compactor.Abandon("alice", "quest-a"); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("repeated Abandon = %v, want ErrQuestState", err)
	}
	if _, err := compactor.Advance("alice", "quest-a", 1); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("Advance on an abandoned quest = %v, want ErrQuestState", err)
	}
	if _, err := compactor.Begin("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("Begin before compaction = %v, want ErrQuestExists", err)
	}
	stats := compactor.Stats()
	if stats.Abandoned != 1 || stats.Active != 0 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one abandoned quest and three rejections", stats)
	}
	report, err := compactor.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.EntriesBefore != 1 || report.EntriesAfter != 0 || report.Dropped != 1 || report.RecordsDropped != 2 {
		t.Fatalf("Compact = %+v, want the abandoned entry removed with two records", report)
	}
	next := beginQuest(t, compactor, "alice", "quest-a")
	if next.State != impl.QuestActive || next.Progress != 0 || next.Revision != 4 {
		t.Fatalf("Begin after compaction = %+v, want a fresh quest at revision 4", next)
	}
	if stats := compactor.Stats(); stats.Players != 1 || stats.Active != 1 || stats.Abandoned != 0 {
		t.Fatalf("Stats() after the new begin = %+v, want one active quest", stats)
	}
	if got := compactor.Uncheckpointed(); got != 1 {
		t.Fatalf("Uncheckpointed() = %d, want only the new begin record", got)
	}
}

func TestDefineAndBeginRejectInvalidInput(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 2, 10)
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"duplicate definition", compactor.Define(impl.QuestDef{QuestID: "quest-a", Target: 2, Reward: 10}), impl.ErrQuestExists},
		{"zero target", compactor.Define(impl.QuestDef{QuestID: "quest-b", Target: 0, Reward: 10}), impl.ErrInvalidArgument},
		{"target above the ceiling", compactor.Define(impl.QuestDef{QuestID: "quest-c", Target: 99, Reward: 10}), impl.ErrInvalidArgument},
		{"negative reward", compactor.Define(impl.QuestDef{QuestID: "quest-d", Target: 1, Reward: -1}), impl.ErrInvalidArgument},
	}
	for _, testCase := range cases {
		if !errors.Is(testCase.err, testCase.want) {
			t.Fatalf("%s = %v, want %v", testCase.name, testCase.err, testCase.want)
		}
	}
	if _, err := compactor.Begin("", "quest-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Begin with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := compactor.Begin("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Begin with an empty quest = %v, want ErrInvalidArgument", err)
	}
	if _, err := compactor.Begin("alice", "quest-x"); !errors.Is(err, impl.ErrQuestUndefined) {
		t.Fatalf("Begin with an unknown definition = %v, want ErrQuestUndefined", err)
	}
	if got := compactor.Definitions(); len(got) != 1 || got[0].QuestID != "quest-a" {
		t.Fatalf("Definitions() = %+v, want only the valid definition", got)
	}
	stats := compactor.Stats()
	if stats.Rejected != 7 || stats.Players != 0 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want seven rejections and no progress", stats)
	}
	if got := compactor.Uncheckpointed(); got != 0 {
		t.Fatalf("Uncheckpointed() = %d, want no records from rejected calls", got)
	}
}

func TestBeginRejectsDuplicateEntry(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 2, 50)
	beginQuest(t, compactor, "alice", "quest-a")
	if _, err := compactor.Begin("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("duplicate Begin = %v, want ErrQuestExists", err)
	}
	bob := beginQuest(t, compactor, "bob", "quest-a")
	if bob.Revision != 2 {
		t.Fatalf("Begin for a different player = %+v, want revision 2", bob)
	}
	advanceQuest(t, compactor, "alice", "quest-a", 2)
	if _, err := compactor.Begin("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("Begin while ready = %v, want ErrQuestExists", err)
	}
	if _, err := compactor.Claim("alice", "quest-a"); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if _, err := compactor.Begin("alice", "quest-a"); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("Begin after claim = %v, want ErrQuestExists", err)
	}
	if got := compactor.ActiveCount("alice"); got != 0 {
		t.Fatalf("ActiveCount(alice) = %d, want 0 after the claim", got)
	}
	if got := compactor.ActiveCount("bob"); got != 1 {
		t.Fatalf("ActiveCount(bob) = %d, want the separate entry", got)
	}
	stats := compactor.Stats()
	if stats.Rejected != 3 || stats.Claimed != 1 || stats.Active != 1 || stats.Players != 2 {
		t.Fatalf("Stats() = %+v, want three rejections and one claim", stats)
	}
}

func TestAdvanceRejectsUnknownAndFinishedQuest(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 2, 10)
	defineQuest(t, compactor, "quest-b", 1, 10)
	beginQuest(t, compactor, "alice", "quest-a")
	if _, err := compactor.Advance("alice", "quest-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Advance with zero steps = %v, want ErrInvalidArgument", err)
	}
	if _, err := compactor.Advance("alice", "quest-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Advance with negative steps = %v, want ErrInvalidArgument", err)
	}
	if _, err := compactor.Advance("alice", "quest-b", 1); !errors.Is(err, impl.ErrQuestMissing) {
		t.Fatalf("Advance on a defined but unstarted quest = %v, want ErrQuestMissing", err)
	}
	if _, err := compactor.Advance("alice", "quest-x", 1); !errors.Is(err, impl.ErrQuestUndefined) {
		t.Fatalf("Advance on an undefined quest = %v, want ErrQuestUndefined", err)
	}
	if _, err := compactor.Advance("carol", "quest-a", 1); !errors.Is(err, impl.ErrQuestMissing) {
		t.Fatalf("Advance for an unknown player = %v, want ErrQuestMissing", err)
	}
	advanceQuest(t, compactor, "alice", "quest-a", 1)
	ready := advanceQuest(t, compactor, "alice", "quest-a", 1)
	if ready.State != impl.QuestReady || ready.Progress != 2 {
		t.Fatalf("Advance to target = %+v, want a ready quest at progress 2", ready)
	}
	if _, err := compactor.Advance("alice", "quest-a", 1); !errors.Is(err, impl.ErrQuestState) {
		t.Fatalf("Advance on a ready quest = %v, want ErrQuestState", err)
	}
	stats := compactor.Stats()
	if stats.Rejected != 6 || stats.Active != 0 || stats.Ready != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one ready quest", stats)
	}
	if got := compactor.Uncheckpointed(); got != 3 {
		t.Fatalf("Uncheckpointed() = %d, want the begin and two advances", got)
	}
}

func TestActiveQuestLimitStopsNewQuest(t *testing.T) {
	cfg := testQuestConfig()
	cfg.MaxActiveQuests = 2
	compactor := newQuestCompactor(t, cfg)
	for _, questID := range []string{"quest-a", "quest-b", "quest-c", "quest-d"} {
		defineQuest(t, compactor, questID, 10, 5)
	}
	beginQuest(t, compactor, "alice", "quest-a")
	beginQuest(t, compactor, "alice", "quest-b")
	if _, err := compactor.Begin("alice", "quest-c"); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("Begin at the active limit = %v, want ErrQuestLimit", err)
	}
	if err := compactor.Abandon("alice", "quest-b"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	beginQuest(t, compactor, "alice", "quest-c")
	if _, err := compactor.Begin("alice", "quest-d"); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("Begin at the active limit again = %v, want ErrQuestLimit", err)
	}
	if err := compactor.Abandon("alice", "quest-a"); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	beginQuest(t, compactor, "alice", "quest-d")
	if got := compactor.ActiveCount("alice"); got != 2 {
		t.Fatalf("ActiveCount(alice) = %d, want two live quests", got)
	}
	stats := compactor.Stats()
	if stats.Active != 2 || stats.Abandoned != 2 || stats.Rejected != 2 || stats.Players != 1 {
		t.Fatalf("Stats() = %+v, want two live and two abandoned quests", stats)
	}
}

func TestReconcileStaysWithinExaminedBudget(t *testing.T) {
	cfg := testQuestConfig()
	cfg.MaxPlayers = 100
	cfg.MaxActiveQuests = 4
	cfg.ProgressBudget = 32
	compactor := newQuestCompactor(t, cfg)
	defineQuest(t, compactor, "quest-a", 1, 5)
	for i := 0; i < 40; i++ {
		beginQuest(t, compactor, fmt.Sprintf("player-%02d", i), "quest-a")
	}
	if got := compactor.Uncheckpointed(); got != 40 {
		t.Fatalf("Uncheckpointed() = %d, want 40 records", got)
	}
	for i := 0; i < 40; i++ {
		if err := compactor.Abandon(fmt.Sprintf("player-%02d", i), "quest-a"); err != nil {
			t.Fatalf("Abandon(player-%02d): %v", i, err)
		}
	}
	total := 0
	rounds := 0
	for total < 40 && rounds < 8 {
		report, err := compactor.Reconcile(0)
		if err != nil {
			t.Fatalf("Reconcile round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ProgressBudget {
			t.Fatalf("Reconcile round %d examined %d records, want at most %d", rounds, report.Examined, cfg.ProgressBudget)
		}
		if report.Dropped > report.Examined || report.Folded != 0 {
			t.Fatalf("Reconcile round %d = %+v, want terminal records dropped only", rounds, report)
		}
		if report.BudgetLeft != cfg.ProgressBudget-report.Examined {
			t.Fatalf("Reconcile round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.ProgressBudget-report.Examined)
		}
		total += report.Dropped
		rounds++
	}
	if total != 40 {
		t.Fatalf("dropped %d records over %d passes, want all 40", total, rounds)
	}
	if rounds < 2 {
		t.Fatalf("40 records were processed in %d pass(es), want at least 2 bounded passes", rounds)
	}
	stats := compactor.Stats()
	if stats.Reconciled != 40 || stats.Examined != 8 || stats.Players != 40 || stats.Abandoned != 40 {
		t.Fatalf("Stats() = %+v, want 40 reconciled records and 40 abandoned entries", stats)
	}
	if got := compactor.Uncheckpointed(); got != 0 {
		t.Fatalf("Uncheckpointed() = %d, want no records left", got)
	}
	before := compactor.Generation()
	report, err := compactor.Reconcile(0)
	if err != nil {
		t.Fatalf("empty Reconcile: %v", err)
	}
	if report.Examined != 0 || report.Dropped != 0 || report.Generation != before || compactor.Generation() != before {
		t.Fatalf("empty Reconcile = %+v, want no change at generation %d", report, before)
	}
	compacted, err := compactor.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if compacted.EntriesBefore != 40 || compacted.EntriesAfter != 0 || compacted.Dropped != 40 || compacted.RecordsDropped != 0 {
		t.Fatalf("Compact = %+v, want 40 abandoned entries removed without records", compacted)
	}
	if stats := compactor.Stats(); stats.Players != 0 || stats.Abandoned != 0 {
		t.Fatalf("Stats() after compaction = %+v, want an empty compactor", stats)
	}
}

func TestSnapshotRoundTripKeepsProgress(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 3, 100)
	defineQuest(t, compactor, "quest-b", 2, 40)
	beginQuest(t, compactor, "alice", "quest-a")
	advanceQuest(t, compactor, "alice", "quest-a", 1)
	beginQuest(t, compactor, "bob", "quest-b")
	advanceQuest(t, compactor, "bob", "quest-b", 2)
	if got := compactor.Uncheckpointed(); got != 4 {
		t.Fatalf("Uncheckpointed() = %d, want the four accepted changes", got)
	}
	data, err := compactor.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewQuestCheckpointCompactor(impl.QuestConfig{
		MaxPlayers:       4,
		MaxActiveQuests:  2,
		MaxSteps:         6,
		ProgressBudget:   4,
		CheckpointBudget: 2,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Generation(); got != compactor.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, compactor.Generation())
	}
	if got := fresh.Uncheckpointed(); got != 4 {
		t.Fatalf("Uncheckpointed() after restore = %d, want 4", got)
	}
	if got := fresh.Definitions(); len(got) != 2 {
		t.Fatalf("Definitions() after restore = %+v, want two definitions", got)
	}
	stored, ok := fresh.Lookup("alice", "quest-a")
	if !ok || stored.Progress != 1 || stored.State != impl.QuestActive || stored.Revision != 2 {
		t.Fatalf("Lookup(alice, quest-a) after restore = %+v/%v, want progress 1 at revision 2", stored, ok)
	}
	ready, ok := fresh.Lookup("bob", "quest-b")
	if !ok || ready.Progress != 2 || ready.State != impl.QuestReady || ready.Revision != 4 {
		t.Fatalf("Lookup(bob, quest-b) after restore = %+v/%v, want a ready quest at revision 4", ready, ok)
	}
	if got := fresh.PlayerProgress("alice"); len(got) != 1 || got[0].QuestID != "quest-a" {
		t.Fatalf("PlayerProgress(alice) after restore = %+v, want only quest-a", got)
	}
	receipt, err := fresh.Claim("bob", "quest-b")
	if err != nil {
		t.Fatalf("Claim after restore: %v", err)
	}
	if receipt.Amount != 40 || receipt.Revision != 5 {
		t.Fatalf("Claim after restore = %+v, want 40 at revision 5", receipt)
	}
	report, err := fresh.Checkpoint("alice")
	if err != nil {
		t.Fatalf("Checkpoint after restore: %v", err)
	}
	if report.Folded != 2 || report.Retained != 0 || report.Checkpoints != 1 || report.Generation != 2 {
		t.Fatalf("Checkpoint after restore = %+v, want alice's two records folded", report)
	}
	if got := fresh.Uncheckpointed(); got != 2 {
		t.Fatalf("Uncheckpointed() after the checkpoint = %d, want Bob's two records", got)
	}
	second := beginQuest(t, fresh, "alice", "quest-b")
	if second.Revision != 6 || second.State != impl.QuestActive {
		t.Fatalf("Begin after restore = %+v, want a new active quest at revision 6", second)
	}
	if stats := fresh.Stats(); stats.Players != 2 || stats.Active != 2 || stats.Claimed != 1 || stats.Ready != 0 {
		t.Fatalf("Stats() after restore = %+v, want two active quests and one claim", stats)
	}
	finished := advanceQuest(t, fresh, "alice", "quest-a", 2)
	if finished.State != impl.QuestReady || finished.Progress != 3 || finished.Revision != 7 {
		t.Fatalf("Advance after restore = %+v, want a ready quest at revision 7", finished)
	}
	secondReceipt, err := fresh.Claim("alice", "quest-a")
	if err != nil {
		t.Fatalf("Claim after restore: %v", err)
	}
	if secondReceipt.Amount != 100 || secondReceipt.Revision != 8 {
		t.Fatalf("second Claim after restore = %+v, want 100 at revision 8", secondReceipt)
	}
	if stats := fresh.Stats(); stats.Claims != 2 || stats.Rewards != 140 {
		t.Fatalf("Stats() after both claims = %+v, want two claims worth 140", stats)
	}
}

func TestSnapshotRejectsUnreadablePayload(t *testing.T) {
	compactor := newQuestCompactor(t, testQuestConfig())
	defineQuest(t, compactor, "quest-a", 2, 10)
	defineQuest(t, compactor, "quest-b", 1, 20)
	beginQuest(t, compactor, "alice", "quest-a")
	advanceQuest(t, compactor, "alice", "quest-a", 1)
	good, err := compactor.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := compactor.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if stored, ok := compactor.Lookup("alice", "quest-a"); !ok || stored.Progress != 1 || stored.State != impl.QuestActive {
			t.Fatalf("Lookup after rejected payload %d = %+v/%v, want progress 1 active", i, stored, ok)
		}
		if got := compactor.Uncheckpointed(); got != 2 {
			t.Fatalf("Uncheckpointed() after rejected payload %d = %d, want 2", i, got)
		}
	}
	stats := compactor.Stats()
	if stats.Players != 1 || stats.Active != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live quest untouched", stats)
	}
	next := beginQuest(t, compactor, "alice", "quest-b")
	if next.State != impl.QuestActive || next.Revision != 3 {
		t.Fatalf("Begin after rejected payloads = %+v, want a fresh quest at revision 3", next)
	}
}

func TestParallelPlayersAdvanceSeparateQuests(t *testing.T) {
	cfg := testQuestConfig()
	cfg.MaxPlayers = 16
	cfg.MaxActiveQuests = 2
	compactor := newQuestCompactor(t, cfg)
	defineQuest(t, compactor, "quest-a", 5, 10)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%d", index)
			if _, err := compactor.Begin(playerID, "quest-a"); err != nil {
				failures <- fmt.Errorf("Begin(%s): %w", playerID, err)
				return
			}
			if _, err := compactor.Advance(playerID, "quest-a", 1); err != nil {
				failures <- fmt.Errorf("Advance(%s): %w", playerID, err)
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
		stored, ok := compactor.Lookup(playerID, "quest-a")
		if !ok || stored.Progress != 1 || stored.State != impl.QuestActive {
			t.Fatalf("Lookup(%s) = %+v/%v, want progress 1 active", playerID, stored, ok)
		}
		if got := compactor.ActiveCount(playerID); got != 1 {
			t.Fatalf("ActiveCount(%s) = %d, want 1", playerID, got)
		}
	}
	stats := compactor.Stats()
	if stats.Players != 6 || stats.Active != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent players", stats)
	}
	if got := compactor.Uncheckpointed(); got != 12 {
		t.Fatalf("Uncheckpointed() = %d, want one begin and one advance per player", got)
	}
}
