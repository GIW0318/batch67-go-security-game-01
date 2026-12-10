package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-friend-referral-ledger"
)

func referralTestConfig() impl.Config {
	return impl.Config{
		MaxChannels:         4,
		MaxPlayers:          12,
		MaxInvitations:      10,
		MaxInvitesPerPlayer: 6,
		ExpireBudget:        3,
		CompactBudget:       2,
	}
}

func newReferralLedger(t *testing.T) *impl.FriendReferralLedger {
	t.Helper()
	return impl.NewFriendReferralLedger(referralTestConfig())
}

func mustRegisterChannel(t *testing.T, l *impl.FriendReferralLedger, channelID, name string, reward int64) impl.Channel {
	t.Helper()
	channel, err := l.RegisterChannel(impl.Channel{ChannelID: channelID, Name: name, Reward: reward})
	if err != nil {
		t.Fatalf("RegisterChannel(%s): %v", channelID, err)
	}
	return channel
}

func mustRegisterPlayer(t *testing.T, l *impl.FriendReferralLedger, playerID string) impl.Player {
	t.Helper()
	player, err := l.RegisterPlayer(playerID)
	if err != nil {
		t.Fatalf("RegisterPlayer(%s): %v", playerID, err)
	}
	return player
}

func mustCreateInvitation(t *testing.T, l *impl.FriendReferralLedger, invitationID, inviterID, inviteeID, channelID string) impl.Invitation {
	t.Helper()
	invitation, err := l.CreateInvitation(invitationID, inviterID, inviteeID, channelID)
	if err != nil {
		t.Fatalf("CreateInvitation(%s): %v", invitationID, err)
	}
	return invitation
}

func mustAcceptInvitation(t *testing.T, l *impl.FriendReferralLedger, invitationID string) impl.Invitation {
	t.Helper()
	invitation, err := l.Accept(invitationID)
	if err != nil {
		t.Fatalf("Accept(%s): %v", invitationID, err)
	}
	return invitation
}

func mustSettleInvitation(t *testing.T, l *impl.FriendReferralLedger, invitationID string) impl.Settlement {
	t.Helper()
	settlement, err := l.Settle(invitationID)
	if err != nil {
		t.Fatalf("Settle(%s): %v", invitationID, err)
	}
	return settlement
}

