package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the group committer.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrGroupNotFound      = errors.New("group not found")
	ErrGroupClosed        = errors.New("group already closed")
	ErrSequenceRegression = errors.New("sequence regression")
	ErrBatchTooLarge      = errors.New("batch limit exceeded")
	ErrPendingCap         = errors.New("pending record capacity exhausted")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Record and group states kept by the committer.
const (
	RecordPending = "pending"
	RecordDurable = "durable"

	GroupOpen    = "open"
	GroupDurable = "durable"
	GroupAborted = "aborted"
)

// CommitConfig bounds one committer.
type CommitConfig struct {
	MaxBatch       int
	MaxPending     int
	SegmentRecords int
	MaxSyncDelay   int
}

// Record is the externally visible state of one appended record.
type Record struct {
	Seq     uint64
	Payload string
	GroupID uint64
	State   string
}

// Group is one collected write batch.
type Group struct {
	ID         uint64
	Records    int
	DurableSeq uint64
	State      string
}

// CommitStats counts the activity of one committer.
type CommitStats struct {
	Groups     int
	Pending    int
	Durable    int
	Records    int
	Commits    int
	Rejections int
}

// GroupCommitter aggregates writes and advances a durable sequence.
type GroupCommitter struct {
	cfg     CommitConfig
	mu      sync.Mutex
	seq     uint64
	gen     uint64
	groups  map[uint64]*groupEntry
	records map[uint64]*Record
	stats   CommitStats
}

// groupEntry is one group and the state that is not part of its public view.
type groupEntry struct {
	group    Group
	payloads []string
}

// NewGroupCommitter builds an empty committer with the given bounds.
func NewGroupCommitter(cfg CommitConfig) *GroupCommitter {
	return &GroupCommitter{
		cfg:     cfg,
		groups:  make(map[uint64]*groupEntry),
		records: make(map[uint64]*Record),
	}
}

// Configure replaces the bounds of the committer.
func (c *GroupCommitter) Configure(cfg CommitConfig) error {
	return errNotImplemented
}

// Config returns the bounds the committer was built with.
func (c *GroupCommitter) Config() CommitConfig {
	return c.cfg
}

// Append records one payload and assigns the next sequence number.
func (c *GroupCommitter) Append(payload string) (Record, error) {
	return Record{}, errNotImplemented
}

// BeginGroup opens an empty write batch.
func (c *GroupCommitter) BeginGroup() (Group, error) {
	return Group{}, errNotImplemented
}

// AddToGroup appends one payload to an open group.
func (c *GroupCommitter) AddToGroup(groupID uint64, payload string) (Group, error) {
	return Group{}, errNotImplemented
}

// CommitGroup makes every record of a group durable.
func (c *GroupCommitter) CommitGroup(groupID uint64) (Group, error) {
	return Group{}, errNotImplemented
}

// AbortGroup discards an open group.
func (c *GroupCommitter) AbortGroup(groupID uint64) (Group, error) {
	return Group{}, errNotImplemented
}

// Flush makes every pending record durable.
func (c *GroupCommitter) Flush() error {
	return errNotImplemented
}

// Rotate seals the active segment and starts a new one.
func (c *GroupCommitter) Rotate() error {
	return errNotImplemented
}

// Group returns the public view of one group.
func (c *GroupCommitter) Group(id uint64) (Group, bool) {
	return Group{}, false
}

// Groups returns every group.
func (c *GroupCommitter) Groups() []Group {
	return nil
}

// RecordAt returns the record stored at one sequence number.
func (c *GroupCommitter) RecordAt(seq uint64) (Record, bool) {
	return Record{}, false
}

// DurableSeq reports the highest durable sequence number.
func (c *GroupCommitter) DurableSeq() uint64 {
	return 0
}

// AppendSeq reports the highest assigned sequence number.
func (c *GroupCommitter) AppendSeq() uint64 {
	return 0
}

// PendingRecords reports how many records are not durable yet.
func (c *GroupCommitter) PendingRecords() int {
	return 0
}

// BatchLimit returns the configured group size limit.
func (c *GroupCommitter) BatchLimit() int {
	return 0
}

// SetBatchLimit replaces the group size limit.
func (c *GroupCommitter) SetBatchLimit(n int) error {
	return errNotImplemented
}

// Stats reports the counters of the committer.
func (c *GroupCommitter) Stats() CommitStats {
	return CommitStats{}
}

// Snapshot exports the groups, records and counters.
func (c *GroupCommitter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole committer state with a snapshot.
func (c *GroupCommitter) Restore(data []byte) error {
	return errNotImplemented
}

// Audit returns a stable copy of every group.
func (c *GroupCommitter) Audit() []Group {
	return nil
}

// Seal stops the committer from accepting new groups.
func (c *GroupCommitter) Seal() error {
	return errNotImplemented
}

// Generation reports the segment generation.
func (c *GroupCommitter) Generation() uint64 {
	return 0
}

// Watermark reports the last sealed sequence number.
func (c *GroupCommitter) Watermark() uint64 {
	return 0
}

// commitSnapshot is the serialized form written by Snapshot.
type commitSnapshot struct {
	Config  CommitConfig
	Seq     uint64
	Gen     uint64
	Groups  []Group
	Records []Record
	Stats   CommitStats
}

// marshalCommitSnapshot encodes a snapshot.
func marshalCommitSnapshot(snap commitSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validCommitConfig reports whether the bounds are usable.
func validCommitConfig(cfg CommitConfig) bool {
	return cfg.MaxBatch > 0 && cfg.MaxPending > 0 && cfg.SegmentRecords > 0 && cfg.MaxSyncDelay >= 0
}
