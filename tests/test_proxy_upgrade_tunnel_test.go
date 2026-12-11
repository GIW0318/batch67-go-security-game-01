package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-proxy-upgrade-tunnel"
)

func testTunnelConfig() impl.TunnelConfig {
	return impl.TunnelConfig{
		MaxTunnels:        4,
		MaxBytesPerTunnel: 1000,
		MaxTotalBytes:     5000,
		IdleTicks:         30,
	}
}

func newTestManager(t *testing.T, cfg impl.TunnelConfig) *impl.TunnelManager {
	t.Helper()
	return impl.NewTunnelManager(cfg)
}

func mustRequest(t *testing.T, m *impl.TunnelManager, id, proto string, tick int64) impl.Tunnel {
	t.Helper()
	tun, err := m.Request(id, proto, tick)
	if err != nil {
		t.Fatalf("Request(%q, %q) failed: %v", id, proto, err)
	}
	return tun
}

func mustAccept(t *testing.T, m *impl.TunnelManager, id string) impl.Tunnel {
	t.Helper()
	tun, err := m.Accept(id)
	if err != nil {
		t.Fatalf("Accept(%q) failed: %v", id, err)
	}
	return tun
}

func TestNewManagerStartsEmpty(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	if got := m.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if got := m.TotalBytes(); got != 0 {
		t.Fatalf("TotalBytes() = %d, want 0", got)
	}
	tun := mustRequest(t, m, "t1", "websocket", 7)
	if tun.ID != "t1" || tun.Proto != "websocket" || tun.State != impl.TunnelPending ||
		tun.BytesIn != 0 || tun.BytesOut != 0 || tun.LastActive != 7 {
		t.Fatalf("tunnel = %+v, want a pending tunnel", tun)
	}
	if got := m.PendingCount(); got != 1 {
		t.Fatalf("PendingCount() = %d, want 1", got)
	}
	if got := m.Stats().Requested; got != 1 {
		t.Fatalf("Stats().Requested = %d, want 1", got)
	}
}

func TestConfigureReplacesManagerLimits(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	cfg := impl.TunnelConfig{
		MaxTunnels:        6,
		MaxBytesPerTunnel: 2000,
		MaxTotalBytes:     9000,
		IdleTicks:         60,
	}
	if err := m.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := m.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustRequest(t, m, fmt.Sprintf("t-%d", i), "websocket", 1)
	}
	if got := m.ActiveCount(); got != 6 {
		t.Fatalf("ActiveCount() = %d, want 6", got)
	}
	if got := m.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	cases := []impl.TunnelConfig{
		{MaxTunnels: 0, MaxBytesPerTunnel: 1000, MaxTotalBytes: 5000, IdleTicks: 30},
		{MaxTunnels: 4, MaxBytesPerTunnel: 0, MaxTotalBytes: 5000, IdleTicks: 30},
		{MaxTunnels: 4, MaxBytesPerTunnel: 1000, MaxTotalBytes: 0, IdleTicks: 30},
		{MaxTunnels: 4, MaxBytesPerTunnel: 1000, MaxTotalBytes: 5000, IdleTicks: 0},
	}
	for i, cfg := range cases {
		if err := m.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := m.Config(); got != testTunnelConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestRequestAcceptTransition(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	mustRequest(t, m, "t1", "websocket", 1)
	tun := mustAccept(t, m, "t1")
	if tun.State != impl.TunnelOpen {
		t.Fatalf("tunnel = %+v, want the open state", tun)
	}
	if got := m.OpenCount(); got != 1 {
		t.Fatalf("OpenCount() = %d, want 1", got)
	}
	if got := m.PendingCount(); got != 0 {
		t.Fatalf("PendingCount() = %d, want 0", got)
	}
	if got := m.CountByProto("websocket"); got != 1 {
		t.Fatalf("CountByProto(websocket) = %d, want 1", got)
	}
	if got := m.Stats().Accepted; got != 1 {
		t.Fatalf("Stats().Accepted = %d, want 1", got)
	}
}

func TestWriteAndReadAccountBytes(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	mustRequest(t, m, "t1", "websocket", 1)
	mustAccept(t, m, "t1")
	if _, err := m.Write("t1", 100, 5); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	tun, err := m.Read("t1", 40, 6)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if tun.BytesOut != 100 || tun.BytesIn != 40 || tun.LastActive != 6 {
		t.Fatalf("tunnel = %+v, want 100 sent and 40 received", tun)
	}
	if got := m.TotalBytes(); got != 140 {
		t.Fatalf("TotalBytes() = %d, want 140", got)
	}
	in, out := m.BytesOf("t1")
	if in != 40 || out != 100 {
		t.Fatalf("BytesOf() = %d/%d, want 40/100", in, out)
	}
	if got := m.Remaining("t1"); got != 860 {
		t.Fatalf("Remaining() = %d, want 860", got)
	}
	stats := m.Stats()
	if stats.Writes != 1 || stats.Reads != 1 || stats.BytesIn != 40 || stats.BytesOut != 100 {
		t.Fatalf("stats = %+v, want one write and one read", stats)
	}
}

func TestCloseReleasesCapacity(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	mustRequest(t, m, "t1", "websocket", 1)
	mustAccept(t, m, "t1")
	if _, err := m.Write("t1", 50, 2); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	closed, err := m.Close("t1")
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if closed.State != impl.TunnelClosed || closed.BytesOut != 50 {
		t.Fatalf("tunnel = %+v, want the closed tunnel", closed)
	}
	if got := m.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
	if got := m.TotalBytes(); got != 0 {
		t.Fatalf("TotalBytes() = %d, want 0 after close", got)
	}
	if got := m.Stats().Closed; got != 1 {
		t.Fatalf("Stats().Closed = %d, want 1", got)
	}
	mustRequest(t, m, "t2", "websocket", 3)
	if got := m.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount() = %d, want the capacity to be reused", got)
	}
}

