package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-quest-reward-claim-ledger"
)

func testClaimConfig() impl.Config {
	return impl.Config{
		MaxTiers:       4,
		MaxQuests:      6,
		MaxPlayers:     8,
		MaxCompletions: 64,
		MaxTarget:      5,
		ClaimBudget:    8,
	}
}

func newClaimLedger(t *testing.T) *impl.QuestRewardClaimLedger {
	t.Helper()
	return impl.NewQuestRewardClaimLedger(testClaimConfig())
}

func defineTier(t *testing.T, ledger *impl.QuestRewardClaimLedger, tierID string, base, bonus, maxClaims int) {
	t.Helper()
	if err := ledger.DefineTier(impl.RewardTier{TierID: tierID, Base: base, BonusPct: bonus, MaxClaims: maxClaims}); err != nil {
		t.Fatalf("DefineTier(%s, %d, %d, %d): %v", tierID, base, bonus, maxClaims, err)
	}
}

func defineQuest(t *testing.T, ledger *impl.QuestRewardClaimLedger, questID, tierID string, target int) {
	t.Helper()
	if err := ledger.DefineQuest(impl.QuestDef{QuestID: questID, TierID: tierID, Target: target}); err != nil {
		t.Fatalf("DefineQuest(%s, %s, %d): %v", questID, tierID, target, err)
	}
}

func recordCompletion(t *testing.T, ledger *impl.QuestRewardClaimLedger, playerID, questID string) impl.Completion {
	t.Helper()
	completion, err := ledger.RecordCompletion(playerID, questID)
	if err != nil {
		t.Fatalf("RecordCompletion(%s, %s): %v", playerID, questID, err)
	}
	return completion
}

func claimReward(t *testing.T, ledger *impl.QuestRewardClaimLedger, playerID, questID string) impl.ClaimReceipt {
	t.Helper()
	receipt, err := ledger.Claim(playerID, questID)
	if err != nil {
		t.Fatalf("Claim(%s, %s): %v", playerID, questID, err)
	}
	return receipt
}