func TestNewReferralLedgerReportsEmptyState(t *testing.T) {
	l := newReferralLedger(t)
	if got := l.Config(); got != referralTestConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, referralTestConfig())
	}
	if got := l.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1", got)
	}
	if got := l.Sequence(); got != 0 {
		t.Fatalf("Sequence() = %d, want 0", got)
	}
	if got := l.Channels(); len(got) != 0 {
		t.Fatalf("Channels() = %+v, want no channels", got)
	}
	if _, ok := l.Channel("ch-1"); ok {
		t.Fatal("Channel reported a registration that was never made")
	}
	if got := l.Players(); len(got) != 0 {
		t.Fatalf("Players() = %+v, want no players", got)
	}
	if _, ok := l.Player("alice"); ok {
		t.Fatal("Player reported a registration that was never made")
	}
	if _, ok := l.Invitation("inv-1"); ok {
		t.Fatal("Invitation reported an invitation that was never created")
	}
	if _, ok := l.InvitationOf("bob"); ok {
		t.Fatal("InvitationOf reported an invitee that was never referenced")
	}
	if got := l.InvitationsOf("alice"); len(got) != 0 {
		t.Fatalf("InvitationsOf(alice) = %+v, want no invitations", got)
	}
	if got := l.ChannelInvitations("ch-1"); len(got) != 0 {
		t.Fatalf("ChannelInvitations(ch-1) = %+v, want no invitations", got)
	}
	if _, ok := l.SettlementOf("inv-1"); ok {
		t.Fatal("SettlementOf reported a settlement that was never made")
	}
	if got := l.SettlementsOf("alice"); len(got) != 0 {
		t.Fatalf("SettlementsOf(alice) = %+v, want no settlements", got)
	}
	if got := l.ChannelSettlements("ch-1"); len(got) != 0 {
		t.Fatalf("ChannelSettlements(ch-1) = %+v, want no settlements", got)
	}
	if got := l.InviterReward("alice"); got != 0 {
		t.Fatalf("InviterReward(alice) = %d, want 0", got)
	}
	if got := l.ChannelReward("ch-1"); got != 0 {
		t.Fatalf("ChannelReward(ch-1) = %d, want 0", got)
	}
	if got := l.PlayerSettledCount("alice"); got != 0 {
		t.Fatalf("PlayerSettledCount(alice) = %d, want 0", got)
	}
	if got := l.ChannelSettledCount("ch-1"); got != 0 {
		t.Fatalf("ChannelSettledCount(ch-1) = %d, want 0", got)
	}
	if got := l.PendingInvitations("ch-1"); got != 0 {
		t.Fatalf("PendingInvitations(ch-1) = %d, want 0", got)
	}
	stats := l.Stats()
	if stats.Channels != 0 || stats.Players != 0 || stats.Invitations != 0 || stats.Pending != 0 || stats.Settled != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Generation != 1 || stats.Sequence != 0 {
		t.Fatalf("Stats() = %+v, want generation 1 at sequence 0", stats)
	}
	channel := mustRegisterChannel(t, l, "ch-1", "Friend Feed", 100)
	if channel.ChannelID != "ch-1" || channel.Name != "Friend Feed" || channel.Reward != 100 {
		t.Fatalf("first channel = %+v, want ch-1 with reward 100", channel)
	}
	if !channel.Active || channel.Sequence != 1 {
		t.Fatalf("first channel = %+v, want an active channel at sequence 1", channel)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newReferralLedger(t)
	base := l.Config()
	invalid := []impl.Config{
		{MaxChannels: 0, MaxPlayers: 12, MaxInvitations: 10, MaxInvitesPerPlayer: 6, ExpireBudget: 3, CompactBudget: 2},
		{MaxChannels: 4, MaxPlayers: 0, MaxInvitations: 10, MaxInvitesPerPlayer: 6, ExpireBudget: 3, CompactBudget: 2},
		{MaxChannels: 4, MaxPlayers: 12, MaxInvitations: 0, MaxInvitesPerPlayer: 6, ExpireBudget: 3, CompactBudget: 2},
		{MaxChannels: 4, MaxPlayers: 12, MaxInvitations: 10, MaxInvitesPerPlayer: 0, ExpireBudget: 3, CompactBudget: 2},
		{MaxChannels: 4, MaxPlayers: 12, MaxInvitations: 10, MaxInvitesPerPlayer: 6, ExpireBudget: 0, CompactBudget: 2},
		{MaxChannels: 4, MaxPlayers: 12, MaxInvitations: 10, MaxInvitesPerPlayer: 6, ExpireBudget: 3, CompactBudget: 0},
		{MaxChannels: 4, MaxPlayers: 12, MaxInvitations: -1, MaxInvitesPerPlayer: 6, ExpireBudget: 3, CompactBudget: 2},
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
	l := newReferralLedger(t)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	mustRegisterPlayer(t, l, "alice")
	mustRegisterPlayer(t, l, "bob")
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	mustAcceptInvitation(t, l, "inv-1")
	tight := impl.Config{
		MaxChannels:         1,
		MaxPlayers:          2,
		MaxInvitations:      1,
		MaxInvitesPerPlayer: 1,
		ExpireBudget:        1,
		CompactBudget:       1,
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
	if channel, ok := l.Channel("ch-1"); !ok || channel.Reward != 100 {
		t.Fatalf("Channel(ch-1) = %+v/%v, want the registered channel", channel, ok)
	}
	if player, ok := l.Player("alice"); !ok || player.Invited != 1 {
		t.Fatalf("Player(alice) = %+v/%v, want one invitation", player, ok)
	}
	if invitation, ok := l.Invitation("inv-1"); !ok || invitation.State != impl.InvitationAccepted {
		t.Fatalf("Invitation(inv-1) = %+v/%v, want the accepted invitation", invitation, ok)
	}
	if _, err := l.RegisterChannel(impl.Channel{ChannelID: "ch-2", Name: "Other", Reward: 10}); !errors.Is(err, impl.ErrChannelLimit) {
		t.Fatalf("RegisterChannel past the channel budget = %v, want ErrChannelLimit", err)
	}
	if _, err := l.RegisterPlayer("carol"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("RegisterPlayer past the player budget = %v, want ErrPlayerLimit", err)
	}
	if _, err := l.CreateInvitation("inv-2", "bob", "alice", "ch-1"); !errors.Is(err, impl.ErrInvitationLimit) {
		t.Fatalf("CreateInvitation past the invitation budget = %v, want ErrInvitationLimit", err)
	}
}

func TestRegisterChannelAndPlayer(t *testing.T) {
	l := newReferralLedger(t)
	first := mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	second := mustRegisterChannel(t, l, "ch-2", "Invite Mail", 50)
	if first.Sequence != 1 || second.Sequence != 2 {
		t.Fatalf("channel sequences = %d/%d, want 1/2", first.Sequence, second.Sequence)
	}
	channels := l.Channels()
	if len(channels) != 2 || channels[0].ChannelID != "ch-1" || channels[1].ChannelID != "ch-2" {
		t.Fatalf("Channels() = %+v, want ch-1 then ch-2", channels)
	}
	if stored, ok := l.Channel("ch-2"); !ok || stored.Reward != 50 || !stored.Active {
		t.Fatalf("Channel(ch-2) = %+v/%v, want an active channel worth 50", stored, ok)
	}
	alice := mustRegisterPlayer(t, l, "alice")
	bob := mustRegisterPlayer(t, l, "bob")
	if alice.Sequence != 3 || bob.Sequence != 4 {
		t.Fatalf("player sequences = %d/%d, want 3/4", alice.Sequence, bob.Sequence)
	}
	players := l.Players()
	if len(players) != 2 || players[0].PlayerID != "alice" || players[1].PlayerID != "bob" {
		t.Fatalf("Players() = %+v, want alice then bob", players)
	}
	if stored, ok := l.Player("alice"); !ok || stored.Invited != 0 || stored.Settled != 0 || stored.Reward != 0 {
		t.Fatalf("Player(alice) = %+v/%v, want empty counters", stored, ok)
	}
	if _, err := l.RegisterChannel(impl.Channel{ChannelID: "ch-1", Name: "Again", Reward: 1}); !errors.Is(err, impl.ErrChannelExists) {
		t.Fatalf("duplicate RegisterChannel = %v, want ErrChannelExists", err)
	}
	if _, err := l.RegisterPlayer("alice"); !errors.Is(err, impl.ErrPlayerExists) {
		t.Fatalf("duplicate RegisterPlayer = %v, want ErrPlayerExists", err)
	}
	deactivated, err := l.SetChannelActive("ch-2", false)
	if err != nil {
		t.Fatalf("SetChannelActive(ch-2, false): %v", err)
	}
	if deactivated.Active {
		t.Fatalf("SetChannelActive(ch-2, false) = %+v, want an inactive channel", deactivated)
	}
	if _, err := l.SetChannelActive("ch-ghost", true); !errors.Is(err, impl.ErrChannelMissing) {
		t.Fatalf("SetChannelActive(unknown) = %v, want ErrChannelMissing", err)
	}
}

func TestRegisterRejectsInvalidAndLimits(t *testing.T) {
	l := newReferralLedger(t)
	if _, err := l.RegisterChannel(impl.Channel{ChannelID: "", Name: "Feed", Reward: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterChannel with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterChannel(impl.Channel{ChannelID: "ch-1", Name: "", Reward: 1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterChannel with an empty name = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterChannel(impl.Channel{ChannelID: "ch-1", Name: "Feed", Reward: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterChannel with a zero reward = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterChannel(impl.Channel{ChannelID: "ch-1", Name: "Feed", Reward: -1}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterChannel with a negative reward = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterPlayer(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterPlayer with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	cfg := impl.Config{
		MaxChannels:         2,
		MaxPlayers:          2,
		MaxInvitations:      4,
		MaxInvitesPerPlayer: 2,
		ExpireBudget:        1,
		CompactBudget:       1,
	}
	tight := impl.NewFriendReferralLedger(cfg)
	mustRegisterChannel(t, tight, "ch-1", "Feed", 10)
	mustRegisterChannel(t, tight, "ch-2", "Mail", 20)
	if _, err := tight.RegisterChannel(impl.Channel{ChannelID: "ch-3", Name: "Other", Reward: 30}); !errors.Is(err, impl.ErrChannelLimit) {
		t.Fatalf("RegisterChannel past the channel budget = %v, want ErrChannelLimit", err)
	}
	mustRegisterPlayer(t, tight, "p-1")
	mustRegisterPlayer(t, tight, "p-2")
	if _, err := tight.RegisterPlayer("p-3"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("RegisterPlayer past the player budget = %v, want ErrPlayerLimit", err)
	}
	if got := tight.Stats().Channels; got != 2 {
		t.Fatalf("Channels = %d, want 2", got)
	}
	if got := tight.Stats().Players; got != 2 {
		t.Fatalf("Players = %d, want 2", got)
	}
}

func TestCreateInvitationIndexesChannelAndInvitee(t *testing.T) {
	l := newReferralLedger(t)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	mustRegisterChannel(t, l, "ch-2", "Mail", 50)
	mustRegisterPlayer(t, l, "alice")
	mustRegisterPlayer(t, l, "bob")
	mustRegisterPlayer(t, l, "carol")
	mustRegisterPlayer(t, l, "dave")
	first := mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	if first.InvitationID != "inv-1" || first.InviterID != "alice" || first.InviteeID != "bob" || first.ChannelID != "ch-1" {
		t.Fatalf("first invitation = %+v, want alice referring bob over ch-1", first)
	}
	if first.State != impl.InvitationPending || first.Sequence != 7 || first.SettleSequence != 0 {
		t.Fatalf("first invitation = %+v, want a pending invitation at sequence 7", first)
	}
	if stored, ok := l.InvitationOf("bob"); !ok || stored.InvitationID != "inv-1" {
		t.Fatalf("InvitationOf(bob) = %+v/%v, want inv-1", stored, ok)
	}
	if got := l.InvitationsOf("alice"); len(got) != 1 || got[0].InvitationID != "inv-1" {
		t.Fatalf("InvitationsOf(alice) = %+v, want inv-1", got)
	}
	if got := l.ChannelInvitations("ch-1"); len(got) != 1 || got[0].InvitationID != "inv-1" {
		t.Fatalf("ChannelInvitations(ch-1) = %+v, want inv-1", got)
	}
	if got := l.PendingInvitations("ch-1"); got != 1 {
		t.Fatalf("PendingInvitations(ch-1) = %d, want 1", got)
	}
	second := mustCreateInvitation(t, l, "inv-2", "alice", "carol", "ch-2")
	if second.Sequence != 8 {
		t.Fatalf("second invitation sequence = %d, want 8", second.Sequence)
	}
	if player, ok := l.Player("alice"); !ok || player.Invited != 2 {
		t.Fatalf("Player(alice) = %+v/%v, want two invitations", player, ok)
	}
	if got := l.PendingInvitations("ch-2"); got != 1 {
		t.Fatalf("PendingInvitations(ch-2) = %d, want 1", got)
	}
	mustCreateInvitation(t, l, "inv-3", "bob", "dave", "ch-1")
	if got := l.ChannelInvitations("ch-1"); len(got) != 2 || got[0].InvitationID != "inv-1" || got[1].InvitationID != "inv-3" {
		t.Fatalf("ChannelInvitations(ch-1) = %+v, want inv-1 then inv-3", got)
	}
	if got := l.PendingInvitations("ch-1"); got != 2 {
		t.Fatalf("PendingInvitations(ch-1) = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.Channels != 2 || stats.Players != 4 || stats.Invitations != 3 || stats.Pending != 3 {
		t.Fatalf("Stats() = %+v, want three pending invitations over four players", stats)
	}
}

func TestCreateInvitationRejectsInvalid(t *testing.T) {
	cfg := referralTestConfig()
	cfg.MaxInvitesPerPlayer = 2
	l := impl.NewFriendReferralLedger(cfg)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	mustRegisterChannel(t, l, "ch-2", "Mail", 50)
	if _, err := l.SetChannelActive("ch-2", false); err != nil {
		t.Fatalf("SetChannelActive(ch-2, false): %v", err)
	}
	mustRegisterPlayer(t, l, "alice")
	mustRegisterPlayer(t, l, "bob")
	mustRegisterPlayer(t, l, "carol")
	mustRegisterPlayer(t, l, "dave")
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	if _, err := l.CreateInvitation("", "alice", "dave", "ch-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateInvitation with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateInvitation("inv-x", "", "dave", "ch-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateInvitation with an empty inviter = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateInvitation("inv-x", "alice", "", "ch-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateInvitation with an empty invitee = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateInvitation("inv-x", "alice", "alice", "ch-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateInvitation with the same inviter and invitee = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.CreateInvitation("inv-x", "ghost", "dave", "ch-1"); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("CreateInvitation with an unknown inviter = %v, want ErrPlayerMissing", err)
	}
	if _, err := l.CreateInvitation("inv-x", "alice", "ghost", "ch-1"); !errors.Is(err, impl.ErrPlayerMissing) {
		t.Fatalf("CreateInvitation with an unknown invitee = %v, want ErrPlayerMissing", err)
	}
	if _, err := l.CreateInvitation("inv-x", "alice", "dave", "ch-ghost"); !errors.Is(err, impl.ErrChannelMissing) {
		t.Fatalf("CreateInvitation over an unknown channel = %v, want ErrChannelMissing", err)
	}
	if _, err := l.CreateInvitation("inv-x", "alice", "dave", "ch-2"); !errors.Is(err, impl.ErrChannelInactive) {
		t.Fatalf("CreateInvitation over an inactive channel = %v, want ErrChannelInactive", err)
	}
	if _, err := l.CreateInvitation("inv-1", "bob", "dave", "ch-1"); !errors.Is(err, impl.ErrInvitationExists) {
		t.Fatalf("duplicate CreateInvitation = %v, want ErrInvitationExists", err)
	}
	if _, err := l.CreateInvitation("inv-x", "carol", "bob", "ch-1"); !errors.Is(err, impl.ErrInviteeReferenced) {
		t.Fatalf("CreateInvitation for a referenced invitee = %v, want ErrInviteeReferenced", err)
	}
	mustCreateInvitation(t, l, "inv-2", "alice", "carol", "ch-1")
	if _, err := l.CreateInvitation("inv-x", "alice", "dave", "ch-1"); !errors.Is(err, impl.ErrInviterLimit) {
		t.Fatalf("CreateInvitation past the inviter budget = %v, want ErrInviterLimit", err)
	}
	if got := l.Stats().Invitations; got != 2 {
		t.Fatalf("Invitations after rejected calls = %d, want 2", got)
	}
	if got := l.PendingInvitations("ch-1"); got != 2 {
		t.Fatalf("PendingInvitations(ch-1) = %d, want 2", got)
	}
}

func TestAcceptMovesPendingInvitation(t *testing.T) {
	l := newReferralLedger(t)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	mustRegisterPlayer(t, l, "alice")
	mustRegisterPlayer(t, l, "bob")
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	accepted := mustAcceptInvitation(t, l, "inv-1")
	if accepted.State != impl.InvitationAccepted || accepted.Sequence != 4 || accepted.SettleSequence != 0 {
		t.Fatalf("Accept(inv-1) = %+v, want an accepted invitation at sequence 4", accepted)
	}
	if got := l.PendingInvitations("ch-1"); got != 0 {
		t.Fatalf("PendingInvitations(ch-1) after accept = %d, want 0", got)
	}
	if got := l.Stats().Accepted; got != 1 {
		t.Fatalf("Accepted = %d, want 1", got)
	}
	if got := l.Stats().Pending; got != 0 {
		t.Fatalf("Pending = %d, want 0", got)
	}
	if _, err := l.Accept("inv-1"); !errors.Is(err, impl.ErrInvitationState) {
		t.Fatalf("repeated Accept = %v, want ErrInvitationState", err)
	}
	if _, err := l.Accept("inv-ghost"); !errors.Is(err, impl.ErrInvitationMissing) {
		t.Fatalf("Accept(unknown) = %v, want ErrInvitationMissing", err)
	}
	if _, err := l.Accept(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Accept(empty) = %v, want ErrInvalidArgument", err)
	}
}

func TestSettlePaysRewardOncePerInvitation(t *testing.T) {
	l := newReferralLedger(t)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	mustRegisterPlayer(t, l, "alice")
	mustRegisterPlayer(t, l, "bob")
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	mustAcceptInvitation(t, l, "inv-1")
	settlement := mustSettleInvitation(t, l, "inv-1")
	if settlement.InvitationID != "inv-1" || settlement.InviterID != "alice" || settlement.InviteeID != "bob" {
		t.Fatalf("Settle(inv-1) = %+v, want alice paid for bob", settlement)
	}
	if settlement.ChannelID != "ch-1" || settlement.Amount != 100 || settlement.Sequence != 6 {
		t.Fatalf("Settle(inv-1) = %+v, want amount 100 over ch-1 at sequence 6", settlement)
	}
	invitation, ok := l.Invitation("inv-1")
	if !ok || invitation.State != impl.InvitationSettled || invitation.SettleSequence != 6 {
		t.Fatalf("Invitation(inv-1) = %+v/%v, want the settled invitation", invitation, ok)
	}
	if got := l.InviterReward("alice"); got != 100 {
		t.Fatalf("InviterReward(alice) = %d, want 100", got)
	}
	if got := l.ChannelReward("ch-1"); got != 100 {
		t.Fatalf("ChannelReward(ch-1) = %d, want 100", got)
	}
	if player, ok := l.Player("alice"); !ok || player.Settled != 1 || player.Reward != 100 {
		t.Fatalf("Player(alice) = %+v/%v, want one settlement worth 100", player, ok)
	}
	if got := l.PlayerSettledCount("alice"); got != 1 {
		t.Fatalf("PlayerSettledCount(alice) = %d, want 1", got)
	}
	if got := l.ChannelSettledCount("ch-1"); got != 1 {
		t.Fatalf("ChannelSettledCount(ch-1) = %d, want 1", got)
	}
	if record, ok := l.SettlementOf("inv-1"); !ok || record.Amount != 100 {
		t.Fatalf("SettlementOf(inv-1) = %+v/%v, want the settlement", record, ok)
	}
	if got := l.SettlementsOf("alice"); len(got) != 1 || got[0].InvitationID != "inv-1" {
		t.Fatalf("SettlementsOf(alice) = %+v, want inv-1", got)
	}
	if got := l.ChannelSettlements("ch-1"); len(got) != 1 || got[0].InvitationID != "inv-1" {
		t.Fatalf("ChannelSettlements(ch-1) = %+v, want inv-1", got)
	}
	stats := l.Stats()
	if stats.Settled != 1 || stats.Accepted != 0 || stats.Pending != 0 || stats.RewardsTotal != 100 {
		t.Fatalf("Stats() = %+v, want one settlement worth 100", stats)
	}
	if _, err := l.Settle("inv-1"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("repeated Settle = %v, want ErrAlreadySettled", err)
	}
	if got := l.InviterReward("alice"); got != 100 {
		t.Fatalf("InviterReward(alice) after rejected settle = %d, want 100", got)
	}
}

func TestSettleRejectsPendingExpiredAndUnknown(t *testing.T) {
	l := newReferralLedger(t)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	for _, playerID := range []string{"alice", "bob", "carol", "dave", "erin"} {
		mustRegisterPlayer(t, l, playerID)
	}
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	if _, err := l.Settle("inv-1"); !errors.Is(err, impl.ErrInvitationState) {
		t.Fatalf("Settle(pending) = %v, want ErrInvitationState", err)
	}
	mustCreateInvitation(t, l, "inv-2", "alice", "carol", "ch-1")
	if _, err := l.ExpireBefore(8); err != nil {
		t.Fatalf("ExpireBefore(8): %v", err)
	}
	if _, err := l.Settle("inv-2"); !errors.Is(err, impl.ErrInvitationState) {
		t.Fatalf("Settle(expired) = %v, want ErrInvitationState", err)
	}
	mustCreateInvitation(t, l, "inv-3", "alice", "dave", "ch-1")
	mustAcceptInvitation(t, l, "inv-3")
	mustSettleInvitation(t, l, "inv-3")
	if _, err := l.Settle("inv-3"); !errors.Is(err, impl.ErrAlreadySettled) {
		t.Fatalf("repeated Settle = %v, want ErrAlreadySettled", err)
	}
	mustCreateInvitation(t, l, "inv-4", "alice", "erin", "ch-1")
	mustAcceptInvitation(t, l, "inv-4")
	if _, err := l.ExpireBefore(10); err != nil {
		t.Fatalf("ExpireBefore(10): %v", err)
	}
	if invitation, ok := l.Invitation("inv-4"); !ok || invitation.State != impl.InvitationAccepted {
		t.Fatalf("Invitation(inv-4) = %+v/%v, want the accepted invitation to survive expiry", invitation, ok)
	}
	mustSettleInvitation(t, l, "inv-4")
	if _, err := l.Settle("inv-ghost"); !errors.Is(err, impl.ErrInvitationMissing) {
		t.Fatalf("Settle(unknown) = %v, want ErrInvitationMissing", err)
	}
	stats := l.Stats()
	if stats.Settled != 2 || stats.Expired != 2 || stats.Pending != 0 {
		t.Fatalf("Stats() = %+v, want two settled and two expired invitations", stats)
	}
}

func TestExpireBeforeReleasesPendingWithinBudget(t *testing.T) {
	cfg := referralTestConfig()
	cfg.ExpireBudget = 2
	l := impl.NewFriendReferralLedger(cfg)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	for _, playerID := range []string{"alice", "bob", "carol", "dave", "erin"} {
		mustRegisterPlayer(t, l, playerID)
	}
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	second := mustCreateInvitation(t, l, "inv-2", "alice", "carol", "ch-1")
	third := mustCreateInvitation(t, l, "inv-3", "alice", "dave", "ch-1")
	firstReport, err := l.ExpireBefore(second.Sequence)
	if err != nil {
		t.Fatalf("ExpireBefore(first): %v", err)
	}
	if firstReport.Examined != 2 || firstReport.Expired != 2 || firstReport.Remaining != 1 || firstReport.BudgetLeft != 0 {
		t.Fatalf("first expiry = %+v, want two expired and one remaining", firstReport)
	}
	if invitation, ok := l.Invitation("inv-1"); !ok || invitation.State != impl.InvitationExpired {
		t.Fatalf("Invitation(inv-1) = %+v/%v, want expired", invitation, ok)
	}
	if invitation, ok := l.Invitation("inv-2"); !ok || invitation.State != impl.InvitationExpired {
		t.Fatalf("Invitation(inv-2) = %+v/%v, want expired", invitation, ok)
	}
	if invitation, ok := l.Invitation("inv-3"); !ok || invitation.State != impl.InvitationPending {
		t.Fatalf("Invitation(inv-3) = %+v/%v, want still pending", invitation, ok)
	}
	secondReport, err := l.ExpireBefore(third.Sequence)
	if err != nil {
		t.Fatalf("ExpireBefore(second): %v", err)
	}
	if secondReport.Examined != 1 || secondReport.Expired != 1 || secondReport.Remaining != 0 || secondReport.BudgetLeft != 1 {
		t.Fatalf("second expiry = %+v, want the last pending invitation expired", secondReport)
	}
	mustCreateInvitation(t, l, "inv-4", "alice", "erin", "ch-1")
	mustAcceptInvitation(t, l, "inv-4")
	acceptedReport, err := l.ExpireBefore(11)
	if err != nil {
		t.Fatalf("ExpireBefore(accepted): %v", err)
	}
	if acceptedReport.Examined != 0 || acceptedReport.Expired != 0 || acceptedReport.Remaining != 0 {
		t.Fatalf("expiry over accepted invitations = %+v, want an empty pass", acceptedReport)
	}
	mustSettleInvitation(t, l, "inv-4")
	if _, err := l.ExpireBefore(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ExpireBefore(0) = %v, want ErrInvalidArgument", err)
	}
	stats := l.Stats()
	if stats.Expired != 3 || stats.Settled != 1 || stats.RewardsTotal != 100 {
		t.Fatalf("Stats() = %+v, want three expired and one settled", stats)
	}
}

func TestInvitationCapacityLimits(t *testing.T) {
	cfg := impl.Config{
		MaxChannels:         2,
		MaxPlayers:          6,
		MaxInvitations:      3,
		MaxInvitesPerPlayer: 2,
		ExpireBudget:        1,
		CompactBudget:       1,
	}
	l := impl.NewFriendReferralLedger(cfg)
	mustRegisterChannel(t, l, "ch-1", "Feed", 10)
	for _, playerID := range []string{"alice", "bob", "carol", "dave", "erin"} {
		mustRegisterPlayer(t, l, playerID)
	}
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	mustCreateInvitation(t, l, "inv-2", "alice", "carol", "ch-1")
	if _, err := l.CreateInvitation("inv-3", "alice", "dave", "ch-1"); !errors.Is(err, impl.ErrInviterLimit) {
		t.Fatalf("CreateInvitation past the inviter budget = %v, want ErrInviterLimit", err)
	}
	mustCreateInvitation(t, l, "inv-3", "bob", "dave", "ch-1")
	if _, err := l.CreateInvitation("inv-4", "bob", "erin", "ch-1"); !errors.Is(err, impl.ErrInvitationLimit) {
		t.Fatalf("CreateInvitation past the invitation budget = %v, want ErrInvitationLimit", err)
	}
	if got := l.Stats().Invitations; got != 3 {
		t.Fatalf("Invitations = %d, want 3", got)
	}
	if got := l.InvitationsOf("alice"); len(got) != 2 {
		t.Fatalf("InvitationsOf(alice) = %+v, want two invitations", got)
	}
	if player, ok := l.Player("alice"); !ok || player.Invited != 2 {
		t.Fatalf("Player(alice) = %+v/%v, want two invitations", player, ok)
	}
}

func TestCompactRemovesExpiredWithinBudget(t *testing.T) {
	cfg := referralTestConfig()
	cfg.CompactBudget = 1
	l := impl.NewFriendReferralLedger(cfg)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	for _, playerID := range []string{"alice", "bob", "carol", "dave", "erin", "frank"} {
		mustRegisterPlayer(t, l, playerID)
	}
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	mustCreateInvitation(t, l, "inv-2", "alice", "carol", "ch-1")
	third := mustCreateInvitation(t, l, "inv-3", "alice", "dave", "ch-1")
	if _, err := l.ExpireBefore(third.Sequence); err != nil {
		t.Fatalf("ExpireBefore(inv-3): %v", err)
	}
	first, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact(first): %v", err)
	}
	if first.Removed != 1 || first.Remaining != 2 {
		t.Fatalf("first Compact = %+v, want one removed and two remaining", first)
	}
	if got := l.LastCompact(); got != first {
		t.Fatalf("LastCompact() = %+v, want the first pass", got)
	}
	if _, ok := l.Invitation("inv-1"); ok {
		t.Fatal("Invitation(inv-1) survived the first compaction pass")
	}
	if _, ok := l.InvitationOf("bob"); ok {
		t.Fatal("InvitationOf(bob) still reports the removed invitation")
	}
	if player, ok := l.Player("alice"); !ok || player.Invited != 2 {
		t.Fatalf("Player(alice) after first compact = %+v/%v, want two live invitations", player, ok)
	}
	if got := l.Stats().Invitations; got != 2 {
		t.Fatalf("Invitations after first compact = %d, want 2", got)
	}
	mustCreateInvitation(t, l, "inv-4", "alice", "bob", "ch-1")
	if got := l.PendingInvitations("ch-1"); got != 1 {
		t.Fatalf("PendingInvitations(ch-1) after reuse = %d, want 1", got)
	}
	second, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact(second): %v", err)
	}
	if second.Removed != 1 || second.Remaining != 1 {
		t.Fatalf("second Compact = %+v, want one removed and one remaining", second)
	}
	thirdReport, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact(third): %v", err)
	}
	if thirdReport.Removed != 1 || thirdReport.Remaining != 0 {
		t.Fatalf("third Compact = %+v, want the last expired invitation removed", thirdReport)
	}
	fourth, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact(fourth): %v", err)
	}
	if fourth.Removed != 0 || fourth.Remaining != 0 {
		t.Fatalf("fourth Compact = %+v, want an empty pass", fourth)
	}
	mustCreateInvitation(t, l, "inv-5", "alice", "erin", "ch-1")
	mustAcceptInvitation(t, l, "inv-5")
	mustSettleInvitation(t, l, "inv-5")
	mustCreateInvitation(t, l, "inv-6", "alice", "frank", "ch-1")
	if _, err := l.ExpireBefore(20); err != nil {
		t.Fatalf("ExpireBefore(20): %v", err)
	}
	if _, err := l.Compact(); err != nil {
		t.Fatalf("Compact(settled first): %v", err)
	}
	if _, err := l.Compact(); err != nil {
		t.Fatalf("Compact(settled second): %v", err)
	}
	if invitation, ok := l.Invitation("inv-5"); !ok || invitation.State != impl.InvitationSettled {
		t.Fatalf("Invitation(inv-5) = %+v/%v, want the settled invitation preserved", invitation, ok)
	}
	if _, ok := l.SettlementOf("inv-5"); !ok {
		t.Fatal("SettlementOf(inv-5) disappeared with compaction")
	}
	if _, ok := l.Invitation("inv-6"); ok {
		t.Fatal("Invitation(inv-6) survived the expired compaction")
	}
	if got := l.Stats().Reclaimed; got != 5 {
		t.Fatalf("Reclaimed = %d, want 5", got)
	}
}

func TestSnapshotRestorePreservesInvitations(t *testing.T) {
	l := newReferralLedger(t)
	mustRegisterChannel(t, l, "ch-1", "Feed", 100)
	mustRegisterChannel(t, l, "ch-2", "Mail", 50)
	for _, playerID := range []string{"alice", "bob", "carol", "dave", "erin"} {
		mustRegisterPlayer(t, l, playerID)
	}
	mustCreateInvitation(t, l, "inv-1", "alice", "bob", "ch-1")
	mustAcceptInvitation(t, l, "inv-1")
	mustCreateInvitation(t, l, "inv-2", "alice", "carol", "ch-1")
	mustAcceptInvitation(t, l, "inv-2")
	mustSettleInvitation(t, l, "inv-2")
	third := mustCreateInvitation(t, l, "inv-3", "alice", "dave", "ch-1")
	if _, err := l.ExpireBefore(third.Sequence); err != nil {
		t.Fatalf("ExpireBefore(inv-3): %v", err)
	}
	mustCreateInvitation(t, l, "inv-4", "bob", "erin", "ch-2")
	sequence := l.Sequence()
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	fresh := impl.NewFriendReferralLedger(impl.Config{
		MaxChannels:         1,
		MaxPlayers:          1,
		MaxInvitations:      1,
		MaxInvitesPerPlayer: 1,
		ExpireBudget:        1,
		CompactBudget:       1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != referralTestConfig() {
		t.Fatalf("Config() after restore = %+v, want the snapshotted bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Sequence(); got != sequence {
		t.Fatalf("Sequence() after restore = %d, want %d", got, sequence)
	}
	if got := len(fresh.Channels()); got != 2 {
		t.Fatalf("Channels() after restore has %d channels, want 2", got)
	}
	if channel, ok := fresh.Channel("ch-1"); !ok || channel.Reward != 100 || !channel.Active {
		t.Fatalf("Channel(ch-1) after restore = %+v/%v, want the active channel worth 100", channel, ok)
	}
	if player, ok := fresh.Player("alice"); !ok || player.Invited != 3 || player.Settled != 1 || player.Reward != 100 {
		t.Fatalf("Player(alice) after restore = %+v/%v, want three invitations and one settlement", player, ok)
	}
	if player, ok := fresh.Player("bob"); !ok || player.Invited != 1 {
		t.Fatalf("Player(bob) after restore = %+v/%v, want one invitation", player, ok)
	}
	for _, check := range []struct {
		invitationID string
		state        string
	}{
		{"inv-1", impl.InvitationAccepted},
		{"inv-2", impl.InvitationSettled},
		{"inv-3", impl.InvitationExpired},
		{"inv-4", impl.InvitationPending},
	} {
		invitation, ok := fresh.Invitation(check.invitationID)
		if !ok || invitation.State != check.state {
			t.Fatalf("Invitation(%s) after restore = %+v/%v, want state %s", check.invitationID, invitation, ok, check.state)
		}
	}
	if settlement, ok := fresh.SettlementOf("inv-2"); !ok || settlement.Amount != 100 {
		t.Fatalf("SettlementOf(inv-2) after restore = %+v/%v, want amount 100", settlement, ok)
	}
	if got := fresh.InviterReward("alice"); got != 100 {
		t.Fatalf("InviterReward(alice) after restore = %d, want 100", got)
	}
	if got := fresh.ChannelReward("ch-1"); got != 100 {
		t.Fatalf("ChannelReward(ch-1) after restore = %d, want 100", got)
	}
	if got := fresh.ChannelSettledCount("ch-1"); got != 1 {
		t.Fatalf("ChannelSettledCount(ch-1) after restore = %d, want 1", got)
	}
	if got := fresh.PendingInvitations("ch-1"); got != 0 {
		t.Fatalf("PendingInvitations(ch-1) after restore = %d, want 0", got)
	}
	if got := fresh.PendingInvitations("ch-2"); got != 1 {
		t.Fatalf("PendingInvitations(ch-2) after restore = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Invitations != 4 || stats.Pending != 1 || stats.Accepted != 1 || stats.Settled != 1 || stats.Expired != 1 {
		t.Fatalf("Stats() after restore = %+v, want one invitation of each live state", stats)
	}
	if stats.RewardsTotal != 100 {
		t.Fatalf("RewardsTotal after restore = %d, want 100", stats.RewardsTotal)
	}
	mustSettleInvitation(t, fresh, "inv-1")
	if got := fresh.InviterReward("alice"); got != 200 {
		t.Fatalf("InviterReward(alice) after a resumed settlement = %d, want 200", got)
	}
	mustAcceptInvitation(t, fresh, "inv-4")
	mustSettleInvitation(t, fresh, "inv-4")
	if got := fresh.InviterReward("bob"); got != 50 {
		t.Fatalf("InviterReward(bob) after settling inv-4 = %d, want 50", got)
	}
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) = %v, want ErrBadSnapshot", err)
	}
	if invitation, ok := fresh.Invitation("inv-4"); !ok || invitation.State != impl.InvitationSettled {
		t.Fatalf("Invitation(inv-4) after rejected restore = %+v/%v, want the settled invitation", invitation, ok)
	}
	if err := fresh.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) = %v, want ErrBadSnapshot", err)
	}
	if got := fresh.ChannelReward("ch-2"); got != 50 {
		t.Fatalf("ChannelReward(ch-2) after rejected restores = %d, want 50", got)
	}
}

func TestConcurrentSettleDistinctInvitations(t *testing.T) {
	l := newReferralLedger(t)
	mustRegisterChannel(t, l, "ch-1", "Feed", 10)
	mustRegisterPlayer(t, l, "alice")
	const count = 6
	for i := 0; i < count; i++ {
		inviteeID := fmt.Sprintf("guest-%d", i)
		mustRegisterPlayer(t, l, inviteeID)
		mustCreateInvitation(t, l, fmt.Sprintf("inv-%d", i), "alice", inviteeID, "ch-1")
		mustAcceptInvitation(t, l, fmt.Sprintf("inv-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			settlement, err := l.Settle(fmt.Sprintf("inv-%d", index))
			if err != nil {
				failures <- fmt.Errorf("Settle(inv-%d): %w", index, err)
				return
			}
			if settlement.Amount != 10 || settlement.InvitationID != fmt.Sprintf("inv-%d", index) {
				failures <- fmt.Errorf("Settle(inv-%d) = %+v, want the matching reward", index, settlement)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent settle: %v", err)
	}
	if got := l.InviterReward("alice"); got != 60 {
		t.Fatalf("InviterReward(alice) = %d, want 60", got)
	}
	if got := l.PlayerSettledCount("alice"); got != count {
		t.Fatalf("PlayerSettledCount(alice) = %d, want %d", got, count)
	}
	if got := l.ChannelSettledCount("ch-1"); got != count {
		t.Fatalf("ChannelSettledCount(ch-1) = %d, want %d", got, count)
	}
	if got := len(l.SettlementsOf("alice")); got != count {
		t.Fatalf("SettlementsOf(alice) has %d records, want %d", got, count)
	}
	if got := l.PendingInvitations("ch-1"); got != 0 {
		t.Fatalf("PendingInvitations(ch-1) = %d, want 0", got)
	}
	stats := l.Stats()
	if stats.Settled != count || stats.RewardsTotal != 60 || stats.Accepted != 0 {
		t.Fatalf("Stats() = %+v, want six settlements worth 60", stats)
	}
}
