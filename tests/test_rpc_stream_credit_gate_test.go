package task_test

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-rpc-stream-credit-01"
)

// testConfig is a small but fully populated configuration used by most tests.
// The stream window is eight messages, the connection window is sixty-four and
// both in-flight budgets are large enough that a test only hits the limit it
// deliberately lowers.
func testConfig() impl.Config {
	return impl.Config{
		InitialStreamCredit:  8,
		MaxStreamCredit:      64,
		InitialConnCredit:    64,
		MaxConnCredit:        256,
		MaxInFlightPerStream: 64,
		MaxInFlightPerConn:   64,
		MaxStreamsPerConn:    8,
		MaxStreamTable:       impl.MaxStreamTableSize,
		MaxConnections:       impl.MaxConnectionCount,
	}
}

func newGate(t *testing.T, cfg impl.Config) *impl.RpcStreamCreditGate {
	t.Helper()
	gate := impl.NewRpcStreamCreditGate(cfg)
	if gate == nil {
		t.Fatal("NewRpcStreamCreditGate returned nil")
	}
	return gate
}

func mustConnect(t *testing.T, gate *impl.RpcStreamCreditGate, conn string) impl.ConnState {
	t.Helper()
	state, err := gate.Connect(conn)
	if err != nil {
		t.Fatalf("Connect(%q) failed: %v", conn, err)
	}
	return state
}

func mustOpen(t *testing.T, gate *impl.RpcStreamCreditGate, conn string, streamID uint32) impl.StreamRef {
	t.Helper()
	ref, err := gate.OpenStream(conn, streamID)
	if err != nil {
		t.Fatalf("OpenStream(%q, %d) failed: %v", conn, streamID, err)
	}
	return ref
}

func mustSend(t *testing.T, gate *impl.RpcStreamCreditGate, ref impl.StreamRef) impl.MessageTicket {
	t.Helper()
	ticket, err := gate.Send(ref)
	if err != nil {
		t.Fatalf("Send(%+v) failed: %v", ref, err)
	}
	return ticket
}

func mustSendBatch(t *testing.T, gate *impl.RpcStreamCreditGate, ref impl.StreamRef, count int) impl.TicketBatch {
	t.Helper()
	batch, err := gate.SendBatch(ref, count)
	if err != nil {
		t.Fatalf("SendBatch(%+v, %d) failed: %v", ref, count, err)
	}
	return batch
}

func mustAck(t *testing.T, gate *impl.RpcStreamCreditGate, ticket impl.MessageTicket) impl.AckResult {
	t.Helper()
	result, err := gate.Ack(ticket)
	if err != nil {
		t.Fatalf("Ack(%+v) failed: %v", ticket, err)
	}
	return result
}

func mustGrantStream(t *testing.T, gate *impl.RpcStreamCreditGate, ref impl.StreamRef, credits int) impl.StreamState {
	t.Helper()
	state, err := gate.GrantStreamCredit(ref, credits)
	if err != nil {
		t.Fatalf("GrantStreamCredit(%+v, %d) failed: %v", ref, credits, err)
	}
	return state
}

func mustGrantConn(t *testing.T, gate *impl.RpcStreamCreditGate, conn string, credits int) impl.ConnState {
	t.Helper()
	state, err := gate.GrantConnCredit(conn, credits)
	if err != nil {
		t.Fatalf("GrantConnCredit(%q, %d) failed: %v", conn, credits, err)
	}
	return state
}

func mustReset(t *testing.T, gate *impl.RpcStreamCreditGate, ref impl.StreamRef, code uint32) impl.StreamState {
	t.Helper()
	state, err := gate.ResetStream(ref, code)
	if err != nil {
		t.Fatalf("ResetStream(%+v, %d) failed: %v", ref, code, err)
	}
	return state
}

func mustClose(t *testing.T, gate *impl.RpcStreamCreditGate, ref impl.StreamRef) impl.StreamState {
	t.Helper()
	state, err := gate.CloseStream(ref)
	if err != nil {
		t.Fatalf("CloseStream(%+v) failed: %v", ref, err)
	}
	return state
}

func mustState(t *testing.T, gate *impl.RpcStreamCreditGate, conn string, streamID uint32) impl.StreamState {
	t.Helper()
	state, ok := gate.StreamStateOf(conn, streamID)
	if !ok {
		t.Fatalf("StreamStateOf(%q, %d) reported no record", conn, streamID)
	}
	return state
}

func mustConn(t *testing.T, gate *impl.RpcStreamCreditGate, conn string) impl.ConnState {
	t.Helper()
	state, ok := gate.ConnStateOf(conn)
	if !ok {
		t.Fatalf("ConnStateOf(%q) reported no record", conn)
	}
	return state
}

func mustSnapshot(t *testing.T, gate *impl.RpcStreamCreditGate) impl.GateSnapshot {
	t.Helper()
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	return snapshot
}

func refOfState(state impl.StreamState) impl.StreamRef {
	return impl.StreamRef{
		Conn:       state.Conn,
		StreamID:   state.StreamID,
		Handle:     state.Handle,
		Generation: state.Generation,
		Epoch:      state.Epoch,
	}
}

// copySnapshot deep-copies the slice fields so a corrupted variant cannot
// change the snapshot it was derived from.
func copySnapshot(snapshot impl.GateSnapshot) impl.GateSnapshot {
	out := snapshot
	out.Connections = append([]impl.ConnSnapshot(nil), snapshot.Connections...)
	out.Streams = make([]impl.StreamSnapshot, len(snapshot.Streams))
	for i, stream := range snapshot.Streams {
		out.Streams[i] = stream
		out.Streams[i].InFlight = append([]uint64(nil), stream.InFlight...)
		out.Streams[i].Acked = append([]uint64(nil), stream.Acked...)
		out.Streams[i].Discarded = append([]uint64(nil), stream.Discarded...)
	}
	return out
}

func percentile(samples []time.Duration, quantile float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	ordered := append([]time.Duration(nil), samples...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	index := int(quantile*float64(len(ordered))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(ordered) {
		index = len(ordered) - 1
	}
	return ordered[index]
}

// TestConfigValidationRejectsBadBounds checks that every malformed bound is
// refused before any connection or stream is created.
func TestConfigValidationRejectsBadBounds(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*impl.Config)
	}{
		{"zero initial stream credit", func(c *impl.Config) { c.InitialStreamCredit = 0 }},
		{"initial stream credit above maximum", func(c *impl.Config) { c.InitialStreamCredit = c.MaxStreamCredit + 1 }},
		{"zero initial connection credit", func(c *impl.Config) { c.InitialConnCredit = 0 }},
		{"initial connection credit above maximum", func(c *impl.Config) { c.InitialConnCredit = c.MaxConnCredit + 1 }},
		{"zero per-stream in-flight limit", func(c *impl.Config) { c.MaxInFlightPerStream = 0 }},
		{"zero per-connection stream limit", func(c *impl.Config) { c.MaxStreamsPerConn = 0 }},
		{"per-connection stream limit above table", func(c *impl.Config) { c.MaxStreamsPerConn = c.MaxStreamTable + 1 }},
		{"zero stream table", func(c *impl.Config) { c.MaxStreamTable = 0 }},
		{"stream table above absolute bound", func(c *impl.Config) { c.MaxStreamTable = impl.MaxStreamTableSize + 1 }},
		{"zero connection limit", func(c *impl.Config) { c.MaxConnections = 0 }},
		{"connection limit above absolute bound", func(c *impl.Config) { c.MaxConnections = impl.MaxConnectionCount + 1 }},
	}
	for index, testCase := range cases {
		cfg := testConfig()
		testCase.mutate(&cfg)
		gate := newGate(t, cfg)
		conn := fmt.Sprintf("cfg-%02d", index)
		if _, err := gate.Connect(conn); !errors.Is(err, impl.ErrBadConfig) {
			t.Fatalf("%s: Connect error = %v, want ErrBadConfig", testCase.name, err)
		}
	}

	gate := newGate(t, testConfig())
	if _, err := gate.Connect("cfg-valid"); err != nil {
		t.Fatalf("Connect with valid config failed: %v", err)
	}
}

