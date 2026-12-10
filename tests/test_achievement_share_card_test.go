package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-achievement-share-card"
)

func shareCardTestConfig() impl.Config {
	return impl.Config{
		MaxPlayers:      12,
		MaxAchievements: 6,
		MaxUnlocks:      10,
		MaxCards:        10,
		ExpireBudget:    3,
		CompactBudget:   2,
	}
}

func newShareCardLedger(t *testing.T) *impl.AchievementShareCard {
	t.Helper()
	return impl.NewAchievementShareCard(shareCardTestConfig())
}

func mustRegisterPlayer(t *testing.T, c *impl.AchievementShareCard, playerID string) impl.Player {
	t.Helper()
	player, err := c.RegisterPlayer(playerID)
	if err != nil {
		t.Fatalf("RegisterPlayer(%s): %v", playerID, err)
	}
	return player
}

func mustRegisterAchievement(t *testing.T, c *impl.AchievementShareCard, achievementID, name string, reward int64) impl.AchievementDef {
	t.Helper()
	def, err := c.RegisterAchievement(impl.AchievementDef{AchievementID: achievementID, Name: name, Reward: reward})
	if err != nil {
		t.Fatalf("RegisterAchievement(%s): %v", achievementID, err)
	}
	return def
}

func mustUnlock(t *testing.T, c *impl.AchievementShareCard, playerID, achievementID string) impl.Unlock {
	t.Helper()
	unlock, err := c.Unlock(playerID, achievementID)
	if err != nil {
		t.Fatalf("Unlock(%s, %s): %v", playerID, achievementID, err)
	}
	return unlock
}

func mustCreateCard(t *testing.T, c *impl.AchievementShareCard, cardID, playerID, achievementID string) impl.ShareCard {
	t.Helper()
	card, err := c.CreateCard(cardID, playerID, achievementID)
	if err != nil {
		t.Fatalf("CreateCard(%s): %v", cardID, err)
	}
	return card
}

func mustClaimCard(t *testing.T, c *impl.AchievementShareCard, cardID, claimerID string) impl.ClaimRecord {
	t.Helper()
	record, err := c.Claim(cardID, claimerID)
	if err != nil {
		t.Fatalf("Claim(%s, %s): %v", cardID, claimerID, err)
	}
	return record
}