func TestReclaimIdleClosesStaleTunnels(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	mustRequest(t, m, "old", "websocket", 0)
	mustAccept(t, m, "old")
	mustRequest(t, m, "new", "websocket", 100)
	mustAccept(t, m, "new")
	if got := m.ReclaimIdle(120); got != 1 {
		t.Fatalf("ReclaimIdle() = %d, want 1", got)
	}
	if state, err := m.StateOf("old"); err != nil || state != impl.TunnelClosed {
		t.Fatalf("StateOf(old) = %q/%v, want closed", state, err)
	}
	if state, err := m.StateOf("new"); err != nil || state != impl.TunnelOpen {
		t.Fatalf("StateOf(new) = %q/%v, want open", state, err)
	}
	if got := m.Stats().Reclaimed; got != 1 {
		t.Fatalf("Stats().Reclaimed = %d, want 1", got)
	}
}

func TestRequestRejectsBadIdentity(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	cases := []struct {
		id    string
		proto string
	}{
		{"", "websocket"},
		{"t1", ""},
		{"t1", "ftp"},
	}
	for i, tc := range cases {
		if _, err := m.Request(tc.id, tc.proto, 1); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Request error = %v, want ErrInvalidArgument", i, err)
		}
	}
	mustRequest(t, m, "t1", "websocket", 1)
	if _, err := m.Request("t1", "h2c", 2); !errors.Is(err, impl.ErrDuplicateTunnel) {
		t.Fatalf("duplicate tunnel error = %v, want ErrDuplicateTunnel", err)
	}
	if got := m.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
}

func TestAcceptRejectsUnknownAndClosed(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	if _, err := m.Accept("missing"); !errors.Is(err, impl.ErrTunnelNotFound) {
		t.Fatalf("accept unknown error = %v, want ErrTunnelNotFound", err)
	}
	mustRequest(t, m, "t1", "websocket", 1)
	if _, err := m.Close("t1"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := m.Accept("t1"); !errors.Is(err, impl.ErrTunnelClosed) {
		t.Fatalf("accept closed error = %v, want ErrTunnelClosed", err)
	}
	if got := m.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount() = %d, want 0", got)
	}
}

