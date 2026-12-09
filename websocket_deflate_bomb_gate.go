// Package task implements an inbound permessage-deflate bomb gate for
// WebSocket server connections.
//
// The gate is deliberately scoped to the post-handshake admission path:
// extension parameters are treated as immutable inputs negotiated elsewhere.
// Every inbound message is accounted as a sequence of fragments carrying
// compressed and decompressed byte counts. The gate rejects amplification
// bombs, fragment fan-out, malformed measurements, stale dictionary
// references, direction mismatches, window changes and quota or budget
// overruns, while keeping one message active per connection. Snapshots are
// validated as a whole before installation so a failed restore leaves no
// partial state.
//
// Context model: each connection carries an inbound and an outbound
// compression-context generation, both starting at 1. A fragment may declare
// the dictionary generation it was compressed against; zero means the
// fragment is self-contained. A declared generation must match the current
// inbound generation and requires context takeover, otherwise the fragment is
// rejected as stale. A successful message on a takeover-enabled connection
// retains its dictionary; a successful message on a no-takeover connection,
// an aborted message, or any rejected message discards the dictionary and
// advances the inbound generation at Finish/Abort time. ResetContext and
// ResetContextDirection advance only the selected direction and are refused
// for inbound while a message is in flight.
package task

import (
	"hash"
	"hash/fnv"
	"sort"
	"sync"
	"time"
)

// Hard limits enforced by the gate. They are exported so operators and tests
// can reason about the fixed safety envelope without duplicating constants.
const (
	// MaxDecompressRatio is the largest allowed decompressed/compressed
	// amplification for one whole message.
	MaxDecompressRatio = 100
	// MaxDecompressedBytes is the per-message decompressed ceiling.
	MaxDecompressedBytes = 1 << 20
	// MaxMessageFragments is the per-message fragment ceiling.
	MaxMessageFragments = 64
	// MaxConnectionSlots is the per-gate connection quota.
	MaxConnectionSlots = 4096
	// MinWindowBits and MaxWindowBits bound the negotiated deflate window.
	MinWindowBits = 9
	MaxWindowBits = 15
	// MaxConnectionBudget is the default cumulative decompressed budget for
	// one connection across all of its messages.
	MaxConnectionBudget = 8 << 20
)

// RejectReason classifies why a message or fragment was refused. Rejections
// are ordinary verdicts, not transport failures, so callers can report the
// exact cause without parsing strings.
type RejectReason string

const (
	// ReasonNone means the message or fragment was admitted.
	ReasonNone RejectReason = ""
	// ReasonRatio means the cumulative decompressed/compressed ratio crossed
	// the configured amplification limit.
	ReasonRatio RejectReason = "ratio_exceeded"
	// ReasonDecompressed means the cumulative decompressed bytes crossed the
	// per-message ceiling.
	ReasonDecompressed RejectReason = "decompressed_exceeded"
	// ReasonFragments means the message exceeded the fragment ceiling.
	ReasonFragments RejectReason = "fragment_exceeded"
	// ReasonMalformed means a measurement was zero-compressed, negative or
	// otherwise unusable for ratio accounting.
	ReasonMalformed RejectReason = "malformed_measurement"
	// ReasonClosed means the message was already finished, aborted or
	// poisoned by an earlier rejection.
	ReasonClosed RejectReason = "message_closed"
	// ReasonStaleContext means the fragment referenced a dictionary
	// generation that is no longer current, or referenced any dictionary on
	// a connection without context takeover.
	ReasonStaleContext RejectReason = "stale_context"
	// ReasonDirection means an outbound fragment was offered to the inbound
	// admission path.
	ReasonDirection RejectReason = "direction_mismatch"
	// ReasonWindow means the fragment window bits were invalid, exceeded the
	// leased window, or changed inside one message.
	ReasonWindow RejectReason = "window_mismatch"
	// ReasonBudget means the connection's cumulative decompressed budget
	// would be exhausted by the fragment.
	ReasonBudget RejectReason = "budget_exceeded"
)

// GateErrorCode classifies operational errors such as invalid configuration,
// quota exhaustion, stale leases and corrupt snapshots.
type GateErrorCode string

