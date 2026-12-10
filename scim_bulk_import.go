package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the bulk import ledger.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrBatchExists        = errors.New("batch already exists")
	ErrBatchNotFound      = errors.New("batch not found")
	ErrBatchNotOpen       = errors.New("batch is not open")
	ErrBatchCapacity      = errors.New("batch capacity reached")
	ErrEntryExists        = errors.New("entry already exists")
	ErrEntryNotFound      = errors.New("entry not found")
	ErrExternalIDExists   = errors.New("external id already mapped")
	ErrBatchEntryCapacity = errors.New("batch entry capacity reached")
	ErrEntryCapacity      = errors.New("entry capacity reached")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Batch states kept by the ledger.
const (
	BatchOpen     = "open"
	BatchImported = "imported"
	BatchCanceled = "canceled"
)

// Entry states kept by the ledger.
const (
	EntryStaged   = "staged"
	EntryImported = "imported"
)

// Config bounds one bulk import ledger.
type Config struct {
	// MaxBatches caps the number of live batches. A canceled batch releases
	// its slot immediately while its tombstone stays on the books.
	MaxBatches int
	// MaxEntriesPerBatch caps how many entries one batch may stage.
	MaxEntriesPerBatch int
	// MaxEntries caps the total number of live entries across every batch.
	MaxEntries int
	// RetentionGenerations is how many generations a canceled batch stays
	// authoritative before it may be reclaimed.
	RetentionGenerations uint64
}

// EntrySpec is the caller supplied definition of one directory entry.
type EntrySpec struct {
	EntryID    string
	ExternalID string
	UserName   string
	Active     bool
}

// BatchSpec is the caller supplied definition of one import batch.
type BatchSpec struct {
	BatchID string
	Source  string
	Target  string
	Entries []EntrySpec
}

// BatchRecord is the externally visible state of one batch. It carries the
// identifiers, the lifecycle state and counters only.
type BatchRecord struct {
	BatchID       string
	Source        string
	Target        string
	State         string
	StagedCount   int
	ImportedCount int
	Revision      uint64
	Generation    uint64
}

// EntryRecord is the externally visible state of one entry.
type EntryRecord struct {
	EntryID    string
	BatchID    string
	ExternalID string
	UserName   string
	Active     bool
	State      string
	Revision   uint64
	Generation uint64
}

// ImportReport reports the outcome of one import pass.
type ImportReport struct {
	BatchID  string
	State    string
	Imported int
	Revision uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedBatches int
	RemainingBatches int
	RemainingSources int
	Generation       uint64
}

// Stats counts the activity of one bulk import ledger.
type Stats struct {
	Batches          int
	OpenBatches      int
	ImportedBatches  int
	Sources          int
	Entries          int
	StagedEntries    int
	ImportedEntries  int
	Created          uint64
	Canceled         uint64
	Imports          uint64
	EntriesAdded     uint64
	EntriesRemoved   uint64
	Compactions      uint64
	ReclaimedBatches uint64
	Generation       uint64
	Revision         uint64
}

// SCIMBulkImportLedger keeps the batch table, the entry table, the external
// identifier mapping and the source and state indexes coupled through one
// revision, one generation and one set of capacity budgets. A source listing
// resolves through the source index instead of walking every batch.
type SCIMBulkImportLedger struct {
	cfg            Config
	mu             sync.RWMutex
	generation     uint64
	revision       uint64
	batches        map[string]*batchEntry
	entries        map[string]*entryEntry
	externalIndex  map[string]string
	sourceIndex    map[string]map[string]bool
	stateIndex     map[string]map[string]bool
	stats          Stats
	lastCompaction CompactReport
}

// batchEntry is the private record of one batch. Canceled batches stay as
// tombstones until the retention window is exhausted.
type batchEntry struct {
	BatchID       string
	Source        string
	Target        string
	State         string
	Revision      uint64
	Generation    uint64
	EntryIDs      []string
	StagedCount   int
	ImportedCount int
	Removed       bool
	RemovedAt     uint64
}

// entryEntry is the private record of one staged or imported entry.
type entryEntry struct {
	EntryID    string
	BatchID    string
	ExternalID string
	UserName   string
	Active     bool
	State      string
	Revision   uint64
	Generation uint64
}

// bulkImportSnapshot is the serialized form written by Snapshot.
type bulkImportSnapshot struct {
	Version        int
	Config         Config
	Generation     uint64
	Revision       uint64
	Batches        []batchEntry
	Entries        []entryEntry
	Stats          Stats
	LastCompaction CompactReport
}

