package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-raid-loot-council"
)

func testCouncilConfig() impl.Config {
	return impl.Config{
		MaxRaids:    4,
		MaxDrops:    8,
		MaxPlayers:  12,
		MaxCouncil:  4,
		MaxAwards:   8,
		AwardBudget: 8,
	}
}

func newLootCouncil(t *testing.T) *impl.RaidLootCouncil {
	t.Helper()
	return impl.NewRaidLootCouncil(testCouncilConfig())
}

func createRaid(t *testing.T, council *impl.RaidLootCouncil, raidID string, roster ...string) {
	t.Helper()
	if err := council.CreateRaid(raidID, roster); err != nil {
		t.Fatalf("CreateRaid(%s, %v): %v", raidID, roster, err)
	}
}

func registerDrop(t *testing.T, council *impl.RaidLootCouncil, raidID, dropID, itemID string) {
	t.Helper()
	if err := council.RegisterDrop(raidID, dropID, itemID); err != nil {
		t.Fatalf("RegisterDrop(%s, %s, %s): %v", raidID, dropID, itemID, err)
	}
}

func awardDrop(t *testing.T, council *impl.RaidLootCouncil, dropID, playerID string) impl.AwardReceipt {
	t.Helper()
	receipt, err := council.Award(dropID, playerID)
	if err != nil {
		t.Fatalf("Award(%s, %s): %v", dropID, playerID, err)
	}
	return receipt
}

func TestNewLootCouncilStartsEmpty(t *testing.T) {
	cfg := testCouncilConfig()
	council := impl.NewRaidLootCouncil(cfg)
	if got := council.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := council.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh council", got)
	}
	if got := council.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 for a fresh council", got)
	}
	if got := council.Raids(); len(got) != 0 {
		t.Fatalf("Raids() = %+v, want no raids", got)
	}
	if _, ok := council.Raid("raid-a"); ok {
		t.Fatal("Raid reported a raid that was never created")
	}
	if got := council.Roster("raid-a"); len(got) != 0 {
		t.Fatalf("Roster(raid-a) = %+v, want no roster", got)
	}
	if got := council.Drops(); len(got) != 0 {
		t.Fatalf("Drops() = %+v, want no drops", got)
	}
	if _, ok := council.Drop("drop-a"); ok {
		t.Fatal("Drop reported a drop that was never registered")
	}
	if got := council.CouncilMembers(); len(got) != 0 {
		t.Fatalf("CouncilMembers() = %+v, want no members", got)
	}
	if got := council.CouncilSize(); got != 0 {
		t.Fatalf("CouncilSize() = %d, want 0", got)
	}
	if council.IsCouncilMember("alice") {
		t.Fatal("IsCouncilMember reported a player that never joined")
	}
	if _, ok := council.AwardRecord("drop-a"); ok {
		t.Fatal("AwardRecord reported an award that was never made")
	}
	if got := council.PlayerAwards("alice"); len(got) != 0 {
		t.Fatalf("PlayerAwards(alice) = %+v, want no awards", got)
	}
	if got := council.AwardCount("drop-a"); got != 0 {
		t.Fatalf("AwardCount(drop-a) = %d, want 0", got)
	}
	if got := council.PlayerAwardTotal("alice"); got != 0 {
		t.Fatalf("PlayerAwardTotal(alice) = %d, want 0", got)
	}
	if got := council.ItemAwardTotal("item-a"); got != 0 {
		t.Fatalf("ItemAwardTotal(item-a) = %d, want 0", got)
	}
	if got := council.RaidAwardTotal("raid-a"); got != 0 {
		t.Fatalf("RaidAwardTotal(raid-a) = %d, want 0", got)
	}
	stats := council.Stats()
	if stats.Raids != 0 || stats.Drops != 0 || stats.Awards != 0 || stats.Players != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty council at generation 1", stats)
	}
	createRaid(t, council, "raid-a", "alice", "bob")
	raid, ok := council.Raid("raid-a")
	if !ok || raid.Roster != 2 || raid.Drops != 0 || raid.Awards != 0 || raid.Closed {
		t.Fatalf("Raid(raid-a) = %+v/%v, want an open raid with two players", raid, ok)
	}
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	drop, ok := council.Drop("drop-a")
	if !ok || drop.RaidID != "raid-a" || drop.ItemID != "item-a" || drop.Awarded || drop.Revision != 1 {
		t.Fatalf("Drop(drop-a) = %+v/%v, want a fresh drop at revision 1", drop, ok)
	}
}

