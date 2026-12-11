package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-conntrack-entry-reclaim"
)

func testConnConfig() impl.ConnConfig {
	return impl.ConnConfig{
		MaxEntries:  8,
		IdleTicks:   10,
		MaxPerProto: 6,
	}
}

func newTestTracker(t *testing.T, cfg impl.ConnConfig) *impl.ConnTrack {
	t.Helper()
	return impl.NewConnTrack(cfg)
}

func mustCreate(t *testing.T, tr *impl.ConnTrack, id, proto, src, dst string, tick int64) impl.Flow {
	t.Helper()
	flow, err := tr.Create(id, proto, src, dst, tick)
	if err != nil {
		t.Fatalf("Create(%q) failed: %v", id, err)
	}
	return flow
}

func TestNewTrackerStartsEmpty(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	if got := tr.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	flow := mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 1)
	if flow.ID != "f1" {
		t.Fatalf("flow = %+v, want the created flow", flow)
	}
}

func TestConfigureReplacesTrackerLimits(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	cfg := impl.ConnConfig{
		MaxEntries:  12,
		IdleTicks:   30,
		MaxPerProto: 10,
	}
	if err := tr.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := tr.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 8; i++ {
		mustCreate(t, tr, fmt.Sprintf("cfg-%d", i), "tcp", "10.1.0.1", fmt.Sprintf("10.2.0.%d", i), 1)
	}
	if got := tr.Usage(); got != 8 {
		t.Fatalf("Usage() = %d, want 8", got)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	cases := []impl.ConnConfig{
		{MaxEntries: 0, IdleTicks: 10, MaxPerProto: 6},
		{MaxEntries: 8, IdleTicks: 0, MaxPerProto: 6},
		{MaxEntries: 8, IdleTicks: 10, MaxPerProto: 0},
	}
	for i, cfg := range cases {
		if err := tr.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := tr.Config(); got != testConnConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestCreateRecordsNewFlow(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	flow := mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 7)
	if flow.ID != "f1" || flow.Proto != "tcp" || flow.Source != "10.0.0.1" || flow.Dest != "10.0.0.2" || flow.State != impl.FlowNew || flow.LastSeen != 7 {
		t.Fatalf("flow = %+v, want a new tcp flow seen at 7", flow)
	}
	stored, ok := tr.FlowOf("f1")
	if !ok || stored.State != impl.FlowNew {
		t.Fatalf("stored flow = %+v/%v, want the new flow", stored, ok)
	}
	if found, ok := tr.Lookup("tcp", "10.0.0.1", "10.0.0.2"); !ok || found.ID != "f1" {
		t.Fatalf("Lookup() = %+v/%v, want f1", found, ok)
	}
	stats := tr.Stats()
	if stats.Created != 1 || stats.Flows != 1 || stats.Established != 0 {
		t.Fatalf("stats = %+v, want one new flow", stats)
	}
}

func TestTouchRefreshesIdleDeadline(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 10)
	flow, err := tr.Touch("f1", 40)
	if err != nil {
		t.Fatalf("Touch failed: %v", err)
	}
	if flow.LastSeen != 40 || flow.State != impl.FlowNew {
		t.Fatalf("flow = %+v, want LastSeen refreshed to 40", flow)
	}
	if stats := tr.Stats(); stats.Touched != 1 {
		t.Fatalf("stats = %+v, want one touch", stats)
	}
}

func TestCloseMarksFlowClosed(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 1)
	if _, err := tr.MarkClosing("f1"); err != nil {
		t.Fatalf("MarkClosing failed: %v", err)
	}
	flow, err := tr.Close("f1")
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if flow.State != impl.FlowClosed {
		t.Fatalf("flow = %+v, want the closed state", flow)
	}
	if got, err := tr.StateOf("f1"); err != nil || got != impl.FlowClosed {
		t.Fatalf("StateOf() = %q/%v, want closed", got, err)
	}
	if stats := tr.Stats(); stats.Closed != 1 || stats.Closing != 1 {
		t.Fatalf("stats = %+v, want one closing and one closed flow", stats)
	}
}

func TestReclaimDropsIdleFlows(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	mustCreate(t, tr, "old", "tcp", "10.0.0.1", "10.0.0.2", 0)
	mustCreate(t, tr, "fresh", "tcp", "10.0.0.3", "10.0.0.4", 15)
	if got := tr.Reclaim(20); got != 1 {
		t.Fatalf("Reclaim() = %d, want 1", got)
	}
	if _, ok := tr.FlowOf("old"); ok {
		t.Fatalf("flow old still tracked after reclamation")
	}
	if _, ok := tr.FlowOf("fresh"); !ok {
		t.Fatalf("flow fresh was reclaimed before its idle window elapsed")
	}
	if stats := tr.Stats(); stats.Reclaimed != 1 || stats.Flows != 1 {
		t.Fatalf("stats = %+v, want one reclaimed flow", stats)
	}
}

