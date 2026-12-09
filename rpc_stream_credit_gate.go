// Package task implements an application-level RPC stream credit and
// in-flight message gate.
package task

import (
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported while validating gate configuration, registering
// connections, opening and fencing streams, admitting messages into the
// in-flight table, returning credit on acknowledgement, resetting streams and
// restoring snapshots.
var (
	ErrBadConfig           = errors.New("rpc stream credit gate: invalid configuration")
	ErrBlankConn           = errors.New("rpc stream credit gate: blank connection identifier")
	ErrConnExists          = errors.New("rpc stream credit gate: connection already registered")
	ErrConnNotFound        = errors.New("rpc stream credit gate: connection not registered")
	ErrConnLimit           = errors.New("rpc stream credit gate: connection limit reached")
	ErrBadStreamID         = errors.New("rpc stream credit gate: invalid stream identifier")
	ErrUnknownStream       = errors.New("rpc stream credit gate: stream not found")
	ErrStreamExists        = errors.New("rpc stream credit gate: stream is already open")
	ErrStreamLimit         = errors.New("rpc stream credit gate: per-connection stream limit reached")
	ErrStreamTableFull     = errors.New("rpc stream credit gate: stream table is full")
	ErrStreamReset         = errors.New("rpc stream credit gate: stream was reset")
	ErrStreamClosed        = errors.New("rpc stream credit gate: stream is closed")
	ErrStaleEpoch          = errors.New("rpc stream credit gate: stale gate epoch")
	ErrGenerationMismatch  = errors.New("rpc stream credit gate: stale stream generation")
	ErrBadHandle           = errors.New("rpc stream credit gate: invalid stream handle")
	ErrBadCredit           = errors.New("rpc stream credit gate: invalid credit amount")
	ErrCreditOverflow      = errors.New("rpc stream credit gate: credit exceeds the configured ceiling")
	ErrCreditExhausted     = errors.New("rpc stream credit gate: stream credit exhausted")
	ErrConnCreditExhausted = errors.New("rpc stream credit gate: connection credit exhausted")
	ErrInFlightLimit       = errors.New("rpc stream credit gate: per-stream in-flight limit reached")
	ErrConnInFlightLimit   = errors.New("rpc stream credit gate: connection in-flight limit reached")
	ErrInFlightPending     = errors.New("rpc stream credit gate: in-flight messages still pending")
	ErrDuplicateAck        = errors.New("rpc stream credit gate: message already acknowledged")
	ErrMessageStale        = errors.New("rpc stream credit gate: message was discarded by a stream reset")
	ErrUnknownMessage      = errors.New("rpc stream credit gate: unknown message sequence")
	ErrBadSnapshot         = errors.New("rpc stream credit gate: snapshot rejected")
)

const (
	MaxStreamTableSize = 4096
	MaxConnectionCount = 256
	SnapshotVersion    = 1
)

// Config carries the two credit windows, the two in-flight budgets, the
// per-connection stream limit, the stream table bound and the connection
// bound. Every field is mandatory and must be positive.
type Config struct {
	InitialStreamCredit  int
	MaxStreamCredit      int
	InitialConnCredit    int
	MaxConnCredit        int
	MaxInFlightPerStream int
	MaxInFlightPerConn   int
	MaxStreamsPerConn    int
	MaxStreamTable       int
	MaxConnections       int
}

// StreamHandle is the opaque capability a caller presents when it mutates or
// submits on a stream.
type StreamHandle uint64

// StreamRef identifies one stream lifecycle.
type StreamRef struct {
	Conn       string
	StreamID   uint32
	Handle     StreamHandle
	Generation uint32
	Epoch      uint64
}

// MessageTicket is the receipt for one admitted message.
type MessageTicket struct {
	Conn     string
	StreamID uint32
	Seq      uint64
}

// StreamState is a copy of one stream record.
type StreamState struct {
	Conn        string
	StreamID    uint32
	Handle      StreamHandle
	Generation  uint32
	Epoch       uint64
	Credit      int
	MaxCredit   int
	InFlight    int
	MaxInFlight int
	NextSeq     uint64
	Acked       int
	Discarded   int
	Reset       bool
	Closed      bool
	ResetCode   uint32
}

// ConnState is a copy of one connection record.
type ConnState struct {
	Conn        string
	Active      bool
	Credit      int
	MaxCredit   int
	InFlight    int
	MaxInFlight int
	Streams     int
	MaxStreams  int
}

// TicketBatch is the result of an all-or-nothing batch admission.
type TicketBatch struct {
	Tickets        []MessageTicket
	StreamCredit   int
	ConnCredit     int
	StreamInFlight int
	ConnInFlight   int
}

// AckResult reports the windows and in-flight counters after one acknowledgement.
type AckResult struct {
	Conn           string
	StreamID       uint32
	Seq            uint64
	StreamCredit   int
	ConnCredit     int
	StreamInFlight int
	ConnInFlight   int
}

// GateStats is the cumulative accounting of one gate.
type GateStats struct {
	ActiveConnections int
	TableStreams      int
	ActiveStreams     int
	InFlight          int
	StreamsOpened     uint64
	StreamsReset      uint64
	StreamsClosed     uint64
	MessagesSent      uint64
	MessagesAcked     uint64
	DuplicateAcks     uint64
	StaleAcks         uint64
	RejectedSends     uint64
	RejectedOpens     uint64
}

// ConnSnapshot is the portable form of one connection record.
type ConnSnapshot struct {
	Conn   string
	Credit int
}

// StreamSnapshot is the portable form of one stream record.
type StreamSnapshot struct {
	Conn       string
	StreamID   uint32
	Handle     StreamHandle
	Generation uint32
	Credit     int
	NextSeq    uint64
	Reset      bool
	Closed     bool
	ResetCode  uint32
	InFlight   []uint64
	Acked      []uint64
	Discarded  []uint64
}

// GateSnapshot is a complete, self-contained copy of a gate.
type GateSnapshot struct {
	Version     uint64
	Config      Config
	Epoch       uint64
	NextHandle  StreamHandle
	Connections []ConnSnapshot
	Streams     []StreamSnapshot
	Stats       GateStats
}

type streamKey struct {
	conn     string
	streamID uint32
}

type connectionRecord struct {
	id       string
	credit   int
	inFlight int
	streams  map[uint32]*streamRecord
}

type streamRecord struct {
	connID        string
	id            uint32
	handle        StreamHandle
	generation    uint32
	epoch         uint64
	credit        int
	nextSeq       uint64
	inFlight      map[uint64]struct{}
	acked         map[uint64]struct{}
	discarded     map[uint64]struct{}
	inFlightCount int
	reset         bool
	closed        bool
	resetCode     uint32
}

// RpcStreamCreditGate owns the connection and stream tables and all ledgers.
// One mutex serializes every transition so concurrent callers observe complete
// all-or-nothing state changes.
type RpcStreamCreditGate struct {
	mu          sync.Mutex
	cfg         Config
	epoch       uint64
	nextHandle  StreamHandle
	connections map[string]*connectionRecord
	stats       GateStats
}

// NewRpcStreamCreditGate builds an empty gate. Configuration is validated on
// the first mutating call.
func NewRpcStreamCreditGate(cfg Config) *RpcStreamCreditGate {
	return &RpcStreamCreditGate{
		cfg:         cfg,
		epoch:       1,
		nextHandle:  1,
		connections: make(map[string]*connectionRecord),
	}
}

// Config returns the effective gate configuration.
func (g *RpcStreamCreditGate) Config() Config {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

func validateConfig(cfg Config) error {
	if cfg.InitialStreamCredit <= 0 ||
		cfg.MaxStreamCredit <= 0 ||
		cfg.InitialConnCredit <= 0 ||
		cfg.MaxConnCredit <= 0 ||
		cfg.MaxInFlightPerStream <= 0 ||
		cfg.MaxInFlightPerConn <= 0 ||
		cfg.MaxStreamsPerConn <= 0 ||
		cfg.MaxStreamTable <= 0 ||
		cfg.MaxConnections <= 0 {
		return ErrBadConfig
	}
	if cfg.InitialStreamCredit > cfg.MaxStreamCredit ||
		cfg.InitialConnCredit > cfg.MaxConnCredit {
		return ErrBadConfig
	}
	if cfg.MaxStreamTable > MaxStreamTableSize ||
		cfg.MaxStreamsPerConn > cfg.MaxStreamTable ||
		cfg.MaxConnections > MaxConnectionCount {
		return ErrBadConfig
	}
	return nil
}

func isBlankConnection(connID string) bool {
	return strings.TrimSpace(connID) == ""
}

func (c *connectionRecord) activeStreamCount() int {
	count := 0
	for _, stream := range c.streams {
		if !stream.reset && !stream.closed {
			count++
		}
	}
	return count
}

func (g *RpcStreamCreditGate) tableStreamCountLocked() int {
	count := 0
	for _, connection := range g.connections {
		count += len(connection.streams)
	}
	return count
}

func (g *RpcStreamCreditGate) statsSnapshotLocked() GateStats {
	stats := g.stats
	activeConnections := len(g.connections)
	tableStreams := 0
	activeStreams := 0
	inFlight := 0
	for _, connection := range g.connections {
		tableStreams += len(connection.streams)
		activeStreams += connection.activeStreamCount()
		for _, stream := range connection.streams {
			inFlight += stream.inFlightCount
		}
	}
	stats.ActiveConnections = activeConnections
	stats.TableStreams = tableStreams
	stats.ActiveStreams = activeStreams
	stats.InFlight = inFlight
	return stats
}

func streamStateOf(stream *streamRecord, cfg Config) StreamState {
	return StreamState{
		Conn:        stream.connID,
		StreamID:    stream.id,
		Handle:      stream.handle,
		Generation:  stream.generation,
		Epoch:       stream.epoch,
		Credit:      stream.credit,
		MaxCredit:   cfg.MaxStreamCredit,
		InFlight:    stream.inFlightCount,
		MaxInFlight: cfg.MaxInFlightPerStream,
		NextSeq:     stream.nextSeq,
		Acked:       len(stream.acked),
		Discarded:   len(stream.discarded),
		Reset:       stream.reset,
		Closed:      stream.closed,
		ResetCode:   stream.resetCode,
	}
}

func connStateOf(connection *connectionRecord, cfg Config) ConnState {
	return ConnState{
		Conn:        connection.id,
		Active:      true,
		Credit:      connection.credit,
		MaxCredit:   cfg.MaxConnCredit,
		InFlight:    connection.inFlight,
		MaxInFlight: cfg.MaxInFlightPerConn,
		Streams:     connection.activeStreamCount(),
		MaxStreams:  cfg.MaxStreamsPerConn,
	}
}

func referenceOf(stream *streamRecord) StreamRef {
	return StreamRef{
		Conn:       stream.connID,
		StreamID:   stream.id,
		Handle:     stream.handle,
		Generation: stream.generation,
		Epoch:      stream.epoch,
	}
}

func (g *RpcStreamCreditGate) allocateHandleLocked() StreamHandle {
	handle := g.nextHandle
	g.nextHandle++
	return handle
}

// resolveReference identifies the record and applies the epoch boundary before
// terminal-state precedence. While a reset or close tombstone is still the
// live record, a reference carrying the previous lifecycle is reported with
// the terminal failure; after reopening, generation and handle fencing take
// precedence.
func (g *RpcStreamCreditGate) resolveReferenceLocked(ref StreamRef) (*connectionRecord, *streamRecord, error) {
	if isBlankConnection(ref.Conn) {
		return nil, nil, ErrBlankConn
	}
	connection := g.connections[ref.Conn]
	if connection == nil {
		return nil, nil, ErrConnNotFound
	}
	stream := connection.streams[ref.StreamID]
	if stream == nil {
		return nil, nil, ErrUnknownStream
	}
	if ref.Epoch != g.epoch {
		return connection, stream, ErrStaleEpoch
	}
	if stream.reset {
		return connection, stream, ErrStreamReset
	}
	if stream.closed {
		return connection, stream, ErrStreamClosed
	}
	if ref.Generation != stream.generation {
		return connection, stream, ErrGenerationMismatch
	}
	if ref.Handle != stream.handle {
		return connection, stream, ErrBadHandle
	}
	return connection, stream, nil
}

func admissionErrorLocked(cfg Config, stream *streamRecord, connection *connectionRecord, count int) error {
	if stream.credit < count {
		return ErrCreditExhausted
	}
	if connection.credit < count {
		return ErrConnCreditExhausted
	}
	if stream.inFlightCount > cfg.MaxInFlightPerStream ||
		count > cfg.MaxInFlightPerStream-stream.inFlightCount {
		return ErrInFlightLimit
	}
	if connection.inFlight > cfg.MaxInFlightPerConn ||
		count > cfg.MaxInFlightPerConn-connection.inFlight {
		return ErrConnInFlightLimit
	}
	return nil
}

func commitAdmissionLocked(stream *streamRecord, connection *connectionRecord, count int) []MessageTicket {
	tickets := make([]MessageTicket, 0, count)
	firstSeq := stream.nextSeq
	for offset := 0; offset < count; offset++ {
		seq := firstSeq + uint64(offset)
		stream.inFlight[seq] = struct{}{}
		tickets = append(tickets, MessageTicket{
			Conn:     stream.connID,
			StreamID: stream.id,
			Seq:      seq,
		})
	}
	stream.nextSeq = firstSeq + uint64(count)
	stream.credit -= count
	connection.credit -= count
	stream.inFlightCount += count
	connection.inFlight += count
	return tickets
}

func sortedSequenceSet(values map[uint64]struct{}) []uint64 {
	if len(values) == 0 {
		return nil
	}
	result := make([]uint64, 0, len(values))
	for seq := range values {
		result = append(result, seq)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

// Connect registers one connection with the initial connection credit window.
func (g *RpcStreamCreditGate) Connect(connID string) (ConnState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return ConnState{}, err
	}
	if isBlankConnection(connID) {
		return ConnState{}, ErrBlankConn
	}
	if _, exists := g.connections[connID]; exists {
		return ConnState{}, ErrConnExists
	}
	if len(g.connections) >= g.cfg.MaxConnections {
		return ConnState{}, ErrConnLimit
	}
	connection := &connectionRecord{
		id:      connID,
		credit:  g.cfg.InitialConnCredit,
		streams: make(map[uint32]*streamRecord),
	}
	g.connections[connID] = connection
	return connStateOf(connection, g.cfg), nil
}

// Disconnect removes one connection and every stream record it owns.
func (g *RpcStreamCreditGate) Disconnect(connID string) (ConnState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return ConnState{}, err
	}
	if isBlankConnection(connID) {
		return ConnState{}, ErrBlankConn
	}
	connection := g.connections[connID]
	if connection == nil {
		return ConnState{}, ErrConnNotFound
	}
	pending := 0
	for _, stream := range connection.streams {
		pending += stream.inFlightCount
	}
	if pending != 0 || connection.inFlight != pending {
		return connStateOf(connection, g.cfg), ErrInFlightPending
	}
	delete(g.connections, connID)
	return ConnState{Conn: connID, Active: false}, nil
}

// OpenStream opens or reopens one stream on a registered connection.
func (g *RpcStreamCreditGate) OpenStream(connID string, streamID uint32) (StreamRef, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return StreamRef{}, err
	}
	if isBlankConnection(connID) {
		g.stats.RejectedOpens++
		return StreamRef{}, ErrBlankConn
	}
	if streamID == 0 {
		g.stats.RejectedOpens++
		return StreamRef{}, ErrBadStreamID
	}
	connection := g.connections[connID]
	if connection == nil {
		g.stats.RejectedOpens++
		return StreamRef{}, ErrConnNotFound
	}
	if existing := connection.streams[streamID]; existing != nil {
		if !existing.reset && !existing.closed {
			g.stats.RejectedOpens++
			return StreamRef{}, ErrStreamExists
		}
		if connection.activeStreamCount() >= g.cfg.MaxStreamsPerConn {
			g.stats.RejectedOpens++
			return StreamRef{}, ErrStreamLimit
		}
		existing.credit = g.cfg.InitialStreamCredit
		existing.reset = false
		existing.closed = false
		existing.resetCode = 0
		existing.epoch = g.epoch
		existing.handle = g.allocateHandleLocked()
		g.stats.StreamsOpened++
		return referenceOf(existing), nil
	}
	if connection.activeStreamCount() >= g.cfg.MaxStreamsPerConn {
		g.stats.RejectedOpens++
		return StreamRef{}, ErrStreamLimit
	}
	if g.tableStreamCountLocked() >= g.cfg.MaxStreamTable {
		g.stats.RejectedOpens++
		return StreamRef{}, ErrStreamTableFull
	}
	stream := &streamRecord{
		connID:     connID,
		id:         streamID,
		handle:     g.allocateHandleLocked(),
		generation: 1,
		epoch:      g.epoch,
		credit:     g.cfg.InitialStreamCredit,
		nextSeq:    1,
		inFlight:   make(map[uint64]struct{}),
		acked:      make(map[uint64]struct{}),
		discarded:  make(map[uint64]struct{}),
	}
	connection.streams[streamID] = stream
	g.stats.StreamsOpened++
	return referenceOf(stream), nil
}

// Send admits exactly one message atomically against all four budgets.
func (g *RpcStreamCreditGate) Send(ref StreamRef) (MessageTicket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return MessageTicket{}, err
	}
	connection, stream, err := g.resolveReferenceLocked(ref)
	if err != nil {
		g.stats.RejectedSends++
		return MessageTicket{}, err
	}
	if err := admissionErrorLocked(g.cfg, stream, connection, 1); err != nil {
		g.stats.RejectedSends++
		return MessageTicket{}, err
	}
	tickets := commitAdmissionLocked(stream, connection, 1)
	g.stats.MessagesSent++
	return tickets[0], nil
}