// TestConnectBlankDuplicateAndConnectionCap covers connection registration,
// duplicate identifiers and the absolute connection ceiling.
func TestConnectBlankDuplicateAndConnectionCap(t *testing.T) {
	cfg := testConfig()
	cfg.MaxConnections = 2
	cfg.MaxStreamsPerConn = 2
	gate := newGate(t, cfg)

	if _, err := gate.Connect("   "); !errors.Is(err, impl.ErrBlankConn) {
		t.Fatalf("Connect(blank) error = %v, want ErrBlankConn", err)
	}

	first := mustConnect(t, gate, "conn-a")
	if !first.Active {
		t.Fatalf("new connection active = false, want true")
	}
	if first.Credit != cfg.InitialConnCredit {
		t.Fatalf("new connection credit = %d, want %d", first.Credit, cfg.InitialConnCredit)
	}
	if first.MaxCredit != cfg.MaxConnCredit {
		t.Fatalf("new connection max credit = %d, want %d", first.MaxCredit, cfg.MaxConnCredit)
	}
	if first.InFlight != 0 || first.Streams != 0 {
		t.Fatalf("new connection in-flight/streams = %d/%d, want 0/0", first.InFlight, first.Streams)
	}
	if first.MaxStreams != 2 {
		t.Fatalf("new connection max streams = %d, want 2", first.MaxStreams)
	}

	if _, err := gate.Connect("conn-a"); !errors.Is(err, impl.ErrConnExists) {
		t.Fatalf("duplicate Connect error = %v, want ErrConnExists", err)
	}

	mustConnect(t, gate, "conn-b")
	if _, err := gate.Connect("conn-c"); !errors.Is(err, impl.ErrConnLimit) {
		t.Fatalf("Connect beyond cap error = %v, want ErrConnLimit", err)
	}

	stored, ok := gate.ConnStateOf("conn-a")
	if !ok || stored.Conn != "conn-a" || !stored.Active {
		t.Fatalf("ConnStateOf(conn-a) = %+v, %v", stored, ok)
	}
	if _, ok := gate.ConnStateOf("conn-missing"); ok {
		t.Fatalf("ConnStateOf(conn-missing) reported a record")
	}
}

// TestDisconnectRequiresNoInFlight checks that a connection with an
// unacknowledged message cannot be removed and that a successful disconnect
// erases its streams.
func TestDisconnectRequiresNoInFlight(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "dc")
	ref := mustOpen(t, gate, "dc", 1)
	ticket := mustSend(t, gate, ref)

	if _, err := gate.Disconnect("dc"); !errors.Is(err, impl.ErrInFlightPending) {
		t.Fatalf("Disconnect with in-flight error = %v, want ErrInFlightPending", err)
	}
	if state := mustState(t, gate, "dc", 1); state.InFlight != 1 {
		t.Fatalf("stream in-flight after refused disconnect = %d, want 1", state.InFlight)
	}

	mustAck(t, gate, ticket)
	state, err := gate.Disconnect("dc")
	if err != nil {
		t.Fatalf("Disconnect after acknowledgement failed: %v", err)
	}
	if state.Active || state.Streams != 0 || state.InFlight != 0 {
		t.Fatalf("disconnected state = %+v, want inactive with no streams or in-flight", state)
	}

	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrConnNotFound) {
		t.Fatalf("Send after disconnect error = %v, want ErrConnNotFound", err)
	}
	if _, err := gate.OpenStream("dc", 2); !errors.Is(err, impl.ErrConnNotFound) {
		t.Fatalf("OpenStream after disconnect error = %v, want ErrConnNotFound", err)
	}
	if _, ok := gate.StreamStateOf("dc", 1); ok {
		t.Fatalf("StreamStateOf reported a stream after disconnect")
	}

	reconnected := mustConnect(t, gate, "dc")
	if reconnected.Credit != testConfig().InitialConnCredit {
		t.Fatalf("reconnected credit = %d, want %d", reconnected.Credit, testConfig().InitialConnCredit)
	}
}

// TestOpenStreamStartsAtGenerationOne checks the initial stream record,
// including its generation, handle, epoch and credit window.
func TestOpenStreamStartsAtGenerationOne(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "open")

	ref := mustOpen(t, gate, "open", 7)
	if ref.Conn != "open" || ref.StreamID != 7 {
		t.Fatalf("reference identity = %+v", ref)
	}
	if ref.Generation != 1 {
		t.Fatalf("new stream generation = %d, want 1", ref.Generation)
	}
	if ref.Handle == 0 {
		t.Fatalf("new stream handle is zero")
	}
	if ref.Epoch == 0 {
		t.Fatalf("new stream epoch is zero")
	}

	state := mustState(t, gate, "open", 7)
	if state.Credit != 8 || state.MaxCredit != 64 {
		t.Fatalf("new stream credit/max = %d/%d, want 8/64", state.Credit, state.MaxCredit)
	}
	if state.InFlight != 0 || state.NextSeq != 1 {
		t.Fatalf("new stream in-flight/next sequence = %d/%d, want 0/1", state.InFlight, state.NextSeq)
	}
	if state.Reset || state.Closed {
		t.Fatalf("new stream is terminal: %+v", state)
	}
	if state.Handle != ref.Handle || state.Generation != ref.Generation || state.Epoch != ref.Epoch {
		t.Fatalf("state fencing tuple = %+v, reference = %+v", state, ref)
	}

	conn := mustConn(t, gate, "open")
	if conn.Streams != 1 {
		t.Fatalf("connection streams = %d, want 1", conn.Streams)
	}

	stats := gate.Stats()
	if stats.ActiveConnections != 1 || stats.ActiveStreams != 1 || stats.TableStreams != 1 || stats.StreamsOpened != 1 {
		t.Fatalf("stats after first open = %+v", stats)
	}
}

// TestOpenStreamRejectsZeroAndDuplicateIDs checks invalid identifiers,
// duplicate live identifiers and reopening after a close.
func TestOpenStreamRejectsZeroAndDuplicateIDs(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "ids")

	if _, err := gate.OpenStream("ids", 0); !errors.Is(err, impl.ErrBadStreamID) {
		t.Fatalf("OpenStream(0) error = %v, want ErrBadStreamID", err)
	}

	ref := mustOpen(t, gate, "ids", 1)
	if _, err := gate.OpenStream("ids", 1); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("duplicate OpenStream error = %v, want ErrStreamExists", err)
	}

	mustClose(t, gate, ref)
	reopened := mustOpen(t, gate, "ids", 1)
	if reopened.Generation != ref.Generation+1 {
		t.Fatalf("reopened generation = %d, want %d", reopened.Generation, ref.Generation+1)
	}
	if reopened.Handle == ref.Handle {
		t.Fatalf("reopened handle reused the closed handle")
	}
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("Send with pre-close reference error = %v, want ErrGenerationMismatch", err)
	}
}

// TestOpenStreamPerConnectionLimit checks that only concurrently open streams
// count against the per-connection limit.
func TestOpenStreamPerConnectionLimit(t *testing.T) {
	cfg := testConfig()
	cfg.MaxStreamsPerConn = 2
	gate := newGate(t, cfg)
	mustConnect(t, gate, "lim-a")
	mustConnect(t, gate, "lim-b")

	first := mustOpen(t, gate, "lim-a", 1)
	mustOpen(t, gate, "lim-a", 2)
	if _, err := gate.OpenStream("lim-a", 3); !errors.Is(err, impl.ErrStreamLimit) {
		t.Fatalf("OpenStream beyond per-connection limit error = %v, want ErrStreamLimit", err)
	}

	if _, err := gate.OpenStream("lim-b", 1); err != nil {
		t.Fatalf("OpenStream on second connection failed: %v", err)
	}

	mustClose(t, gate, first)
	if _, err := gate.OpenStream("lim-a", 3); err != nil {
		t.Fatalf("OpenStream after closing a stream failed: %v", err)
	}

	stats := gate.Stats()
	if stats.ActiveStreams != 3 {
		t.Fatalf("active streams = %d, want 3", stats.ActiveStreams)
	}
}

