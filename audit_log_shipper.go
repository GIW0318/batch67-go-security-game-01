package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the audit log shipper.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrBatchExists       = errors.New("batch already submitted")
	ErrBatchNotFound     = errors.New("batch not found")
	ErrBatchCapacity     = errors.New("batch capacity reached")
	ErrBatchState        = errors.New("batch is not in the expected state")
	ErrBatchAlreadyAcked = errors.New("batch already acknowledged")
	ErrScopeCapacity     = errors.New("scope capacity reached")
	ErrBatchTooLarge     = errors.New("batch exceeds the event limit")
	ErrSequenceExists    = errors.New("scope sequence already submitted")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// BatchState is the externally visible lifecycle state of one batch.
type BatchState string

// Batch lifecycle states.
const (
	BatchOpen   BatchState = "open"
	BatchSealed BatchState = "sealed"
	BatchAcked  BatchState = "acked"
	BatchFailed BatchState = "failed"
)

// Config bounds one audit log shipper.
type Config struct {
	// MaxBatches caps the number of batches that are not yet reclaimed.
	MaxBatches int
	// MaxEventsPerBatch caps how many events one batch may carry.
	MaxEventsPerBatch int
	// MaxScopes caps the number of delivery scopes with a cursor.
	MaxScopes int
	// BatchRetention is how many generations a terminal batch stays
	// authoritative before it may be reclaimed.
	BatchRetention uint64
}

// BatchSpec is the caller supplied definition of one batch.
type BatchSpec struct {
	BatchID string
	Scope   string
	Seq     uint64
	Events  []string
}

// BatchRecord is the externally visible state of one batch.
type BatchRecord struct {
	BatchID    string
	Scope      string
	Seq        uint64
	EventCount int
	State      BatchState
	Attempts   int
	Revision   uint64
	Generation uint64
}

// CursorRecord is the externally visible state of one delivery cursor.
type CursorRecord struct {
	Scope      string
	Cursor     uint64
	Revision   uint64
	Generation uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedBatches int
	RemainingBatches int
	Generation       uint64
}

// Stats counts the activity of one shipper.
type Stats struct {
	Batches          int
	Pending          int
	Acked            int
	Failed           int
	Events           uint64
	Submitted        uint64
	Sealed           uint64
	Acks             uint64
	Failures         uint64
	Retries          uint64
	Compactions      uint64
	ReclaimedBatches uint64
	Generation       uint64
	Revision         uint64
}

// AuditLogShipper keeps submitted batches, the delivery cursor of every
// scope and the set of acknowledged sequences coupled through one revision
// and one generation; a cursor read resolves through the scope index instead
// of walking every batch.
type AuditLogShipper struct {
	cfg            Config
	mu             sync.Mutex
	generation     uint64
	revision       uint64
	batches        map[string]*batchEntry
	scopes         map[string]*scopeEntry
	sequences      map[scopeSequence]*batchEntry
	terminal       map[uint64]*batchEntry
	terminalOrder  terminalGenerationHeap
	stats          Stats
	lastCompaction CompactReport
}

type scopeSequence struct {
	Scope string
	Seq   uint64
}

// batchEntry is the private record of one submitted batch.
type batchEntry struct {
	BatchID      string
	Scope        string
	Seq          uint64
	Events       []string
	State        BatchState
	Attempts     int
	Revision     uint64
	Generation   uint64
	TerminalAt   uint64
	terminalPrev *batchEntry
	terminalNext *batchEntry
}

// scopeEntry is the private cursor record of one delivery scope. Acked holds
// the acknowledged sequences that are newer than Cursor and still wait for a
// gap to close.
type scopeEntry struct {
	Scope      string
	Cursor     uint64
	Revision   uint64
	Generation uint64
	Acked      map[uint64]bool
}

// shipperSnapshot is the serialized form written by Snapshot.
type shipperSnapshot struct {
	Config         Config
	Generation     uint64
	Revision       uint64
	Batches        []batchEntry
	Scopes         []scopeEntry
	Stats          Stats
	LastCompaction CompactReport
}

type terminalGenerationHeap []uint64