// SendBatch admits count consecutive messages in one all-or-nothing step.
func (g *RpcStreamCreditGate) SendBatch(ref StreamRef, count int) (TicketBatch, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return TicketBatch{}, err
	}
	if count <= 0 {
		g.stats.RejectedSends++
		return TicketBatch{}, ErrBadCredit
	}
	connection, stream, err := g.resolveReferenceLocked(ref)
	if err != nil {
		g.stats.RejectedSends++
		return TicketBatch{}, err
	}
	if err := admissionErrorLocked(g.cfg, stream, connection, count); err != nil {
		g.stats.RejectedSends++
		return TicketBatch{}, err
	}
	tickets := commitAdmissionLocked(stream, connection, count)
	g.stats.MessagesSent += uint64(count)
	return TicketBatch{
		Tickets:        tickets,
		StreamCredit:   stream.credit,
		ConnCredit:     connection.credit,
		StreamInFlight: stream.inFlightCount,
		ConnInFlight:   connection.inFlight,
	}, nil
}

// Ack returns credit for one admitted message exactly once.
func (g *RpcStreamCreditGate) Ack(ticket MessageTicket) (AckResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return AckResult{}, err
	}
	if isBlankConnection(ticket.Conn) {
		return AckResult{}, ErrBlankConn
	}
	connection := g.connections[ticket.Conn]
	if connection == nil {
		return AckResult{}, ErrConnNotFound
	}
	stream := connection.streams[ticket.StreamID]
	if stream == nil {
		return AckResult{}, ErrUnknownStream
	}
	if stream.reset {
		return AckResult{}, ErrStreamReset
	}
	if stream.closed {
		return AckResult{}, ErrStreamClosed
	}
	seq := ticket.Seq
	if seq == 0 {
		return AckResult{}, ErrUnknownMessage
	}
	if _, acknowledged := stream.acked[seq]; acknowledged {
		g.stats.DuplicateAcks++
		return AckResult{}, ErrDuplicateAck
	}
	if _, discarded := stream.discarded[seq]; discarded {
		g.stats.StaleAcks++
		return AckResult{}, ErrMessageStale
	}
	if _, inFlight := stream.inFlight[seq]; !inFlight {
		return AckResult{}, ErrUnknownMessage
	}
	delete(stream.inFlight, seq)
	stream.acked[seq] = struct{}{}
	stream.inFlightCount--
	connection.inFlight--
	stream.credit++
	connection.credit++
	g.stats.MessagesAcked++
	return AckResult{
		Conn:           stream.connID,
		StreamID:       stream.id,
		Seq:            seq,
		StreamCredit:   stream.credit,
		ConnCredit:     connection.credit,
		StreamInFlight: stream.inFlightCount,
		ConnInFlight:   connection.inFlight,
	}, nil
}