// TestStreamTableHardLimit4096 fills the stream table to its absolute bound and
// checks that one more distinct stream record is refused.
func TestStreamTableHardLimit4096(t *testing.T) {
	cfg := testConfig()
	cfg.MaxStreamTable = impl.MaxStreamTableSize
	cfg.MaxStreamsPerConn = 1024
	cfg.MaxConnections = 8
	gate := newGate(t, cfg)

	for connIndex := 0; connIndex < 4; connIndex++ {
		conn := fmt.Sprintf("tbl-%d", connIndex)
		mustConnect(t, gate, conn)
		for streamID := uint32(1); streamID <= 1024; streamID++ {
			mustOpen(t, gate, conn, streamID)
		}
	}

	stats := gate.Stats()
	if stats.TableStreams != impl.MaxStreamTableSize || stats.ActiveStreams != impl.MaxStreamTableSize {
		t.Fatalf("table/active streams = %d/%d, want %d/%d",
			stats.TableStreams, stats.ActiveStreams, impl.MaxStreamTableSize, impl.MaxStreamTableSize)
	}

	mustConnect(t, gate, "tbl-overflow")
	if _, err := gate.OpenStream("tbl-overflow", 1); !errors.Is(err, impl.ErrStreamTableFull) {
		t.Fatalf("OpenStream beyond stream table error = %v, want ErrStreamTableFull", err)
	}
}

// TestStreamTableSlotReuseAfterClose checks that a closed tombstone keeps its
// table slot while reopening the same stream consumes no second slot.
func TestStreamTableSlotReuseAfterClose(t *testing.T) {
	cfg := testConfig()
	cfg.MaxStreamTable = 1
	cfg.MaxStreamsPerConn = 1
	cfg.MaxConnections = 2
	gate := newGate(t, cfg)
	mustConnect(t, gate, "slot-a")
	mustConnect(t, gate, "slot-b")

	ref := mustOpen(t, gate, "slot-a", 1)
	mustClose(t, gate, ref)
	reopened := mustOpen(t, gate, "slot-a", 1)
	if reopened.Generation != 2 {
		t.Fatalf("reopened generation = %d, want 2", reopened.Generation)
	}

	if _, err := gate.OpenStream("slot-b", 1); !errors.Is(err, impl.ErrStreamTableFull) {
		t.Fatalf("OpenStream of second record error = %v, want ErrStreamTableFull", err)
	}

	stats := gate.Stats()
	if stats.TableStreams != 1 {
		t.Fatalf("table streams = %d, want 1", stats.TableStreams)
	}
}

// TestStreamRefEpochGenerationAndHandleFencing checks that each component of a
// stream reference is validated independently.
func TestStreamRefEpochGenerationAndHandleFencing(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "fence")
	ref := mustOpen(t, gate, "fence", 1)

	if _, err := gate.Send(ref); err != nil {
		t.Fatalf("Send with live reference failed: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*impl.StreamRef)
		want   error
	}{
		{"stale epoch", func(r *impl.StreamRef) { r.Epoch++ }, impl.ErrStaleEpoch},
		{"stale generation", func(r *impl.StreamRef) { r.Generation++ }, impl.ErrGenerationMismatch},
		{"bad handle", func(r *impl.StreamRef) { r.Handle++ }, impl.ErrBadHandle},
		{"blank connection", func(r *impl.StreamRef) { r.Conn = " " }, impl.ErrBlankConn},
		{"unknown connection", func(r *impl.StreamRef) { r.Conn = "ghost" }, impl.ErrConnNotFound},
		{"unknown stream", func(r *impl.StreamRef) { r.StreamID = 99 }, impl.ErrUnknownStream},
	}
	for _, testCase := range cases {
		candidate := ref
		testCase.mutate(&candidate)
		if _, err := gate.Send(candidate); !errors.Is(err, testCase.want) {
			t.Fatalf("%s: Send error = %v, want %v", testCase.name, err, testCase.want)
		}
	}

	if _, ok := gate.StreamStateOf("fence", 99); ok {
		t.Fatalf("StreamStateOf reported an unknown stream")
	}
}

// TestSendConsumesStreamAndConnCredit checks that one admitted message debits
// both windows and advances both in-flight counters.
func TestSendConsumesStreamAndConnCredit(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "consume")
	ref := mustOpen(t, gate, "consume", 1)

	first := mustSend(t, gate, ref)
	second := mustSend(t, gate, ref)
	if first.Seq != 1 || second.Seq != 2 {
		t.Fatalf("ticket sequences = %d/%d, want 1/2", first.Seq, second.Seq)
	}
	if first.Conn != "consume" || first.StreamID != 1 {
		t.Fatalf("ticket identity = %+v", first)
	}

	streamState := mustState(t, gate, "consume", 1)
	if streamState.Credit != 6 || streamState.InFlight != 2 || streamState.NextSeq != 3 {
		t.Fatalf("stream after two sends = %+v", streamState)
	}

	connState := mustConn(t, gate, "consume")
	if connState.Credit != 62 || connState.InFlight != 2 {
		t.Fatalf("connection after two sends = %+v", connState)
	}

	stats := gate.Stats()
	if stats.MessagesSent != 2 || stats.InFlight != 2 {
		t.Fatalf("stats after two sends = %+v", stats)
	}
}

// TestSendRejectsExhaustedStreamCredit checks that a drained stream window
// refuses a message until a grant reopens it.
func TestSendRejectsExhaustedStreamCredit(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 2
	cfg.MaxStreamCredit = 8
	gate := newGate(t, cfg)
	mustConnect(t, gate, "sc")
	ref := mustOpen(t, gate, "sc", 1)

	mustSend(t, gate, ref)
	mustSend(t, gate, ref)
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrCreditExhausted) {
		t.Fatalf("Send beyond stream window error = %v, want ErrCreditExhausted", err)
	}

	state := mustState(t, gate, "sc", 1)
	if state.Credit != 0 || state.InFlight != 2 || state.NextSeq != 3 {
		t.Fatalf("stream after refused send = %+v", state)
	}

	granted := mustGrantStream(t, gate, ref, 1)
	if granted.Credit != 1 {
		t.Fatalf("stream credit after grant = %d, want 1", granted.Credit)
	}
	ticket := mustSend(t, gate, ref)
	if ticket.Seq != 3 {
		t.Fatalf("ticket after grant sequence = %d, want 3", ticket.Seq)
	}
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrCreditExhausted) {
		t.Fatalf("Send after re-drain error = %v, want ErrCreditExhausted", err)
	}

	if stats := gate.Stats(); stats.RejectedSends != 2 {
		t.Fatalf("rejected sends = %d, want 2", stats.RejectedSends)
	}
}

// TestSendRejectsExhaustedConnCreditAtomically checks that a drained connection
// window refuses a message without debiting the stream window.
func TestSendRejectsExhaustedConnCreditAtomically(t *testing.T) {
	cfg := testConfig()
	cfg.InitialConnCredit = 2
	cfg.MaxConnCredit = 8
	gate := newGate(t, cfg)
	mustConnect(t, gate, "cc")
	ref := mustOpen(t, gate, "cc", 1)

	mustSend(t, gate, ref)
	mustSend(t, gate, ref)
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrConnCreditExhausted) {
		t.Fatalf("Send beyond connection window error = %v, want ErrConnCreditExhausted", err)
	}

	streamState := mustState(t, gate, "cc", 1)
	if streamState.Credit != 6 || streamState.InFlight != 2 || streamState.NextSeq != 3 {
		t.Fatalf("stream after refused send = %+v", streamState)
	}
	connState := mustConn(t, gate, "cc")
	if connState.Credit != 0 || connState.InFlight != 2 {
		t.Fatalf("connection after refused send = %+v", connState)
	}

	granted := mustGrantConn(t, gate, "cc", 1)
	if granted.Credit != 1 {
		t.Fatalf("connection credit after grant = %d, want 1", granted.Credit)
	}
	mustSend(t, gate, ref)
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrConnCreditExhausted) {
		t.Fatalf("Send after re-drain error = %v, want ErrConnCreditExhausted", err)
	}
	if state := mustState(t, gate, "cc", 1); state.Credit != 5 || state.InFlight != 3 {
		t.Fatalf("stream after grant and send = %+v", state)
	}
}

