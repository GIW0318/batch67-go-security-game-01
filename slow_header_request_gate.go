package task

import (
	"errors"
)

var errNotImplemented = errors.New("not implemented")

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

// SlowHeaderRequestGate tracks header assembly per connection and enforces
// per-source and global pending quotas with a single rejection per connection.
type SlowHeaderRequestGate struct{}

// NewSlowHeaderRequestGate validates the configuration and builds the gate.
func NewSlowHeaderRequestGate(cfg GateConfig) (*SlowHeaderRequestGate, error) {
	return nil, errNotImplemented
}

// ResolveSource resolves the client source through the trusted chain.
func (g *SlowHeaderRequestGate) ResolveSource(req ConnRequest) (SourceResolution, error) {
	return SourceResolution{}, errNotImplemented
}

// Accept admits a connection, parks it on the waiting sequence, or refuses it.
func (g *SlowHeaderRequestGate) Accept(req ConnRequest, tickMs int64) (Admission, error) {
	return Admission{}, errNotImplemented
}

// ReceiveHeaders records measured header progress for one connection.
func (g *SlowHeaderRequestGate) ReceiveHeaders(chunk HeaderChunk) (ConnStatus, error) {
	return ConnStatus{}, errNotImplemented
}

// Evaluate rejects every over-deadline connection whose progress is too low.
func (g *SlowHeaderRequestGate) Evaluate(tickMs int64) ([]SlowFinding, error) {
	return nil, errNotImplemented
}

// ProcessWaiting promotes queued connections while slots and quota allow.
func (g *SlowHeaderRequestGate) ProcessWaiting(tickMs int64) ([]Admission, error) {
	return nil, errNotImplemented
}

// Close releases one connection and its quota exactly once.
func (g *SlowHeaderRequestGate) Close(connID string, tickMs int64) error {
	return errNotImplemented
}

// Inspect returns a detached status for one connection.
func (g *SlowHeaderRequestGate) Inspect(connID string) (ConnStatus, bool) {
	return ConnStatus{}, false
}

// WaitingQueue returns the parked connections in their original order.
func (g *SlowHeaderRequestGate) WaitingQueue() []WaitingEntry {
	return nil
}

// Rejections returns the short refusals already sent, one per connection.
func (g *SlowHeaderRequestGate) Rejections() []Rejection {
	return nil
}

// Stats returns the cumulative counters plus live gauges.
func (g *SlowHeaderRequestGate) Stats() GateStats {
	return GateStats{}
}

// Snapshot serializes cumulative counters; live connections are not restored.
func (g *SlowHeaderRequestGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore drops every unfinished connection and reloads cumulative counters.
func (g *SlowHeaderRequestGate) Restore(data []byte) error {
	return errNotImplemented
}