func TestNewClaimLedgerStartsEmpty(t *testing.T) {
	cfg := testClaimConfig()
	ledger := impl.NewQuestRewardClaimLedger(cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.PendingClaims(); got != 0 {
		t.Fatalf("PendingClaims() = %d, want no pending claims", got)
	}
	if got := ledger.Tiers(); len(got) != 0 {
		t.Fatalf("Tiers() = %+v, want no tiers", got)
	}
	if got := ledger.Quests(); len(got) != 0 {
		t.Fatalf("Quests() = %+v, want no quests", got)
	}
	if _, ok := ledger.Tier("tier-a"); ok {
		t.Fatal("Tier reported a tier that was never registered")
	}
	if _, ok := ledger.Quest("quest-a"); ok {
		t.Fatal("Quest reported a quest that was never registered")
	}
	if _, ok := ledger.Completion("alice", "quest-a"); ok {
		t.Fatal("Completion reported progress that was never recorded")
	}
	if _, ok := ledger.LookupClaim("alice", "quest-a"); ok {
		t.Fatal("LookupClaim reported a claim that was never made")
	}
	if got := ledger.ClaimsInTier("tier-a"); got != 0 {
		t.Fatalf("ClaimsInTier(tier-a) = %d, want 0", got)
	}
	if got := ledger.TierPaid("tier-a"); got != 0 {
		t.Fatalf("TierPaid(tier-a) = %d, want 0", got)
	}
	if got := ledger.TierRemaining("tier-a"); got != 0 {
		t.Fatalf("TierRemaining(tier-a) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Tiers != 0 || stats.Quests != 0 || stats.Players != 0 || stats.Claims != 0 || stats.Paid != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	defineTier(t, ledger, "tier-a", 100, 0, 5)
	tier, ok := ledger.Tier("tier-a")
	if !ok || tier.Base != 100 || tier.BonusPct != 0 || tier.MaxClaims != 5 {
		t.Fatalf("Tier(tier-a) = %+v/%v, want base 100 and quota 5", tier, ok)
	}
	defineQuest(t, ledger, "quest-a", "tier-a", 2)
	quest, ok := ledger.Quest("quest-a")
	if !ok || quest.TierID != "tier-a" || quest.Target != 2 {
		t.Fatalf("Quest(quest-a) = %+v/%v, want tier-a with target 2", quest, ok)
	}
	completion := recordCompletion(t, ledger, "alice", "quest-a")
	if completion.Count != 1 || completion.Target != 2 || completion.Claimed || completion.Revision != 1 || completion.Cycle != 0 {
		t.Fatalf("RecordCompletion = %+v, want one step at revision 1", completion)
	}
	if got := ledger.PendingClaims(); got != 0 {
		t.Fatalf("PendingClaims() = %d, want the unfinished quest not pending", got)
	}
	if stats := ledger.Stats(); stats.Tiers != 1 || stats.Quests != 1 || stats.Players != 1 || stats.Completions != 1 {
		t.Fatalf("Stats() = %+v, want one tier, one quest and one completion", stats)
	}
}

func TestConfigureBoundsTierAndQuestGrowth(t *testing.T) {
	cfg := testClaimConfig()
	cfg.MaxTiers = 1
	cfg.MaxQuests = 1
	ledger := impl.NewQuestRewardClaimLedger(cfg)
	wider := cfg
	wider.MaxTiers = 2
	wider.MaxQuests = 2
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	defineTier(t, ledger, "tier-a", 10, 0, 5)
	defineTier(t, ledger, "tier-b", 20, 0, 5)
	if err := ledger.DefineTier(impl.RewardTier{TierID: "tier-c", Base: 30, MaxClaims: 5}); !errors.Is(err, impl.ErrTierLimit) {
		t.Fatalf("DefineTier beyond the widened tier bound = %v, want ErrTierLimit", err)
	}
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	defineQuest(t, ledger, "quest-b", "tier-b", 1)
	if err := ledger.DefineQuest(impl.QuestDef{QuestID: "quest-c", TierID: "tier-a", Target: 1}); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("DefineQuest beyond the widened quest bound = %v, want ErrQuestLimit", err)
	}
	narrowed := wider
	narrowed.MaxTiers = 1
	narrowed.MaxQuests = 1
	if err := ledger.Configure(narrowed); err != nil {
		t.Fatalf("Configure(narrowed): %v", err)
	}
	if got := ledger.Config(); got != narrowed {
		t.Fatalf("Config() = %+v, want %+v", got, narrowed)
	}
	if _, ok := ledger.Tier("tier-b"); !ok {
		t.Fatal("narrowing the tier bound dropped an existing tier")
	}
	if _, ok := ledger.Quest("quest-b"); !ok {
		t.Fatal("narrowing the quest bound dropped an existing quest")
	}
	if err := ledger.DefineTier(impl.RewardTier{TierID: "tier-c", Base: 30, MaxClaims: 5}); !errors.Is(err, impl.ErrTierLimit) {
		t.Fatalf("DefineTier after narrowing = %v, want ErrTierLimit", err)
	}
	if err := ledger.DefineQuest(impl.QuestDef{QuestID: "quest-c", TierID: "tier-a", Target: 1}); !errors.Is(err, impl.ErrQuestLimit) {
		t.Fatalf("DefineQuest after narrowing = %v, want ErrQuestLimit", err)
	}
	if err := ledger.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with empty bounds = %v, want ErrInvalidArgument", err)
	}
	if got := ledger.Config(); got != narrowed {
		t.Fatalf("Config() after a rejected Configure = %+v, want %+v", got, narrowed)
	}
	stats := ledger.Stats()
	if stats.Tiers != 2 || stats.Quests != 2 {
		t.Fatalf("Stats() = %+v, want two tiers and two quests", stats)
	}
}

func TestDefineTierAndQuestRejectInvalidInput(t *testing.T) {
	ledger := newClaimLedger(t)
	tierCases := []struct {
		name string
		err  error
		want error
	}{
		{"empty tier", ledger.DefineTier(impl.RewardTier{TierID: "", Base: 10, MaxClaims: 5}), impl.ErrInvalidArgument},
		{"negative base", ledger.DefineTier(impl.RewardTier{TierID: "tier-x", Base: -1, MaxClaims: 5}), impl.ErrInvalidArgument},
		{"bonus above ceiling", ledger.DefineTier(impl.RewardTier{TierID: "tier-x", Base: 10, BonusPct: 201, MaxClaims: 5}), impl.ErrInvalidArgument},
		{"zero quota", ledger.DefineTier(impl.RewardTier{TierID: "tier-x", Base: 10, MaxClaims: 0}), impl.ErrInvalidArgument},
	}
	for _, testCase := range tierCases {
		if !errors.Is(testCase.err, testCase.want) {
			t.Fatalf("%s = %v, want %v", testCase.name, testCase.err, testCase.want)
		}
	}
	defineTier(t, ledger, "tier-a", 100, 0, 10)
	if err := ledger.DefineTier(impl.RewardTier{TierID: "tier-a", Base: 100, MaxClaims: 10}); !errors.Is(err, impl.ErrTierExists) {
		t.Fatalf("duplicate DefineTier = %v, want ErrTierExists", err)
	}
	questCases := []struct {
		name string
		err  error
		want error
	}{
		{"empty quest", ledger.DefineQuest(impl.QuestDef{QuestID: "", TierID: "tier-a", Target: 1}), impl.ErrInvalidArgument},
		{"zero target", ledger.DefineQuest(impl.QuestDef{QuestID: "quest-x", TierID: "tier-a", Target: 0}), impl.ErrInvalidArgument},
		{"target above ceiling", ledger.DefineQuest(impl.QuestDef{QuestID: "quest-x", TierID: "tier-a", Target: 6}), impl.ErrInvalidArgument},
		{"unknown tier", ledger.DefineQuest(impl.QuestDef{QuestID: "quest-x", TierID: "tier-z", Target: 1}), impl.ErrTierUndefined},
	}
	for _, testCase := range questCases {
		if !errors.Is(testCase.err, testCase.want) {
			t.Fatalf("%s = %v, want %v", testCase.name, testCase.err, testCase.want)
		}
	}
	defineQuest(t, ledger, "quest-a", "tier-a", 2)
	if err := ledger.DefineQuest(impl.QuestDef{QuestID: "quest-a", TierID: "tier-a", Target: 2}); !errors.Is(err, impl.ErrQuestExists) {
		t.Fatalf("duplicate DefineQuest = %v, want ErrQuestExists", err)
	}
	stats := ledger.Stats()
	if stats.Tiers != 1 || stats.Quests != 1 || stats.Rejected != 10 {
		t.Fatalf("Stats() = %+v, want one tier, one quest and ten rejections", stats)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want definition rejections to leave generation unchanged", got)
	}
}

func TestRecordCompletionAdvancesTowardTarget(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-a", 100, 50, 10)
	defineQuest(t, ledger, "quest-a", "tier-a", 3)
	first := recordCompletion(t, ledger, "alice", "quest-a")
	if first.Count != 1 || first.Target != 3 || first.Revision != 1 || first.Cycle != 0 || first.Claimed || first.Expired {
		t.Fatalf("first RecordCompletion = %+v, want one of three steps at revision 1", first)
	}
	second := recordCompletion(t, ledger, "alice", "quest-a")
	if second.Count != 2 || second.Revision != 2 {
		t.Fatalf("second RecordCompletion = %+v, want two steps at revision 2", second)
	}
	third := recordCompletion(t, ledger, "alice", "quest-a")
	if third.Count != 3 || third.Revision != 3 || third.Claimed {
		t.Fatalf("third RecordCompletion = %+v, want the target reached at revision 3", third)
	}
	if got := ledger.PendingClaims(); got != 1 {
		t.Fatalf("PendingClaims() = %d, want 1", got)
	}
	if _, err := ledger.RecordCompletion("alice", "quest-a"); !errors.Is(err, impl.ErrAlreadyComplete) {
		t.Fatalf("RecordCompletion past the target = %v, want ErrAlreadyComplete", err)
	}
	stored, ok := ledger.Completion("alice", "quest-a")
	if !ok || stored.Count != 3 || stored.Revision != 3 || stored.Expired {
		t.Fatalf("Completion(alice, quest-a) = %+v/%v, want three steps at revision 3", stored, ok)
	}
	entries := ledger.PlayerCompletions("alice")
	if len(entries) != 1 || entries[0].QuestID != "quest-a" {
		t.Fatalf("PlayerCompletions(alice) = %+v, want quest-a only", entries)
	}
	bob := recordCompletion(t, ledger, "bob", "quest-a")
	if bob.Revision != 4 || bob.Count != 1 {
		t.Fatalf("RecordCompletion(bob) = %+v, want a separate record at revision 4", bob)
	}
	stats := ledger.Stats()
	if stats.Completions != 2 || stats.Players != 2 || stats.Pending != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two records, two players and one rejection", stats)
	}
}

