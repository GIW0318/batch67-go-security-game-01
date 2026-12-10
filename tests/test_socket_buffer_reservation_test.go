package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-socket-buffer-reservation"
)

func testBufferConfig() impl.BufferConfig {
	return impl.BufferConfig{
		TotalBytes:   8192,
		PerConnBytes: 1024,
		MaxConns:     8,
		EvictBudget:  2,
	}
}

func newBroker(t *testing.T, cfg impl.BufferConfig) *impl.ReceiveBufferBroker {
	t.Helper()
	broker := impl.NewReceiveBufferBroker(cfg)
	if broker == nil {
		t.Fatal("NewReceiveBufferBroker returned nil")
	}
	return broker
}

func mustReserve(t *testing.T, broker *impl.ReceiveBufferBroker, conn string, bytes int) impl.ReservationInfo {
	t.Helper()
	info, err := broker.Reserve(conn, bytes)
	if err != nil {
		t.Fatalf("Reserve(%s, %d): %v", conn, bytes, err)
	}
	return info
}

func mustOccupy(t *testing.T, broker *impl.ReceiveBufferBroker, conn string, bytes int) impl.OccupancyInfo {
	t.Helper()
	info, err := broker.Occupy(conn, bytes)
	if err != nil {
		t.Fatalf("Occupy(%s, %d): %v", conn, bytes, err)
	}
	return info
}

func mustRelease(t *testing.T, broker *impl.ReceiveBufferBroker, conn string, bytes int) impl.OccupancyInfo {
	t.Helper()
	info, err := broker.Release(conn, bytes)
	if err != nil {
		t.Fatalf("Release(%s, %d): %v", conn, bytes, err)
	}
	return info
}

func mustSettle(t *testing.T, broker *impl.ReceiveBufferBroker, conn string) impl.SettleReport {
	t.Helper()
	report, err := broker.Settle(conn)
	if err != nil {
		t.Fatalf("Settle(%s): %v", conn, err)
	}
	return report
}

func TestNewBrokerStartsEmpty(t *testing.T) {
	cfg := testBufferConfig()
	broker := newBroker(t, cfg)
	if got := broker.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := broker.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh broker", got)
	}
	if got := broker.Connections(); got != 0 {
		t.Fatalf("Connections() = %d, want 0", got)
	}
	if _, ok := broker.Reservation("c1"); ok {
		t.Fatal("Reservation reported a connection that was never reserved")
	}
	if got := broker.Reservations(); len(got) != 0 {
		t.Fatalf("Reservations() = %+v, want none", got)
	}
	if got := broker.ReserveView(); len(got) != 0 {
		t.Fatalf("ReserveView() = %+v, want none", got)
	}
	if _, ok := broker.Occupancy("c1"); ok {
		t.Fatal("Occupancy reported a connection that was never reserved")
	}
	if got := broker.Occupied(); got != 0 {
		t.Fatalf("Occupied() = %d, want 0", got)
	}
	if got := broker.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := broker.Available(); got != cfg.TotalBytes {
		t.Fatalf("Available() = %d, want %d", got, cfg.TotalBytes)
	}
	if broker.Overcommitted() {
		t.Fatal("Overcommitted() reported a fresh broker as overcommitted")
	}
	stats := broker.Stats()
	if stats.Conns != 0 || stats.Reserved != 0 || stats.Occupied != 0 || stats.Reserves != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty broker at generation 1", stats)
	}
	audit, err := broker.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Conns != 0 || audit.Reserved != 0 || audit.Occupied != 0 || audit.Usage != 0 || audit.Available != cfg.TotalBytes {
		t.Fatalf("Audit() = %+v, want a consistent empty broker", audit)
	}
}