// GrantStreamCredit adds credits to a fenced stream window.
func (g *RpcStreamCreditGate) GrantStreamCredit(ref StreamRef, credits int) (StreamState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return StreamState{}, err
	}
	_, stream, err := g.resolveReferenceLocked(ref)
	if err != nil {
		return StreamState{}, err
	}
	if credits <= 0 {
		return StreamState{}, ErrBadCredit
	}
	if stream.credit > g.cfg.MaxStreamCredit-credits {
		return StreamState{}, ErrCreditOverflow
	}
	stream.credit += credits
	return streamStateOf(stream, g.cfg), nil
}

// GrantConnCredit adds credits to a connection window.
func (g *RpcStreamCreditGate) GrantConnCredit(connID string, credits int) (ConnState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return ConnState{}, err
	}
	if isBlankConnection(connID) {
		return ConnState{}, ErrBlankConn
	}
	connection := g.connections[connID]
	if connection == nil {
		return ConnState{}, ErrConnNotFound
	}
	if credits <= 0 {
		return ConnState{}, ErrBadCredit
	}
	if connection.credit > g.cfg.MaxConnCredit-credits {
		return ConnState{}, ErrCreditOverflow
	}
	connection.credit += credits
	return connStateOf(connection, g.cfg), nil
}

// ResetStream discards all in-flight sequences without returning their credit.
func (g *RpcStreamCreditGate) ResetStream(ref StreamRef, code uint32) (StreamState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return StreamState{}, err
	}
	connection, stream, err := g.resolveReferenceLocked(ref)
	if err != nil {
		return StreamState{}, err
	}
	for seq := range stream.inFlight {
		stream.discarded[seq] = struct{}{}
		delete(stream.inFlight, seq)
	}
	connection.inFlight -= stream.inFlightCount
	stream.inFlightCount = 0
	stream.reset = true
	stream.closed = true
	stream.resetCode = code
	stream.generation++
	stream.handle = g.allocateHandleLocked()
	g.stats.StreamsReset++
	return streamStateOf(stream, g.cfg), nil
}