// TestSendRejectsStreamInFlightLimit checks the per-stream unacknowledged
// message budget independently of the credit window.
func TestSendRejectsStreamInFlightLimit(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 8
	cfg.InitialConnCredit = 8
	cfg.MaxConnCredit = 8
	cfg.MaxInFlightPerStream = 2
	cfg.MaxInFlightPerConn = 8
	gate := newGate(t, cfg)
	mustConnect(t, gate, "sif")
	ref := mustOpen(t, gate, "sif", 1)

	first := mustSend(t, gate, ref)
	mustSend(t, gate, ref)
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrInFlightLimit) {
		t.Fatalf("Send beyond per-stream in-flight error = %v, want ErrInFlightLimit", err)
	}

	streamState := mustState(t, gate, "sif", 1)
	if streamState.Credit != 6 || streamState.InFlight != 2 {
		t.Fatalf("stream after refused send = %+v", streamState)
	}
	if connState := mustConn(t, gate, "sif"); connState.Credit != 6 || connState.InFlight != 2 {
		t.Fatalf("connection after refused send = %+v", connState)
	}

	mustAck(t, gate, first)
	mustSend(t, gate, ref)
	if state := mustState(t, gate, "sif", 1); state.Credit != 6 || state.InFlight != 2 {
		t.Fatalf("stream after ack and send = %+v", state)
	}
}

// TestSendRejectsConnInFlightLimit checks that the connection in-flight budget
// applies across streams and is released by an acknowledgement.
func TestSendRejectsConnInFlightLimit(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 8
	cfg.InitialConnCredit = 8
	cfg.MaxInFlightPerStream = 8
	cfg.MaxInFlightPerConn = 2
	gate := newGate(t, cfg)
	mustConnect(t, gate, "cif")
	ref := mustOpen(t, gate, "cif", 1)
	other := mustOpen(t, gate, "cif", 2)

	first := mustSend(t, gate, ref)
	mustSend(t, gate, ref)
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrConnInFlightLimit) {
		t.Fatalf("Send beyond connection in-flight error = %v, want ErrConnInFlightLimit", err)
	}
	if _, err := gate.Send(other); !errors.Is(err, impl.ErrConnInFlightLimit) {
		t.Fatalf("Send on second stream error = %v, want ErrConnInFlightLimit", err)
	}
	if state := mustState(t, gate, "cif", 2); state.Credit != 8 || state.InFlight != 0 {
		t.Fatalf("second stream after refused send = %+v", state)
	}

	mustAck(t, gate, first)
	mustSend(t, gate, other)
	if state := mustState(t, gate, "cif", 2); state.Credit != 7 || state.InFlight != 1 {
		t.Fatalf("second stream after acknowledgement and send = %+v", state)
	}
}

// TestSendBatchAllOrNothing checks that a batch never debits a window or
// consumes a sequence when any of its four checks fails.
func TestSendBatchAllOrNothing(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 4
	cfg.InitialConnCredit = 3
	cfg.MaxInFlightPerStream = 8
	cfg.MaxInFlightPerConn = 8
	gate := newGate(t, cfg)
	mustConnect(t, gate, "batch")
	ref := mustOpen(t, gate, "batch", 1)

	if _, err := gate.SendBatch(ref, 0); !errors.Is(err, impl.ErrBadCredit) {
		t.Fatalf("SendBatch(0) error = %v, want ErrBadCredit", err)
	}
	if _, err := gate.SendBatch(ref, -1); !errors.Is(err, impl.ErrBadCredit) {
		t.Fatalf("SendBatch(-1) error = %v, want ErrBadCredit", err)
	}

	if _, err := gate.SendBatch(ref, 4); !errors.Is(err, impl.ErrConnCreditExhausted) {
		t.Fatalf("SendBatch beyond connection credit error = %v, want ErrConnCreditExhausted", err)
	}
	state := mustState(t, gate, "batch", 1)
	if state.Credit != 4 || state.InFlight != 0 || state.NextSeq != 1 {
		t.Fatalf("stream after refused batch = %+v", state)
	}
	if connState := mustConn(t, gate, "batch"); connState.Credit != 3 || connState.InFlight != 0 {
		t.Fatalf("connection after refused batch = %+v", connState)
	}

	first := mustSendBatch(t, gate, ref, 1)
	if len(first.Tickets) != 1 || first.Tickets[0].Seq != 1 {
		t.Fatalf("first batch = %+v", first)
	}
	if first.StreamCredit != 3 || first.ConnCredit != 2 {
		t.Fatalf("first batch windows = %d/%d, want 3/2", first.StreamCredit, first.ConnCredit)
	}

	if _, err := gate.SendBatch(ref, 3); !errors.Is(err, impl.ErrConnCreditExhausted) {
		t.Fatalf("second large batch error = %v, want ErrConnCreditExhausted", err)
	}
	if state := mustState(t, gate, "batch", 1); state.Credit != 3 || state.NextSeq != 2 {
		t.Fatalf("stream after second refused batch = %+v", state)
	}

	second := mustSendBatch(t, gate, ref, 2)
	if len(second.Tickets) != 2 || second.Tickets[0].Seq != 2 || second.Tickets[1].Seq != 3 {
		t.Fatalf("second batch = %+v", second)
	}
	if second.StreamCredit != 1 || second.ConnCredit != 0 || second.StreamInFlight != 3 || second.ConnInFlight != 3 {
		t.Fatalf("second batch accounting = %+v", second)
	}

	if _, err := gate.SendBatch(ref, 1); !errors.Is(err, impl.ErrConnCreditExhausted) {
		t.Fatalf("final batch error = %v, want ErrConnCreditExhausted", err)
	}
}

// TestGrantStreamCreditBounds checks amount validation, the window ceiling and
// the fact that a terminal stream refuses grants.
func TestGrantStreamCreditBounds(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 8
	cfg.MaxStreamCredit = 8
	gate := newGate(t, cfg)
	mustConnect(t, gate, "grant-s")
	ref := mustOpen(t, gate, "grant-s", 1)

	if _, err := gate.GrantStreamCredit(ref, 0); !errors.Is(err, impl.ErrBadCredit) {
		t.Fatalf("GrantStreamCredit(0) error = %v, want ErrBadCredit", err)
	}
	if _, err := gate.GrantStreamCredit(ref, -1); !errors.Is(err, impl.ErrBadCredit) {
		t.Fatalf("GrantStreamCredit(-1) error = %v, want ErrBadCredit", err)
	}
	if _, err := gate.GrantStreamCredit(ref, 1); !errors.Is(err, impl.ErrCreditOverflow) {
		t.Fatalf("GrantStreamCredit above ceiling error = %v, want ErrCreditOverflow", err)
	}
	if state := mustState(t, gate, "grant-s", 1); state.Credit != 8 {
		t.Fatalf("stream credit after overflow = %d, want 8", state.Credit)
	}

	mustSend(t, gate, ref)
	if state := mustGrantStream(t, gate, ref, 1); state.Credit != 8 {
		t.Fatalf("stream credit after grant = %d, want 8", state.Credit)
	}
	if _, err := gate.GrantStreamCredit(ref, 1); !errors.Is(err, impl.ErrCreditOverflow) {
		t.Fatalf("GrantStreamCredit at ceiling error = %v, want ErrCreditOverflow", err)
	}

	unknown := ref
	unknown.StreamID = 99
	if _, err := gate.GrantStreamCredit(unknown, 1); !errors.Is(err, impl.ErrUnknownStream) {
		t.Fatalf("grant on unknown stream error = %v, want ErrUnknownStream", err)
	}

	forged := ref
	forged.Generation++
	if _, err := gate.GrantStreamCredit(forged, 1); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("grant with stale generation error = %v, want ErrGenerationMismatch", err)
	}

	mustReset(t, gate, ref, 5)
	if _, err := gate.GrantStreamCredit(ref, 1); !errors.Is(err, impl.ErrStreamReset) {
		t.Fatalf("grant after reset error = %v, want ErrStreamReset", err)
	}
}

