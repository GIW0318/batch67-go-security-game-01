package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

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

const (
	snapshotMagic      = "AUDITBC1"
	snapshotVersion    = uint16(1)
	snapshotHeaderSize = 18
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
	Compacted  int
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
	mu            sync.Mutex
	cfg           Config
	generation    uint64
	witness       *Witness
	streams       map[string]*auditStream
	stats         Stats
	retiredSealed int
}

type auditStream struct {
	id          string
	next        uint64
	tip         uint64
	active      *auditSegment
	sealedOrder []uint64
	segments    map[uint64]*auditSegment
	records     map[uint64]*auditRecord
	pending     map[uint64]pendingAudit
	bytes       int
}

type pendingAudit struct {
	seq     uint64
	actor   string
	action  string
	payload []byte
}

type auditRecord struct {
	seq     uint64
	actor   string
	action  string
	payload []byte
	segment uint64
}

type auditSegment struct {
	id      uint64
	first   uint64
	last    uint64
	records int
	bytes   int
	sealed  bool
}

type snapshotFile struct {
	Generation    uint64
	Config        Config
	Stats         Stats
	Witness       *Witness
	RetiredSealed int
	Streams       []snapshotStream
}

type snapshotStream struct {
	ID      string
	Next    uint64
	Tip     uint64
	Bytes   int
	Active  *snapshotSegment
	Sealed  []snapshotSegment
	Records []snapshotRecord
	Pending []snapshotPending
}

type snapshotSegment struct {
	ID      uint64
	First   uint64
	Last    uint64
	Records int
	Bytes   int
}

type snapshotRecord struct {
	Seq     uint64
	Actor   string
	Action  string
	Payload []byte
	Segment uint64
}

type snapshotPending struct {
	Seq     uint64
	Actor   string
	Action  string
	Payload []byte
}

type restoredState struct {
	generation    uint64
	cfg           Config
	stats         Stats
	witness       *Witness
	retiredSealed int
	streams       map[string]*auditStream
}

type segmentAggregate struct {
	count int
	bytes int
	first uint64
	last  uint64
}

func validConfig(cfg Config) bool {
	return cfg.MaxStreams > 0 &&
		cfg.MaxPending > 0 &&
		cfg.MaxRecordBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.SegmentRecords > 0 &&
		cfg.MaxSegments > 0 &&
		cfg.ByteBudget > 0
}

func cloneBytes(payload []byte) []byte {
	if len(payload) == 0 {
		return nil
	}
	cloned := make([]byte, len(payload))
	copy(cloned, payload)
	return cloned
}

// NewAuditChainBatch builds an empty audit chain instance with the given
// bounds.
func NewAuditChainBatch(cfg Config) *AuditChainBatch {
	return &AuditChainBatch{
		cfg:        cfg,
		generation: 1,
		streams:    make(map[string]*auditStream),
		stats:      Stats{Generation: 1},
	}
}

// Config returns the bounds the instance was built with.
func (c *AuditChainBatch) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds after validating them.
func (c *AuditChainBatch) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// RegisterStream starts tracking one audit source.
func (c *AuditChainBatch) RegisterStream(streamID string) error {
	if streamID == "" {
		return ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		return ErrInvalidArgument
	}
	if _, exists := c.streams[streamID]; exists {
		return ErrStreamExists
	}
	if len(c.streams) >= c.cfg.MaxStreams {
		return ErrStreamBudget
	}

	active := &auditSegment{id: 1}
	stream := &auditStream{
		id:       streamID,
		next:     1,
		active:   active,
		segments: map[uint64]*auditSegment{active.id: active},
		records:  make(map[uint64]*auditRecord),
		pending:  make(map[uint64]pendingAudit),
	}
	c.streams[streamID] = stream
	c.reconcileStatsLocked()
	return nil
}

// RetireStream stops tracking one audit source.
func (c *AuditChainBatch) RetireStream(streamID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream, exists := c.streams[streamID]
	if !exists {
		return ErrStreamMissing
	}

	c.retiredSealed += len(stream.sealedOrder)
	c.stats.Bytes -= stream.bytes
	c.stats.Pending -= len(stream.pending)
	delete(c.streams, streamID)
	c.reconcileStatsLocked()
	return nil
}