// NewSCIMBulkImportLedger builds an empty bulk import ledger with the given
// bounds.
func NewSCIMBulkImportLedger(cfg Config) *SCIMBulkImportLedger {
	ledger := &SCIMBulkImportLedger{
		cfg:           cfg,
		generation:    1,
		batches:       make(map[string]*batchEntry),
		entries:       make(map[string]*entryEntry),
		externalIndex: make(map[string]string),
		sourceIndex:   make(map[string]map[string]bool),
		stateIndex:    make(map[string]map[string]bool),
	}
	ledger.stats.Generation = ledger.generation
	return ledger
}

// Config returns the bounds the ledger was built with.
func (l *SCIMBulkImportLedger) Config() Config {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cfg
}

// Configure replaces the bounds of the ledger. A degenerate configuration is
// rejected without changing the ledger or its existing records. A new bound
// below the current usage never evicts a record.
func (l *SCIMBulkImportLedger) Configure(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	l.cfg = cfg
	return nil
}

// CreateBatch installs one open batch at the current generation, stages its
// entries and inserts the batch into the source and state indexes. Empty
// identifiers, duplicate batch or entry identifiers, an external identifier
// already mapped, a full batch table, a full entry table and an exhausted
// per-batch entry budget are rejected; a rejected batch changes nothing.
func (l *SCIMBulkImportLedger) CreateBatch(spec BatchSpec) (BatchRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(l.cfg) || spec.BatchID == "" || spec.Source == "" || spec.Target == "" {
		return BatchRecord{}, ErrInvalidArgument
	}
	for _, entry := range spec.Entries {
		if !validEntrySpec(entry) {
			return BatchRecord{}, ErrInvalidArgument
		}
	}
	if _, exists := l.batches[spec.BatchID]; exists {
		return BatchRecord{}, ErrBatchExists
	}
	if l.stats.Batches >= l.cfg.MaxBatches {
		return BatchRecord{}, ErrBatchCapacity
	}
	if len(spec.Entries) > l.cfg.MaxEntriesPerBatch {
		return BatchRecord{}, ErrBatchEntryCapacity
	}
	if l.stats.Entries+len(spec.Entries) > l.cfg.MaxEntries {
		return BatchRecord{}, ErrEntryCapacity
	}
	seenEntries := make(map[string]struct{}, len(spec.Entries))
	seenExternal := make(map[string]struct{}, len(spec.Entries))
	for _, entry := range spec.Entries {
		if _, duplicate := seenEntries[entry.EntryID]; duplicate {
			return BatchRecord{}, ErrEntryExists
		}
		if _, exists := l.entries[entry.EntryID]; exists {
			return BatchRecord{}, ErrEntryExists
		}
		seenEntries[entry.EntryID] = struct{}{}
		if _, duplicate := seenExternal[entry.ExternalID]; duplicate {
			return BatchRecord{}, ErrExternalIDExists
		}
		if _, exists := l.externalIndex[entry.ExternalID]; exists {
			return BatchRecord{}, ErrExternalIDExists
		}
		seenExternal[entry.ExternalID] = struct{}{}
	}

	l.revision++
	revision := l.revision
	entryIDs := make([]string, 0, len(spec.Entries))
	for _, specEntry := range spec.Entries {
		entry := &entryEntry{
			EntryID:    specEntry.EntryID,
			BatchID:    spec.BatchID,
			ExternalID: specEntry.ExternalID,
			UserName:   specEntry.UserName,
			Active:     specEntry.Active,
			State:      EntryStaged,
			Revision:   revision,
			Generation: l.generation,
		}
		l.entries[entry.EntryID] = entry
		l.externalIndex[entry.ExternalID] = entry.EntryID
		entryIDs = append(entryIDs, entry.EntryID)
	}
	sort.Strings(entryIDs)
	batch := &batchEntry{
		BatchID:     spec.BatchID,
		Source:      spec.Source,
		Target:      spec.Target,
		State:       BatchOpen,
		Revision:    revision,
		Generation:  l.generation,
		EntryIDs:    entryIDs,
		StagedCount: len(entryIDs),
	}
	l.batches[batch.BatchID] = batch
	l.addToIndex(l.sourceIndex, batch.Source, batch.BatchID)
	if len(l.sourceIndex[batch.Source]) == 1 {
		l.stats.Sources++
	}
	l.addToIndex(l.stateIndex, BatchOpen, batch.BatchID)
	l.stats.Created++
	l.stats.EntriesAdded += uint64(len(entryIDs))
	l.stats.Batches++
	l.stats.OpenBatches++
	l.stats.Entries += len(entryIDs)
	l.stats.StagedEntries += len(entryIDs)
	l.stats.Revision = revision
	return batchRecord(batch), nil
}

