package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-h2-reset-budget"
)

func testGateConfig() impl.GateConfig {
	return impl.GateConfig{
		MaxConnections:    8,
		MaxStreamsPerConn: 4,
		MaxResetBudget:    4,
		MaxComparisons:    8,
	}
}

func registerTestConn(t *testing.T, g *impl.ResetBudgetGate, id string) impl.Connection {
	t.Helper()
	conn, err := g.RegisterConnection(id)
	if err != nil {
		t.Fatalf("RegisterConnection(%q) failed: %v", id, err)
	}
	return conn
}

func openTestStream(t *testing.T, g *impl.ResetBudgetGate, connID string, streamID uint32) impl.Stream {
	t.Helper()
	stream, err := g.OpenStream(connID, streamID)
	if err != nil {
		t.Fatalf("OpenStream(%q, %d) failed: %v", connID, streamID, err)
	}
	return stream
}

func TestRegisterConnectionShowsFullResetBudget(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	conn := registerTestConn(t, g, "conn-1")
	if conn.ID != "conn-1" || conn.State != impl.ConnOpen || conn.OpenStreams != 0 || conn.Resets != 0 || conn.ResetBudget != 4 {
		t.Fatalf("connection = %+v, want an open connection with four reset units", conn)
	}
	view, ok := g.ConnectionView("conn-1")
	if !ok || view.State != impl.ConnOpen || view.ResetBudget != 4 {
		t.Fatalf("ConnectionView = %+v/%v, want the registered connection", view, ok)
	}
	stats := g.Stats()
	if stats.Connections != 1 || stats.OpenConnections != 1 || stats.Streams != 0 {
		t.Fatalf("stats = %+v, want one open connection and no streams", stats)
	}
}

func TestConfigureReplacesGateLimits(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	cfg := impl.GateConfig{
		MaxConnections:    10,
		MaxStreamsPerConn: 6,
		MaxResetBudget:    3,
		MaxComparisons:    12,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestConn(t, g, fmt.Sprintf("conn-cfg-%d", i))
		openTestStream(t, g, fmt.Sprintf("conn-cfg-%d", i), uint32(1+i))
	}
	if stats := g.Stats(); stats.Connections != 6 || stats.OpenStreams != 6 {
		t.Fatalf("stats = %+v, want six connections with one stream each", stats)
	}
}

func TestRejectsInvalidGateConfig(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	if err := g.Configure(impl.GateConfig{MaxConnections: 0, MaxStreamsPerConn: 4, MaxResetBudget: 4, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero connection limit error = %v, want ErrInvalidArgument", err)
	}
	if err := g.Configure(impl.GateConfig{MaxConnections: 4, MaxStreamsPerConn: 4, MaxResetBudget: 0, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero reset budget error = %v, want ErrInvalidArgument", err)
	}
	if got := g.Config(); got != testGateConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
	if stats := g.Stats(); stats.Connections != 0 || stats.Streams != 0 {
		t.Fatalf("stats = %+v, want an untouched gate", stats)
	}
}

func TestOpenStreamRecordsOpenState(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-open")
	stream := openTestStream(t, g, "conn-open", 1)
	if stream.ConnID != "conn-open" || stream.ID != 1 || stream.State != impl.StreamOpen || stream.Resets != 0 {
		t.Fatalf("stream = %+v, want an open first stream", stream)
	}
	view, ok := g.StreamView("conn-open", 1)
	if !ok || view.State != impl.StreamOpen {
		t.Fatalf("StreamView = %+v/%v, want the open stream", view, ok)
	}
	conn, ok := g.ConnectionView("conn-open")
	if !ok || conn.OpenStreams != 1 {
		t.Fatalf("connection = %+v/%v, want one open stream", conn, ok)
	}
	if stats := g.Stats(); stats.Streams != 1 || stats.OpenStreams != 1 {
		t.Fatalf("stats = %+v, want one open stream", stats)
	}
}

func TestCloseStreamReleasesSlot(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-close")
	openTestStream(t, g, "conn-close", 1)
	openTestStream(t, g, "conn-close", 3)
	closed, err := g.CloseStream("conn-close", 1)
	if err != nil {
		t.Fatalf("CloseStream failed: %v", err)
	}
	if closed.State != impl.StreamClosed {
		t.Fatalf("closed stream = %+v, want the closed state", closed)
	}
	conn, _ := g.ConnectionView("conn-close")
	if conn.OpenStreams != 1 || conn.Resets != 0 {
		t.Fatalf("connection = %+v, want one open stream and no resets", conn)
	}
	openTestStream(t, g, "conn-close", 5)
	if stats := g.Stats(); stats.Streams != 3 || stats.OpenStreams != 2 {
		t.Fatalf("stats = %+v, want three streams with two open", stats)
	}
}

func TestResetStreamConsumesBudgetAndCloses(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-reset")
	openTestStream(t, g, "conn-reset", 1)
	openTestStream(t, g, "conn-reset", 3)
	reset, err := g.ResetStream("conn-reset", 1)
	if err != nil {
		t.Fatalf("ResetStream failed: %v", err)
	}
	if reset.State != impl.StreamReset || reset.Resets != 1 {
		t.Fatalf("reset stream = %+v, want one reset recorded", reset)
	}
	conn, _ := g.ConnectionView("conn-reset")
	if conn.ResetBudget != 3 || conn.Resets != 1 || conn.OpenStreams != 1 {
		t.Fatalf("connection = %+v, want budget 3, one reset and one open stream", conn)
	}
	if budget, err := g.RemainingResetBudget("conn-reset"); err != nil || budget != 3 {
		t.Fatalf("RemainingResetBudget = %d/%v, want 3", budget, err)
	}
	if stats := g.Stats(); stats.Resets != 1 {
		t.Fatalf("stats = %+v, want one reset", stats)
	}
}

func TestDrainConnectionBlocksNewStreams(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-drain")
	openTestStream(t, g, "conn-drain", 1)
	drained, err := g.DrainConnection("conn-drain")
	if err != nil {
		t.Fatalf("DrainConnection failed: %v", err)
	}
	if drained.State != impl.ConnDraining {
		t.Fatalf("drained connection = %+v, want the draining state", drained)
	}
	if _, err := g.OpenStream("conn-drain", 3); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("open after drain error = %v, want ErrConnectionClosed", err)
	}
	if _, err := g.CloseStream("conn-drain", 1); err != nil {
		t.Fatalf("close of existing stream failed: %v", err)
	}
	if stats := g.Stats(); stats.OpenStreams != 0 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want no open streams and one rejection", stats)
	}
}