func TestConfigureBoundsRaidAndCouncilGrowth(t *testing.T) {
	cfg := testCouncilConfig()
	cfg.MaxRaids = 2
	cfg.MaxCouncil = 2
	council := impl.NewRaidLootCouncil(cfg)
	narrow := cfg
	narrow.MaxRaids = 1
	narrow.MaxCouncil = 1
	if err := council.Configure(narrow); err != nil {
		t.Fatalf("Configure(narrow): %v", err)
	}
	if got := council.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	createRaid(t, council, "raid-a", "alice")
	if err := council.CreateRaid("raid-b", []string{"bob"}); !errors.Is(err, impl.ErrRaidLimit) {
		t.Fatalf("CreateRaid beyond the narrowed bound = %v, want ErrRaidLimit", err)
	}
	if err := council.AddCouncilMember("alice"); err != nil {
		t.Fatalf("AddCouncilMember: %v", err)
	}
	if err := council.AddCouncilMember("bob"); !errors.Is(err, impl.ErrCouncilLimit) {
		t.Fatalf("AddCouncilMember beyond the narrowed bound = %v, want ErrCouncilLimit", err)
	}
	if err := council.Configure(cfg); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if got := council.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	createRaid(t, council, "raid-b", "bob")
	if err := council.CreateRaid("raid-c", []string{"carol"}); !errors.Is(err, impl.ErrRaidLimit) {
		t.Fatalf("CreateRaid beyond the widened bound = %v, want ErrRaidLimit", err)
	}
	if err := council.AddCouncilMember("bob"); err != nil {
		t.Fatalf("AddCouncilMember(bob): %v", err)
	}
	if err := council.AddCouncilMember("carol"); !errors.Is(err, impl.ErrCouncilLimit) {
		t.Fatalf("AddCouncilMember beyond the widened bound = %v, want ErrCouncilLimit", err)
	}
	if err := council.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure with empty bounds = %v, want ErrInvalidArgument", err)
	}
	if got := council.Config(); got != cfg {
		t.Fatalf("Config() after a rejected Configure = %+v, want %+v", got, cfg)
	}
	if err := council.Configure(narrow); err != nil {
		t.Fatalf("Configure(narrow again): %v", err)
	}
	if _, ok := council.Raid("raid-b"); !ok {
		t.Fatal("narrowing the bounds dropped an existing raid")
	}
	if !council.IsCouncilMember("bob") {
		t.Fatal("narrowing the bounds dropped a council member")
	}
	stats := council.Stats()
	if stats.Raids != 2 || stats.Council != 2 {
		t.Fatalf("Stats() = %+v, want two raids and two council members", stats)
	}
}

func TestCreateRaidRejectsInvalidRoster(t *testing.T) {
	cfg := testCouncilConfig()
	cfg.MaxPlayers = 2
	council := impl.NewRaidLootCouncil(cfg)
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"empty raid", council.CreateRaid("", []string{"alice"}), impl.ErrInvalidArgument},
		{"empty roster", council.CreateRaid("raid-x", nil), impl.ErrInvalidArgument},
		{"empty player", council.CreateRaid("raid-x", []string{""}), impl.ErrInvalidArgument},
		{"duplicate player", council.CreateRaid("raid-x", []string{"alice", "alice"}), impl.ErrInvalidArgument},
	}
	for _, testCase := range cases {
		if !errors.Is(testCase.err, testCase.want) {
			t.Fatalf("%s = %v, want %v", testCase.name, testCase.err, testCase.want)
		}
	}
	createRaid(t, council, "raid-a", "alice", "bob")
	if err := council.CreateRaid("raid-a", []string{"alice"}); !errors.Is(err, impl.ErrRaidExists) {
		t.Fatalf("duplicate CreateRaid = %v, want ErrRaidExists", err)
	}
	if err := council.CreateRaid("raid-b", []string{"carol"}); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("CreateRaid beyond the player capacity = %v, want ErrPlayerLimit", err)
	}
	roster := council.Roster("raid-a")
	if len(roster) != 2 || roster[0] != "alice" || roster[1] != "bob" {
		t.Fatalf("Roster(raid-a) = %+v, want alice then bob", roster)
	}
	stats := council.Stats()
	if stats.Raids != 1 || stats.Players != 2 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one raid, two players and six rejections", stats)
	}
}