func (h terminalGenerationHeap) Len() int           { return len(h) }
func (h terminalGenerationHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h terminalGenerationHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *terminalGenerationHeap) Push(value any) {
	*h = append(*h, value.(uint64))
}

func (h *terminalGenerationHeap) Pop() any {
	old := *h
	n := len(old)
	value := old[n-1]
	*h = old[:n-1]
	return value
}

// NewAuditLogShipper builds an empty shipper with the given bounds.
func NewAuditLogShipper(cfg Config) *AuditLogShipper {
	return &AuditLogShipper{
		cfg:        cfg,
		generation: 1,
		batches:    make(map[string]*batchEntry),
		scopes:     make(map[string]*scopeEntry),
		sequences:  make(map[scopeSequence]*batchEntry),
		terminal:   make(map[uint64]*batchEntry),
		stats:      Stats{Generation: 1},
	}
}

// Config returns the bounds the shipper was built with.
func (s *AuditLogShipper) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Configure replaces the bounds of the shipper. A degenerate configuration is
// rejected without changing the shipper or its existing batches. A new bound
// below the current usage never evicts a batch.
func (s *AuditLogShipper) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	return nil
}

// SubmitBatch records one open batch at the current generation. Empty
// identifiers, a zero sequence, an empty or oversized event list, duplicate
// event identifiers, a duplicate batch identifier, a duplicate scope
// sequence, a full batch table and a full scope table are rejected.
func (s *AuditLogShipper) SubmitBatch(spec BatchSpec) (BatchRecord, error) {
	if spec.BatchID == "" || spec.Scope == "" || spec.Seq == 0 || len(spec.Events) == 0 {
		return BatchRecord{}, ErrInvalidArgument
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(spec.Events) > s.cfg.MaxEventsPerBatch {
		return BatchRecord{}, ErrBatchTooLarge
	}
	seenEvents := make(map[string]struct{}, len(spec.Events))
	for _, event := range spec.Events {
		if event == "" {
			return BatchRecord{}, ErrInvalidArgument
		}
		if _, exists := seenEvents[event]; exists {
			return BatchRecord{}, ErrInvalidArgument
		}
		seenEvents[event] = struct{}{}
	}

	if _, exists := s.batches[spec.BatchID]; exists {
		return BatchRecord{}, ErrBatchExists
	}
	key := scopeSequence{Scope: spec.Scope, Seq: spec.Seq}
	if _, exists := s.sequences[key]; exists {
		return BatchRecord{}, ErrSequenceExists
	}
	if scope, exists := s.scopes[spec.Scope]; exists && spec.Seq <= scope.Cursor {
		return BatchRecord{}, ErrSequenceExists
	}
	if len(s.batches) >= s.cfg.MaxBatches {
		return BatchRecord{}, ErrBatchCapacity
	}
	scope, scopeExists := s.scopes[spec.Scope]
	if !scopeExists && len(s.scopes) >= s.cfg.MaxScopes {
		return BatchRecord{}, ErrScopeCapacity
	}

	s.revision++
	entry := &batchEntry{
		BatchID:    spec.BatchID,
		Scope:      spec.Scope,
		Seq:        spec.Seq,
		Events:     append([]string(nil), spec.Events...),
		State:      BatchOpen,
		Attempts:   0,
		Revision:   s.revision,
		Generation: s.generation,
	}
	s.batches[spec.BatchID] = entry
	s.sequences[key] = entry
	if !scopeExists {
		scope = &scopeEntry{
			Scope:      spec.Scope,
			Revision:   s.revision,
			Generation: s.generation,
		}
		s.scopes[spec.Scope] = scope
	}
	s.stats.Batches = len(s.batches)
	s.stats.Pending++
	s.stats.Events += uint64(len(spec.Events))
	s.stats.Submitted++
	s.stats.Revision = s.revision
	return batchRecord(entry), nil
}

// SealBatch closes one open batch for delivery and advances the revision.
// Sealing an already sealed batch is a no-op. Acknowledged, failed and
// unknown batches are rejected.
func (s *AuditLogShipper) SealBatch(batchID string) (BatchRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.batches[batchID]
	if !exists {
		return BatchRecord{}, ErrBatchNotFound
	}
	switch entry.State {
	case BatchOpen:
		s.revision++
		entry.State = BatchSealed
		entry.Revision = s.revision
		s.stats.Sealed++
		s.stats.Revision = s.revision
		return batchRecord(entry), nil
	case BatchSealed:
		return batchRecord(entry), nil
	default:
		return BatchRecord{}, ErrBatchState
	}
}

// AckBatch acknowledges one sealed batch and advances the scope cursor over
// every consecutively acknowledged sequence. Only the first acknowledgement
// of a batch succeeds; a repeated or concurrent acknowledgement is rejected
// and changes no counter or cursor.
func (s *AuditLogShipper) AckBatch(batchID string) (BatchRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.batches[batchID]
	if !exists {
		return BatchRecord{}, ErrBatchNotFound
	}
	if entry.State == BatchAcked {
		return BatchRecord{}, ErrBatchAlreadyAcked
	}
	if entry.State != BatchSealed {
		return BatchRecord{}, ErrBatchState
	}

	s.revision++
	entry.State = BatchAcked
	entry.Revision = s.revision
	entry.TerminalAt = s.generation
	s.addTerminal(entry)
	s.stats.Pending--
	s.stats.Acked++
	s.stats.Acks++
	s.stats.Revision = s.revision

	scope := s.scopes[entry.Scope]
	if scope.Acked == nil {
		scope.Acked = make(map[uint64]bool)
	}
	scope.Acked[entry.Seq] = true
	if entry.Seq == scope.Cursor+1 && scope.Cursor != ^uint64(0) {
		cursor := scope.Cursor
		for cursor != ^uint64(0) {
			next := cursor + 1
			if !scope.Acked[next] {
				break
			}
			delete(scope.Acked, next)
			delete(s.sequences, scopeSequence{Scope: entry.Scope, Seq: next})
			cursor = next
		}
		if cursor != scope.Cursor {
			scope.Cursor = cursor
			scope.Revision = s.revision
		}
	}
	return batchRecord(entry), nil
}

// FailBatch records one failed delivery attempt. Empty reasons, acknowledged
// batches and unknown batches are rejected.
func (s *AuditLogShipper) FailBatch(batchID, reason string) (BatchRecord, error) {
	if reason == "" {
		return BatchRecord{}, ErrInvalidArgument
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.batches[batchID]
	if !exists {
		return BatchRecord{}, ErrBatchNotFound
	}
	if entry.State != BatchSealed {
		return BatchRecord{}, ErrBatchState
	}

	s.revision++
	entry.State = BatchFailed
	entry.Attempts++
	entry.Revision = s.revision
	entry.TerminalAt = s.generation
	s.addTerminal(entry)
	s.stats.Pending--
	s.stats.Failed++
	s.stats.Failures++
	s.stats.Revision = s.revision
	return batchRecord(entry), nil
}

// RetryBatch reopens one failed batch for another delivery attempt and
// advances the revision. Batches in any other state are rejected.
func (s *AuditLogShipper) RetryBatch(batchID string) (BatchRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, exists := s.batches[batchID]
	if !exists {
		return BatchRecord{}, ErrBatchNotFound
	}
	if entry.State != BatchFailed {
		return BatchRecord{}, ErrBatchState
	}

	s.removeTerminal(entry)
	s.revision++
	entry.State = BatchOpen
	entry.Revision = s.revision
	entry.TerminalAt = 0
	s.stats.Failed--
	s.stats.Pending++
	s.stats.Retries++
	s.stats.Revision = s.revision
	return batchRecord(entry), nil
}

// Batch reports one stored batch without exposing the private record.
func (s *AuditLogShipper) Batch(batchID string) (BatchRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, exists := s.batches[batchID]
	if !exists {
		return BatchRecord{}, false
	}
	return batchRecord(entry), true
}

// Batches reports every stored batch ordered by identifier.
func (s *AuditLogShipper) Batches() []BatchRecord {
	s.mu.Lock()
	records := make([]BatchRecord, 0, len(s.batches))
	for _, entry := range s.batches {
		records = append(records, batchRecord(entry))
	}
	s.mu.Unlock()
	sort.Slice(records, func(i, j int) bool { return records[i].BatchID < records[j].BatchID })
	return records
}

// BatchCount reports how many stored batches the shipper holds.
func (s *AuditLogShipper) BatchCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.batches)
}

