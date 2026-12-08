package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig  = errors.New("invalid gate config")
	ErrInvalidRequest = errors.New("invalid connection request")
	ErrDuplicateConn  = errors.New("duplicate connection id")
	ErrUnknownConn    = errors.New("unknown connection id")
	ErrNotAssembling  = errors.New("connection is not assembling headers")
	ErrAlreadyClosed  = errors.New("connection already closed")
	ErrWaitingFull    = errors.New("waiting sequence is full")
	ErrInvalidHeader  = errors.New("invalid header chunk")
	ErrTickOrder      = errors.New("tick moved backwards")
	ErrBadSnapshot    = errors.New("bad snapshot payload")
)

const (
	StateAssembling  = "assembling"
	StateApplication = "application"
	StateWaiting     = "waiting"
	StateRejected    = "rejected"
	StateClosed      = "closed"
)

// GateConfig controls slot capacity, header budget and quota limits.
type GateConfig struct {
	MaxSlots            int
	HeaderDeadlineMs    int64
	MinProgressBytes    int
	MaxHeaderBytes      int
	MaxPerSourcePending int
	MaxWaiting          int
	MaxTrustedHops      int
}

// ConnRequest is a connection that asks for a header assembly slot.
type ConnRequest struct {
	ConnID       string
	RemoteAddr   string
	ForwardedFor []string
}

// SourceResolution reports the resolved client source and its quota class.
type SourceResolution struct {
	Source      string
	Trusted     bool
	StrictQuota bool
	Reason      string
}

// Admission reports what happened to an accepted or queued connection.
type Admission struct {
	ConnID      string
	Source      string
	State       string
	Reason      string
	StrictQuota bool
}

// HeaderChunk carries one measured piece of header traffic.
type HeaderChunk struct {
	ConnID          string
	TickMs          int64
	Bytes           int
	RequestLineDone bool
	HeaderDone      bool
}

// ConnStatus is a detached view of one connection.
type ConnStatus struct {
	ConnID           string
	Source           string
	State            string
	Trusted          bool
	StrictQuota      bool
	FirstByteTick    int64
	LastProgressTick int64
	ReceivedBytes    int
	RequestLineDone  bool
	HeaderDone       bool
	Reason           string
	EnqueuedTick     int64
}

// SlowFinding is one slow header judgement produced by Evaluate.
type SlowFinding struct {
	ConnID string
	Reason string
	TickMs int64
	Bytes  int
}

// Rejection records the single short refusal sent for a connection.
type Rejection struct {
	ConnID string
	Reason string
	TickMs int64
	Notice string
}

// WaitingEntry is one connection parked on the waiting sequence.
type WaitingEntry struct {
	ConnID       string
	Source       string
	EnqueuedTick int64
	StrictQuota  bool
}

// GateStats is a cumulative counter view plus live gauges.
type GateStats struct {
	Accepted         int
	Waiting          int
	Rejected         int
	SlowRejected     int
	OversizeRejected int
	CapacityRejected int
	HeaderCompleted  int
	Closed           int
	ActiveSlots      int
	Pending          int
	WaitingMax       int
	StrictSources    int
}

type connection struct {
	connID           string
	source           string
	state            string
	trusted          bool
	strictQuota      bool
	firstByteTick    int64
	lastProgressTick int64
	receivedBytes    int
	requestLineDone  bool
	headerDone       bool
	reason           string
	enqueuedTick     int64
}

// SlowHeaderRequestGate tracks header assembly per connection and enforces
// per-source and global pending quotas with a single rejection per connection.
type SlowHeaderRequestGate struct {
	mu sync.Mutex

	cfg GateConfig

	conns map[string]*connection

	waiting []*connection

	sourcePending       map[string]int
	strictSourcePending map[string]int

	activeSlots int
	pending     int
	lastTick    int64

	stats      GateStats
	rejections []Rejection
}