func TestWriteRejectsUnusableTunnel(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	mustRequest(t, m, "t1", "websocket", 1)
	if _, err := m.Write("t1", 10, 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("write on pending tunnel error = %v, want ErrInvalidArgument", err)
	}
	mustAccept(t, m, "t1")
	if _, err := m.Close("t1"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := m.Write("t1", 10, 3); !errors.Is(err, impl.ErrTunnelClosed) {
		t.Fatalf("write on closed tunnel error = %v, want ErrTunnelClosed", err)
	}
	if _, err := m.Read("missing", 10, 3); !errors.Is(err, impl.ErrTunnelNotFound) {
		t.Fatalf("read unknown error = %v, want ErrTunnelNotFound", err)
	}
}

func TestWriteRejectsBadSize(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	mustRequest(t, m, "t1", "websocket", 1)
	mustAccept(t, m, "t1")
	for _, n := range []int64{0, -5} {
		if _, err := m.Write("t1", n, 2); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("size %d error = %v, want ErrInvalidArgument", n, err)
		}
	}
	if got := m.TotalBytes(); got != 0 {
		t.Fatalf("TotalBytes() = %d, want 0", got)
	}
}

func TestPerTunnelByteBudgetEnforced(t *testing.T) {
	cfg := testTunnelConfig()
	cfg.MaxBytesPerTunnel = 100
	m := newTestManager(t, cfg)
	mustRequest(t, m, "t1", "websocket", 1)
	mustAccept(t, m, "t1")
	if _, err := m.Write("t1", 60, 2); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if _, err := m.Write("t1", 50, 3); !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("tunnel budget error = %v, want ErrByteBudget", err)
	}
	if got := m.TotalBytes(); got != 60 {
		t.Fatalf("TotalBytes() = %d, want 60", got)
	}
	if got := m.Remaining("t1"); got != 40 {
		t.Fatalf("Remaining() = %d, want 40", got)
	}
}

func TestTunnelCapEnforced(t *testing.T) {
	cfg := testTunnelConfig()
	cfg.MaxTunnels = 2
	m := newTestManager(t, cfg)
	mustRequest(t, m, "t1", "websocket", 1)
	mustRequest(t, m, "t2", "websocket", 1)
	if _, err := m.Request("t3", "websocket", 1); !errors.Is(err, impl.ErrTunnelCap) {
		t.Fatalf("request over cap error = %v, want ErrTunnelCap", err)
	}
	mustAccept(t, m, "t1")
	if _, err := m.Close("t1"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	mustRequest(t, m, "t3", "websocket", 2)
	if got := m.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want 2", got)
	}
}

func TestSnapshotRestoresTunnels(t *testing.T) {
	m := newTestManager(t, testTunnelConfig())
	mustRequest(t, m, "open", "websocket", 1)
	mustAccept(t, m, "open")
	if _, err := m.Write("open", 100, 2); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if _, err := m.Read("open", 50, 3); err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	mustRequest(t, m, "pending", "h2c", 2)
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewTunnelManager(testTunnelConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	open, ok := restored.TunnelOf("open")
	if !ok || open.State != impl.TunnelOpen || open.BytesOut != 100 || open.BytesIn != 50 {
		t.Fatalf("restored tunnel = %+v/%v, want the open tunnel with byte counts", open, ok)
	}
	pending, ok := restored.TunnelOf("pending")
	if !ok || pending.State != impl.TunnelPending || pending.Proto != "h2c" {
		t.Fatalf("restored tunnel = %+v/%v, want the pending tunnel", pending, ok)
	}
	if got := restored.TotalBytes(); got != 150 {
		t.Fatalf("TotalBytes() = %d, want 150", got)
	}
	if got := restored.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount() = %d, want 2", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "open" || order[1] != "pending" {
		t.Fatalf("Order() = %v, want [open pending]", order)
	}
}

func TestConcurrentRequestDifferentTunnels(t *testing.T) {
	cfg := testTunnelConfig()
	cfg.MaxTunnels = 16
	m := newTestManager(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = m.Request(fmt.Sprintf("con-%02d", i), "websocket", 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Request %d failed: %v", i, err)
		}
	}
	if got := m.ActiveCount(); got != workers {
		t.Fatalf("ActiveCount() = %d, want %d", got, workers)
	}
	if got := m.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := m.TunnelOf(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("tunnel %d missing after concurrent requests", i)
		}
	}
}