// PendingCount reports how many stored batches are open or sealed.
func (s *AuditLogShipper) PendingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.Pending
}

// AckedCount reports how many stored batches are acknowledged.
func (s *AuditLogShipper) AckedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.Acked
}

// Cursor reports the delivery cursor of one scope.
func (s *AuditLogShipper) Cursor(scope string) (CursorRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, exists := s.scopes[scope]
	if !exists {
		return CursorRecord{}, false
	}
	return cursorRecord(entry), true
}

// ResolveCursor reports the highest consecutively acknowledged sequence of
// one scope.
func (s *AuditLogShipper) ResolveCursor(scope string) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, exists := s.scopes[scope]
	if !exists {
		return 0, false
	}
	return entry.Cursor, true
}

// Cursors reports every scope cursor ordered by scope.
func (s *AuditLogShipper) Cursors() []CursorRecord {
	s.mu.Lock()
	records := make([]CursorRecord, 0, len(s.scopes))
	for _, entry := range s.scopes {
		records = append(records, cursorRecord(entry))
	}
	s.mu.Unlock()
	sort.Slice(records, func(i, j int) bool { return records[i].Scope < records[j].Scope })
	return records
}

// CursorCount reports how many scope cursors the shipper holds.
func (s *AuditLogShipper) CursorCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.scopes)
}