func TestCouncilMembershipIsUniqueAndBounded(t *testing.T) {
	cfg := testCouncilConfig()
	cfg.MaxCouncil = 2
	council := impl.NewRaidLootCouncil(cfg)
	if err := council.AddCouncilMember(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddCouncilMember with an empty player = %v, want ErrInvalidArgument", err)
	}
	if err := council.AddCouncilMember("alice"); err != nil {
		t.Fatalf("AddCouncilMember(alice): %v", err)
	}
	if err := council.AddCouncilMember("alice"); !errors.Is(err, impl.ErrCouncilExists) {
		t.Fatalf("duplicate AddCouncilMember = %v, want ErrCouncilExists", err)
	}
	if err := council.AddCouncilMember("bob"); err != nil {
		t.Fatalf("AddCouncilMember(bob): %v", err)
	}
	members := council.CouncilMembers()
	if len(members) != 2 || members[0] != "alice" || members[1] != "bob" {
		t.Fatalf("CouncilMembers() = %+v, want alice then bob", members)
	}
	if got := council.CouncilSize(); got != 2 {
		t.Fatalf("CouncilSize() = %d, want 2", got)
	}
	if !council.IsCouncilMember("alice") || !council.IsCouncilMember("bob") {
		t.Fatal("IsCouncilMember lost an accepted member")
	}
	if council.IsCouncilMember("carol") {
		t.Fatal("IsCouncilMember reported a player that never joined")
	}
	if err := council.RemoveCouncilMember("alice"); err != nil {
		t.Fatalf("RemoveCouncilMember: %v", err)
	}
	if err := council.RemoveCouncilMember("alice"); !errors.Is(err, impl.ErrCouncilMissing) {
		t.Fatalf("repeated RemoveCouncilMember = %v, want ErrCouncilMissing", err)
	}
	if err := council.AddCouncilMember("carol"); err != nil {
		t.Fatalf("AddCouncilMember(carol): %v", err)
	}
	if err := council.AddCouncilMember("dave"); !errors.Is(err, impl.ErrCouncilLimit) {
		t.Fatalf("AddCouncilMember at the limit = %v, want ErrCouncilLimit", err)
	}
	if err := council.RemoveCouncilMember("bob"); err != nil {
		t.Fatalf("RemoveCouncilMember(bob): %v", err)
	}
	if err := council.AddCouncilMember("dave"); err != nil {
		t.Fatalf("AddCouncilMember after freeing a seat: %v", err)
	}
	members = council.CouncilMembers()
	if len(members) != 2 || members[0] != "carol" || members[1] != "dave" {
		t.Fatalf("CouncilMembers() = %+v, want carol then dave", members)
	}
	stats := council.Stats()
	if stats.Council != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two members and four rejections", stats)
	}
}

func TestRegisterDropRequiresOpenRaid(t *testing.T) {
	council := newLootCouncil(t)
	createRaid(t, council, "raid-a", "alice", "bob")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	first, ok := council.Drop("drop-a")
	if !ok || first.DropID != "drop-a" || first.RaidID != "raid-a" || first.ItemID != "item-a" {
		t.Fatalf("Drop(drop-a) = %+v/%v, want the registered drop", first, ok)
	}
	if first.Awarded || first.Expired || first.Cycle != 0 || first.Revision != 1 {
		t.Fatalf("Drop(drop-a) = %+v, want a fresh drop in cycle 0 at revision 1", first)
	}
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	if err := council.RegisterDrop("raid-a", "drop-a", "item-b"); !errors.Is(err, impl.ErrDropExists) {
		t.Fatalf("duplicate RegisterDrop = %v, want ErrDropExists", err)
	}
	if err := council.RegisterDrop("raid-z", "drop-c", "item-c"); !errors.Is(err, impl.ErrRaidUndefined) {
		t.Fatalf("RegisterDrop for an unknown raid = %v, want ErrRaidUndefined", err)
	}
	if err := council.RegisterDrop("raid-a", "", "item-c"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterDrop with an empty drop = %v, want ErrInvalidArgument", err)
	}
	if err := council.RegisterDrop("raid-a", "drop-c", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterDrop with an empty item = %v, want ErrInvalidArgument", err)
	}
	if err := council.CloseRaid("raid-a"); err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	if err := council.RegisterDrop("raid-a", "drop-c", "item-c"); !errors.Is(err, impl.ErrRaidClosed) {
		t.Fatalf("RegisterDrop after the close = %v, want ErrRaidClosed", err)
	}
	drops := council.RaidDrops("raid-a")
	if len(drops) != 2 || drops[0].DropID != "drop-a" || drops[1].DropID != "drop-b" {
		t.Fatalf("RaidDrops(raid-a) = %+v, want drop-a then drop-b", drops)
	}
	raid, ok := council.Raid("raid-a")
	if !ok || !raid.Closed || raid.Drops != 2 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want a closed raid with two drops", raid, ok)
	}
	stats := council.Stats()
	if stats.Drops != 2 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want two drops and five rejections", stats)
	}
}

