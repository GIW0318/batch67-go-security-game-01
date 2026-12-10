package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-raid-lockout-ledger"
)

func testLockoutConfig() impl.LockoutConfig {
	return impl.LockoutConfig{
		MaxLockouts:     64,
		MaxRosters:      8,
		RosterCapacity:  2,
		MaxDifficulties: 3,
		ReclaimBudget:   16,
		LockoutTTL:      3,
	}
}

func newRaidLedger(t *testing.T) *impl.RaidLockoutLedger {
	t.Helper()
	return impl.NewRaidLockoutLedger(testLockoutConfig())
}

func reserveLockout(t *testing.T, ledger *impl.RaidLockoutLedger, playerID, raidID string, difficulty int, cycle uint64) impl.Lockout {
	t.Helper()
	lockout, err := ledger.Reserve(impl.LockoutRequest{
		PlayerID:   playerID,
		RaidID:     raidID,
		Difficulty: difficulty,
		Cycle:      cycle,
	})
	if err != nil {
		t.Fatalf("Reserve(%s, %s, %d, %d): %v", playerID, raidID, difficulty, cycle, err)
	}
	return lockout
}

func commitLockout(t *testing.T, ledger *impl.RaidLockoutLedger, lockoutID string, cycle uint64) impl.Lockout {
	t.Helper()
	lockout, err := ledger.Commit(lockoutID, cycle)
	if err != nil {
		t.Fatalf("Commit(%s, %d): %v", lockoutID, cycle, err)
	}
	return lockout
}

func createRoster(t *testing.T, ledger *impl.RaidLockoutLedger, rosterID, raidID string, difficulty int) impl.Roster {
	t.Helper()
	roster, err := ledger.CreateRoster(impl.RosterRequest{
		RosterID:   rosterID,
		RaidID:     raidID,
		Difficulty: difficulty,
	})
	if err != nil {
		t.Fatalf("CreateRoster(%s, %s, %d): %v", rosterID, raidID, difficulty, err)
	}
	return roster
}

func joinRoster(t *testing.T, ledger *impl.RaidLockoutLedger, rosterID, playerID string, cycle uint64) impl.Roster {
	t.Helper()
	roster, err := ledger.JoinRoster(rosterID, playerID, cycle)
	if err != nil {
		t.Fatalf("JoinRoster(%s, %s, %d): %v", rosterID, playerID, cycle, err)
	}
	return roster
}