// RotateGeneration advances the shipper generation and returns the new value.
func (s *AuditLogShipper) RotateGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	s.stats.Generation = s.generation
	return s.generation
}

// Generation returns the current shipper generation.
func (s *AuditLogShipper) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// Revision returns the shipper wide revision that records are stamped with.
func (s *AuditLogShipper) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

// Compact reclaims acknowledged and failed batches whose retention window is
// exhausted. Cursors never rewind and pending batches are never reclaimed.
func (s *AuditLogShipper) Compact() (CompactReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var expireBefore uint64
	if s.generation > s.cfg.BatchRetention {
		expireBefore = s.generation - s.cfg.BatchRetention
	}
	reclaimed := 0
	for len(s.terminalOrder) > 0 {
		generation := s.terminalOrder[0]
		if generation >= expireBefore {
			break
		}
		heap.Pop(&s.terminalOrder)
		head, exists := s.terminal[generation]
		if !exists {
			continue
		}
		for entry := head; entry != nil; {
			next := entry.terminalNext
			if entry.TerminalAt != generation || (entry.State != BatchAcked && entry.State != BatchFailed) {
				entry = next
				continue
			}
			if current, exists := s.batches[entry.BatchID]; exists && current == entry {
				delete(s.batches, entry.BatchID)
			}
			if scope, exists := s.scopes[entry.Scope]; !exists || entry.Seq > scope.Cursor {
				key := scopeSequence{Scope: entry.Scope, Seq: entry.Seq}
				if current, exists := s.sequences[key]; exists && current == entry {
					delete(s.sequences, key)
				}
			}
			switch entry.State {
			case BatchAcked:
				s.stats.Acked--
			case BatchFailed:
				s.stats.Failed--
			}
			reclaimed++
			entry.terminalPrev = nil
			entry.terminalNext = nil
			entry = next
		}
		delete(s.terminal, generation)
	}

	s.stats.Batches = len(s.batches)
	s.stats.Compactions++
	s.stats.ReclaimedBatches += uint64(reclaimed)
	report := CompactReport{
		ReclaimedBatches: reclaimed,
		RemainingBatches: len(s.batches),
		Generation:       s.generation,
	}
	s.lastCompaction = report
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (s *AuditLogShipper) LastCompaction() CompactReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCompaction
}

