package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-party-invite-roster"
)

func testRosterConfig() impl.RosterConfig {
	return impl.RosterConfig{
		MaxParties: 8,
		MaxMembers: 4,
		MaxInvites: 4,
	}
}

func newTestRoster(t *testing.T, cfg impl.RosterConfig) *impl.PartyRoster {
	t.Helper()
	return impl.NewPartyRoster(cfg)
}

func createParty(t *testing.T, r *impl.PartyRoster, id, leader string) impl.Party {
	t.Helper()
	party, err := r.CreateParty(id, leader)
	if err != nil {
		t.Fatalf("CreateParty(%q) failed: %v", id, err)
	}
	return party
}

func invitePlayer(t *testing.T, r *impl.PartyRoster, partyID, player string, expireAt int64) impl.Invite {
	t.Helper()
	invite, err := r.Invite(partyID, player, expireAt)
	if err != nil {
		t.Fatalf("Invite(%q) failed: %v", partyID, err)
	}
	return invite
}

func TestNewRosterStartsEmpty(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	if got := r.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := len(r.Parties()); got != 0 {
		t.Fatalf("len(Parties()) = %d, want 0", got)
	}
	party := createParty(t, r, "party-1", "alice")
	if party.ID != "party-1" || party.Leader != "alice" || party.Size != 1 || party.State != impl.PartyOpen || party.Generation == 0 {
		t.Fatalf("party = %+v, want an open party led by alice", party)
	}
	if got, ok := r.PlayerParty("alice"); !ok || got != "party-1" {
		t.Fatalf("PlayerParty(alice) = %q/%v, want party-1", got, ok)
	}
	if stats := r.Stats(); stats.Parties != 1 || stats.Open != 1 || stats.Members != 1 {
		t.Fatalf("stats = %+v, want one open party holding one member", stats)
	}
}

