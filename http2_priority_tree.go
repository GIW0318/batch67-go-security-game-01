package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the priority tree.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrStreamNotFound    = errors.New("stream not found")
	ErrStreamExists      = errors.New("stream already exists")
	ErrStreamClosed      = errors.New("stream already closed")
	ErrStreamCap         = errors.New("stream capacity exhausted")
	ErrStreamHasChildren = errors.New("stream still has children")
	ErrDependencyCycle   = errors.New("dependency would create a cycle")
	ErrDepthExceeded     = errors.New("dependency depth exceeds the limit")
	ErrNoStream          = errors.New("no open stream to schedule")
	ErrSealed            = errors.New("tree is sealed")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Stream states kept by the tree.
const (
	StreamOpen   = "open"
	StreamClosed = "closed"
)

// PriorityConfig bounds one priority tree.
type PriorityConfig struct {
	MaxStreams int
	MaxWeight  int
	MaxDepth   int
}

// Stream is one HTTP/2 stream in the dependency tree.
type Stream struct {
	ID     int
	Parent int
	Weight int
	State  string
	Sent   int
}

// PriorityStats counts the activity of one tree.
type PriorityStats struct {
	Streams    int
	Open       int
	Closed     int
	Selected   int
	Reparent   int
	Rejections int
}

// PriorityTree maintains stream dependencies and selects the highest-weight
// open stream for sending.
type PriorityTree struct {
	cfg     PriorityConfig
	mu      sync.Mutex
	seq     uint64
	gen     uint64
	streams map[int]*Stream
	stats   PriorityStats
	sealed  bool
}

// NewPriorityTree builds an empty tree with the given bounds.
func NewPriorityTree(cfg PriorityConfig) *PriorityTree {
	return &PriorityTree{
		cfg:     cfg,
		streams: make(map[int]*Stream),
	}
}

// Configure replaces the bounds of the tree.
func (t *PriorityTree) Configure(cfg PriorityConfig) error {
	return errNotImplemented
}

// Config returns the bounds the tree was built with.
func (t *PriorityTree) Config() PriorityConfig {
	return t.cfg
}

// OpenStream opens one stream under an existing parent or the root.
func (t *PriorityTree) OpenStream(id, parent, weight int) (Stream, error) {
	return Stream{}, errNotImplemented
}

// Reparent moves one stream under a new parent and weight.
func (t *PriorityTree) Reparent(id, parent, weight int) (Stream, error) {
	return Stream{}, errNotImplemented
}

// SetWeight replaces the weight of one open stream.
func (t *PriorityTree) SetWeight(id, weight int) (Stream, error) {
	return Stream{}, errNotImplemented
}

// CloseStream closes one childless stream.
func (t *PriorityTree) CloseStream(id int) (Stream, error) {
	return Stream{}, errNotImplemented
}

// Select returns the highest-weight open stream and records one send.
func (t *PriorityTree) Select() (Stream, error) {
	return Stream{}, errNotImplemented
}

// Stream returns one stream.
func (t *PriorityTree) Stream(id int) (Stream, bool) {
	return Stream{}, false
}

// Streams returns every stream ordered by identifier.
func (t *PriorityTree) Streams() []Stream {
	return nil
}

// Children returns the direct children of one stream or of the root.
func (t *PriorityTree) Children(parent int) []Stream {
	return nil
}

// Weight reports the weight of one stream.
func (t *PriorityTree) Weight(id int) int {
	return 0
}

// Depth reports the dependency depth of one stream.
func (t *PriorityTree) Depth(id int) int {
	return 0
}

// Stats reports the counters of the tree.
func (t *PriorityTree) Stats() PriorityStats {
	return PriorityStats{}
}

// Snapshot exports the streams and counters.
func (t *PriorityTree) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole tree state with a snapshot.
func (t *PriorityTree) Restore(data []byte) error {
	return errNotImplemented
}

// SetMaxWeight replaces the stream weight ceiling.
func (t *PriorityTree) SetMaxWeight(n int) error {
	return errNotImplemented
}

// SetMaxDepth replaces the dependency depth limit.
func (t *PriorityTree) SetMaxDepth(n int) error {
	return errNotImplemented
}

// Seal stops the tree from accepting new streams.
func (t *PriorityTree) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the tree has been sealed.
func (t *PriorityTree) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (t *PriorityTree) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every stream.
func (t *PriorityTree) Audit() []Stream {
	return nil
}

// prioritySnapshot is the serialized form written by Snapshot.
type prioritySnapshot struct {
	Config  PriorityConfig
	Seq     uint64
	Gen     uint64
	Streams []Stream
	Stats   PriorityStats
	Sealed  bool
}

// marshalPrioritySnapshot encodes a snapshot.
func marshalPrioritySnapshot(snap prioritySnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validPriorityConfig reports whether the bounds are usable.
func validPriorityConfig(cfg PriorityConfig) bool {
	return cfg.MaxStreams > 0 && cfg.MaxWeight > 0 && cfg.MaxDepth > 0
}
