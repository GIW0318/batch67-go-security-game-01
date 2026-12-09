package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the audit chain.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrStreamExists    = errors.New("stream already registered")
	ErrStreamMissing   = errors.New("stream not registered")
	ErrStreamBudget    = errors.New("stream budget exhausted")
	ErrSequenceTaken   = errors.New("sequence already recorded")
	ErrPendingBudget   = errors.New("pending buffer exhausted")
	ErrSegmentBudget   = errors.New("segment budget exhausted")
	ErrByteBudget      = errors.New("byte budget exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Outcomes recorded on append receipts.
const (
	OutcomeCommitted = "committed"
	OutcomePending   = "pending"
	OutcomeDuplicate = "duplicate"
)

// Config bounds one audit chain instance.
type Config struct {
	MaxStreams     int
	MaxPending     int
	MaxRecordBytes int
	BatchLimit     int
	SegmentRecords int
	MaxSegments    int
	ByteBudget     int
}

// Stats counts the activity of one audit chain instance.
type Stats struct {
	Streams    int
	Appended   int
	Committed  int
	Pending    int
	Sealed     int
	Compacted  int // sealed segments dropped by cleanup
	Restored   int
	Batches    int
	Bytes      int
	Generation uint64
}

// Receipt is the disposition of one append request.
type Receipt struct {
	StreamID  string
	Seq       uint64
	Outcome   string
	Committed bool
	Pending   int
	Tip       uint64
	Segment   uint64
	Bytes     int
}

// Entry is one audit event submitted inside a batch.
type Entry struct {
	Seq     uint64
	Actor   string
	Action  string
	Payload []byte
}

// BatchResult summarises one batch append.
type BatchResult struct {
	Accepted   int
	Committed  int
	Pending    int
	Duplicates int
	Tip        uint64
	Receipts   []Receipt
}

// RecordView is the externally visible shape of one committed event.
type RecordView struct {
	StreamID string
	Seq      uint64
	Actor    string
	Action   string
	Bytes    int
	Segment  uint64
}

// SegmentView is the externally visible shape of one chain segment.
type SegmentView struct {
	ID       uint64
	StreamID string
	FirstSeq uint64
	LastSeq  uint64
	Records  int
	Bytes    int
	Sealed   bool
}

// Tip is the visible position of one stream.
type Tip struct {
	StreamID string
	Seq      uint64
	Segment  uint64
	Records  int
	Pending  int
}

// VerifyResult reports the outcome of a chain range check.
type VerifyResult struct {
	StreamID string
	FirstSeq uint64
	LastSeq  uint64
	Checked  int
	Segments int
	Valid    bool
}

// StreamInfo is the visible state of one registered stream.
type StreamInfo struct {
	StreamID string
	Tip      uint64
	Pending  int
	Segments int
	Bytes    int
}

// Witness is the visible marker of one checkpoint.
type Witness struct {
	Generation uint64
	Streams    int
	Seq        uint64
	Records    int
}

// AuditChainBatch keeps per-stream audit chains, one shared batch buffer and a
// shared byte budget.
type AuditChainBatch struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	streams    map[string]*auditStream
	stats      Stats
}

// auditStream is the private state of one audit stream.
type auditStream struct {
	id       string
	next     uint64
	tip      uint64
	pending  map[uint64]pendingAudit
	active   []pendingAudit
	segments []*auditSegment
	bytes    int
}

// pendingAudit is one event waiting for its sequence gap to close.
type pendingAudit struct {
	seq     uint64
	actor   string
	action  string
	payload []byte
}

// auditSegment is one immutable slice of a committed chain.
type auditSegment struct {
	id      uint64
	first   uint64
	last    uint64
	records int
	bytes   int
}

// NewAuditChainBatch builds an empty audit chain instance with the given
// bounds.
func NewAuditChainBatch(cfg Config) *AuditChainBatch {
	return &AuditChainBatch{
		cfg:        cfg,
		generation: 1,
		streams:    make(map[string]*auditStream),
	}
}

// Config returns the bounds the instance was built with.
func (c *AuditChainBatch) Config() Config {
	return c.cfg
}

