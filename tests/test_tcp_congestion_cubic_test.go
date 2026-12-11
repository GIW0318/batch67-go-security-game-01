package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-tcp-congestion-cubic"
)

func testCongestionConfig() impl.CongestionConfig {
	return impl.CongestionConfig{
		MaxConnections: 4,
		MaxWindow:      64,
		MinWindow:      2,
		InitialWindow:  8,
		BetaPercent:    70,
	}
}

func mustOpenConn(t *testing.T, c *impl.CubicController, id string) impl.Connection {
	t.Helper()
	conn, err := c.OpenConnection(id)
	if err != nil {
		t.Fatalf("OpenConnection(%q) failed: %v", id, err)
	}
	return conn
}

func mustSend(t *testing.T, c *impl.CubicController, id string, bytes int) impl.Connection {
	t.Helper()
	conn, err := c.Send(id, bytes)
	if err != nil {
		t.Fatalf("Send(%q, %d) failed: %v", id, bytes, err)
	}
	return conn
}

func mustDeliver(t *testing.T, c *impl.CubicController, id string, bytes, rtt int) impl.Connection {
	t.Helper()
	conn, err := c.Deliver(id, bytes, rtt)
	if err != nil {
		t.Fatalf("Deliver(%q, %d) failed: %v", id, bytes, err)
	}
	return conn
}

func TestNewControllerStartsEmpty(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	conn := mustOpenConn(t, c, "conn-1")
	if conn.ID != "conn-1" || conn.CWnd != 8 || conn.InFlight != 0 || conn.State != impl.ConnSlowStart {
		t.Fatalf("connection = %+v, want the initial slow-start window", conn)
	}
	if stats := c.Stats(); stats.Connections != 1 || stats.Open != 1 {
		t.Fatalf("stats = %+v, want one open connection", stats)
	}
}

func TestConfigureReplacesCongestionLimits(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	cfg := impl.CongestionConfig{MaxConnections: 8, MaxWindow: 32, MinWindow: 4, InitialWindow: 12, BetaPercent: 50}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	conn := mustOpenConn(t, c, "conn-cfg")
	if conn.CWnd != 12 {
		t.Fatalf("connection = %+v, want the new initial window", conn)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	cases := []impl.CongestionConfig{
		{MaxConnections: 0, MaxWindow: 64, MinWindow: 2, InitialWindow: 8, BetaPercent: 70},
		{MaxConnections: 2, MaxWindow: 0, MinWindow: 2, InitialWindow: 8, BetaPercent: 70},
		{MaxConnections: 2, MaxWindow: 64, MinWindow: 0, InitialWindow: 8, BetaPercent: 70},
		{MaxConnections: 2, MaxWindow: 64, MinWindow: 2, InitialWindow: 1, BetaPercent: 70},
		{MaxConnections: 2, MaxWindow: 8, MinWindow: 2, InitialWindow: 9, BetaPercent: 70},
		{MaxConnections: 2, MaxWindow: 64, MinWindow: 2, InitialWindow: 8, BetaPercent: 0},
		{MaxConnections: 2, MaxWindow: 64, MinWindow: 2, InitialWindow: 8, BetaPercent: 100},
	}
	for i, cfg := range cases {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestOpenConnectionUsesInitialWindow(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "conn-2")
	stored, ok := c.Connection("conn-2")
	if !ok || stored.CWnd != 8 || stored.InFlight != 0 {
		t.Fatalf("connection = %+v/%v, want the initial window", stored, ok)
	}
	if got := c.CWnd("conn-2"); got != 8 {
		t.Fatalf("CWnd = %d, want 8", got)
	}
	if got := c.StateOf("conn-2"); got != impl.ConnSlowStart {
		t.Fatalf("StateOf = %q, want slow-start", got)
	}
}

func TestSendAccountsInflight(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "conn-3")
	conn := mustSend(t, c, "conn-3", 3)
	if conn.InFlight != 3 || conn.CWnd != 8 {
		t.Fatalf("connection = %+v, want three inflight bytes", conn)
	}
	if got := c.InFlight("conn-3"); got != 3 {
		t.Fatalf("InFlight = %d, want 3", got)
	}
	if stats := c.Stats(); stats.Sent != 1 {
		t.Fatalf("stats = %+v, want one send", stats)
	}
}

func TestSendRejectsOverWindow(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "conn-4")
	mustSend(t, c, "conn-4", 3)
	if _, err := c.Send("conn-4", 6); !errors.Is(err, impl.ErrWindowExceeded) {
		t.Fatalf("over window error = %v, want ErrWindowExceeded", err)
	}
	if got := c.InFlight("conn-4"); got != 3 {
		t.Fatalf("InFlight = %d, want the original three bytes", got)
	}
	if _, err := c.Send("conn-4", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative send error = %v, want ErrInvalidArgument", err)
	}
}

func TestDeliverAcknowledgesAndGrowsWindow(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "conn-5")
	mustSend(t, c, "conn-5", 4)
	conn := mustDeliver(t, c, "conn-5", 4, 10)
	if conn.InFlight != 0 || conn.CWnd != 9 || conn.State != impl.ConnSlowStart {
		t.Fatalf("connection = %+v, want four bytes acknowledged and window 9", conn)
	}
	if stats := c.Stats(); stats.Acks != 1 {
		t.Fatalf("stats = %+v, want one ack", stats)
	}
}