func TestConfigureGrowsBudget(t *testing.T) {
	cfg := testBufferConfig()
	broker := newBroker(t, cfg)
	mustReserve(t, broker, "c1", 512)
	wider := impl.BufferConfig{TotalBytes: 16384, PerConnBytes: 2048, MaxConns: 12, EvictBudget: 4}
	if err := broker.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := broker.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := broker.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	info, ok := broker.Reservation("c1")
	if !ok || info.Reserved != 512 || info.Occupied != 0 {
		t.Fatalf("Reservation(c1) = %+v/%v, want the original reservation", info, ok)
	}
	if got := broker.Usage(); got != 512 {
		t.Fatalf("Usage() = %d, want 512", got)
	}
	if got := broker.Available(); got != wider.TotalBytes-512 {
		t.Fatalf("Available() = %d, want %d", got, wider.TotalBytes-512)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBufferConfig()
	broker := newBroker(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BufferConfig
	}{
		{"zero total", impl.BufferConfig{TotalBytes: 0, PerConnBytes: 1024, MaxConns: 8, EvictBudget: 2}},
		{"zero per conn", impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 0, MaxConns: 8, EvictBudget: 2}},
		{"zero conns", impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 1024, MaxConns: 0, EvictBudget: 2}},
		{"zero evict", impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 1024, MaxConns: 8, EvictBudget: 0}},
		{"negative conns", impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 1024, MaxConns: -1, EvictBudget: 2}},
	}
	for _, testCase := range cases {
		if err := broker.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	mustReserve(t, broker, "c1", 128)
	mustReserve(t, broker, "c2", 128)
	if err := broker.Configure(impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 1024, MaxConns: 1, EvictBudget: 2}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the reserved connections = %v, want ErrInvalidArgument", err)
	}
	if got := broker.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := broker.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	valid := impl.BufferConfig{TotalBytes: 16384, PerConnBytes: 2048, MaxConns: 12, EvictBudget: 4}
	if err := broker.Configure(valid); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := broker.Config(); got != valid {
		t.Fatalf("Config() = %+v, want %+v", got, valid)
	}
	if got := broker.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestReserveAndOccupy(t *testing.T) {
	broker := newBroker(t, testBufferConfig())
	info := mustReserve(t, broker, "c1", 600)
	if info.Conn != "c1" || info.Reserved != 600 || info.Occupied != 0 || info.Generation != 1 {
		t.Fatalf("Reserve = %+v, want 600 reserved at generation 1", info)
	}
	if got := broker.Usage(); got != 600 {
		t.Fatalf("Usage() = %d, want 600", got)
	}
	if got := broker.Available(); got != 8192-600 {
		t.Fatalf("Available() = %d, want %d", got, 8192-600)
	}
	if got := broker.Connections(); got != 1 {
		t.Fatalf("Connections() = %d, want 1", got)
	}
	occupied := mustOccupy(t, broker, "c1", 400)
	if occupied.Reserved != 600 || occupied.Occupied != 400 {
		t.Fatalf("Occupy = %+v, want 400 of 600 occupied", occupied)
	}
	if got, ok := broker.Occupancy("c1"); !ok || got != 400 {
		t.Fatalf("Occupancy(c1) = %d/%v, want 400", got, ok)
	}
	if got := broker.Occupied(); got != 400 {
		t.Fatalf("Occupied() = %d, want 400", got)
	}
	if got := broker.Usage(); got != 600 {
		t.Fatalf("Usage() after occupying = %d, want 600", got)
	}
	grown := mustReserve(t, broker, "c1", 200)
	if grown.Reserved != 800 || grown.Occupied != 400 {
		t.Fatalf("Reserve on an existing connection = %+v, want 800 reserved", grown)
	}
	if got := broker.Usage(); got != 800 {
		t.Fatalf("Usage() = %d, want 800", got)
	}
	view := broker.ReserveView()
	if len(view) != 1 || view["c1"] != 800 {
		t.Fatalf("ReserveView() = %+v, want c1 at 800", view)
	}
	stats := broker.Stats()
	if stats.Conns != 1 || stats.Reserved != 800 || stats.Occupied != 400 || stats.Reserves != 2 || stats.Occupies != 1 {
		t.Fatalf("Stats() = %+v, want one connection with 800 reserved", stats)
	}
}

func TestReleaseReturnsOccupancy(t *testing.T) {
	broker := newBroker(t, testBufferConfig())
	mustReserve(t, broker, "c1", 600)
	mustOccupy(t, broker, "c1", 400)
	released := mustRelease(t, broker, "c1", 150)
	if released.Reserved != 600 || released.Occupied != 250 {
		t.Fatalf("Release = %+v, want 250 occupied of 600", released)
	}
	if _, err := broker.Release("c1", 300); !errors.Is(err, impl.ErrOccupancy) {
		t.Fatalf("Release beyond the occupancy = %v, want ErrOccupancy", err)
	}
	final := mustRelease(t, broker, "c1", 250)
	if final.Occupied != 0 {
		t.Fatalf("Release = %+v, want the occupancy cleared", final)
	}
	if got := broker.Occupied(); got != 0 {
		t.Fatalf("Occupied() = %d, want 0", got)
	}
	if got := broker.Usage(); got != 600 {
		t.Fatalf("Usage() = %d, want the reservation untouched", got)
	}
	stats := broker.Stats()
	if stats.Releases != 2 || stats.Occupies != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two releases and one rejection", stats)
	}
}

