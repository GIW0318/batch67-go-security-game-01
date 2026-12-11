package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-arp-neighbor-probe"
)

func testNeighborConfig() impl.NeighborConfig {
	return impl.NeighborConfig{
		MaxPending: 4,
		MaxEntries: 8,
		MaxProbes:  3,
	}
}

func newTestTable(t *testing.T, cfg impl.NeighborConfig) *impl.NeighborTable {
	t.Helper()
	return impl.NewNeighborTable(cfg)
}

func mustResolve(t *testing.T, tbl *impl.NeighborTable, ip string) impl.Neighbor {
	t.Helper()
	n, err := tbl.Resolve(ip)
	if err != nil {
		t.Fatalf("Resolve(%q) failed: %v", ip, err)
	}
	return n
}

func mustComplete(t *testing.T, tbl *impl.NeighborTable, ip, mac string) impl.Neighbor {
	t.Helper()
	if _, err := tbl.StartProbe(ip); err != nil {
		t.Fatalf("StartProbe(%q) failed: %v", ip, err)
	}
	n, err := tbl.CompleteProbe(ip, mac)
	if err != nil {
		t.Fatalf("CompleteProbe(%q) failed: %v", ip, err)
	}
	return n
}

func TestNewTableStartsEmpty(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	if got := tbl.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	n := mustResolve(t, tbl, "10.0.0.1")
	if n.IP != "10.0.0.1" || n.State != impl.NeighborIncomplete || n.Probes != 0 || n.MAC != "" {
		t.Fatalf("neighbor = %+v, want an incomplete entry for 10.0.0.1", n)
	}
	if got := tbl.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
}

func TestConfigureReplacesTableLimits(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	cfg := impl.NeighborConfig{MaxPending: 12, MaxEntries: 16, MaxProbes: 5}
	if err := tbl.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := tbl.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		mustResolve(t, tbl, fmt.Sprintf("10.1.0.%d", i))
	}
	if got := tbl.Usage(); got != 10 {
		t.Fatalf("Usage() = %d, want 10", got)
	}
	if got := tbl.Pending(); got != 10 {
		t.Fatalf("Pending() = %d, want 10", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	cases := []impl.NeighborConfig{
		{MaxPending: 0, MaxEntries: 8, MaxProbes: 3},
		{MaxPending: 4, MaxEntries: 0, MaxProbes: 3},
		{MaxPending: 4, MaxEntries: 8, MaxProbes: 0},
	}
	for i, cfg := range cases {
		if err := tbl.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := tbl.Config(); got != testNeighborConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
	if got := tbl.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0 after rejected configuration", got)
	}
}

func TestResolveQueuesPendingProbes(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	mustResolve(t, tbl, "10.0.0.1")
	mustResolve(t, tbl, "10.0.0.2")
	if got := tbl.QueueLen(); got != 2 {
		t.Fatalf("QueueLen() = %d, want 2", got)
	}
	order := tbl.Order()
	if len(order) != 2 || order[0] != "10.0.0.1" || order[1] != "10.0.0.2" {
		t.Fatalf("Order() = %v, want the two addresses in insertion order", order)
	}
	next, ok := tbl.NextProbe()
	if !ok || next != "10.0.0.1" {
		t.Fatalf("NextProbe() = %q/%v, want 10.0.0.1", next, ok)
	}
}

func TestCompleteProbeLearnsMACAndReachable(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	mustResolve(t, tbl, "10.0.0.1")
	n := mustComplete(t, tbl, "10.0.0.1", "aa:bb:cc:dd:ee:01")
	if n.State != impl.NeighborReachable || n.MAC != "aa:bb:cc:dd:ee:01" || n.Probes != 1 {
		t.Fatalf("neighbor = %+v, want a reachable entry with the learned MAC", n)
	}
	if got := tbl.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	if got := tbl.ReachableCount(); got != 1 {
		t.Fatalf("ReachableCount() = %d, want 1", got)
	}
	stats := tbl.Stats()
	if stats.Probes != 1 || stats.Replies != 1 || stats.Reachable != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one probe and one reply", stats)
	}
}

