package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the epoch barrier.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrStaleGeneration    = errors.New("generation is no longer current")
	ErrAlreadyArrived     = errors.New("worker already arrived in this generation")
	ErrBarrierSealed      = errors.New("barrier generation is sealed")
	ErrBarrierIncomplete  = errors.New("barrier generation is neither complete nor sealed")
	ErrBarrierBusy        = errors.New("barrier generation already has arrivals")
	ErrRecordLimit        = errors.New("arrival record limit reached")
	ErrGenerationRollback = errors.New("snapshot generation moves backwards")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// BarrierConfig bounds one epoch barrier. Expected is the number of distinct
// workers one generation waits for; InitialGeneration is the generation the
// barrier starts at; MaxRecords is the number of arrival records retained at
// once; SealBudget is the number of historical records one seal pass may
// compact.
type BarrierConfig struct {
	Expected          int
	InitialGeneration uint64
	MaxRecords        int
	SealBudget        int
}

// ArrivalReceipt is the outcome of one accepted arrival.
type ArrivalReceipt struct {
	WorkerID   string
	Generation uint64
	Arrived    int
	Expected   int
	Complete   bool
}

// WaitReport is the current state of one barrier generation.
type WaitReport struct {
	Generation uint64
	Arrived    int
	Expected   int
	Complete   bool
	Sealed     bool
}

// AdvanceReport is the outcome of one accepted generation advance.
type AdvanceReport struct {
	From       uint64
	To         uint64
	Arrived    int
	Complete   bool
	Generation uint64
}

// SealReport is the outcome of one seal pass. Examined counts the historical
// records inspected, Compacted the records dropped, Kept the historical
// records left uncompacted, BudgetLeft the records the pass was allowed to
// inspect but did not, and Records the total records still retained.
type SealReport struct {
	Generation uint64
	Arrived    int
	Expected   int
	Complete   bool
	Examined   int
	Compacted  int
	Kept       int
	BudgetLeft int
	Records    int
}

// EpochArrival is one retained arrival record.
type EpochArrival struct {
	Epoch    uint64
	WorkerID string
	Sequence uint64
}

// SealedEpoch summarizes one finished generation.
type SealedEpoch struct {
	Epoch    uint64
	Arrived  int
	Expected int
	Complete bool
}

// BarrierStats counts the activity of one barrier.
type BarrierStats struct {
	Generation   uint64
	Expected     int
	Arrived      int
	Workers      int
	Records      int
	SealedEpochs int
	Arrivals     int64
	Duplicates   int64
	Advances     int64
	Seals        int64
	Compacted    int64
	Rejected     int64
}

// AuditReport reconciles the current arrival set, the retained records and the
// sealed generation summaries.
type AuditReport struct {
	Generation uint64
	Expected   int
	Arrived    int
	Workers    int
	Records    int
	Consistent bool
}

// recordRing is an arrival-ordered bounded queue of arrival records. The oldest
// live record sits at head and size records are live. Removing a prefix of at
// most n records is O(n) and never copies the retained suffix, so a seal pass
// whose budget is B costs O(B) no matter how many records are retained.
type recordRing struct {
	slots []EpochArrival
	head  int
	size  int
}

func newRecordRing(capacity int) *recordRing {
	if capacity < 0 {
		capacity = 0
	}
	return &recordRing{slots: make([]EpochArrival, capacity)}
}

func (r *recordRing) push(record EpochArrival) {
	index := (r.head + r.size) % len(r.slots)
	r.slots[index] = record
	r.size++
}

func (r *recordRing) offsetAt(offset int) EpochArrival {
	return r.slots[(r.head+offset)%len(r.slots)]
}

func (r *recordRing) dropFront(count int) {
	for i := 0; i < count; i++ {
		index := (r.head + i) % len(r.slots)
		r.slots[index] = EpochArrival{}
	}
	r.head = (r.head + count) % len(r.slots)
	r.size -= count
}

func (r *recordRing) ordered() []EpochArrival {
	records := make([]EpochArrival, 0, r.size)
	for i := 0; i < r.size; i++ {
		records = append(records, r.offsetAt(i))
	}
	return records
}