func TestSettleReleasesConnection(t *testing.T) {
	broker := newBroker(t, testBufferConfig())
	mustReserve(t, broker, "c1", 600)
	mustOccupy(t, broker, "c1", 200)
	report := mustSettle(t, broker, "c1")
	if report.Conn != "c1" || report.Reserved != 600 || report.Occupied != 200 || report.Released != 600 || report.Generation != 1 {
		t.Fatalf("Settle = %+v, want the whole reservation released", report)
	}
	if got := broker.Connections(); got != 0 {
		t.Fatalf("Connections() after settling = %d, want 0", got)
	}
	if got := broker.Usage(); got != 0 {
		t.Fatalf("Usage() after settling = %d, want 0", got)
	}
	if got := broker.Occupied(); got != 0 {
		t.Fatalf("Occupied() after settling = %d, want 0", got)
	}
	if got := broker.Available(); got != 8192 {
		t.Fatalf("Available() after settling = %d, want the full budget", got)
	}
	info := mustReserve(t, broker, "c2", 1024)
	if info.Reserved != 1024 {
		t.Fatalf("Reserve after settling = %+v, want the full per-connection budget", info)
	}
	stats := broker.Stats()
	if stats.Settles != 1 || stats.Rejected != 0 || stats.Conns != 1 {
		t.Fatalf("Stats() = %+v, want one settle", stats)
	}
}

func TestEvictIdleConnections(t *testing.T) {
	cfg := impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 1024, MaxConns: 8, EvictBudget: 1}
	broker := newBroker(t, cfg)
	mustReserve(t, broker, "c1", 512)
	mustReserve(t, broker, "c2", 512)
	mustReserve(t, broker, "c3", 512)
	first, err := broker.Evict()
	if err != nil {
		t.Fatalf("first Evict: %v", err)
	}
	if first.Evicted != 1 || first.Freed != 512 || first.Remaining != 2 || first.Generation != 2 {
		t.Fatalf("first Evict = %+v, want c1 removed at generation 2", first)
	}
	if _, ok := broker.Reservation("c1"); ok {
		t.Fatal("Reservation reported an evicted connection")
	}
	second, err := broker.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Evicted != 1 || second.Freed != 512 || second.Remaining != 1 || second.Generation != 3 {
		t.Fatalf("second Evict = %+v, want c2 removed at generation 3", second)
	}
	third, err := broker.Evict()
	if err != nil {
		t.Fatalf("third Evict: %v", err)
	}
	if third.Evicted != 1 || third.Remaining != 0 || third.Generation != 4 {
		t.Fatalf("third Evict = %+v, want c3 removed at generation 4", third)
	}
	empty, err := broker.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Evicted != 0 || empty.Freed != 0 || empty.Generation != 4 {
		t.Fatalf("empty Evict = %+v, want no change", empty)
	}
	if got := broker.Usage(); got != 0 {
		t.Fatalf("Usage() after the passes = %d, want 0", got)
	}
	stats := broker.Stats()
	if stats.Evicted != 3 || stats.Conns != 0 {
		t.Fatalf("Stats() = %+v, want three evicted connections", stats)
	}
}

func TestReserveRejectsInvalidInput(t *testing.T) {
	broker := newBroker(t, testBufferConfig())
	if _, err := broker.Reserve("", 128); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Reserve with an empty connection = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Reserve("c1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Reserve with a zero amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Reserve("c1", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Reserve with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Reserve("c1", 2048); !errors.Is(err, impl.ErrPerConn) {
		t.Fatalf("Reserve beyond the per-connection limit = %v, want ErrPerConn", err)
	}
	if got := broker.Usage(); got != 0 {
		t.Fatalf("Usage() after rejected reserves = %d, want 0", got)
	}
	stats := broker.Stats()
	if stats.Rejected != 4 || stats.Conns != 0 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
	mustReserve(t, broker, "c1", 1024)
}

func TestOccupyRejectsInvalidInput(t *testing.T) {
	broker := newBroker(t, testBufferConfig())
	if _, err := broker.Occupy("missing", 10); !errors.Is(err, impl.ErrConnMissing) {
		t.Fatalf("Occupy on an unknown connection = %v, want ErrConnMissing", err)
	}
	mustReserve(t, broker, "c1", 128)
	if _, err := broker.Occupy("c1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Occupy with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Occupy("c1", 256); !errors.Is(err, impl.ErrOccupancy) {
		t.Fatalf("Occupy beyond the reservation = %v, want ErrOccupancy", err)
	}
	full := mustOccupy(t, broker, "c1", 128)
	if full.Occupied != 128 {
		t.Fatalf("Occupy = %+v, want the full reservation occupied", full)
	}
	if _, err := broker.Occupy("c1", 1); !errors.Is(err, impl.ErrOccupancy) {
		t.Fatalf("Occupy beyond a full reservation = %v, want ErrOccupancy", err)
	}
	stats := broker.Stats()
	if stats.Rejected != 4 || stats.Occupies != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one occupancy", stats)
	}
}