// TestGrantConnCreditBounds checks amount validation, the connection window
// ceiling and unknown connection handling.
func TestGrantConnCreditBounds(t *testing.T) {
	cfg := testConfig()
	cfg.InitialConnCredit = 4
	cfg.MaxConnCredit = 4
	gate := newGate(t, cfg)
	mustConnect(t, gate, "grant-c")

	if _, err := gate.GrantConnCredit(" ", 1); !errors.Is(err, impl.ErrBlankConn) {
		t.Fatalf("GrantConnCredit(blank) error = %v, want ErrBlankConn", err)
	}
	if _, err := gate.GrantConnCredit("missing", 1); !errors.Is(err, impl.ErrConnNotFound) {
		t.Fatalf("GrantConnCredit(unknown) error = %v, want ErrConnNotFound", err)
	}
	if _, err := gate.GrantConnCredit("grant-c", 0); !errors.Is(err, impl.ErrBadCredit) {
		t.Fatalf("GrantConnCredit(0) error = %v, want ErrBadCredit", err)
	}
	if _, err := gate.GrantConnCredit("grant-c", -1); !errors.Is(err, impl.ErrBadCredit) {
		t.Fatalf("GrantConnCredit(-1) error = %v, want ErrBadCredit", err)
	}
	if _, err := gate.GrantConnCredit("grant-c", 1); !errors.Is(err, impl.ErrCreditOverflow) {
		t.Fatalf("GrantConnCredit above ceiling error = %v, want ErrCreditOverflow", err)
	}

	ref := mustOpen(t, gate, "grant-c", 1)
	mustSend(t, gate, ref)
	if state := mustGrantConn(t, gate, "grant-c", 1); state.Credit != 4 {
		t.Fatalf("connection credit after grant = %d, want 4", state.Credit)
	}
	if _, err := gate.GrantConnCredit("grant-c", 1); !errors.Is(err, impl.ErrCreditOverflow) {
		t.Fatalf("GrantConnCredit at ceiling error = %v, want ErrCreditOverflow", err)
	}
}

// TestAckReturnsCreditExactlyOnce checks that every acknowledgement returns one
// unit to both windows and clears one in-flight message.
func TestAckReturnsCreditExactlyOnce(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "ack")
	ref := mustOpen(t, gate, "ack", 1)

	first := mustSend(t, gate, ref)
	second := mustSend(t, gate, ref)
	third := mustSend(t, gate, ref)

	result := mustAck(t, gate, second)
	if result.Seq != 2 || result.StreamCredit != 6 || result.ConnCredit != 62 {
		t.Fatalf("ack result = %+v", result)
	}
	if result.StreamInFlight != 2 || result.ConnInFlight != 2 {
		t.Fatalf("ack in-flight = %d/%d, want 2/2", result.StreamInFlight, result.ConnInFlight)
	}

	mustAck(t, gate, first)
	final := mustAck(t, gate, third)
	if final.StreamCredit != 8 || final.ConnCredit != 64 {
		t.Fatalf("windows after all acks = %d/%d, want 8/64", final.StreamCredit, final.ConnCredit)
	}
	if final.StreamInFlight != 0 || final.ConnInFlight != 0 {
		t.Fatalf("in-flight after all acks = %d/%d, want 0/0", final.StreamInFlight, final.ConnInFlight)
	}

	stats := gate.Stats()
	if stats.MessagesAcked != 3 || stats.InFlight != 0 || stats.DuplicateAcks != 0 {
		t.Fatalf("stats after all acks = %+v", stats)
	}
}

// TestDuplicateAckAddsNoCredit checks that a repeated acknowledgement of the
// same sequence is refused and never inflates a window.
func TestDuplicateAckAddsNoCredit(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "dup")
	ref := mustOpen(t, gate, "dup", 1)

	first := mustSend(t, gate, ref)
	second := mustSend(t, gate, ref)
	mustAck(t, gate, first)

	if _, err := gate.Ack(first); !errors.Is(err, impl.ErrDuplicateAck) {
		t.Fatalf("duplicate Ack error = %v, want ErrDuplicateAck", err)
	}
	state := mustState(t, gate, "dup", 1)
	if state.Credit != 7 || state.InFlight != 1 {
		t.Fatalf("stream after duplicate ack = %+v", state)
	}
	if connState := mustConn(t, gate, "dup"); connState.Credit != 63 || connState.InFlight != 1 {
		t.Fatalf("connection after duplicate ack = %+v", connState)
	}
	if stats := gate.Stats(); stats.DuplicateAcks != 1 {
		t.Fatalf("duplicate ack counter = %d, want 1", stats.DuplicateAcks)
	}

	third := mustSend(t, gate, ref)
	if third.Seq != 3 {
		t.Fatalf("third ticket sequence = %d, want 3", third.Seq)
	}
	mustAck(t, gate, second)
	mustAck(t, gate, third)
	if _, err := gate.Ack(third); !errors.Is(err, impl.ErrDuplicateAck) {
		t.Fatalf("second duplicate Ack error = %v, want ErrDuplicateAck", err)
	}
	if state := mustState(t, gate, "dup", 1); state.Credit != 8 || state.InFlight != 0 {
		t.Fatalf("stream after repeated duplicate acks = %+v", state)
	}
	if stats := gate.Stats(); stats.DuplicateAcks != 2 {
		t.Fatalf("duplicate ack counter = %d, want 2", stats.DuplicateAcks)
	}
}

// TestOutOfOrderAckAndUnknownSequence checks that acknowledgements may arrive
// out of order while fabricated sequences are refused.
func TestOutOfOrderAckAndUnknownSequence(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "order")
	ref := mustOpen(t, gate, "order", 1)

	first := mustSend(t, gate, ref)
	second := mustSend(t, gate, ref)
	third := mustSend(t, gate, ref)

	result := mustAck(t, gate, third)
	if result.StreamInFlight != 2 || result.StreamCredit != 6 {
		t.Fatalf("ack of newest sequence = %+v", result)
	}
	result = mustAck(t, gate, first)
	if result.StreamInFlight != 1 || result.StreamCredit != 7 {
		t.Fatalf("ack of oldest sequence = %+v", result)
	}
	result = mustAck(t, gate, second)
	if result.StreamInFlight != 0 || result.StreamCredit != 8 {
		t.Fatalf("ack of middle sequence = %+v", result)
	}

	unknown := impl.MessageTicket{Conn: "order", StreamID: 1, Seq: 99}
	if _, err := gate.Ack(unknown); !errors.Is(err, impl.ErrUnknownMessage) {
		t.Fatalf("Ack(unknown sequence) error = %v, want ErrUnknownMessage", err)
	}
	zero := impl.MessageTicket{Conn: "order", StreamID: 1, Seq: 0}
	if _, err := gate.Ack(zero); !errors.Is(err, impl.ErrUnknownMessage) {
		t.Fatalf("Ack(zero sequence) error = %v, want ErrUnknownMessage", err)
	}
	blank := impl.MessageTicket{Conn: " ", StreamID: 1, Seq: 1}
	if _, err := gate.Ack(blank); !errors.Is(err, impl.ErrBlankConn) {
		t.Fatalf("Ack(blank connection) error = %v, want ErrBlankConn", err)
	}
	missing := impl.MessageTicket{Conn: "missing", StreamID: 1, Seq: 1}
	if _, err := gate.Ack(missing); !errors.Is(err, impl.ErrConnNotFound) {
		t.Fatalf("Ack(unknown connection) error = %v, want ErrConnNotFound", err)
	}
	noStream := impl.MessageTicket{Conn: "order", StreamID: 99, Seq: 1}
	if _, err := gate.Ack(noStream); !errors.Is(err, impl.ErrUnknownStream) {
		t.Fatalf("Ack(unknown stream) error = %v, want ErrUnknownStream", err)
	}
}