func TestRejectDuplicateStreamID(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-dup")
	openTestStream(t, g, "conn-dup", 1)
	if _, err := g.OpenStream("conn-dup", 1); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("duplicate stream error = %v, want ErrStreamExists", err)
	}
	if _, err := g.CloseStream("conn-dup", 1); err != nil {
		t.Fatalf("CloseStream failed: %v", err)
	}
	if _, err := g.OpenStream("conn-dup", 1); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("reused stream identifier error = %v, want ErrStreamExists", err)
	}
	if stats := g.Stats(); stats.Streams != 1 || stats.OpenStreams != 0 {
		t.Fatalf("stats = %+v, want one closed stream", stats)
	}
}

func TestRejectUnknownConnectionAndStream(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	if _, err := g.OpenStream("ghost", 1); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("unknown connection error = %v, want ErrConnectionNotFound", err)
	}
	registerTestConn(t, g, "conn-known")
	if _, err := g.ResetStream("conn-known", 9); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown stream error = %v, want ErrStreamNotFound", err)
	}
	if _, err := g.RemainingResetBudget("ghost"); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("unknown budget error = %v, want ErrConnectionNotFound", err)
	}
	if stats := g.Stats(); stats.Resets != 0 {
		t.Fatalf("stats = %+v, want no resets", stats)
	}
}

func TestRejectResetAfterClose(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-rc")
	openTestStream(t, g, "conn-rc", 1)
	if _, err := g.CloseStream("conn-rc", 1); err != nil {
		t.Fatalf("CloseStream failed: %v", err)
	}
	if _, err := g.ResetStream("conn-rc", 1); !errors.Is(err, impl.ErrStreamClosed) {
		t.Fatalf("reset of closed stream error = %v, want ErrStreamClosed", err)
	}
	openTestStream(t, g, "conn-rc", 3)
	if _, err := g.ResetStream("conn-rc", 3); err != nil {
		t.Fatalf("ResetStream failed: %v", err)
	}
	if _, err := g.ResetStream("conn-rc", 3); !errors.Is(err, impl.ErrStreamClosed) {
		t.Fatalf("second reset error = %v, want ErrStreamClosed", err)
	}
	conn, _ := g.ConnectionView("conn-rc")
	if conn.ResetBudget != 3 || conn.Resets != 1 {
		t.Fatalf("connection = %+v, want one reset and budget 3", conn)
	}
}

func TestRejectDuplicateConnection(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-same")
	if _, err := g.RegisterConnection("conn-same"); !errors.Is(err, impl.ErrConnectionExists) {
		t.Fatalf("duplicate connection error = %v, want ErrConnectionExists", err)
	}
	if stats := g.Stats(); stats.Connections != 1 {
		t.Fatalf("stats = %+v, want one connection", stats)
	}
}

