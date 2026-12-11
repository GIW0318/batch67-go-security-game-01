package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-tcp-accept-backlog"
)

func testAcceptConfig() impl.AcceptConfig {
	return impl.AcceptConfig{
		MaxHalfOpen:  4,
		MaxCompleted: 4,
		MaxPerSource: 2,
	}
}

func newTestQueue(t *testing.T, cfg impl.AcceptConfig) *impl.AcceptQueue {
	t.Helper()
	q := impl.NewAcceptQueue(cfg)
	if err := q.Listen(":8080"); err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	return q
}

func mustSyn(t *testing.T, q *impl.AcceptQueue, id, source string) impl.Conn {
	t.Helper()
	conn, err := q.Syn(id, source)
	if err != nil {
		t.Fatalf("Syn(%q) failed: %v", id, err)
	}
	return conn
}

func TestNewQueueStartsEmptyAndListening(t *testing.T) {
	q := impl.NewAcceptQueue(testAcceptConfig())
	if err := q.Listen(":8080"); err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	if !q.Listener(":8080") {
		t.Fatalf("Listener(:8080) = false, want true")
	}
	if half, completed := q.Usage(); half != 0 || completed != 0 {
		t.Fatalf("Usage() = %d/%d, want an empty queue", half, completed)
	}
	if stats := q.Stats(); stats.HalfOpen != 0 || stats.Completed != 0 || stats.TotalAccepted != 0 {
		t.Fatalf("stats = %+v, want an empty queue", stats)
	}
}