// CloseStream terminates a stream after all messages have been acknowledged.
func (g *RpcStreamCreditGate) CloseStream(ref StreamRef) (StreamState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return StreamState{}, err
	}
	_, stream, err := g.resolveReferenceLocked(ref)
	if err != nil {
		return StreamState{}, err
	}
	if stream.inFlightCount != 0 {
		return streamStateOf(stream, g.cfg), ErrInFlightPending
	}
	stream.closed = true
	stream.reset = false
	stream.generation++
	stream.handle = g.allocateHandleLocked()
	g.stats.StreamsClosed++
	return streamStateOf(stream, g.cfg), nil
}

// StreamStateOf returns a copy of one stream record.
func (g *RpcStreamCreditGate) StreamStateOf(connID string, streamID uint32) (StreamState, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	connection := g.connections[connID]
	if connection == nil {
		return StreamState{}, false
	}
	stream := connection.streams[streamID]
	if stream == nil {
		return StreamState{}, false
	}
	return streamStateOf(stream, g.cfg), true
}

// ConnStateOf returns a copy of one connection record.
func (g *RpcStreamCreditGate) ConnStateOf(connID string) (ConnState, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	connection := g.connections[connID]
	if connection == nil {
		return ConnState{}, false
	}
	return connStateOf(connection, g.cfg), true
}