// NewSlowHeaderRequestGate validates the configuration and builds the gate.
func NewSlowHeaderRequestGate(cfg GateConfig) (*SlowHeaderRequestGate, error) {
	if cfg.MaxSlots <= 0 ||
		cfg.HeaderDeadlineMs <= 0 ||
		cfg.MinProgressBytes <= 0 ||
		cfg.MaxHeaderBytes <= 0 ||
		cfg.MaxPerSourcePending <= 0 ||
		cfg.MaxWaiting < 0 ||
		cfg.MaxTrustedHops < 0 ||
		cfg.MinProgressBytes > cfg.MaxHeaderBytes {
		return nil, ErrInvalidConfig
	}

	return &SlowHeaderRequestGate{
		cfg:                 cfg,
		conns:               make(map[string]*connection),
		sourcePending:       make(map[string]int),
		strictSourcePending: make(map[string]int),
	}, nil
}

// ResolveSource resolves the client source through the trusted chain.
func (g *SlowHeaderRequestGate) ResolveSource(req ConnRequest) (SourceResolution, error) {
	remote, err := normalizeSource(req.RemoteAddr)
	if err != nil {
		return SourceResolution{}, ErrInvalidRequest
	}

	chain, ok := normalizeForwardedChain(req.ForwardedFor)
	if len(chain) == 0 && ok {
		return SourceResolution{
			Source:      remote,
			Trusted:     true,
			StrictQuota: false,
			Reason:      "direct",
		}, nil
	}

	if !ok ||
		len(chain) > g.cfg.MaxTrustedHops ||
		chain[len(chain)-1] != remote {
		return SourceResolution{
			Source:      remote,
			Trusted:     false,
			StrictQuota: true,
			Reason:      "untrusted_forwarded_chain",
		}, nil
	}

	return SourceResolution{
		Source:      chain[0],
		Trusted:     true,
		StrictQuota: false,
		Reason:      "trusted_forwarded_chain",
	}, nil
}