func TestClaimPaysTierRewardOnce(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-a", 200, 25, 5)
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	recordCompletion(t, ledger, "alice", "quest-a")
	receipt := claimReward(t, ledger, "alice", "quest-a")
	if receipt.PlayerID != "alice" || receipt.QuestID != "quest-a" || receipt.TierID != "tier-a" {
		t.Fatalf("Claim = %+v, want alice, quest-a and tier-a", receipt)
	}
	if receipt.Amount != 250 || receipt.Revision != 2 || receipt.Sequence != 1 || receipt.Cycle != 0 {
		t.Fatalf("Claim = %+v, want 250 paid at revision 2 and sequence 1", receipt)
	}
	record, ok := ledger.LookupClaim("alice", "quest-a")
	if !ok || record.Amount != 250 || record.Sequence != 1 || record.TierID != "tier-a" {
		t.Fatalf("LookupClaim(alice, quest-a) = %+v/%v, want the 250 claim", record, ok)
	}
	stored, ok := ledger.Completion("alice", "quest-a")
	if !ok || !stored.Claimed || stored.Count != 1 {
		t.Fatalf("Completion after claim = %+v/%v, want a claimed record", stored, ok)
	}
	if _, err := ledger.Claim("alice", "quest-a"); !errors.Is(err, impl.ErrAlreadyClaimed) {
		t.Fatalf("repeated Claim = %v, want ErrAlreadyClaimed", err)
	}
	if got := ledger.PendingClaims(); got != 0 {
		t.Fatalf("PendingClaims() = %d, want 0 after the claim", got)
	}
	if got := ledger.ClaimsInTier("tier-a"); got != 1 {
		t.Fatalf("ClaimsInTier(tier-a) = %d, want 1", got)
	}
	if got := ledger.TierPaid("tier-a"); got != 250 {
		t.Fatalf("TierPaid(tier-a) = %d, want 250", got)
	}
	if got := ledger.TierRemaining("tier-a"); got != 4 {
		t.Fatalf("TierRemaining(tier-a) = %d, want 4", got)
	}
	stats := ledger.Stats()
	if stats.Claims != 1 || stats.Paid != 250 || stats.Rejected != 1 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want one claim worth 250", stats)
	}
}

