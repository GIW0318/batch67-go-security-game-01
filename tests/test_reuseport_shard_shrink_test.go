package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-reuseport-shard-shrink"
)

func testListenerConfig() impl.ListenerConfig {
	return impl.ListenerConfig{
		Shards:      4,
		PerShard:    2,
		SweepBudget: 2,
	}
}

func newListener(t *testing.T, cfg impl.ListenerConfig) *impl.ReusePortListener {
	t.Helper()
	listener := impl.NewReusePortListener(cfg)
	if listener == nil {
		t.Fatal("NewReusePortListener returned nil")
	}
	return listener
}

func mustAccept(t *testing.T, listener *impl.ReusePortListener, conn string) impl.AcceptReceipt {
	t.Helper()
	receipt, err := listener.Accept(conn)
	if err != nil {
		t.Fatalf("Accept(%s): %v", conn, err)
	}
	return receipt
}

func mustClose(t *testing.T, listener *impl.ReusePortListener, conn string) {
	t.Helper()
	if err := listener.Close(conn); err != nil {
		t.Fatalf("Close(%s): %v", conn, err)
	}
}

func mustSweep(t *testing.T, listener *impl.ReusePortListener) impl.SweepReport {
	t.Helper()
	report, err := listener.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	return report
}

func TestNewListenerStartsEmpty(t *testing.T) {
	cfg := testListenerConfig()
	listener := newListener(t, cfg)
	if got := listener.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := listener.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh listener", got)
	}
	if got := listener.ShardCount(); got != 4 {
		t.Fatalf("ShardCount() = %d, want 4", got)
	}
	shards := listener.ShardStats()
	if len(shards) != 4 {
		t.Fatalf("ShardStats() = %+v, want four shards", shards)
	}
	for _, shard := range shards {
		if shard.Connections != 0 || shard.Open != 0 || shard.Capacity != 2 || shard.Generation != 1 {
			t.Fatalf("shard %d = %+v, want an empty shard at generation 1", shard.Shard, shard)
		}
	}
	if _, ok := listener.ShardStat(9); ok {
		t.Fatal("ShardStat reported a shard that was never created")
	}
	if got := listener.ShardLoad(0); got != 0 {
		t.Fatalf("ShardLoad(0) = %d, want 0", got)
	}
	if _, ok := listener.ShardOf("c1"); ok {
		t.Fatal("ShardOf reported a connection that was never accepted")
	}
	if got := listener.ShardMap(); len(got) != 0 {
		t.Fatalf("ShardMap() = %+v, want none", got)
	}
	if _, ok := listener.Connection("c1"); ok {
		t.Fatal("Connection reported a connection that was never accepted")
	}
	if got := listener.Connections(); len(got) != 0 {
		t.Fatalf("Connections() = %+v, want none", got)
	}
	if got := listener.Open(); got != 0 {
		t.Fatalf("Open() = %d, want 0", got)
	}
	if got := listener.Closed(); got != 0 {
		t.Fatalf("Closed() = %d, want 0", got)
	}
	if got := listener.Capacity(); got != 8 {
		t.Fatalf("Capacity() = %d, want 8", got)
	}
	stats := listener.Stats()
	if stats.Conns != 0 || stats.Shards != 4 || stats.Open != 0 || stats.Closed != 0 || stats.Capacity != 8 || stats.Accepts != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty listener at generation 1", stats)
	}
	audit, err := listener.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Shards != 4 || audit.Conns != 0 || audit.Open != 0 || audit.Closed != 0 || audit.Load != 0 {
		t.Fatalf("Audit() = %+v, want a consistent empty listener", audit)
	}
}