func TestReleaseRejectsInvalidInput(t *testing.T) {
	broker := newBroker(t, testBufferConfig())
	mustReserve(t, broker, "c1", 128)
	mustOccupy(t, broker, "c1", 100)
	if _, err := broker.Release("missing", 10); !errors.Is(err, impl.ErrConnMissing) {
		t.Fatalf("Release on an unknown connection = %v, want ErrConnMissing", err)
	}
	if _, err := broker.Release("c1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Release with a negative amount = %v, want ErrInvalidArgument", err)
	}
	if _, err := broker.Release("c1", 200); !errors.Is(err, impl.ErrOccupancy) {
		t.Fatalf("Release beyond the occupancy = %v, want ErrOccupancy", err)
	}
	if _, err := broker.Settle("missing"); !errors.Is(err, impl.ErrConnMissing) {
		t.Fatalf("Settle on an unknown connection = %v, want ErrConnMissing", err)
	}
	final := mustRelease(t, broker, "c1", 100)
	if final.Occupied != 0 {
		t.Fatalf("Release = %+v, want the occupancy cleared", final)
	}
	stats := broker.Stats()
	if stats.Rejected != 4 || stats.Releases != 1 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestTotalBudgetEnforced(t *testing.T) {
	cfg := impl.BufferConfig{TotalBytes: 1024, PerConnBytes: 512, MaxConns: 8, EvictBudget: 2}
	broker := newBroker(t, cfg)
	mustReserve(t, broker, "c1", 512)
	mustReserve(t, broker, "c2", 512)
	if got := broker.Usage(); got != 1024 {
		t.Fatalf("Usage() = %d, want the full budget", got)
	}
	if got := broker.Available(); got != 0 {
		t.Fatalf("Available() = %d, want 0", got)
	}
	if broker.Overcommitted() {
		t.Fatal("Overcommitted() reported a broker exactly at the budget")
	}
	if _, err := broker.Reserve("c3", 64); !errors.Is(err, impl.ErrBudget) {
		t.Fatalf("Reserve beyond the budget = %v, want ErrBudget", err)
	}
	mustSettle(t, broker, "c1")
	mustReserve(t, broker, "c3", 64)
	if got := broker.Usage(); got != 576 {
		t.Fatalf("Usage() after reusing the budget = %d, want 576", got)
	}
	if got := broker.Available(); got != 448 {
		t.Fatalf("Available() = %d, want 448", got)
	}
	stats := broker.Stats()
	if stats.Rejected != 1 || stats.Settles != 1 || stats.Conns != 2 {
		t.Fatalf("Stats() = %+v, want one rejection and one settle", stats)
	}
}

func TestConnLimitEnforced(t *testing.T) {
	cfg := impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 1024, MaxConns: 3, EvictBudget: 2}
	broker := newBroker(t, cfg)
	mustReserve(t, broker, "c1", 64)
	mustReserve(t, broker, "c2", 64)
	mustReserve(t, broker, "c3", 64)
	if _, err := broker.Reserve("c4", 64); !errors.Is(err, impl.ErrConnLimit) {
		t.Fatalf("Reserve beyond the connection ceiling = %v, want ErrConnLimit", err)
	}
	mustSettle(t, broker, "c1")
	fourth := mustReserve(t, broker, "c4", 64)
	if fourth.Reserved != 64 {
		t.Fatalf("Reserve after settling = %+v, want 64", fourth)
	}
	if got := broker.Connections(); got != 3 {
		t.Fatalf("Connections() = %d, want 3", got)
	}
	stats := broker.Stats()
	if stats.Rejected != 1 || stats.Conns != 3 || stats.Reserved != 192 {
		t.Fatalf("Stats() = %+v, want three connections", stats)
	}
}