// AddEntry stages one entry on an open batch and advances the revision. Empty
// fields, an unknown or closed batch, a duplicate entry identifier, an
// external identifier already mapped, a full entry table and an exhausted
// per-batch entry budget are rejected.
func (l *SCIMBulkImportLedger) AddEntry(batchID string, spec EntrySpec) (BatchRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(l.cfg) || batchID == "" || !validEntrySpec(spec) {
		return BatchRecord{}, ErrInvalidArgument
	}
	batch, exists := l.batches[batchID]
	if !exists {
		return BatchRecord{}, ErrBatchNotFound
	}
	if batch.Removed || batch.State != BatchOpen {
		return BatchRecord{}, ErrBatchNotOpen
	}
	if _, duplicate := l.entries[spec.EntryID]; duplicate {
		return BatchRecord{}, ErrEntryExists
	}
	if _, duplicate := l.externalIndex[spec.ExternalID]; duplicate {
		return BatchRecord{}, ErrExternalIDExists
	}
	if len(batch.EntryIDs) >= l.cfg.MaxEntriesPerBatch {
		return BatchRecord{}, ErrBatchEntryCapacity
	}
	if l.stats.Entries >= l.cfg.MaxEntries {
		return BatchRecord{}, ErrEntryCapacity
	}

	l.revision++
	revision := l.revision
	entry := &entryEntry{
		EntryID:    spec.EntryID,
		BatchID:    batchID,
		ExternalID: spec.ExternalID,
		UserName:   spec.UserName,
		Active:     spec.Active,
		State:      EntryStaged,
		Revision:   revision,
		Generation: l.generation,
	}
	l.entries[entry.EntryID] = entry
	l.externalIndex[entry.ExternalID] = entry.EntryID
	batch.EntryIDs = insertSortedID(batch.EntryIDs, entry.EntryID)
	batch.StagedCount++
	batch.Revision = revision
	l.stats.EntriesAdded++
	l.stats.Entries++
	l.stats.StagedEntries++
	l.stats.Revision = revision
	return batchRecord(batch), nil
}

// RemoveEntry drops one staged entry from an open batch, releases its external
// identifier and advances the revision. Unknown batches, unknown entries and
// batches that are no longer open are rejected.
func (l *SCIMBulkImportLedger) RemoveEntry(batchID, entryID string) (BatchRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(l.cfg) || batchID == "" || entryID == "" {
		return BatchRecord{}, ErrInvalidArgument
	}
	batch, exists := l.batches[batchID]
	if !exists {
		return BatchRecord{}, ErrBatchNotFound
	}
	if batch.Removed || batch.State != BatchOpen {
		return BatchRecord{}, ErrBatchNotOpen
	}
	entry, exists := l.entries[entryID]
	if !exists || entry.BatchID != batchID || entry.State != EntryStaged {
		return BatchRecord{}, ErrEntryNotFound
	}

	l.revision++
	revision := l.revision
	delete(l.entries, entryID)
	if mapped, ok := l.externalIndex[entry.ExternalID]; ok && mapped == entryID {
		delete(l.externalIndex, entry.ExternalID)
	}
	batch.EntryIDs = removeSortedID(batch.EntryIDs, entryID)
	batch.StagedCount--
	batch.Revision = revision
	l.stats.EntriesRemoved++
	l.stats.Entries--
	l.stats.StagedEntries--
	l.stats.Revision = revision
	return batchRecord(batch), nil
}

