package task

import (
	"encoding/json"
	"errors"
	"hash/crc32"
	"sort"
	"strings"
	"sync"
)

// Errors reported by the escrow settlement book.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrEscrowExists    = errors.New("escrow already exists")
	ErrEscrowNotFound  = errors.New("escrow not found")
	ErrEscrowClosed    = errors.New("escrow is closed")
	ErrAmountBudget    = errors.New("escrow amount budget exceeded")
	ErrEscrowCapacity  = errors.New("escrow capacity reached")
	ErrBatchExists     = errors.New("settlement batch already exists")
	ErrBatchNotFound   = errors.New("settlement batch not found")
	ErrBatchNotSealed  = errors.New("settlement batch is not sealed")
	ErrBatchSealed     = errors.New("settlement batch is already sealed")
	ErrBatchSettled    = errors.New("settlement batch is already settled")
	ErrBatchCapacity   = errors.New("open batch capacity reached")
	ErrGenerationStale = errors.New("escrow generation is stale")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Escrow states kept by the book.
const (
	EscrowOpen      = "open"
	EscrowFunded    = "funded"
	EscrowSettled   = "settled"
	EscrowCancelled = "cancelled"
)

// Reasons recorded on settlement verdicts.
const (
	ReasonSettled         = "settled"
	ReasonAlreadySettled  = "already-settled"
	ReasonCancelled       = "cancelled"
	ReasonNotFunded       = "not-funded"
	ReasonGenerationStale = "generation-stale"
)

const (
	snapshotMagic   = "gsb/batch67-go-game-escrow-settlement-wide/snapshot/v1"
	snapshotVersion = 1
)

// EscrowConfig bounds one escrow settlement book.
type EscrowConfig struct {
	MaxEscrows          int
	MaxOpenBatches      int
	MaxEscrowsPerBatch  int
	MaxAmountPerEscrow  int64
	SettlementWindow    uint64
	CompactionRetention uint64
}

// EscrowSpec is the caller supplied identity of one escrow.
type EscrowSpec struct {
	EscrowID string
	Payer    string
	Payee    string
	Amount   int64
}

// EscrowRecord is the externally visible state of one escrow.
type EscrowRecord struct {
	EscrowID   string
	Payer      string
	Payee      string
	Target     int64
	Held       int64
	State      string
	Generation uint64
}

// DepositResult reports the progress of one deposit.
type DepositResult struct {
	EscrowID   string
	Held       int64
	Target     int64
	State      string
	Generation uint64
}

// SettlementVerdict is the disposition of one settlement attempt.
type SettlementVerdict struct {
	EscrowID string
	BatchID  string
	Amount   int64
	Settled  bool
	Reason   string
}

// BatchReport is the externally visible state of one settlement batch.
type BatchReport struct {
	BatchID    string
	Entries    int
	Settled    int
	Sealed     bool
	Generation uint64
}

// CompactionStatus reports the outcome of one compaction pass.
type CompactionStatus struct {
	Applied    int
	Pending    int
	Generation uint64
}

// BookStats counts the activity of one book.
type BookStats struct {
	Escrows       int
	Open          int
	Funded        int
	Deposits      int
	Settlements   int
	Cancellations int
	Compactions   int
	Compacted     int
	HeldAmount    int64
	SettledAmount int64
	Generation    uint64
}

// EscrowSettlementBook keeps the escrow records, settlement batches and the
// generation that couples them.
type EscrowSettlementBook struct {
	cfg            EscrowConfig
	mu             sync.Mutex
	generation     uint64
	escrows        map[string]*escrowState
	batches        map[string]*batchState
	stats          BookStats
	lastCompaction CompactionStatus
	openBatchCount int
}

// escrowState is the private record of one escrow.
type escrowState struct {
	spec       EscrowSpec
	held       int64
	state      string
	generation uint64
}

// batchState is the private record of one settlement batch.
type batchState struct {
	batchID      string
	sealed       bool
	settled      bool
	entries      int
	settledCount int
	generation   uint64
}

type snapshotEnvelope struct {
	Magic   string          `json:"magic"`
	Version int             `json:"version"`
	Payload json.RawMessage `json:"payload"`
	CRC32   uint32          `json:"crc32"`
}