func TestConnectionCapacityIsEnforced(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxConnections = 2
	g := impl.NewResetBudgetGate(cfg)
	registerTestConn(t, g, "conn-cap-1")
	registerTestConn(t, g, "conn-cap-2")
	if _, err := g.RegisterConnection("conn-cap-3"); !errors.Is(err, impl.ErrConnectionCap) {
		t.Fatalf("connection over capacity error = %v, want ErrConnectionCap", err)
	}
	if stats := g.Stats(); stats.Connections != 2 {
		t.Fatalf("stats = %+v, want two connections", stats)
	}
	if _, err := g.CloseConnection("conn-cap-1"); err != nil {
		t.Fatalf("CloseConnection failed: %v", err)
	}
	if _, err := g.PurgeConnection("conn-cap-1"); err != nil {
		t.Fatalf("PurgeConnection failed: %v", err)
	}
	registerTestConn(t, g, "conn-cap-3")
	if stats := g.Stats(); stats.Connections != 2 {
		t.Fatalf("stats = %+v, want the released slot reused", stats)
	}
}

func TestStreamCapacityAndResetBudgetAreEnforced(t *testing.T) {
	cfg := testGateConfig()
	cfg.MaxStreamsPerConn = 2
	cfg.MaxResetBudget = 1
	g := impl.NewResetBudgetGate(cfg)
	registerTestConn(t, g, "conn-limits")
	openTestStream(t, g, "conn-limits", 1)
	openTestStream(t, g, "conn-limits", 3)
	if _, err := g.OpenStream("conn-limits", 5); !errors.Is(err, impl.ErrStreamCap) {
		t.Fatalf("stream over capacity error = %v, want ErrStreamCap", err)
	}
	if _, err := g.ResetStream("conn-limits", 1); err != nil {
		t.Fatalf("ResetStream failed: %v", err)
	}
	if _, err := g.ResetStream("conn-limits", 3); !errors.Is(err, impl.ErrResetBudget) {
		t.Fatalf("reset over budget error = %v, want ErrResetBudget", err)
	}
	view, ok := g.StreamView("conn-limits", 3)
	if !ok || view.State != impl.StreamOpen {
		t.Fatalf("stream = %+v/%v, want the second stream still open", view, ok)
	}
	if conn, _ := g.ConnectionView("conn-limits"); conn.ResetBudget != 0 || conn.Resets != 1 {
		t.Fatalf("connection = %+v, want an exhausted budget and one reset", conn)
	}
}

func TestSnapshotRestoresConnectionsAndBudgets(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	registerTestConn(t, g, "conn-p1")
	registerTestConn(t, g, "conn-p2")
	openTestStream(t, g, "conn-p1", 1)
	openTestStream(t, g, "conn-p1", 3)
	if _, err := g.ResetStream("conn-p1", 1); err != nil {
		t.Fatalf("ResetStream failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewResetBudgetGate(testGateConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	conn, ok := restored.ConnectionView("conn-p1")
	if !ok || conn.ResetBudget != 3 || conn.Resets != 1 || conn.OpenStreams != 1 {
		t.Fatalf("restored connection = %+v/%v, want budget 3 and one open stream", conn, ok)
	}
	stream, ok := restored.StreamView("conn-p1", 1)
	if !ok || stream.State != impl.StreamReset || stream.Resets != 1 {
		t.Fatalf("restored stream = %+v/%v, want the reset stream", stream, ok)
	}
	if _, err := restored.ResetStream("conn-p1", 3); err != nil {
		t.Fatalf("ResetStream after restore failed: %v", err)
	}
	if budget, _ := restored.RemainingResetBudget("conn-p1"); budget != 2 {
		t.Fatalf("remaining budget = %d, want 2", budget)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if view, ok := restored.ConnectionView("conn-p2"); !ok || view.OpenStreams != 0 {
		t.Fatalf("connection = %+v/%v, want the untouched second connection", view, ok)
	}
}

func TestConcurrentDistinctConnections(t *testing.T) {
	g := impl.NewResetBudgetGate(testGateConfig())
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = g.RegisterConnection(fmt.Sprintf("conn-c%02d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("register %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Connections != workers || stats.OpenConnections != workers {
		t.Fatalf("stats = %+v, want %d open connections", stats, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := g.ConnectionView(fmt.Sprintf("conn-c%02d", i)); !ok {
			t.Fatalf("connection %d missing after concurrent registration", i)
		}
	}
}