// resize replaces the backing capacity while preserving arrival order.
func (r *recordRing) resize(capacity int) {
	if capacity == len(r.slots) {
		return
	}
	ordered := r.ordered()
	r.slots = make([]EpochArrival, capacity)
	r.head = 0
	r.size = 0
	for _, record := range ordered {
		r.push(record)
	}
}

// snapshotMagic and snapshotVersion frame the opaque export payload.
const (
	snapshotMagic   = "BEL1"
	snapshotVersion = uint16(1)
)

// snapshotDTO is the serializable whole-state representation. All maps and
// slices are owned by the DTO and never alias the live barrier.
type snapshotDTO struct {
	Version      int
	Config       BarrierConfig
	Generation   uint64
	Sealed       bool
	Sequence     uint64
	Arrived      map[string]uint64
	Workers      []string
	Records      []EpochArrival
	SealedEpochs []SealedEpoch
	Stats        BarrierStats
}

// EpochBarrier arbitrates barrier generations, the arrival set of the current
// generation and the retained arrival records.
type EpochBarrier struct {
	cfg BarrierConfig

	mu           sync.Mutex
	generation   uint64
	sealed       bool
	sequence     uint64
	arrived      map[string]uint64
	workers      map[string]struct{}
	ring         *recordRing
	pending      int
	sealedEpochs []SealedEpoch
	stats        BarrierStats
}

// NewEpochBarrier builds an empty barrier at the configured initial
// generation. No worker has arrived and no record is retained.
func NewEpochBarrier(cfg BarrierConfig) *EpochBarrier {
	return &EpochBarrier{
		cfg:        cfg,
		generation: cfg.InitialGeneration,
		arrived:    make(map[string]uint64),
		workers:    make(map[string]struct{}),
		ring:       newRecordRing(cfg.MaxRecords),
		stats: BarrierStats{
			Generation: cfg.InitialGeneration,
			Expected:   cfg.Expected,
		},
	}
}

// Config returns the bounds the barrier was built with.
func (b *EpochBarrier) Config() BarrierConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation reports the current barrier generation.
func (b *EpochBarrier) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Expected reports how many distinct workers the current generation waits for.
func (b *EpochBarrier) Expected() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg.Expected
}

// Sealed reports whether the current generation stopped accepting arrivals.
func (b *EpochBarrier) Sealed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sealed
}

// ArrivalCount reports how many distinct workers arrived in the current
// generation.
func (b *EpochBarrier) ArrivalCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.arrived)
}

// Complete reports whether the current generation reached the expected number
// of arrivals.
func (b *EpochBarrier) Complete() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.arrived) >= b.cfg.Expected
}

// RecordCount reports how many arrival records are retained.
func (b *EpochBarrier) RecordCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ring.size
}

// PendingRecords reports how many retained records belong to generations
// before the current one and can still be compacted by a seal pass.
func (b *EpochBarrier) PendingRecords() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pending
}

// WorkerCount reports how many distinct workers ever arrived.
func (b *EpochBarrier) WorkerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.workers)
}

// SealedEpochCount reports how many finished generation summaries are
// retained.
func (b *EpochBarrier) SealedEpochCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sealedEpochs)
}

// Stats returns the counters of the barrier.
func (b *EpochBarrier) Stats() BarrierStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// syncStatsLocked mirrors the live gauges into the stats value. The caller
// must hold b.mu.
func (b *EpochBarrier) syncStatsLocked() {
	b.stats.Generation = b.generation
	b.stats.Expected = b.cfg.Expected
	b.stats.Arrived = len(b.arrived)
	b.stats.Workers = len(b.workers)
	b.stats.Records = b.ring.size
	b.stats.SealedEpochs = len(b.sealedEpochs)
}

// Audit reconciles the current arrival set, the retained records and the
// sealed generation summaries.
func (b *EpochBarrier) Audit() (AuditReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	report := AuditReport{
		Generation: b.generation,
		Expected:   b.cfg.Expected,
		Arrived:    len(b.arrived),
		Workers:    len(b.workers),
		Records:    b.ring.size,
	}
	report.Consistent = b.stateConsistentLocked()
	return report, nil
}