// Streams reports the registered stream identifiers in lexical order.
func (c *AuditChainBatch) Streams() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	ids := make([]string, 0, len(c.streams))
	for streamID := range c.streams {
		ids = append(ids, streamID)
	}
	sort.Strings(ids)
	return ids
}

// StreamInfo reports the visible state of one stream.
func (c *AuditChainBatch) StreamInfo(streamID string) (StreamInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream, exists := c.streams[streamID]
	if !exists {
		return StreamInfo{}, false
	}
	return StreamInfo{
		StreamID: streamID,
		Tip:      stream.tip,
		Pending:  len(stream.pending),
		Segments: len(stream.sealedOrder),
		Bytes:    stream.bytes,
	}, true
}

// Append submits one audit event carrying an externally assigned sequence.
func (c *AuditChainBatch) Append(streamID string, seq uint64, actor, action string, payload []byte) (Receipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.appendLocked(streamID, Entry{
		Seq:     seq,
		Actor:   actor,
		Action:  action,
		Payload: payload,
	})
}

func duplicateReceiptLocked(stream *auditStream, entry Entry) Receipt {
	return Receipt{
		StreamID:  stream.id,
		Seq:       entry.Seq,
		Outcome:   OutcomeDuplicate,
		Committed: false,
		Pending:   len(stream.pending),
		Tip:       stream.tip,
		Segment:   stream.active.id,
		Bytes:     len(entry.Payload),
	}
}

func currentReceiptLocked(stream *auditStream, entry Entry, outcome string, committed bool, payloadBytes int) Receipt {
	return Receipt{
		StreamID:  stream.id,
		Seq:       entry.Seq,
		Outcome:   outcome,
		Committed: committed,
		Pending:   len(stream.pending),
		Tip:       stream.tip,
		Segment:   stream.active.id,
		Bytes:     payloadBytes,
	}
}

func (c *AuditChainBatch) appendLocked(streamID string, entry Entry) (Receipt, error) {
	if !validConfig(c.cfg) {
		return Receipt{}, ErrInvalidArgument
	}
	stream := c.streams[streamID]
	if stream == nil {
		return Receipt{}, ErrStreamMissing
	}
	if entry.Seq == 0 {
		return Receipt{}, ErrInvalidArgument
	}

	// The tip is the high-water mark of every sequence ever committed for
	// this source. Pruning removes visible records but never reopens a
	// sequence number.
	if entry.Seq <= stream.tip {
		return duplicateReceiptLocked(stream, entry), ErrSequenceTaken
	}
	if _, exists := stream.pending[entry.Seq]; exists {
		return duplicateReceiptLocked(stream, entry), ErrSequenceTaken
	}
	if _, exists := stream.records[entry.Seq]; exists {
		return duplicateReceiptLocked(stream, entry), ErrSequenceTaken
	}
	if len(entry.Payload) > c.cfg.MaxRecordBytes {
		return Receipt{}, ErrInvalidArgument
	}

	payload := cloneBytes(entry.Payload)
	payloadBytes := len(payload)

	if entry.Seq > stream.next {
		if len(stream.pending) >= c.cfg.MaxPending {
			return Receipt{}, ErrPendingBudget
		}
		if c.stats.Bytes+payloadBytes > c.cfg.ByteBudget {
			return Receipt{}, ErrByteBudget
		}

		stream.pending[entry.Seq] = pendingAudit{
			seq:     entry.Seq,
			actor:   entry.Actor,
			action:  entry.Action,
			payload: payload,
		}
		stream.bytes += payloadBytes
		c.stats.Bytes += payloadBytes
		c.stats.Pending++
		c.stats.Appended++

		return currentReceiptLocked(stream, entry, OutcomePending, false, payloadBytes), nil
	}

	if c.stats.Bytes+payloadBytes > c.cfg.ByteBudget {
		return Receipt{}, ErrByteBudget
	}

	receipt, err := c.commitExpectedLocked(stream, entry, payload)
	if err != nil {
		return receipt, err
	}
	if record, exists := stream.records[entry.Seq]; exists {
		receipt.Segment = record.segment
	}
	c.stats.Appended++
	return receipt, nil
}

