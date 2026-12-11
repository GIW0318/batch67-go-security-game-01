package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the causal buffer.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrPeerNotFound     = errors.New("peer not found")
	ErrPeerExists       = errors.New("peer already registered")
	ErrPeerCap          = errors.New("peer capacity exhausted")
	ErrClockShape       = errors.New("clock vector does not match the peer set")
	ErrDuplicateMessage = errors.New("message already delivered")
	ErrClockRegression  = errors.New("message clock is below the local clock")
	ErrBufferCap        = errors.New("pending message capacity exhausted")
	ErrSealed           = errors.New("buffer is sealed")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Message states kept by the buffer.
const (
	MessageBuffered  = "buffered"
	MessageDelivered = "delivered"
)

// CausalConfig bounds one causal buffer.
type CausalConfig struct {
	MaxPeers    int
	MaxBuffered int
}

// Peer is one registered participant and its delivery counters.
type Peer struct {
	ID        string
	Index     int
	Delivered int
	Pending   int
}

// Message is one causally ordered message.
type Message struct {
	ID      string
	Origin  string
	Clock   []int
	Payload string
	State   string
}

// CausalStats counts the activity of one buffer.
type CausalStats struct {
	Peers      int
	Buffered   int
	Delivered  int
	Messages   int
	Merged     int
	Rejections int
}

// CausalBuffer buffers messages until every causal predecessor has been
// delivered, then releases the whole ready chain in order.
type CausalBuffer struct {
	cfg       CausalConfig
	mu        sync.Mutex
	seq       uint64
	gen       uint64
	clock     []int
	peers     map[string]*Peer
	messages  map[string]*Message
	pending   []*Message
	delivered []*Message
	stats     CausalStats
	sealed    bool
}

// NewCausalBuffer builds an empty buffer with the given bounds.
func NewCausalBuffer(cfg CausalConfig) *CausalBuffer {
	return &CausalBuffer{
		cfg:      cfg,
		peers:    make(map[string]*Peer),
		messages: make(map[string]*Message),
	}
}

// Configure replaces the bounds of the buffer.
func (b *CausalBuffer) Configure(cfg CausalConfig) error {
	return errNotImplemented
}

// Config returns the bounds the buffer was built with.
func (b *CausalBuffer) Config() CausalConfig {
	return b.cfg
}

// RegisterPeer adds one participant and extends the local clock vector.
func (b *CausalBuffer) RegisterPeer(id string) (Peer, error) {
	return Peer{}, errNotImplemented
}

// Ingest accepts one message and returns every message that became
// deliverable, including the ingested message when it is ready.
func (b *CausalBuffer) Ingest(origin string, clock []int, payload string) ([]Message, error) {
	return nil, errNotImplemented
}

// CanDeliver reports whether a message clock is causally ready.
func (b *CausalBuffer) CanDeliver(origin string, clock []int) bool {
	return false
}

// Message returns one message by identifier.
func (b *CausalBuffer) Message(id string) (Message, bool) {
	return Message{}, false
}

// Messages returns every accepted message in delivery order, followed by
// pending messages.
func (b *CausalBuffer) Messages() []Message {
	return nil
}

// Pending returns the buffered messages in arrival order.
func (b *CausalBuffer) Pending() []Message {
	return nil
}

// Delivered returns the delivered messages in delivery order.
func (b *CausalBuffer) Delivered() []Message {
	return nil
}

// PendingCount reports how many messages from one origin are buffered.
func (b *CausalBuffer) PendingCount(origin string) int {
	return 0
}

// DeliveredCount reports how many messages from one origin were delivered.
func (b *CausalBuffer) DeliveredCount(origin string) int {
	return 0
}

// LocalClock returns a copy of the local version vector.
func (b *CausalBuffer) LocalClock() []int {
	return nil
}

// Peer returns one registered participant.
func (b *CausalBuffer) Peer(id string) (Peer, bool) {
	return Peer{}, false
}

// Peers returns every registered participant in registration order.
func (b *CausalBuffer) Peers() []Peer {
	return nil
}

// Stats reports the counters of the buffer.
func (b *CausalBuffer) Stats() CausalStats {
	return CausalStats{}
}

// Snapshot exports the clock, peers, messages and counters.
func (b *CausalBuffer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole buffer state with a snapshot.
func (b *CausalBuffer) Restore(data []byte) error {
	return errNotImplemented
}

// SetMaxBuffered replaces the pending message capacity.
func (b *CausalBuffer) SetMaxBuffered(n int) error {
	return errNotImplemented
}

// SetMaxPeers replaces the participant capacity.
func (b *CausalBuffer) SetMaxPeers(n int) error {
	return errNotImplemented
}

// Seal stops the buffer from accepting new messages.
func (b *CausalBuffer) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the buffer has been sealed.
func (b *CausalBuffer) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (b *CausalBuffer) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every peer.
func (b *CausalBuffer) Audit() []Peer {
	return nil
}

// causalSnapshot is the serialized form written by Snapshot.
type causalSnapshot struct {
	Config    CausalConfig
	Seq       uint64
	Gen       uint64
	Clock     []int
	Peers     []Peer
	Messages  []Message
	Pending   []Message
	Delivered []Message
	Stats     CausalStats
	Sealed    bool
}

// marshalCausalSnapshot encodes a snapshot.
func marshalCausalSnapshot(snap causalSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validCausalConfig reports whether the bounds are usable.
func validCausalConfig(cfg CausalConfig) bool {
	return cfg.MaxPeers > 0 && cfg.MaxBuffered > 0
}