// ImportBatch turns every staged entry of one open batch into an imported
// entry and moves the batch from the open state to the imported state in the
// same critical section. Importing the same batch concurrently must produce
// exactly one success; later arrivals return ErrBatchNotOpen without changing
// counters. Unknown batches and batches that are no longer open are rejected.
func (l *SCIMBulkImportLedger) ImportBatch(batchID string) (ImportReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(l.cfg) || batchID == "" {
		return ImportReport{}, ErrInvalidArgument
	}
	batch, exists := l.batches[batchID]
	if !exists {
		return ImportReport{}, ErrBatchNotFound
	}
	if batch.Removed || batch.State != BatchOpen {
		return ImportReport{}, ErrBatchNotOpen
	}

	l.revision++
	revision := l.revision
	imported := batch.StagedCount
	for _, entryID := range batch.EntryIDs {
		entry := l.entries[entryID]
		if entry == nil || entry.State != EntryStaged {
			continue
		}
		entry.State = EntryImported
		entry.Revision = revision
	}
	batch.State = BatchImported
	batch.StagedCount = 0
	batch.ImportedCount += imported
	batch.Revision = revision
	l.removeFromIndex(l.stateIndex, BatchOpen, batchID)
	l.addToIndex(l.stateIndex, BatchImported, batchID)
	l.stats.Imports++
	l.stats.OpenBatches--
	l.stats.ImportedBatches++
	l.stats.StagedEntries -= imported
	l.stats.ImportedEntries += imported
	l.stats.Revision = revision
	return ImportReport{
		BatchID:  batchID,
		State:    BatchImported,
		Imported: imported,
		Revision: revision,
	}, nil
}

// CancelBatch cancels one open batch, drops every staged entry, releases the
// external identifiers and the batch slot and leaves a tombstone that blocks
// reuse until the retention window is exhausted. Unknown batches and batches
// that are no longer open are rejected.
func (l *SCIMBulkImportLedger) CancelBatch(batchID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(l.cfg) || batchID == "" {
		return ErrInvalidArgument
	}
	batch, exists := l.batches[batchID]
	if !exists {
		return ErrBatchNotFound
	}
	if batch.Removed || batch.State != BatchOpen {
		return ErrBatchNotOpen
	}

	l.revision++
	revision := l.revision
	removed := batch.StagedCount
	for _, entryID := range batch.EntryIDs {
		entry := l.entries[entryID]
		if entry == nil {
			continue
		}
		delete(l.entries, entryID)
		if mapped, ok := l.externalIndex[entry.ExternalID]; ok && mapped == entryID {
			delete(l.externalIndex, entry.ExternalID)
		}
	}
	l.removeFromIndex(l.sourceIndex, batch.Source, batchID)
	if len(l.sourceIndex[batch.Source]) == 0 {
		delete(l.sourceIndex, batch.Source)
		l.stats.Sources--
	}
	l.removeFromIndex(l.stateIndex, BatchOpen, batchID)
	batch.State = BatchCanceled
	batch.Removed = true
	batch.RemovedAt = l.generation
	batch.EntryIDs = nil
	batch.StagedCount = 0
	batch.ImportedCount = 0
	batch.Revision = revision
	l.stats.Canceled++
	l.stats.EntriesRemoved += uint64(removed)
	l.stats.Batches--
	l.stats.OpenBatches--
	l.stats.Entries -= removed
	l.stats.StagedEntries -= removed
	l.stats.Revision = revision
	return nil
}

// Batch reports one live batch without exposing the private record.
func (l *SCIMBulkImportLedger) Batch(batchID string) (BatchRecord, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	batch, exists := l.batches[batchID]
	if !exists || batch.Removed || (batch.State != BatchOpen && batch.State != BatchImported) {
		return BatchRecord{}, false
	}
	return batchRecord(batch), true
}

// Batches reports every live batch ordered by identifier.
func (l *SCIMBulkImportLedger) Batches() []BatchRecord {
	l.mu.RLock()
	defer l.mu.RUnlock()
	ids := make([]string, 0, l.stats.Batches)
	for batchID := range l.stateIndex[BatchOpen] {
		ids = append(ids, batchID)
	}
	for batchID := range l.stateIndex[BatchImported] {
		ids = append(ids, batchID)
	}
	sort.Strings(ids)
	records := make([]BatchRecord, 0, len(ids))
	for _, batchID := range ids {
		batch := l.batches[batchID]
		if batch != nil && !batch.Removed {
			records = append(records, batchRecord(batch))
		}
	}
	return records
}

// BatchCount reports how many live batches the ledger holds.
func (l *SCIMBulkImportLedger) BatchCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.Batches
}