func TestNewLedgerReportsEmptyState(t *testing.T) {
	ledger := newRaidLedger(t)
	if got := ledger.Config(); got != testLockoutConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testLockoutConfig())
	}
	if got := ledger.Cycle(); got != 0 {
		t.Fatalf("Cycle() = %d, want 0 before any advance", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if _, ok := ledger.Lookup("lockout-1"); ok {
		t.Fatal("Lookup reported a lockout that was never reserved")
	}
	if _, ok := ledger.PlayerLockout("alice", "raid-a", 0); ok {
		t.Fatal("PlayerLockout reported a player that never reserved a raid")
	}
	if got := ledger.Lockouts("raid-a"); len(got) != 0 {
		t.Fatalf("Lockouts(raid-a) = %+v, want no records", got)
	}
	if got := ledger.Rosters("raid-a"); len(got) != 0 {
		t.Fatalf("Rosters(raid-a) = %+v, want no rosters", got)
	}
	if got := ledger.Pending("raid-a"); got != 0 {
		t.Fatalf("Pending(raid-a) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Live != 0 || stats.Reserved != 0 || stats.Locked != 0 || stats.Rosters != 0 || stats.Members != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Created != 0 || stats.Committed != 0 || stats.Released != 0 || stats.Expired != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := reserveLockout(t, ledger, "alice", "raid-a", 0, 0)
	if first.LockoutID != "lockout-1" || first.PlayerID != "alice" || first.RaidID != "raid-a" {
		t.Fatalf("first lockout = %+v, want lockout-1 for alice in raid-a", first)
	}
	if first.State != impl.LockoutReserved || first.Sequence != 1 || first.Reserved != 0 || first.Expires != 3 || first.RosterID != "" {
		t.Fatalf("first lockout = %+v, want reserved at sequence 1 until cycle 3", first)
	}
}

func TestConfigureShrinksLockoutHeadroom(t *testing.T) {
	ledger := newRaidLedger(t)
	tight := testLockoutConfig()
	tight.MaxLockouts = 2
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	first := reserveLockout(t, ledger, "alice", "raid-a", 0, 0)
	if first.LockoutID != "lockout-1" {
		t.Fatalf("first lockout = %+v, want lockout-1", first)
	}
	reserveLockout(t, ledger, "bob", "raid-a", 0, 0)
	if _, err := ledger.Reserve(impl.LockoutRequest{PlayerID: "carol", RaidID: "raid-a", Difficulty: 0, Cycle: 0}); !errors.Is(err, impl.ErrLockoutLimit) {
		t.Fatalf("Reserve past the configured headroom = %v, want ErrLockoutLimit", err)
	}
	if stats := ledger.Stats(); stats.Live != 2 || stats.Created != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two live lockouts and one rejection", stats)
	}
	if err := ledger.Release("lockout-1"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	third := reserveLockout(t, ledger, "carol", "raid-a", 0, 0)
	if third.LockoutID != "lockout-3" || third.Sequence != 3 {
		t.Fatalf("third lockout = %+v, want lockout-3 at sequence 3", third)
	}
	if got := ledger.Pending("raid-a"); got != 2 {
		t.Fatalf("Pending(raid-a) = %d, want the freed slot reused", got)
	}
	if stats := ledger.Stats(); stats.Live != 2 || stats.Released != 1 {
		t.Fatalf("Stats() = %+v, want two live lockouts after one release", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	ledger := newRaidLedger(t)
	base := ledger.Config()
	invalid := []impl.LockoutConfig{
		{MaxLockouts: 0, MaxRosters: 8, RosterCapacity: 2, MaxDifficulties: 3, ReclaimBudget: 16, LockoutTTL: 3},
		{MaxLockouts: 64, MaxRosters: 8, RosterCapacity: 0, MaxDifficulties: 3, ReclaimBudget: 16, LockoutTTL: 3},
		{MaxLockouts: 64, MaxRosters: 8, RosterCapacity: 2, MaxDifficulties: 3, ReclaimBudget: 0, LockoutTTL: 3},
		{MaxLockouts: 64, MaxRosters: 8, RosterCapacity: 2, MaxDifficulties: 3, ReclaimBudget: 16, LockoutTTL: 0},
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
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	if got := ledger.Cycle(); got != 1 {
		t.Fatalf("Cycle() = %d, want 1", got)
	}
	if err := ledger.AdvanceTo(0); !errors.Is(err, impl.ErrCycleBackwards) {
		t.Fatalf("AdvanceTo(0) = %v, want ErrCycleBackwards", err)
	}
	if got := ledger.Cycle(); got != 1 {
		t.Fatalf("Cycle() after backwards advance = %d, want 1", got)
	}
	if err := ledger.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if got := ledger.Cycle(); got != 2 {
		t.Fatalf("Cycle() = %d, want 2", got)
	}
}

func TestReserveCreatesSingleLockout(t *testing.T) {
	ledger := newRaidLedger(t)
	first := reserveLockout(t, ledger, "alice", "raid-a", 0, 0)
	if first.LockoutID != "lockout-1" || first.State != impl.LockoutReserved {
		t.Fatalf("first lockout = %+v, want a reserved lockout-1", first)
	}
	if first.Sequence != 1 || first.Reserved != 0 || first.Expires != 3 {
		t.Fatalf("first lockout = %+v, want sequence 1 valid until cycle 3", first)
	}
	if stored, ok := ledger.PlayerLockout("alice", "raid-a", 0); !ok || stored.LockoutID != first.LockoutID {
		t.Fatalf("PlayerLockout(alice) = %+v/%v, want lockout-1", stored, ok)
	}
	records := ledger.Lockouts("raid-a")
	if len(records) != 1 || records[0].LockoutID != "lockout-1" {
		t.Fatalf("Lockouts(raid-a) = %+v, want only lockout-1", records)
	}
	if _, err := ledger.Reserve(impl.LockoutRequest{PlayerID: "alice", RaidID: "raid-a", Difficulty: 0, Cycle: 0}); !errors.Is(err, impl.ErrLockoutExists) {
		t.Fatalf("reserving the same player, raid and difficulty = %v, want ErrLockoutExists", err)
	}
	second := reserveLockout(t, ledger, "alice", "raid-a", 1, 0)
	if second.LockoutID != "lockout-2" || second.Sequence != 2 || second.Difficulty != 1 {
		t.Fatalf("second lockout = %+v, want lockout-2 for difficulty 1", second)
	}
	if got := ledger.Pending("raid-a"); got != 2 {
		t.Fatalf("Pending(raid-a) = %d, want 2", got)
	}
	if got := ledger.Lockouts("raid-b"); len(got) != 0 {
		t.Fatalf("Lockouts(raid-b) = %+v, want no records", got)
	}
	stats := ledger.Stats()
	if stats.Live != 2 || stats.Reserved != 2 || stats.Created != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two live reservations and one rejection", stats)
	}
}

func TestCommitLocksAndReleaseFrees(t *testing.T) {
	ledger := newRaidLedger(t)
	first := reserveLockout(t, ledger, "alice", "raid-a", 0, 0)
	locked := commitLockout(t, ledger, first.LockoutID, 0)
	if locked.State != impl.LockoutLocked || locked.Expires != 3 {
		t.Fatalf("Commit = %+v, want a locked lockout until cycle 3", locked)
	}
	if stored, ok := ledger.Lookup(first.LockoutID); !ok || stored.State != impl.LockoutLocked {
		t.Fatalf("Lookup(%s) = %+v/%v, want the locked record", first.LockoutID, stored, ok)
	}
	if _, err := ledger.Commit(first.LockoutID, 0); !errors.Is(err, impl.ErrLockoutState) {
		t.Fatalf("repeated Commit = %v, want ErrLockoutState", err)
	}
	if err := ledger.Release(first.LockoutID); !errors.Is(err, impl.ErrLockoutState) {
		t.Fatalf("Release of a locked lockout = %v, want ErrLockoutState", err)
	}
	second := reserveLockout(t, ledger, "bob", "raid-a", 0, 0)
	if err := ledger.Release(second.LockoutID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if stored, ok := ledger.Lookup(second.LockoutID); !ok || stored.State != impl.LockoutReleased {
		t.Fatalf("Lookup(%s) = %+v/%v, want a released record", second.LockoutID, stored, ok)
	}
	if _, ok := ledger.PlayerLockout("bob", "raid-a", 0); ok {
		t.Fatal("PlayerLockout still reports a released reservation")
	}
	third := reserveLockout(t, ledger, "bob", "raid-a", 0, 0)
	if third.LockoutID != "lockout-3" || third.Sequence != 3 {
		t.Fatalf("replacement lockout = %+v, want lockout-3 at sequence 3", third)
	}
	stats := ledger.Stats()
	if stats.Live != 2 || stats.Reserved != 1 || stats.Locked != 1 {
		t.Fatalf("Stats() = %+v, want one reserved and one locked lockout", stats)
	}
	if stats.Created != 3 || stats.Committed != 1 || stats.Released != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want three created, one committed, one released and two rejections", stats)
	}
}

func TestRosterSealLocksEveryMember(t *testing.T) {
	ledger := newRaidLedger(t)
	roster := createRoster(t, ledger, "roster-1", "raid-a", 0)
	if roster.RosterID != "roster-1" || roster.RaidID != "raid-a" || roster.Difficulty != 0 {
		t.Fatalf("CreateRoster = %+v, want roster-1 for raid-a", roster)
	}
	if roster.Capacity != 2 || roster.Members != 0 || roster.State != impl.RosterOpen {
		t.Fatalf("CreateRoster = %+v, want an empty open roster with two seats", roster)
	}
	if roster.Sequence != 1 || roster.Generation != 1 {
		t.Fatalf("CreateRoster = %+v, want creation sequence 1 at generation 1", roster)
	}
	if _, err := ledger.CreateRoster(impl.RosterRequest{RosterID: "roster-1", RaidID: "raid-a", Difficulty: 0}); !errors.Is(err, impl.ErrRosterExists) {
		t.Fatalf("duplicate CreateRoster = %v, want ErrRosterExists", err)
	}
	if got := joinRoster(t, ledger, "roster-1", "alice", 0); got.Members != 1 {
		t.Fatalf("first join = %+v, want one member", got)
	}
	if got := joinRoster(t, ledger, "roster-1", "bob", 0); got.Members != 2 {
		t.Fatalf("second join = %+v, want two members", got)
	}
	stored, ok := ledger.PlayerLockout("alice", "raid-a", 0)
	if !ok || stored.RosterID != "roster-1" || stored.State != impl.LockoutReserved {
		t.Fatalf("PlayerLockout(alice) = %+v/%v, want a reserved seat in roster-1", stored, ok)
	}
	if _, err := ledger.JoinRoster("roster-1", "carol", 0); !errors.Is(err, impl.ErrRosterFull) {
		t.Fatalf("join past the roster capacity = %v, want ErrRosterFull", err)
	}
	report, err := ledger.SealRoster("roster-1")
	if err != nil {
		t.Fatalf("SealRoster: %v", err)
	}
	if report.RosterID != "roster-1" || report.Locked != 2 || report.Generation != 1 {
		t.Fatalf("SealRoster = %+v, want two locked seats", report)
	}
	sealed, ok := ledger.Roster("roster-1")
	if !ok || sealed.State != impl.RosterSealed || sealed.Members != 2 {
		t.Fatalf("Roster(roster-1) = %+v/%v, want a sealed roster with two members", sealed, ok)
	}
	for _, player := range []string{"alice", "bob"} {
		if stored, ok := ledger.PlayerLockout(player, "raid-a", 0); !ok || stored.State != impl.LockoutLocked {
			t.Fatalf("PlayerLockout(%s) = %+v/%v, want a locked seat", player, stored, ok)
		}
	}
	if _, err := ledger.JoinRoster("roster-1", "carol", 0); !errors.Is(err, impl.ErrRosterState) {
		t.Fatalf("join after sealing = %v, want ErrRosterState", err)
	}
	if err := ledger.LeaveRoster("roster-1", "alice"); !errors.Is(err, impl.ErrRosterState) {
		t.Fatalf("leave after sealing = %v, want ErrRosterState", err)
	}
	stats := ledger.Stats()
	if stats.Rosters != 1 || stats.Members != 2 || stats.Live != 2 || stats.Locked != 2 || stats.Reserved != 0 {
		t.Fatalf("Stats() = %+v, want one sealed roster with two locked seats", stats)
	}
	if stats.Committed != 2 || stats.Created != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two committed seats and four rejections", stats)
	}
}

func TestLeaveRosterReleasesSeat(t *testing.T) {
	ledger := newRaidLedger(t)
	createRoster(t, ledger, "roster-1", "raid-a", 0)
	joinRoster(t, ledger, "roster-1", "alice", 0)
	joinRoster(t, ledger, "roster-1", "bob", 0)
	if err := ledger.LeaveRoster("roster-1", "bob"); err != nil {
		t.Fatalf("LeaveRoster: %v", err)
	}
	open, ok := ledger.Roster("roster-1")
	if !ok || open.Members != 1 || open.State != impl.RosterOpen {
		t.Fatalf("Roster(roster-1) = %+v/%v, want one open seat", open, ok)
	}
	if stored, ok := ledger.PlayerLockout("bob", "raid-a", 0); ok {
		t.Fatalf("PlayerLockout(bob) = %+v/%v, want the released seat gone", stored, ok)
	}
	if got := joinRoster(t, ledger, "roster-1", "carol", 0); got.Members != 2 {
		t.Fatalf("join after leaving = %+v, want the freed seat reused", got)
	}
	if _, err := ledger.JoinRoster("roster-1", "alice", 0); !errors.Is(err, impl.ErrPlayerBusy) {
		t.Fatalf("duplicate join = %v, want ErrPlayerBusy", err)
	}
	createRoster(t, ledger, "roster-2", "raid-a", 0)
	if _, err := ledger.JoinRoster("roster-2", "alice", 0); !errors.Is(err, impl.ErrPlayerBusy) {
		t.Fatalf("join of a player already seated in the same raid = %v, want ErrPlayerBusy", err)
	}
	createRoster(t, ledger, "roster-3", "raid-b", 0)
	if got := joinRoster(t, ledger, "roster-3", "alice", 0); got.RosterID != "roster-3" {
		t.Fatalf("join in another raid = %+v, want roster-3", got)
	}
	stats := ledger.Stats()
	if stats.Rosters != 3 || stats.Members != 3 || stats.Live != 3 || stats.Released != 1 {
		t.Fatalf("Stats() = %+v, want three rosters, three seats and one release", stats)
	}
	if stats.Created != 4 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want four created lockouts and two rejections", stats)
	}
}

func TestReserveRejectsInvalidRequest(t *testing.T) {
	ledger := newRaidLedger(t)
	cases := []impl.LockoutRequest{
		{PlayerID: "", RaidID: "raid-a", Difficulty: 0, Cycle: 0},
		{PlayerID: "alice", RaidID: "", Difficulty: 0, Cycle: 0},
		{PlayerID: "alice", RaidID: "raid-a", Difficulty: -1, Cycle: 0},
		{PlayerID: "alice", RaidID: "raid-a", Difficulty: 3, Cycle: 0},
	}
	for i, req := range cases {
		if _, err := ledger.Reserve(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Reserve(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if err := ledger.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	if _, err := ledger.Reserve(impl.LockoutRequest{PlayerID: "bob", RaidID: "raid-a", Difficulty: 0, Cycle: 1}); !errors.Is(err, impl.ErrCycleBackwards) {
		t.Fatalf("Reserve at an earlier cycle = %v, want ErrCycleBackwards", err)
	}
	if got := ledger.Lockouts("raid-a"); len(got) != 0 {
		t.Fatalf("Lockouts(raid-a) = %+v, want no records from rejected requests", got)
	}
	stats := ledger.Stats()
	if stats.Created != 0 || stats.Live != 0 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want five rejections and no records", stats)
	}
}

func TestCommitRejectsUnknownExpiredAndReleased(t *testing.T) {
	ledger := newRaidLedger(t)
	first := reserveLockout(t, ledger, "alice", "raid-a", 0, 0)
	if _, err := ledger.Commit(first.LockoutID, 3); !errors.Is(err, impl.ErrLockoutExpired) {
		t.Fatalf("Commit at the expiry cycle = %v, want ErrLockoutExpired", err)
	}
	if stored, ok := ledger.Lookup(first.LockoutID); !ok || stored.State != impl.LockoutReserved {
		t.Fatalf("Lookup after an expired commit = %+v/%v, want the reservation untouched", stored, ok)
	}
	if _, err := ledger.Commit("lockout-9", 0); !errors.Is(err, impl.ErrLockoutMissing) {
		t.Fatalf("Commit of an unknown lockout = %v, want ErrLockoutMissing", err)
	}
	if err := ledger.Release(first.LockoutID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, err := ledger.Commit(first.LockoutID, 0); !errors.Is(err, impl.ErrLockoutState) {
		t.Fatalf("Commit of a released lockout = %v, want ErrLockoutState", err)
	}
	stats := ledger.Stats()
	if stats.Committed != 0 || stats.Released != 1 || stats.Expired != 0 || stats.Live != 0 {
		t.Fatalf("Stats() = %+v, want one release and no commit", stats)
	}
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
}

func TestRosterJoinRejectsConflicts(t *testing.T) {
	ledger := newRaidLedger(t)
	createRoster(t, ledger, "roster-1", "raid-a", 0)
	if _, err := ledger.JoinRoster("roster-9", "alice", 0); !errors.Is(err, impl.ErrRosterMissing) {
		t.Fatalf("join of an unknown roster = %v, want ErrRosterMissing", err)
	}
	standalone := reserveLockout(t, ledger, "carol", "raid-a", 0, 0)
	if standalone.LockoutID != "lockout-1" {
		t.Fatalf("standalone lockout = %+v, want lockout-1", standalone)
	}
	if _, err := ledger.JoinRoster("roster-1", "carol", 0); !errors.Is(err, impl.ErrPlayerBusy) {
		t.Fatalf("join with a standalone lockout = %v, want ErrPlayerBusy", err)
	}
	if got := joinRoster(t, ledger, "roster-1", "alice", 0); got.Members != 1 {
		t.Fatalf("first join = %+v, want one member", got)
	}
	if _, err := ledger.JoinRoster("roster-1", "alice", 0); !errors.Is(err, impl.ErrPlayerBusy) {
		t.Fatalf("duplicate join = %v, want ErrPlayerBusy", err)
	}
	createRoster(t, ledger, "roster-2", "raid-a", 0)
	if got := joinRoster(t, ledger, "roster-2", "bob", 0); got.Members != 1 {
		t.Fatalf("join of roster-2 = %+v, want one member", got)
	}
	if _, err := ledger.JoinRoster("roster-1", "bob", 0); !errors.Is(err, impl.ErrPlayerBusy) {
		t.Fatalf("join of a player seated in another roster = %v, want ErrPlayerBusy", err)
	}
	first, ok := ledger.Roster("roster-1")
	if !ok || first.Members != 1 {
		t.Fatalf("Roster(roster-1) = %+v/%v, want one member", first, ok)
	}
	second, ok := ledger.Roster("roster-2")
	if !ok || second.Members != 1 {
		t.Fatalf("Roster(roster-2) = %+v/%v, want one member", second, ok)
	}
	stats := ledger.Stats()
	if stats.Rosters != 2 || stats.Members != 2 || stats.Live != 3 {
		t.Fatalf("Stats() = %+v, want two rosters, two seats and three live lockouts", stats)
	}
	if stats.Created != 3 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want three created lockouts and four rejections", stats)
	}
}

func TestReclaimStaysWithinBudget(t *testing.T) {
	cfg := testLockoutConfig()
	cfg.MaxLockouts = 100
	cfg.ReclaimBudget = 16
	cfg.LockoutTTL = 1
	ledger := impl.NewRaidLockoutLedger(cfg)
	for i := 0; i < 40; i++ {
		reserveLockout(t, ledger, fmt.Sprintf("player-%02d", i), "raid-cd", 0, 0)
	}
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	reclaimed := 0
	rounds := 0
	for reclaimed < 40 && rounds < 8 {
		report, err := ledger.Reclaim(1)
		if err != nil {
			t.Fatalf("Reclaim round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ReclaimBudget {
			t.Fatalf("Reclaim round %d examined %d records, want at most %d", rounds, report.Examined, cfg.ReclaimBudget)
		}
		if report.Reclaimed > report.Examined || report.Retained != report.Examined-report.Reclaimed {
			t.Fatalf("Reclaim round %d = %+v, want consistent counts", rounds, report)
		}
		if report.BudgetLeft != cfg.ReclaimBudget-report.Examined {
			t.Fatalf("Reclaim round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.ReclaimBudget-report.Examined)
		}
		reclaimed += report.Reclaimed
		rounds++
	}
	if reclaimed != 40 {
		t.Fatalf("reclaimed %d records over %d passes, want 40", reclaimed, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 expired records were reclaimed in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := ledger.Pending("raid-cd"); got != 0 {
		t.Fatalf("Pending(raid-cd) = %d, want no live lockouts", got)
	}
	if stored, ok := ledger.Lookup("lockout-1"); !ok || stored.State != impl.LockoutExpired {
		t.Fatalf("Lookup(lockout-1) = %+v/%v, want a terminal expired record", stored, ok)
	}
	if got := ledger.Lockouts("raid-cd"); len(got) != 40 {
		t.Fatalf("Lockouts(raid-cd) has %d records, want the 40 terminal records retained", len(got))
	}
	stats := ledger.Stats()
	if stats.Live != 0 || stats.Expired != 40 || stats.Created != 40 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want 40 expired records and no live lockouts", stats)
	}
}

func TestCompactDropsTerminalRecords(t *testing.T) {
	cfg := testLockoutConfig()
	cfg.MaxLockouts = 100
	cfg.LockoutTTL = 1
	ledger := impl.NewRaidLockoutLedger(cfg)
	first := reserveLockout(t, ledger, "carol", "raid-a", 0, 0)
	second := reserveLockout(t, ledger, "dave", "raid-a", 0, 0)
	if first.LockoutID != "lockout-1" || second.LockoutID != "lockout-2" {
		t.Fatalf("terminal candidates = %s/%s, want lockout-1 and lockout-2", first.LockoutID, second.LockoutID)
	}
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	if _, err := ledger.Reclaim(1); err != nil {
		t.Fatalf("Reclaim(1): %v", err)
	}
	live := reserveLockout(t, ledger, "alice", "raid-a", 0, 1)
	if live.LockoutID != "lockout-3" || live.Expires != 2 {
		t.Fatalf("live lockout = %+v, want lockout-3 until cycle 2", live)
	}
	reserveLockout(t, ledger, "bob", "raid-a", 0, 1)
	released := reserveLockout(t, ledger, "erin", "raid-a", 0, 1)
	if err := ledger.Release(released.LockoutID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.LockoutsBefore != 5 || report.LockoutsAfter != 2 {
		t.Fatalf("Compact = %+v, want two live lockouts left of five", report)
	}
	if report.LockoutsDropped != 3 || report.RostersDropped != 0 {
		t.Fatalf("Compact = %+v, want three terminal lockouts dropped", report)
	}
	if report.RostersBefore != 0 || report.RostersAfter != 0 {
		t.Fatalf("Compact = %+v, want no rosters touched", report)
	}
	if _, ok := ledger.Lookup("lockout-1"); ok {
		t.Fatal("Lookup still reports an expired record after compaction")
	}
	if _, ok := ledger.Lookup(released.LockoutID); ok {
		t.Fatalf("Lookup(%s) still reports a released record after compaction", released.LockoutID)
	}
	if stored, ok := ledger.PlayerLockout("alice", "raid-a", 0); !ok || stored.LockoutID != "lockout-3" {
		t.Fatalf("PlayerLockout(alice) = %+v/%v, want the live lockout preserved", stored, ok)
	}
	if got := ledger.Pending("raid-a"); got != 2 {
		t.Fatalf("Pending(raid-a) = %d, want the two live lockouts preserved", got)
	}
	stats := ledger.Stats()
	if stats.Live != 2 || stats.Expired != 2 || stats.Released != 1 || stats.Created != 5 {
		t.Fatalf("Stats() = %+v, want five created records with two live", stats)
	}
}

func TestCheckpointRestoresLedger(t *testing.T) {
	ledger := newRaidLedger(t)
	if err := ledger.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	first := reserveLockout(t, ledger, "alice", "raid-a", 0, 1)
	commitLockout(t, ledger, first.LockoutID, 1)
	createRoster(t, ledger, "roster-1", "raid-a", 1)
	joinRoster(t, ledger, "roster-1", "bob", 1)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRaidLockoutLedger(impl.LockoutConfig{
		MaxLockouts:     4,
		MaxRosters:      2,
		RosterCapacity:  5,
		MaxDifficulties: 1,
		ReclaimBudget:   2,
		LockoutTTL:      9,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testLockoutConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Cycle(); got != 1 {
		t.Fatalf("Cycle() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if stored, ok := fresh.PlayerLockout("alice", "raid-a", 0); !ok || stored.State != impl.LockoutLocked {
		t.Fatalf("PlayerLockout(alice) after restore = %+v/%v, want a locked lockout", stored, ok)
	}
	if stored, ok := fresh.PlayerLockout("bob", "raid-a", 1); !ok || stored.RosterID != "roster-1" || stored.State != impl.LockoutReserved {
		t.Fatalf("PlayerLockout(bob) after restore = %+v/%v, want a reserved seat", stored, ok)
	}
	roster, ok := fresh.Roster("roster-1")
	if !ok || roster.Members != 1 || roster.State != impl.RosterOpen || roster.Capacity != 2 {
		t.Fatalf("Roster(roster-1) after restore = %+v/%v, want one open seat", roster, ok)
	}
	joined := joinRoster(t, fresh, "roster-1", "carol", 2)
	if joined.Members != 2 {
		t.Fatalf("join after restore = %+v, want the second seat filled", joined)
	}
	report, err := fresh.SealRoster("roster-1")
	if err != nil {
		t.Fatalf("SealRoster after restore: %v", err)
	}
	if report.Locked != 2 {
		t.Fatalf("SealRoster after restore = %+v, want two locked seats", report)
	}
	stats := fresh.Stats()
	if stats.Live != 3 || stats.Locked != 3 || stats.Reserved != 0 {
		t.Fatalf("Stats() after restore and seal = %+v, want three locked lockouts", stats)
	}
	if stats.Rosters != 1 || stats.Members != 2 || stats.Created != 3 || stats.Committed != 3 {
		t.Fatalf("Stats() after restore and seal = %+v, want three created and committed lockouts", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newRaidLedger(t)
	first := reserveLockout(t, ledger, "alice", "raid-a", 0, 0)
	reserveLockout(t, ledger, "bob", "raid-a", 0, 0)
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
		if got := ledger.Pending("raid-a"); got != 2 {
			t.Fatalf("Pending(raid-a) after rejected payload %d = %d, want the live lockouts", i, got)
		}
		if stored, ok := ledger.PlayerLockout("alice", "raid-a", 0); !ok || stored.LockoutID != first.LockoutID {
			t.Fatalf("PlayerLockout(alice) after rejected payload %d = %+v/%v, want lockout-1", i, stored, ok)
		}
	}
	replacement := reserveLockout(t, ledger, "carol", "raid-a", 0, 0)
	if replacement.LockoutID != "lockout-3" || replacement.Sequence != 3 {
		t.Fatalf("reservation after rejected payloads = %+v, want lockout-3", replacement)
	}
	if stats := ledger.Stats(); stats.Live != 3 || stats.Created != 3 {
		t.Fatalf("Stats() = %+v, want three live lockouts", stats)
	}
}

func TestParallelReservesForSeparatePlayers(t *testing.T) {
	ledger := newRaidLedger(t)
	const players = 6
	var wg sync.WaitGroup
	results := make(chan impl.Lockout, players)
	failures := make(chan error, players)
	for i := 0; i < players; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			lockout, err := ledger.Reserve(impl.LockoutRequest{
				PlayerID:   fmt.Sprintf("player-%d", index),
				RaidID:     "raid-a",
				Difficulty: 0,
				Cycle:      0,
			})
			if err != nil {
				failures <- err
				return
			}
			results <- lockout
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Reserve: %v", err)
	}
	seen := make(map[string]bool)
	for lockout := range results {
		if lockout.State != impl.LockoutReserved {
			t.Fatalf("parallel lockout = %+v, want reserved", lockout)
		}
		if seen[lockout.LockoutID] {
			t.Fatalf("duplicate lockout identifier %s", lockout.LockoutID)
		}
		seen[lockout.LockoutID] = true
	}
	if len(seen) != players {
		t.Fatalf("collected %d lockouts, want %d", len(seen), players)
	}
	if got := ledger.Pending("raid-a"); got != players {
		t.Fatalf("Pending(raid-a) = %d, want %d", got, players)
	}
	stats := ledger.Stats()
	if stats.Live != players || stats.Reserved != players || stats.Created != players || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d live reservations", stats, players)
	}
}
