package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"io"
	"sort"
	"sync"
)

// Errors reported by the audit event spool.
var (
	ErrInvalidInput = errors.New("invalid input")
	ErrEventQuota   = errors.New("event quota exhausted")
	ErrSegmentQuota = errors.New("segment quota exhausted")
	ErrEventBudget  = errors.New("event byte budget exhausted")
	ErrEventMissing = errors.New("event not tracked")
	ErrEmptySegment = errors.New("active segment empty")
	ErrBadSnapshot  = errors.New("malformed snapshot")
)

// Config bounds one audit event spool instance.
type Config struct {
	MaxEvents     int
	MaxSegment    int
	MaxSegments   int
	MaxEventBytes int
	BatchLimit    int
	ByteBudget    int
}

// Stats counts the activity of one audit event spool instance.
type Stats struct {
	Events     int
	Appended   int
	Duplicates int
	Sealed     int
	Segments   int
	Compacted  int
	Restored   int
	Batches    int
	Actors     int
	Bytes      int
	Generation uint64
}

// Event is one audit event submitted by a collector.
type Event struct {
	ID      string
	Actor   string
	Action  string
	Payload []byte
}

// AppendResult is the disposition of one submitted event.
type AppendResult struct {
	EventID   string
	Position  uint64
	Segment   uint64
	Accepted  bool
	Duplicate bool
	Bytes     int
	InSegment int
}

// BatchResult summarises one batch append.
type BatchResult struct {
	Submitted  int
	Accepted   int
	Duplicates int
	Rejected   int
	Position   uint64
	Results    []AppendResult
}

// EventView is the externally visible shape of one recorded event.
type EventView struct {
	ID       string
	Actor    string
	Action   string
	Position uint64
	Segment  uint64
	Bytes    int
}

// SegmentView is the externally visible shape of one segment.
type SegmentView struct {
	ID            uint64
	FirstPosition uint64
	LastPosition  uint64
	Events        int
	Bytes         int
	Sealed        bool
}

// Head is the visible position of the spool.
type Head struct {
	Segment  uint64
	Position uint64
	Events   int
	Segments int
	InActive int
	Bytes    int
}

// Compaction reports how much one cleanup of old segments removed.
type Compaction struct {
	Dropped  int
	Bytes    int
	Segments int
}

// Mark is the visible marker of one checkpoint.
type Mark struct {
	Generation uint64
	Events     int
	Segments   int
	Bytes      int
}

// eventRecord is the private state of one recorded event.
type eventRecord struct {
	id       string
	actor    string
	action   string
	position uint64
	segment  uint64
	payload  int
}

// eventSegment is one immutable slice of recorded events or the active tail.
type eventSegment struct {
	id      uint64
	first   uint64
	last    uint64
	events  int
	bytes   int
	sealed  bool
	members []string
}

// AuditEventSpool keeps recorded audit events, the identity ledger that folds
// repeat deliveries and one shared byte budget across segment batches.
type AuditEventSpool struct {
	mu          sync.RWMutex
	cfg         Config
	generation  uint64
	position    uint64
	segmentID   uint64
	events      map[string]*eventRecord
	segments    map[uint64]*eventSegment
	sealedIDs   []uint64
	active      *eventSegment
	actorIndex  map[string]map[string]struct{}
	actionIndex map[string]map[string]struct{}
	stats       Stats
	mark        Mark
	marked      bool
}

const snapshotMagic = "audit-event-spool-v1"

type snapshotEnvelope struct {
	Magic   string
	Payload []byte
	Digest  []byte
}

type snapshotArchive struct {
	Config     Config
	Generation uint64
	Position   uint64
	SegmentID  uint64
	Stats      Stats
	Mark       Mark
	Marked     bool
	Segments   []snapshotSegment
	Active     snapshotSegment
	Records    []snapshotRecord
}

type snapshotSegment struct {
	ID      uint64
	First   uint64
	Last    uint64
	Events  int
	Bytes   int
	Sealed  bool
	Members []string
}

type snapshotRecord struct {
	ID       string
	Actor    string
	Action   string
	Position uint64
	Segment  uint64
	Bytes    int
}