// Accept admits a connection, parks it on the waiting sequence, or refuses it.
func (g *SlowHeaderRequestGate) Accept(req ConnRequest, tickMs int64) (Admission, error) {
	if strings.TrimSpace(req.ConnID) == "" {
		return Admission{}, ErrInvalidRequest
	}
	resolution, err := g.ResolveSource(req)
	if err != nil {
		return Admission{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.checkTick(tickMs); err != nil {
		return Admission{}, err
	}
	if _, exists := g.conns[req.ConnID]; exists {
		return Admission{}, ErrDuplicateConn
	}
	g.lastTick = tickMs

	sourceLimit := g.cfg.MaxPerSourcePending
	if resolution.StrictQuota {
		sourceLimit = 1
	}
	if g.activeSlots < g.cfg.MaxSlots &&
		g.sourcePending[resolution.Source] < sourceLimit &&
		len(g.waiting) == 0 {
		rec := g.newConnection(req.ConnID, resolution, tickMs)
		rec.state = StateAssembling
		g.conns[req.ConnID] = rec
		g.enterAssembling(rec)
		g.stats.Accepted++
		return admissionFor(rec), nil
	}

	if len(g.waiting) >= g.cfg.MaxWaiting {
		rec := g.newConnection(req.ConnID, resolution, tickMs)
		rec.state = StateRejected
		rec.reason = "waiting_full"
		g.conns[req.ConnID] = rec
		g.reject(rec, tickMs, "waiting_full", "connection capacity exceeded")
		return admissionFor(rec), ErrWaitingFull
	}

	rec := g.newConnection(req.ConnID, resolution, tickMs)
	rec.state = StateWaiting
	rec.enqueuedTick = tickMs
	g.conns[req.ConnID] = rec
	g.waiting = append(g.waiting, rec)
	g.stats.Accepted++
	if len(g.waiting) > g.stats.WaitingMax {
		g.stats.WaitingMax = len(g.waiting)
	}
	return admissionFor(rec), nil
}

// ReceiveHeaders records measured header progress for one connection.
func (g *SlowHeaderRequestGate) ReceiveHeaders(chunk HeaderChunk) (ConnStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.conns[chunk.ConnID]
	if !ok {
		return ConnStatus{}, ErrUnknownConn
	}
	if rec.state == StateClosed || rec.state == StateRejected {
		return ConnStatus{}, ErrNotAssembling
	}
	if rec.state != StateAssembling {
		return ConnStatus{}, ErrNotAssembling
	}
	if chunk.Bytes < 0 {
		return ConnStatus{}, ErrInvalidHeader
	}
	if err := g.checkTick(chunk.TickMs); err != nil {
		return ConnStatus{}, err
	}
	g.lastTick = chunk.TickMs

	rec.lastProgressTick = chunk.TickMs
	rec.requestLineDone = rec.requestLineDone || chunk.RequestLineDone

	if chunk.Bytes > g.cfg.MaxHeaderBytes-rec.receivedBytes {
		g.reject(rec, chunk.TickMs, "header_bytes", "header size limit exceeded")
		return statusFor(rec), nil
	}
	rec.receivedBytes += chunk.Bytes

	if chunk.HeaderDone {
		rec.headerDone = true
		rec.requestLineDone = true
		rec.state = StateApplication
		g.pending--
		g.leaveSourcePending(rec)
		g.stats.HeaderCompleted++
	}
	return statusFor(rec), nil
}

// Evaluate rejects every over-deadline connection whose progress is too low.
func (g *SlowHeaderRequestGate) Evaluate(tickMs int64) ([]SlowFinding, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.checkTick(tickMs); err != nil {
		return nil, err
	}
	g.lastTick = tickMs

	candidates := make([]*connection, 0, g.pending)
	for _, rec := range g.conns {
		if rec.state != StateAssembling {
			continue
		}
		if tickMs-rec.firstByteTick >= g.cfg.HeaderDeadlineMs &&
			rec.receivedBytes < g.cfg.MinProgressBytes {
			candidates = append(candidates, rec)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].connID < candidates[j].connID
	})

	findings := make([]SlowFinding, 0, len(candidates))
	for _, rec := range candidates {
		bytesSeen := rec.receivedBytes
		g.reject(rec, tickMs, "slow_header", "header completion deadline exceeded")
		findings = append(findings, SlowFinding{
			ConnID: rec.connID,
			Reason: "slow_header",
			TickMs: tickMs,
			Bytes:  bytesSeen,
		})
	}
	return findings, nil
}

// ProcessWaiting promotes queued connections while slots and quota allow.
func (g *SlowHeaderRequestGate) ProcessWaiting(tickMs int64) ([]Admission, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.checkTick(tickMs); err != nil {
		return nil, err
	}
	g.lastTick = tickMs

	remaining := make([]*connection, 0, len(g.waiting))
	promoted := make([]Admission, 0, len(g.waiting))
	for _, rec := range g.waiting {
		sourceLimit := g.cfg.MaxPerSourcePending
		if rec.strictQuota {
			sourceLimit = 1
		}
		if g.activeSlots >= g.cfg.MaxSlots ||
			g.sourcePending[rec.source] >= sourceLimit {
			remaining = append(remaining, rec)
			continue
		}

		rec.state = StateAssembling
		rec.firstByteTick = tickMs
		rec.lastProgressTick = tickMs
		g.enterAssembling(rec)
		promoted = append(promoted, admissionFor(rec))
	}
	g.waiting = remaining
	return promoted, nil
}

// Close releases one connection and its quota exactly once.
func (g *SlowHeaderRequestGate) Close(connID string, tickMs int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.conns[connID]
	if !ok {
		return ErrUnknownConn
	}
	if rec.state == StateClosed || rec.state == StateRejected {
		return ErrAlreadyClosed
	}
	if err := g.checkTick(tickMs); err != nil {
		return err
	}
	g.lastTick = tickMs

	switch rec.state {
	case StateWaiting:
		g.removeWaiting(rec)
	case StateAssembling:
		g.activeSlots--
		g.pending--
		g.leaveSourcePending(rec)
	case StateApplication:
		g.activeSlots--
	default:
		return ErrAlreadyClosed
	}
	rec.state = StateClosed
	rec.reason = "closed"
	g.stats.Closed++
	return nil
}

// Inspect returns a detached status for one connection.
func (g *SlowHeaderRequestGate) Inspect(connID string) (ConnStatus, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.conns[connID]
	if !ok {
		return ConnStatus{}, false
	}
	return statusFor(rec), true
}

// WaitingQueue returns the parked connections in their original order.
func (g *SlowHeaderRequestGate) WaitingQueue() []WaitingEntry {
	g.mu.Lock()
	defer g.mu.Unlock()

	queue := make([]WaitingEntry, len(g.waiting))
	for i, rec := range g.waiting {
		queue[i] = WaitingEntry{
			ConnID:       rec.connID,
			Source:       rec.source,
			EnqueuedTick: rec.enqueuedTick,
			StrictQuota:  rec.strictQuota,
		}
	}
	return queue
}

// Rejections returns the short refusals already sent, one per connection.
func (g *SlowHeaderRequestGate) Rejections() []Rejection {
	g.mu.Lock()
	defer g.mu.Unlock()

	rejections := make([]Rejection, len(g.rejections))
	copy(rejections, g.rejections)
	return rejections
}

// Stats returns the cumulative counters plus live gauges.
func (g *SlowHeaderRequestGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := g.stats
	stats.Waiting = len(g.waiting)
	stats.ActiveSlots = g.activeSlots
	stats.Pending = g.pending
	stats.StrictSources = len(g.strictSourcePending)
	return stats
}

type snapshot struct {
	Version          int `json:"version"`
	Accepted         int `json:"accepted"`
	Rejected         int `json:"rejected"`
	SlowRejected     int `json:"slow_rejected"`
	OversizeRejected int `json:"oversize_rejected"`
	CapacityRejected int `json:"capacity_rejected"`
	HeaderCompleted  int `json:"header_completed"`
	Closed           int `json:"closed"`
	WaitingMax       int `json:"waiting_max"`
}

// Snapshot serializes cumulative counters; live connections are not restored.
func (g *SlowHeaderRequestGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := snapshot{
		Version:          1,
		Accepted:         g.stats.Accepted,
		Rejected:         g.stats.Rejected,
		SlowRejected:     g.stats.SlowRejected,
		OversizeRejected: g.stats.OversizeRejected,
		CapacityRejected: g.stats.CapacityRejected,
		HeaderCompleted:  g.stats.HeaderCompleted,
		Closed:           g.stats.Closed,
		WaitingMax:       g.stats.WaitingMax,
	}
	return json.Marshal(payload)
}

// Restore drops every unfinished connection and reloads cumulative counters.
func (g *SlowHeaderRequestGate) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshot
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != 1 ||
		payload.Accepted < 0 ||
		payload.Rejected < 0 ||
		payload.SlowRejected < 0 ||
		payload.OversizeRejected < 0 ||
		payload.CapacityRejected < 0 ||
		payload.HeaderCompleted < 0 ||
		payload.Closed < 0 ||
		payload.WaitingMax < 0 {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.conns = make(map[string]*connection)
	g.waiting = nil
	g.sourcePending = make(map[string]int)
	g.strictSourcePending = make(map[string]int)
	g.activeSlots = 0
	g.pending = 0
	g.lastTick = 0
	g.rejections = nil
	g.stats = GateStats{
		Accepted:         payload.Accepted,
		Rejected:         payload.Rejected,
		SlowRejected:     payload.SlowRejected,
		OversizeRejected: payload.OversizeRejected,
		CapacityRejected: payload.CapacityRejected,
		HeaderCompleted:  payload.HeaderCompleted,
		Closed:           payload.Closed,
		WaitingMax:       payload.WaitingMax,
	}
	return nil
}

func (g *SlowHeaderRequestGate) newConnection(connID string, resolution SourceResolution, tickMs int64) *connection {
	return &connection{
		connID:           connID,
		source:           resolution.Source,
		trusted:          resolution.Trusted,
		strictQuota:      resolution.StrictQuota,
		firstByteTick:    tickMs,
		lastProgressTick: tickMs,
	}
}

func (g *SlowHeaderRequestGate) enterAssembling(rec *connection) {
	g.activeSlots++
	g.pending++
	g.sourcePending[rec.source]++
	if rec.strictQuota {
		g.strictSourcePending[rec.source]++
	}
}

func (g *SlowHeaderRequestGate) leaveSourcePending(rec *connection) {
	if g.sourcePending[rec.source] > 1 {
		g.sourcePending[rec.source]--
	} else {
		delete(g.sourcePending, rec.source)
	}
	if !rec.strictQuota {
		return
	}
	if g.strictSourcePending[rec.source] > 1 {
		g.strictSourcePending[rec.source]--
	} else {
		delete(g.strictSourcePending, rec.source)
	}
}

func (g *SlowHeaderRequestGate) removeWaiting(target *connection) {
	for i, rec := range g.waiting {
		if rec != target {
			continue
		}
		copy(g.waiting[i:], g.waiting[i+1:])
		g.waiting[len(g.waiting)-1] = nil
		g.waiting = g.waiting[:len(g.waiting)-1]
		return
	}
}

func (g *SlowHeaderRequestGate) reject(rec *connection, tickMs int64, reason, notice string) {
	wasActive := rec.state == StateAssembling || rec.state == StateApplication
	if rec.state == StateAssembling {
		g.pending--
		g.leaveSourcePending(rec)
	}
	if wasActive {
		g.activeSlots--
	}
	if rec.state == StateWaiting {
		g.removeWaiting(rec)
	}

	rec.state = StateRejected
	rec.reason = reason
	g.stats.Rejected++
	switch reason {
	case "slow_header":
		g.stats.SlowRejected++
	case "header_bytes":
		g.stats.OversizeRejected++
	case "waiting_full":
		g.stats.CapacityRejected++
	}
	g.rejections = append(g.rejections, Rejection{
		ConnID: rec.connID,
		Reason: reason,
		TickMs: tickMs,
		Notice: notice,
	})
}

func (g *SlowHeaderRequestGate) checkTick(tickMs int64) error {
	if tickMs < 0 || tickMs < g.lastTick {
		return ErrTickOrder
	}
	return nil
}

func admissionFor(rec *connection) Admission {
	return Admission{
		ConnID:      rec.connID,
		Source:      rec.source,
		State:       rec.state,
		Reason:      rec.reason,
		StrictQuota: rec.strictQuota,
	}
}

func statusFor(rec *connection) ConnStatus {
	return ConnStatus{
		ConnID:           rec.connID,
		Source:           rec.source,
		State:            rec.state,
		Trusted:          rec.trusted,
		StrictQuota:      rec.strictQuota,
		FirstByteTick:    rec.firstByteTick,
		LastProgressTick: rec.lastProgressTick,
		ReceivedBytes:    rec.receivedBytes,
		RequestLineDone:  rec.requestLineDone,
		HeaderDone:       rec.headerDone,
		Reason:           rec.reason,
		EnqueuedTick:     rec.enqueuedTick,
	}
}

func normalizeSource(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || strings.Contains(value, ",") {
		return "", ErrInvalidRequest
	}
	if strings.HasPrefix(value, "[") {
		end := strings.IndexByte(value, ']')
		if end <= 1 {
			return "", ErrInvalidRequest
		}
		host := value[1:end]
		rest := value[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || !validPort(rest[1:]) {
				return "", ErrInvalidRequest
			}
		}
		if net.ParseIP(host) == nil {
			return "", ErrInvalidRequest
		}
		return host, nil
	}

	if host, _, err := net.SplitHostPort(value); err == nil {
		if host == "" || net.ParseIP(host) == nil {
			return "", ErrInvalidRequest
		}
		return host, nil
	}

	host := value
	if i := strings.LastIndexByte(host, ':'); i >= 0 && strings.Count(host, ":") == 1 {
		if !validPort(host[i+1:]) {
			return "", ErrInvalidRequest
		}
		host = host[:i]
	}
	if host == "" || net.ParseIP(host) == nil {
		return "", ErrInvalidRequest
	}
	return host, nil
}

func validPort(port string) bool {
	if port == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 0 && n <= 65535
}

func normalizeForwardedChain(values []string) ([]string, bool) {
	var chain []string
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(strings.Trim(part, "\""))
			if value == "" {
				return nil, false
			}
			host, err := normalizeSource(value)
			if err != nil {
				return nil, false
			}
			chain = append(chain, host)
		}
	}
	return chain, true
}
