package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-instance-shard-assignment"
)

func testShardConfig() impl.ShardConfig {
	return impl.ShardConfig{
		MaxShards:  4,
		MaxPlayers: 8,
		SlotPool:   12,
		RenewCap:   2,
	}
}

func newShardLedger(t *testing.T, cfg impl.ShardConfig) *impl.ShardAssignmentLedger {
	t.Helper()
	return impl.NewShardAssignmentLedger(cfg)
}

func addShard(t *testing.T, ledger *impl.ShardAssignmentLedger, shardID string, capacity int) impl.ShardView {
	t.Helper()
	view, err := ledger.AddShard(shardID, capacity)
	if err != nil {
		t.Fatalf("AddShard(%s, %d): %v", shardID, capacity, err)
	}
	return view
}

func seatPlayer(t *testing.T, ledger *impl.ShardAssignmentLedger, playerID, shardID string) impl.SeatLease {
	t.Helper()
	lease, err := ledger.Assign(playerID, shardID)
	if err != nil {
		t.Fatalf("Assign(%s, %s): %v", playerID, shardID, err)
	}
	return lease
}

func TestNewShardLedgerStartsEmpty(t *testing.T) {
	cfg := testShardConfig()
	ledger := newShardLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	if got := ledger.Shards(); len(got) != 0 {
		t.Fatalf("Shards() = %+v, want no shard", got)
	}
	if got := ledger.Leases(); len(got) != 0 {
		t.Fatalf("Leases() = %+v, want no seat lease", got)
	}
	if _, ok := ledger.Shard("shard-a"); ok {
		t.Fatal("Shard reported a shard that was never registered")
	}
	if _, ok := ledger.Player("player-a"); ok {
		t.Fatal("Player reported a seat that was never taken")
	}
	if _, ok := ledger.Lease("lease-a"); ok {
		t.Fatal("Lease reported a seat lease that was never issued")
	}
	if _, ok := ledger.ShardOf("player-a"); ok {
		t.Fatal("ShardOf reported a shard for a player without a seat")
	}
	if got := ledger.Players("shard-a"); len(got) != 0 {
		t.Fatalf("Players(shard-a) = %+v, want no player", got)
	}
	if _, _, ok := ledger.Capacity("shard-a"); ok {
		t.Fatal("Capacity reported a shard that was never registered")
	}
	if got := ledger.Allocated(); got != 0 {
		t.Fatalf("Allocated() = %d, want 0", got)
	}
	if got := ledger.Available(); got != cfg.SlotPool {
		t.Fatalf("Available() = %d, want the whole pool of %d", got, cfg.SlotPool)
	}
	stats := ledger.Stats()
	if stats.Shards != 0 || stats.Players != 0 || stats.Leases != 0 || stats.Reserved != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the empty tables to agree", err)
	}
	added := addShard(t, ledger, "shard-a", 3)
	if added.ID != "shard-a" || added.Capacity != 3 || added.Occupied != 0 || added.Generation != 1 || added.Retired || added.Revision != 1 {
		t.Fatalf("AddShard = %+v, want a fresh shard of capacity 3 at revision 1", added)
	}
	if got := ledger.Allocated(); got != 3 {
		t.Fatalf("Allocated() = %d, want 3", got)
	}
	if got := ledger.Available(); got != cfg.SlotPool-3 {
		t.Fatalf("Available() = %d, want %d", got, cfg.SlotPool-3)
	}
}