func (c *AuditChainBatch) commitExpectedLocked(stream *auditStream, entry Entry, payload []byte) (Receipt, error) {
	payloadBytes := len(payload)

	drainCount := 0
	for probeSeq := entry.Seq + 1; ; probeSeq++ {
		if _, exists := stream.pending[probeSeq]; !exists {
			break
		}
		drainCount++
	}
	requiredRolls := c.requiredSegmentRollsLocked(stream, 1+drainCount)
	if len(stream.sealedOrder)+requiredRolls > c.cfg.MaxSegments {
		return Receipt{}, ErrSegmentBudget
	}

	if err := c.ensureActiveCapacityLocked(stream); err != nil {
		return Receipt{}, err
	}

	c.commitRecordLocked(stream, entry.Seq, entry.Actor, entry.Action, payload, true)

	for {
		waiting, exists := stream.pending[stream.next]
		if !exists {
			break
		}
		if err := c.ensureActiveCapacityLocked(stream); err != nil {
			return currentReceiptLocked(stream, entry, OutcomeCommitted, true, payloadBytes), err
		}

		delete(stream.pending, stream.next)
		c.stats.Pending--
		c.commitRecordLocked(stream, waiting.seq, waiting.actor, waiting.action, waiting.payload, false)
	}

	return currentReceiptLocked(stream, entry, OutcomeCommitted, true, payloadBytes), nil
}

func (c *AuditChainBatch) requiredSegmentRollsLocked(stream *auditStream, totalRecords int) int {
	limit := c.cfg.SegmentRecords
	currentRecords := stream.active.records
	if currentRecords >= limit {
		return (totalRecords + limit - 1) / limit
	}

	capacity := limit - currentRecords
	if totalRecords <= capacity {
		return 0
	}
	remainingRecords := totalRecords - capacity
	return (remainingRecords + limit - 1) / limit
}

func (c *AuditChainBatch) ensureActiveCapacityLocked(stream *auditStream) error {
	if stream.active.records < c.cfg.SegmentRecords {
		return nil
	}
	return c.rollActiveLocked(stream)
}

func (c *AuditChainBatch) rollActiveLocked(stream *auditStream) error {
	if len(stream.sealedOrder) >= c.cfg.MaxSegments {
		return ErrSegmentBudget
	}

	segment := stream.active
	segment.sealed = true
	stream.sealedOrder = append(stream.sealedOrder, segment.id)
	c.stats.Sealed++

	nextID := segment.id + 1
	active := &auditSegment{id: nextID}
	stream.segments[nextID] = active
	stream.active = active
	return nil
}

func (c *AuditChainBatch) commitRecordLocked(stream *auditStream, seq uint64, actor, action string, payload []byte, accountBytes bool) {
	segment := stream.active
	stream.records[seq] = &auditRecord{
		seq:     seq,
		actor:   actor,
		action:  action,
		payload: payload,
		segment: segment.id,
	}

	segment.records++
	segment.bytes += len(payload)
	if segment.records == 1 {
		segment.first = seq
		segment.last = seq
	} else {
		segment.last = seq
	}

	stream.tip = seq
	stream.next = seq + 1
	c.stats.Committed++

	if accountBytes {
		stream.bytes += len(payload)
		c.stats.Bytes += len(payload)
	}
}

// AppendBatch submits a run of audit events in one call.
func (c *AuditChainBatch) AppendBatch(streamID string, entries []Entry) (BatchResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		return BatchResult{}, ErrInvalidArgument
	}
	if c.streams[streamID] == nil {
		return BatchResult{}, ErrStreamMissing
	}
	if len(entries) > c.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidArgument
	}

	c.stats.Batches++
	result := BatchResult{Receipts: make([]Receipt, 0, len(entries))}

	for _, entry := range entries {
		receipt, err := c.appendLocked(streamID, entry)
		result.Receipts = append(result.Receipts, receipt)
		if err == nil {
			result.Accepted++
			if receipt.Committed {
				result.Committed++
			} else {
				result.Pending++
			}
			continue
		}
		if errors.Is(err, ErrSequenceTaken) {
			result.Duplicates++
			continue
		}
		result.Tip = c.streams[streamID].tip
		return result, err
	}

	result.Tip = c.streams[streamID].tip
	return result, nil
}