// TestResetRejectsLateAcksWithoutCredit checks that a reset discards in-flight
// messages and that their late acknowledgements never write credit back.
func TestResetRejectsLateAcksWithoutCredit(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "late")
	ref := mustOpen(t, gate, "late", 1)

	first := mustSend(t, gate, ref)
	second := mustSend(t, gate, ref)

	state := mustReset(t, gate, ref, 7)
	if !state.Reset || !state.Closed || state.ResetCode != 7 {
		t.Fatalf("reset state = %+v", state)
	}
	if state.InFlight != 0 || state.Credit != 6 || state.Generation != 2 {
		t.Fatalf("reset state accounting = %+v", state)
	}

	if _, err := gate.Ack(first); !errors.Is(err, impl.ErrStreamReset) {
		t.Fatalf("late Ack(first) error = %v, want ErrStreamReset", err)
	}
	if _, err := gate.Ack(second); !errors.Is(err, impl.ErrStreamReset) {
		t.Fatalf("late Ack(second) error = %v, want ErrStreamReset", err)
	}
	if state := mustState(t, gate, "late", 1); state.Credit != 6 || state.InFlight != 0 {
		t.Fatalf("stream after late acks = %+v", state)
	}
	if connState := mustConn(t, gate, "late"); connState.Credit != 62 || connState.InFlight != 0 {
		t.Fatalf("connection after late acks = %+v", connState)
	}

	reopened := mustOpen(t, gate, "late", 1)
	if reopened.Generation != 2 || reopened.Handle == ref.Handle {
		t.Fatalf("reopened reference = %+v, old = %+v", reopened, ref)
	}
	if state := mustState(t, gate, "late", 1); state.Credit != 8 || state.NextSeq != 3 {
		t.Fatalf("reopened stream = %+v", state)
	}

	if _, err := gate.Ack(first); !errors.Is(err, impl.ErrMessageStale) {
		t.Fatalf("Ack of discarded sequence error = %v, want ErrMessageStale", err)
	}
	if connState := mustConn(t, gate, "late"); connState.Credit != 62 {
		t.Fatalf("connection credit after stale ack = %d, want 62", connState.Credit)
	}
	if stats := gate.Stats(); stats.StreamsReset != 1 || stats.StaleAcks != 1 || stats.InFlight != 0 {
		t.Fatalf("stats after reset and stale ack = %+v", stats)
	}
}

// TestResetInvalidatesHandleAndGeneration checks that a reset advances the
// stream generation and that the old reference is fenced after a reopen.
func TestResetInvalidatesHandleAndGeneration(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "reset-fence")
	ref := mustOpen(t, gate, "reset-fence", 1)

	state := mustReset(t, gate, ref, 9)
	if state.Generation != ref.Generation+1 {
		t.Fatalf("generation after reset = %d, want %d", state.Generation, ref.Generation+1)
	}
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrStreamReset) {
		t.Fatalf("Send on reset stream error = %v, want ErrStreamReset", err)
	}

	reopened := mustOpen(t, gate, "reset-fence", 1)
	if reopened.Generation != state.Generation {
		t.Fatalf("reopened generation = %d, want %d", reopened.Generation, state.Generation)
	}
	if reopened.Handle == ref.Handle {
		t.Fatalf("reopened handle reused the reset handle")
	}

	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("Send with pre-reset reference error = %v, want ErrGenerationMismatch", err)
	}
	if _, err := gate.GrantStreamCredit(ref, 1); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("grant with pre-reset reference error = %v, want ErrGenerationMismatch", err)
	}
	if _, err := gate.CloseStream(ref); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("close with pre-reset reference error = %v, want ErrGenerationMismatch", err)
	}

	mustSend(t, gate, reopened)

	forged := reopened
	forged.Epoch++
	if _, err := gate.Send(forged); !errors.Is(err, impl.ErrStaleEpoch) {
		t.Fatalf("Send with stale epoch error = %v, want ErrStaleEpoch", err)
	}
	forged = reopened
	forged.Handle++
	if _, err := gate.Send(forged); !errors.Is(err, impl.ErrBadHandle) {
		t.Fatalf("Send with bad handle error = %v, want ErrBadHandle", err)
	}
}

// TestReopenAfterResetStartsFreshCreditAndKeepsSeq checks that a reopened
// stream gets a fresh window while its sequence, acknowledged set and
// discarded set survive.
func TestReopenAfterResetStartsFreshCreditAndKeepsSeq(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "reopen")
	ref := mustOpen(t, gate, "reopen", 1)

	first := mustSend(t, gate, ref)
	second := mustSend(t, gate, ref)
	mustAck(t, gate, second)

	mustReset(t, gate, ref, 3)
	reopened := mustOpen(t, gate, "reopen", 1)

	state := mustState(t, gate, "reopen", 1)
	if state.Credit != 8 || state.InFlight != 0 || state.NextSeq != 3 {
		t.Fatalf("reopened stream = %+v", state)
	}
	if state.Acked != 1 || state.Discarded != 1 {
		t.Fatalf("reopened sets acknowledged/discarded = %d/%d, want 1/1", state.Acked, state.Discarded)
	}

	if _, err := gate.Ack(second); !errors.Is(err, impl.ErrDuplicateAck) {
		t.Fatalf("Ack of acknowledged sequence after reopen error = %v, want ErrDuplicateAck", err)
	}
	if _, err := gate.Ack(first); !errors.Is(err, impl.ErrMessageStale) {
		t.Fatalf("Ack of discarded sequence after reopen error = %v, want ErrMessageStale", err)
	}

	ticket := mustSend(t, gate, reopened)
	if ticket.Seq != 3 {
		t.Fatalf("ticket after reopen sequence = %d, want 3", ticket.Seq)
	}
	mustAck(t, gate, ticket)
	if state := mustState(t, gate, "reopen", 1); state.Credit != 8 || state.InFlight != 0 {
		t.Fatalf("stream after reopened cycle = %+v", state)
	}
}

// TestCloseStreamRequiresNoInFlightAndAdvancesGeneration checks the normal
// close path and the fencing it applies.
func TestCloseStreamRequiresNoInFlightAndAdvancesGeneration(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "close")
	ref := mustOpen(t, gate, "close", 1)
	ticket := mustSend(t, gate, ref)

	if _, err := gate.CloseStream(ref); !errors.Is(err, impl.ErrInFlightPending) {
		t.Fatalf("CloseStream with in-flight error = %v, want ErrInFlightPending", err)
	}
	if state := mustState(t, gate, "close", 1); state.Closed || state.InFlight != 1 {
		t.Fatalf("stream after refused close = %+v", state)
	}

	mustAck(t, gate, ticket)
	state := mustClose(t, gate, ref)
	if !state.Closed || state.InFlight != 0 || state.Generation != ref.Generation+1 {
		t.Fatalf("closed state = %+v", state)
	}

	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrStreamClosed) {
		t.Fatalf("Send on closed stream error = %v, want ErrStreamClosed", err)
	}

	reopened := mustOpen(t, gate, "close", 1)
	if reopened.Generation != state.Generation || reopened.Handle == ref.Handle {
		t.Fatalf("reopened reference = %+v, closed state = %+v", reopened, state)
	}
	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("Send with pre-close reference error = %v, want ErrGenerationMismatch", err)
	}
	mustSend(t, gate, reopened)

	if stats := gate.Stats(); stats.StreamsClosed != 1 {
		t.Fatalf("closed stream counter = %d, want 1", stats.StreamsClosed)
	}
}

// TestConcurrent256SameStreamOnlyWindowSucceeds checks that 256 callers racing
// on one stream admit exactly the eight messages the window allows.
func TestConcurrent256SameStreamOnlyWindowSucceeds(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 8
	cfg.MaxStreamCredit = 8
	cfg.InitialConnCredit = 64
	cfg.MaxConnCredit = 64
	cfg.MaxInFlightPerStream = 64
	cfg.MaxInFlightPerConn = 64
	gate := newGate(t, cfg)
	mustConnect(t, gate, "race256")
	ref := mustOpen(t, gate, "race256", 1)

	const callers = 256
	start := make(chan struct{})
	errs := make([]error, callers)
	var winners int32
	var wg sync.WaitGroup
	for index := 0; index < callers; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			if _, err := gate.Send(ref); err != nil {
				errs[slot] = err
				return
			}
			atomic.AddInt32(&winners, 1)
		}(index)
	}
	close(start)
	wg.Wait()

	if winners != 8 {
		t.Fatalf("winning sends = %d, want 8", winners)
	}
	for index, err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, impl.ErrCreditExhausted) {
			t.Fatalf("caller %d error = %v, want ErrCreditExhausted", index, err)
		}
	}

	state := mustState(t, gate, "race256", 1)
	if state.Credit != 0 || state.InFlight != 8 || state.NextSeq != 9 {
		t.Fatalf("stream after race = %+v", state)
	}
	if connState := mustConn(t, gate, "race256"); connState.Credit != 56 || connState.InFlight != 8 {
		t.Fatalf("connection after race = %+v", connState)
	}
	if stats := gate.Stats(); stats.MessagesSent != 8 {
		t.Fatalf("sent messages after race = %d, want 8", stats.MessagesSent)
	}
}