func TestAwardMarksDropAndRecordsRecipient(t *testing.T) {
	council := newLootCouncil(t)
	createRaid(t, council, "raid-a", "alice", "bob")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	receipt := awardDrop(t, council, "drop-a", "alice")
	if receipt.DropID != "drop-a" || receipt.RaidID != "raid-a" || receipt.ItemID != "item-a" || receipt.PlayerID != "alice" {
		t.Fatalf("Award = %+v, want drop-a of item-a handed to alice", receipt)
	}
	if receipt.Sequence != 1 || receipt.Cycle != 0 {
		t.Fatalf("Award = %+v, want sequence 1 in cycle 0", receipt)
	}
	drop, ok := council.Drop("drop-a")
	if !ok || !drop.Awarded || drop.Revision != 3 {
		t.Fatalf("Drop(drop-a) after award = %+v/%v, want an awarded drop at revision 3", drop, ok)
	}
	record, ok := council.AwardRecord("drop-a")
	if !ok || record.PlayerID != "alice" || record.Sequence != 1 || record.ItemID != "item-a" {
		t.Fatalf("AwardRecord(drop-a) = %+v/%v, want alice's sequence-1 award", record, ok)
	}
	if got := council.AwardCount("drop-a"); got != 1 {
		t.Fatalf("AwardCount(drop-a) = %d, want 1", got)
	}
	if got := council.AwardCount("drop-b"); got != 0 {
		t.Fatalf("AwardCount(drop-b) = %d, want 0", got)
	}
	if got := council.PlayerAwardTotal("alice"); got != 1 {
		t.Fatalf("PlayerAwardTotal(alice) = %d, want 1", got)
	}
	if got := council.ItemAwardTotal("item-a"); got != 1 {
		t.Fatalf("ItemAwardTotal(item-a) = %d, want 1", got)
	}
	if got := council.RaidAwardTotal("raid-a"); got != 1 {
		t.Fatalf("RaidAwardTotal(raid-a) = %d, want 1", got)
	}
	raid, ok := council.Raid("raid-a")
	if !ok || raid.Awards != 1 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want one award", raid, ok)
	}
	second := awardDrop(t, council, "drop-b", "bob")
	if second.Sequence != 2 || second.PlayerID != "bob" {
		t.Fatalf("second Award = %+v, want Bob at sequence 2", second)
	}
	if got := council.PlayerAwardTotal("bob"); got != 1 {
		t.Fatalf("PlayerAwardTotal(bob) = %d, want 1", got)
	}
	stats := council.Stats()
	if stats.Awards != 2 || stats.Drops != 2 || stats.Players != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want two awards on two drops", stats)
	}
}

func TestAwardRejectsUnknownDropAndOutsider(t *testing.T) {
	council := newLootCouncil(t)
	createRaid(t, council, "raid-a", "alice", "bob")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	if _, err := council.Award("", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Award with an empty drop = %v, want ErrInvalidArgument", err)
	}
	if _, err := council.Award("drop-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Award with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := council.Award("drop-z", "alice"); !errors.Is(err, impl.ErrDropUndefined) {
		t.Fatalf("Award for an unknown drop = %v, want ErrDropUndefined", err)
	}
	if _, err := council.Award("drop-a", "carol"); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("Award to a player off the roster = %v, want ErrPlayerMissing", err)
	}
	awardDrop(t, council, "drop-a", "alice")
	if _, err := council.Award("drop-a", "bob"); !errors.Is(err, impl.ErrAlreadyAwarded) {
		t.Fatalf("second Award on the same drop = %v, want ErrAlreadyAwarded", err)
	}
	if err := council.CloseRaid("raid-a"); err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	if got := council.AdvanceCycle(); got != 1 {
		t.Fatalf("AdvanceCycle() = %d, want 1", got)
	}
	report, err := council.Reconcile(1)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if report.Expired != 1 || report.Retained != 0 || report.Generation != 2 {
		t.Fatalf("Reconcile = %+v, want drop-b expired at generation 2", report)
	}
	if _, err := council.Award("drop-b", "bob"); !errors.Is(err, impl.ErrDropExpired) {
		t.Fatalf("Award on an expired drop = %v, want ErrDropExpired", err)
	}
	if got := council.AwardCount("drop-a"); got != 1 {
		t.Fatalf("AwardCount(drop-a) = %d, want 1", got)
	}
	stats := council.Stats()
	if stats.Awards != 1 || stats.Expired != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one award, one expiry and six rejections", stats)
	}
}