// stateConsistentLocked checks that every view derives from the same facts.
// The caller must hold b.mu.
func (b *EpochBarrier) stateConsistentLocked() bool {
	if b.stats.Generation != b.generation ||
		b.stats.Expected != b.cfg.Expected ||
		b.stats.Arrived != len(b.arrived) ||
		b.stats.Workers != len(b.workers) ||
		b.stats.Records != b.ring.size ||
		b.stats.SealedEpochs != len(b.sealedEpochs) {
		return false
	}

	currentRecords := make(map[string]struct{})
	pending := 0
	var previousEpoch uint64
	var previousSequence uint64
	for i := 0; i < b.ring.size; i++ {
		record := b.ring.offsetAt(i)
		if record.WorkerID == "" {
			return false
		}
		if i > 0 && (record.Epoch < previousEpoch || record.Sequence <= previousSequence) {
			return false
		}
		previousEpoch = record.Epoch
		previousSequence = record.Sequence
		if record.Epoch < b.generation {
			pending++
		} else if record.Epoch == b.generation {
			if _, duplicate := currentRecords[record.WorkerID]; duplicate {
				return false
			}
			currentRecords[record.WorkerID] = struct{}{}
		} else {
			return false
		}
	}
	if pending != b.pending {
		return false
	}
	if len(currentRecords) != len(b.arrived) {
		return false
	}
	for worker := range b.arrived {
		if _, ok := currentRecords[worker]; !ok {
			return false
		}
		if _, ok := b.workers[worker]; !ok {
			return false
		}
	}
	for i, summary := range b.sealedEpochs {
		if summary.Epoch == 0 || summary.Expected <= 0 {
			return false
		}
		if i > 0 && summary.Epoch <= b.sealedEpochs[i-1].Epoch {
			return false
		}
	}
	return true
}

// Configure replaces the bounds without touching the current arrival set, the
// retained records or the sealed generation summaries. Every bound must be
// positive, the record ceiling must hold the retained records and the new
// expected count must be at least the current arrival count. The current
// generation must not have accepted an arrival yet. A successful
// configuration advances the generation.
func (b *EpochBarrier) Configure(cfg BarrierConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if cfg.Expected <= 0 || cfg.InitialGeneration == 0 || cfg.MaxRecords <= 0 || cfg.SealBudget <= 0 {
		return ErrInvalidArgument
	}
	if cfg.MaxRecords < b.ring.size {
		return ErrInvalidArgument
	}
	if cfg.Expected < len(b.arrived) {
		return ErrInvalidArgument
	}
	if len(b.arrived) != 0 {
		return ErrBarrierBusy
	}

	b.cfg = cfg
	b.ring.resize(cfg.MaxRecords)
	b.arrived = make(map[string]uint64)
	b.generation++
	b.sealed = false
	b.syncStatsLocked()
	return nil
}

// Arrive records one worker in one barrier generation. The worker identifier
// must not be empty, the supplied generation must equal the current
// generation, the current generation must not be sealed, the worker must not
// already have arrived in this generation and the record ceiling must hold
// one more record. An accepted arrival does not advance the generation.
func (b *EpochBarrier) Arrive(generation uint64, workerID string) (ArrivalReceipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if workerID == "" {
		b.stats.Rejected++
		return ArrivalReceipt{}, ErrInvalidArgument
	}
	if generation != b.generation {
		b.stats.Rejected++
		return ArrivalReceipt{}, ErrStaleGeneration
	}
	if b.sealed {
		b.stats.Rejected++
		return ArrivalReceipt{}, ErrBarrierSealed
	}
	if _, exists := b.arrived[workerID]; exists {
		b.stats.Duplicates++
		b.stats.Rejected++
		return ArrivalReceipt{}, ErrAlreadyArrived
	}
	if b.ring.size >= b.cfg.MaxRecords {
		b.stats.Rejected++
		return ArrivalReceipt{}, ErrRecordLimit
	}

	b.sequence++
	sequence := b.sequence
	b.arrived[workerID] = sequence
	b.workers[workerID] = struct{}{}
	b.ring.push(EpochArrival{
		Epoch:    b.generation,
		WorkerID: workerID,
		Sequence: sequence,
	})
	b.stats.Arrivals++
	b.syncStatsLocked()

	return ArrivalReceipt{
		WorkerID:   workerID,
		Generation: b.generation,
		Arrived:    len(b.arrived),
		Expected:   b.cfg.Expected,
		Complete:   len(b.arrived) >= b.cfg.Expected,
	}, nil
}