// NewAuditEventSpool builds an empty spool with the given bounds.
func NewAuditEventSpool(cfg Config) *AuditEventSpool {
	return &AuditEventSpool{
		cfg:         cfg,
		generation:  1,
		events:      make(map[string]*eventRecord),
		segments:    make(map[uint64]*eventSegment),
		actorIndex:  make(map[string]map[string]struct{}),
		actionIndex: make(map[string]map[string]struct{}),
		active: &eventSegment{
			id:     1,
			sealed: false,
		},
		segmentID: 1,
	}
}

// Config returns the bounds the instance was built with.
func (s *AuditEventSpool) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Configure replaces the bounds after validating them.
func (s *AuditEventSpool) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
	return nil
}

// Append records one audit event, folding a repeat delivery of the same
// identity into the position it was first assigned.
func (s *AuditEventSpool) Append(ev Event) (AppendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(ev)
}

// AppendBatch records a run of audit events in one call.
func (s *AuditEventSpool) AppendBatch(events []Event) (BatchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validConfig(s.cfg) || len(events) > s.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}
	for _, ev := range events {
		if err := validateEvent(ev, s.cfg); err != nil {
			return BatchResult{}, err
		}
	}

	result := BatchResult{Submitted: len(events)}
	if len(events) == 0 {
		return result, nil
	}
	result.Results = make([]AppendResult, 0, len(events))
	for _, ev := range events {
		receipt, err := s.appendLocked(ev)
		switch {
		case err == nil:
			result.Results = append(result.Results, receipt)
			if receipt.Duplicate {
				result.Duplicates++
			} else if receipt.Accepted {
				result.Accepted++
			}
		case errors.Is(err, ErrEventQuota), errors.Is(err, ErrEventBudget):
			result.Rejected++
			result.Results = append(result.Results, AppendResult{
				EventID: ev.ID,
				Bytes:   len(ev.Payload),
			})
		default:
			return BatchResult{}, err
		}
	}
	s.stats.Batches++
	result.Position = s.position
	return result, nil
}

// Seal closes the active segment even when it is not full.
func (s *AuditEventSpool) Seal() (SegmentView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil || s.active.events == 0 {
		return SegmentView{}, ErrEmptySegment
	}
	segment := s.active
	s.sealActiveLocked()
	return segmentView(segment), nil
}

// CompactSegments drops the oldest sealed segments beyond the keep count.
func (s *AuditEventSpool) CompactSegments(keep int) (Compaction, error) {
	if keep < 0 {
		return Compaction{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	drop := len(s.sealedIDs) - keep
	if drop < 0 {
		drop = 0
	}
	result := Compaction{}
	for i := 0; i < drop; i++ {
		id := s.sealedIDs[i]
		segment, ok := s.segments[id]
		if !ok {
			continue
		}
		s.dropSegmentLocked(segment)
		result.Dropped++
		result.Bytes += segment.bytes
	}
	if drop > 0 {
		s.sealedIDs = append([]uint64(nil), s.sealedIDs[drop:]...)
		s.stats.Segments = len(s.sealedIDs)
		s.stats.Compacted += result.Dropped
	}
	result.Segments = len(s.sealedIDs)
	return result, nil
}

// Event reports one recorded event by identifier.
func (s *AuditEventSpool) Event(eventID string) (EventView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, ok := s.events[eventID]
	if !ok {
		return EventView{}, false
	}
	return EventView{
		ID:       record.id,
		Actor:    record.actor,
		Action:   record.action,
		Position: record.position,
		Segment:  record.segment,
		Bytes:    record.payload,
	}, true
}

// Position reports the position assigned to one event identifier.
func (s *AuditEventSpool) Position(eventID string) (uint64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, ok := s.events[eventID]
	if !ok {
		return 0, false
	}
	return record.position, true
}

// Segment reports one segment by identifier.
func (s *AuditEventSpool) Segment(segment uint64) (SegmentView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, ok := s.segments[segment]
	if !ok {
		return SegmentView{}, false
	}
	return segmentView(record), true
}

// SegmentIDs reports the sealed segment identifiers in seal order.
func (s *AuditEventSpool) SegmentIDs() []uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]uint64(nil), s.sealedIDs...)
}

// Head reports the visible position of the spool.
func (s *AuditEventSpool) Head() (Head, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.position == 0 {
		return Head{}, false
	}
	head := Head{
		Segment:  s.active.id,
		Position: s.position,
		Events:   len(s.events),
		Segments: len(s.sealedIDs),
		InActive: s.active.events,
		Bytes:    s.stats.Bytes,
	}
	return head, true
}

