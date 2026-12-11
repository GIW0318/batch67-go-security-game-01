package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the log rotator.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrStreamNotFound  = errors.New("log stream not found")
	ErrDuplicateStream = errors.New("log stream already registered")
	ErrSegmentNotFound = errors.New("log segment not found")
	ErrAppendTooLarge  = errors.New("append exceeds the segment size")
	ErrByteQuota       = errors.New("total byte quota exhausted")
	ErrNoSegmentToDrop = errors.New("no sealed segment to drop")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Log segment states.
const (
	SegmentActive  = "active"
	SegmentSealed  = "sealed"
	SegmentDropped = "dropped"
)

// RotateConfig bounds one log rotator.
type RotateConfig struct {
	MaxSegmentBytes      int64
	MaxSegmentsPerStream int
	MaxTotalBytes        int64
}

// Segment is the externally visible state of one log segment.
type Segment struct {
	Stream string
	Seq    int
	Bytes  int64
	State  string
}

// RotateStats counts the activity of one rotator.
type RotateStats struct {
	Streams  int
	Segments int
	Active   int
	Sealed   int
	Dropped  int
	Rotated  int
	Appended int
	Bytes    int64
	Rejected int
}

// LogRotator appends bytes to per-stream segments, rotating at a size limit
// and retaining a bounded number of segments within one total byte quota.
type LogRotator struct {
	cfg     RotateConfig
	mu      sync.Mutex
	streams map[string]*streamEntry
	order   []string
	total   int64
	stats   RotateStats
}

// streamEntry is one stream and its live segments.
type streamEntry struct {
	segments []*Segment
	nextSeq  int
}

// NewLogRotator builds an empty rotator with the given bounds.
func NewLogRotator(cfg RotateConfig) *LogRotator {
	return &LogRotator{
		cfg:     cfg,
		streams: make(map[string]*streamEntry),
	}
}

// Configure replaces the bounds of the rotator.
func (r *LogRotator) Configure(cfg RotateConfig) error {
	return errNotImplemented
}

// Config returns the bounds the rotator was built with.
func (r *LogRotator) Config() RotateConfig {
	return r.cfg
}

// Register creates an empty log stream.
func (r *LogRotator) Register(stream string) error {
	return errNotImplemented
}

// Append writes bytes to the active segment, rotating when it is full.
func (r *LogRotator) Append(stream string, n int64) (Segment, error) {
	return Segment{}, errNotImplemented
}

// Rotate seals the active segment of one stream.
func (r *LogRotator) Rotate(stream string) (Segment, error) {
	return Segment{}, errNotImplemented
}

// DropOldest removes the oldest sealed segment of one stream.
func (r *LogRotator) DropOldest(stream string) (Segment, error) {
	return Segment{}, errNotImplemented
}

// SegmentOf returns one segment by stream and sequence number.
func (r *LogRotator) SegmentOf(stream string, seq int) (Segment, bool) {
	return Segment{}, false
}

// Segments returns every live segment of one stream in sequence order.
func (r *LogRotator) Segments(stream string) []Segment {
	return nil
}

// ActiveSegment returns the active segment of one stream.
func (r *LogRotator) ActiveSegment(stream string) (Segment, bool) {
	return Segment{}, false
}

// TotalBytes reports the bytes held by every live segment.
func (r *LogRotator) TotalBytes() int64 {
	return 0
}

// BytesByStream reports the bytes held by one stream.
func (r *LogRotator) BytesByStream(stream string) int64 {
	return 0
}

// Streams returns every registered stream in registration order.
func (r *LogRotator) Streams() []string {
	return nil
}

// Stats reports the counters of the rotator.
func (r *LogRotator) Stats() RotateStats {
	return RotateStats{}
}

// Snapshot exports the streams, segments and counters.
func (r *LogRotator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole rotator state with a snapshot.
func (r *LogRotator) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the rotator and its counters.
func (r *LogRotator) Reset() error {
	return errNotImplemented
}

// Usage reports how many streams are registered.
func (r *LogRotator) Usage() int {
	return 0
}

// Order lists stream identifiers in registration order.
func (r *LogRotator) Order() []string {
	return nil
}

// ActiveSeq reports the sequence number of the active segment.
func (r *LogRotator) ActiveSeq(stream string) int {
	return 0
}

// SetLimits replaces the bounds of the rotator.
func (r *LogRotator) SetLimits(cfg RotateConfig) error {
	return errNotImplemented
}

// StreamCount reports how many streams are registered.
func (r *LogRotator) StreamCount() int {
	return 0
}

// SegmentCount reports how many segments one stream holds.
func (r *LogRotator) SegmentCount(stream string) int {
	return 0
}

// rotateSnapshot is the serialized form written by Snapshot.
type rotateSnapshot struct {
	Config  RotateConfig
	Streams map[string][]Segment
	NextSeq map[string]int
	Order   []string
	Total   int64
	Stats   RotateStats
}

// marshalRotateSnapshot encodes a snapshot.
func marshalRotateSnapshot(snap rotateSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validRotateConfig reports whether the bounds are usable.
func validRotateConfig(cfg RotateConfig) bool {
	return cfg.MaxSegmentBytes > 0 && cfg.MaxSegmentsPerStream > 0 && cfg.MaxTotalBytes > 0
}