// Arrived reports whether one worker arrived in the current generation.
func (b *EpochBarrier) Arrived(workerID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.arrived[workerID]
	return ok
}

// Arrivals reports the workers that arrived in the current generation in
// ascending identifier order. The returned slice is detached from the barrier.
func (b *EpochBarrier) Arrivals() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	workers := make([]string, 0, len(b.arrived))
	for workerID := range b.arrived {
		workers = append(workers, workerID)
	}
	sort.Strings(workers)
	return workers
}

// Workers reports every distinct worker that ever arrived, in ascending
// identifier order. The returned slice is detached from the barrier.
func (b *EpochBarrier) Workers() []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	workers := make([]string, 0, len(b.workers))
	for workerID := range b.workers {
		workers = append(workers, workerID)
	}
	sort.Strings(workers)
	return workers
}

// Wait reports the current state of the barrier generation. It never blocks.
func (b *EpochBarrier) Wait() WaitReport {
	b.mu.Lock()
	defer b.mu.Unlock()

	return WaitReport{
		Generation: b.generation,
		Arrived:    len(b.arrived),
		Expected:   b.cfg.Expected,
		Complete:   len(b.arrived) >= b.cfg.Expected,
		Sealed:     b.sealed,
	}
}

// Advance finishes the current generation and opens the next one. The current
// generation must be complete or sealed. The arrival set is cleared, a summary
// is retained and the generation advances by one.
func (b *EpochBarrier) Advance() (AdvanceReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	arrived := len(b.arrived)
	complete := arrived >= b.cfg.Expected
	if !b.sealed && !complete {
		return AdvanceReport{}, ErrBarrierIncomplete
	}

	from := b.generation
	b.sealedEpochs = append(b.sealedEpochs, SealedEpoch{
		Epoch:    from,
		Arrived:  arrived,
		Expected: b.cfg.Expected,
		Complete: complete,
	})

	b.arrived = make(map[string]uint64)
	b.generation = from + 1
	b.sealed = false
	// Every retained record belongs to a generation at or before the one just
	// finished, so after the advance the whole log is pending compaction.
	b.pending = b.ring.size
	b.stats.Advances++
	b.syncStatsLocked()

	return AdvanceReport{
		From:       from,
		To:         b.generation,
		Arrived:    arrived,
		Complete:   complete,
		Generation: b.generation,
	}, nil
}

// Seal stops the current generation from accepting further arrivals and
// compacts at most SealBudget historical arrival records. Sealing an already
// sealed generation is allowed and only compacts more history. Seal does not
// advance the generation.
func (b *EpochBarrier) Seal() (SealReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.sealed = true
	b.stats.Seals++

	budget := b.cfg.SealBudget
	examined := 0
	// Historical records form the arrival-ordered prefix of the ring, so the
	// pass never scans beyond its budget.
	for examined < budget && examined < b.pending {
		record := b.ring.offsetAt(examined)
		if record.Epoch >= b.generation {
			break
		}
		examined++
	}

	compacted := examined
	if compacted > 0 {
		b.ring.dropFront(compacted)
		b.pending -= compacted
		b.stats.Compacted += int64(compacted)
	}
	b.syncStatsLocked()

	return SealReport{
		Generation: b.generation,
		Arrived:    len(b.arrived),
		Expected:   b.cfg.Expected,
		Complete:   len(b.arrived) >= b.cfg.Expected,
		Examined:   examined,
		Compacted:  compacted,
		Kept:       b.pending,
		BudgetLeft: budget - examined,
		Records:    b.ring.size,
	}, nil
}