type snapshotData struct {
	Config         EscrowConfig     `json:"config"`
	Generation     uint64           `json:"generation"`
	Stats          BookStats        `json:"stats"`
	LastCompaction CompactionStatus `json:"last_compaction"`
	Escrows        []snapshotEscrow `json:"escrows"`
	Batches        []snapshotBatch  `json:"batches"`
}

type snapshotEscrow struct {
	Spec       EscrowSpec `json:"spec"`
	Held       int64      `json:"held"`
	State      string     `json:"state"`
	Generation uint64     `json:"generation"`
}

type snapshotBatch struct {
	BatchID      string `json:"batch_id"`
	Sealed       bool   `json:"sealed"`
	Settled      bool   `json:"settled"`
	Entries      int    `json:"entries"`
	SettledCount int    `json:"settled_count"`
	Generation   uint64 `json:"generation"`
}

// NewEscrowSettlementBook builds an empty book with the given bounds.
func NewEscrowSettlementBook(cfg EscrowConfig) *EscrowSettlementBook {
	return &EscrowSettlementBook{
		cfg:        cfg,
		generation: 1,
		escrows:    make(map[string]*escrowState),
		batches:    make(map[string]*batchState),
		stats: BookStats{
			Generation: 1,
		},
	}
}

// Config returns the bounds the book was built with.
func (b *EscrowSettlementBook) Config() EscrowConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds of the book. Invalid bounds are rejected
// without changing the book or its existing records.
func (b *EscrowSettlementBook) Configure(cfg EscrowConfig) error {
	if !validEscrowConfig(cfg) {
		return ErrInvalidArgument
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = cfg
	return nil
}

// CreateEscrow registers one escrow. The record starts open, holds nothing
// and carries the current generation. Empty identities, non-positive amounts,
// duplicate identifiers and a full book are rejected.
func (b *EscrowSettlementBook) CreateEscrow(spec EscrowSpec) (EscrowRecord, error) {
	if blankIdentity(spec.EscrowID) || blankIdentity(spec.Payer) || blankIdentity(spec.Payee) || spec.Amount <= 0 {
		return EscrowRecord{}, ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if !validEscrowConfig(b.cfg) {
		return EscrowRecord{}, ErrInvalidArgument
	}
	if spec.Amount > b.cfg.MaxAmountPerEscrow {
		return EscrowRecord{}, ErrAmountBudget
	}
	if _, exists := b.escrows[spec.EscrowID]; exists {
		return EscrowRecord{}, ErrEscrowExists
	}
	if len(b.escrows) >= b.cfg.MaxEscrows {
		return EscrowRecord{}, ErrEscrowCapacity
	}

	record := &escrowState{
		spec:       spec,
		state:      EscrowOpen,
		generation: b.generation,
	}
	b.escrows[spec.EscrowID] = record
	b.stats.Escrows = len(b.escrows)
	b.stats.Open++
	b.stats.Generation = b.generation
	return escrowView(record), nil
}

// Deposit moves funds into one open escrow. A deposit that would exceed the
// target is rejected; reaching the target moves the escrow to funded.
func (b *EscrowSettlementBook) Deposit(escrowID string, amount int64) (DepositResult, error) {
	if amount <= 0 {
		return DepositResult{}, ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.escrows[escrowID]
	if !ok {
		return DepositResult{}, ErrEscrowNotFound
	}
	if record.state != EscrowOpen {
		return DepositResult{}, ErrEscrowClosed
	}

	target := record.spec.Amount
	if amount > target-record.held {
		return DepositResult{}, ErrAmountBudget
	}

	record.held += amount
	b.stats.Deposits++
	b.stats.HeldAmount += amount
	b.stats.Generation = b.generation
	if record.held == target {
		record.state = EscrowFunded
		b.stats.Open--
		b.stats.Funded++
	}

	return DepositResult{
		EscrowID:   record.spec.EscrowID,
		Held:       record.held,
		Target:     target,
		State:      record.state,
		Generation: record.generation,
	}, nil
}

// CancelEscrow closes one open or funded escrow and releases the held amount.
// Settled and already cancelled escrows are rejected.
func (b *EscrowSettlementBook) CancelEscrow(escrowID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.escrows[escrowID]
	if !ok {
		return ErrEscrowNotFound
	}
	if record.state != EscrowOpen && record.state != EscrowFunded {
		return ErrEscrowClosed
	}

	wasFunded := record.state == EscrowFunded
	released := record.held
	record.state = EscrowCancelled
	record.held = 0

	b.stats.Cancellations++
	b.stats.HeldAmount -= released
	if wasFunded {
		b.stats.Funded--
	} else {
		b.stats.Open--
	}
	b.stats.Generation = b.generation
	return nil
}

// Settle closes one funded escrow exactly once and records the settled
// amount. Unknown, unfunded, already closed or generation-stale escrows are
// rejected; the verdict carries the rejection reason.
func (b *EscrowSettlementBook) Settle(escrowID string) (SettlementVerdict, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.escrows[escrowID]
	if !ok {
		return SettlementVerdict{EscrowID: escrowID}, ErrEscrowNotFound
	}

	verdict := SettlementVerdict{
		EscrowID: record.spec.EscrowID,
		Amount:   record.spec.Amount,
	}

	switch record.state {
	case EscrowSettled:
		verdict.Reason = ReasonAlreadySettled
		return verdict, ErrEscrowClosed
	case EscrowCancelled:
		verdict.Reason = ReasonCancelled
		return verdict, ErrEscrowClosed
	case EscrowFunded:
		if !generationWithinWindow(record.generation, b.generation, b.cfg.SettlementWindow) {
			verdict.Reason = ReasonGenerationStale
			return verdict, ErrGenerationStale
		}

		amount := record.held
		record.state = EscrowSettled
		record.held = 0
		b.stats.Settlements++
		b.stats.SettledAmount += amount
		b.stats.HeldAmount -= amount
		b.stats.Funded--
		b.stats.Generation = b.generation

		return SettlementVerdict{
			EscrowID: record.spec.EscrowID,
			Amount:   amount,
			Settled:  true,
			Reason:   ReasonSettled,
		}, nil
	default:
		verdict.Reason = ReasonNotFunded
		return verdict, ErrEscrowClosed
	}
}

// Escrow reports one escrow without exposing the private record.
func (b *EscrowSettlementBook) Escrow(escrowID string) (EscrowRecord, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.escrows[escrowID]
	if !ok {
		return EscrowRecord{}, false
	}
	return escrowView(record), true
}

// Escrows reports every live escrow ordered by identifier.
func (b *EscrowSettlementBook) Escrows() []EscrowRecord {
	b.mu.Lock()
	records := make([]EscrowRecord, 0, len(b.escrows))
	for _, record := range b.escrows {
		records = append(records, escrowView(record))
	}
	b.mu.Unlock()

	sort.Slice(records, func(i, j int) bool {
		return records[i].EscrowID < records[j].EscrowID
	})
	return records
}

// EscrowCount reports how many live escrow records the book holds.
func (b *EscrowSettlementBook) EscrowCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.escrows)
}

// OpenBatch registers one empty settlement batch at the current generation.
// Duplicate identifiers and a full set of open batches are rejected.
func (b *EscrowSettlementBook) OpenBatch(batchID string) (BatchReport, error) {
	if blankIdentity(batchID) {
		return BatchReport{}, ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.batches[batchID]; exists {
		return BatchReport{}, ErrBatchExists
	}
	if b.openBatchCount >= b.cfg.MaxOpenBatches {
		return BatchReport{}, ErrBatchCapacity
	}

	batch := &batchState{
		batchID:    batchID,
		generation: b.generation,
	}
	b.batches[batchID] = batch
	b.openBatchCount++
	return batchReport(batch), nil
}

// SealBatch freezes one batch so its members can be settled. An unknown
// batch is rejected and an already sealed batch is rejected as well.
func (b *EscrowSettlementBook) SealBatch(batchID string) (BatchReport, error) {
	if blankIdentity(batchID) {
		return BatchReport{}, ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	batch, ok := b.batches[batchID]
	if !ok {
		return BatchReport{}, ErrBatchNotFound
	}
	if batch.sealed {
		return BatchReport{}, ErrBatchSealed
	}

	batch.sealed = true
	return batchReport(batch), nil
}

// SettleBatch settles the listed escrows as one all-or-nothing batch. The
// batch must be sealed and may settle only once; every member must be a
// distinct funded escrow inside the current settlement window. On rejection
// no escrow changes state.
func (b *EscrowSettlementBook) SettleBatch(batchID string, escrowIDs []string) (BatchReport, error) {
	if len(escrowIDs) == 0 {
		return BatchReport{}, ErrInvalidArgument
	}

	seen := make(map[string]struct{}, len(escrowIDs))
	for _, escrowID := range escrowIDs {
		if blankIdentity(escrowID) {
			return BatchReport{}, ErrInvalidArgument
		}
		if _, duplicate := seen[escrowID]; duplicate {
			return BatchReport{}, ErrInvalidArgument
		}
		seen[escrowID] = struct{}{}
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if len(escrowIDs) > b.cfg.MaxEscrowsPerBatch {
		return BatchReport{}, ErrInvalidArgument
	}

	batch, ok := b.batches[batchID]
	if !ok {
		return BatchReport{}, ErrBatchNotFound
	}
	if batch.settled {
		return BatchReport{}, ErrBatchSettled
	}
	if !batch.sealed {
		return BatchReport{}, ErrBatchNotSealed
	}

	members := make([]*escrowState, 0, len(escrowIDs))
	for _, escrowID := range escrowIDs {
		record, ok := b.escrows[escrowID]
		if !ok {
			return BatchReport{}, ErrEscrowNotFound
		}
		if record.state != EscrowFunded {
			return BatchReport{}, ErrEscrowClosed
		}
		if !generationWithinWindow(record.generation, b.generation, b.cfg.SettlementWindow) {
			return BatchReport{}, ErrGenerationStale
		}
		members = append(members, record)
	}

	for _, record := range members {
		amount := record.held
		record.state = EscrowSettled
		record.held = 0
		b.stats.Settlements++
		b.stats.SettledAmount += amount
		b.stats.HeldAmount -= amount
		b.stats.Funded--
	}

	batch.entries = len(escrowIDs)
	batch.settledCount = len(escrowIDs)
	batch.sealed = true
	batch.settled = true
	b.openBatchCount--
	b.stats.Generation = b.generation

	return batchReport(batch), nil
}

// Batch reports one settlement batch.
func (b *EscrowSettlementBook) Batch(batchID string) (BatchReport, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch, ok := b.batches[batchID]
	if !ok {
		return BatchReport{}, false
	}
	return batchReport(batch), true
}

// Batches reports every batch ordered by identifier.
func (b *EscrowSettlementBook) Batches() []BatchReport {
	b.mu.Lock()
	reports := make([]BatchReport, 0, len(b.batches))
	for _, batch := range b.batches {
		reports = append(reports, batchReport(batch))
	}
	b.mu.Unlock()

	sort.Slice(reports, func(i, j int) bool {
		return reports[i].BatchID < reports[j].BatchID
	})
	return reports
}

// BatchCount reports how many batch records the book holds.
func (b *EscrowSettlementBook) BatchCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.batches)
}

// Compact reclaims terminal escrow records whose generation is outside the
// configured retention and reports how many were removed. Reclaiming must not
// change the outcome of any live escrow.
func (b *EscrowSettlementBook) Compact() (CompactionStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	applied := 0
	for escrowID, record := range b.escrows {
		if isTerminalState(record.state) &&
			generationOutsideRetention(record.generation, b.generation, b.cfg.CompactionRetention) {
			delete(b.escrows, escrowID)
			applied++
		}
	}

	b.stats.Compactions++
	b.stats.Compacted += applied
	b.stats.Escrows = len(b.escrows)
	b.stats.Generation = b.generation
	b.lastCompaction = CompactionStatus{
		Applied:    applied,
		Pending:    len(b.escrows),
		Generation: b.generation,
	}
	return b.lastCompaction, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (b *EscrowSettlementBook) Compaction() CompactionStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastCompaction
}

// RotateGeneration advances the book generation and returns the new value.
// Funded escrows older than the settlement window can no longer settle.
func (b *EscrowSettlementBook) RotateGeneration() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.generation < ^uint64(0) {
		b.generation++
	}
	b.stats.Generation = b.generation
	return b.generation
}

// Generation returns the current book generation.
func (b *EscrowSettlementBook) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Stats reports the counters of the book.
func (b *EscrowSettlementBook) Stats() BookStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stats.Generation = b.generation
	return b.stats
}