const (
	// CodeInvalidConfig reports a configuration outside the safety envelope.
	CodeInvalidConfig GateErrorCode = "invalid_config"
	// CodeQuotaExceeded reports that the connection quota is exhausted.
	CodeQuotaExceeded GateErrorCode = "connection_quota_exceeded"
	// CodeLeaseStale reports a lease that was released, superseded or whose
	// selected direction generation is no longer current.
	CodeLeaseStale GateErrorCode = "stale_lease"
	// CodeMessageBusy reports a second concurrent message on one connection,
	// or a connection-level operation attempted while a message is open.
	CodeMessageBusy GateErrorCode = "message_busy"
	// CodeMessageClosed reports use of a finished or aborted transaction.
	CodeMessageClosed GateErrorCode = "message_closed"
	// CodeCorruptSnapshot reports a snapshot that failed checksum or
	// cross-field validation.
	CodeCorruptSnapshot GateErrorCode = "corrupt_snapshot"
	// CodeUnknownConnection reports a connection identifier that is not
	// currently admitted.
	CodeUnknownConnection GateErrorCode = "unknown_connection"
	// CodeInvalidDirection reports a direction outside inbound/outbound.
	CodeInvalidDirection GateErrorCode = "invalid_direction"
)

// GateError is the concrete error type returned for operational failures.
type GateError struct {
	Code   GateErrorCode
	Detail string
}