// Stats reports the counters of the shipper.
func (s *AuditLogShipper) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Snapshot exports the whole shipper as opaque bytes.
func (s *AuditLogShipper) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snapshot := shipperSnapshot{
		Config:         s.cfg,
		Generation:     s.generation,
		Revision:       s.revision,
		Stats:          s.stats,
		LastCompaction: s.lastCompaction,
	}
	snapshot.Batches = make([]batchEntry, 0, len(s.batches))
	for _, entry := range s.batches {
		snapshot.Batches = append(snapshot.Batches, *entry)
	}
	sort.Slice(snapshot.Batches, func(i, j int) bool {
		return snapshot.Batches[i].BatchID < snapshot.Batches[j].BatchID
	})
	snapshot.Scopes = make([]scopeEntry, 0, len(s.scopes))
	for _, entry := range s.scopes {
		copied := *entry
		if len(entry.Acked) > 0 {
			copied.Acked = make(map[uint64]bool, len(entry.Acked))
			for sequence := range entry.Acked {
				copied.Acked[sequence] = true
			}
		}
		snapshot.Scopes = append(snapshot.Scopes, copied)
	}
	sort.Slice(snapshot.Scopes, func(i, j int) bool {
		return snapshot.Scopes[i].Scope < snapshot.Scopes[j].Scope
	})
	return json.Marshal(snapshot)
}

// Restore replaces the whole shipper with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current batches,
// cursors, revision, generation and counters stay untouched.
func (s *AuditLogShipper) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot shipperSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	restored, err := shipperFromSnapshot(&snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	s.mu.Lock()
	s.cfg = restored.cfg
	s.generation = restored.generation
	s.revision = restored.revision
	s.batches = restored.batches
	s.scopes = restored.scopes
	s.sequences = restored.sequences
	s.terminal = restored.terminal
	s.terminalOrder = restored.terminalOrder
	s.stats = restored.stats
	s.lastCompaction = restored.lastCompaction
	s.mu.Unlock()
	return nil
}