// Configure replaces the bounds after validating them.
func (c *AuditChainBatch) Configure(cfg Config) error {
	return errNotImplemented
}

// RegisterStream starts tracking one audit source.
func (c *AuditChainBatch) RegisterStream(stream string) error {
	return errNotImplemented
}

// RetireStream stops tracking one audit source.
func (c *AuditChainBatch) RetireStream(stream string) error {
	return errNotImplemented
}

// Streams reports the registered stream identifiers in lexical order.
func (c *AuditChainBatch) Streams() []string {
	return nil
}

// StreamInfo reports the visible state of one stream.
func (c *AuditChainBatch) StreamInfo(stream string) (StreamInfo, bool) {
	return StreamInfo{}, false
}

// Append submits one audit event carrying an externally assigned sequence.
func (c *AuditChainBatch) Append(stream string, seq uint64, actor, action string, payload []byte) (Receipt, error) {
	return Receipt{}, errNotImplemented
}

// AppendBatch submits a run of audit events in one call.
func (c *AuditChainBatch) AppendBatch(stream string, entries []Entry) (BatchResult, error) {
	return BatchResult{}, errNotImplemented
}

// Seal closes the active segment of one stream.
func (c *AuditChainBatch) Seal(stream string) (SegmentView, error) {
	return SegmentView{}, errNotImplemented
}

// PruneSegments drops the oldest sealed segments of one stream while keeping
// the requested number of newest segments.
func (c *AuditChainBatch) PruneSegments(stream string, keep int) (int, error) {
	return 0, errNotImplemented
}

// VerifyRange checks one committed sequence range of a stream.
func (c *AuditChainBatch) VerifyRange(stream string, from, to uint64) (VerifyResult, error) {
	return VerifyResult{}, errNotImplemented
}

// VerifyAll checks every committed segment of one stream.
func (c *AuditChainBatch) VerifyAll(stream string) (VerifyResult, error) {
	return VerifyResult{}, errNotImplemented
}

// Tip reports the visible chain position of one stream.
func (c *AuditChainBatch) Tip(stream string) (Tip, bool) {
	return Tip{}, false
}

// Record reports one committed event.
func (c *AuditChainBatch) Record(stream string, seq uint64) (RecordView, bool) {
	return RecordView{}, false
}

// Segment reports one sealed segment.
func (c *AuditChainBatch) Segment(stream string, segment uint64) (SegmentView, bool) {
	return SegmentView{}, false
}

// SegmentIDs reports the sealed segment identifiers of one stream.
func (c *AuditChainBatch) SegmentIDs(stream string) []uint64 {
	return nil
}

// BufferedCount reports how many ahead-of-time events wait in the buffer of
// one stream.
func (c *AuditChainBatch) BufferedCount(stream string) int {
	return 0
}

// Bytes reports the retained payload bytes of the instance.
func (c *AuditChainBatch) Bytes() int {
	return 0
}

// Budget reports the current byte budget.
func (c *AuditChainBatch) Budget() int {
	return c.cfg.ByteBudget
}

// SetBudget replaces the byte budget after validating it.
func (c *AuditChainBatch) SetBudget(bytes int) error {
	return errNotImplemented
}

// Sequence reports the next sequence number one stream will commit.
func (c *AuditChainBatch) Sequence(stream string) uint64 {
	return 0
}

// Checkpoint advances the instance generation and returns the new marker.
func (c *AuditChainBatch) Checkpoint() (Witness, error) {
	return Witness{}, errNotImplemented
}

// Witness reports the current checkpoint marker.
func (c *AuditChainBatch) Witness() (Witness, bool) {
	return Witness{}, false
}

// Generation reports the current checkpoint generation.
func (c *AuditChainBatch) Generation() uint64 {
	return c.generation
}

// Stats reports the counters of the instance.
func (c *AuditChainBatch) Stats() Stats {
	return c.stats
}

// Snapshot exports an opaque copy of the whole instance.
func (c *AuditChainBatch) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the instance state with a snapshot.
func (c *AuditChainBatch) Restore(data []byte) error {
	return errNotImplemented
}