// Events reports the recorded event identifiers in lexical order.
func (s *AuditEventSpool) Events() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]string, 0, len(s.events))
	for id := range s.events {
		result = append(result, id)
	}
	sort.Strings(result)
	return result
}

// EventCount reports how many distinct events are retained.
func (s *AuditEventSpool) EventCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.events)
}

// SegmentCount reports how many sealed segments are retained.
func (s *AuditEventSpool) SegmentCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sealedIDs)
}

// ActorEvents reports the event identifiers recorded for one actor in lexical
// order.
func (s *AuditEventSpool) ActorEvents(actor string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sortedSet(s.actorIndex[actor])
}

// ActionEvents reports the event identifiers recorded for one action in lexical
// order.
func (s *AuditEventSpool) ActionEvents(action string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sortedSet(s.actionIndex[action])
}

// Actors reports the actor names present in the index in lexical order.
func (s *AuditEventSpool) Actors() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]string, 0, len(s.actorIndex))
	for actor := range s.actorIndex {
		result = append(result, actor)
	}
	sort.Strings(result)
	return result
}

// Bytes reports the retained payload bytes of the instance.
func (s *AuditEventSpool) Bytes() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stats.Bytes
}

// Budget reports the current payload byte budget.
func (s *AuditEventSpool) Budget() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.ByteBudget
}

// SetBudget replaces the payload byte budget after validating it.
func (s *AuditEventSpool) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.ByteBudget = bytes
	return nil
}

// SetSegmentSize replaces the per-segment event limit after validating it.
func (s *AuditEventSpool) SetSegmentSize(events int) error {
	if events <= 0 {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.MaxSegment = events
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (s *AuditEventSpool) Checkpoint() (Mark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	s.marked = true
	s.mark = s.currentMarkLocked()
	s.stats.Generation = s.generation
	return s.mark, nil
}

// MarkPoint reports the current checkpoint marker.
func (s *AuditEventSpool) MarkPoint() (Mark, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.marked {
		return Mark{}, false
	}
	return s.mark, true
}

// Generation reports the current checkpoint generation.
func (s *AuditEventSpool) Generation() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.generation
}

// Stats reports the counters of the instance.
func (s *AuditEventSpool) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	stats := s.stats
	stats.Events = len(s.events)
	stats.Segments = len(s.sealedIDs)
	stats.Actors = len(s.actorIndex)
	stats.Generation = s.generation
	return stats
}

// Snapshot exports an opaque copy of the whole instance.
func (s *AuditEventSpool) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.generation++
	s.marked = true
	s.mark = s.currentMarkLocked()
	s.stats.Generation = s.generation

	archive := s.archiveLocked()
	var encoded bytes.Buffer
	if err := gob.NewEncoder(&encoded).Encode(archive); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(encoded.Bytes())
	envelope := snapshotEnvelope{
		Magic:   snapshotMagic,
		Payload: encoded.Bytes(),
		Digest:  sum[:],
	}
	var snapshot bytes.Buffer
	if err := gob.NewEncoder(&snapshot).Encode(envelope); err != nil {
		return nil, err
	}
	return snapshot.Bytes(), nil
}