func batchRecord(entry *batchEntry) BatchRecord {
	return BatchRecord{
		BatchID:    entry.BatchID,
		Scope:      entry.Scope,
		Seq:        entry.Seq,
		EventCount: len(entry.Events),
		State:      entry.State,
		Attempts:   entry.Attempts,
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

func cursorRecord(entry *scopeEntry) CursorRecord {
	return CursorRecord{
		Scope:      entry.Scope,
		Cursor:     entry.Cursor,
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

func (s *AuditLogShipper) addTerminal(entry *batchEntry) {
	if entry.TerminalAt == 0 {
		entry.TerminalAt = s.generation
	}
	head, exists := s.terminal[entry.TerminalAt]
	if !exists {
		heap.Push(&s.terminalOrder, entry.TerminalAt)
	}
	entry.terminalPrev = nil
	entry.terminalNext = head
	if head != nil {
		head.terminalPrev = entry
	}
	s.terminal[entry.TerminalAt] = entry
}

func (s *AuditLogShipper) removeTerminal(entry *batchEntry) {
	if entry.TerminalAt == 0 {
		return
	}
	_, exists := s.terminal[entry.TerminalAt]
	if !exists {
		return
	}
	if entry.terminalPrev != nil {
		entry.terminalPrev.terminalNext = entry.terminalNext
	} else {
		s.terminal[entry.TerminalAt] = entry.terminalNext
	}
	if entry.terminalNext != nil {
		entry.terminalNext.terminalPrev = entry.terminalPrev
	}
	entry.terminalPrev = nil
	entry.terminalNext = nil
}

func shipperFromSnapshot(snapshot *shipperSnapshot) (*AuditLogShipper, error) {
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Revision != snapshot.Revision {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Batches < 0 || snapshot.Stats.Pending < 0 || snapshot.Stats.Acked < 0 || snapshot.Stats.Failed < 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.LastCompaction.ReclaimedBatches < 0 || snapshot.LastCompaction.RemainingBatches < 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.LastCompaction.Generation > snapshot.Generation {
		return nil, ErrBadSnapshot
	}
	if snapshot.LastCompaction.RemainingBatches > len(snapshot.Batches) {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Compactions > 0 && snapshot.LastCompaction.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	state := NewAuditLogShipper(snapshot.Config)
	state.generation = snapshot.Generation
	state.revision = snapshot.Revision
	state.stats = snapshot.Stats
	state.lastCompaction = snapshot.LastCompaction

	for _, source := range snapshot.Scopes {
		if source.Scope == "" || source.Revision == 0 || source.Revision > snapshot.Revision ||
			source.Generation == 0 || source.Generation > snapshot.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.scopes[source.Scope]; exists {
			return nil, ErrBadSnapshot
		}
		entry := &scopeEntry{
			Scope:      source.Scope,
			Cursor:     source.Cursor,
			Revision:   source.Revision,
			Generation: source.Generation,
		}
		if len(source.Acked) > 0 {
			entry.Acked = make(map[uint64]bool, len(source.Acked))
			for sequence, acked := range source.Acked {
				if sequence == 0 || sequence <= source.Cursor || !acked {
					return nil, ErrBadSnapshot
				}
				entry.Acked[sequence] = true
			}
		}
		state.scopes[source.Scope] = entry
	}

	currentEvents := uint64(0)
	for index := range snapshot.Batches {
		source := &snapshot.Batches[index]
		if source.BatchID == "" || source.Scope == "" || source.Seq == 0 ||
			source.Attempts < 0 || source.Revision == 0 || source.Revision > snapshot.Revision ||
			source.Generation == 0 || source.Generation > snapshot.Generation ||
			len(source.Events) == 0 {
			return nil, ErrBadSnapshot
		}
		switch source.State {
		case BatchOpen, BatchSealed:
			if source.TerminalAt != 0 {
				return nil, ErrBadSnapshot
			}
		case BatchAcked, BatchFailed:
			if source.TerminalAt == 0 || source.TerminalAt < source.Generation || source.TerminalAt > snapshot.Generation {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		if _, exists := state.batches[source.BatchID]; exists {
			return nil, ErrBadSnapshot
		}
		scope, exists := state.scopes[source.Scope]
		if !exists {
			return nil, ErrBadSnapshot
		}
		key := scopeSequence{Scope: source.Scope, Seq: source.Seq}
		if _, exists := state.sequences[key]; exists {
			return nil, ErrBadSnapshot
		}
		if source.State == BatchAcked {
			if source.Seq > scope.Cursor && !scope.Acked[source.Seq] {
				return nil, ErrBadSnapshot
			}
		} else if source.Seq <= scope.Cursor {
			return nil, ErrBadSnapshot
		}
		seenEvents := make(map[string]struct{}, len(source.Events))
		for _, event := range source.Events {
			if event == "" {
				return nil, ErrBadSnapshot
			}
			if _, exists := seenEvents[event]; exists {
				return nil, ErrBadSnapshot
			}
			seenEvents[event] = struct{}{}
		}
		entry := *source
		entry.Events = append([]string(nil), source.Events...)
		state.batches[entry.BatchID] = &entry
		state.sequences[key] = &entry
		currentEvents += uint64(len(entry.Events))
		if entry.State == BatchAcked || entry.State == BatchFailed {
			state.addTerminal(&entry)
		}
	}

	pending := 0
	acked := 0
	failed := 0
	for _, entry := range state.batches {
		switch entry.State {
		case BatchOpen, BatchSealed:
			pending++
		case BatchAcked:
			acked++
		case BatchFailed:
			failed++
		}
	}
	if state.stats.Batches != len(state.batches) ||
		state.stats.Pending != pending ||
		state.stats.Acked != acked ||
		state.stats.Failed != failed ||
		state.stats.Events < currentEvents ||
		state.stats.Submitted != uint64(len(state.batches))+state.stats.ReclaimedBatches ||
		state.stats.Acks < uint64(acked) ||
		state.stats.Failures < uint64(failed) ||
		state.stats.ReclaimedBatches < uint64(state.lastCompaction.ReclaimedBatches) {
		return nil, ErrBadSnapshot
	}
	return state, nil
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxBatches > 0 &&
		cfg.MaxEventsPerBatch > 0 &&
		cfg.MaxScopes > 0 &&
		cfg.BatchRetention > 0
}