// BatchesBySource reports every live batch of one source ordered by
// identifier through the source index.
func (l *SCIMBulkImportLedger) BatchesBySource(source string) []BatchRecord {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index := l.sourceIndex[source]
	ids := make([]string, 0, len(index))
	for batchID := range index {
		ids = append(ids, batchID)
	}
	sort.Strings(ids)
	records := make([]BatchRecord, 0, len(ids))
	for _, batchID := range ids {
		batch := l.batches[batchID]
		if batch != nil && !batch.Removed {
			records = append(records, batchRecord(batch))
		}
	}
	return records
}

// BatchesByState reports every live batch in one state ordered by identifier
// through the state index.
func (l *SCIMBulkImportLedger) BatchesByState(state string) []BatchRecord {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index := l.stateIndex[state]
	ids := make([]string, 0, len(index))
	for batchID := range index {
		ids = append(ids, batchID)
	}
	sort.Strings(ids)
	records := make([]BatchRecord, 0, len(ids))
	for _, batchID := range ids {
		batch := l.batches[batchID]
		if batch != nil && !batch.Removed && batch.State == state {
			records = append(records, batchRecord(batch))
		}
	}
	return records
}

// BatchCountBySource reports how many live batches one source carries.
func (l *SCIMBulkImportLedger) BatchCountBySource(source string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.sourceIndex[source])
}

// Entry reports one live entry without exposing the private record.
func (l *SCIMBulkImportLedger) Entry(entryID string) (EntryRecord, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entry, exists := l.entries[entryID]
	if !exists {
		return EntryRecord{}, false
	}
	return entryRecord(entry), true
}

// EntryByExternalID reports the live entry mapped to one external identifier
// through the external identifier index.
func (l *SCIMBulkImportLedger) EntryByExternalID(externalID string) (EntryRecord, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entryID, exists := l.externalIndex[externalID]
	if !exists {
		return EntryRecord{}, false
	}
	entry, exists := l.entries[entryID]
	if !exists {
		return EntryRecord{}, false
	}
	return entryRecord(entry), true
}

// Entries reports every live entry of one batch ordered by identifier.
func (l *SCIMBulkImportLedger) Entries(batchID string) []EntryRecord {
	l.mu.RLock()
	defer l.mu.RUnlock()
	batch, exists := l.batches[batchID]
	if !exists || batch.Removed {
		return nil
	}
	records := make([]EntryRecord, 0, len(batch.EntryIDs))
	for _, entryID := range batch.EntryIDs {
		entry := l.entries[entryID]
		if entry != nil {
			records = append(records, entryRecord(entry))
		}
	}
	return records
}

// EntryCount reports how many live entries the ledger holds.
func (l *SCIMBulkImportLedger) EntryCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.Entries
}

// ImportedCount reports how many live entries have been imported.
func (l *SCIMBulkImportLedger) ImportedCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.ImportedEntries
}

// PendingCount reports how many live entries are still staged.
func (l *SCIMBulkImportLedger) PendingCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.StagedEntries
}

// RotateGeneration advances the ledger generation and returns the new value.
func (l *SCIMBulkImportLedger) RotateGeneration() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.stats.Generation = l.generation
	return l.generation
}

// Generation returns the current ledger generation.
func (l *SCIMBulkImportLedger) Generation() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.generation
}

// Revision returns the ledger wide revision that records are stamped with.
func (l *SCIMBulkImportLedger) Revision() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.revision
}