// EpochRecords reports the retained arrival records of one generation in
// arrival order. The returned slice and its records are copies.
func (b *EpochBarrier) EpochRecords(epoch uint64) []EpochArrival {
	b.mu.Lock()
	defer b.mu.Unlock()

	records := make([]EpochArrival, 0)
	for i := 0; i < b.ring.size; i++ {
		record := b.ring.offsetAt(i)
		if record.Epoch == epoch {
			records = append(records, record)
		}
	}
	return records
}

// SealedEpochs reports the retained finished generation summaries in ascending
// generation order. The returned slice is detached from the barrier.
func (b *EpochBarrier) SealedEpochs() []SealedEpoch {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]SealedEpoch(nil), b.sealedEpochs...)
}

// Reset clears the arrival set, the retained records and the sealed generation
// summaries, and advances the generation once.
func (b *EpochBarrier) Reset() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.generation++
	b.sealed = false
	b.sequence = 0
	b.arrived = make(map[string]uint64)
	b.workers = make(map[string]struct{})
	b.ring = newRecordRing(b.cfg.MaxRecords)
	b.pending = 0
	b.sealedEpochs = nil
	b.stats = BarrierStats{
		Generation: b.generation,
		Expected:   b.cfg.Expected,
	}
	return nil
}

// encodeSnapshot frames the gob payload with a magic header, version, length
// and CRC so truncation, corruption and foreign payloads are rejected.
func encodeSnapshot(dto snapshotDTO) ([]byte, error) {
	var payload bytes.Buffer
	encoder := gob.NewEncoder(&payload)
	if err := encoder.Encode(&dto); err != nil {
		return nil, err
	}
	body := payload.Bytes()

	data := make([]byte, 10+len(body)+4)
	copy(data[0:4], snapshotMagic)
	binary.BigEndian.PutUint16(data[4:6], snapshotVersion)
	binary.BigEndian.PutUint32(data[6:10], uint32(len(body)))
	copy(data[10:10+len(body)], body)
	crc := crc32.ChecksumIEEE(data[:10+len(body)])
	binary.BigEndian.PutUint32(data[10+len(body):], crc)
	return data, nil
}