func TestSnapshotRoundTripKeepsReservations(t *testing.T) {
	cfg := testBufferConfig()
	broker := newBroker(t, cfg)
	mustReserve(t, broker, "c1", 600)
	mustOccupy(t, broker, "c1", 400)
	mustReserve(t, broker, "c2", 300)
	data, err := broker.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewReceiveBufferBroker(impl.BufferConfig{TotalBytes: 1024, PerConnBytes: 128, MaxConns: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Connections(); got != 2 {
		t.Fatalf("Connections() after restore = %d, want 2", got)
	}
	first, ok := fresh.Reservation("c1")
	if !ok || first.Reserved != 600 || first.Occupied != 400 {
		t.Fatalf("Reservation(c1) after restore = %+v/%v, want 600/400", first, ok)
	}
	second, ok := fresh.Reservation("c2")
	if !ok || second.Reserved != 300 || second.Occupied != 0 {
		t.Fatalf("Reservation(c2) after restore = %+v/%v, want 300/0", second, ok)
	}
	if got := fresh.Usage(); got != 900 {
		t.Fatalf("Usage() after restore = %d, want 900", got)
	}
	if got := fresh.Occupied(); got != 400 {
		t.Fatalf("Occupied() after restore = %d, want 400", got)
	}
	if got := fresh.Available(); got != cfg.TotalBytes-900 {
		t.Fatalf("Available() after restore = %d, want %d", got, cfg.TotalBytes-900)
	}
	view := fresh.ReserveView()
	if len(view) != 2 || view["c1"] != 600 || view["c2"] != 300 {
		t.Fatalf("ReserveView() after restore = %+v", view)
	}
	mustReserve(t, fresh, "c3", 128)
	mustOccupy(t, fresh, "c3", 100)
	settled := mustSettle(t, fresh, "c1")
	if settled.Released != 600 || settled.Occupied != 400 {
		t.Fatalf("Settle after restore = %+v, want c1 released", settled)
	}
	if got := fresh.Usage(); got != 428 {
		t.Fatalf("Usage() after settling = %d, want 428", got)
	}
	stats := fresh.Stats()
	if stats.Conns != 2 || stats.Reserves != 3 || stats.Occupies != 2 || stats.Settles != 1 || stats.Reserved != 428 {
		t.Fatalf("Stats() after restore = %+v", stats)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	broker := newBroker(t, testBufferConfig())
	mustReserve(t, broker, "c1", 600)
	mustOccupy(t, broker, "c1", 400)
	good, err := broker.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-buffer-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := broker.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		info, ok := broker.Reservation("c1")
		if !ok || info.Reserved != 600 || info.Occupied != 400 {
			t.Fatalf("Reservation(c1) after rejected payload %d = %+v/%v, want the live reservation", i, info, ok)
		}
		if got := broker.Usage(); got != 600 {
			t.Fatalf("Usage() after rejected payload %d = %d, want 600", i, got)
		}
		if got := broker.Occupied(); got != 400 {
			t.Fatalf("Occupied() after rejected payload %d = %d, want 400", i, got)
		}
		if got := broker.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	mustReserve(t, broker, "c2", 300)
	mustOccupy(t, broker, "c2", 100)
	stats := broker.Stats()
	if stats.Reserves != 2 || stats.Occupies != 2 || stats.Reserved != 900 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live ledger", stats)
	}
}

func TestParallelReservesDistinctConnections(t *testing.T) {
	cfg := impl.BufferConfig{TotalBytes: 8192, PerConnBytes: 1024, MaxConns: 16, EvictBudget: 2}
	broker := newBroker(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			conn := fmt.Sprintf("c-%d", index)
			if _, err := broker.Reserve(conn, 128); err != nil {
				failures <- fmt.Errorf("Reserve(%s): %w", conn, err)
				return
			}
			if _, err := broker.Occupy(conn, 96); err != nil {
				failures <- fmt.Errorf("Occupy(%s): %w", conn, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel reserve: %v", err)
	}
	if got := broker.Connections(); got != workers {
		t.Fatalf("Connections() = %d, want %d", got, workers)
	}
	if got := broker.Usage(); got != workers*128 {
		t.Fatalf("Usage() = %d, want %d", got, workers*128)
	}
	if got := broker.Occupied(); got != workers*96 {
		t.Fatalf("Occupied() = %d, want %d", got, workers*96)
	}
	for i := 0; i < workers; i++ {
		conn := fmt.Sprintf("c-%d", i)
		info, ok := broker.Reservation(conn)
		if !ok || info.Reserved != 128 || info.Occupied != 96 {
			t.Fatalf("Reservation(%s) = %+v/%v, want 128/96", conn, info, ok)
		}
	}
	stats := broker.Stats()
	if stats.Reserves != workers || stats.Occupies != workers || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d accepted reserves", stats, workers)
	}
}