func TestStartProbeCountsAttempts(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	mustResolve(t, tbl, "10.0.0.1")
	for i := 0; i < 2; i++ {
		n, err := tbl.StartProbe("10.0.0.1")
		if err != nil {
			t.Fatalf("StartProbe %d failed: %v", i, err)
		}
		if n.Probes != i+1 {
			t.Fatalf("StartProbe %d probes = %d, want %d", i, n.Probes, i+1)
		}
	}
	if got := tbl.Stats().Probes; got != 2 {
		t.Fatalf("Stats().Probes = %d, want 2", got)
	}
	next, ok := tbl.NextProbe()
	if !ok || next != "10.0.0.1" {
		t.Fatalf("NextProbe() = %q/%v, want the address still incomplete", next, ok)
	}
}

func TestLearnRefreshesStaleEntry(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	mustResolve(t, tbl, "10.0.0.1")
	mustComplete(t, tbl, "10.0.0.1", "aa:bb:cc:dd:ee:01")
	if err := tbl.MarkStale("10.0.0.1"); err != nil {
		t.Fatalf("MarkStale failed: %v", err)
	}
	if n, _ := tbl.NeighborOf("10.0.0.1"); n.State != impl.NeighborStale {
		t.Fatalf("neighbor = %+v, want the stale state", n)
	}
	n, err := tbl.Learn("10.0.0.1", "aa:bb:cc:dd:ee:02")
	if err != nil {
		t.Fatalf("Learn failed: %v", err)
	}
	if n.State != impl.NeighborReachable || n.MAC != "aa:bb:cc:dd:ee:02" {
		t.Fatalf("neighbor = %+v, want a reachable entry with the new MAC", n)
	}
	stats := tbl.Stats()
	if stats.Reachable != 1 || stats.Stale != 0 {
		t.Fatalf("stats = %+v, want the entry reachable again", stats)
	}
}

func TestResolveRejectsEmptyAddress(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	if _, err := tbl.Resolve(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Resolve(\"\") error = %v, want ErrInvalidArgument", err)
	}
	if got := tbl.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestCompleteProbeRejectsUnknownAddress(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	if _, err := tbl.CompleteProbe("10.0.0.9", "aa:bb:cc:dd:ee:09"); !errors.Is(err, impl.ErrNeighborNotFound) {
		t.Fatalf("CompleteProbe error = %v, want ErrNeighborNotFound", err)
	}
	if _, err := tbl.FailProbe("10.0.0.9"); !errors.Is(err, impl.ErrNeighborNotFound) {
		t.Fatalf("FailProbe error = %v, want ErrNeighborNotFound", err)
	}
	if got := tbl.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestCompleteProbeRejectsEmptyMAC(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	mustResolve(t, tbl, "10.0.0.1")
	if _, err := tbl.StartProbe("10.0.0.1"); err != nil {
		t.Fatalf("StartProbe failed: %v", err)
	}
	if _, err := tbl.CompleteProbe("10.0.0.1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CompleteProbe empty MAC error = %v, want ErrInvalidArgument", err)
	}
	n, ok := tbl.NeighborOf("10.0.0.1")
	if !ok || n.State != impl.NeighborIncomplete || n.Probes != 1 {
		t.Fatalf("neighbor = %+v/%v, want the incomplete entry untouched", n, ok)
	}
	if got := tbl.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
}

func TestExpireRejectsReachableEntry(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	mustResolve(t, tbl, "10.0.0.1")
	mustComplete(t, tbl, "10.0.0.1", "aa:bb:cc:dd:ee:01")
	if err := tbl.Expire("10.0.0.1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Expire reachable error = %v, want ErrInvalidArgument", err)
	}
	if _, ok := tbl.NeighborOf("10.0.0.1"); !ok {
		t.Fatalf("reachable entry was removed by an invalid Expire")
	}
	if got := tbl.Flush(); got != 0 {
		t.Fatalf("Flush() = %d, want 0 when nothing failed", got)
	}
}