// decodeSnapshot parses and validates a framed snapshot without touching any
// live barrier state.
func decodeSnapshot(data []byte) (*snapshotDTO, error) {
	if len(data) < 14 || string(data[:4]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	if binary.BigEndian.Uint16(data[4:6]) != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	bodyLength := int(binary.BigEndian.Uint32(data[6:10]))
	if bodyLength < 0 || len(data) != 10+bodyLength+4 {
		return nil, ErrBadSnapshot
	}
	expectedCRC := binary.BigEndian.Uint32(data[10+bodyLength:])
	if crc32.ChecksumIEEE(data[:10+bodyLength]) != expectedCRC {
		return nil, ErrBadSnapshot
	}

	dto := &snapshotDTO{}
	decoder := gob.NewDecoder(bytes.NewReader(data[10 : 10+bodyLength]))
	if err := decoder.Decode(dto); err != nil {
		return nil, ErrBadSnapshot
	}
	if dto.Version != int(snapshotVersion) {
		return nil, ErrBadSnapshot
	}
	if err := validateSnapshot(dto); err != nil {
		return nil, err
	}
	return dto, nil
}

// validateSnapshot enforces the same single-fact invariants the live barrier
// maintains, so a structurally valid frame can never restore a split state.
func validateSnapshot(dto *snapshotDTO) error {
	cfg := dto.Config
	if cfg.Expected <= 0 || cfg.InitialGeneration == 0 || cfg.MaxRecords <= 0 || cfg.SealBudget <= 0 {
		return ErrBadSnapshot
	}
	if len(dto.Records) > cfg.MaxRecords {
		return ErrBadSnapshot
	}
	for workerID := range dto.Arrived {
		if workerID == "" {
			return ErrBadSnapshot
		}
	}

	currentRecords := make(map[string]struct{})
	var previousEpoch uint64
	var previousSequence uint64
	for i, record := range dto.Records {
		if record.WorkerID == "" {
			return ErrBadSnapshot
		}
		if i > 0 && (record.Epoch < previousEpoch || record.Sequence <= previousSequence) {
			return ErrBadSnapshot
		}
		previousEpoch = record.Epoch
		previousSequence = record.Sequence
		if record.Epoch > dto.Generation {
			return ErrBadSnapshot
		}
		if record.Epoch == dto.Generation {
			if _, duplicate := currentRecords[record.WorkerID]; duplicate {
				return ErrBadSnapshot
			}
			currentRecords[record.WorkerID] = struct{}{}
		}
	}
	if len(currentRecords) != len(dto.Arrived) {
		return ErrBadSnapshot
	}
	for workerID := range dto.Arrived {
		if _, ok := currentRecords[workerID]; !ok {
			return ErrBadSnapshot
		}
	}

	workers := make(map[string]struct{}, len(dto.Workers))
	for _, workerID := range dto.Workers {
		if workerID == "" {
			return ErrBadSnapshot
		}
		workers[workerID] = struct{}{}
	}
	for _, record := range dto.Records {
		if _, ok := workers[record.WorkerID]; !ok {
			return ErrBadSnapshot
		}
	}
	for workerID := range dto.Arrived {
		if _, ok := workers[workerID]; !ok {
			return ErrBadSnapshot
		}
	}

	for i, summary := range dto.SealedEpochs {
		if summary.Epoch == 0 || summary.Expected <= 0 {
			return ErrBadSnapshot
		}
		if i > 0 && summary.Epoch <= dto.SealedEpochs[i-1].Epoch {
			return ErrBadSnapshot
		}
	}
	return nil
}

// Snapshot exports the whole barrier state as opaque bytes.
func (b *EpochBarrier) Snapshot() ([]byte, error) {
	b.mu.Lock()
	dto := snapshotDTO{
		Version:      int(snapshotVersion),
		Config:       b.cfg,
		Generation:   b.generation,
		Sealed:       b.sealed,
		Sequence:     b.sequence,
		Arrived:      make(map[string]uint64, len(b.arrived)),
		Workers:      make([]string, 0, len(b.workers)),
		Records:      b.ring.ordered(),
		SealedEpochs: append([]SealedEpoch(nil), b.sealedEpochs...),
		Stats:        b.stats,
	}
	for workerID, sequence := range b.arrived {
		dto.Arrived[workerID] = sequence
	}
	for workerID := range b.workers {
		dto.Workers = append(dto.Workers, workerID)
	}
	sort.Strings(dto.Workers)
	b.mu.Unlock()

	return encodeSnapshot(dto)
}

// Restore replaces the whole barrier state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot whose generation is older than the current one is rejected, so the
// barrier generation never moves backwards.
func (b *EpochBarrier) Restore(data []byte) error {
	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if dto.Generation < b.generation {
		return ErrGenerationRollback
	}

	ring := newRecordRing(dto.Config.MaxRecords)
	for _, record := range dto.Records {
		ring.push(record)
	}
	workers := make(map[string]struct{}, len(dto.Workers))
	for _, workerID := range dto.Workers {
		workers[workerID] = struct{}{}
	}
	arrived := make(map[string]uint64, len(dto.Arrived))
	for workerID, sequence := range dto.Arrived {
		arrived[workerID] = sequence
	}
	pending := 0
	for _, record := range dto.Records {
		if record.Epoch < dto.Generation {
			pending++
		}
	}

	b.cfg = dto.Config
	b.generation = dto.Generation
	b.sealed = dto.Sealed
	b.sequence = dto.Sequence
	b.arrived = arrived
	b.workers = workers
	b.ring = ring
	b.pending = pending
	b.sealedEpochs = append([]SealedEpoch(nil), dto.SealedEpochs...)
	b.stats = dto.Stats
	b.syncStatsLocked()
	return nil
}