func TestAwardIndexesGroupByPlayerAndItem(t *testing.T) {
	council := newLootCouncil(t)
	createRaid(t, council, "raid-a", "alice", "bob")
	createRaid(t, council, "raid-b", "alice", "carol")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	registerDrop(t, council, "raid-b", "drop-c", "item-a")
	first := awardDrop(t, council, "drop-a", "alice")
	second := awardDrop(t, council, "drop-b", "bob")
	third := awardDrop(t, council, "drop-c", "alice")
	if first.Sequence != 1 || second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("award sequences = %d/%d/%d, want 1/2/3", first.Sequence, second.Sequence, third.Sequence)
	}
	alice := council.PlayerAwards("alice")
	if len(alice) != 2 || alice[0].DropID != "drop-a" || alice[1].DropID != "drop-c" {
		t.Fatalf("PlayerAwards(alice) = %+v, want drop-a then drop-c", alice)
	}
	bob := council.PlayerAwards("bob")
	if len(bob) != 1 || bob[0].DropID != "drop-b" {
		t.Fatalf("PlayerAwards(bob) = %+v, want drop-b only", bob)
	}
	if got := council.PlayerAwards("carol"); len(got) != 0 {
		t.Fatalf("PlayerAwards(carol) = %+v, want no awards", got)
	}
	itemA := council.ItemAwards("item-a")
	if len(itemA) != 2 || itemA[0].DropID != "drop-a" || itemA[1].DropID != "drop-c" {
		t.Fatalf("ItemAwards(item-a) = %+v, want both item-a awards", itemA)
	}
	raidA := council.RaidAwards("raid-a")
	if len(raidA) != 2 || raidA[0].DropID != "drop-a" || raidA[1].DropID != "drop-b" {
		t.Fatalf("RaidAwards(raid-a) = %+v, want both raid-a awards", raidA)
	}
	if got := council.PlayerAwardTotal("alice"); got != 2 {
		t.Fatalf("PlayerAwardTotal(alice) = %d, want 2", got)
	}
	if got := council.ItemAwardTotal("item-a"); got != 2 {
		t.Fatalf("ItemAwardTotal(item-a) = %d, want 2", got)
	}
	if got := council.ItemAwardTotal("item-b"); got != 1 {
		t.Fatalf("ItemAwardTotal(item-b) = %d, want 1", got)
	}
	if got := council.RaidAwardTotal("raid-a"); got != 2 {
		t.Fatalf("RaidAwardTotal(raid-a) = %d, want 2", got)
	}
	if got := council.RaidAwardTotal("raid-b"); got != 1 {
		t.Fatalf("RaidAwardTotal(raid-b) = %d, want 1", got)
	}
	raidARecord, ok := council.Raid("raid-a")
	if !ok || raidARecord.Awards != 2 || raidARecord.Drops != 2 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want two drops and two awards", raidARecord, ok)
	}
	stats := council.Stats()
	if stats.Awards != 3 || stats.Raids != 2 || stats.Drops != 3 || stats.Players != 3 {
		t.Fatalf("Stats() = %+v, want three awards across two raids", stats)
	}
}

func TestAwardLimitStopsExtraAwards(t *testing.T) {
	cfg := testCouncilConfig()
	cfg.MaxAwards = 2
	council := impl.NewRaidLootCouncil(cfg)
	createRaid(t, council, "raid-a", "alice", "bob", "carol")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	registerDrop(t, council, "raid-a", "drop-c", "item-c")
	awardDrop(t, council, "drop-a", "alice")
	awardDrop(t, council, "drop-b", "bob")
	if _, err := council.Award("drop-c", "carol"); !errors.Is(err, impl.ErrAwardLimit) {
		t.Fatalf("Award beyond the award limit = %v, want ErrAwardLimit", err)
	}
	drop, ok := council.Drop("drop-c")
	if !ok || drop.Awarded {
		t.Fatalf("Drop(drop-c) = %+v/%v, want an unawarded drop", drop, ok)
	}
	if got := council.AwardCount("drop-c"); got != 0 {
		t.Fatalf("AwardCount(drop-c) = %d, want 0", got)
	}
	if got := council.PlayerAwardTotal("carol"); got != 0 {
		t.Fatalf("PlayerAwardTotal(carol) = %d, want 0", got)
	}
	raid, ok := council.Raid("raid-a")
	if !ok || raid.Awards != 2 || raid.Drops != 3 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want two awards on three drops", raid, ok)
	}
	stats := council.Stats()
	if stats.Awards != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two awards and one rejection", stats)
	}
}