// Stats returns a consistent copy of cumulative and current accounting.
func (g *RpcStreamCreditGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsSnapshotLocked()
}

func sortedConnectionIDs(connections map[string]*connectionRecord) []string {
	ids := make([]string, 0, len(connections))
	for id := range connections {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Snapshot captures the whole gate in deterministic order.
func (g *RpcStreamCreditGate) Snapshot() (GateSnapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return GateSnapshot{}, err
	}
	connections := make([]ConnSnapshot, 0, len(g.connections))
	for _, connID := range sortedConnectionIDs(g.connections) {
		connection := g.connections[connID]
		connections = append(connections, ConnSnapshot{Conn: connID, Credit: connection.credit})
	}
	keys := make([]streamKey, 0)
	for connID, connection := range g.connections {
		for streamID := range connection.streams {
			keys = append(keys, streamKey{conn: connID, streamID: streamID})
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].conn != keys[j].conn {
			return keys[i].conn < keys[j].conn
		}
		return keys[i].streamID < keys[j].streamID
	})
	streams := make([]StreamSnapshot, 0, len(keys))
	for _, key := range keys {
		stream := g.connections[key.conn].streams[key.streamID]
		streams = append(streams, StreamSnapshot{
			Conn:       stream.connID,
			StreamID:   stream.id,
			Handle:     stream.handle,
			Generation: stream.generation,
			Credit:     stream.credit,
			NextSeq:    stream.nextSeq,
			Reset:      stream.reset,
			Closed:     stream.closed,
			ResetCode:  stream.resetCode,
			InFlight:   sortedSequenceSet(stream.inFlight),
			Acked:      sortedSequenceSet(stream.acked),
			Discarded:  sortedSequenceSet(stream.discarded),
		})
	}
	return GateSnapshot{
		Version:     SnapshotVersion,
		Config:      g.cfg,
		Epoch:       g.epoch,
		NextHandle:  g.nextHandle,
		Connections: connections,
		Streams:     streams,
		Stats:       g.statsSnapshotLocked(),
	}, nil
}

