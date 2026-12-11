package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-mac-learning-aging"
)

func testMacConfig() impl.MacConfig {
	return impl.MacConfig{MaxEntries: 4, AgingTicks: 10}
}

func newTestMacTable(t *testing.T, cfg impl.MacConfig) *impl.MacTable {
	t.Helper()
	return impl.NewMacTable(cfg)
}

func mustLearn(t *testing.T, tbl *impl.MacTable, mac, port string, tick int64) impl.MacEntry {
	t.Helper()
	e, err := tbl.Learn(mac, port, tick)
	if err != nil {
		t.Fatalf("Learn(%q, %q) failed: %v", mac, port, err)
	}
	return e
}

func TestNewMacTableStartsEmpty(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	if got := tbl.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	e := mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p1", 5)
	if e.MAC != "aa:bb:cc:dd:ee:01" || e.Port != "p1" || e.Static || e.LastSeen != 5 || e.Moves != 0 {
		t.Fatalf("entry = %+v, want a dynamic entry learned at tick 5", e)
	}
	if got := tbl.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if got := tbl.Stats().Learned; got != 1 {
		t.Fatalf("Stats().Learned = %d, want 1", got)
	}
}

func TestConfigureReplacesTableLimits(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	cfg := impl.MacConfig{MaxEntries: 8, AgingTicks: 100}
	if err := tbl.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := tbl.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustLearn(t, tbl, fmt.Sprintf("mac-%02d", i), "p1", int64(i))
	}
	if got := tbl.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	if got := tbl.Aging(); got != 100 {
		t.Fatalf("Aging() = %d, want 100", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	cases := []impl.MacConfig{
		{MaxEntries: 0, AgingTicks: 10},
		{MaxEntries: 4, AgingTicks: 0},
		{MaxEntries: 4, AgingTicks: -1},
	}
	for i, cfg := range cases {
		if err := tbl.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := tbl.Config(); got != testMacConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestLearnRecordsPort(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p1", 3)
	e, ok := tbl.Lookup("aa:bb:cc:dd:ee:01")
	if !ok || e.Port != "p1" || e.LastSeen != 3 {
		t.Fatalf("Lookup() = %+v/%v, want the learned entry", e, ok)
	}
	if port, ok := tbl.PortOf("aa:bb:cc:dd:ee:01"); !ok || port != "p1" {
		t.Fatalf("PortOf() = %q/%v, want p1", port, ok)
	}
	order := tbl.Order()
	if len(order) != 1 || order[0] != "aa:bb:cc:dd:ee:01" {
		t.Fatalf("Order() = %v, want the learned address", order)
	}
}

func TestLearnRefreshesSamePort(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p1", 5)
	e := mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p1", 20)
	if e.LastSeen != 20 || e.Moves != 0 || e.Port != "p1" {
		t.Fatalf("entry = %+v, want the same port refreshed at tick 20", e)
	}
	stats := tbl.Stats()
	if stats.Learned != 1 || stats.Refreshed != 1 || stats.Moved != 0 {
		t.Fatalf("stats = %+v, want one learn and one refresh", stats)
	}
}

func TestLearnTracksPortMove(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p1", 1)
	e := mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p2", 2)
	if e.Port != "p2" || e.Moves != 1 || e.LastSeen != 2 {
		t.Fatalf("entry = %+v, want the entry moved to p2", e)
	}
	if got := tbl.MovesOf("aa:bb:cc:dd:ee:01"); got != 1 {
		t.Fatalf("MovesOf() = %d, want 1", got)
	}
	if got := tbl.Stats().Moved; got != 1 {
		t.Fatalf("Stats().Moved = %d, want 1", got)
	}
}

func TestAgeDropsIdleDynamicEntries(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	mustLearn(t, tbl, "old", "p1", 0)
	mustLearn(t, tbl, "fresh", "p1", 15)
	if got := tbl.Age(20); got != 1 {
		t.Fatalf("Age() = %d, want 1", got)
	}
	if _, ok := tbl.Lookup("old"); ok {
		t.Fatalf("old entry still present after aging")
	}
	if e, ok := tbl.Lookup("fresh"); !ok || e.LastSeen != 15 {
		t.Fatalf("fresh entry = %+v/%v, want it kept", e, ok)
	}
	if got := tbl.Stats().Aged; got != 1 {
		t.Fatalf("Stats().Aged = %d, want 1", got)
	}
}

func TestLearnRejectsBadIdentity(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	cases := []struct {
		mac  string
		port string
		tick int64
	}{
		{"", "p1", 1},
		{"aa:bb:cc:dd:ee:01", "", 1},
		{"aa:bb:cc:dd:ee:01", "p1", -1},
	}
	for i, tc := range cases {
		if _, err := tbl.Learn(tc.mac, tc.port, tc.tick); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Learn error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := tbl.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestPinAndForgetRejectUnknownMAC(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	if err := tbl.Pin("missing"); !errors.Is(err, impl.ErrMacNotFound) {
		t.Fatalf("Pin error = %v, want ErrMacNotFound", err)
	}
	if err := tbl.Unpin("missing"); !errors.Is(err, impl.ErrMacNotFound) {
		t.Fatalf("Unpin error = %v, want ErrMacNotFound", err)
	}
	if err := tbl.Forget("missing"); !errors.Is(err, impl.ErrMacNotFound) {
		t.Fatalf("Forget error = %v, want ErrMacNotFound", err)
	}
	if got := tbl.MovesOf("missing"); got != 0 {
		t.Fatalf("MovesOf(missing) = %d, want 0", got)
	}
	if tbl.IsStatic("missing") {
		t.Fatalf("IsStatic(missing) = true, want false")
	}
}

func TestLearnRejectsMoveOfPinnedEntry(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p1", 1)
	if err := tbl.Pin("aa:bb:cc:dd:ee:01"); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	if _, err := tbl.Learn("aa:bb:cc:dd:ee:01", "p2", 2); !errors.Is(err, impl.ErrMacStatic) {
		t.Fatalf("pinned move error = %v, want ErrMacStatic", err)
	}
	if port, _ := tbl.PortOf("aa:bb:cc:dd:ee:01"); port != "p1" {
		t.Fatalf("port = %q, want p1 after the rejected move", port)
	}
	if err := tbl.Unpin("aa:bb:cc:dd:ee:01"); err != nil {
		t.Fatalf("Unpin failed: %v", err)
	}
	e := mustLearn(t, tbl, "aa:bb:cc:dd:ee:01", "p2", 3)
	if e.Port != "p2" || e.Moves != 1 {
		t.Fatalf("entry = %+v, want the move to succeed after unpinning", e)
	}
}

func TestFlushPortKeepsPinnedEntries(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	mustLearn(t, tbl, "dynamic", "p1", 1)
	mustLearn(t, tbl, "pinned", "p1", 1)
	mustLearn(t, tbl, "other", "p2", 1)
	if err := tbl.Pin("pinned"); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	if got := tbl.FlushPort("p1"); got != 1 {
		t.Fatalf("FlushPort() = %d, want 1", got)
	}
	if _, ok := tbl.Lookup("dynamic"); ok {
		t.Fatalf("dynamic entry still present after flushing its port")
	}
	if _, ok := tbl.Lookup("pinned"); !ok {
		t.Fatalf("pinned entry was flushed from p1")
	}
	if _, ok := tbl.Lookup("other"); !ok {
		t.Fatalf("entry on another port was flushed")
	}
	if got := tbl.Stats().Flushed; got != 1 {
		t.Fatalf("Stats().Flushed = %d, want 1", got)
	}
}

func TestEntryCapEnforced(t *testing.T) {
	cfg := testMacConfig()
	cfg.MaxEntries = 2
	tbl := newTestMacTable(t, cfg)
	mustLearn(t, tbl, "a", "p1", 1)
	mustLearn(t, tbl, "b", "p1", 1)
	if _, err := tbl.Learn("c", "p1", 1); !errors.Is(err, impl.ErrTableFull) {
		t.Fatalf("learn over cap error = %v, want ErrTableFull", err)
	}
	if got := tbl.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if err := tbl.Forget("a"); err != nil {
		t.Fatalf("Forget failed: %v", err)
	}
	mustLearn(t, tbl, "c", "p1", 1)
	if got := tbl.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want capacity to be reused", got)
	}
}

func TestAgingKeepsPinnedAndBoundaryEntries(t *testing.T) {
	cfg := testMacConfig()
	cfg.AgingTicks = 10
	tbl := newTestMacTable(t, cfg)
	mustLearn(t, tbl, "dynamic", "p1", 0)
	mustLearn(t, tbl, "pinned", "p1", 0)
	if err := tbl.Pin("pinned"); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	if got := tbl.Age(10); got != 0 {
		t.Fatalf("Age(10) = %d, want 0 at the exact window boundary", got)
	}
	if got := tbl.Age(11); got != 1 {
		t.Fatalf("Age(11) = %d, want 1", got)
	}
	if _, ok := tbl.Lookup("dynamic"); ok {
		t.Fatalf("dynamic entry still present after the aging window passed")
	}
	if e, ok := tbl.Lookup("pinned"); !ok || !e.Static {
		t.Fatalf("pinned entry = %+v/%v, want it kept", e, ok)
	}
	if got := tbl.StaticCount(); got != 1 {
		t.Fatalf("StaticCount() = %d, want 1", got)
	}
}

func TestSnapshotRestoresEntries(t *testing.T) {
	tbl := newTestMacTable(t, testMacConfig())
	mustLearn(t, tbl, "moved", "p1", 1)
	mustLearn(t, tbl, "moved", "p2", 2)
	mustLearn(t, tbl, "pinned", "p3", 1)
	if err := tbl.Pin("pinned"); err != nil {
		t.Fatalf("Pin failed: %v", err)
	}
	data, err := tbl.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewMacTable(testMacConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	moved, ok := restored.Lookup("moved")
	if !ok || moved.Port != "p2" || moved.Moves != 1 || moved.LastSeen != 2 {
		t.Fatalf("restored entry = %+v/%v, want the moved entry", moved, ok)
	}
	pinned, ok := restored.Lookup("pinned")
	if !ok || !pinned.Static {
		t.Fatalf("restored entry = %+v/%v, want the pinned entry", pinned, ok)
	}
	if got := restored.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if got := restored.StaticCount(); got != 1 {
		t.Fatalf("StaticCount() = %d, want 1", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "moved" || order[1] != "pinned" {
		t.Fatalf("Order() = %v, want [moved pinned]", order)
	}
}

func TestConcurrentLearnDifferentMACs(t *testing.T) {
	cfg := testMacConfig()
	cfg.MaxEntries = 16
	tbl := newTestMacTable(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = tbl.Learn(fmt.Sprintf("mac-%02d", i), fmt.Sprintf("p%d", i%2), 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Learn %d failed: %v", i, err)
		}
	}
	if got := tbl.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	if got := tbl.Stats().Learned; got != workers {
		t.Fatalf("Stats().Learned = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := tbl.Lookup(fmt.Sprintf("mac-%02d", i)); !ok {
			t.Fatalf("mac %d missing after concurrent learning", i)
		}
	}
}