func TestCloseRaidStopsNewDrops(t *testing.T) {
	council := newLootCouncil(t)
	createRaid(t, council, "raid-a", "alice", "bob")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	if err := council.CloseRaid("raid-a"); err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	raid, ok := council.Raid("raid-a")
	if !ok || !raid.Closed {
		t.Fatalf("Raid(raid-a) = %+v/%v, want a closed raid", raid, ok)
	}
	if err := council.CloseRaid("raid-a"); !errors.Is(err, impl.ErrRaidClosed) {
		t.Fatalf("repeated CloseRaid = %v, want ErrRaidClosed", err)
	}
	if err := council.RegisterDrop("raid-a", "drop-b", "item-b"); !errors.Is(err, impl.ErrRaidClosed) {
		t.Fatalf("RegisterDrop after the close = %v, want ErrRaidClosed", err)
	}
	receipt := awardDrop(t, council, "drop-a", "alice")
	if receipt.Sequence != 1 || receipt.RaidID != "raid-a" {
		t.Fatalf("Award after the close = %+v, want the pre-close drop awarded", receipt)
	}
	raids := council.Raids()
	if len(raids) != 1 || raids[0].RaidID != "raid-a" || !raids[0].Closed {
		t.Fatalf("Raids() = %+v, want one closed raid", raids)
	}
	stats := council.Stats()
	if stats.Awards != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one award and two rejections", stats)
	}
}