// Seal closes the active segment of one stream.
func (c *AuditChainBatch) Seal(streamID string) (SegmentView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		return SegmentView{}, ErrInvalidArgument
	}
	stream := c.streams[streamID]
	if stream == nil {
		return SegmentView{}, ErrStreamMissing
	}
	if len(stream.sealedOrder) >= c.cfg.MaxSegments {
		return SegmentView{}, ErrSegmentBudget
	}

	segment := stream.active
	segment.sealed = true
	stream.sealedOrder = append(stream.sealedOrder, segment.id)
	c.stats.Sealed++

	nextID := segment.id + 1
	stream.active = &auditSegment{id: nextID}
	stream.segments[nextID] = stream.active

	return segmentView(streamID, segment), nil
}

// PruneSegments drops the oldest sealed segments of one stream while keeping
// the requested number of newest segments.
func (c *AuditChainBatch) PruneSegments(streamID string, keep int) (int, error) {
	if keep < 0 {
		return 0, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return 0, ErrStreamMissing
	}

	freedBytes := 0
	for len(stream.sealedOrder) > keep {
		segmentID := stream.sealedOrder[0]
		segment := stream.segments[segmentID]
		if segment == nil {
			return freedBytes, ErrBadSnapshot
		}

		if segment.records > 0 {
			for seq := segment.first; ; seq++ {
				delete(stream.records, seq)
				if seq == segment.last {
					break
				}
			}
		}

		freedBytes += segment.bytes
		stream.bytes -= segment.bytes
		c.stats.Bytes -= segment.bytes
		c.stats.Compacted++

		delete(stream.segments, segmentID)
		stream.sealedOrder = stream.sealedOrder[1:]
	}

	c.reconcileStatsLocked()
	return freedBytes, nil
}

// VerifyRange checks one committed sequence range of a stream.
func (c *AuditChainBatch) VerifyRange(streamID string, from, to uint64) (VerifyResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return VerifyResult{}, ErrStreamMissing
	}
	if from == 0 || to == 0 || from > to {
		return VerifyResult{}, ErrInvalidArgument
	}
	return c.verifyRangeLocked(stream, from, to), nil
}

// VerifyAll checks every currently retained committed record of one stream.
func (c *AuditChainBatch) VerifyAll(streamID string) (VerifyResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return VerifyResult{}, ErrStreamMissing
	}
	if len(stream.records) == 0 {
		return VerifyResult{StreamID: streamID, Valid: true}, nil
	}

	var first, last uint64
	for seq := range stream.records {
		if first == 0 || seq < first {
			first = seq
		}
		if seq > last {
			last = seq
		}
	}
	return c.verifyRangeLocked(stream, first, last), nil
}

func (c *AuditChainBatch) verifyRangeLocked(stream *auditStream, from, to uint64) VerifyResult {
	result := VerifyResult{StreamID: stream.id, FirstSeq: from, LastSeq: to, Valid: true}

	aggregates := make(map[uint64]*segmentAggregate)
	for _, record := range stream.records {
		aggregate := aggregates[record.segment]
		if aggregate == nil {
			aggregate = &segmentAggregate{first: record.seq}
			aggregates[record.segment] = aggregate
		}
		aggregate.count++
		aggregate.bytes += len(record.payload)
		if record.seq < aggregate.first {
			aggregate.first = record.seq
		}
		if record.seq > aggregate.last {
			aggregate.last = record.seq
		}
	}

	segmentSet := make(map[uint64]struct{})
	for seq := from; ; seq++ {
		record, exists := stream.records[seq]
		if !exists {
			result.Valid = false
		} else {
			result.Checked++
			segmentSet[record.segment] = struct{}{}
			segment := stream.segments[record.segment]
			if segment == nil || record.seq < segment.first || record.seq > segment.last {
				result.Valid = false
			}
		}
		if seq == to {
			break
		}
	}

	for segmentID := range segmentSet {
		segment := stream.segments[segmentID]
		aggregate := aggregates[segmentID]
		if segment == nil || aggregate == nil ||
			segment.records != aggregate.count ||
			segment.bytes != aggregate.bytes ||
			segment.first != aggregate.first ||
			segment.last != aggregate.last {
			result.Valid = false
		}
	}

	result.Segments = len(segmentSet)
	return result
}

// Tip reports the visible chain position of one stream.
func (c *AuditChainBatch) Tip(streamID string) (Tip, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return Tip{}, false
	}
	return Tip{
		StreamID: streamID,
		Seq:      stream.tip,
		Segment:  stream.active.id,
		Records:  len(stream.records),
		Pending:  len(stream.pending),
	}, true
}