// Restore replaces the instance state with a snapshot.
func (s *AuditEventSpool) Restore(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	archive, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	if err := validateArchive(archive); err != nil {
		return ErrBadSnapshot
	}

	events := make(map[string]*eventRecord, len(archive.Records))
	actorIndex := make(map[string]map[string]struct{})
	actionIndex := make(map[string]map[string]struct{})
	for _, record := range archive.Records {
		event := &eventRecord{
			id:       record.ID,
			actor:    record.Actor,
			action:   record.Action,
			position: record.Position,
			segment:  record.Segment,
			payload:  record.Bytes,
		}
		events[event.id] = event
		addToIndex(actorIndex, event.actor, event.id)
		addToIndex(actionIndex, event.action, event.id)
	}

	segments := make(map[uint64]*eventSegment, len(archive.Segments))
	for _, segment := range archive.Segments {
		segments[segment.ID] = &eventSegment{
			id:      segment.ID,
			first:   segment.First,
			last:    segment.Last,
			events:  segment.Events,
			bytes:   segment.Bytes,
			sealed:  true,
			members: append([]string(nil), segment.Members...),
		}
	}
	active := &eventSegment{
		id:      archive.Active.ID,
		first:   archive.Active.First,
		last:    archive.Active.Last,
		events:  archive.Active.Events,
		bytes:   archive.Active.Bytes,
		sealed:  false,
		members: append([]string(nil), archive.Active.Members...),
	}
	sealedIDs := make([]uint64, 0, len(archive.Segments))
	for _, segment := range archive.Segments {
		sealedIDs = append(sealedIDs, segment.ID)
	}

	stats := archive.Stats
	stats.Events = len(events)
	stats.Segments = len(sealedIDs)
	stats.Actors = len(actorIndex)
	stats.Bytes = retainedBytes(archive.Segments, archive.Active)
	stats.Generation = archive.Generation
	stats.Restored = archive.Stats.Restored + 1

	s.cfg = archive.Config
	s.generation = archive.Generation
	s.position = archive.Position
	s.segmentID = archive.SegmentID
	s.events = events
	s.segments = segments
	s.sealedIDs = sealedIDs
	s.active = active
	s.actorIndex = actorIndex
	s.actionIndex = actionIndex
	s.stats = stats
	s.mark = archive.Mark
	s.marked = archive.Marked
	return nil
}

func (s *AuditEventSpool) appendLocked(ev Event) (AppendResult, error) {
	if !validConfig(s.cfg) {
		return AppendResult{}, ErrInvalidInput
	}
	if err := validateEvent(ev, s.cfg); err != nil {
		return AppendResult{}, err
	}

	if first, ok := s.events[ev.ID]; ok {
		s.stats.Duplicates++
		inSegment := 0
		if segment := s.segmentForRecordLocked(first); segment != nil && segment.first != 0 {
			inSegment = int(first.position-segment.first) + 1
		}
		return AppendResult{
			EventID:   first.id,
			Position:  first.position,
			Segment:   first.segment,
			Duplicate: true,
			Bytes:     first.payload,
			InSegment: inSegment,
		}, nil
	}

	if len(s.events) >= s.cfg.MaxEvents {
		return AppendResult{}, ErrEventQuota
	}
	if s.stats.Bytes+len(ev.Payload) > s.cfg.ByteBudget {
		return AppendResult{}, ErrEventBudget
	}

	if s.active == nil || s.active.events >= s.cfg.MaxSegment {
		if s.active != nil && s.active.events > 0 {
			s.sealActiveLocked()
		}
	}

	s.position++
	if s.active.events == 0 {
		s.active.first = s.position
	}
	s.active.last = s.position
	s.active.events++
	s.active.bytes += len(ev.Payload)
	s.active.members = append(s.active.members, ev.ID)

	record := &eventRecord{
		id:       ev.ID,
		actor:    ev.Actor,
		action:   ev.Action,
		position: s.position,
		segment:  s.active.id,
		payload:  len(ev.Payload),
	}
	s.events[record.id] = record
	addToIndex(s.actorIndex, record.actor, record.id)
	addToIndex(s.actionIndex, record.action, record.id)
	s.stats.Appended++
	s.stats.Events = len(s.events)
	s.stats.Bytes += record.payload
	s.stats.Actors = len(s.actorIndex)

	receipt := AppendResult{
		EventID:   record.id,
		Position:  record.position,
		Segment:   record.segment,
		Accepted:  true,
		Bytes:     record.payload,
		InSegment: s.active.events,
	}
	if s.active.events >= s.cfg.MaxSegment {
		s.sealActiveLocked()
	}
	s.stats.Generation = s.generation
	return receipt, nil
}

func (s *AuditEventSpool) segmentForRecordLocked(record *eventRecord) *eventSegment {
	if record.segment == s.active.id {
		return s.active
	}
	return s.segments[record.segment]
}

func (s *AuditEventSpool) sealActiveLocked() {
	segment := s.active
	segment.sealed = true
	s.segments[segment.id] = segment
	s.sealedIDs = append(s.sealedIDs, segment.id)
	s.stats.Sealed++
	s.segmentID = segment.id + 1
	s.active = &eventSegment{id: s.segmentID, sealed: false}
	s.stats.Segments = len(s.sealedIDs)
}