// Snapshot exports the whole book as opaque bytes.
func (b *EscrowSettlementBook) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	escrows := make([]snapshotEscrow, 0, len(b.escrows))
	for _, record := range b.escrows {
		escrows = append(escrows, snapshotEscrow{
			Spec:       record.spec,
			Held:       record.held,
			State:      record.state,
			Generation: record.generation,
		})
	}

	batches := make([]snapshotBatch, 0, len(b.batches))
	for _, batch := range b.batches {
		batches = append(batches, snapshotBatch{
			BatchID:      batch.batchID,
			Sealed:       batch.sealed,
			Settled:      batch.settled,
			Entries:      batch.entries,
			SettledCount: batch.settledCount,
			Generation:   batch.generation,
		})
	}

	snapshot := snapshotData{
		Config:         b.cfg,
		Generation:     b.generation,
		Stats:          b.stats,
		LastCompaction: b.lastCompaction,
		Escrows:        escrows,
		Batches:        batches,
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	envelope := snapshotEnvelope{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Payload: payload,
		CRC32:   crc32.ChecksumIEEE(payload),
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the whole book with an opaque snapshot. A malformed
// snapshot is rejected without changing the current book.
func (b *EscrowSettlementBook) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	nextEscrows, nextBatches, openBatchCount, err := buildSnapshotState(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = snapshot.Config
	b.generation = snapshot.Generation
	b.escrows = nextEscrows
	b.batches = nextBatches
	b.stats = snapshot.Stats
	b.stats.Generation = snapshot.Generation
	b.lastCompaction = snapshot.LastCompaction
	b.openBatchCount = openBatchCount
	return nil
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return nil, ErrBadSnapshot
	}
	if crc32.ChecksumIEEE(envelope.Payload) != envelope.CRC32 {
		return nil, ErrBadSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return nil, ErrBadSnapshot
	}
	return &snapshot, nil
}

func buildSnapshotState(snapshot *snapshotData) (map[string]*escrowState, map[string]*batchState, int, error) {
	if !validEscrowConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, nil, 0, ErrBadSnapshot
	}
	if !validNonNegativeStats(snapshot.Stats) || snapshot.Stats.Generation != snapshot.Generation {
		return nil, nil, 0, ErrBadSnapshot
	}
	if snapshot.LastCompaction.Applied < 0 || snapshot.LastCompaction.Pending < 0 ||
		snapshot.LastCompaction.Generation > snapshot.Generation {
		return nil, nil, 0, ErrBadSnapshot
	}
	if snapshot.Stats.Compactions == 0 && snapshot.Stats.Compacted != 0 {
		return nil, nil, 0, ErrBadSnapshot
	}

	escrows := make(map[string]*escrowState, len(snapshot.Escrows))
	escrowIDs := make(map[string]struct{}, len(snapshot.Escrows))
	openCount := 0
	fundedCount := 0
	currentSettled := 0
	currentCancelled := 0
	var heldTotal int64
	var settledAmountCurrent int64

	for _, item := range snapshot.Escrows {
		spec := item.Spec
		if blankIdentity(spec.EscrowID) || blankIdentity(spec.Payer) || blankIdentity(spec.Payee) || spec.Amount <= 0 {
			return nil, nil, 0, ErrBadSnapshot
		}
		if spec.Amount > snapshot.Config.MaxAmountPerEscrow {
			return nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := escrowIDs[spec.EscrowID]; exists {
			return nil, nil, 0, ErrBadSnapshot
		}
		escrowIDs[spec.EscrowID] = struct{}{}

		if item.Generation == 0 || item.Generation > snapshot.Generation {
			return nil, nil, 0, ErrBadSnapshot
		}
		if item.Held < 0 || item.Held > spec.Amount {
			return nil, nil, 0, ErrBadSnapshot
		}

		switch item.State {
		case EscrowOpen:
			if item.Held >= spec.Amount || !addInt64(&heldTotal, item.Held) {
				return nil, nil, 0, ErrBadSnapshot
			}
			openCount++
		case EscrowFunded:
			if item.Held != spec.Amount || !addInt64(&heldTotal, item.Held) {
				return nil, nil, 0, ErrBadSnapshot
			}
			fundedCount++
		case EscrowSettled:
			if item.Held != 0 || !addInt64(&settledAmountCurrent, spec.Amount) {
				return nil, nil, 0, ErrBadSnapshot
			}
			currentSettled++
		case EscrowCancelled:
			if item.Held != 0 {
				return nil, nil, 0, ErrBadSnapshot
			}
			currentCancelled++
		default:
			return nil, nil, 0, ErrBadSnapshot
		}

		escrows[spec.EscrowID] = &escrowState{
			spec:       spec,
			held:       item.Held,
			state:      item.State,
			generation: item.Generation,
		}
	}

	if snapshot.Stats.Escrows != len(snapshot.Escrows) ||
		snapshot.Stats.Open != openCount ||
		snapshot.Stats.Funded != fundedCount ||
		snapshot.Stats.HeldAmount != heldTotal ||
		snapshot.Stats.Settlements < currentSettled ||
		snapshot.Stats.Cancellations < currentCancelled ||
		snapshot.Stats.SettledAmount < settledAmountCurrent {
		return nil, nil, 0, ErrBadSnapshot
	}

	batches := make(map[string]*batchState, len(snapshot.Batches))
	batchIDs := make(map[string]struct{}, len(snapshot.Batches))
	openBatchCount := 0
	for _, item := range snapshot.Batches {
		if blankIdentity(item.BatchID) {
			return nil, nil, 0, ErrBadSnapshot
		}
		if _, exists := batchIDs[item.BatchID]; exists {
			return nil, nil, 0, ErrBadSnapshot
		}
		batchIDs[item.BatchID] = struct{}{}
		if item.Generation == 0 || item.Generation > snapshot.Generation {
			return nil, nil, 0, ErrBadSnapshot
		}
		if item.Entries < 0 || item.SettledCount < 0 || item.Entries > snapshot.Config.MaxEscrowsPerBatch {
			return nil, nil, 0, ErrBadSnapshot
		}
		if item.Settled {
			if !item.Sealed || item.Entries == 0 || item.SettledCount != item.Entries {
				return nil, nil, 0, ErrBadSnapshot
			}
		} else {
			openBatchCount++
			if item.Entries != 0 || item.SettledCount != 0 {
				return nil, nil, 0, ErrBadSnapshot
			}
		}

		batches[item.BatchID] = &batchState{
			batchID:      item.BatchID,
			sealed:       item.Sealed,
			settled:      item.Settled,
			entries:      item.Entries,
			settledCount: item.SettledCount,
			generation:   item.Generation,
		}
	}

	return escrows, batches, openBatchCount, nil
}

func validNonNegativeStats(stats BookStats) bool {
	return stats.Escrows >= 0 &&
		stats.Open >= 0 &&
		stats.Funded >= 0 &&
		stats.Deposits >= 0 &&
		stats.Settlements >= 0 &&
		stats.Cancellations >= 0 &&
		stats.Compactions >= 0 &&
		stats.Compacted >= 0 &&
		stats.HeldAmount >= 0 &&
		stats.SettledAmount >= 0 &&
		stats.Generation > 0
}

func addInt64(total *int64, value int64) bool {
	const maxInt64 = int64(^uint64(0) >> 1)
	if value < 0 || *total > maxInt64-value {
		return false
	}
	*total += value
	return true
}

func escrowView(record *escrowState) EscrowRecord {
	return EscrowRecord{
		EscrowID:   record.spec.EscrowID,
		Payer:      record.spec.Payer,
		Payee:      record.spec.Payee,
		Target:     record.spec.Amount,
		Held:       record.held,
		State:      record.state,
		Generation: record.generation,
	}
}

func batchReport(batch *batchState) BatchReport {
	return BatchReport{
		BatchID:    batch.batchID,
		Entries:    batch.entries,
		Settled:    batch.settledCount,
		Sealed:     batch.sealed,
		Generation: batch.generation,
	}
}

func blankIdentity(value string) bool {
	return strings.TrimSpace(value) == ""
}

func generationWithinWindow(recordGeneration, currentGeneration, window uint64) bool {
	if currentGeneration < recordGeneration {
		return false
	}
	return currentGeneration-recordGeneration <= window
}

func generationOutsideRetention(recordGeneration, currentGeneration, retention uint64) bool {
	if currentGeneration < recordGeneration {
		return false
	}
	return currentGeneration-recordGeneration > retention
}

func isTerminalState(state string) bool {
	return state == EscrowSettled || state == EscrowCancelled
}

// validEscrowConfig reports whether the bounds are usable.
func validEscrowConfig(cfg EscrowConfig) bool {
	return cfg.MaxEscrows > 0 &&
		cfg.MaxOpenBatches > 0 &&
		cfg.MaxEscrowsPerBatch > 0 &&
		cfg.MaxAmountPerEscrow > 0 &&
		cfg.SettlementWindow >= 0 &&
		cfg.CompactionRetention >= 0
}