func TestConfigureReplacesAcceptLimits(t *testing.T) {
	q := impl.NewAcceptQueue(testAcceptConfig())
	cfg := impl.AcceptConfig{
		MaxHalfOpen:  8,
		MaxCompleted: 6,
		MaxPerSource: 3,
	}
	if err := q.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := q.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if err := q.Listen(":9090"); err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	for i := 0; i < 8; i++ {
		mustSyn(t, q, fmt.Sprintf("cfg-%d", i), "10.0.0.1")
	}
	if stats := q.Stats(); stats.HalfOpen != 8 {
		t.Fatalf("stats = %+v, want eight half-open connections", stats)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	q := impl.NewAcceptQueue(testAcceptConfig())
	cases := []impl.AcceptConfig{
		{MaxHalfOpen: 0, MaxCompleted: 4, MaxPerSource: 2},
		{MaxHalfOpen: 4, MaxCompleted: 0, MaxPerSource: 2},
		{MaxHalfOpen: 4, MaxCompleted: 4, MaxPerSource: 0},
	}
	for i, cfg := range cases {
		if err := q.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := q.Config(); got != testAcceptConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestSynRecordsHalfOpenConnection(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	conn := mustSyn(t, q, "c1", "10.0.0.1")
	if conn.ID != "c1" || conn.Source != "10.0.0.1" || conn.State != impl.ConnSynReceived {
		t.Fatalf("conn = %+v, want a half-open connection from 10.0.0.1", conn)
	}
	stored, ok := q.Conn("c1")
	if !ok || stored.State != impl.ConnSynReceived {
		t.Fatalf("stored conn = %+v/%v, want the half-open connection", stored, ok)
	}
	if stats := q.Stats(); stats.HalfOpen != 1 || stats.Completed != 0 {
		t.Fatalf("stats = %+v, want one half-open connection", stats)
	}
	if pending := q.PendingSource("10.0.0.1"); pending != 1 {
		t.Fatalf("PendingSource() = %d, want 1", pending)
	}
}

func TestAckMovesConnectionToCompleted(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	mustSyn(t, q, "c1", "10.0.0.1")
	conn, err := q.Ack("c1")
	if err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	if conn.State != impl.ConnEstablished {
		t.Fatalf("conn = %+v, want the established state", conn)
	}
	if stats := q.Stats(); stats.HalfOpen != 0 || stats.Completed != 1 {
		t.Fatalf("stats = %+v, want one completed connection", stats)
	}
	if pending := q.PendingSource("10.0.0.1"); pending != 0 {
		t.Fatalf("PendingSource() = %d, want 0 after the handshake", pending)
	}
}

func TestAcceptReleasesCompletedConnection(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	mustSyn(t, q, "c1", "10.0.0.1")
	if _, err := q.Ack("c1"); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	conn, err := q.Accept("c1")
	if err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if conn.State != impl.ConnAccepted {
		t.Fatalf("conn = %+v, want the accepted state", conn)
	}
	stats := q.Stats()
	if stats.Completed != 0 || stats.Accepted != 1 || stats.TotalAccepted != 1 {
		t.Fatalf("stats = %+v, want one accepted connection and an empty completed queue", stats)
	}
	if established := q.Established(); established != 0 {
		t.Fatalf("Established() = %d, want 0", established)
	}
}

func TestCloseListenerStopsNewAdmissions(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	if err := q.CloseListener(":8080"); err != nil {
		t.Fatalf("CloseListener failed: %v", err)
	}
	if q.Listener(":8080") {
		t.Fatalf("Listener(:8080) = true after close, want false")
	}
	if _, err := q.Syn("c1", "10.0.0.1"); !errors.Is(err, impl.ErrNoListener) {
		t.Fatalf("Syn error = %v, want ErrNoListener", err)
	}
	if stats := q.Stats(); stats.HalfOpen != 0 {
		t.Fatalf("stats = %+v, want no half-open connection", stats)
	}
}

func TestSynRejectsEmptySource(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	if _, err := q.Syn("c1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Syn error = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.Syn("", "10.0.0.1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty id error = %v, want ErrInvalidArgument", err)
	}
	if stats := q.Stats(); stats.HalfOpen != 0 {
		t.Fatalf("stats = %+v, want no half-open connection", stats)
	}
}

func TestAckRejectsUnsyncedConnection(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	if _, err := q.Ack("missing"); !errors.Is(err, impl.ErrUnknownConn) {
		t.Fatalf("Ack error = %v, want ErrUnknownConn", err)
	}
	if _, err := q.Accept("missing"); !errors.Is(err, impl.ErrUnknownConn) {
		t.Fatalf("Accept error = %v, want ErrUnknownConn", err)
	}
	if stats := q.Stats(); stats.Completed != 0 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, want no completed or accepted connection", stats)
	}
}

func TestAcceptRejectsHalfOpenConnection(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	mustSyn(t, q, "c1", "10.0.0.1")
	if _, err := q.Accept("c1"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("Accept error = %v, want ErrNotPending", err)
	}
	if stats := q.Stats(); stats.HalfOpen != 1 || stats.Accepted != 0 {
		t.Fatalf("stats = %+v, want the connection to remain half-open", stats)
	}
}

func TestCloseReleasesQueuedConnection(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	mustSyn(t, q, "c1", "10.0.0.1")
	if _, err := q.Ack("c1"); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	if err := q.Close("c1"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	stored, ok := q.Conn("c1")
	if !ok || stored.State != impl.ConnClosed {
		t.Fatalf("stored conn = %+v/%v, want the closed state", stored, ok)
	}
	if stats := q.Stats(); stats.Completed != 0 || stats.Closed != 1 {
		t.Fatalf("stats = %+v, want one closed connection and an empty completed queue", stats)
	}
}

func TestHalfOpenCapEnforced(t *testing.T) {
	cfg := testAcceptConfig()
	cfg.MaxHalfOpen = 2
	q := newTestQueue(t, cfg)
	mustSyn(t, q, "cap-1", "10.0.0.1")
	mustSyn(t, q, "cap-2", "10.0.0.2")
	if _, err := q.Syn("cap-3", "10.0.0.3"); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Syn over cap error = %v, want ErrQueueFull", err)
	}
	if stats := q.Stats(); stats.HalfOpen != 2 {
		t.Fatalf("stats = %+v, want two half-open connections", stats)
	}
	if err := q.Reject("cap-1"); err != nil {
		t.Fatalf("Reject failed: %v", err)
	}
	mustSyn(t, q, "cap-3", "10.0.0.3")
	if stats := q.Stats(); stats.HalfOpen != 2 {
		t.Fatalf("stats = %+v, want capacity to be reused after a rejection", stats)
	}
}

func TestCompletedCapEnforced(t *testing.T) {
	cfg := testAcceptConfig()
	cfg.MaxCompleted = 1
	q := newTestQueue(t, cfg)
	mustSyn(t, q, "done-1", "10.0.0.1")
	mustSyn(t, q, "done-2", "10.0.0.2")
	if _, err := q.Ack("done-1"); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	if _, err := q.Ack("done-2"); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Ack over cap error = %v, want ErrQueueFull", err)
	}
	if stats := q.Stats(); stats.Completed != 1 || stats.HalfOpen != 1 {
		t.Fatalf("stats = %+v, want one completed and one still half-open", stats)
	}
	if _, err := q.Accept("done-1"); err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if _, err := q.Ack("done-2"); err != nil {
		t.Fatalf("Ack after capacity was released failed: %v", err)
	}
}

func TestSnapshotRestoresAcceptQueue(t *testing.T) {
	q := newTestQueue(t, testAcceptConfig())
	mustSyn(t, q, "snap-1", "10.0.0.1")
	if _, err := q.Ack("snap-1"); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAcceptQueue(testAcceptConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	conn, ok := restored.Conn("snap-1")
	if !ok || conn.State != impl.ConnEstablished || conn.Source != "10.0.0.1" {
		t.Fatalf("restored conn = %+v/%v, want the established connection", conn, ok)
	}
	if stats := restored.Stats(); stats.Completed != 1 || stats.HalfOpen != 0 {
		t.Fatalf("stats = %+v, want one completed connection", stats)
	}
	if _, err := restored.Accept("snap-1"); err != nil {
		t.Fatalf("Accept after restore failed: %v", err)
	}
}

func TestConcurrentSynDifferentSources(t *testing.T) {
	cfg := testAcceptConfig()
	cfg.MaxHalfOpen = 32
	q := newTestQueue(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = q.Syn(fmt.Sprintf("con-%02d", i), fmt.Sprintf("10.0.1.%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Syn %d failed: %v", i, err)
		}
	}
	if stats := q.Stats(); stats.HalfOpen != workers {
		t.Fatalf("stats = %+v, want %d half-open connections", stats, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := q.Conn(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("connection %d missing after concurrent admissions", i)
		}
	}
}