func TestNewShareCardReportsEmptyState(t *testing.T) {
	c := newShareCardLedger(t)
	if got := c.Config(); got != shareCardTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, shareCardTestConfig())
	}
	if got := c.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := c.Sequence(); got != 0 {
		t.Fatalf("Sequence() = %d, want 0", got)
	}
	if got := c.Players(); len(got) != 0 {
		t.Fatalf("Players() = %+v, want no players", got)
	}
	if _, ok := c.Player("alice"); ok {
		t.Fatal("Player reported a registration that was never made")
	}
	if got := c.Achievements(); len(got) != 0 {
		t.Fatalf("Achievements() = %+v, want no definitions", got)
	}
	if _, ok := c.Achievement("ach-1"); ok {
		t.Fatal("Achievement reported a definition that was never added")
	}
	if got := c.Unlocked("alice"); len(got) != 0 {
		t.Fatalf("Unlocked(alice) = %+v, want no unlocks", got)
	}
	if c.IsUnlocked("alice", "ach-1") {
		t.Fatal("IsUnlocked reported an achievement that was never unlocked")
	}
	if got := c.UnlockCount("alice"); got != 0 {
		t.Fatalf("UnlockCount(alice) = %d, want 0", got)
	}
	if _, ok := c.Card("card-1"); ok {
		t.Fatal("Card reported a card that was never created")
	}
	if got := c.CardsOf("alice"); len(got) != 0 {
		t.Fatalf("CardsOf(alice) = %+v, want no cards", got)
	}
	if _, ok := c.PlayerCard("alice", "ach-1"); ok {
		t.Fatal("PlayerCard reported a card that was never created")
	}
	if _, ok := c.ClaimOf("card-1"); ok {
		t.Fatal("ClaimOf reported a claim that was never made")
	}
	if got := c.ClaimsOf("bob"); len(got) != 0 {
		t.Fatalf("ClaimsOf(bob) = %+v, want no claims", got)
	}
	if got := c.CardClaimCount("alice"); got != 0 {
		t.Fatalf("CardClaimCount(alice) = %d, want 0", got)
	}
	if got := c.ClaimedByCount("bob"); got != 0 {
		t.Fatalf("ClaimedByCount(bob) = %d, want 0", got)
	}
	if got := c.ActiveCards("alice"); got != 0 {
		t.Fatalf("ActiveCards(alice) = %d, want 0", got)
	}
	stats := c.Stats()
	if stats.Players != 0 || stats.Achievements != 0 || stats.Unlocks != 0 || stats.Cards != 0 || stats.ClaimsTotal != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Generation != 1 || stats.Sequence != 0 {
		t.Fatalf("Stats() = %+v, want generation 1 at sequence 0", stats)
	}
	player := mustRegisterPlayer(t, c, "alice")
	if player.PlayerID != "alice" || player.Sequence != 1 {
		t.Fatalf("first player = %+v, want alice at sequence 1", player)
	}
	if player.Unlocks != 0 || player.Cards != 0 || player.Claimed != 0 || player.OwnClaimed != 0 {
		t.Fatalf("first player = %+v, want empty counters", player)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	c := newShareCardLedger(t)
	base := c.Config()
	invalid := []impl.Config{
		{MaxPlayers: 0, MaxAchievements: 6, MaxUnlocks: 10, MaxCards: 10, ExpireBudget: 3, CompactBudget: 2},
		{MaxPlayers: 12, MaxAchievements: 0, MaxUnlocks: 10, MaxCards: 10, ExpireBudget: 3, CompactBudget: 2},
		{MaxPlayers: 12, MaxAchievements: 6, MaxUnlocks: 0, MaxCards: 10, ExpireBudget: 3, CompactBudget: 2},
		{MaxPlayers: 12, MaxAchievements: 6, MaxUnlocks: 10, MaxCards: 0, ExpireBudget: 3, CompactBudget: 2},
		{MaxPlayers: 12, MaxAchievements: 6, MaxUnlocks: 10, MaxCards: 10, ExpireBudget: 0, CompactBudget: 2},
		{MaxPlayers: 12, MaxAchievements: 6, MaxUnlocks: 10, MaxCards: 10, ExpireBudget: 3, CompactBudget: 0},
		{MaxPlayers: 12, MaxAchievements: 6, MaxUnlocks: 10, MaxCards: -1, ExpireBudget: 3, CompactBudget: 2},
	}
	for i, cfg := range invalid {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := c.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := c.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
}

func TestConfigureAppliesBoundsAndKeepsState(t *testing.T) {
	c := newShareCardLedger(t)
	mustRegisterPlayer(t, c, "owner")
	mustRegisterPlayer(t, c, "claimer")
	mustRegisterAchievement(t, c, "ach-1", "First", 50)
	mustUnlock(t, c, "owner", "ach-1")
	mustCreateCard(t, c, "card-1", "owner", "ach-1")
	mustClaimCard(t, c, "card-1", "claimer")
	tight := impl.Config{
		MaxPlayers:      2,
		MaxAchievements: 1,
		MaxUnlocks:      1,
		MaxCards:        1,
		ExpireBudget:    1,
		CompactBudget:   1,
	}
	if err := c.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := c.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	if _, ok := c.Player("owner"); !ok {
		t.Fatal("Player(owner) disappeared after reconfiguration")
	}
	if _, ok := c.Achievement("ach-1"); !ok {
		t.Fatal("Achievement(ach-1) disappeared after reconfiguration")
	}
	if card, ok := c.Card("card-1"); !ok || card.State != impl.CardClaimed {
		t.Fatalf("Card(card-1) = %+v/%v, want the claimed card", card, ok)
	}
	if _, ok := c.ClaimOf("card-1"); !ok {
		t.Fatal("ClaimOf(card-1) disappeared after reconfiguration")
	}
	if _, err := c.RegisterPlayer("third"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("RegisterPlayer past the player budget = %v, want ErrPlayerLimit", err)
	}
	if _, err := c.RegisterAchievement(impl.AchievementDef{AchievementID: "ach-2", Name: "Second", Reward: 10}); !errors.Is(err, impl.ErrAchievementLimit) {
		t.Fatalf("RegisterAchievement past the achievement budget = %v, want ErrAchievementLimit", err)
	}
	if _, err := c.Unlock("claimer", "ach-1"); !errors.Is(err, impl.ErrUnlockLimit) {
		t.Fatalf("Unlock past the unlock budget = %v, want ErrUnlockLimit", err)
	}
}

func TestRegisterPlayerAndAchievement(t *testing.T) {
	c := newShareCardLedger(t)
	first := mustRegisterPlayer(t, c, "alice")
	second := mustRegisterPlayer(t, c, "bob")
	if first.Sequence != 1 || second.Sequence != 2 {
		t.Fatalf("player sequences = %d/%d, want 1/2", first.Sequence, second.Sequence)
	}
	players := c.Players()
	if len(players) != 2 || players[0].PlayerID != "alice" || players[1].PlayerID != "bob" {
		t.Fatalf("Players() = %+v, want alice then bob", players)
	}
	achievement := mustRegisterAchievement(t, c, "ach-1", "First Steps", 50)
	if achievement.AchievementID != "ach-1" || achievement.Name != "First Steps" || achievement.Reward != 50 {
		t.Fatalf("first achievement = %+v, want ach-1 worth 50", achievement)
	}
	if achievement.Sequence != 3 {
		t.Fatalf("first achievement sequence = %d, want 3", achievement.Sequence)
	}
	secondAchievement := mustRegisterAchievement(t, c, "ach-2", "Collector", 20)
	if secondAchievement.Sequence != 4 {
		t.Fatalf("second achievement sequence = %d, want 4", secondAchievement.Sequence)
	}
	if got := c.Achievements(); len(got) != 2 || got[0].AchievementID != "ach-1" || got[1].AchievementID != "ach-2" {
		t.Fatalf("Achievements() = %+v, want ach-1 then ach-2", got)
	}
	if stored, ok := c.Achievement("ach-2"); !ok || stored.Reward != 20 {
		t.Fatalf("Achievement(ach-2) = %+v/%v, want the definition", stored, ok)
	}
	if _, ok := c.Player("alice"); !ok {
		t.Fatal("Player(alice) was not registered")
	}
	if _, err := c.RegisterPlayer("alice"); !errors.Is(err, impl.ErrPlayerExists) {
		t.Fatalf("duplicate RegisterPlayer = %v, want ErrPlayerExists", err)
	}
	if _, err := c.RegisterAchievement(impl.AchievementDef{AchievementID: "ach-1", Name: "Again", Reward: 1}); !errors.Is(err, impl.ErrAchievementExists) {
		t.Fatalf("duplicate RegisterAchievement = %v, want ErrAchievementExists", err)
	}
}

func TestRegistrationsRejectInvalidAndLimits(t *testing.T) {
	c := newShareCardLedger(t)
	if _, err := c.RegisterPlayer(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterPlayer with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	invalid := []impl.AchievementDef{
		{AchievementID: "", Name: "Empty ID", Reward: 10},
		{AchievementID: "ach-1", Name: "", Reward: 10},
		{AchievementID: "ach-1", Name: "Zero", Reward: 0},
		{AchievementID: "ach-1", Name: "Negative", Reward: -5},
	}
	for i, def := range invalid {
		if _, err := c.RegisterAchievement(def); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterAchievement(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	cfg := impl.Config{
		MaxPlayers:      2,
		MaxAchievements: 1,
		MaxUnlocks:      2,
		MaxCards:        2,
		ExpireBudget:    1,
		CompactBudget:   1,
	}
	tight := impl.NewAchievementShareCard(cfg)
	mustRegisterPlayer(t, tight, "p-1")
	mustRegisterPlayer(t, tight, "p-2")
	if _, err := tight.RegisterPlayer("p-3"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("RegisterPlayer past the player budget = %v, want ErrPlayerLimit", err)
	}
	mustRegisterAchievement(t, tight, "ach-1", "One", 10)
	if _, err := tight.RegisterAchievement(impl.AchievementDef{AchievementID: "ach-2", Name: "Two", Reward: 20}); !errors.Is(err, impl.ErrAchievementLimit) {
		t.Fatalf("RegisterAchievement past the achievement budget = %v, want ErrAchievementLimit", err)
	}
	if got := tight.Stats().Players; got != 2 {
		t.Fatalf("Players = %d, want 2", got)
	}
	if got := tight.Stats().Achievements; got != 1 {
		t.Fatalf("Achievements = %d, want 1", got)
	}
}

func TestUnlockRequiresKnownPlayerAndAchievement(t *testing.T) {
	c := newShareCardLedger(t)
	mustRegisterPlayer(t, c, "alice")
	mustRegisterAchievement(t, c, "ach-1", "First", 10)
	mustRegisterAchievement(t, c, "ach-2", "Second", 20)
	unlock := mustUnlock(t, c, "alice", "ach-1")
	if unlock.PlayerID != "alice" || unlock.AchievementID != "ach-1" || unlock.Sequence != 4 {
		t.Fatalf("Unlock(alice, ach-1) = %+v, want the first unlock at sequence 4", unlock)
	}
	if unlocked := c.Unlocked("alice"); len(unlocked) != 1 || unlocked[0].AchievementID != "ach-1" {
		t.Fatalf("Unlocked(alice) = %+v, want ach-1", unlocked)
	}
	if !c.IsUnlocked("alice", "ach-1") {
		t.Fatal("IsUnlocked(alice, ach-1) = false, want true")
	}
	if got := c.UnlockCount("alice"); got != 1 {
		t.Fatalf("UnlockCount(alice) = %d, want 1", got)
	}
	if player, ok := c.Player("alice"); !ok || player.Unlocks != 1 {
		t.Fatalf("Player(alice) = %+v/%v, want one unlock", player, ok)
	}
	if _, err := c.Unlock("ghost", "ach-1"); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("Unlock for an unknown player = %v, want ErrPlayerMissing", err)
	}
	if _, err := c.Unlock("alice", "ach-ghost"); !errors.Is(err, impl.ErrAchievementMissing) {
		t.Fatalf("Unlock of an unknown achievement = %v, want ErrAchievementMissing", err)
	}
	if _, err := c.Unlock("", "ach-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unlock with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Unlock("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unlock with an empty achievement = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Unlock("alice", "ach-1"); !errors.Is(err, impl.ErrUnlockExists) {
		t.Fatalf("repeated Unlock = %v, want ErrUnlockExists", err)
	}
	mustUnlock(t, c, "alice", "ach-2")
	if got := c.UnlockCount("alice"); got != 2 {
		t.Fatalf("UnlockCount(alice) = %d, want 2", got)
	}
}

func TestCreateCardRequiresUnlockedAchievement(t *testing.T) {
	c := newShareCardLedger(t)
	mustRegisterPlayer(t, c, "alice")
	mustRegisterPlayer(t, c, "bob")
	mustRegisterAchievement(t, c, "ach-1", "First", 50)
	mustRegisterAchievement(t, c, "ach-2", "Second", 20)
	mustUnlock(t, c, "alice", "ach-1")
	card := mustCreateCard(t, c, "card-1", "alice", "ach-1")
	if card.CardID != "card-1" || card.PlayerID != "alice" || card.AchievementID != "ach-1" {
		t.Fatalf("CreateCard(card-1) = %+v, want alice sharing ach-1", card)
	}
	if card.State != impl.CardActive || card.Sequence != 6 || card.ClaimSequence != 0 {
		t.Fatalf("CreateCard(card-1) = %+v, want an active card at sequence 6", card)
	}
	if stored, ok := c.Card("card-1"); !ok || stored.State != impl.CardActive {
		t.Fatalf("Card(card-1) = %+v/%v, want the active card", stored, ok)
	}
	if got := c.CardsOf("alice"); len(got) != 1 || got[0].CardID != "card-1" {
		t.Fatalf("CardsOf(alice) = %+v, want card-1", got)
	}
	if got, ok := c.PlayerCard("alice", "ach-1"); !ok || got.CardID != "card-1" {
		t.Fatalf("PlayerCard(alice, ach-1) = %+v/%v, want card-1", got, ok)
	}
	if got := c.ActiveCards("alice"); got != 1 {
		t.Fatalf("ActiveCards(alice) = %d, want 1", got)
	}
	if player, ok := c.Player("alice"); !ok || player.Cards != 1 {
		t.Fatalf("Player(alice) = %+v/%v, want one card", player, ok)
	}
	if _, err := c.CreateCard("card-2", "alice", "ach-1"); !errors.Is(err, impl.ErrCardExists) {
		t.Fatalf("duplicate card for one unlock = %v, want ErrCardExists", err)
	}
	if _, err := c.CreateCard("card-2", "alice", "ach-2"); !errors.Is(err, impl.ErrUnlockMissing) {
		t.Fatalf("card for an achievement that was not unlocked = %v, want ErrUnlockMissing", err)
	}
	if _, err := c.CreateCard("card-2", "bob", "ach-1"); !errors.Is(err, impl.ErrUnlockMissing) {
		t.Fatalf("card for a player without the unlock = %v, want ErrUnlockMissing", err)
	}
	if _, err := c.CreateCard("", "alice", "ach-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateCard with an empty identifier = %v, want ErrInvalidArgument", err)
	}
}

func TestCreateCardRejectsInvalidAndLimits(t *testing.T) {
	cfg := impl.Config{
		MaxPlayers:      3,
		MaxAchievements: 2,
		MaxUnlocks:      3,
		MaxCards:        2,
		ExpireBudget:    1,
		CompactBudget:   1,
	}
	c := impl.NewAchievementShareCard(cfg)
	for _, playerID := range []string{"p-1", "p-2", "p-3"} {
		mustRegisterPlayer(t, c, playerID)
	}
	mustRegisterAchievement(t, c, "ach-1", "First", 10)
	for _, playerID := range []string{"p-1", "p-2", "p-3"} {
		mustUnlock(t, c, playerID, "ach-1")
	}
	if _, err := c.CreateCard("card-x", "ghost", "ach-1"); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("CreateCard for an unknown player = %v, want ErrPlayerMissing", err)
	}
	if _, err := c.CreateCard("card-x", "p-3", "ach-ghost"); !errors.Is(err, impl.ErrAchievementMissing) {
		t.Fatalf("CreateCard for an unknown achievement = %v, want ErrAchievementMissing", err)
	}
	mustCreateCard(t, c, "card-1", "p-1", "ach-1")
	mustCreateCard(t, c, "card-2", "p-2", "ach-1")
	if _, err := c.CreateCard("card-3", "p-3", "ach-1"); !errors.Is(err, impl.ErrCardLimit) {
		t.Fatalf("CreateCard past the card budget = %v, want ErrCardLimit", err)
	}
	if got := c.Stats().Cards; got != 2 {
		t.Fatalf("Cards = %d, want 2", got)
	}
}

func TestClaimMarksCardAndPaysOnce(t *testing.T) {
	c := newShareCardLedger(t)
	mustRegisterPlayer(t, c, "owner")
	mustRegisterPlayer(t, c, "claimer")
	mustRegisterAchievement(t, c, "ach-1", "First", 50)
	mustUnlock(t, c, "owner", "ach-1")
	mustCreateCard(t, c, "card-1", "owner", "ach-1")
	record := mustClaimCard(t, c, "card-1", "claimer")
	if record.CardID != "card-1" || record.PlayerID != "owner" || record.AchievementID != "ach-1" || record.ClaimerID != "claimer" {
		t.Fatalf("Claim(card-1) = %+v, want claimer paid from owner's card", record)
	}
	if record.Amount != 50 || record.Sequence != 6 {
		t.Fatalf("Claim(card-1) = %+v, want amount 50 at sequence 6", record)
	}
	card, ok := c.Card("card-1")
	if !ok || card.State != impl.CardClaimed || card.ClaimSequence != 6 {
		t.Fatalf("Card(card-1) = %+v/%v, want the claimed card", card, ok)
	}
	if stored, ok := c.ClaimOf("card-1"); !ok || stored.Amount != 50 || stored.ClaimerID != "claimer" {
		t.Fatalf("ClaimOf(card-1) = %+v/%v, want the claim", stored, ok)
	}
	if got := c.ClaimsOf("claimer"); len(got) != 1 || got[0].CardID != "card-1" {
		t.Fatalf("ClaimsOf(claimer) = %+v, want card-1", got)
	}
	if got := c.CardClaimCount("owner"); got != 1 {
		t.Fatalf("CardClaimCount(owner) = %d, want 1", got)
	}
	if got := c.ClaimedByCount("claimer"); got != 1 {
		t.Fatalf("ClaimedByCount(claimer) = %d, want 1", got)
	}
	if got := c.ActiveCards("owner"); got != 0 {
		t.Fatalf("ActiveCards(owner) = %d, want 0", got)
	}
	if claimer, ok := c.Player("claimer"); !ok || claimer.Claimed != 1 {
		t.Fatalf("Player(claimer) = %+v/%v, want one claim", claimer, ok)
	}
	if owner, ok := c.Player("owner"); !ok || owner.OwnClaimed != 1 {
		t.Fatalf("Player(owner) = %+v/%v, want one card claimed by others", owner, ok)
	}
	stats := c.Stats()
	if stats.Cards != 1 || stats.Claimed != 1 || stats.ClaimsTotal != 1 || stats.AmountPaid != 50 {
		t.Fatalf("Stats() = %+v, want one claimed card worth 50", stats)
	}
}

func TestClaimRejectsUnknownInactiveOwnAndRepeated(t *testing.T) {
	c := newShareCardLedger(t)
	mustRegisterPlayer(t, c, "owner")
	mustRegisterPlayer(t, c, "claimer")
	mustRegisterAchievement(t, c, "ach-1", "First", 50)
	mustRegisterAchievement(t, c, "ach-2", "Second", 20)
	mustUnlock(t, c, "owner", "ach-1")
	mustCreateCard(t, c, "card-1", "owner", "ach-1")
	if _, err := c.Claim("card-ghost", "claimer"); !errors.Is(err, impl.ErrCardMissing) {
		t.Fatalf("Claim(unknown card) = %v, want ErrCardMissing", err)
	}
	if _, err := c.Claim("card-1", "ghost"); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("Claim(unknown claimer) = %v, want ErrPlayerMissing", err)
	}
	if _, err := c.Claim("", "claimer"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Claim with an empty card = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Claim("card-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Claim with an empty claimer = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Claim("card-1", "owner"); !errors.Is(err, impl.ErrOwnCard) {
		t.Fatalf("Claim(own card) = %v, want ErrOwnCard", err)
	}
	mustClaimCard(t, c, "card-1", "claimer")
	if _, err := c.Claim("card-1", "claimer"); !errors.Is(err, impl.ErrAlreadyClaimed) {
		t.Fatalf("repeated Claim = %v, want ErrAlreadyClaimed", err)
	}
	mustUnlock(t, c, "owner", "ach-2")
	expired := mustCreateCard(t, c, "card-2", "owner", "ach-2")
	if _, err := c.ExpireBefore(expired.Sequence); err != nil {
		t.Fatalf("ExpireBefore(card-2): %v", err)
	}
	if _, err := c.Claim("card-2", "claimer"); !errors.Is(err, impl.ErrCardExpired) {
		t.Fatalf("Claim(expired card) = %v, want ErrCardExpired", err)
	}
	stats := c.Stats()
	if stats.ClaimsTotal != 1 || stats.AmountPaid != 50 || stats.Claimed != 1 || stats.Expired != 1 {
		t.Fatalf("Stats() = %+v, want one claim and one expired card", stats)
	}
}

func TestExpireBeforeWithinBudget(t *testing.T) {
	cfg := shareCardTestConfig()
	cfg.ExpireBudget = 2
	c := impl.NewAchievementShareCard(cfg)
	mustRegisterPlayer(t, c, "owner")
	mustRegisterPlayer(t, c, "claimer")
	mustRegisterAchievement(t, c, "ach-1", "First", 10)
	mustRegisterAchievement(t, c, "ach-2", "Second", 20)
	mustRegisterAchievement(t, c, "ach-3", "Third", 30)
	mustUnlock(t, c, "owner", "ach-1")
	mustUnlock(t, c, "owner", "ach-2")
	mustUnlock(t, c, "owner", "ach-3")
	mustCreateCard(t, c, "card-1", "owner", "ach-1")
	second := mustCreateCard(t, c, "card-2", "owner", "ach-2")
	third := mustCreateCard(t, c, "card-3", "owner", "ach-3")
	firstReport, err := c.ExpireBefore(second.Sequence)
	if err != nil {
		t.Fatalf("ExpireBefore(first): %v", err)
	}
	if firstReport.Examined != 2 || firstReport.Expired != 2 || firstReport.Remaining != 1 || firstReport.BudgetLeft != 0 {
		t.Fatalf("first expiry = %+v, want two expired and one remaining", firstReport)
	}
	if card, ok := c.Card("card-1"); !ok || card.State != impl.CardExpired {
		t.Fatalf("Card(card-1) = %+v/%v, want expired", card, ok)
	}
	if card, ok := c.Card("card-2"); !ok || card.State != impl.CardExpired {
		t.Fatalf("Card(card-2) = %+v/%v, want expired", card, ok)
	}
	if card, ok := c.Card("card-3"); !ok || card.State != impl.CardActive {
		t.Fatalf("Card(card-3) = %+v/%v, want still active", card, ok)
	}
	secondReport, err := c.ExpireBefore(third.Sequence)
	if err != nil {
		t.Fatalf("ExpireBefore(second): %v", err)
	}
	if secondReport.Examined != 1 || secondReport.Expired != 1 || secondReport.Remaining != 0 || secondReport.BudgetLeft != 1 {
		t.Fatalf("second expiry = %+v, want the last active card expired", secondReport)
	}
	if _, err := c.ExpireBefore(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ExpireBefore(0) = %v, want ErrInvalidArgument", err)
	}
	mustRegisterAchievement(t, c, "ach-4", "Fourth", 40)
	mustUnlock(t, c, "owner", "ach-4")
	claimed := mustCreateCard(t, c, "card-4", "owner", "ach-4")
	mustClaimCard(t, c, "card-4", "claimer")
	claimedReport, err := c.ExpireBefore(claimed.Sequence)
	if err != nil {
		t.Fatalf("ExpireBefore(claimed): %v", err)
	}
	if claimedReport.Examined != 0 || claimedReport.Expired != 0 || claimedReport.Remaining != 0 {
		t.Fatalf("expiry over a claimed card = %+v, want an empty pass", claimedReport)
	}
	if card, ok := c.Card("card-4"); !ok || card.State != impl.CardClaimed {
		t.Fatalf("Card(card-4) = %+v/%v, want the claimed card preserved", card, ok)
	}
	stats := c.Stats()
	if stats.Expired != 3 || stats.Claimed != 1 || stats.ClaimsTotal != 1 {
		t.Fatalf("Stats() = %+v, want three expired and one claimed card", stats)
	}
}

func TestUnlockAndCardCapacityLimits(t *testing.T) {
	cfg := impl.Config{
		MaxPlayers:      2,
		MaxAchievements: 2,
		MaxUnlocks:      3,
		MaxCards:        2,
		ExpireBudget:    1,
		CompactBudget:   1,
	}
	c := impl.NewAchievementShareCard(cfg)
	mustRegisterPlayer(t, c, "p-1")
	mustRegisterPlayer(t, c, "p-2")
	mustRegisterAchievement(t, c, "ach-1", "First", 10)
	mustRegisterAchievement(t, c, "ach-2", "Second", 20)
	mustUnlock(t, c, "p-1", "ach-1")
	mustUnlock(t, c, "p-1", "ach-2")
	mustUnlock(t, c, "p-2", "ach-1")
	if _, err := c.Unlock("p-2", "ach-2"); !errors.Is(err, impl.ErrUnlockLimit) {
		t.Fatalf("Unlock past the unlock budget = %v, want ErrUnlockLimit", err)
	}
	mustCreateCard(t, c, "card-1", "p-1", "ach-1")
	mustCreateCard(t, c, "card-2", "p-1", "ach-2")
	if _, err := c.CreateCard("card-3", "p-2", "ach-1"); !errors.Is(err, impl.ErrCardLimit) {
		t.Fatalf("CreateCard past the card budget = %v, want ErrCardLimit", err)
	}
	if got := c.Stats().Unlocks; got != 3 {
		t.Fatalf("Unlocks = %d, want 3", got)
	}
	if got := c.Stats().Cards; got != 2 {
		t.Fatalf("Cards = %d, want 2", got)
	}
}

func TestCompactRemovesExpiredWithinBudget(t *testing.T) {
	cfg := shareCardTestConfig()
	cfg.CompactBudget = 1
	c := impl.NewAchievementShareCard(cfg)
	mustRegisterPlayer(t, c, "owner")
	mustRegisterPlayer(t, c, "claimer")
	mustRegisterAchievement(t, c, "ach-1", "First", 10)
	mustRegisterAchievement(t, c, "ach-2", "Second", 20)
	mustRegisterAchievement(t, c, "ach-3", "Third", 30)
	mustUnlock(t, c, "owner", "ach-1")
	mustUnlock(t, c, "owner", "ach-2")
	mustUnlock(t, c, "owner", "ach-3")
	mustCreateCard(t, c, "card-1", "owner", "ach-1")
	mustCreateCard(t, c, "card-2", "owner", "ach-2")
	third := mustCreateCard(t, c, "card-3", "owner", "ach-3")
	if _, err := c.ExpireBefore(third.Sequence); err != nil {
		t.Fatalf("ExpireBefore(card-3): %v", err)
	}
	first, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact(first): %v", err)
	}
	if first.Removed != 1 || first.Remaining != 2 {
		t.Fatalf("first Compact = %+v, want one removed and two remaining", first)
	}
	if got := c.LastCompact(); got != first {
		t.Fatalf("LastCompact() = %+v, want the first pass", got)
	}
	if _, ok := c.Card("card-1"); ok {
		t.Fatal("Card(card-1) survived the first compaction pass")
	}
	if got := c.CardsOf("owner"); len(got) != 2 || got[0].CardID != "card-2" || got[1].CardID != "card-3" {
		t.Fatalf("CardsOf(owner) after first compact = %+v, want card-2 then card-3", got)
	}
	if player, ok := c.Player("owner"); !ok || player.Cards != 2 {
		t.Fatalf("Player(owner) after first compact = %+v/%v, want two live cards", player, ok)
	}
	if got := c.Stats().Reclaimed; got != 1 {
		t.Fatalf("Reclaimed after first compact = %d, want 1", got)
	}
	recreated := mustCreateCard(t, c, "card-1", "owner", "ach-1")
	if recreated.State != impl.CardActive {
		t.Fatalf("recreated card = %+v, want an active card", recreated)
	}
	mustClaimCard(t, c, "card-1", "claimer")
	if card, ok := c.Card("card-1"); !ok || card.State != impl.CardClaimed {
		t.Fatalf("Card(card-1) after claim = %+v/%v, want the claimed card", card, ok)
	}
	mustRegisterAchievement(t, c, "ach-4", "Fourth", 40)
	mustUnlock(t, c, "owner", "ach-4")
	extra := mustCreateCard(t, c, "card-4", "owner", "ach-4")
	if _, err := c.ExpireBefore(extra.Sequence); err != nil {
		t.Fatalf("ExpireBefore(card-4): %v", err)
	}
	second, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact(second): %v", err)
	}
	if second.Removed != 1 || second.Remaining != 0 {
		t.Fatalf("second Compact = %+v, want the last expired card removed", second)
	}
	if _, ok := c.Card("card-4"); ok {
		t.Fatal("Card(card-4) survived the expired compaction")
	}
	if card, ok := c.Card("card-1"); !ok || card.State != impl.CardClaimed {
		t.Fatalf("Card(card-1) after second compact = %+v/%v, want the claimed card preserved", card, ok)
	}
	if _, ok := c.ClaimOf("card-1"); !ok {
		t.Fatal("ClaimOf(card-1) disappeared with compaction")
	}
	thirdReport, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact(third): %v", err)
	}
	if thirdReport.Removed != 0 || thirdReport.Remaining != 0 {
		t.Fatalf("third Compact = %+v, want an empty pass", thirdReport)
	}
	if got := c.Stats().Reclaimed; got != 2 {
		t.Fatalf("Reclaimed after all compacts = %d, want 2", got)
	}
}