func TestTierIndexGroupsQuestsAndRevenue(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-b", 50, 100, 5)
	defineTier(t, ledger, "tier-a", 100, 0, 5)
	defineQuest(t, ledger, "quest-b", "tier-a", 1)
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	defineQuest(t, ledger, "quest-c", "tier-b", 2)
	tiers := ledger.Tiers()
	if len(tiers) != 2 || tiers[0].TierID != "tier-a" || tiers[1].TierID != "tier-b" {
		t.Fatalf("Tiers() = %+v, want tier-a then tier-b", tiers)
	}
	quests := ledger.Quests()
	if len(quests) != 3 || quests[0].QuestID != "quest-a" || quests[1].QuestID != "quest-b" || quests[2].QuestID != "quest-c" {
		t.Fatalf("Quests() = %+v, want ascending identifiers", quests)
	}
	grouped := ledger.QuestsInTier("tier-a")
	if len(grouped) != 2 || grouped[0].QuestID != "quest-a" || grouped[1].QuestID != "quest-b" {
		t.Fatalf("QuestsInTier(tier-a) = %+v, want quest-a then quest-b", grouped)
	}
	if got := ledger.QuestsInTier("tier-z"); len(got) != 0 {
		t.Fatalf("QuestsInTier(tier-z) = %+v, want no quests", got)
	}
	recordCompletion(t, ledger, "alice", "quest-a")
	alice := claimReward(t, ledger, "alice", "quest-a")
	recordCompletion(t, ledger, "bob", "quest-c")
	recordCompletion(t, ledger, "bob", "quest-c")
	bob := claimReward(t, ledger, "bob", "quest-c")
	if alice.Sequence != 1 || bob.Sequence != 2 {
		t.Fatalf("claim sequences = %d/%d, want 1/2", alice.Sequence, bob.Sequence)
	}
	if got := ledger.ClaimsInTier("tier-a"); got != 1 {
		t.Fatalf("ClaimsInTier(tier-a) = %d, want 1", got)
	}
	if got := ledger.ClaimsInTier("tier-b"); got != 1 {
		t.Fatalf("ClaimsInTier(tier-b) = %d, want 1", got)
	}
	if got := ledger.TierPaid("tier-a"); got != 100 {
		t.Fatalf("TierPaid(tier-a) = %d, want 100", got)
	}
	if got := ledger.TierPaid("tier-b"); got != 100 {
		t.Fatalf("TierPaid(tier-b) = %d, want the doubled base of 100", got)
	}
	if got := ledger.TierRemaining("tier-a"); got != 4 {
		t.Fatalf("TierRemaining(tier-a) = %d, want 4", got)
	}
	if got := ledger.ClaimsInTier("tier-z"); got != 0 {
		t.Fatalf("ClaimsInTier(tier-z) = %d, want 0", got)
	}
	if got := ledger.TierRemaining("tier-z"); got != 0 {
		t.Fatalf("TierRemaining(tier-z) = %d, want 0", got)
	}
	history := ledger.PlayerClaims("bob")
	if len(history) != 1 || history[0].QuestID != "quest-c" || history[0].Amount != 100 {
		t.Fatalf("PlayerClaims(bob) = %+v, want the quest-c claim worth 100", history)
	}
	stats := ledger.Stats()
	if stats.Claims != 2 || stats.Paid != 200 || stats.Players != 2 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want two claims worth 200", stats)
	}
}

func TestTierQuotaRejectsExtraClaims(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-a", 10, 0, 2)
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	defineQuest(t, ledger, "quest-b", "tier-a", 1)
	defineQuest(t, ledger, "quest-c", "tier-a", 1)
	for _, entry := range []struct {
		playerID string
		questID  string
	}{{"alice", "quest-a"}, {"bob", "quest-b"}, {"carol", "quest-c"}} {
		recordCompletion(t, ledger, entry.playerID, entry.questID)
	}
	first := claimReward(t, ledger, "alice", "quest-a")
	second := claimReward(t, ledger, "bob", "quest-b")
	if first.Amount != 10 || second.Amount != 10 {
		t.Fatalf("claim amounts = %d/%d, want 10/10", first.Amount, second.Amount)
	}
	if _, err := ledger.Claim("carol", "quest-c"); !errors.Is(err, impl.ErrTierQuota) {
		t.Fatalf("Claim beyond the tier quota = %v, want ErrTierQuota", err)
	}
	if got := ledger.ClaimsInTier("tier-a"); got != 2 {
		t.Fatalf("ClaimsInTier(tier-a) = %d, want the quota of 2", got)
	}
	if got := ledger.TierPaid("tier-a"); got != 20 {
		t.Fatalf("TierPaid(tier-a) = %d, want 20", got)
	}
	if got := ledger.TierRemaining("tier-a"); got != 0 {
		t.Fatalf("TierRemaining(tier-a) = %d, want 0", got)
	}
	if got := ledger.PendingClaims(); got != 1 {
		t.Fatalf("PendingClaims() = %d, want carol still pending", got)
	}
	if _, err := ledger.SettleTier("tier-a"); !errors.Is(err, impl.ErrTierQuota) {
		t.Fatalf("SettleTier with an exhausted quota = %v, want ErrTierQuota", err)
	}
	defineQuest(t, ledger, "quest-d", "tier-a", 1)
	recordCompletion(t, ledger, "dave", "quest-d")
	if _, err := ledger.Claim("dave", "quest-d"); !errors.Is(err, impl.ErrTierQuota) {
		t.Fatalf("Claim after the quota closed = %v, want ErrTierQuota", err)
	}
	stats := ledger.Stats()
	if stats.Claims != 2 || stats.Paid != 20 || stats.Pending != 2 {
		t.Fatalf("Stats() = %+v, want two claims worth 20 with two blocked records pending", stats)
	}
}