func (s *AuditEventSpool) dropSegmentLocked(segment *eventSegment) {
	for _, id := range segment.members {
		record, ok := s.events[id]
		if !ok {
			continue
		}
		delete(s.events, id)
		removeFromIndex(s.actorIndex, record.actor, id)
		removeFromIndex(s.actionIndex, record.action, id)
	}
	delete(s.segments, segment.id)
	s.stats.Events = len(s.events)
	s.stats.Bytes -= segment.bytes
	if s.stats.Bytes < 0 {
		s.stats.Bytes = 0
	}
	s.stats.Actors = len(s.actorIndex)
}

func (s *AuditEventSpool) currentMarkLocked() Mark {
	return Mark{
		Generation: s.generation,
		Events:     len(s.events),
		Segments:   len(s.sealedIDs),
		Bytes:      s.stats.Bytes,
	}
}

func (s *AuditEventSpool) archiveLocked() snapshotArchive {
	records := make([]snapshotRecord, 0, len(s.events))
	for _, record := range s.events {
		records = append(records, snapshotRecord{
			ID:       record.id,
			Actor:    record.actor,
			Action:   record.action,
			Position: record.position,
			Segment:  record.segment,
			Bytes:    record.payload,
		})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Position < records[j].Position })

	segments := make([]snapshotSegment, 0, len(s.sealedIDs))
	for _, id := range s.sealedIDs {
		segment, ok := s.segments[id]
		if !ok {
			continue
		}
		segments = append(segments, snapshotSegmentOf(segment))
	}

	return snapshotArchive{
		Config:     s.cfg,
		Generation: s.generation,
		Position:   s.position,
		SegmentID:  s.segmentID,
		Stats:      s.stats,
		Mark:       s.mark,
		Marked:     s.marked,
		Segments:   segments,
		Active:     snapshotSegmentOf(s.active),
		Records:    records,
	}
}

func decodeSnapshot(data []byte) (snapshotArchive, error) {
	var envelope snapshotEnvelope
	decoder := gob.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&envelope); err != nil {
		return snapshotArchive{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return snapshotArchive{}, errors.New("trailing snapshot data")
	}
	if envelope.Magic != snapshotMagic {
		return snapshotArchive{}, errors.New("bad snapshot magic")
	}
	sum := sha256.Sum256(envelope.Payload)
	if len(envelope.Digest) != len(sum) || !bytes.Equal(envelope.Digest, sum[:]) {
		return snapshotArchive{}, errors.New("bad snapshot digest")
	}

	var archive snapshotArchive
	payloadDecoder := gob.NewDecoder(bytes.NewReader(envelope.Payload))
	if err := payloadDecoder.Decode(&archive); err != nil {
		return snapshotArchive{}, err
	}
	var extraArchive any
	if err := payloadDecoder.Decode(&extraArchive); err != io.EOF {
		return snapshotArchive{}, errors.New("trailing snapshot payload")
	}
	return archive, nil
}