// Record reports one committed event.
func (c *AuditChainBatch) Record(streamID string, seq uint64) (RecordView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return RecordView{}, false
	}
	record, exists := stream.records[seq]
	if !exists {
		return RecordView{}, false
	}
	return RecordView{
		StreamID: streamID,
		Seq:      record.seq,
		Actor:    record.actor,
		Action:   record.action,
		Bytes:    len(record.payload),
		Segment:  record.segment,
	}, true
}

// Segment reports one sealed segment.
func (c *AuditChainBatch) Segment(streamID string, segmentID uint64) (SegmentView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return SegmentView{}, false
	}
	segment := stream.segments[segmentID]
	if segment == nil || !segment.sealed {
		return SegmentView{}, false
	}
	return segmentView(streamID, segment), true
}

// SegmentIDs reports the sealed segment identifiers of one stream.
func (c *AuditChainBatch) SegmentIDs(streamID string) []uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return nil
	}
	return append([]uint64(nil), stream.sealedOrder...)
}

// BufferedCount reports how many ahead-of-time events wait in the buffer of
// one stream.
func (c *AuditChainBatch) BufferedCount(streamID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return 0
	}
	return len(stream.pending)
}

// Bytes reports the retained payload bytes of the instance.
func (c *AuditChainBatch) Bytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reconcileStatsLocked()
	return c.stats.Bytes
}

// Budget reports the current byte budget.
func (c *AuditChainBatch) Budget() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.ByteBudget
}

// SetBudget replaces the byte budget after validating it.
func (c *AuditChainBatch) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.ByteBudget = bytes
	return nil
}

// Sequence reports the next sequence number one stream will commit.
func (c *AuditChainBatch) Sequence(streamID string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	stream := c.streams[streamID]
	if stream == nil {
		return 0
	}
	return stream.next
}

func segmentView(streamID string, segment *auditSegment) SegmentView {
	return SegmentView{
		ID:       segment.id,
		StreamID: streamID,
		FirstSeq: segment.first,
		LastSeq:  segment.last,
		Records:  segment.records,
		Bytes:    segment.bytes,
		Sealed:   segment.sealed,
	}
}

func (c *AuditChainBatch) reconcileStatsLocked() {
	pending := 0
	bytes := 0
	for _, stream := range c.streams {
		pending += len(stream.pending)
		bytes += stream.bytes
	}
	c.stats.Streams = len(c.streams)
	c.stats.Pending = pending
	c.stats.Bytes = bytes
	c.stats.Generation = c.generation
}

func (c *AuditChainBatch) buildWitnessLocked() Witness {
	seq := uint64(0)
	records := 0
	for _, stream := range c.streams {
		if stream.tip > seq {
			seq = stream.tip
		}
		records += len(stream.records)
	}
	return Witness{Generation: c.generation, Streams: len(c.streams), Seq: seq, Records: records}
}

// Checkpoint advances the instance generation and returns the new marker.
func (c *AuditChainBatch) Checkpoint() (Witness, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.generation++
	c.reconcileStatsLocked()
	witness := c.buildWitnessLocked()
	c.witness = &witness
	return witness, nil
}

// Witness reports the current checkpoint marker.
func (c *AuditChainBatch) Witness() (Witness, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.witness == nil {
		return Witness{}, false
	}
	return *c.witness, true
}

// Generation reports the current checkpoint generation.
func (c *AuditChainBatch) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Stats reports the counters of the instance.
func (c *AuditChainBatch) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reconcileStatsLocked()
	return c.stats
}