// Error implements the error interface.
func (e *GateError) Error() string {
	if e == nil {
		return "gate error"
	}
	if e.Detail == "" {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.Detail
}

// StreamDirection selects one compression context. Only inbound fragments are
// admitted by the gate, but both directions are tracked so outbound resets
// can be shown to leave inbound state untouched.
type StreamDirection uint8

const (
	// DirectionInbound is the client-to-server compression context.
	DirectionInbound StreamDirection = iota
	// DirectionOutbound is the server-to-client compression context.
	DirectionOutbound
)

// GateConfig carries the admission envelope. Zero values are replaced by the
// defaults when a gate is constructed; negative values and a non-zero
// out-of-range window are rejected.
type GateConfig struct {
	RatioLimit        int
	DecompressedLimit int64
	FragmentLimit     int
	ConnectionLimit   int
	WindowBits        int
	BudgetLimit       int64
	LatencyBudget     time.Duration
}

// DefaultGateConfig returns the fixed safety envelope for this task.
func DefaultGateConfig() GateConfig {
	return GateConfig{
		RatioLimit:        MaxDecompressRatio,
		DecompressedLimit: MaxDecompressedBytes,
		FragmentLimit:     MaxMessageFragments,
		ConnectionLimit:   MaxConnectionSlots,
		WindowBits:        MaxWindowBits,
		BudgetLimit:       MaxConnectionBudget,
		LatencyBudget:     5 * time.Millisecond,
	}
}

// GateLimits is an immutable view of the active envelope.
type GateLimits struct {
	RatioLimit        int
	DecompressedLimit int64
	FragmentLimit     int
	ConnectionLimit   int
	WindowBits        int
	BudgetLimit       int64
	LatencyBudget     time.Duration
}

// GateStats is a monotonic counter view of gate activity. InflightMessages is
// a gauge and is the only field that can decrease outside Reset.
type GateStats struct {
	Admitted          uint64
	Released          uint64
	MessagesAllowed   uint64
	MessagesRejected  uint64
	Fragments         uint64
	BytesCompressed   uint64
	BytesDecompressed uint64
	ContextReuses     uint64
	ContextResets     uint64
	Snapshots         uint64
	Restores          uint64
	Rollbacks         uint64
	InflightMessages  int
}

// ConnectionOptions customizes one admitted connection. A zero WindowBits
// inherits the gate envelope's window; ContextTakeover is explicit because
// false is a meaningful policy.
type ConnectionOptions struct {
	WindowBits      int
	ContextTakeover bool
}

// ConnectionLease identifies one admitted connection. Generation is the
// inbound context generation; OutboundGeneration tracks the other direction.
// Generations start at 1 and advance when a direction's context is reset or
// discarded. serial distinguishes leases across release/re-admission of the
// same identifier and is intentionally opaque to callers.
type ConnectionLease struct {
	ID                 string
	Generation         uint64
	WindowBits         int
	ContextTakeover    bool
	OutboundGeneration uint64
	serial             uint64
}

// ConnectionState is the serializable form of one connection's accounting.
type ConnectionState struct {
	ID                 string
	Generation         uint64
	OutboundGeneration uint64
	WindowBits         int
	ContextTakeover    bool
	CompressedBytes    int64
	DecompressedBytes  int64
	BudgetUsed         int64
	Inflight           bool
}

// GateSnapshot is a complete point-in-time image of the gate. Restore must
// validate the checksum and every cross-field invariant before installing any
// of it.
type GateSnapshot struct {
	Generation        uint64
	ActiveConnections int
	IssuedLeases      uint64
	WindowBits        int
	InflightMessages  int
	Counters          GateStats
	Connections       []ConnectionState
	Checksum          uint64
}

// FragmentFrame is one inbound compressed fragment with its measured
// decompressed size. Final marks the last fragment of the message.
// Direction defaults to inbound. WindowBits zero inherits the lease window; a
// non-zero value must be within the window envelope, must not exceed the
// lease and must stay constant for the whole message. DictionaryGeneration
// zero marks a self-contained fragment; a non-zero value names the retained
// inbound dictionary generation it relies on.
type FragmentFrame struct {
	Compressed           int64
	Decompressed         int64
	Final                bool
	Direction            StreamDirection
	WindowBits           int
	DictionaryGeneration uint64
}

// FragmentResult reports the cumulative accounting after a fragment.
type FragmentResult struct {
	Accepted          bool
	Reason            RejectReason
	Fragments         int
	CompressedBytes   int64
	DecompressedBytes int64
	Ratio             int
}

// MessageVerdict reports the final disposition of a message.
type MessageVerdict struct {
	Allowed           bool
	Reason            RejectReason
	CompressedBytes   int64
	DecompressedBytes int64
	Ratio             int
	Fragments         int
	Latency           time.Duration
}

// connState is the mutable accounting of one admitted connection.
type connState struct {
	id                  string
	generation          uint64
	outboundGeneration  uint64
	windowBits          int
	contextTakeover     bool
	serial              uint64
	compressedBytes     int64
	decompressedBytes   int64
	budgetUsed          int64
	pendingCompressed   int64
	pendingDecompressed int64
	inflight            *MessageTxn
}

func (c *connState) lease() *ConnectionLease {
	return &ConnectionLease{
		ID:                 c.id,
		Generation:         c.generation,
		WindowBits:         c.windowBits,
		ContextTakeover:    c.contextTakeover,
		OutboundGeneration: c.outboundGeneration,
		serial:             c.serial,
	}
}

// DeflateBombGate is the admission gate shared by all connections. A single
// mutex linearizes every operation so one connection advances at most one
// message at a time and no counter can drift under concurrency.
type DeflateBombGate struct {
	mu         sync.Mutex
	limits     GateLimits
	conns      map[string]*connState
	active     int
	issued     uint64
	serialNext uint64
	stats      GateStats
}

// MessageTxn tracks one in-flight message on one connection.
type MessageTxn struct {
	gate         *DeflateBombGate
	conn         *connState
	windowBits   int
	start        time.Time
	closed       bool
	poisoned     bool
	finalSeen    bool
	reason       RejectReason
	fragments    int
	compressed   int64
	decompressed int64
	accepted     int64
}

func gateError(code GateErrorCode, detail string) error {
	return &GateError{Code: code, Detail: detail}
}

// NewDeflateBombGate validates cfg and creates a gate. Zero fields take the
// defaults from DefaultGateConfig; negative limits, a non-zero window outside
// the 9..15 range and a negative latency budget are rejected.
func NewDeflateBombGate(cfg GateConfig) (*DeflateBombGate, error) {
	def := DefaultGateConfig()
	if cfg.RatioLimit == 0 {
		cfg.RatioLimit = def.RatioLimit
	}
	if cfg.DecompressedLimit == 0 {
		cfg.DecompressedLimit = def.DecompressedLimit
	}
	if cfg.FragmentLimit == 0 {
		cfg.FragmentLimit = def.FragmentLimit
	}
	if cfg.ConnectionLimit == 0 {
		cfg.ConnectionLimit = def.ConnectionLimit
	}
	if cfg.WindowBits == 0 {
		cfg.WindowBits = def.WindowBits
	}
	if cfg.BudgetLimit == 0 {
		cfg.BudgetLimit = def.BudgetLimit
	}
	if cfg.LatencyBudget == 0 {
		cfg.LatencyBudget = def.LatencyBudget
	}
	if cfg.RatioLimit < 0 || cfg.DecompressedLimit < 0 || cfg.FragmentLimit < 0 ||
		cfg.ConnectionLimit < 0 || cfg.BudgetLimit < 0 || cfg.LatencyBudget < 0 ||
		cfg.WindowBits < MinWindowBits || cfg.WindowBits > MaxWindowBits {
		return nil, gateError(CodeInvalidConfig, "configuration outside the safety envelope")
	}
	return &DeflateBombGate{
		limits: GateLimits{
			RatioLimit:        cfg.RatioLimit,
			DecompressedLimit: cfg.DecompressedLimit,
			FragmentLimit:     cfg.FragmentLimit,
			ConnectionLimit:   cfg.ConnectionLimit,
			WindowBits:        cfg.WindowBits,
			BudgetLimit:       cfg.BudgetLimit,
			LatencyBudget:     cfg.LatencyBudget,
		},
		conns:      make(map[string]*connState),
		serialNext: 1,
	}, nil
}

// lookupConn resolves a lease to its live connection state.
func (g *DeflateBombGate) lookupConn(lease *ConnectionLease) (*connState, error) {
	if lease == nil {
		return nil, gateError(CodeLeaseStale, "nil lease")
	}
	conn, ok := g.conns[lease.ID]
	if !ok || conn.serial != lease.serial {
		return nil, gateError(CodeLeaseStale, "lease "+lease.ID+" is released or superseded")
	}
	return conn, nil
}

func (g *DeflateBombGate) admit(connID string, opts ConnectionOptions) (*ConnectionLease, error) {
	if connID == "" {
		return nil, gateError(CodeInvalidConfig, "connection id is required")
	}
	window := g.limits.WindowBits
	if opts.WindowBits != 0 {
		window = opts.WindowBits
	}
	if window < MinWindowBits || window > MaxWindowBits || window > g.limits.WindowBits {
		return nil, gateError(CodeInvalidConfig, "window bits outside leased envelope")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.conns[connID]; exists {
		return nil, gateError(CodeQuotaExceeded, "connection id already admitted")
	}
	if g.active >= g.limits.ConnectionLimit {
		return nil, gateError(CodeQuotaExceeded, "connection quota exhausted")
	}
	serial := g.serialNext
	g.serialNext++
	conn := &connState{
		id:                 connID,
		generation:         1,
		outboundGeneration: 1,
		windowBits:         window,
		contextTakeover:    opts.ContextTakeover,
		serial:             serial,
	}
	g.conns[connID] = conn
	g.active++
	g.issued++
	g.stats.Admitted++
	return conn.lease(), nil
}

// AdmitConnection reserves one connection slot with context takeover enabled
// and the gate's window. It returns a lease carrying the current generations.
func (g *DeflateBombGate) AdmitConnection(connID string) (*ConnectionLease, error) {
	return g.admit(connID, ConnectionOptions{WindowBits: 0, ContextTakeover: true})
}

// AdmitConnectionWith reserves one connection slot with explicit options.
func (g *DeflateBombGate) AdmitConnectionWith(connID string, opts ConnectionOptions) (*ConnectionLease, error) {
	return g.admit(connID, opts)
}

// Reattach returns a current lease for an already-admitted connection without
// issuing a new slot. It is the supported way to resume after a restore or
// after a context reset.
func (g *DeflateBombGate) Reattach(connID string) (*ConnectionLease, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	conn, ok := g.conns[connID]
	if !ok {
		return nil, gateError(CodeUnknownConnection, "connection "+connID+" is not admitted")
	}
	return conn.lease(), nil
}

// ReleaseConnection returns the slot held by lease. Release is refused while
// a message is open. A lease that was already released, or that belongs to an
// earlier admission of the same identifier, is stale.
func (g *DeflateBombGate) ReleaseConnection(lease *ConnectionLease) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	conn, err := g.lookupConn(lease)
	if err != nil {
		return err
	}
	if conn.inflight != nil {
		return gateError(CodeMessageBusy, "cannot release connection with an open message")
	}
	delete(g.conns, conn.id)
	g.active--
	g.stats.Released++
	return nil
}

// BeginMessage opens the single active message for lease. The message pins
// the current inbound generation and the lease's window for its lifetime.
func (g *DeflateBombGate) BeginMessage(lease *ConnectionLease, compressedHint int64) (*MessageTxn, error) {
	_ = compressedHint
	g.mu.Lock()
	defer g.mu.Unlock()
	conn, err := g.lookupConn(lease)
	if err != nil {
		return nil, err
	}
	if lease.Generation != conn.generation {
		return nil, gateError(CodeLeaseStale, "inbound generation superseded")
	}
	if conn.inflight != nil {
		return nil, gateError(CodeMessageBusy, "a message is already open on this connection")
	}
	txn := &MessageTxn{
		gate:       g,
		conn:       conn,
		windowBits: conn.windowBits,
		start:      time.Now(),
	}
	conn.inflight = txn
	g.stats.InflightMessages++
	return txn, nil
}

// ResetContext advances the inbound compression context generation for lease.
func (g *DeflateBombGate) ResetContext(lease *ConnectionLease) (*ConnectionLease, error) {
	return g.ResetContextDirection(lease, DirectionInbound)
}

// ResetContextDirection advances one direction's compression context
// generation. An inbound reset is refused while an inbound message is open;
// an outbound reset is always independent of the inbound message state.
func (g *DeflateBombGate) ResetContextDirection(lease *ConnectionLease, dir StreamDirection) (*ConnectionLease, error) {
	if dir != DirectionInbound && dir != DirectionOutbound {
		return nil, gateError(CodeInvalidDirection, "direction must be inbound or outbound")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	conn, err := g.lookupConn(lease)
	if err != nil {
		return nil, err
	}
	if dir == DirectionInbound {
		if lease.Generation != conn.generation {
			return nil, gateError(CodeLeaseStale, "inbound generation superseded")
		}
		if conn.inflight != nil {
			return nil, gateError(CodeMessageBusy, "cannot reset inbound context while a message is open")
		}
		conn.generation++
	} else {
		if lease.OutboundGeneration != conn.outboundGeneration {
			return nil, gateError(CodeLeaseStale, "outbound generation superseded")
		}
		conn.outboundGeneration++
	}
	g.stats.ContextResets++
	return conn.lease(), nil
}

// closeTxn detaches the transaction from its connection and settles the
// inbound context generation. Every terminated message counts as an inbound
// context discard except a successful message on a takeover-enabled
// connection, which retains its dictionary.
func (g *DeflateBombGate) closeTxn(txn *MessageTxn, allowed bool) {
	conn := txn.conn
	conn.inflight = nil
	g.stats.InflightMessages--
	if !allowed || !conn.contextTakeover {
		conn.generation++
		g.stats.ContextResets++
	}
}

// AddFragment appends one compressed fragment to the message. The first
// rejected fragment poisons the message: later fragments report ReasonClosed
// and Finish keeps the original reason.
func (t *MessageTxn) AddFragment(frame FragmentFrame) (FragmentResult, error) {
	g := t.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	if t.closed || t.conn.inflight != t {
		return FragmentResult{}, gateError(CodeMessageClosed, "transaction is no longer open")
	}
	if t.poisoned || t.finalSeen {
		return t.result(ReasonClosed), nil
	}

	reason := g.validateFrame(t, frame)
	if reason != ReasonNone {
		t.poisoned = true
		t.reason = reason
		return t.result(reason), nil
	}

	t.fragments++
	t.compressed += frame.Compressed
	t.decompressed += frame.Decompressed
	t.accepted += frame.Decompressed
	t.conn.pendingCompressed += frame.Compressed
	t.conn.pendingDecompressed += frame.Decompressed
	g.stats.Fragments++
	if frame.DictionaryGeneration != 0 {
		g.stats.ContextReuses++
	}
	if frame.Final {
		t.finalSeen = true
	}
	return t.result(ReasonNone), nil
}

// validateFrame runs every admission check for one frame without mutating
// transaction counters. Checks are ordered so the first failing invariant
// supplies the sticky rejection reason.
func (g *DeflateBombGate) validateFrame(t *MessageTxn, frame FragmentFrame) RejectReason {
	if frame.Direction != DirectionInbound && frame.Direction != 0 {
		return ReasonDirection
	}
	if frame.Compressed <= 0 || frame.Decompressed < 0 {
		return ReasonMalformed
	}
	window := frame.WindowBits
	if window == 0 {
		window = t.conn.windowBits
	}
	if window < MinWindowBits || window > MaxWindowBits || window > t.conn.windowBits {
		return ReasonWindow
	}
	if t.fragments > 0 && window != t.windowBits {
		return ReasonWindow
	}
	if t.fragments >= g.limits.FragmentLimit {
		return ReasonFragments
	}
	if frame.DictionaryGeneration != 0 {
		if !t.conn.contextTakeover || frame.DictionaryGeneration != t.conn.generation {
			return ReasonStaleContext
		}
	}
	if t.conn.budgetUsed+t.accepted+frame.Decompressed > g.limits.BudgetLimit {
		return ReasonBudget
	}
	if t.decompressed+frame.Decompressed > g.limits.DecompressedLimit {
		return ReasonDecompressed
	}
	if frame.Decompressed > int64(g.limits.RatioLimit)*frame.Compressed {
		return ReasonRatio
	}
	if window < t.windowBits {
		t.windowBits = window
	}
	return ReasonNone
}

func ratioOf(compressed, decompressed int64) int {
	if compressed <= 0 {
		return 0
	}
	return int(decompressed / compressed)
}

func (t *MessageTxn) result(reason RejectReason) FragmentResult {
	return FragmentResult{
		Accepted:          reason == ReasonNone,
		Reason:            reason,
		Fragments:         t.fragments,
		CompressedBytes:   t.compressed,
		DecompressedBytes: t.decompressed,
		Ratio:             ratioOf(t.compressed, t.decompressed),
	}
}

// Finish closes the message and returns its final verdict. A message without
// fragments is rejected as malformed.
func (t *MessageTxn) Finish() (MessageVerdict, error) {
	g := t.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	if t.closed || t.conn.inflight != t {
		return MessageVerdict{}, gateError(CodeMessageClosed, "transaction is no longer open")
	}
	t.closed = true

	reason := t.reason
	allowed := false
	if t.poisoned {
		reason = t.reason
	} else if t.fragments == 0 {
		reason = ReasonMalformed
	} else {
		allowed = true
		reason = ReasonNone
	}

	conn := t.conn
	if allowed {
		conn.compressedBytes += conn.pendingCompressed
		conn.decompressedBytes += conn.pendingDecompressed
		conn.budgetUsed += conn.pendingDecompressed
		g.stats.BytesCompressed += uint64(t.compressed)
		g.stats.BytesDecompressed += uint64(t.decompressed)
		g.stats.MessagesAllowed++
	} else {
		g.stats.MessagesRejected++
	}
	conn.pendingCompressed = 0
	conn.pendingDecompressed = 0
	g.closeTxn(t, allowed)

	return MessageVerdict{
		Allowed:           allowed,
		Reason:            reason,
		CompressedBytes:   t.compressed,
		DecompressedBytes: t.decompressed,
		Ratio:             ratioOf(t.compressed, t.decompressed),
		Fragments:         t.fragments,
		Latency:           time.Since(t.start),
	}, nil
}

// Abort closes the message without admitting it.
func (t *MessageTxn) Abort() error {
	g := t.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	if t.closed || t.conn.inflight != t {
		return gateError(CodeMessageClosed, "transaction is no longer open")
	}
	t.closed = true
	t.poisoned = true
	t.reason = ReasonClosed
	t.conn.pendingCompressed = 0
	t.conn.pendingDecompressed = 0
	g.closeTxn(t, false)
	return nil
}

// Stats returns a counter view. It is a pure getter.
func (g *DeflateBombGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Limits returns the active envelope. It is a pure getter.
func (g *DeflateBombGate) Limits() GateLimits {
	return g.limits
}

// ActiveConnections returns the number of admitted connections. It is a pure getter.
func (g *DeflateBombGate) ActiveConnections() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active
}

// IssuedLeases returns the number of leases issued so far. It is a pure getter.
func (g *DeflateBombGate) IssuedLeases() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.issued
}

// writeChecksum folds one integer-like value into the running hash.
func writeChecksum(h hash.Hash, values ...any) {
	var buf [8]byte
	for _, v := range values {
		switch x := v.(type) {
		case uint64:
			for i := 0; i < 8; i++ {
				buf[i] = byte(x >> (uint(i) * 8))
			}
		case int64:
			u := uint64(x)
			for i := 0; i < 8; i++ {
				buf[i] = byte(u >> (uint(i) * 8))
			}
		case int:
			u := uint64(x)
			for i := 0; i < 8; i++ {
				buf[i] = byte(u >> (uint(i) * 8))
			}
		case bool:
			if x {
				buf[0] = 1
			} else {
				buf[0] = 0
			}
		case string:
			h.Write([]byte(x))
			continue
		}
		h.Write(buf[:])
	}
}

// ChecksumOf recomputes the content checksum of the snapshot. Snapshot fills
// Checksum with this value and Restore requires the two to match, so callers
// can round-trip a deliberately edited snapshot through the same validation
// path as a genuine one.
func (s GateSnapshot) ChecksumOf() uint64 {
	h := fnv.New64a()
	writeChecksum(h,
		s.Generation,
		s.ActiveConnections,
		s.IssuedLeases,
		s.WindowBits,
		s.InflightMessages,
		s.Counters.Admitted,
		s.Counters.Released,
		s.Counters.MessagesAllowed,
		s.Counters.MessagesRejected,
		s.Counters.Fragments,
		s.Counters.BytesCompressed,
		s.Counters.BytesDecompressed,
		s.Counters.ContextReuses,
		s.Counters.ContextResets,
		s.Counters.Snapshots,
		s.Counters.Restores,
		s.Counters.Rollbacks,
		s.Counters.InflightMessages,
	)
	ids := make([]string, 0, len(s.Connections))
	for _, c := range s.Connections {
		ids = append(ids, c.ID)
	}
	sort.Strings(ids)
	order := make(map[string]int, len(s.Connections))
	for i, c := range s.Connections {
		order[c.ID] = i
	}
	for _, id := range ids {
		c := s.Connections[order[id]]
		writeChecksum(h,
			c.ID,
			c.Generation,
			c.OutboundGeneration,
			c.WindowBits,
			c.ContextTakeover,
			c.CompressedBytes,
			c.DecompressedBytes,
			c.BudgetUsed,
			c.Inflight,
		)
	}
	return h.Sum64()
}

// Snapshot captures a consistent image of the gate.
func (g *DeflateBombGate) Snapshot() (GateSnapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	conns := make([]ConnectionState, 0, len(g.conns))
	ids := make([]string, 0, len(g.conns))
	for id := range g.conns {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	inflight := 0
	for _, id := range ids {
		c := g.conns[id]
		if c.inflight != nil {
			inflight++
		}
		conns = append(conns, ConnectionState{
			ID:                 c.id,
			Generation:         c.generation,
			OutboundGeneration: c.outboundGeneration,
			WindowBits:         c.windowBits,
			ContextTakeover:    c.contextTakeover,
			CompressedBytes:    c.compressedBytes + c.pendingCompressed,
			DecompressedBytes:  c.decompressedBytes + c.pendingDecompressed,
			BudgetUsed:         c.budgetUsed + c.pendingDecompressed,
			Inflight:           c.inflight != nil,
		})
	}
	g.stats.Snapshots++
	snap := GateSnapshot{
		Generation:        g.serialNext,
		ActiveConnections: g.active,
		IssuedLeases:      g.issued,
		WindowBits:        g.limits.WindowBits,
		InflightMessages:  inflight,
		Counters:          g.stats,
		Connections:       conns,
	}
	snap.Checksum = snap.ChecksumOf()
	return snap, nil
}

// Restore validates snap and installs it atomically. Every invariant is
// checked against a freshly built state; the live state is replaced only
// after the whole snapshot has been proven consistent.
func (g *DeflateBombGate) Restore(snap GateSnapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	fail := func(detail string) error {
		g.stats.Rollbacks++
		return gateError(CodeCorruptSnapshot, detail)
	}
	if snap.Checksum != snap.ChecksumOf() {
		return fail("content checksum mismatch")
	}
	if snap.ActiveConnections < 0 || snap.IssuedLeases < uint64(snap.ActiveConnections) {
		return fail("connection header inconsistent")
	}
	if snap.WindowBits < MinWindowBits || snap.WindowBits > MaxWindowBits || snap.WindowBits != g.limits.WindowBits {
		return fail("snapshot window outside envelope")
	}
	if snap.InflightMessages < 0 || snap.InflightMessages > snap.ActiveConnections ||
		snap.Counters.InflightMessages != snap.InflightMessages {
		return fail("inflight counters inconsistent")
	}
	if len(snap.Connections) != snap.ActiveConnections {
		return fail("connection list length does not match header")
	}

	seen := make(map[string]struct{}, len(snap.Connections))
	built := make(map[string]*connState, len(snap.Connections))
	flagged := 0
	for _, c := range snap.Connections {
		if c.ID == "" {
			return fail("empty connection id")
		}
		if _, dup := seen[c.ID]; dup {
			return fail("duplicate connection id")
		}
		seen[c.ID] = struct{}{}
		if c.Generation == 0 || c.OutboundGeneration == 0 {
			return fail("context generation must be positive")
		}
		if c.WindowBits < MinWindowBits || c.WindowBits > MaxWindowBits || c.WindowBits > snap.WindowBits {
			return fail("connection window outside envelope")
		}
		if c.CompressedBytes < 0 || c.DecompressedBytes < 0 || c.BudgetUsed < 0 {
			return fail("negative accounting")
		}
		if c.BudgetUsed > g.limits.BudgetLimit {
			return fail("connection budget over limit")
		}
		if c.Inflight {
			flagged++
		}
		built[c.ID] = &connState{
			id:                 c.ID,
			generation:         c.Generation,
			outboundGeneration: c.OutboundGeneration,
			windowBits:         c.WindowBits,
			contextTakeover:    c.ContextTakeover,
		}
		if c.Inflight {
			built[c.ID].pendingCompressed = c.CompressedBytes
			built[c.ID].pendingDecompressed = c.DecompressedBytes
			built[c.ID].budgetUsed = c.BudgetUsed - c.DecompressedBytes
		} else {
			built[c.ID].compressedBytes = c.CompressedBytes
			built[c.ID].decompressedBytes = c.DecompressedBytes
			built[c.ID].budgetUsed = c.BudgetUsed
		}
	}
	if flagged != snap.InflightMessages {
		return fail("inflight connection flags do not match header")
	}

	serialCursor := snap.IssuedLeases
	if serialCursor < g.serialNext {
		serialCursor = g.serialNext
	}
	serialCursor++
	for _, c := range built {
		c.serial = serialCursor
		serialCursor++
		isInflight := false
		for _, cs := range snap.Connections {
			if cs.ID == c.id && cs.Inflight {
				isInflight = true
			}
		}
		if isInflight {
			placeholder := &MessageTxn{gate: g, conn: c}
			c.inflight = placeholder
		}
	}

	g.conns = built
	g.active = snap.ActiveConnections
	g.issued = snap.IssuedLeases
	g.serialNext = serialCursor
	g.stats = snap.Counters
	g.stats.Restores++
	return nil
}
