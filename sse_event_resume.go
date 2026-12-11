package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the event stream.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrStreamNotFound  = errors.New("event stream not found")
	ErrDuplicateStream = errors.New("event stream already exists")
	ErrStreamClosed    = errors.New("event stream is closed")
	ErrCursorExpired   = errors.New("resume cursor is older than the buffer")
	ErrEventTooLarge   = errors.New("event exceeds the size limit")
	ErrStreamCap       = errors.New("event stream capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Event stream states.
const (
	StreamOpen   = "open"
	StreamClosed = "closed"
)

// StreamConfig bounds one event stream.
type StreamConfig struct {
	MaxStreams         int
	MaxEventsPerStream int
	MaxEventBytes      int
}

// Event is one published server-sent event.
type Event struct {
	ID     uint64
	Stream string
	Data   string
	Bytes  int
}

// StreamInfo is the externally visible state of one stream.
type StreamInfo struct {
	ID       string
	LastID   uint64
	Buffered int
	State    string
}

// StreamStats counts the activity of one stream registry.
type StreamStats struct {
	Streams   int
	Open      int
	Closed    int
	Events    int
	Bytes     int64
	Published int
	Resumed   int
	Truncated int
	Rejected  int
}

// EventStream keeps per-stream event buffers with monotonic identifiers and
// resume cursors.
type EventStream struct {
	cfg     StreamConfig
	mu      sync.Mutex
	streams map[string]*streamEntry
	order   []string
	stats   StreamStats
}

// streamEntry is one stream and its retained events.
type streamEntry struct {
	info   StreamInfo
	events []Event
}

// NewEventStream builds an empty registry with the given bounds.
func NewEventStream(cfg StreamConfig) *EventStream {
	return &EventStream{
		cfg:     cfg,
		streams: make(map[string]*streamEntry),
	}
}

// Configure replaces the bounds of the registry.
func (s *EventStream) Configure(cfg StreamConfig) error {
	return errNotImplemented
}

// Config returns the bounds the registry was built with.
func (s *EventStream) Config() StreamConfig {
	return s.cfg
}

// CreateStream opens one event stream.
func (s *EventStream) CreateStream(id string) (StreamInfo, error) {
	return StreamInfo{}, errNotImplemented
}

// Publish appends one event to a stream and returns it.
func (s *EventStream) Publish(stream, data string) (Event, error) {
	return Event{}, errNotImplemented
}

// Resume returns the buffered events with identifiers after lastID.
func (s *EventStream) Resume(stream string, lastID uint64) ([]Event, error) {
	return nil, errNotImplemented
}

// CloseStream stops a stream from accepting new events.
func (s *EventStream) CloseStream(id string) (StreamInfo, error) {
	return StreamInfo{}, errNotImplemented
}

// StreamOf returns the public view of one stream.
func (s *EventStream) StreamOf(id string) (StreamInfo, bool) {
	return StreamInfo{}, false
}

// StateOf reports the state of one stream.
func (s *EventStream) StateOf(id string) (string, error) {
	return "", errNotImplemented
}

// LastID reports the identifier of the newest event.
func (s *EventStream) LastID(stream string) uint64 {
	return 0
}

// OldestID reports the identifier of the oldest buffered event.
func (s *EventStream) OldestID(stream string) uint64 {
	return 0
}

// Buffered reports how many events one stream retains.
func (s *EventStream) Buffered(stream string) int {
	return 0
}

// BytesOf reports the payload bytes retained for one stream.
func (s *EventStream) BytesOf(stream string) int64 {
	return 0
}

// Events returns the buffered events of one stream in identifier order.
func (s *EventStream) Events(stream string) []Event {
	return nil
}

// Truncate removes every buffered event with an identifier up to upto.
func (s *EventStream) Truncate(stream string, upto uint64) int {
	return 0
}

// Usage reports how many streams are retained.
func (s *EventStream) Usage() int {
	return 0
}

// StreamCount reports how many streams are retained.
func (s *EventStream) StreamCount() int {
	return 0
}

// Order lists stream identifiers in creation order.
func (s *EventStream) Order() []string {
	return nil
}

// Stats reports the counters of the registry.
func (s *EventStream) Stats() StreamStats {
	return StreamStats{}
}

// Snapshot exports the streams, events and counters.
func (s *EventStream) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole registry state with a snapshot.
func (s *EventStream) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the registry and its counters.
func (s *EventStream) Reset() error {
	return errNotImplemented
}

// SetLimits replaces the bounds of the registry.
func (s *EventStream) SetLimits(cfg StreamConfig) error {
	return errNotImplemented
}

// sseSnapshot is the serialized form written by Snapshot.
type sseSnapshot struct {
	Config  StreamConfig
	Streams []StreamInfo
	Events  map[string][]Event
	Stats   StreamStats
}

// marshalSSESnapshot encodes a snapshot.
func marshalSSESnapshot(snap sseSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validStreamConfig reports whether the bounds are usable.
func validStreamConfig(cfg StreamConfig) bool {
	return cfg.MaxStreams > 0 && cfg.MaxEventsPerStream > 0 && cfg.MaxEventBytes > 0
}