func validateArchive(archive snapshotArchive) error {
	if !validConfig(archive.Config) || archive.Generation == 0 || archive.SegmentID == 0 {
		return ErrBadSnapshot
	}
	if archive.Active.ID == 0 || archive.Active.Sealed {
		return ErrBadSnapshot
	}

	events := make(map[string]uint64, len(archive.Records))
	positions := make(map[uint64]struct{}, len(archive.Records))
	for _, record := range archive.Records {
		if record.ID == "" || record.Actor == "" || record.Action == "" {
			return ErrBadSnapshot
		}
		if record.Position == 0 || record.Segment == 0 || record.Bytes < 0 ||
			record.Bytes > archive.Config.MaxEventBytes {
			return ErrBadSnapshot
		}
		if _, exists := events[record.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := positions[record.Position]; exists {
			return ErrBadSnapshot
		}
		events[record.ID] = record.Segment
		positions[record.Position] = struct{}{}
	}

	segmentByID := make(map[uint64]snapshotSegment, len(archive.Segments))
	lastSegmentID := uint64(0)
	lastLastPosition := uint64(0)
	for _, segment := range archive.Segments {
		if segment.ID == 0 || !segment.Sealed || segment.Events <= 0 ||
			segment.First == 0 || segment.Last < segment.First {
			return ErrBadSnapshot
		}
		if segment.ID <= lastSegmentID {
			return ErrBadSnapshot
		}
		if lastLastPosition != 0 && segment.First <= lastLastPosition {
			return ErrBadSnapshot
		}
		if int(segment.Last-segment.First)+1 != segment.Events ||
			len(segment.Members) != segment.Events {
			return ErrBadSnapshot
		}
		if _, exists := segmentByID[segment.ID]; exists {
			return ErrBadSnapshot
		}
		segmentByID[segment.ID] = segment
		lastSegmentID = segment.ID
		lastLastPosition = segment.Last
	}
	if archive.Active.ID <= lastSegmentID {
		return ErrBadSnapshot
	}
	if archive.SegmentID < archive.Active.ID {
		return ErrBadSnapshot
	}
	if archive.Active.Events > 0 {
		if archive.Active.First == 0 || archive.Active.Last < archive.Active.First ||
			int(archive.Active.Last-archive.Active.First)+1 != archive.Active.Events ||
			len(archive.Active.Members) != archive.Active.Events ||
			archive.Active.First <= lastLastPosition {
			return ErrBadSnapshot
		}
	} else if archive.Active.First != 0 || archive.Active.Last != 0 ||
		archive.Active.Bytes != 0 || len(archive.Active.Members) != 0 {
		return ErrBadSnapshot
	}

	recordByID := make(map[string]snapshotRecord, len(archive.Records))
	for _, record := range archive.Records {
		recordByID[record.ID] = record
	}

	verifySegment := func(segment snapshotSegment) error {
		bytesTotal := 0
		expectedPosition := segment.First
		for index, id := range segment.Members {
			record, ok := recordByID[id]
			if !ok || record.Segment != segment.ID || record.Position != expectedPosition+uint64(index) {
				return ErrBadSnapshot
			}
			bytesTotal += record.Bytes
		}
		if bytesTotal != segment.Bytes {
			return ErrBadSnapshot
		}
		return nil
	}
	for _, segment := range archive.Segments {
		if err := verifySegment(segment); err != nil {
			return err
		}
	}
	if err := verifySegment(archive.Active); err != nil {
		return err
	}

	if len(recordByID) != len(events) {
		return ErrBadSnapshot
	}
	maxPosition := uint64(0)
	for position := range positions {
		if position > maxPosition {
			maxPosition = position
		}
	}
	if maxPosition > archive.Position {
		return ErrBadSnapshot
	}
	if archive.Marked && (archive.Mark.Generation != archive.Generation ||
		archive.Mark.Events > len(archive.Records) ||
		archive.Mark.Segments > len(archive.Segments)) {
		return ErrBadSnapshot
	}
	return nil
}

func validateEvent(ev Event, cfg Config) error {
	if ev.ID == "" || ev.Actor == "" || ev.Action == "" {
		return ErrInvalidInput
	}
	if len(ev.Payload) > cfg.MaxEventBytes {
		return ErrInvalidInput
	}
	return nil
}

func validConfig(cfg Config) bool {
	return cfg.MaxEvents > 0 &&
		cfg.MaxSegment > 0 &&
		cfg.MaxSegments > 0 &&
		cfg.MaxEventBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.ByteBudget > 0
}

func segmentView(segment *eventSegment) SegmentView {
	return SegmentView{
		ID:            segment.id,
		FirstPosition: segment.first,
		LastPosition:  segment.last,
		Events:        segment.events,
		Bytes:         segment.bytes,
		Sealed:        segment.sealed,
	}
}

func snapshotSegmentOf(segment *eventSegment) snapshotSegment {
	return snapshotSegment{
		ID:      segment.id,
		First:   segment.first,
		Last:    segment.last,
		Events:  segment.events,
		Bytes:   segment.bytes,
		Sealed:  segment.sealed,
		Members: append([]string(nil), segment.members...),
	}
}

func addToIndex(index map[string]map[string]struct{}, key, id string) {
	set := index[key]
	if set == nil {
		set = make(map[string]struct{})
		index[key] = set
	}
	set[id] = struct{}{}
}

func removeFromIndex(index map[string]map[string]struct{}, key, id string) {
	set := index[key]
	if set == nil {
		return
	}
	delete(set, id)
	if len(set) == 0 {
		delete(index, key)
	}
}

func sortedSet(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	result := make([]string, 0, len(set))
	for id := range set {
		result = append(result, id)
	}
	sort.Strings(result)
	return result
}

func retainedBytes(segments []snapshotSegment, active snapshotSegment) int {
	total := active.Bytes
	for _, segment := range segments {
		total += segment.Bytes
	}
	return total
}