func TestClaimRejectsUnknownAndIncomplete(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-a", 10, 0, 5)
	defineQuest(t, ledger, "quest-a", "tier-a", 2)
	if _, err := ledger.Claim("", "quest-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Claim with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Claim("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Claim with an empty quest = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Claim("alice", "quest-z"); !errors.Is(err, impl.ErrQuestUndefined) {
		t.Fatalf("Claim for an unknown quest = %v, want ErrQuestUndefined", err)
	}
	if _, err := ledger.Claim("alice", "quest-a"); !errors.Is(err, impl.ErrCompletionMissing) {
		t.Fatalf("Claim without a completion record = %v, want ErrCompletionMissing", err)
	}
	recordCompletion(t, ledger, "alice", "quest-a")
	if _, err := ledger.Claim("alice", "quest-a"); !errors.Is(err, impl.ErrNotComplete) {
		t.Fatalf("Claim before the target = %v, want ErrNotComplete", err)
	}
	if _, err := ledger.Claim("bob", "quest-a"); !errors.Is(err, impl.ErrCompletionMissing) {
		t.Fatalf("Claim for a player without a record = %v, want ErrCompletionMissing", err)
	}
	recordCompletion(t, ledger, "alice", "quest-a")
	if _, err := ledger.RecordCompletion("alice", "quest-a"); !errors.Is(err, impl.ErrAlreadyComplete) {
		t.Fatalf("RecordCompletion past the target = %v, want ErrAlreadyComplete", err)
	}
	stored, ok := ledger.Completion("alice", "quest-a")
	if !ok || stored.Count != 2 || stored.Claimed {
		t.Fatalf("Completion(alice, quest-a) = %+v/%v, want an unclaimed complete record", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Rejected != 7 || stats.Completions != 1 || stats.Pending != 1 || stats.Claims != 0 {
		t.Fatalf("Stats() = %+v, want seven rejections and one pending claim", stats)
	}
}

func TestSettleTierPaysWithinClaimBudget(t *testing.T) {
	cfg := testClaimConfig()
	cfg.ClaimBudget = 2
	cfg.MaxPlayers = 16
	ledger := impl.NewQuestRewardClaimLedger(cfg)
	defineTier(t, ledger, "tier-a", 50, 0, 10)
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	for i := 0; i < 5; i++ {
		recordCompletion(t, ledger, fmt.Sprintf("player-%02d", i), "quest-a")
	}
	first, err := ledger.SettleTier("tier-a")
	if err != nil {
		t.Fatalf("SettleTier: %v", err)
	}
	if first.TierID != "tier-a" || first.Paid != 2 || first.Amount != 100 || first.Retained != 3 || first.BudgetLeft != 0 {
		t.Fatalf("first SettleTier = %+v, want two paid, three retained and no budget left", first)
	}
	if first.Generation != 2 {
		t.Fatalf("first SettleTier generation = %d, want 2", first.Generation)
	}
	second, err := ledger.SettleTier("tier-a")
	if err != nil {
		t.Fatalf("SettleTier: %v", err)
	}
	if second.Paid != 2 || second.Amount != 100 || second.Retained != 1 || second.Generation != 3 {
		t.Fatalf("second SettleTier = %+v, want two paid and one retained at generation 3", second)
	}
	third, err := ledger.SettleTier("tier-a")
	if err != nil {
		t.Fatalf("SettleTier: %v", err)
	}
	if third.Paid != 1 || third.Amount != 50 || third.Retained != 0 || third.BudgetLeft != 1 || third.Generation != 4 {
		t.Fatalf("third SettleTier = %+v, want the last claim paid with one budget unit left", third)
	}
	fourth, err := ledger.SettleTier("tier-a")
	if err != nil {
		t.Fatalf("empty SettleTier: %v", err)
	}
	if fourth.Paid != 0 || fourth.Amount != 0 || fourth.Retained != 0 || fourth.BudgetLeft != 2 || fourth.Generation != 4 {
		t.Fatalf("empty SettleTier = %+v, want no change at generation 4", fourth)
	}
	if got := ledger.PendingClaims(); got != 0 {
		t.Fatalf("PendingClaims() = %d, want 0", got)
	}
	if got := ledger.ClaimsInTier("tier-a"); got != 5 {
		t.Fatalf("ClaimsInTier(tier-a) = %d, want 5", got)
	}
	if got := ledger.TierRemaining("tier-a"); got != 5 {
		t.Fatalf("TierRemaining(tier-a) = %d, want 5", got)
	}
	stats := ledger.Stats()
	if stats.Claims != 5 || stats.Settled != 5 || stats.Paid != 250 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want five settled claims worth 250", stats)
	}
	if _, err := ledger.SettleTier("tier-z"); !errors.Is(err, impl.ErrTierUndefined) {
		t.Fatalf("SettleTier for an unknown tier = %v, want ErrTierUndefined", err)
	}
}

func TestReconcileExpiresStaleCompletionsWithinBudget(t *testing.T) {
	cfg := testClaimConfig()
	cfg.MaxPlayers = 100
	cfg.MaxCompletions = 64
	cfg.ClaimBudget = 16
	ledger := impl.NewQuestRewardClaimLedger(cfg)
	defineTier(t, ledger, "tier-a", 25, 0, 100)
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	for i := 0; i < 40; i++ {
		recordCompletion(t, ledger, fmt.Sprintf("player-%02d", i), "quest-a")
	}
	if got := ledger.PendingClaims(); got != 40 {
		t.Fatalf("PendingClaims() = %d, want 40", got)
	}
	if got := ledger.AdvanceCycle(); got != 1 {
		t.Fatalf("AdvanceCycle() = %d, want 1", got)
	}
	if got := ledger.Cycle(); got != 1 {
		t.Fatalf("Cycle() = %d, want 1", got)
	}
	empty, err := ledger.Reconcile(0)
	if err != nil {
		t.Fatalf("Reconcile(0): %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.Retained != 40 || empty.Generation != 1 {
		t.Fatalf("Reconcile(0) = %+v, want nothing expired at generation 1", empty)
	}
	total := 0
	rounds := 0
	for total < 40 && rounds < 6 {
		report, err := ledger.Reconcile(1)
		if err != nil {
			t.Fatalf("Reconcile round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ClaimBudget {
			t.Fatalf("Reconcile round %d examined %d records, want at most %d", rounds, report.Examined, cfg.ClaimBudget)
		}
		if report.Expired != report.Examined {
			t.Fatalf("Reconcile round %d = %+v, want every inspected record expired", rounds, report)
		}
		if report.BudgetLeft != cfg.ClaimBudget-report.Examined {
			t.Fatalf("Reconcile round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.ClaimBudget-report.Examined)
		}
		total += report.Expired
		rounds++
	}
	if total != 40 {
		t.Fatalf("expired %d records over %d passes, want all 40", total, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 records were expired in %d pass(es), want at least 3 bounded passes", rounds)
	}
	if got := ledger.PendingClaims(); got != 0 {
		t.Fatalf("PendingClaims() = %d, want 0 after expiry", got)
	}
	if _, err := ledger.Claim("player-00", "quest-a"); !errors.Is(err, impl.ErrCompletionExpired) {
		t.Fatalf("Claim on an expired record = %v, want ErrCompletionExpired", err)
	}
	if _, err := ledger.RecordCompletion("player-00", "quest-a"); !errors.Is(err, impl.ErrCompletionExpired) {
		t.Fatalf("RecordCompletion on an expired record = %v, want ErrCompletionExpired", err)
	}
	before := ledger.Generation()
	report, err := ledger.Reconcile(1)
	if err != nil {
		t.Fatalf("empty Reconcile: %v", err)
	}
	if report.Examined != 0 || report.Expired != 0 || report.Retained != 0 || report.Generation != before {
		t.Fatalf("empty Reconcile = %+v, want no change at generation %d", report, before)
	}
	stats := ledger.Stats()
	if stats.Expired != 40 || stats.Completions != 40 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want 40 expired records still live until compaction", stats)
	}
}

func TestCompactRemovesExpiredCompletions(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-a", 40, 0, 10)
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	defineQuest(t, ledger, "quest-b", "tier-a", 1)
	recordCompletion(t, ledger, "alice", "quest-a")
	alice := claimReward(t, ledger, "alice", "quest-a")
	if alice.Amount != 40 {
		t.Fatalf("Claim amount = %d, want 40", alice.Amount)
	}
	recordCompletion(t, ledger, "bob", "quest-a")
	recordCompletion(t, ledger, "carol", "quest-b")
	ledger.AdvanceCycle()
	expired, err := ledger.Reconcile(1)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if expired.Expired != 2 || expired.Retained != 0 || expired.Generation != 2 {
		t.Fatalf("Reconcile = %+v, want Bob and Carol expired at generation 2", expired)
	}
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.EntriesBefore != 3 || report.EntriesAfter != 1 || report.Dropped != 2 {
		t.Fatalf("Compact = %+v, want two expired records removed", report)
	}
	if report.PlayersBefore != 3 || report.PlayersAfter != 1 || report.Generation != 3 {
		t.Fatalf("Compact = %+v, want one player left at generation 3", report)
	}
	if _, ok := ledger.Completion("bob", "quest-a"); ok {
		t.Fatal("Completion(bob, quest-a) survived compaction")
	}
	if _, ok := ledger.Completion("carol", "quest-b"); ok {
		t.Fatal("Completion(carol, quest-b) survived compaction")
	}
	stored, ok := ledger.Completion("alice", "quest-a")
	if !ok || !stored.Claimed {
		t.Fatalf("Completion(alice, quest-a) = %+v/%v, want the claimed record preserved", stored, ok)
	}
	if _, ok := ledger.LookupClaim("alice", "quest-a"); !ok {
		t.Fatal("compaction dropped a claim record")
	}
	if got := ledger.PlayerClaims("alice"); len(got) != 1 {
		t.Fatalf("PlayerClaims(alice) = %+v, want the claim to survive compaction", got)
	}
	again, err := ledger.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if again.EntriesBefore != 1 || again.EntriesAfter != 1 || again.Dropped != 0 || again.Generation != 3 {
		t.Fatalf("second Compact = %+v, want no change at generation 3", again)
	}
	defineQuest(t, ledger, "quest-c", "tier-a", 1)
	recordCompletion(t, ledger, "dave", "quest-c")
	dave := claimReward(t, ledger, "dave", "quest-c")
	if dave.Amount != 40 || dave.Sequence != 2 || dave.Revision != 5 {
		t.Fatalf("Claim after compaction = %+v, want 40 at sequence 2 and revision 5", dave)
	}
	stats := ledger.Stats()
	if stats.Claims != 2 || stats.Paid != 80 || stats.Expired != 2 || stats.Completions != 2 || stats.Players != 2 {
		t.Fatalf("Stats() = %+v, want the expired records gone and the claims kept", stats)
	}
}

func TestSnapshotRoundTripKeepsLedger(t *testing.T) {
	cfg := testClaimConfig()
	ledger := impl.NewQuestRewardClaimLedger(cfg)
	defineTier(t, ledger, "tier-a", 100, 10, 10)
	defineTier(t, ledger, "tier-b", 50, 0, 10)
	defineQuest(t, ledger, "quest-a", "tier-a", 2)
	defineQuest(t, ledger, "quest-b", "tier-b", 1)
	recordCompletion(t, ledger, "alice", "quest-a")
	recordCompletion(t, ledger, "alice", "quest-a")
	first := claimReward(t, ledger, "alice", "quest-a")
	if first.Amount != 110 || first.Revision != 3 || first.Sequence != 1 {
		t.Fatalf("first claim = %+v, want 110 at revision 3 and sequence 1", first)
	}
	recordCompletion(t, ledger, "bob", "quest-b")
	ledger.AdvanceCycle()
	recordCompletion(t, ledger, "carol", "quest-b")
	if got := ledger.PendingClaims(); got != 2 {
		t.Fatalf("PendingClaims() = %d, want Bob and Carol", got)
	}
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewQuestRewardClaimLedger(impl.Config{
		MaxTiers:       2,
		MaxQuests:      2,
		MaxPlayers:     100,
		MaxCompletions: 8,
		MaxTarget:      3,
		ClaimBudget:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Cycle(); got != 1 {
		t.Fatalf("Cycle() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.PendingClaims(); got != 2 {
		t.Fatalf("PendingClaims() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Completion("alice", "quest-a")
	if !ok || !stored.Claimed || stored.Count != 2 || stored.Revision != 3 {
		t.Fatalf("Completion(alice, quest-a) after restore = %+v/%v, want the claimed record", stored, ok)
	}
	history := fresh.PlayerClaims("alice")
	if len(history) != 1 || history[0].Amount != 110 || history[0].Sequence != 1 {
		t.Fatalf("PlayerClaims(alice) after restore = %+v, want the 110 claim", history)
	}
	second := claimReward(t, fresh, "bob", "quest-b")
	if second.Amount != 50 || second.Revision != 6 || second.Sequence != 2 || second.Cycle != 1 {
		t.Fatalf("Claim after restore = %+v, want 50 at revision 6 and sequence 2", second)
	}
	recordCompletion(t, fresh, "dave", "quest-a")
	recordCompletion(t, fresh, "dave", "quest-a")
	third := claimReward(t, fresh, "dave", "quest-a")
	if third.Amount != 110 || third.Revision != 9 || third.Sequence != 3 {
		t.Fatalf("third claim = %+v, want 110 at revision 9 and sequence 3", third)
	}
	settled, err := fresh.SettleTier("tier-b")
	if err != nil {
		t.Fatalf("SettleTier after restore: %v", err)
	}
	if settled.Paid != 1 || settled.Amount != 50 || settled.Retained != 0 || settled.Generation != 2 {
		t.Fatalf("SettleTier after restore = %+v, want Carol paid at generation 2", settled)
	}
	stats := fresh.Stats()
	if stats.Claims != 4 || stats.Paid != 320 || stats.Pending != 0 || stats.Players != 4 {
		t.Fatalf("Stats() after restore = %+v, want four claims worth 320", stats)
	}
	if got := fresh.TierRemaining("tier-a"); got != 8 {
		t.Fatalf("TierRemaining(tier-a) after restore = %d, want 8", got)
	}
}

func TestSnapshotRejectsMalformedPayload(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-a", 30, 0, 5)
	defineQuest(t, ledger, "quest-a", "tier-a", 2)
	recordCompletion(t, ledger, "alice", "quest-a")
	good, err := ledger.Snapshot()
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
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := ledger.Completion("alice", "quest-a")
		if !ok || stored.Count != 1 || stored.Claimed {
			t.Fatalf("Completion after rejected payload %d = %+v/%v, want one unclaimed step", i, stored, ok)
		}
		if got := ledger.PendingClaims(); got != 0 {
			t.Fatalf("PendingClaims() after rejected payload %d = %d, want 0", i, got)
		}
	}
	stats := ledger.Stats()
	if stats.Completions != 1 || stats.Claims != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live record untouched", stats)
	}
	done := recordCompletion(t, ledger, "alice", "quest-a")
	if done.Count != 2 || done.Revision != 2 {
		t.Fatalf("RecordCompletion after rejected payloads = %+v, want the second step at revision 2", done)
	}
	receipt := claimReward(t, ledger, "alice", "quest-a")
	if receipt.Amount != 30 || receipt.Revision != 3 {
		t.Fatalf("Claim after rejected payloads = %+v, want 30 at revision 3", receipt)
	}
}

func TestPlayerViewsStayOrdered(t *testing.T) {
	ledger := newClaimLedger(t)
	defineTier(t, ledger, "tier-a", 70, 0, 10)
	defineQuest(t, ledger, "quest-c", "tier-a", 1)
	defineQuest(t, ledger, "quest-a", "tier-a", 1)
	defineQuest(t, ledger, "quest-b", "tier-a", 1)
	recordCompletion(t, ledger, "alice", "quest-b")
	recordCompletion(t, ledger, "alice", "quest-a")
	entries := ledger.PlayerCompletions("alice")
	if len(entries) != 2 || entries[0].QuestID != "quest-a" || entries[1].QuestID != "quest-b" {
		t.Fatalf("PlayerCompletions(alice) = %+v, want quest-a then quest-b", entries)
	}
	if entries[0].Revision != 2 || entries[1].Revision != 1 {
		t.Fatalf("completion revisions = %d/%d, want 2/1", entries[0].Revision, entries[1].Revision)
	}
	first := claimReward(t, ledger, "alice", "quest-b")
	second := claimReward(t, ledger, "alice", "quest-a")
	if first.Sequence != 1 || second.Sequence != 2 || first.Revision != 3 || second.Revision != 4 {
		t.Fatalf("claims = %d/%d at revisions %d/%d, want sequence 1/2 at revisions 3/4", first.Sequence, second.Sequence, first.Revision, second.Revision)
	}
	history := ledger.PlayerClaims("alice")
	if len(history) != 2 || history[0].QuestID != "quest-b" || history[1].QuestID != "quest-a" {
		t.Fatalf("PlayerClaims(alice) = %+v, want claim sequence order quest-b then quest-a", history)
	}
	if got := ledger.PlayerClaims("bob"); len(got) != 0 {
		t.Fatalf("PlayerClaims(bob) = %+v, want no claims", got)
	}
	if got := ledger.PlayerCompletions("bob"); len(got) != 0 {
		t.Fatalf("PlayerCompletions(bob) = %+v, want no completions", got)
	}
	grouped := ledger.QuestsInTier("tier-a")
	if len(grouped) != 3 || grouped[0].QuestID != "quest-a" || grouped[1].QuestID != "quest-b" || grouped[2].QuestID != "quest-c" {
		t.Fatalf("QuestsInTier(tier-a) = %+v, want ascending identifiers", grouped)
	}
	stats := ledger.Stats()
	if stats.Claims != 2 || stats.Paid != 140 || stats.Completions != 2 {
		t.Fatalf("Stats() = %+v, want two claims worth 140", stats)
	}
}

func TestParallelPlayersClaimSeparateQuests(t *testing.T) {
	cfg := testClaimConfig()
	cfg.MaxTiers = 8
	cfg.MaxQuests = 8
	cfg.MaxPlayers = 16
	ledger := impl.NewQuestRewardClaimLedger(cfg)
	const workers = 6
	receipts := make([]impl.ClaimReceipt, workers)
	for i := 0; i < workers; i++ {
		defineTier(t, ledger, fmt.Sprintf("tier-%02d", i), 100, 0, 5)
		defineQuest(t, ledger, fmt.Sprintf("quest-%02d", i), fmt.Sprintf("tier-%02d", i), 1)
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%02d", index)
			questID := fmt.Sprintf("quest-%02d", index)
			if _, err := ledger.RecordCompletion(playerID, questID); err != nil {
				failures <- fmt.Errorf("RecordCompletion(%s): %w", playerID, err)
				return
			}
			receipt, err := ledger.Claim(playerID, questID)
			if err != nil {
				failures <- fmt.Errorf("Claim(%s): %w", playerID, err)
				return
			}
			receipts[index] = receipt
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel claim: %v", err)
	}
	sequences := make(map[uint64]bool, workers)
	for i := 0; i < workers; i++ {
		playerID := fmt.Sprintf("player-%02d", i)
		questID := fmt.Sprintf("quest-%02d", i)
		if receipts[i].Amount != 100 || receipts[i].PlayerID != playerID || receipts[i].QuestID != questID {
			t.Fatalf("receipt %d = %+v, want a 100 claim for %s", i, receipts[i], playerID)
		}
		if sequences[receipts[i].Sequence] {
			t.Fatalf("claim sequence %d was handed out twice", receipts[i].Sequence)
		}
		sequences[receipts[i].Sequence] = true
		if record, ok := ledger.LookupClaim(playerID, questID); !ok || record.Amount != 100 {
			t.Fatalf("LookupClaim(%s) = %+v/%v, want the 100 claim", playerID, record, ok)
		}
		if got := ledger.ClaimsInTier(fmt.Sprintf("tier-%02d", i)); got != 1 {
			t.Fatalf("ClaimsInTier(tier-%02d) = %d, want 1", i, got)
		}
	}
	stats := ledger.Stats()
	if stats.Players != workers || stats.Claims != workers || stats.Paid != 600 || stats.Rejected != 0 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want six independent claims worth 600", stats)
	}
}