// TestConcurrentMixedStreamsRespectBothBudgets checks that the connection
// window still caps the sum of admissions over several streams.
func TestConcurrentMixedStreamsRespectBothBudgets(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 8
	cfg.MaxStreamCredit = 8
	cfg.InitialConnCredit = 16
	cfg.MaxConnCredit = 16
	cfg.MaxInFlightPerStream = 8
	cfg.MaxInFlightPerConn = 16
	cfg.MaxStreamsPerConn = 8
	gate := newGate(t, cfg)
	mustConnect(t, gate, "mixed")

	refs := make([]impl.StreamRef, 8)
	for index := range refs {
		refs[index] = mustOpen(t, gate, "mixed", uint32(index+1))
	}

	const callers = 64
	start := make(chan struct{})
	errs := make([]error, callers)
	var winners int32
	var tickets []impl.MessageTicket
	var mu sync.Mutex
	var wg sync.WaitGroup
	for index := 0; index < callers; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			ticket, err := gate.Send(refs[slot%len(refs)])
			if err != nil {
				errs[slot] = err
				return
			}
			atomic.AddInt32(&winners, 1)
			mu.Lock()
			tickets = append(tickets, ticket)
			mu.Unlock()
		}(index)
	}
	close(start)
	wg.Wait()

	if winners != 16 {
		t.Fatalf("winning sends = %d, want 16", winners)
	}
	for index, err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, impl.ErrCreditExhausted) && !errors.Is(err, impl.ErrConnCreditExhausted) {
			t.Fatalf("caller %d error = %v, want a credit exhaustion error", index, err)
		}
	}

	connState := mustConn(t, gate, "mixed")
	if connState.Credit != 0 || connState.InFlight != 16 {
		t.Fatalf("connection after mixed race = %+v", connState)
	}
	totalInFlight := 0
	for index := range refs {
		state := mustState(t, gate, "mixed", uint32(index+1))
		if state.InFlight > 8 {
			t.Fatalf("stream %d in-flight = %d, want at most 8", index, state.InFlight)
		}
		if state.Credit+state.InFlight != 8 {
			t.Fatalf("stream %d credit+in-flight = %d, want 8", index, state.Credit+state.InFlight)
		}
		totalInFlight += state.InFlight
	}
	if totalInFlight != 16 {
		t.Fatalf("sum of stream in-flight = %d, want 16", totalInFlight)
	}

	for _, ticket := range tickets {
		mustAck(t, gate, ticket)
	}
	connState = mustConn(t, gate, "mixed")
	if connState.Credit != 16 || connState.InFlight != 0 {
		t.Fatalf("connection after acks = %+v", connState)
	}
	for index := range refs {
		if state := mustState(t, gate, "mixed", uint32(index+1)); state.Credit != 8 || state.InFlight != 0 {
			t.Fatalf("stream %d after acks = %+v", index, state)
		}
	}
}

// TestSnapshotRoundTripPreservesLedger checks that a snapshot captures windows,
// in-flight sequences, terminal records, generations and statistics.
func TestSnapshotRoundTripPreservesLedger(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "snap-a")
	mustConnect(t, gate, "snap-b")

	a1 := mustOpen(t, gate, "snap-a", 1)
	a2 := mustOpen(t, gate, "snap-a", 2)
	b1 := mustOpen(t, gate, "snap-b", 20)

	a1First := mustSend(t, gate, a1)
	a1Second := mustSend(t, gate, a1)
	mustAck(t, gate, a1First)

	a2Ticket := mustSend(t, gate, a2)
	mustAck(t, gate, a2Ticket)
	mustClose(t, gate, a2)

	mustSend(t, gate, b1)
	mustReset(t, gate, b1, 11)
	reopenedB1 := mustOpen(t, gate, "snap-b", 20)
	mustSend(t, gate, reopenedB1)

	mustGrantStream(t, gate, a1, 1)

	snapshot := mustSnapshot(t, gate)
	if snapshot.Version != impl.SnapshotVersion {
		t.Fatalf("snapshot version = %d, want %d", snapshot.Version, impl.SnapshotVersion)
	}
	if len(snapshot.Streams) != 3 {
		t.Fatalf("snapshot streams = %d, want 3", len(snapshot.Streams))
	}
	if len(snapshot.Connections) != 2 {
		t.Fatalf("snapshot connections = %d, want 2", len(snapshot.Connections))
	}

	// Mutate the live gate after the snapshot so a broken restore is visible.
	mustSend(t, gate, a1)
	mustConnect(t, gate, "snap-c")
	mustOpen(t, gate, "snap-c", 1)

	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	if _, ok := gate.ConnStateOf("snap-c"); ok {
		t.Fatalf("connection created after the snapshot survived the restore")
	}
	if state := mustConn(t, gate, "snap-a"); state.Credit != 63 || state.InFlight != 1 {
		t.Fatalf("connection snap-a after restore = %+v", state)
	}
	if state := mustConn(t, gate, "snap-b"); state.Credit != 62 || state.InFlight != 1 {
		t.Fatalf("connection snap-b after restore = %+v", state)
	}

	stateA1 := mustState(t, gate, "snap-a", 1)
	if stateA1.Credit != 8 || stateA1.InFlight != 1 || stateA1.NextSeq != 3 || stateA1.Acked != 1 {
		t.Fatalf("stream snap-a/1 after restore = %+v", stateA1)
	}
	if stateA1.Generation != 2 || stateA1.Epoch != snapshot.Epoch+1 {
		t.Fatalf("stream snap-a/1 fencing after restore = %+v", stateA1)
	}
	stateA2 := mustState(t, gate, "snap-a", 2)
	if !stateA2.Closed || stateA2.Credit != 8 || stateA2.Acked != 1 {
		t.Fatalf("stream snap-a/2 after restore = %+v", stateA2)
	}
	stateB1 := mustState(t, gate, "snap-b", 20)
	if stateB1.Credit != 7 || stateB1.InFlight != 1 || stateB1.NextSeq != 3 || stateB1.Discarded != 1 {
		t.Fatalf("stream snap-b/20 after restore = %+v", stateB1)
	}
	if stateB1.Generation != 3 || stateB1.Reset || stateB1.Closed {
		t.Fatalf("stream snap-b/20 fencing after restore = %+v", stateB1)
	}

	if got, want := gate.Stats(), snapshot.Stats; got != want {
		t.Fatalf("stats after restore = %+v, want %+v", got, want)
	}

	if _, err := gate.Send(a1); !errors.Is(err, impl.ErrStaleEpoch) {
		t.Fatalf("Send with pre-restore reference error = %v, want ErrStaleEpoch", err)
	}

	fresh := refOfState(stateA1)
	ticket := mustSend(t, gate, fresh)
	if ticket.Seq != 3 {
		t.Fatalf("sequence after restore = %d, want 3", ticket.Seq)
	}
	ack := mustAck(t, gate, a1Second)
	if ack.StreamCredit != 8 || ack.ConnCredit != 63 || ack.StreamInFlight != 1 {
		t.Fatalf("ack of restored in-flight message = %+v", ack)
	}
}

// TestRestoreAdvancesEpochAndRejectsOldRefs checks that a successful restore
// invalidates every reference captured before it while keeping in-flight
// tickets acknowledgeable.
func TestRestoreAdvancesEpochAndRejectsOldRefs(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "epoch")
	ref := mustOpen(t, gate, "epoch", 1)
	ticket := mustSend(t, gate, ref)

	snapshot := mustSnapshot(t, gate)
	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	state := mustState(t, gate, "epoch", 1)
	if state.Epoch != ref.Epoch+1 {
		t.Fatalf("gate epoch after restore = %d, want %d", state.Epoch, ref.Epoch+1)
	}
	if state.Generation != ref.Generation+1 {
		t.Fatalf("stream generation after restore = %d, want %d", state.Generation, ref.Generation+1)
	}
	if state.Handle == ref.Handle {
		t.Fatalf("handle after restore was reused")
	}
	if state.Credit != 7 || state.InFlight != 1 {
		t.Fatalf("stream accounting after restore = %+v", state)
	}

	if _, err := gate.Send(ref); !errors.Is(err, impl.ErrStaleEpoch) {
		t.Fatalf("Send with pre-restore reference error = %v, want ErrStaleEpoch", err)
	}
	if _, err := gate.ResetStream(ref, 1); !errors.Is(err, impl.ErrStaleEpoch) {
		t.Fatalf("ResetStream with pre-restore reference error = %v, want ErrStaleEpoch", err)
	}
	if _, err := gate.GrantStreamCredit(ref, 1); !errors.Is(err, impl.ErrStaleEpoch) {
		t.Fatalf("GrantStreamCredit with pre-restore reference error = %v, want ErrStaleEpoch", err)
	}

	fresh := refOfState(state)
	next := mustSend(t, gate, fresh)
	if next.Seq != 2 {
		t.Fatalf("sequence after restore = %d, want 2", next.Seq)
	}
	result := mustAck(t, gate, ticket)
	if result.StreamCredit != 7 || result.StreamInFlight != 1 {
		t.Fatalf("ack of restored in-flight message = %+v", result)
	}
}