func TestOnLossShrinksToBeta(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "conn-6")
	conn, err := c.OnLoss("conn-6")
	if err != nil {
		t.Fatalf("OnLoss failed: %v", err)
	}
	if conn.CWnd != 5 || conn.Ssthresh != 5 || conn.State != impl.ConnAvoidance || conn.Epoch != 1 {
		t.Fatalf("connection = %+v, want the beta-shrunk avoidance state", conn)
	}
	if stats := c.Stats(); stats.Losses != 1 {
		t.Fatalf("stats = %+v, want one loss", stats)
	}
}

func TestOnTimeoutResetsToMinimum(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "conn-7")
	mustSend(t, c, "conn-7", 5)
	conn, err := c.OnTimeout("conn-7")
	if err != nil {
		t.Fatalf("OnTimeout failed: %v", err)
	}
	if conn.CWnd != 2 || conn.State != impl.ConnSlowStart || conn.Epoch != 1 || conn.InFlight != 0 {
		t.Fatalf("connection = %+v, want the minimum window and cleared inflight", conn)
	}
	if stats := c.Stats(); stats.Timeouts != 1 {
		t.Fatalf("stats = %+v, want one timeout", stats)
	}
}

func TestOpenConnectionRejectsDuplicateID(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "conn-8")
	if _, err := c.OpenConnection("conn-8"); !errors.Is(err, impl.ErrConnectionExists) {
		t.Fatalf("duplicate connection error = %v, want ErrConnectionExists", err)
	}
	if got := c.Stats().Connections; got != 1 {
		t.Fatalf("Connections = %d, want 1", got)
	}
}

func TestUnknownConnectionAndAckRejected(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	if _, err := c.Send("missing", 1); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("unknown send error = %v, want ErrConnectionNotFound", err)
	}
	if _, err := c.Deliver("missing", 1, 10); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("unknown deliver error = %v, want ErrConnectionNotFound", err)
	}
	mustOpenConn(t, c, "conn-9")
	mustSend(t, c, "conn-9", 2)
	if _, err := c.Deliver("conn-9", 3, 10); !errors.Is(err, impl.ErrAckExceedsInflight) {
		t.Fatalf("over ack error = %v, want ErrAckExceedsInflight", err)
	}
	if _, err := c.Deliver("conn-9", 1, -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative rtt error = %v, want ErrInvalidArgument", err)
	}
}

func TestConnectionCapEnforced(t *testing.T) {
	cfg := testCongestionConfig()
	cfg.MaxConnections = 2
	c := impl.NewCubicController(cfg)
	mustOpenConn(t, c, "cap-1")
	mustOpenConn(t, c, "cap-2")
	if _, err := c.OpenConnection("cap-3"); !errors.Is(err, impl.ErrConnectionCap) {
		t.Fatalf("connection cap error = %v, want ErrConnectionCap", err)
	}
	if got := c.Stats().Connections; got != 2 {
		t.Fatalf("Connections = %d, want 2", got)
	}
}

func TestWindowGrowthCappedAtMaximum(t *testing.T) {
	cfg := testCongestionConfig()
	cfg.MaxWindow = 6
	cfg.InitialWindow = 4
	c := impl.NewCubicController(cfg)
	mustOpenConn(t, c, "cap-win")
	for i := 0; i < 4; i++ {
		mustSend(t, c, "cap-win", 1)
		mustDeliver(t, c, "cap-win", 1, 10)
	}
	if got := c.CWnd("cap-win"); got != 6 {
		t.Fatalf("CWnd = %d, want the six-byte ceiling", got)
	}
	if got := c.InFlight("cap-win"); got != 0 {
		t.Fatalf("InFlight = %d, want 0", got)
	}
}

func TestSnapshotRestoresCongestionState(t *testing.T) {
	c := impl.NewCubicController(testCongestionConfig())
	mustOpenConn(t, c, "snap-1")
	mustOpenConn(t, c, "snap-2")
	mustSend(t, c, "snap-1", 3)
	if _, err := c.OnLoss("snap-2"); err != nil {
		t.Fatalf("OnLoss failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCubicController(testCongestionConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	first, ok := restored.Connection("snap-1")
	if !ok || first.InFlight != 3 || first.CWnd != 8 {
		t.Fatalf("restored connection = %+v/%v, want three inflight bytes", first, ok)
	}
	second, ok := restored.Connection("snap-2")
	if !ok || second.CWnd != 5 || second.Epoch != 1 || second.State != impl.ConnAvoidance {
		t.Fatalf("restored connection = %+v/%v, want the loss state", second, ok)
	}
	delivered := mustDeliver(t, restored, "snap-1", 3, 10)
	if delivered.CWnd != 9 || delivered.InFlight != 0 {
		t.Fatalf("connection = %+v, want the ack to continue after restore", delivered)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.CWnd("snap-1"); got != 9 {
		t.Fatalf("CWnd after rejected restore = %d, want the untouched 9", got)
	}
}

func TestConcurrentConnectionsOnDifferentIDs(t *testing.T) {
	cfg := testCongestionConfig()
	cfg.MaxConnections = 16
	c := impl.NewCubicController(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("conn-%02d", i)
			if _, err := c.OpenConnection(id); err != nil {
				errs[i] = err
				return
			}
			if _, err := c.Send(id, 1); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = c.Deliver(id, 1, 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("connection %d failed: %v", i, err)
		}
	}
	if stats := c.Stats(); stats.Connections != workers || stats.Acks != workers {
		t.Fatalf("stats = %+v, want %d connections with one ack each", stats, workers)
	}
}