func TestCreateRejectsDuplicateFlowKey(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 1)
	if _, err := tr.Create("f2", "tcp", "10.0.0.1", "10.0.0.2", 2); !errors.Is(err, impl.ErrDuplicateFlow) {
		t.Fatalf("duplicate tuple error = %v, want ErrDuplicateFlow", err)
	}
	if got := tr.Count(); got != 1 {
		t.Fatalf("Count() = %d, want the original flow only", got)
	}
}

func TestCreateRejectsUnknownProto(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	for _, proto := range []string{"", "sctp", "TCP"} {
		if _, err := tr.Create("f1", proto, "10.0.0.1", "10.0.0.2", 1); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("proto %q error = %v, want ErrInvalidArgument", proto, err)
		}
	}
	if got := tr.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestTouchRejectsClosedFlow(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 1)
	if _, err := tr.Close("f1"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := tr.Touch("f1", 20); !errors.Is(err, impl.ErrFlowClosed) {
		t.Fatalf("Touch error = %v, want ErrFlowClosed", err)
	}
	if flow, ok := tr.FlowOf("f1"); !ok || flow.LastSeen != 1 {
		t.Fatalf("flow = %+v/%v, want the closed flow untouched", flow, ok)
	}
}

func TestReclaimKeepsTouchedFlow(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 0)
	if _, err := tr.Touch("f1", 15); err != nil {
		t.Fatalf("Touch failed: %v", err)
	}
	if got := tr.Reclaim(20); got != 0 {
		t.Fatalf("Reclaim() = %d, want 0 after the flow was touched", got)
	}
	if _, ok := tr.FlowOf("f1"); !ok {
		t.Fatalf("touched flow was reclaimed")
	}
	if got := tr.Reclaimable(25); got != 0 {
		t.Fatalf("Reclaimable() = %d, want 0", got)
	}
}

func TestEntryCapEnforced(t *testing.T) {
	cfg := testConnConfig()
	cfg.MaxEntries = 2
	tr := newTestTracker(t, cfg)
	mustCreate(t, tr, "cap-1", "tcp", "10.0.0.1", "10.0.0.2", 1)
	mustCreate(t, tr, "cap-2", "udp", "10.0.0.3", "10.0.0.4", 1)
	if _, err := tr.Create("cap-3", "icmp", "10.0.0.5", "10.0.0.6", 1); !errors.Is(err, impl.ErrFlowFull) {
		t.Fatalf("create over cap error = %v, want ErrFlowFull", err)
	}
	if got := tr.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if got := tr.Reclaim(100); got != 2 {
		t.Fatalf("Reclaim() = %d, want both idle flows dropped", got)
	}
	mustCreate(t, tr, "cap-3", "icmp", "10.0.0.5", "10.0.0.6", 100)
	if got := tr.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want capacity to be reused", got)
	}
}

func TestProtoCapEnforced(t *testing.T) {
	cfg := testConnConfig()
	cfg.MaxPerProto = 1
	tr := newTestTracker(t, cfg)
	mustCreate(t, tr, "tcp-1", "tcp", "10.0.0.1", "10.0.0.2", 1)
	if _, err := tr.Create("tcp-2", "tcp", "10.0.0.3", "10.0.0.4", 1); !errors.Is(err, impl.ErrProtoCap) {
		t.Fatalf("per-proto cap error = %v, want ErrProtoCap", err)
	}
	mustCreate(t, tr, "udp-1", "udp", "10.0.0.5", "10.0.0.6", 1)
	if got := tr.FlowsByProto("tcp"); got != 1 {
		t.Fatalf("FlowsByProto(tcp) = %d, want 1", got)
	}
	if got := tr.FlowsByProto("udp"); got != 1 {
		t.Fatalf("FlowsByProto(udp) = %d, want 1", got)
	}
}

func TestSnapshotRestoresFlows(t *testing.T) {
	tr := newTestTracker(t, testConnConfig())
	mustCreate(t, tr, "f1", "tcp", "10.0.0.1", "10.0.0.2", 1)
	if _, err := tr.Touch("f1", 9); err != nil {
		t.Fatalf("Touch failed: %v", err)
	}
	data, err := tr.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewConnTrack(testConnConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	flow, ok := restored.FlowOf("f1")
	if !ok || flow.LastSeen != 9 || flow.State != impl.FlowNew {
		t.Fatalf("restored flow = %+v/%v, want LastSeen 9", flow, ok)
	}
	if found, ok := restored.Lookup("tcp", "10.0.0.1", "10.0.0.2"); !ok || found.ID != "f1" {
		t.Fatalf("Lookup after restore = %+v/%v, want f1", found, ok)
	}
	if stats := restored.Stats(); stats.Flows != 1 || stats.Created != 1 {
		t.Fatalf("stats = %+v, want one restored flow", stats)
	}
}

func TestConcurrentCreateDifferentKeys(t *testing.T) {
	cfg := testConnConfig()
	cfg.MaxEntries = 32
	cfg.MaxPerProto = 32
	tr := newTestTracker(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = tr.Create(fmt.Sprintf("con-%02d", i), "tcp", fmt.Sprintf("10.9.0.%d", i), "10.8.0.1", 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Create %d failed: %v", i, err)
		}
	}
	if got := tr.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := tr.FlowOf(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("flow %d missing after concurrent creation", i)
		}
	}
}