func TestConfigureTightensShardBounds(t *testing.T) {
	cfg := testShardConfig()
	ledger := newShardLedger(t, cfg)
	addShard(t, ledger, "shard-a", 2)
	lease := seatPlayer(t, ledger, "player-a", "shard-a")
	tight := impl.ShardConfig{MaxShards: 1, MaxPlayers: 2, SlotPool: 6, RenewCap: 1}
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := ledger.Revision(); got != 2 {
		t.Fatalf("Revision() = %d, want the configuration to leave revision 2", got)
	}
	if _, err := ledger.AddShard("shard-b", 1); !errors.Is(err, impl.ErrShardLimit) {
		t.Fatalf("AddShard beyond the shard bound = %v, want ErrShardLimit", err)
	}
	if _, err := ledger.ResizeShard("shard-a", 7); !errors.Is(err, impl.ErrSlotPool) {
		t.Fatalf("ResizeShard beyond the slot pool = %v, want ErrSlotPool", err)
	}
	renewed, err := ledger.Renew("player-a", lease.LeaseID)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.Renewals != 1 || renewed.Revision != 3 {
		t.Fatalf("Renew = %+v, want one renewal at revision 3", renewed)
	}
	if _, err := ledger.Renew("player-a", lease.LeaseID); !errors.Is(err, impl.ErrLeaseCap) {
		t.Fatalf("Renew beyond the renewal cap = %v, want ErrLeaseCap", err)
	}
	stats := ledger.Stats()
	if stats.Renews != 1 || stats.Rejected != 3 || stats.Players != 1 || stats.Reserved != 2 {
		t.Fatalf("Stats() = %+v, want one renewal and three rejections", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testShardConfig()
	ledger := newShardLedger(t, cfg)
	addShard(t, ledger, "shard-a", 4)
	cases := []struct {
		name string
		cfg  impl.ShardConfig
	}{
		{"zero shard bound", impl.ShardConfig{MaxShards: 0, MaxPlayers: 8, SlotPool: 12, RenewCap: 2}},
		{"negative player bound", impl.ShardConfig{MaxShards: 4, MaxPlayers: -1, SlotPool: 12, RenewCap: 2}},
		{"zero slot pool", impl.ShardConfig{MaxShards: 4, MaxPlayers: 8, SlotPool: 0, RenewCap: 2}},
		{"zero renewal cap", impl.ShardConfig{MaxShards: 4, MaxPlayers: 8, SlotPool: 12, RenewCap: 0}},
		{"slot pool below the reserved slots", impl.ShardConfig{MaxShards: 4, MaxPlayers: 8, SlotPool: 2, RenewCap: 2}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after the rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after the rejected configurations = %d, want 1", got)
	}
	if got := ledger.Revision(); got != 1 {
		t.Fatalf("Revision() after the rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxPlayers = 16
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestAssignRenewAndReleaseSeat(t *testing.T) {
	ledger := newShardLedger(t, testShardConfig())
	addShard(t, ledger, "shard-a", 3)
	addShard(t, ledger, "shard-b", 3)
	lease := seatPlayer(t, ledger, "player-a", "shard-a")
	if lease.PlayerID != "player-a" || lease.ShardID != "shard-a" || lease.ShardEpoch != 1 || lease.Sequence != 1 || lease.Renewals != 0 || lease.Superseded || lease.Revision != 3 {
		t.Fatalf("Assign = %+v, want a first seat on shard-a at revision 3", lease)
	}
	if got, ok := ledger.ShardOf("player-a"); !ok || got != "shard-a" {
		t.Fatalf("ShardOf(player-a) = %q/%v, want shard-a", got, ok)
	}
	if stored, ok := ledger.Player("player-a"); !ok || stored != lease {
		t.Fatalf("Player(player-a) = %+v/%v, want the issued lease", stored, ok)
	}
	if got := ledger.Players("shard-a"); len(got) != 1 || got[0] != "player-a" {
		t.Fatalf("Players(shard-a) = %+v, want player-a", got)
	}
	if occupied, capacity, ok := ledger.Capacity("shard-a"); !ok || occupied != 1 || capacity != 3 {
		t.Fatalf("Capacity(shard-a) = %d/%d/%v, want one seat of three", occupied, capacity, ok)
	}
	if stored, ok := ledger.Shard("shard-a"); !ok || stored.Occupied != 1 {
		t.Fatalf("Shard(shard-a) = %+v/%v, want one occupied seat", stored, ok)
	}
	renewed, err := ledger.Renew("player-a", lease.LeaseID)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.Renewals != 1 || renewed.Revision != 4 || renewed.LeaseID != lease.LeaseID {
		t.Fatalf("Renew = %+v, want one renewal on the same lease at revision 4", renewed)
	}
	renewed, err = ledger.Renew("player-a", lease.LeaseID)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.Renewals != 2 || renewed.Revision != 5 {
		t.Fatalf("Renew = %+v, want two renewals at revision 5", renewed)
	}
	if _, err := ledger.Renew("player-a", lease.LeaseID); !errors.Is(err, impl.ErrLeaseCap) {
		t.Fatalf("third Renew = %v, want ErrLeaseCap", err)
	}
	if err := ledger.Release("player-a", lease.LeaseID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, ok := ledger.Player("player-a"); ok {
		t.Fatal("Player still reports the released seat")
	}
	if _, ok := ledger.ShardOf("player-a"); ok {
		t.Fatal("ShardOf still reports a shard for the released player")
	}
	if got := ledger.Players("shard-a"); len(got) != 0 {
		t.Fatalf("Players(shard-a) after the release = %+v, want none", got)
	}
	if stored, ok := ledger.Lease(lease.LeaseID); !ok || stored.Superseded {
		t.Fatalf("Lease after the release = %+v/%v, want the released record kept", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Assigns != 1 || stats.Renews != 2 || stats.Releases != 1 || stats.Rejected != 1 || stats.Players != 0 || stats.Leases != 1 {
		t.Fatalf("Stats() = %+v, want one seat, two renewals, one release and one rejection", stats)
	}
}

func TestMoveBetweenShards(t *testing.T) {
	ledger := newShardLedger(t, testShardConfig())
	addShard(t, ledger, "shard-a", 3)
	addShard(t, ledger, "shard-b", 3)
	first := seatPlayer(t, ledger, "player-a", "shard-a")
	seatPlayer(t, ledger, "player-b", "shard-a")
	moved, err := ledger.Move("player-a", "shard-b")
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if moved.PlayerID != "player-a" || moved.ShardID != "shard-b" || moved.ShardEpoch != 1 || moved.Sequence != 3 || moved.Renewals != 0 || moved.Revision != 5 {
		t.Fatalf("Move = %+v, want a fresh seat on shard-b at revision 5", moved)
	}
	if moved.LeaseID == first.LeaseID {
		t.Fatalf("Move reused the lease identifier %q, want a new one", moved.LeaseID)
	}
	if stored, ok := ledger.Lease(first.LeaseID); !ok || !stored.Superseded {
		t.Fatalf("Lease of the previous seat = %+v/%v, want a superseded record", stored, ok)
	}
	if got, ok := ledger.ShardOf("player-a"); !ok || got != "shard-b" {
		t.Fatalf("ShardOf(player-a) = %q/%v, want shard-b", got, ok)
	}
	if got := ledger.Players("shard-a"); len(got) != 1 || got[0] != "player-b" {
		t.Fatalf("Players(shard-a) = %+v, want player-b only", got)
	}
	if got := ledger.Players("shard-b"); len(got) != 1 || got[0] != "player-a" {
		t.Fatalf("Players(shard-b) = %+v, want player-a only", got)
	}
	renewed, err := ledger.Renew("player-a", moved.LeaseID)
	if err != nil {
		t.Fatalf("Renew after the move: %v", err)
	}
	if renewed.Renewals != 1 || renewed.Revision != 6 {
		t.Fatalf("Renew after the move = %+v, want one renewal at revision 6", renewed)
	}
	if _, err := ledger.Move("player-a", "shard-b"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Move onto the current shard = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Move("player-c", "shard-b"); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Move for a player without a seat = %v, want ErrLeaseMissing", err)
	}
	stats := ledger.Stats()
	if stats.Moves != 1 || stats.Players != 2 || stats.Leases != 3 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one move, two players, three lease records and two rejections", stats)
	}
}

func TestReshardMovesOccupantsToSuccessor(t *testing.T) {
	ledger := newShardLedger(t, testShardConfig())
	addShard(t, ledger, "shard-a", 3)
	addShard(t, ledger, "shard-b", 3)
	addShard(t, ledger, "shard-c", 3)
	first := seatPlayer(t, ledger, "player-a", "shard-a")
	seatPlayer(t, ledger, "player-b", "shard-a")
	successor, err := ledger.Reshard("shard-a", "shard-b")
	if err != nil {
		t.Fatalf("Reshard: %v", err)
	}
	if successor.ID != "shard-b" || successor.Generation != 2 || successor.Occupied != 2 || successor.Retired || successor.Revision != 6 {
		t.Fatalf("Reshard = %+v, want shard-b at generation 2 carrying two seats", successor)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one reshard", got)
	}
	source, ok := ledger.Shard("shard-a")
	if !ok || !source.Retired || source.Occupied != 0 || source.Generation != 1 {
		t.Fatalf("Shard(shard-a) = %+v/%v, want the retired source at generation 1", source, ok)
	}
	live := ledger.Shards()
	if len(live) != 2 || live[0].ID != "shard-b" || live[1].ID != "shard-c" {
		t.Fatalf("Shards() = %+v, want shard-b and shard-c ascending", live)
	}
	if got, ok := ledger.ShardOf("player-a"); !ok || got != "shard-b" {
		t.Fatalf("ShardOf(player-a) = %q/%v, want shard-b", got, ok)
	}
	if got := ledger.Players("shard-b"); len(got) != 2 || got[0] != "player-a" || got[1] != "player-b" {
		t.Fatalf("Players(shard-b) = %+v, want player-a and player-b", got)
	}
	rehomed, ok := ledger.Player("player-a")
	if !ok || rehomed.ShardID != "shard-b" || rehomed.ShardEpoch != 2 || rehomed.Renewals != 0 {
		t.Fatalf("Player(player-a) after the reshard = %+v/%v, want a fresh seat at generation 2", rehomed, ok)
	}
	if rehomed.LeaseID == first.LeaseID {
		t.Fatalf("Reshard kept the lease identifier %q, want a fresh one", rehomed.LeaseID)
	}
	if _, err := ledger.Reshard("shard-a", "shard-c"); !errors.Is(err, impl.ErrShardMissing) {
		t.Fatalf("Reshard out of a retired shard = %v, want ErrShardMissing", err)
	}
	stats := ledger.Stats()
	if stats.Reshards != 1 || stats.Players != 2 || stats.Leases != 4 || stats.Shards != 2 {
		t.Fatalf("Stats() = %+v, want one reshard, two players and four lease records", stats)
	}
}

func TestShardAndLeaseQueries(t *testing.T) {
	ledger := newShardLedger(t, testShardConfig())
	addShard(t, ledger, "shard-b", 3)
	addShard(t, ledger, "shard-a", 2)
	seatPlayer(t, ledger, "player-b", "shard-b")
	seatPlayer(t, ledger, "player-a", "shard-b")
	seatPlayer(t, ledger, "player-c", "shard-a")
	shards := ledger.Shards()
	if len(shards) != 2 || shards[0].ID != "shard-a" || shards[1].ID != "shard-b" {
		t.Fatalf("Shards() = %+v, want shard-a then shard-b", shards)
	}
	if shards[0].Occupied != 1 || shards[1].Occupied != 2 {
		t.Fatalf("Shards() = %+v, want one and two occupied seats", shards)
	}
	if got := ledger.Players("shard-b"); len(got) != 2 || got[0] != "player-a" || got[1] != "player-b" {
		t.Fatalf("Players(shard-b) = %+v, want ascending player order", got)
	}
	leases := ledger.Leases()
	if len(leases) != 3 {
		t.Fatalf("Leases() = %+v, want three records", leases)
	}
	if leases[0].PlayerID != "player-b" || leases[1].PlayerID != "player-a" || leases[2].PlayerID != "player-c" {
		t.Fatalf("Leases() = %+v, want placement order player-b, player-a, player-c", leases)
	}
	if leases[0].Sequence != 1 || leases[1].Sequence != 2 || leases[2].Sequence != 3 {
		t.Fatalf("Leases() = %+v, want sequences 1, 2 and 3", leases)
	}
	if stored, ok := ledger.Lease(leases[1].LeaseID); !ok || stored != leases[1] {
		t.Fatalf("Lease(%s) = %+v/%v, want the second record", leases[1].LeaseID, stored, ok)
	}
	if occupied, capacity, ok := ledger.Capacity("shard-a"); !ok || occupied != 1 || capacity != 2 {
		t.Fatalf("Capacity(shard-a) = %d/%d/%v, want one seat of two", occupied, capacity, ok)
	}
	if got, ok := ledger.ShardOf("player-c"); !ok || got != "shard-a" {
		t.Fatalf("ShardOf(player-c) = %q/%v, want shard-a", got, ok)
	}
	stats := ledger.Stats()
	if stats.Shards != 2 || stats.Players != 3 || stats.Leases != 3 || stats.Reserved != 5 {
		t.Fatalf("Stats() = %+v, want two shards, three players and five reserved slots", stats)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the tables to agree", err)
	}
}

func TestAssignRejectsInvalidInput(t *testing.T) {
	ledger := newShardLedger(t, testShardConfig())
	if _, err := ledger.Assign("", "shard-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Assign with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Assign("player-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Assign with an empty shard = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Assign("player-a", "shard-a"); !errors.Is(err, impl.ErrShardMissing) {
		t.Fatalf("Assign on an unknown shard = %v, want ErrShardMissing", err)
	}
	if _, err := ledger.AddShard("shard-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddShard with capacity zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.AddShard("shard-a", -2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddShard with a negative capacity = %v, want ErrInvalidArgument", err)
	}
	addShard(t, ledger, "shard-a", 2)
	addShard(t, ledger, "shard-b", 1)
	if _, err := ledger.AddShard("shard-a", 2); !errors.Is(err, impl.ErrShardExists) {
		t.Fatalf("duplicate AddShard = %v, want ErrShardExists", err)
	}
	seatPlayer(t, ledger, "player-a", "shard-a")
	if _, err := ledger.Assign("player-a", "shard-b"); !errors.Is(err, impl.ErrPlayerExists) {
		t.Fatalf("Assign for a player holding a seat = %v, want ErrPlayerExists", err)
	}
	seatPlayer(t, ledger, "player-b", "shard-a")
	if _, err := ledger.Assign("player-c", "shard-a"); !errors.Is(err, impl.ErrShardFull) {
		t.Fatalf("Assign on a full shard = %v, want ErrShardFull", err)
	}
	seatPlayer(t, ledger, "player-c", "shard-b")
	stats := ledger.Stats()
	if stats.Rejected != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", stats.Rejected)
	}
	if stats.Players != 3 || stats.Assigns != 3 {
		t.Fatalf("Stats() = %+v, want three players and three assignments", stats)
	}
}

func TestRenewAndReleaseRejections(t *testing.T) {
	ledger := newShardLedger(t, testShardConfig())
	addShard(t, ledger, "shard-a", 3)
	addShard(t, ledger, "shard-b", 3)
	first := seatPlayer(t, ledger, "player-a", "shard-a")
	second := seatPlayer(t, ledger, "player-b", "shard-b")
	if _, err := ledger.Renew("", first.LeaseID); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Renew with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Renew("player-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Renew with an empty lease = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Renew("player-a", "lease-x"); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Renew with an unknown lease = %v, want ErrLeaseMissing", err)
	}
	if _, err := ledger.Renew("player-b", first.LeaseID); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Renew of another player's lease = %v, want ErrLeaseMissing", err)
	}
	if err := ledger.Release("", first.LeaseID); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Release with an empty player = %v, want ErrInvalidArgument", err)
	}
	if err := ledger.Release("player-a", "lease-x"); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Release with an unknown lease = %v, want ErrLeaseMissing", err)
	}
	if err := ledger.Release("player-b", first.LeaseID); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Release of another player's lease = %v, want ErrLeaseMissing", err)
	}
	if err := ledger.Release("player-a", first.LeaseID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := ledger.Release("player-a", first.LeaseID); !errors.Is(err, impl.ErrLeaseStale) {
		t.Fatalf("repeated Release = %v, want ErrLeaseStale", err)
	}
	if _, err := ledger.Renew("player-a", first.LeaseID); !errors.Is(err, impl.ErrLeaseStale) {
		t.Fatalf("Renew of a released lease = %v, want ErrLeaseStale", err)
	}
	if _, err := ledger.Renew("player-a", second.LeaseID); !errors.Is(err, impl.ErrLeaseMissing) {
		t.Fatalf("Renew of another player's seat = %v, want ErrLeaseMissing", err)
	}
	renewed, err := ledger.Renew("player-b", second.LeaseID)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.Renewals != 1 || renewed.Revision != 6 {
		t.Fatalf("Renew = %+v, want one renewal at revision 6", renewed)
	}
	stats := ledger.Stats()
	if stats.Rejected != 10 || stats.Renews != 1 || stats.Releases != 1 || stats.Players != 1 {
		t.Fatalf("Stats() = %+v, want ten rejections, one renewal and one release", stats)
	}
}

func TestShardBoundaries(t *testing.T) {
	cfg := testShardConfig()
	cfg.MaxShards = 2
	ledger := newShardLedger(t, cfg)
	addShard(t, ledger, "shard-a", 2)
	addShard(t, ledger, "shard-b", 2)
	if _, err := ledger.AddShard("shard-c", 1); !errors.Is(err, impl.ErrShardLimit) {
		t.Fatalf("AddShard beyond the shard bound = %v, want ErrShardLimit", err)
	}
	if _, ok := ledger.Shard("shard-z"); ok {
		t.Fatal("Shard reported an unknown shard")
	}
	if got := ledger.Players("shard-z"); len(got) != 0 {
		t.Fatalf("Players(shard-z) = %+v, want none", got)
	}
	if _, _, ok := ledger.Capacity("shard-z"); ok {
		t.Fatal("Capacity reported an unknown shard")
	}
	if _, err := ledger.RemoveShard("shard-z"); !errors.Is(err, impl.ErrShardMissing) {
		t.Fatalf("RemoveShard for an unknown shard = %v, want ErrShardMissing", err)
	}
	if _, err := ledger.ResizeShard("shard-z", 1); !errors.Is(err, impl.ErrShardMissing) {
		t.Fatalf("ResizeShard for an unknown shard = %v, want ErrShardMissing", err)
	}
	seatPlayer(t, ledger, "player-a", "shard-a")
	if _, err := ledger.RemoveShard("shard-a"); !errors.Is(err, impl.ErrShardBusy) {
		t.Fatalf("RemoveShard of a seated shard = %v, want ErrShardBusy", err)
	}
	if _, err := ledger.ResizeShard("shard-a", 1); !errors.Is(err, impl.ErrShardFull) {
		t.Fatalf("ResizeShard below the occupied seats = %v, want ErrShardFull", err)
	}
	if _, err := ledger.ResizeShard("shard-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ResizeShard to capacity zero = %v, want ErrInvalidArgument", err)
	}
	retired, err := ledger.RemoveShard("shard-b")
	if err != nil {
		t.Fatalf("RemoveShard: %v", err)
	}
	if !retired.Retired || retired.Occupied != 0 || retired.Capacity != 2 || retired.Revision != 4 {
		t.Fatalf("RemoveShard = %+v, want a retired shard at revision 4", retired)
	}
	if got := ledger.Available(); got != cfg.SlotPool-2 {
		t.Fatalf("Available() = %d, want the retired shard to return its slots", got)
	}
	live := ledger.Shards()
	if len(live) != 1 || live[0].ID != "shard-a" {
		t.Fatalf("Shards() = %+v, want shard-a only", live)
	}
	if stored, ok := ledger.Shard("shard-b"); !ok || !stored.Retired {
		t.Fatalf("Shard(shard-b) = %+v/%v, want the retired record", stored, ok)
	}
	if _, err := ledger.Assign("player-b", "shard-b"); !errors.Is(err, impl.ErrShardMissing) {
		t.Fatalf("Assign on a retired shard = %v, want ErrShardMissing", err)
	}
	grown, err := ledger.ResizeShard("shard-a", 4)
	if err != nil {
		t.Fatalf("ResizeShard: %v", err)
	}
	if grown.Capacity != 4 || grown.Occupied != 1 || grown.Revision != 5 {
		t.Fatalf("ResizeShard = %+v, want capacity 4 at revision 5", grown)
	}
	stats := ledger.Stats()
	if stats.Rejected != 7 || stats.Shards != 1 || stats.Reserved != 4 || stats.Players != 1 {
		t.Fatalf("Stats() = %+v, want seven rejections and one live shard", stats)
	}
}

func TestSlotPoolAccounting(t *testing.T) {
	cfg := testShardConfig()
	ledger := newShardLedger(t, cfg)
	addShard(t, ledger, "shard-a", 5)
	if got := ledger.Allocated(); got != 5 {
		t.Fatalf("Allocated() = %d, want 5", got)
	}
	addShard(t, ledger, "shard-b", 5)
	if got := ledger.Allocated(); got != 10 {
		t.Fatalf("Allocated() = %d, want 10", got)
	}
	if got := ledger.Available(); got != 2 {
		t.Fatalf("Available() = %d, want 2", got)
	}
	if _, err := ledger.AddShard("shard-c", 4); !errors.Is(err, impl.ErrSlotPool) {
		t.Fatalf("AddShard beyond the slot pool = %v, want ErrSlotPool", err)
	}
	grown, err := ledger.ResizeShard("shard-a", 6)
	if err != nil {
		t.Fatalf("ResizeShard: %v", err)
	}
	if grown.Capacity != 6 || grown.Revision != 3 {
		t.Fatalf("ResizeShard = %+v, want capacity 6 at revision 3", grown)
	}
	if got := ledger.Allocated(); got != 11 {
		t.Fatalf("Allocated() = %d, want 11", got)
	}
	if got := ledger.Available(); got != 1 {
		t.Fatalf("Available() = %d, want 1", got)
	}
	if _, err := ledger.ResizeShard("shard-a", 7); err != nil {
		t.Fatalf("ResizeShard: %v", err)
	}
	if got := ledger.Available(); got != 0 {
		t.Fatalf("Available() = %d, want 0", got)
	}
	if _, err := ledger.ResizeShard("shard-b", 6); !errors.Is(err, impl.ErrSlotPool) {
		t.Fatalf("ResizeShard beyond the slot pool = %v, want ErrSlotPool", err)
	}
	if occupied, capacity, ok := ledger.Capacity("shard-a"); !ok || occupied != 0 || capacity != 7 {
		t.Fatalf("Capacity(shard-a) = %d/%d/%v, want no seat of seven", occupied, capacity, ok)
	}
	stats := ledger.Stats()
	if stats.Reserved != 12 || stats.Rejected != 2 || stats.Shards != 2 {
		t.Fatalf("Stats() = %+v, want twelve reserved slots and two rejections", stats)
	}
}

func TestPlayerAndShardCapacityEnforced(t *testing.T) {
	cfg := testShardConfig()
	cfg.MaxShards = 2
	cfg.MaxPlayers = 2
	cfg.SlotPool = 4
	ledger := newShardLedger(t, cfg)
	addShard(t, ledger, "shard-a", 2)
	addShard(t, ledger, "shard-b", 2)
	seatPlayer(t, ledger, "player-a", "shard-a")
	seatPlayer(t, ledger, "player-b", "shard-b")
	if _, err := ledger.Assign("player-c", "shard-a"); !errors.Is(err, impl.ErrPlayerLimit) {
		t.Fatalf("Assign beyond the player capacity = %v, want ErrPlayerLimit", err)
	}
	if got := ledger.Stats().Players; got != 2 {
		t.Fatalf("Stats().Players = %d, want 2", got)
	}
	narrow := testShardConfig()
	narrow.MaxShards = 2
	narrow.MaxPlayers = 4
	narrow.SlotPool = 4
	other := newShardLedger(t, narrow)
	addShard(t, other, "shard-a", 1)
	addShard(t, other, "shard-b", 1)
	seatPlayer(t, other, "player-a", "shard-a")
	if _, err := other.Assign("player-b", "shard-a"); !errors.Is(err, impl.ErrShardFull) {
		t.Fatalf("Assign on a full shard = %v, want ErrShardFull", err)
	}
	seatPlayer(t, other, "player-b", "shard-b")
	if got := other.Stats().Players; got != 2 {
		t.Fatalf("Stats().Players = %d, want 2", got)
	}
}

func TestSnapshotRoundTripKeepsSeats(t *testing.T) {
	cfg := testShardConfig()
	ledger := newShardLedger(t, cfg)
	addShard(t, ledger, "shard-a", 4)
	addShard(t, ledger, "shard-b", 4)
	first := seatPlayer(t, ledger, "player-a", "shard-a")
	if _, err := ledger.Renew("player-a", first.LeaseID); err != nil {
		t.Fatalf("Renew: %v", err)
	}
	seatPlayer(t, ledger, "player-b", "shard-b")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewShardAssignmentLedger(impl.ShardConfig{MaxShards: 1, MaxPlayers: 1, SlotPool: 1, RenewCap: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after the restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after the restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after the restore = %d, want 5", got)
	}
	live := fresh.Shards()
	if len(live) != 2 || live[0].ID != "shard-a" || live[1].ID != "shard-b" {
		t.Fatalf("Shards() after the restore = %+v, want both shards", live)
	}
	if got := fresh.Players("shard-a"); len(got) != 1 || got[0] != "player-a" {
		t.Fatalf("Players(shard-a) after the restore = %+v, want player-a", got)
	}
	if got := fresh.Players("shard-b"); len(got) != 1 || got[0] != "player-b" {
		t.Fatalf("Players(shard-b) after the restore = %+v, want player-b", got)
	}
	restored, ok := fresh.Player("player-a")
	if !ok || restored.ShardID != "shard-a" || restored.ShardEpoch != 1 || restored.Renewals != 1 {
		t.Fatalf("Player(player-a) after the restore = %+v/%v, want the renewed seat", restored, ok)
	}
	if got, ok := fresh.ShardOf("player-b"); !ok || got != "shard-b" {
		t.Fatalf("ShardOf(player-b) after the restore = %q/%v, want shard-b", got, ok)
	}
	if stored, ok := fresh.Lease(restored.LeaseID); !ok || stored != restored {
		t.Fatalf("Lease after the restore = %+v/%v, want the restored record", stored, ok)
	}
	next := seatPlayer(t, fresh, "player-c", "shard-a")
	if next.Sequence != 4 || next.Revision != 6 || next.ShardID != "shard-a" {
		t.Fatalf("Assign after the restore = %+v, want the fourth seat at revision 6", next)
	}
	stats := fresh.Stats()
	if stats.Players != 3 || stats.Assigns != 3 || stats.Renews != 1 || stats.Leases != 4 {
		t.Fatalf("Stats() after the restore = %+v, want three players and four lease records", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newShardLedger(t, testShardConfig())
	addShard(t, ledger, "shard-a", 2)
	seatPlayer(t, ledger, "player-a", "shard-a")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-shard-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if _, ok := ledger.Player("player-a"); !ok {
			t.Fatalf("Player after the rejected payload %d is gone, want the live seat", index)
		}
		if got, ok := ledger.ShardOf("player-a"); !ok || got != "shard-a" {
			t.Fatalf("ShardOf after the rejected payload %d = %q/%v, want shard-a", index, got, ok)
		}
		if got := ledger.Generation(); got != 1 {
			t.Fatalf("Generation() after the rejected payload %d = %d, want 1", index, got)
		}
		if got := ledger.Shards(); len(got) != 1 {
			t.Fatalf("Shards() after the rejected payload %d = %+v, want one shard", index, got)
		}
	}
	next := seatPlayer(t, ledger, "player-b", "shard-a")
	if next.Revision != 3 || next.Sequence != 2 {
		t.Fatalf("Assign after the rejected payloads = %+v, want revision 3 and the second seat", next)
	}
	if got := ledger.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want the rejected payloads not to count as operations", got)
	}
}

func TestParallelAssignDistinctPlayers(t *testing.T) {
	cfg := testShardConfig()
	ledger := newShardLedger(t, cfg)
	addShard(t, ledger, "shard-a", 2)
	addShard(t, ledger, "shard-b", 2)
	addShard(t, ledger, "shard-c", 2)
	shards := []string{"shard-a", "shard-b", "shard-c"}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			playerID := fmt.Sprintf("player-%d", position)
			shardID := shards[position%3]
			if _, err := ledger.Assign(playerID, shardID); err != nil {
				failures <- fmt.Errorf("Assign(%s, %s): %w", playerID, shardID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel assignment: %v", err)
	}
	for index := 0; index < 6; index++ {
		playerID := fmt.Sprintf("player-%d", index)
		shardID := shards[index%3]
		stored, ok := ledger.Player(playerID)
		if !ok || stored.ShardID != shardID || stored.Sequence == 0 {
			t.Fatalf("Player(%s) = %+v/%v, want a seat on %s", playerID, stored, ok, shardID)
		}
	}
	for _, shardID := range shards {
		if got := ledger.Players(shardID); len(got) != 2 {
			t.Fatalf("Players(%s) = %+v, want two seats", shardID, got)
		}
	}
	stats := ledger.Stats()
	if stats.Players != 6 || stats.Assigns != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent seats", stats)
	}
	if err := ledger.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want the tables to agree", err)
	}
}