// Compact reclaims canceled batch tombstones whose retention window is
// exhausted and rebuilds the source and state indexes from the live batches.
// Records inside their window must not be touched.
func (l *SCIMBulkImportLedger) Compact() (CompactReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(l.cfg) {
		return CompactReport{}, ErrInvalidArgument
	}
	reclaimed := 0
	for batchID, batch := range l.batches {
		if !batch.Removed || batch.State != BatchCanceled {
			continue
		}
		if batch.RemovedAt < l.generation && l.generation-batch.RemovedAt > l.cfg.RetentionGenerations {
			delete(l.batches, batchID)
			reclaimed++
		}
	}

	l.sourceIndex = make(map[string]map[string]bool)
	l.stateIndex = make(map[string]map[string]bool)
	liveBatches := 0
	openBatches := 0
	importedBatches := 0
	for _, batch := range l.batches {
		if batch.Removed || batch.State == BatchCanceled {
			continue
		}
		liveBatches++
		if batch.State == BatchOpen {
			openBatches++
		} else if batch.State == BatchImported {
			importedBatches++
		}
		l.addToIndex(l.sourceIndex, batch.Source, batch.BatchID)
		l.addToIndex(l.stateIndex, batch.State, batch.BatchID)
	}
	l.stats.Batches = liveBatches
	l.stats.OpenBatches = openBatches
	l.stats.ImportedBatches = importedBatches
	l.stats.Sources = len(l.sourceIndex)
	l.stats.Compactions++
	l.stats.ReclaimedBatches += uint64(reclaimed)
	l.stats.Generation = l.generation
	report := CompactReport{
		ReclaimedBatches: reclaimed,
		RemainingBatches: liveBatches,
		RemainingSources: len(l.sourceIndex),
		Generation:       l.generation,
	}
	l.lastCompaction = report
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (l *SCIMBulkImportLedger) LastCompaction() CompactReport {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.lastCompaction
}

// Stats reports the counters of the ledger.
func (l *SCIMBulkImportLedger) Stats() Stats {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats
}

// Snapshot exports the whole ledger as opaque bytes.
func (l *SCIMBulkImportLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	snapshot := bulkImportSnapshot{
		Version:        snapshotVersion,
		Config:         l.cfg,
		Generation:     l.generation,
		Revision:       l.revision,
		Stats:          l.stats,
		LastCompaction: l.lastCompaction,
		Batches:        make([]batchEntry, 0, len(l.batches)),
		Entries:        make([]entryEntry, 0, len(l.entries)),
	}
	for _, batch := range l.batches {
		copy := *batch
		copy.EntryIDs = append([]string(nil), batch.EntryIDs...)
		snapshot.Batches = append(snapshot.Batches, copy)
	}
	for _, entry := range l.entries {
		snapshot.Entries = append(snapshot.Entries, *entry)
	}
	l.mu.RUnlock()
	sort.Slice(snapshot.Batches, func(i, j int) bool {
		return snapshot.Batches[i].BatchID < snapshot.Batches[j].BatchID
	})
	sort.Slice(snapshot.Entries, func(i, j int) bool {
		return snapshot.Entries[i].EntryID < snapshot.Entries[j].EntryID
	})
	return marshalBulkImportSnapshot(snapshot)
}

// Restore replaces the whole ledger with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current batches,
// entries, indexes, revision, generation and counters stay untouched.
func (l *SCIMBulkImportLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot bulkImportSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildLedgerFromSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}
	l.mu.Lock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.revision = restored.revision
	l.batches = restored.batches
	l.entries = restored.entries
	l.externalIndex = restored.externalIndex
	l.sourceIndex = restored.sourceIndex
	l.stateIndex = restored.stateIndex
	l.stats = restored.stats
	l.lastCompaction = restored.lastCompaction
	l.mu.Unlock()
	return nil
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxBatches > 0 &&
		cfg.MaxEntriesPerBatch > 0 &&
		cfg.MaxEntries > 0 &&
		cfg.RetentionGenerations > 0
}

// batchRecord renders the externally visible view of one batch.
func batchRecord(entry *batchEntry) BatchRecord {
	return BatchRecord{
		BatchID:       entry.BatchID,
		Source:        entry.Source,
		Target:        entry.Target,
		State:         entry.State,
		StagedCount:   entry.StagedCount,
		ImportedCount: entry.ImportedCount,
		Revision:      entry.Revision,
		Generation:    entry.Generation,
	}
}

// entryRecord renders the externally visible view of one entry.
func entryRecord(entry *entryEntry) EntryRecord {
	return EntryRecord{
		EntryID:    entry.EntryID,
		BatchID:    entry.BatchID,
		ExternalID: entry.ExternalID,
		UserName:   entry.UserName,
		Active:     entry.Active,
		State:      entry.State,
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

// insertSortedID inserts one identifier into a sorted identifier slice.
func insertSortedID(ids []string, target string) []string {
	position := sort.SearchStrings(ids, target)
	if position < len(ids) && ids[position] == target {
		return ids
	}
	ids = append(ids, "")
	copy(ids[position+1:], ids[position:])
	ids[position] = target
	return ids
}

// removeSortedID removes one identifier from a sorted identifier slice.
func removeSortedID(ids []string, target string) []string {
	position := sort.SearchStrings(ids, target)
	if position >= len(ids) || ids[position] != target {
		return ids
	}
	return append(ids[:position], ids[position+1:]...)
}

// marshalBulkImportSnapshot encodes a snapshot.
func marshalBulkImportSnapshot(snap bulkImportSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