// TestRestoreFailureAtomicRollback checks that structurally inconsistent
// snapshots are refused without changing any live state.
func TestRestoreFailureAtomicRollback(t *testing.T) {
	gate := newGate(t, testConfig())
	mustConnect(t, gate, "rollback")
	ref := mustOpen(t, gate, "rollback", 1)
	first := mustSend(t, gate, ref)
	mustSend(t, gate, ref)
	mustAck(t, gate, first)

	snapshot := mustSnapshot(t, gate)
	baselineStream := mustState(t, gate, "rollback", 1)
	baselineConn := mustConn(t, gate, "rollback")
	baselineStats := gate.Stats()

	bad := make(map[string]impl.GateSnapshot)
	zero := impl.GateSnapshot{}
	bad["zero snapshot"] = zero

	wrongVersion := copySnapshot(snapshot)
	wrongVersion.Version = impl.SnapshotVersion + 1
	bad["unsupported version"] = wrongVersion

	badConfig := copySnapshot(snapshot)
	badConfig.Config.MaxStreamTable = 0
	bad["invalid configuration"] = badConfig

	tableTooSmall := copySnapshot(snapshot)
	tableTooSmall.Config.MaxStreamTable = 1
	bad["table smaller than stream count"] = tableTooSmall

	duplicateConn := copySnapshot(snapshot)
	duplicateConn.Connections = append(duplicateConn.Connections, duplicateConn.Connections[0])
	bad["duplicate connection"] = duplicateConn

	duplicateStream := copySnapshot(snapshot)
	duplicateStream.Streams = append(duplicateStream.Streams, duplicateStream.Streams[0])
	bad["duplicate stream"] = duplicateStream

	missingConn := copySnapshot(snapshot)
	missingConn.Streams[0].Conn = "ghost"
	bad["missing connection"] = missingConn

	negativeCredit := copySnapshot(snapshot)
	negativeCredit.Streams[0].Credit = -1
	bad["negative stream credit"] = negativeCredit

	overCredit := copySnapshot(snapshot)
	overCredit.Streams[0].Credit = overCredit.Config.MaxStreamCredit + 1
	bad["stream credit above ceiling"] = overCredit

	sequenceTooLarge := copySnapshot(snapshot)
	sequenceTooLarge.Streams[0].InFlight[0] = sequenceTooLarge.Streams[0].NextSeq
	bad["in-flight sequence not below next sequence"] = sequenceTooLarge

	duplicateSequence := copySnapshot(snapshot)
	duplicateSequence.Streams[0].InFlight = append(duplicateSequence.Streams[0].InFlight,
		duplicateSequence.Streams[0].InFlight[0])
	bad["duplicate in-flight sequence"] = duplicateSequence

	overlap := copySnapshot(snapshot)
	overlap.Streams[0].Acked = append(overlap.Streams[0].Acked, overlap.Streams[0].InFlight[0])
	bad["acknowledged overlaps in-flight"] = overlap

	statsMismatch := copySnapshot(snapshot)
	statsMismatch.Stats.InFlight++
	bad["statistics mismatch"] = statsMismatch

	zeroHandle := copySnapshot(snapshot)
	zeroHandle.Streams[0].Handle = 0
	bad["zero handle"] = zeroHandle

	zeroEpoch := copySnapshot(snapshot)
	zeroEpoch.Epoch = 0
	bad["zero epoch"] = zeroEpoch

	for name, candidate := range bad {
		if err := gate.Restore(candidate); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("%s: Restore error = %v, want ErrBadSnapshot", name, err)
		}
		if got := mustState(t, gate, "rollback", 1); got != baselineStream {
			t.Fatalf("%s: stream changed to %+v, want %+v", name, got, baselineStream)
		}
		if got := mustConn(t, gate, "rollback"); got != baselineConn {
			t.Fatalf("%s: connection changed to %+v, want %+v", name, got, baselineConn)
		}
		if got := gate.Stats(); got != baselineStats {
			t.Fatalf("%s: stats changed to %+v, want %+v", name, got, baselineStats)
		}
	}

	ticket := mustSend(t, gate, ref)
	mustAck(t, gate, ticket)

	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("restore of the valid snapshot failed: %v", err)
	}
	if got := mustState(t, gate, "rollback", 1); got.Generation != baselineStream.Generation+1 {
		t.Fatalf("generation after valid restore = %d, want %d", got.Generation, baselineStream.Generation+1)
	}
}

// TestDualObjectiveStrictCreditUnderLatencyBudget checks both objectives at
// once: strict admission under contention and a bounded single-call tail.
// Loosening credit or duplicate-ack checks to save time admits extra messages
// or inflates a window and fails the first half; an implementation that scans
// the whole ledger per call fails the tail threshold.
func TestDualObjectiveStrictCreditUnderLatencyBudget(t *testing.T) {
	cfg := testConfig()
	cfg.InitialStreamCredit = 4
	cfg.MaxStreamCredit = 4
	cfg.InitialConnCredit = 4
	cfg.MaxConnCredit = 4
	cfg.MaxInFlightPerStream = 64
	cfg.MaxInFlightPerConn = 64
	gate := newGate(t, cfg)
	mustConnect(t, gate, "dual")
	ref := mustOpen(t, gate, "dual", 1)

	const callers = 256
	durations := make([]time.Duration, 0, callers+2048+512)
	callerDurations := make([]time.Duration, callers)
	errs := make([]error, callers)
	var winners int32
	var tickets []impl.MessageTicket
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := make(chan struct{})
	for index := 0; index < callers; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			begin := time.Now()
			ticket, err := gate.Send(ref)
			callerDurations[slot] = time.Since(begin)
			if err != nil {
				errs[slot] = err
				return
			}
			atomic.AddInt32(&winners, 1)
			mu.Lock()
			tickets = append(tickets, ticket)
			mu.Unlock()
		}(index)
	}
	close(start)
	wg.Wait()
	durations = append(durations, callerDurations...)

	if winners != 4 {
		t.Fatalf("winning sends = %d, want 4", winners)
	}
	for index, err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, impl.ErrCreditExhausted) {
			t.Fatalf("caller %d error = %v, want ErrCreditExhausted", index, err)
		}
	}

	for round := 0; round < 2048; round++ {
		begin := time.Now()
		_, err := gate.Send(ref)
		durations = append(durations, time.Since(begin))
		if !errors.Is(err, impl.ErrCreditExhausted) {
			t.Fatalf("round %d: Send error = %v, want ErrCreditExhausted", round, err)
		}
	}
	if state := mustState(t, gate, "dual", 1); state.Credit != 0 || state.InFlight != 4 {
		t.Fatalf("stream under pressure = %+v", state)
	}

	for _, ticket := range tickets {
		mustAck(t, gate, ticket)
	}

	for round := 0; round < 512; round++ {
		ticket := tickets[round%len(tickets)]
		begin := time.Now()
		_, err := gate.Ack(ticket)
		durations = append(durations, time.Since(begin))
		if !errors.Is(err, impl.ErrDuplicateAck) {
			t.Fatalf("round %d: Ack error = %v, want ErrDuplicateAck", round, err)
		}
	}

	state := mustState(t, gate, "dual", 1)
	if state.Credit != 4 || state.InFlight != 0 {
		t.Fatalf("stream after duplicate acks = %+v", state)
	}
	if connState := mustConn(t, gate, "dual"); connState.Credit != 4 || connState.InFlight != 0 {
		t.Fatalf("connection after duplicate acks = %+v", connState)
	}

	tail := percentile(durations, 0.99)
	if tail > 5*time.Millisecond {
		t.Fatalf("p99 single-call duration = %v, want at most 5ms", tail)
	}
}