// Snapshot exports an opaque copy of the whole instance.
func (c *AuditChainBatch) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.reconcileStatsLocked()
	dto := snapshotFile{
		Generation:    c.generation,
		Config:        c.cfg,
		Stats:         c.stats,
		Witness:       c.witness,
		RetiredSealed: c.retiredSealed,
		Streams:       make([]snapshotStream, 0, len(c.streams)),
	}

	streamIDs := make([]string, 0, len(c.streams))
	for streamID := range c.streams {
		streamIDs = append(streamIDs, streamID)
	}
	sort.Strings(streamIDs)

	for _, streamID := range streamIDs {
		stream := c.streams[streamID]
		streamDTO := snapshotStream{
			ID:      streamID,
			Next:    stream.next,
			Tip:     stream.tip,
			Bytes:   stream.bytes,
			Active:  segmentDTO(stream.active),
			Sealed:  make([]snapshotSegment, 0, len(stream.sealedOrder)),
			Records: make([]snapshotRecord, 0, len(stream.records)),
			Pending: make([]snapshotPending, 0, len(stream.pending)),
		}

		for _, segmentID := range stream.sealedOrder {
			streamDTO.Sealed = append(streamDTO.Sealed, *segmentDTO(stream.segments[segmentID]))
		}

		recordSeqs := make([]uint64, 0, len(stream.records))
		for seq := range stream.records {
			recordSeqs = append(recordSeqs, seq)
		}
		sort.Slice(recordSeqs, func(i, j int) bool { return recordSeqs[i] < recordSeqs[j] })
		for _, seq := range recordSeqs {
			record := stream.records[seq]
			streamDTO.Records = append(streamDTO.Records, snapshotRecord{
				Seq:     record.seq,
				Actor:   record.actor,
				Action:  record.action,
				Payload: append([]byte(nil), record.payload...),
				Segment: record.segment,
			})
		}

		pendingSeqs := make([]uint64, 0, len(stream.pending))
		for seq := range stream.pending {
			pendingSeqs = append(pendingSeqs, seq)
		}
		sort.Slice(pendingSeqs, func(i, j int) bool { return pendingSeqs[i] < pendingSeqs[j] })
		for _, seq := range pendingSeqs {
			waiting := stream.pending[seq]
			streamDTO.Pending = append(streamDTO.Pending, snapshotPending{
				Seq:     waiting.seq,
				Actor:   waiting.actor,
				Action:  waiting.action,
				Payload: append([]byte(nil), waiting.payload...),
			})
		}

		dto.Streams = append(dto.Streams, streamDTO)
	}

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(&dto); err != nil {
		return nil, fmt.Errorf("encode audit snapshot: %w", err)
	}
	bodyBytes := body.Bytes()

	var snapshot bytes.Buffer
	snapshot.WriteString(snapshotMagic)
	if err := binary.Write(&snapshot, binary.BigEndian, snapshotVersion); err != nil {
		return nil, err
	}
	if err := binary.Write(&snapshot, binary.BigEndian, uint32(len(bodyBytes))); err != nil {
		return nil, err
	}
	if err := binary.Write(&snapshot, binary.BigEndian, crc32.ChecksumIEEE(bodyBytes)); err != nil {
		return nil, err
	}
	snapshot.Write(bodyBytes)
	return snapshot.Bytes(), nil
}

func segmentDTO(segment *auditSegment) *snapshotSegment {
	if segment == nil {
		return nil
	}
	return &snapshotSegment{
		ID:      segment.id,
		First:   segment.first,
		Last:    segment.last,
		Records: segment.records,
		Bytes:   segment.bytes,
	}
}

// Restore replaces the instance state with a snapshot.
func (c *AuditChainBatch) Restore(data []byte) error {
	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	state, err := buildRestoredState(dto)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = state.cfg
	c.streams = state.streams
	c.stats = state.stats
	c.retiredSealed = state.retiredSealed
	c.generation = state.generation + 1
	c.stats.Restored++
	c.reconcileStatsLocked()
	witness := c.buildWitnessLocked()
	c.witness = &witness
	return nil
}

func decodeSnapshot(data []byte) (*snapshotFile, error) {
	if len(data) < snapshotHeaderSize || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, fmt.Errorf("%w: bad magic or length", ErrBadSnapshot)
	}

	version := binary.BigEndian.Uint16(data[8:10])
	bodyLength := int(binary.BigEndian.Uint32(data[10:14]))
	checksum := binary.BigEndian.Uint32(data[14:18])
	if version != snapshotVersion || snapshotHeaderSize+bodyLength != len(data) {
		return nil, fmt.Errorf("%w: unsupported framing", ErrBadSnapshot)
	}

	body := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != checksum {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}

	var dto snapshotFile
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&dto); err != nil {
		return nil, fmt.Errorf("%w: decode failed: %v", ErrBadSnapshot, err)
	}
	return &dto, nil
}

func badSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
}

func segmentFromDTO(dto *snapshotSegment) *auditSegment {
	return &auditSegment{
		id:      dto.ID,
		first:   dto.First,
		last:    dto.Last,
		records: dto.Records,
		bytes:   dto.Bytes,
		sealed:  true,
	}
}