func TestConfigureReplacesRosterLimits(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	cfg := impl.RosterConfig{MaxParties: 12, MaxMembers: 8, MaxInvites: 10}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		createParty(t, r, fmt.Sprintf("party-cfg-%d", i), fmt.Sprintf("leader-%d", i))
	}
	if got := r.Usage(); got != 10 {
		t.Fatalf("Usage() = %d, want 10 parties under the new limits", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	cases := []impl.RosterConfig{
		{MaxParties: 0, MaxMembers: 4, MaxInvites: 4},
		{MaxParties: 8, MaxMembers: 0, MaxInvites: 4},
		{MaxParties: 8, MaxMembers: 4, MaxInvites: 0},
	}
	for i, cfg := range cases {
		if err := r.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := r.Config(); got != testRosterConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestCreatePartyRecordsLeader(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	party := createParty(t, r, "party-a", "alice")
	if party.Size != 1 || party.State != impl.PartyOpen {
		t.Fatalf("party = %+v, want one open member", party)
	}
	if members := r.Members("party-a"); len(members) != 1 || members[0] != "alice" {
		t.Fatalf("Members() = %v, want [alice]", members)
	}
	if got := r.PartySize("party-a"); got != 1 {
		t.Fatalf("PartySize() = %d, want 1", got)
	}
	if got := r.State("party-a"); got != impl.PartyOpen {
		t.Fatalf("State() = %q, want open", got)
	}
}

func TestInviteAndAcceptAddsMember(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	invite := invitePlayer(t, r, "party-a", "bob", 500)
	if invite.State != impl.InvitePending || invite.PartyID != "party-a" || invite.PlayerID != "bob" {
		t.Fatalf("invite = %+v, want a pending invite for bob", invite)
	}
	party, err := r.AcceptInvite("party-a", "bob", 100)
	if err != nil {
		t.Fatalf("AcceptInvite failed: %v", err)
	}
	if party.Size != 2 {
		t.Fatalf("party = %+v, want two members", party)
	}
	if got, ok := r.PlayerParty("bob"); !ok || got != "party-a" {
		t.Fatalf("PlayerParty(bob) = %q/%v, want party-a", got, ok)
	}
	if members := r.Members("party-a"); len(members) != 2 || members[1] != "bob" {
		t.Fatalf("Members() = %v, want [alice bob]", members)
	}
	if got := r.PendingInvites("party-a"); got != 0 {
		t.Fatalf("PendingInvites() = %d, want 0", got)
	}
	if stats := r.Stats(); stats.Accepted != 1 || stats.Members != 2 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one accepted invite", stats)
	}
}

func TestTransferLeaderAndKick(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	invitePlayer(t, r, "party-a", "bob", 500)
	if _, err := r.AcceptInvite("party-a", "bob", 100); err != nil {
		t.Fatalf("AcceptInvite failed: %v", err)
	}
	party, err := r.TransferLeader("party-a", "bob")
	if err != nil {
		t.Fatalf("TransferLeader failed: %v", err)
	}
	if party.Leader != "bob" {
		t.Fatalf("party = %+v, want bob as leader", party)
	}
	party, err = r.Kick("party-a", "alice")
	if err != nil {
		t.Fatalf("Kick failed: %v", err)
	}
	if party.Size != 1 {
		t.Fatalf("party = %+v, want one member after kick", party)
	}
	if _, ok := r.PlayerParty("alice"); ok {
		t.Fatalf("alice still indexed to a party after being kicked")
	}
}

func TestDisbandClearsRosterAndInvites(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	invitePlayer(t, r, "party-a", "bob", 500)
	invitePlayer(t, r, "party-a", "carol", 500)
	before := r.Generation("party-a")
	party, err := r.DisbandParty("party-a")
	if err != nil {
		t.Fatalf("DisbandParty failed: %v", err)
	}
	if party.State != impl.PartyDisbanded || party.Size != 0 || party.Generation <= before {
		t.Fatalf("party = %+v, want a disbanded party with a newer generation", party)
	}
	if _, ok := r.PlayerParty("alice"); ok {
		t.Fatalf("leader still indexed after disband")
	}
	if got := r.PendingInvites("party-a"); got != 0 {
		t.Fatalf("PendingInvites() = %d, want 0", got)
	}
	if stats := r.Stats(); stats.Disbanded != 1 || stats.Members != 0 {
		t.Fatalf("stats = %+v, want one disbanded party and no members", stats)
	}
}

func TestCreateRejectsDuplicatePartyAndInvite(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	if _, err := r.CreateParty("party-a", "bob"); !errors.Is(err, impl.ErrPartyExists) {
		t.Fatalf("duplicate party error = %v, want ErrPartyExists", err)
	}
	invitePlayer(t, r, "party-a", "bob", 500)
	if _, err := r.Invite("party-a", "bob", 600); !errors.Is(err, impl.ErrInviteExists) {
		t.Fatalf("duplicate invite error = %v, want ErrInviteExists", err)
	}
	if got := r.PendingInvites("party-a"); got != 1 {
		t.Fatalf("PendingInvites() = %d, want 1", got)
	}
}

func TestAcceptRejectsExpiredInvite(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	invitePlayer(t, r, "party-a", "bob", 100)
	if _, err := r.AcceptInvite("party-a", "bob", 200); !errors.Is(err, impl.ErrInviteExpired) {
		t.Fatalf("expired invite error = %v, want ErrInviteExpired", err)
	}
	if _, ok := r.PlayerParty("bob"); ok {
		t.Fatalf("bob joined a party with an expired invite")
	}
	if got := r.Stats().Expired; got != 1 {
		t.Fatalf("Stats().Expired = %d, want 1", got)
	}
}

func TestInviteRejectsPlayerAlreadyInParty(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	createParty(t, r, "party-b", "bob")
	if _, err := r.Invite("party-a", "bob", 500); !errors.Is(err, impl.ErrPlayerInParty) {
		t.Fatalf("player in party error = %v, want ErrPlayerInParty", err)
	}
	invitePlayer(t, r, "party-a", "carol", 500)
	if _, err := r.AcceptInvite("party-a", "carol", 100); err != nil {
		t.Fatalf("AcceptInvite failed: %v", err)
	}
	if _, err := r.Invite("party-b", "carol", 500); !errors.Is(err, impl.ErrPlayerInParty) {
		t.Fatalf("joined player invite error = %v, want ErrPlayerInParty", err)
	}
}

func TestMemberCapEnforced(t *testing.T) {
	cfg := testRosterConfig()
	cfg.MaxMembers = 2
	r := newTestRoster(t, cfg)
	createParty(t, r, "party-a", "alice")
	invitePlayer(t, r, "party-a", "bob", 500)
	if _, err := r.AcceptInvite("party-a", "bob", 100); err != nil {
		t.Fatalf("AcceptInvite failed: %v", err)
	}
	invitePlayer(t, r, "party-a", "carol", 500)
	if _, err := r.AcceptInvite("party-a", "carol", 100); !errors.Is(err, impl.ErrPartyFull) {
		t.Fatalf("full party error = %v, want ErrPartyFull", err)
	}
	if got := r.PartySize("party-a"); got != 2 {
		t.Fatalf("PartySize() = %d, want 2", got)
	}
}

func TestPartyAndInviteCapacityEnforced(t *testing.T) {
	cfg := testRosterConfig()
	cfg.MaxParties = 2
	cfg.MaxInvites = 2
	r := newTestRoster(t, cfg)
	createParty(t, r, "party-a", "alice")
	createParty(t, r, "party-b", "bob")
	if _, err := r.CreateParty("party-c", "carol"); !errors.Is(err, impl.ErrPartyCap) {
		t.Fatalf("party over capacity error = %v, want ErrPartyCap", err)
	}
	invitePlayer(t, r, "party-a", "carol", 500)
	invitePlayer(t, r, "party-a", "dave", 500)
	if _, err := r.Invite("party-a", "eve", 500); !errors.Is(err, impl.ErrInviteCap) {
		t.Fatalf("invite over capacity error = %v, want ErrInviteCap", err)
	}
	if got := r.PendingInvites("party-a"); got != 2 {
		t.Fatalf("PendingInvites() = %d, want 2", got)
	}
}

func TestSnapshotRestoresMembersAndInvites(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	invitePlayer(t, r, "party-a", "bob", 500)
	if _, err := r.AcceptInvite("party-a", "bob", 100); err != nil {
		t.Fatalf("AcceptInvite failed: %v", err)
	}
	invitePlayer(t, r, "party-a", "carol", 700)
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPartyRoster(testRosterConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if members := restored.Members("party-a"); len(members) != 2 || members[1] != "bob" {
		t.Fatalf("restored members = %v, want [alice bob]", members)
	}
	if got, ok := restored.PlayerParty("bob"); !ok || got != "party-a" {
		t.Fatalf("restored player party = %q/%v, want party-a", got, ok)
	}
	if invite, ok := restored.InviteOf("party-a", "carol"); !ok || invite.State != impl.InvitePending || invite.ExpireAt != 700 {
		t.Fatalf("restored invite = %+v/%v, want the pending carol invite", invite, ok)
	}
	if _, err := restored.AcceptInvite("party-a", "carol", 100); err != nil {
		t.Fatalf("AcceptInvite after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newTestRoster(t, testRosterConfig())
	createParty(t, r, "party-a", "alice")
	invitePlayer(t, r, "party-a", "bob", 500)
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := r.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore([]byte("{not-party")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if members := r.Members("party-a"); len(members) != 1 || members[0] != "alice" {
		t.Fatalf("members after rejected restore = %v, want [alice]", members)
	}
}

func TestConcurrentCreatePartiesDifferentIDs(t *testing.T) {
	cfg := testRosterConfig()
	cfg.MaxParties = 16
	r := newTestRoster(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.CreateParty(fmt.Sprintf("party-c%02d", i), fmt.Sprintf("leader-%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("create party %d failed: %v", i, err)
		}
	}
	if got := r.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := r.Party(fmt.Sprintf("party-c%02d", i)); !ok {
			t.Fatalf("party %d missing after concurrent creation", i)
		}
	}
}