func TestPendingCapEnforcedAndReleased(t *testing.T) {
	cfg := testNeighborConfig()
	cfg.MaxPending = 1
	cfg.MaxEntries = 4
	tbl := newTestTable(t, cfg)
	mustResolve(t, tbl, "10.0.0.1")
	if _, err := tbl.Resolve("10.0.0.2"); !errors.Is(err, impl.ErrPendingFull) {
		t.Fatalf("Resolve over pending cap error = %v, want ErrPendingFull", err)
	}
	if got := tbl.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	mustComplete(t, tbl, "10.0.0.1", "aa:bb:cc:dd:ee:01")
	mustResolve(t, tbl, "10.0.0.2")
	if got := tbl.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1 after the slot was released", got)
	}
}

func TestEntryAndProbeCapsEnforced(t *testing.T) {
	cfg := testNeighborConfig()
	cfg.MaxEntries = 2
	cfg.MaxProbes = 2
	tbl := newTestTable(t, cfg)
	mustResolve(t, tbl, "10.0.0.1")
	mustResolve(t, tbl, "10.0.0.2")
	if _, err := tbl.Resolve("10.0.0.3"); !errors.Is(err, impl.ErrTableFull) {
		t.Fatalf("Resolve over entry cap error = %v, want ErrTableFull", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := tbl.StartProbe("10.0.0.1"); err != nil {
			t.Fatalf("StartProbe %d failed: %v", i, err)
		}
	}
	if _, err := tbl.StartProbe("10.0.0.1"); !errors.Is(err, impl.ErrProbeLimit) {
		t.Fatalf("StartProbe over limit error = %v, want ErrProbeLimit", err)
	}
	if n, _ := tbl.NeighborOf("10.0.0.1"); n.Probes != 2 {
		t.Fatalf("neighbor = %+v, want the probe count to stay at 2", n)
	}
}

func TestSnapshotRestoresPendingAndReachable(t *testing.T) {
	tbl := newTestTable(t, testNeighborConfig())
	mustResolve(t, tbl, "10.0.0.1")
	mustComplete(t, tbl, "10.0.0.1", "aa:bb:cc:dd:ee:01")
	mustResolve(t, tbl, "10.0.0.2")
	data, err := tbl.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewNeighborTable(testNeighborConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	n, ok := restored.NeighborOf("10.0.0.1")
	if !ok || n.State != impl.NeighborReachable || n.MAC != "aa:bb:cc:dd:ee:01" {
		t.Fatalf("restored neighbor = %+v/%v, want the reachable entry", n, ok)
	}
	if got := restored.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
	next, ok := restored.NextProbe()
	if !ok || next != "10.0.0.2" {
		t.Fatalf("NextProbe() = %q/%v, want 10.0.0.2", next, ok)
	}
	stats := restored.Stats()
	if stats.Probes != 1 || stats.Replies != 1 || stats.Entries != 2 {
		t.Fatalf("stats = %+v, want one probe, one reply and two entries", stats)
	}
}

func TestConcurrentResolveDifferentAddresses(t *testing.T) {
	cfg := testNeighborConfig()
	cfg.MaxPending = 16
	cfg.MaxEntries = 16
	tbl := newTestTable(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = tbl.Resolve(fmt.Sprintf("10.9.0.%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Resolve %d failed: %v", i, err)
		}
	}
	if got := tbl.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	if got := tbl.Pending(); got != workers {
		t.Fatalf("Pending() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := tbl.NeighborOf(fmt.Sprintf("10.9.0.%d", i)); !ok {
			t.Fatalf("address %d missing after concurrent resolution", i)
		}
	}
}