func countSealedDTO(dto *snapshotFile) int {
	count := 0
	for _, stream := range dto.Streams {
		count += len(stream.Sealed)
	}
	return count
}

func validateSegmentShape(segment *auditSegment) error {
	if segment.id == 0 {
		return badSnapshot("zero segment id")
	}
	if segment.records == 0 {
		if segment.bytes != 0 || segment.first != 0 || segment.last != 0 {
			return badSnapshot("empty segment has non-zero range or bytes")
		}
		return nil
	}
	if segment.first == 0 || segment.last < segment.first || segment.records <= 0 || segment.bytes < 0 {
		return badSnapshot("invalid segment range")
	}
	if segment.records != int(segment.last-segment.first+1) {
		return badSnapshot("segment record count does not match range")
	}
	return nil
}

func buildRestoredState(dto *snapshotFile) (*restoredState, error) {
	if !validConfig(dto.Config) {
		return nil, badSnapshot("invalid config in snapshot")
	}
	if len(dto.Streams) > dto.Config.MaxStreams {
		return nil, badSnapshot("too many streams")
	}
	if dto.Stats.Generation != dto.Generation {
		return nil, badSnapshot("generation counter mismatch")
	}
	if dto.Stats.Compacted < 0 || dto.Stats.Sealed < 0 || dto.RetiredSealed < 0 ||
		dto.Stats.Compacted+dto.RetiredSealed > dto.Stats.Sealed ||
		dto.Stats.Sealed-dto.Stats.Compacted-dto.RetiredSealed != countSealedDTO(dto) {
		return nil, badSnapshot("segment counter mismatch")
	}

	streams := make(map[string]*auditStream, len(dto.Streams))
	totalPending := 0
	totalBytes := 0

	for _, streamDTO := range dto.Streams {
		if streamDTO.ID == "" {
			return nil, badSnapshot("empty stream id")
		}
		if _, exists := streams[streamDTO.ID]; exists {
			return nil, badSnapshot("duplicate stream %q", streamDTO.ID)
		}
		if streamDTO.Tip == ^uint64(0) || streamDTO.Next != streamDTO.Tip+1 {
			return nil, badSnapshot("sequence progress mismatch for %q", streamDTO.ID)
		}
		if streamDTO.Active == nil || streamDTO.Active.ID == 0 {
			return nil, badSnapshot("missing active segment for %q", streamDTO.ID)
		}

		stream := &auditStream{
			id:       streamDTO.ID,
			next:     streamDTO.Next,
			tip:      streamDTO.Tip,
			segments: make(map[uint64]*auditSegment),
			records:  make(map[uint64]*auditRecord),
			pending:  make(map[uint64]pendingAudit),
		}
		active := segmentFromDTO(streamDTO.Active)
		active.sealed = false
		stream.active = active
		stream.segments[active.id] = active

		knownSegments := map[uint64]struct{}{active.id: {}}
		previousID := uint64(0)
		for _, sealedDTO := range streamDTO.Sealed {
			if sealedDTO.ID == 0 || sealedDTO.ID <= previousID || sealedDTO.ID >= active.id {
				return nil, badSnapshot("invalid sealed segment order for %q", streamDTO.ID)
			}
			if _, exists := knownSegments[sealedDTO.ID]; exists {
				return nil, badSnapshot("duplicate segment %d", sealedDTO.ID)
			}
			segment := segmentFromDTO(&sealedDTO)
			if err := validateSegmentShape(segment); err != nil {
				return nil, err
			}
			stream.segments[segment.id] = segment
			stream.sealedOrder = append(stream.sealedOrder, segment.id)
			knownSegments[segment.id] = struct{}{}
			previousID = segment.id
		}

		aggregates := make(map[uint64]*segmentAggregate)
		knownRecords := make(map[uint64]struct{})
		streamBytes := 0
		maxRecordSeq := uint64(0)

		for _, recordDTO := range streamDTO.Records {
			if recordDTO.Seq == 0 {
				return nil, badSnapshot("zero record sequence")
			}
			if _, exists := knownRecords[recordDTO.Seq]; exists {
				return nil, badSnapshot("duplicate record sequence %d", recordDTO.Seq)
			}
			if len(recordDTO.Payload) > dto.Config.MaxRecordBytes {
				return nil, badSnapshot("record payload exceeds limit")
			}
			segment := stream.segments[recordDTO.Segment]
			if segment == nil {
				return nil, badSnapshot("record %d references missing segment", recordDTO.Seq)
			}
			if segment.records == 0 || recordDTO.Seq < segment.first || recordDTO.Seq > segment.last {
				return nil, badSnapshot("record %d outside segment %d", recordDTO.Seq, segment.id)
			}

			payload := cloneBytes(recordDTO.Payload)
			stream.records[recordDTO.Seq] = &auditRecord{
				seq:     recordDTO.Seq,
				actor:   recordDTO.Actor,
				action:  recordDTO.Action,
				payload: payload,
				segment: recordDTO.Segment,
			}
			knownRecords[recordDTO.Seq] = struct{}{}
			streamBytes += len(payload)
			if recordDTO.Seq > maxRecordSeq {
				maxRecordSeq = recordDTO.Seq
			}

			aggregate := aggregates[recordDTO.Segment]
			if aggregate == nil {
				aggregate = &segmentAggregate{first: recordDTO.Seq}
				aggregates[recordDTO.Segment] = aggregate
			}
			aggregate.count++
			aggregate.bytes += len(payload)
			if recordDTO.Seq < aggregate.first {
				aggregate.first = recordDTO.Seq
			}
			if recordDTO.Seq > aggregate.last {
				aggregate.last = recordDTO.Seq
			}
		}

		for segmentID, segment := range stream.segments {
			aggregate := aggregates[segmentID]
			if segment.records == 0 {
				if aggregate != nil || segment.bytes != 0 || segment.first != 0 || segment.last != 0 {
					return nil, badSnapshot("empty segment %d has inconsistent metadata", segmentID)
				}
				continue
			}
			if aggregate == nil || segment.records != aggregate.count || segment.bytes != aggregate.bytes ||
				segment.first != aggregate.first || segment.last != aggregate.last ||
				segment.records != int(segment.last-segment.first+1) {
				return nil, badSnapshot("segment %d count or boundary mismatch", segmentID)
			}
		}
		if len(stream.records) > 0 && maxRecordSeq != streamDTO.Tip {
			return nil, badSnapshot("stream tip does not match newest record")
		}

		knownPending := make(map[uint64]struct{})
		for _, pendingDTO := range streamDTO.Pending {
			if pendingDTO.Seq == 0 || pendingDTO.Seq < streamDTO.Next {
				return nil, badSnapshot("invalid pending sequence %d", pendingDTO.Seq)
			}
			if _, exists := knownRecords[pendingDTO.Seq]; exists {
				return nil, badSnapshot("pending sequence overlaps committed record")
			}
			if _, exists := knownPending[pendingDTO.Seq]; exists {
				return nil, badSnapshot("duplicate pending sequence %d", pendingDTO.Seq)
			}
			if len(pendingDTO.Payload) > dto.Config.MaxRecordBytes {
				return nil, badSnapshot("pending payload exceeds limit")
			}

			payload := cloneBytes(pendingDTO.Payload)
			stream.pending[pendingDTO.Seq] = pendingAudit{
				seq:     pendingDTO.Seq,
				actor:   pendingDTO.Actor,
				action:  pendingDTO.Action,
				payload: payload,
			}
			knownPending[pendingDTO.Seq] = struct{}{}
			streamBytes += len(payload)
		}
		if len(stream.pending) > dto.Config.MaxPending {
			return nil, badSnapshot("pending buffer exceeds configured limit")
		}
		if streamDTO.Bytes != streamBytes {
			return nil, badSnapshot("stream byte accounting mismatch")
		}

		stream.bytes = streamBytes
		totalPending += len(stream.pending)
		totalBytes += streamBytes
		streams[streamDTO.ID] = stream
	}

	if dto.Stats.Streams != len(streams) || dto.Stats.Pending != totalPending || dto.Stats.Bytes != totalBytes {
		return nil, badSnapshot("instance accounting mismatch")
	}

	return &restoredState{
		generation:    dto.Generation,
		cfg:           dto.Config,
		stats:         dto.Stats,
		witness:       dto.Witness,
		retiredSealed: dto.RetiredSealed,
		streams:       streams,
	}, nil
}