func parseSnapshotSequenceSet(values []uint64, nextSeq uint64) (map[uint64]struct{}, error) {
	set := make(map[uint64]struct{}, len(values))
	previous := uint64(0)
	for index, seq := range values {
		if seq == 0 || seq >= nextSeq {
			return nil, ErrBadSnapshot
		}
		if index > 0 && seq <= previous {
			return nil, ErrBadSnapshot
		}
		previous = seq
		set[seq] = struct{}{}
	}
	return set, nil
}

func sequenceSetsOverlap(first, second map[uint64]struct{}) bool {
	if len(first) > len(second) {
		first, second = second, first
	}
	for seq := range first {
		if _, exists := second[seq]; exists {
			return true
		}
	}
	return false
}

// buildRestoredGate validates a snapshot completely and constructs replacement
// records without touching the live gate.
func buildRestoredGate(snapshot GateSnapshot) (map[string]*connectionRecord, GateStats, uint64, StreamHandle, error) {
	if snapshot.Version != SnapshotVersion {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}
	cfg := snapshot.Config
	if validateConfig(cfg) != nil {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}
	if snapshot.Epoch == 0 || snapshot.Epoch == ^uint64(0) {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}
	newEpoch := snapshot.Epoch + 1
	if snapshot.NextHandle == 0 {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}
	if uint64(snapshot.NextHandle)+uint64(len(snapshot.Streams)) > uint64(^StreamHandle(0)) {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}
	if len(snapshot.Connections) > cfg.MaxConnections || len(snapshot.Streams) > cfg.MaxStreamTable {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}

	connections := make(map[string]*connectionRecord, len(snapshot.Connections))
	for _, connSnapshot := range snapshot.Connections {
		if isBlankConnection(connSnapshot.Conn) ||
			connSnapshot.Credit < 0 ||
			connSnapshot.Credit > cfg.MaxConnCredit {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		if _, exists := connections[connSnapshot.Conn]; exists {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		connections[connSnapshot.Conn] = &connectionRecord{
			id:      connSnapshot.Conn,
			credit:  connSnapshot.Credit,
			streams: make(map[uint32]*streamRecord),
		}
	}

	seenStreams := make(map[streamKey]struct{}, len(snapshot.Streams))
	seenHandles := make(map[StreamHandle]struct{}, len(snapshot.Streams))
	activeByConnection := make(map[string]int)
	inFlightByConnection := make(map[string]int)
	activeStreams := 0
	totalInFlight := 0
	var maxOldHandle StreamHandle
	nextHandle := snapshot.NextHandle
	retainedMessages := uint64(0)
	retainedAcknowledged := uint64(0)

	for _, streamSnapshot := range snapshot.Streams {
		if isBlankConnection(streamSnapshot.Conn) ||
			streamSnapshot.StreamID == 0 ||
			streamSnapshot.Generation == 0 ||
			streamSnapshot.Handle == 0 ||
			streamSnapshot.NextSeq == 0 ||
			streamSnapshot.Credit < 0 ||
			streamSnapshot.Credit > cfg.MaxStreamCredit ||
			(streamSnapshot.Reset && !streamSnapshot.Closed) {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		key := streamKey{conn: streamSnapshot.Conn, streamID: streamSnapshot.StreamID}
		if _, exists := seenStreams[key]; exists {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		seenStreams[key] = struct{}{}
		connection := connections[streamSnapshot.Conn]
		if connection == nil {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		if _, exists := seenHandles[streamSnapshot.Handle]; exists {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		seenHandles[streamSnapshot.Handle] = struct{}{}
		if streamSnapshot.Handle > maxOldHandle {
			maxOldHandle = streamSnapshot.Handle
		}

		inFlightSet, err := parseSnapshotSequenceSet(streamSnapshot.InFlight, streamSnapshot.NextSeq)
		if err != nil {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		ackedSet, err := parseSnapshotSequenceSet(streamSnapshot.Acked, streamSnapshot.NextSeq)
		if err != nil {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		discardedSet, err := parseSnapshotSequenceSet(streamSnapshot.Discarded, streamSnapshot.NextSeq)
		if err != nil {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		if sequenceSetsOverlap(inFlightSet, ackedSet) ||
			sequenceSetsOverlap(inFlightSet, discardedSet) ||
			sequenceSetsOverlap(ackedSet, discardedSet) {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		accountedSequences := uint64(len(inFlightSet) + len(ackedSet) + len(discardedSet))
		if accountedSequences != streamSnapshot.NextSeq-1 {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		if len(inFlightSet) > cfg.MaxInFlightPerStream {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}

		active := !streamSnapshot.Reset && !streamSnapshot.Closed
		generation := streamSnapshot.Generation
		if active {
			if generation == ^uint32(0) {
				return nil, GateStats{}, 0, 0, ErrBadSnapshot
			}
			generation++
			activeStreams++
			activeByConnection[streamSnapshot.Conn]++
		}
		inFlightCount := len(inFlightSet)
		totalInFlight += inFlightCount
		inFlightByConnection[streamSnapshot.Conn] += inFlightCount
		if inFlightByConnection[streamSnapshot.Conn] > cfg.MaxInFlightPerConn {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		if activeByConnection[streamSnapshot.Conn] > cfg.MaxStreamsPerConn {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}

		retainedMessages += streamSnapshot.NextSeq - 1
		retainedAcknowledged += uint64(len(ackedSet))
		freshHandle := nextHandle
		nextHandle++
		connection.streams[streamSnapshot.StreamID] = &streamRecord{
			connID:        streamSnapshot.Conn,
			id:            streamSnapshot.StreamID,
			handle:        freshHandle,
			generation:    generation,
			epoch:         newEpoch,
			credit:        streamSnapshot.Credit,
			nextSeq:       streamSnapshot.NextSeq,
			inFlight:      inFlightSet,
			acked:         ackedSet,
			discarded:     discardedSet,
			inFlightCount: inFlightCount,
			reset:         streamSnapshot.Reset,
			closed:        streamSnapshot.Closed,
			resetCode:     streamSnapshot.ResetCode,
		}
	}

	if snapshot.NextHandle <= maxOldHandle {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}
	for _, count := range activeByConnection {
		if count > cfg.MaxStreamsPerConn {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
	}
	for connectionID, count := range inFlightByConnection {
		if count > cfg.MaxInFlightPerConn {
			return nil, GateStats{}, 0, 0, ErrBadSnapshot
		}
		connections[connectionID].inFlight = count
	}
	for _, connection := range connections {
		if connection.inFlight == 0 {
			connection.inFlight = inFlightByConnection[connection.id]
		}
	}

	stats := snapshot.Stats
	if stats.ActiveConnections != len(connections) ||
		stats.TableStreams != len(snapshot.Streams) ||
		stats.ActiveStreams != activeStreams ||
		stats.InFlight != totalInFlight ||
		stats.MessagesSent < retainedMessages ||
		stats.MessagesAcked < retainedAcknowledged ||
		stats.StreamsOpened < uint64(len(snapshot.Streams)) {
		return nil, GateStats{}, 0, 0, ErrBadSnapshot
	}
	return connections, stats, newEpoch, nextHandle, nil
}

// Restore validates the complete snapshot and atomically replaces the gate.
func (g *RpcStreamCreditGate) Restore(snapshot GateSnapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateConfig(g.cfg); err != nil {
		return err
	}
	connections, stats, _, _, err := buildRestoredGate(snapshot)
	if err != nil {
		return err
	}
	nextEpoch := g.epoch
	if snapshot.Epoch > nextEpoch {
		nextEpoch = snapshot.Epoch
	}
	if nextEpoch == ^uint64(0) {
		return ErrBadSnapshot
	}
	g.epoch = nextEpoch + 1
	for _, connection := range connections {
		for _, stream := range connection.streams {
			stream.epoch = g.epoch
			stream.handle = g.allocateHandleLocked()
		}
	}
	g.cfg = snapshot.Config
	g.connections = connections
	g.stats = stats
	return nil
}