func TestReconcileExpiresStaleDropsWithinBudget(t *testing.T) {
	cfg := testCouncilConfig()
	cfg.MaxPlayers = 100
	cfg.MaxDrops = 64
	cfg.AwardBudget = 16
	council := impl.NewRaidLootCouncil(cfg)
	roster := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		roster = append(roster, fmt.Sprintf("player-%02d", i))
	}
	createRaid(t, council, "raid-a", roster...)
	for i := 0; i < 40; i++ {
		registerDrop(t, council, "raid-a", fmt.Sprintf("drop-%02d", i), fmt.Sprintf("item-%02d", i))
	}
	if err := council.CloseRaid("raid-a"); err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	createRaid(t, council, "raid-b", "keeper")
	registerDrop(t, council, "raid-b", "drop-open-a", "item-open")
	registerDrop(t, council, "raid-b", "drop-open-b", "item-open")
	if got := council.AdvanceCycle(); got != 1 {
		t.Fatalf("AdvanceCycle() = %d, want 1", got)
	}
	empty, err := council.Reconcile(0)
	if err != nil {
		t.Fatalf("Reconcile(0): %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.Retained != 40 || empty.BudgetLeft != 16 || empty.Generation != 1 {
		t.Fatalf("Reconcile(0) = %+v, want 40 candidates and nothing expired", empty)
	}
	total := 0
	rounds := 0
	for total < 40 && rounds < 6 {
		report, err := council.Reconcile(1)
		if err != nil {
			t.Fatalf("Reconcile round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.AwardBudget {
			t.Fatalf("Reconcile round %d examined %d drops, want at most %d", rounds, report.Examined, cfg.AwardBudget)
		}
		if report.Expired != report.Examined {
			t.Fatalf("Reconcile round %d = %+v, want every inspected drop expired", rounds, report)
		}
		if report.BudgetLeft != cfg.AwardBudget-report.Examined {
			t.Fatalf("Reconcile round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.AwardBudget-report.Examined)
		}
		total += report.Expired
		rounds++
	}
	if total != 40 {
		t.Fatalf("expired %d drops over %d passes, want all 40", total, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 drops were expired in %d pass(es), want at least 3 bounded passes", rounds)
	}
	if _, err := council.Award("drop-00", "player-00"); !errors.Is(err, impl.ErrDropExpired) {
		t.Fatalf("Award on an expired drop = %v, want ErrDropExpired", err)
	}
	openDrop, ok := council.Drop("drop-open-a")
	if !ok || openDrop.Expired || openDrop.Awarded {
		t.Fatalf("Drop(drop-open-a) = %+v/%v, want the open-raid drop untouched", openDrop, ok)
	}
	receipt := awardDrop(t, council, "drop-open-a", "keeper")
	if receipt.Sequence != 1 {
		t.Fatalf("Award on the open raid = %+v, want sequence 1", receipt)
	}
	before := council.Generation()
	report, err := council.Reconcile(1)
	if err != nil {
		t.Fatalf("empty Reconcile: %v", err)
	}
	if report.Examined != 0 || report.Expired != 0 || report.Retained != 0 || report.Generation != before {
		t.Fatalf("empty Reconcile = %+v, want no change at generation %d", report, before)
	}
	stats := council.Stats()
	if stats.Expired != 40 || stats.Drops != 42 || stats.Awards != 1 {
		t.Fatalf("Stats() = %+v, want 40 expired, 42 live drops and one award", stats)
	}
}

func TestCompactRemovesExpiredDrops(t *testing.T) {
	council := newLootCouncil(t)
	createRaid(t, council, "raid-a", "alice", "bob")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	registerDrop(t, council, "raid-a", "drop-c", "item-c")
	awardDrop(t, council, "drop-a", "alice")
	if err := council.CloseRaid("raid-a"); err != nil {
		t.Fatalf("CloseRaid: %v", err)
	}
	council.AdvanceCycle()
	expired, err := council.Reconcile(1)
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if expired.Expired != 2 || expired.Retained != 0 || expired.Generation != 2 {
		t.Fatalf("Reconcile = %+v, want drop-b and drop-c expired", expired)
	}
	report, err := council.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.EntriesBefore != 3 || report.EntriesAfter != 1 || report.Dropped != 2 || report.Generation != 3 {
		t.Fatalf("Compact = %+v, want two expired drops removed at generation 3", report)
	}
	if _, ok := council.Drop("drop-b"); ok {
		t.Fatal("Drop(drop-b) survived compaction")
	}
	if _, ok := council.Drop("drop-c"); ok {
		t.Fatal("Drop(drop-c) survived compaction")
	}
	stored, ok := council.Drop("drop-a")
	if !ok || !stored.Awarded {
		t.Fatalf("Drop(drop-a) = %+v/%v, want the awarded drop preserved", stored, ok)
	}
	raid, ok := council.Raid("raid-a")
	if !ok || raid.Drops != 1 || raid.Awards != 1 {
		t.Fatalf("Raid(raid-a) = %+v/%v, want one drop and one award", raid, ok)
	}
	if got := council.Drops(); len(got) != 1 || got[0].DropID != "drop-a" {
		t.Fatalf("Drops() = %+v, want drop-a only", got)
	}
	if _, ok := council.AwardRecord("drop-a"); !ok {
		t.Fatal("compaction dropped an award record")
	}
	again, err := council.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if again.EntriesBefore != 1 || again.EntriesAfter != 1 || again.Dropped != 0 || again.Generation != 3 {
		t.Fatalf("second Compact = %+v, want no change at generation 3", again)
	}
	createRaid(t, council, "raid-b", "carol")
	registerDrop(t, council, "raid-b", "drop-d", "item-d")
	awardDrop(t, council, "drop-d", "carol")
	stats := council.Stats()
	if stats.Drops != 2 || stats.Awards != 2 || stats.Expired != 2 || stats.Raids != 2 {
		t.Fatalf("Stats() = %+v, want the expired drops gone and the awards kept", stats)
	}
}

func TestSnapshotRoundTripKeepsAwards(t *testing.T) {
	cfg := testCouncilConfig()
	council := impl.NewRaidLootCouncil(cfg)
	createRaid(t, council, "raid-a", "alice", "bob")
	createRaid(t, council, "raid-b", "carol")
	if err := council.AddCouncilMember("alice"); err != nil {
		t.Fatalf("AddCouncilMember: %v", err)
	}
	if err := council.AddCouncilMember("bob"); err != nil {
		t.Fatalf("AddCouncilMember: %v", err)
	}
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	registerDrop(t, council, "raid-b", "drop-c", "item-a")
	awardDrop(t, council, "drop-a", "alice")
	awardDrop(t, council, "drop-c", "carol")
	council.AdvanceCycle()
	registerDrop(t, council, "raid-b", "drop-d", "item-c")
	data, err := council.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRaidLootCouncil(impl.Config{
		MaxRaids:    2,
		MaxDrops:    4,
		MaxPlayers:  100,
		MaxCouncil:  8,
		MaxAwards:   4,
		AwardBudget: 1,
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
	if got := fresh.CouncilSize(); got != 2 {
		t.Fatalf("CouncilSize() after restore = %d, want 2", got)
	}
	if got := fresh.Raids(); len(got) != 2 {
		t.Fatalf("Raids() after restore = %+v, want two raids", got)
	}
	raidA, ok := fresh.Raid("raid-a")
	if !ok || raidA.Drops != 2 || raidA.Awards != 1 || raidA.Roster != 2 {
		t.Fatalf("Raid(raid-a) after restore = %+v/%v, want two drops and one award", raidA, ok)
	}
	raidB, ok := fresh.Raid("raid-b")
	if !ok || raidB.Drops != 2 || raidB.Awards != 1 {
		t.Fatalf("Raid(raid-b) after restore = %+v/%v, want two drops and one award", raidB, ok)
	}
	alice := fresh.PlayerAwards("alice")
	if len(alice) != 1 || alice[0].DropID != "drop-a" || alice[0].Sequence != 1 {
		t.Fatalf("PlayerAwards(alice) after restore = %+v, want the drop-a award", alice)
	}
	if got := fresh.ItemAwardTotal("item-a"); got != 2 {
		t.Fatalf("ItemAwardTotal(item-a) after restore = %d, want 2", got)
	}
	second := awardDrop(t, fresh, "drop-b", "bob")
	if second.Sequence != 3 || second.PlayerID != "bob" {
		t.Fatalf("Award after restore = %+v, want Bob at sequence 3", second)
	}
	third := awardDrop(t, fresh, "drop-d", "carol")
	if third.Sequence != 4 || third.Cycle != 1 {
		t.Fatalf("Award after restore = %+v, want sequence 4 in cycle 1", third)
	}
	stats := fresh.Stats()
	if stats.Awards != 4 || stats.Drops != 4 || stats.Raids != 2 || stats.Expired != 0 {
		t.Fatalf("Stats() after restore = %+v, want four awards on four drops", stats)
	}
	if got := fresh.PlayerAwardTotal("carol"); got != 2 {
		t.Fatalf("PlayerAwardTotal(carol) = %d, want 2", got)
	}
}

func TestSnapshotRejectsMalformedPayload(t *testing.T) {
	council := newLootCouncil(t)
	createRaid(t, council, "raid-a", "alice", "bob")
	registerDrop(t, council, "raid-a", "drop-a", "item-a")
	awardDrop(t, council, "drop-a", "alice")
	good, err := council.Snapshot()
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
		if err := council.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		record, ok := council.AwardRecord("drop-a")
		if !ok || record.PlayerID != "alice" || record.Sequence != 1 {
			t.Fatalf("AwardRecord after rejected payload %d = %+v/%v, want the live award", i, record, ok)
		}
		if got := council.PlayerAwardTotal("alice"); got != 1 {
			t.Fatalf("PlayerAwardTotal after rejected payload %d = %d, want 1", i, got)
		}
		if got := council.Stats().Awards; got != 1 {
			t.Fatalf("Stats().Awards after rejected payload %d = %d, want 1", i, got)
		}
	}
	registerDrop(t, council, "raid-a", "drop-b", "item-b")
	second := awardDrop(t, council, "drop-b", "bob")
	if second.Sequence != 2 {
		t.Fatalf("Award after rejected payloads = %+v, want sequence 2", second)
	}
	if got := council.PlayerAwardTotal("bob"); got != 1 {
		t.Fatalf("PlayerAwardTotal(bob) = %d, want 1", got)
	}
}

func TestParallelPlayersReceiveSeparateDrops(t *testing.T) {
	cfg := testCouncilConfig()
	cfg.MaxRaids = 8
	cfg.MaxDrops = 8
	cfg.MaxPlayers = 16
	cfg.MaxAwards = 8
	council := impl.NewRaidLootCouncil(cfg)
	const workers = 6
	receipts := make([]impl.AwardReceipt, workers)
	for i := 0; i < workers; i++ {
		createRaid(t, council, fmt.Sprintf("raid-%02d", i), fmt.Sprintf("player-%02d", i))
		registerDrop(t, council, fmt.Sprintf("raid-%02d", i), fmt.Sprintf("drop-%02d", i), fmt.Sprintf("item-%02d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			dropID := fmt.Sprintf("drop-%02d", index)
			playerID := fmt.Sprintf("player-%02d", index)
			receipt, err := council.Award(dropID, playerID)
			if err != nil {
				failures <- fmt.Errorf("Award(%s): %w", dropID, err)
				return
			}
			receipts[index] = receipt
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel award: %v", err)
	}
	sequences := make(map[uint64]bool, workers)
	for i := 0; i < workers; i++ {
		dropID := fmt.Sprintf("drop-%02d", i)
		playerID := fmt.Sprintf("player-%02d", i)
		if receipts[i].PlayerID != playerID || receipts[i].DropID != dropID {
			t.Fatalf("receipt %d = %+v, want %s handed to %s", i, receipts[i], dropID, playerID)
		}
		if sequences[receipts[i].Sequence] {
			t.Fatalf("award sequence %d was handed out twice", receipts[i].Sequence)
		}
		sequences[receipts[i].Sequence] = true
		if got := council.AwardCount(dropID); got != 1 {
			t.Fatalf("AwardCount(%s) = %d, want 1", dropID, got)
		}
		if got := council.RaidAwardTotal(fmt.Sprintf("raid-%02d", i)); got != 1 {
			t.Fatalf("RaidAwardTotal(raid-%02d) = %d, want 1", i, got)
		}
	}
	stats := council.Stats()
	if stats.Awards != workers || stats.Raids != workers || stats.Drops != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent awards", stats)
	}
}