func TestConfigureGrowsShards(t *testing.T) {
	cfg := testListenerConfig()
	listener := newListener(t, cfg)
	mustAccept(t, listener, "c1")
	wider := impl.ListenerConfig{Shards: 6, PerShard: 3, SweepBudget: 4}
	if err := listener.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := listener.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := listener.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := listener.ShardCount(); got != 6 {
		t.Fatalf("ShardCount() = %d, want 6", got)
	}
	if got := listener.Capacity(); got != 18 {
		t.Fatalf("Capacity() = %d, want 18", got)
	}
	if got := listener.Connections(); len(got) != 1 {
		t.Fatalf("Connections() = %+v, want the accepted connection", got)
	}
	if _, ok := listener.ShardOf("c1"); !ok {
		t.Fatal("ShardOf lost the connection after growing the shard count")
	}
	if _, ok := listener.ShardStat(5); !ok {
		t.Fatal("ShardStat did not report the new shard")
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testListenerConfig()
	listener := newListener(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ListenerConfig
	}{
		{"zero shards", impl.ListenerConfig{Shards: 0, PerShard: 2, SweepBudget: 2}},
		{"zero per shard", impl.ListenerConfig{Shards: 4, PerShard: 0, SweepBudget: 2}},
		{"zero sweep", impl.ListenerConfig{Shards: 4, PerShard: 2, SweepBudget: 0}},
		{"negative shards", impl.ListenerConfig{Shards: -1, PerShard: 2, SweepBudget: 2}},
	}
	for _, testCase := range cases {
		if err := listener.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustAccept(t, listener, "c1")
	mustAccept(t, listener, "c2")
	if err := listener.Configure(impl.ListenerConfig{Shards: 1, PerShard: 1, SweepBudget: 2}); !errors.Is(err, impl.ErrShardCapacity) {
		t.Fatalf("Configure below the accepted connections = %v, want ErrShardCapacity", err)
	}
	if got := listener.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := listener.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	valid := impl.ListenerConfig{Shards: 6, PerShard: 3, SweepBudget: 4}
	if err := listener.Configure(valid); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := listener.Config(); got != valid {
		t.Fatalf("Config() = %+v, want %+v", got, valid)
	}
	if got := listener.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestAcceptPlacesLeastLoaded(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	for i := 1; i <= 4; i++ {
		conn := fmt.Sprintf("c-%d", i)
		receipt := mustAccept(t, listener, conn)
		if receipt.Conn != conn || receipt.State != impl.ConnOpen || receipt.Shard != i-1 || receipt.Generation != 1 {
			t.Fatalf("Accept(%s) = %+v, want shard %d", conn, receipt, i-1)
		}
	}
	for i := 0; i < 4; i++ {
		shard, ok := listener.ShardStat(i)
		if !ok || shard.Connections != 1 || shard.Open != 1 || shard.Capacity != 2 {
			t.Fatalf("ShardStat(%d) = %+v/%v, want one open connection", i, shard, ok)
		}
		if got := listener.ShardLoad(i); got != 1 {
			t.Fatalf("ShardLoad(%d) = %d, want 1", i, got)
		}
	}
	if got := listener.Open(); got != 4 {
		t.Fatalf("Open() = %d, want 4", got)
	}
	if got := listener.Closed(); got != 0 {
		t.Fatalf("Closed() = %d, want 0", got)
	}
	if got := listener.ShardMap(); len(got) != 4 || got["c-1"] != 0 || got["c-4"] != 3 {
		t.Fatalf("ShardMap() = %+v, want four mapped connections", got)
	}
	stats := listener.Stats()
	if stats.Conns != 4 || stats.Open != 4 || stats.Closed != 0 || stats.Accepts != 4 || stats.Capacity != 8 {
		t.Fatalf("Stats() = %+v, want four accepted connections", stats)
	}
}

func TestCloseMarksConnectionClosed(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	mustAccept(t, listener, "c1")
	mustAccept(t, listener, "c2")
	mustClose(t, listener, "c1")
	info, ok := listener.Connection("c1")
	if !ok || info.State != impl.ConnClosed || info.Shard != 0 {
		t.Fatalf("Connection(c1) = %+v/%v, want a closed connection on shard 0", info, ok)
	}
	if shard, ok := listener.ShardOf("c1"); !ok || shard != 0 {
		t.Fatalf("ShardOf(c1) = %d/%v, want the closed record to keep its shard", shard, ok)
	}
	if got := listener.Open(); got != 1 {
		t.Fatalf("Open() = %d, want 1", got)
	}
	if got := listener.Closed(); got != 1 {
		t.Fatalf("Closed() = %d, want 1", got)
	}
	if got := listener.Connections(); len(got) != 2 {
		t.Fatalf("Connections() = %+v, want the closed record until a sweep", got)
	}
	if got := listener.ShardLoad(0); got != 1 {
		t.Fatalf("ShardLoad(0) = %d, want the closed record still counted", got)
	}
	if got := listener.ShardMap(); len(got) != 2 {
		t.Fatalf("ShardMap() = %+v, want both records", got)
	}
	stats := listener.Stats()
	if stats.Closes != 1 || stats.Open != 1 || stats.Closed != 1 {
		t.Fatalf("Stats() = %+v, want one close", stats)
	}
}

func TestSweepRemovesClosedRecords(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	mustAccept(t, listener, "c1")
	mustAccept(t, listener, "c2")
	mustAccept(t, listener, "c3")
	mustClose(t, listener, "c1")
	mustClose(t, listener, "c2")
	report := mustSweep(t, listener)
	if report.Removed != 2 || report.Remaining != 0 || report.Generation != 2 {
		t.Fatalf("Sweep() = %+v, want the two closed records removed", report)
	}
	if _, ok := listener.Connection("c1"); ok {
		t.Fatal("Connection reported a swept record")
	}
	if _, ok := listener.Connection("c2"); ok {
		t.Fatal("Connection reported a swept record")
	}
	if got := listener.Connections(); len(got) != 1 || got[0].Conn != "c3" {
		t.Fatalf("Connections() = %+v, want c3 only", got)
	}
	if got := listener.Closed(); got != 0 {
		t.Fatalf("Closed() = %d, want 0", got)
	}
	if got := listener.Open(); got != 1 {
		t.Fatalf("Open() = %d, want 1", got)
	}
	stats := listener.Stats()
	if stats.Sweeps != 1 || stats.Removed != 2 || stats.Conns != 1 {
		t.Fatalf("Stats() = %+v, want two removed records", stats)
	}
}

func TestAuditReconcilesShards(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	mustAccept(t, listener, "c1")
	mustAccept(t, listener, "c2")
	mustAccept(t, listener, "c3")
	mustClose(t, listener, "c1")
	audit, err := listener.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Shards != 4 || audit.Conns != 3 || audit.Open != 2 || audit.Closed != 1 || audit.Load != 3 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want three records over four shards", audit)
	}
	report := mustSweep(t, listener)
	if report.Removed != 1 || report.Remaining != 0 || report.Generation != 2 {
		t.Fatalf("Sweep() = %+v, want the closed record removed", report)
	}
	again, err := listener.Audit()
	if err != nil {
		t.Fatalf("Audit after the sweep: %v", err)
	}
	if !again.Consistent || again.Conns != 2 || again.Open != 2 || again.Closed != 0 || again.Load != 2 || again.Generation != 2 {
		t.Fatalf("Audit() after the sweep = %+v, want two open records", again)
	}
}

func TestAcceptRejectsEmptyAndDuplicate(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	if _, err := listener.Accept(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Accept with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	mustAccept(t, listener, "c1")
	if _, err := listener.Accept("c1"); !errors.Is(err, impl.ErrConnExists) {
		t.Fatalf("duplicate Accept = %v, want ErrConnExists", err)
	}
	stats := listener.Stats()
	if stats.Accepts != 1 || stats.Rejected != 2 || stats.Conns != 1 {
		t.Fatalf("Stats() = %+v, want one accepted and two rejected", stats)
	}
}

func TestCloseRejectsUnknownAndRepeated(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	if err := listener.Close("missing"); !errors.Is(err, impl.ErrConnMissing) {
		t.Fatalf("Close on an unknown connection = %v, want ErrConnMissing", err)
	}
	if err := listener.Close(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Close with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	mustAccept(t, listener, "c1")
	mustClose(t, listener, "c1")
	if err := listener.Close("c1"); !errors.Is(err, impl.ErrConnState) {
		t.Fatalf("repeated Close = %v, want ErrConnState", err)
	}
	stats := listener.Stats()
	if stats.Closes != 1 || stats.Rejected != 3 || stats.Closed != 1 {
		t.Fatalf("Stats() = %+v, want one close and three rejections", stats)
	}
}

func TestSweepWithoutClosedConnections(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	mustAccept(t, listener, "c1")
	report := mustSweep(t, listener)
	if report.Removed != 0 || report.Remaining != 0 || report.Generation != 1 {
		t.Fatalf("empty Sweep() = %+v, want no change", report)
	}
	mustAccept(t, listener, "c2")
	if got := listener.Open(); got != 2 {
		t.Fatalf("Open() = %d, want 2", got)
	}
	stats := listener.Stats()
	if stats.Sweeps != 0 || stats.Removed != 0 || stats.Conns != 2 {
		t.Fatalf("Stats() = %+v, want no sweep recorded", stats)
	}
}

func TestShardCapacityEnforced(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	for i := 1; i <= 8; i++ {
		mustAccept(t, listener, fmt.Sprintf("c-%d", i))
	}
	if _, err := listener.Accept("c-9"); !errors.Is(err, impl.ErrShardFull) {
		t.Fatalf("Accept beyond the shard capacity = %v, want ErrShardFull", err)
	}
	for i := 0; i < 4; i++ {
		shard, ok := listener.ShardStat(i)
		if !ok || shard.Connections != 2 || shard.Open != 2 {
			t.Fatalf("ShardStat(%d) = %+v/%v, want two connections", i, shard, ok)
		}
	}
	if got := listener.Capacity(); got != 8 {
		t.Fatalf("Capacity() = %d, want 8", got)
	}
	if got := listener.Open(); got != 8 {
		t.Fatalf("Open() = %d, want 8", got)
	}
	stats := listener.Stats()
	if stats.Accepts != 8 || stats.Rejected != 1 || stats.Capacity != 8 {
		t.Fatalf("Stats() = %+v, want eight accepted connections", stats)
	}
}

func TestSweepBudgetEnforced(t *testing.T) {
	cfg := impl.ListenerConfig{Shards: 4, PerShard: 2, SweepBudget: 1}
	listener := newListener(t, cfg)
	mustAccept(t, listener, "c1")
	mustAccept(t, listener, "c2")
	mustAccept(t, listener, "c3")
	mustClose(t, listener, "c1")
	mustClose(t, listener, "c2")
	mustClose(t, listener, "c3")
	first := mustSweep(t, listener)
	if first.Removed != 1 || first.Remaining != 2 || first.Generation != 2 {
		t.Fatalf("first Sweep = %+v, want one record per pass", first)
	}
	second := mustSweep(t, listener)
	if second.Removed != 1 || second.Remaining != 1 || second.Generation != 3 {
		t.Fatalf("second Sweep = %+v, want one record per pass", second)
	}
	third := mustSweep(t, listener)
	if third.Removed != 1 || third.Remaining != 0 || third.Generation != 4 {
		t.Fatalf("third Sweep = %+v, want the last record removed", third)
	}
	empty := mustSweep(t, listener)
	if empty.Removed != 0 || empty.Remaining != 0 || empty.Generation != 4 {
		t.Fatalf("empty Sweep = %+v, want no change", empty)
	}
	stats := listener.Stats()
	if stats.Sweeps != 3 || stats.Removed != 3 || stats.Closes != 3 || stats.Conns != 0 {
		t.Fatalf("Stats() = %+v, want three removed records", stats)
	}
}

func TestSnapshotRoundTripKeepsListener(t *testing.T) {
	cfg := testListenerConfig()
	listener := newListener(t, cfg)
	for i := 1; i <= 5; i++ {
		mustAccept(t, listener, fmt.Sprintf("c-%d", i))
	}
	mustClose(t, listener, "c-2")
	data, err := listener.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewReusePortListener(impl.ListenerConfig{Shards: 1, PerShard: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.ShardCount(); got != 4 {
		t.Fatalf("ShardCount() after restore = %d, want 4", got)
	}
	if got := fresh.Connections(); len(got) != 5 {
		t.Fatalf("Connections() after restore = %+v, want five records", got)
	}
	if got := fresh.Open(); got != 4 {
		t.Fatalf("Open() after restore = %d, want 4", got)
	}
	if got := fresh.Closed(); got != 1 {
		t.Fatalf("Closed() after restore = %d, want 1", got)
	}
	for i := 1; i <= 5; i++ {
		conn := fmt.Sprintf("c-%d", i)
		if _, ok := fresh.ShardOf(conn); !ok {
			t.Fatalf("ShardOf(%s) is missing after restore", conn)
		}
	}
	if info, ok := fresh.Connection("c-2"); !ok || info.State != impl.ConnClosed || info.Shard != 1 {
		t.Fatalf("Connection(c-2) after restore = %+v/%v, want the closed record", info, ok)
	}
	if got := fresh.ShardMap(); len(got) != 5 {
		t.Fatalf("ShardMap() after restore = %+v, want five records", got)
	}
	receipt := mustAccept(t, fresh, "c-6")
	if receipt.Shard != 1 || receipt.State != impl.ConnOpen {
		t.Fatalf("Accept after restore = %+v, want shard 1", receipt)
	}
	mustClose(t, fresh, "c-6")
	report := mustSweep(t, fresh)
	if report.Removed != 2 || report.Remaining != 0 || report.Generation != 2 {
		t.Fatalf("Sweep after restore = %+v, want the two closed records removed", report)
	}
	if got := fresh.Connections(); len(got) != 4 {
		t.Fatalf("Connections() after the sweep = %+v, want four open records", got)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	listener := newListener(t, testListenerConfig())
	mustAccept(t, listener, "c1")
	mustAccept(t, listener, "c2")
	mustClose(t, listener, "c2")
	good, err := listener.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-listener-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := listener.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := listener.Connections(); len(got) != 2 {
			t.Fatalf("Connections() after rejected payload %d = %+v, want the live records", i, got)
		}
		if info, ok := listener.Connection("c2"); !ok || info.State != impl.ConnClosed {
			t.Fatalf("Connection(c2) after rejected payload %d = %+v/%v, want the closed record", i, info, ok)
		}
		if got := listener.Open(); got != 1 {
			t.Fatalf("Open() after rejected payload %d = %d, want 1", i, got)
		}
		if got := listener.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	mustAccept(t, listener, "c3")
	if got := listener.Open(); got != 2 {
		t.Fatalf("Open() after rejected payloads = %d, want 2", got)
	}
	stats := listener.Stats()
	if stats.Accepts != 3 || stats.Closes != 1 || stats.Conns != 3 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live ledger", stats)
	}
}

func TestParallelAcceptsDistinctConnections(t *testing.T) {
	cfg := impl.ListenerConfig{Shards: 8, PerShard: 4, SweepBudget: 2}
	listener := newListener(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			conn := fmt.Sprintf("c-%d", index)
			if _, err := listener.Accept(conn); err != nil {
				failures <- fmt.Errorf("Accept(%s): %w", conn, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel accept: %v", err)
	}
	if got := listener.Open(); got != workers {
		t.Fatalf("Open() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		conn := fmt.Sprintf("c-%d", i)
		shard, ok := listener.ShardOf(conn)
		if !ok || shard < 0 || shard >= 8 {
			t.Fatalf("ShardOf(%s) = %d/%v, want a shard within the mapping", conn, shard, ok)
		}
	}
	total := 0
	for _, shard := range listener.ShardStats() {
		if shard.Connections > cfg.PerShard {
			t.Fatalf("shard %d = %+v, want at most %d records", shard.Shard, shard, cfg.PerShard)
		}
		total += shard.Connections
	}
	if total != workers {
		t.Fatalf("shard record total = %d, want %d", total, workers)
	}
	stats := listener.Stats()
	if stats.Accepts != workers || stats.Rejected != 0 || stats.Conns != workers {
		t.Fatalf("Stats() = %+v, want %d accepted connections", stats, workers)
	}
}