func TestSnapshotRestorePreservesCardsAndClaims(t *testing.T) {
	c := newShareCardLedger(t)
	mustRegisterPlayer(t, c, "owner")
	mustRegisterPlayer(t, c, "claimer")
	mustRegisterAchievement(t, c, "ach-1", "First", 10)
	mustRegisterAchievement(t, c, "ach-2", "Second", 20)
	mustRegisterAchievement(t, c, "ach-3", "Third", 30)
	mustUnlock(t, c, "owner", "ach-1")
	mustUnlock(t, c, "owner", "ach-2")
	mustUnlock(t, c, "owner", "ach-3")
	mustCreateCard(t, c, "card-1", "owner", "ach-1")
	second := mustCreateCard(t, c, "card-2", "owner", "ach-2")
	mustClaimCard(t, c, "card-1", "claimer")
	if _, err := c.ExpireBefore(second.Sequence); err != nil {
		t.Fatalf("ExpireBefore(card-2): %v", err)
	}
	sequence := c.Sequence()
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewAchievementShareCard(impl.Config{
		MaxPlayers:      1,
		MaxAchievements: 1,
		MaxUnlocks:      1,
		MaxCards:        1,
		ExpireBudget:    1,
		CompactBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != shareCardTestConfig() {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Sequence(); got != sequence {
		t.Fatalf("Sequence() after restore = %d, want %d", got, sequence)
	}
	if got := len(fresh.Players()); got != 2 {
		t.Fatalf("Players() after restore has %d players, want 2", got)
	}
	if got := len(fresh.Achievements()); got != 3 {
		t.Fatalf("Achievements() after restore has %d definitions, want 3", got)
	}
	if got := fresh.UnlockCount("owner"); got != 3 {
		t.Fatalf("UnlockCount(owner) after restore = %d, want 3", got)
	}
	if card, ok := fresh.Card("card-1"); !ok || card.State != impl.CardClaimed {
		t.Fatalf("Card(card-1) after restore = %+v/%v, want the claimed card", card, ok)
	}
	if card, ok := fresh.Card("card-2"); !ok || card.State != impl.CardExpired {
		t.Fatalf("Card(card-2) after restore = %+v/%v, want the expired card", card, ok)
	}
	if record, ok := fresh.ClaimOf("card-1"); !ok || record.Amount != 10 || record.ClaimerID != "claimer" {
		t.Fatalf("ClaimOf(card-1) after restore = %+v/%v, want the claim", record, ok)
	}
	if got := fresh.CardClaimCount("owner"); got != 1 {
		t.Fatalf("CardClaimCount(owner) after restore = %d, want 1", got)
	}
	if got := fresh.ClaimedByCount("claimer"); got != 1 {
		t.Fatalf("ClaimedByCount(claimer) after restore = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Players != 2 || stats.Achievements != 3 || stats.Unlocks != 3 || stats.Cards != 2 {
		t.Fatalf("Stats() after restore = %+v, want two cards over three unlocks", stats)
	}
	if stats.Claimed != 1 || stats.Expired != 1 || stats.ClaimsTotal != 1 || stats.AmountPaid != 10 {
		t.Fatalf("Stats() after restore = %+v, want one claim worth 10 and one expired card", stats)
	}
	mustCreateCard(t, fresh, "card-3", "owner", "ach-3")
	record := mustClaimCard(t, fresh, "card-3", "claimer")
	if record.Amount != 30 {
		t.Fatalf("Claim(card-3) after restore = %+v, want amount 30", record)
	}
	if got := fresh.Stats().AmountPaid; got != 40 {
		t.Fatalf("AmountPaid after resumed claim = %d, want 40", got)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if card, ok := fresh.Card("card-3"); !ok || card.State != impl.CardClaimed {
		t.Fatalf("Card(card-3) after rejected restore = %+v/%v, want the claimed card", card, ok)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.Stats().ClaimsTotal; got != 2 {
		t.Fatalf("ClaimsTotal after rejected restores = %d, want 2", got)
	}
}

func TestConcurrentClaimDistinctCards(t *testing.T) {
	cfg := impl.Config{
		MaxPlayers:      12,
		MaxAchievements: 1,
		MaxUnlocks:      6,
		MaxCards:        6,
		ExpireBudget:    2,
		CompactBudget:   2,
	}
	c := impl.NewAchievementShareCard(cfg)
	mustRegisterAchievement(t, c, "ach-1", "Shared", 5)
	const count = 6
	for i := 0; i < count; i++ {
		ownerID := fmt.Sprintf("owner-%d", i)
		claimerID := fmt.Sprintf("claimer-%d", i)
		mustRegisterPlayer(t, c, ownerID)
		mustRegisterPlayer(t, c, claimerID)
		mustUnlock(t, c, ownerID, "ach-1")
		mustCreateCard(t, c, fmt.Sprintf("card-%d", i), ownerID, "ach-1")
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			record, err := c.Claim(fmt.Sprintf("card-%d", index), fmt.Sprintf("claimer-%d", index))
			if err != nil {
				failures <- fmt.Errorf("Claim(card-%d): %w", index, err)
				return
			}
			if record.Amount != 5 {
				failures <- fmt.Errorf("Claim(card-%d) = %+v, want amount five", index, record)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent claim: %v", err)
	}
	if got := c.Stats().ClaimsTotal; got != count {
		t.Fatalf("ClaimsTotal = %d, want %d", got, count)
	}
	if got := c.Stats().AmountPaid; got != 30 {
		t.Fatalf("AmountPaid = %d, want 30", got)
	}
	for i := 0; i < count; i++ {
		cardID := fmt.Sprintf("card-%d", i)
		card, ok := c.Card(cardID)
		if !ok || card.State != impl.CardClaimed {
			t.Fatalf("Card(%s) = %+v/%v, want the claimed card", cardID, card, ok)
		}
		record, ok := c.ClaimOf(cardID)
		if !ok || record.ClaimerID != fmt.Sprintf("claimer-%d", i) || record.Amount != 5 {
			t.Fatalf("ClaimOf(%s) = %+v/%v, want the matching claim", cardID, record, ok)
		}
	}
	if got := len(c.ClaimsOf("claimer-0")); got != 1 {
		t.Fatalf("ClaimsOf(claimer-0) has %d records, want 1", got)
	}
}
