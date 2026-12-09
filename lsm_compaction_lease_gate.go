// Package task implements the compaction lease and snapshot gate for an LSM
// storage engine. The gate ties every compaction to an exclusive key range
// lease, a pinned set of input SSTable generations and a flush watermark, and
// makes snapshot restore an atomic epoch switch.
package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sort"
	"sync"
	"time"
)

// Rejection classes reported by the compaction lease gate. Implementations
// return these sentinels so callers can distinguish a policy rejection from a
// malformed descriptor, a stale generation or a damaged snapshot.
var (
	ErrInvalidConfig     = errors.New("invalid compaction lease gate configuration")
	ErrInvalidRange      = errors.New("invalid key range")
	ErrInvalidSSTable    = errors.New("invalid sstable descriptor")
	ErrDuplicateSSTable  = errors.New("sstable already registered")
	ErrStaleGeneration   = errors.New("sstable generation would move backwards")
	ErrUnknownSSTable    = errors.New("unknown sstable")
	ErrInvalidInput      = errors.New("invalid compaction input reference")
	ErrInvalidInputCount = errors.New("invalid compaction input count")
	ErrDuplicateInput    = errors.New("duplicate compaction input")
	ErrInputGeneration   = errors.New("compaction input generation mismatch")
	ErrLevelMismatch     = errors.New("input or output level mismatch")
	ErrInvalidLevel      = errors.New("level out of range")
	ErrInputNotContained = errors.New("compaction input is not contained in the lease range")
	ErrLeaseConflict     = errors.New("key range already leased to another compaction")
	ErrLeaseLimit        = errors.New("compaction lease table is full")
	ErrLeaseUnknown      = errors.New("unknown compaction lease")
	ErrLeaseStale        = errors.New("compaction lease is stale")
	ErrInputChanged      = errors.New("compaction input generation changed")
	ErrInputMissing      = errors.New("compaction input was removed")
	ErrInvalidOutput     = errors.New("invalid compaction output")
	ErrFlushConflict     = errors.New("flush range overlaps an active compaction lease")
	ErrBadSnapshot       = errors.New("snapshot payload is malformed")
	ErrSnapshotChecksum  = errors.New("snapshot checksum mismatch")
	ErrSnapshotConfig    = errors.New("snapshot configuration mismatch")
)

const (
	// DefaultMaxLeases is the lease table size used when GateConfig leaves
	// MaxLeases zero.
	DefaultMaxLeases = 4096
	// MaxLeaseTableCap is the hard ceiling for the lease table, independent of
	// how large the configured value is.
	MaxLeaseTableCap = 4096
	// DefaultMaxInputsPerCompaction is the input-count limit used when
	// GateConfig leaves MaxInputsPerCompaction zero.
	DefaultMaxInputsPerCompaction = 32
	// MaxInputsPerCompaction is the hard ceiling for one compaction's inputs.
	MaxInputsPerCompaction = 64
	// MaxLevel is the largest SSTable level understood by the gate.
	MaxLevel = 7
	// CompactionP99Budget is the per-acquire latency budget used by the
	// sustained concurrency check.
	CompactionP99Budget time.Duration = 5 * time.Millisecond
)

// KeyRange is a half-open key interval [Start, End). Both endpoints must be
// non-empty and Start must sort strictly before End.
type KeyRange struct {
	Start []byte
	End   []byte
}

// SSTable is one immutable table visible to the gate. ID is non-empty and
// unique. Generation starts at one and only moves forward. Level lies in
// [0, MaxLevel]. The table covers the half-open interval [Smallest, Largest),
// which must be non-empty.
type SSTable struct {
	ID         string
	Generation uint64
	Level      int
	Smallest   []byte
	Largest    []byte
}

// SSTableRef pins one input table to the generation the caller observed.
type SSTableRef struct {
	ID         string
	Generation uint64
}

// CompactionRequest asks for one exclusive range lease over a non-empty set of
// input tables. Every input must sit at the same level and OutputLevel must be
// exactly one greater.
type CompactionRequest struct {
	Range       KeyRange
	Inputs      []SSTableRef
	OutputLevel int
}

// CompactionLease is the handle returned by AcquireCompaction. Inputs are
// sorted by ID. Epoch identifies the registry epoch the lease belongs to;
// restoring a snapshot advances the epoch and invalidates every older handle.
// FlushSeq records the flush watermark observed at acquisition.
type CompactionLease struct {
	ID          uint64
	Range       KeyRange
	Inputs      []SSTableRef
	OutputLevel int
	Epoch       uint64
	FlushSeq    uint64
}

// GateConfig bounds one compaction lease gate. Zero values select the
// documented defaults. Negative values and values above the hard ceilings are
// rejected instead of clamped.
type GateConfig struct {
	MaxLeases              int
	MaxInputsPerCompaction int
}

// LeaseStats reports committed counters and current occupancy.
type LeaseStats struct {
	SSTablesRegistered   uint64
	SSTablesRemoved      uint64
	Flushes              uint64
	FlushRejected        uint64
	LeasesAcquired       uint64
	AcquireRejected      uint64
	LeasesReleased       uint64
	LeasesInvalidated    uint64
	CompactionsCompleted uint64
	SnapshotSaves        uint64
	SnapshotRestores     uint64
	SnapshotFailures     uint64
	ActiveLeases         int
	SSTableCount         int
}

// leaseRangeEntry is one item of the active-lease interval index. Active
// leases are pairwise disjoint, so a query only needs to inspect the
// predecessor and successor around its start key.
type leaseRangeEntry struct {
	id    uint64
	start []byte
	end   []byte
}

// CompactionLeaseGate owns the SSTable registry, the exclusive range leases,
// the flush watermark, the registry epoch and the counters for one storage
// engine. Every exported mutation is linearized by one mutex; rejected
// mutations leave the registry, leases and counters unchanged except for the
// matching rejection or failure counter.
type CompactionLeaseGate struct {
	cfg         GateConfig
	mu          sync.Mutex
	epoch       uint64
	flushSeq    uint64
	nextLeaseID uint64
	sstables    map[string]SSTable
	leases      map[uint64]CompactionLease
	rangeIndex  []leaseRangeEntry
	stats       LeaseStats
}

// NewCompactionLeaseGate validates cfg, applies the defaults and builds an
// empty gate. MaxLeases must lie in [1, MaxLeaseTableCap] after the zero
// default is applied; MaxInputsPerCompaction must lie in
// [1, MaxInputsPerCompaction] after its default.
func NewCompactionLeaseGate(cfg GateConfig) (*CompactionLeaseGate, error) {
	if cfg.MaxLeases < 0 || cfg.MaxLeases > MaxLeaseTableCap {
		return nil, ErrInvalidConfig
	}
	if cfg.MaxInputsPerCompaction < 0 || cfg.MaxInputsPerCompaction > MaxInputsPerCompaction {
		return nil, ErrInvalidConfig
	}
	if cfg.MaxLeases == 0 {
		cfg.MaxLeases = DefaultMaxLeases
	}
	if cfg.MaxInputsPerCompaction == 0 {
		cfg.MaxInputsPerCompaction = DefaultMaxInputsPerCompaction
	}
	return &CompactionLeaseGate{
		cfg:         cfg,
		nextLeaseID: 1,
		sstables:    make(map[string]SSTable),
		leases:      make(map[uint64]CompactionLease),
	}, nil
}

// Config returns the normalized gate configuration.
func (g *CompactionLeaseGate) Config() GateConfig {
	return g.cfg
}

// RegisterSSTable validates and registers one table. Registering the same ID
// with the same generation is a duplicate, a lower generation is stale, and a
// higher generation replaces the descriptor and invalidates every active lease
// that pinned the old generation.
func (g *CompactionLeaseGate) RegisterSSTable(table SSTable) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validSSTable(table) {
		return ErrInvalidSSTable
	}
	existing, ok := g.sstables[table.ID]
	if ok {
		switch {
		case table.Generation == existing.Generation:
			return ErrDuplicateSSTable
		case table.Generation < existing.Generation:
			return ErrStaleGeneration
		}
	}
	g.sstables[table.ID] = cloneSSTable(table)
	g.stats.SSTablesRegistered++
	if ok {
		g.invalidateLeasesForInputLocked(table.ID)
	}
	return nil
}

// RemoveSSTable removes one table and invalidates every active lease that
// pinned it. Removing an unknown ID is rejected.
func (g *CompactionLeaseGate) RemoveSSTable(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.sstables[id]; !ok {
		return ErrUnknownSSTable
	}
	delete(g.sstables, id)
	g.stats.SSTablesRemoved++
	g.invalidateLeasesForInputLocked(id)
	return nil
}

// SSTable returns a copy of one registered table.
func (g *CompactionLeaseGate) SSTable(id string) (SSTable, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	table, ok := g.sstables[id]
	if !ok {
		return SSTable{}, false
	}
	return cloneSSTable(table), true
}

// SSTables returns every registered table sorted by ID.
func (g *CompactionLeaseGate) SSTables() []SSTable {
	g.mu.Lock()
	defer g.mu.Unlock()

	ids := make([]string, 0, len(g.sstables))
	for id := range g.sstables {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]SSTable, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneSSTable(g.sstables[id]))
	}
	return out
}

// AcquireCompaction validates the request and, when the range is free and the
// lease table has room, creates an exclusive lease. Every input must exist at
// the exact requested generation, sit at one common level, be contained in the
// request range, and belong to no overlapping active lease.
func (g *CompactionLeaseGate) AcquireCompaction(req CompactionRequest) (CompactionLease, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	lease, err := g.acquireCompactionLocked(req)
	if err != nil {
		g.stats.AcquireRejected++
		return CompactionLease{}, err
	}
	g.stats.LeasesAcquired++
	return lease, nil
}

func (g *CompactionLeaseGate) acquireCompactionLocked(req CompactionRequest) (CompactionLease, error) {
	if !validKeyRange(req.Range) {
		return CompactionLease{}, ErrInvalidRange
	}
	inputCount := len(req.Inputs)
	if inputCount < 1 || inputCount > g.cfg.MaxInputsPerCompaction {
		return CompactionLease{}, ErrInvalidInputCount
	}
	if req.OutputLevel < 1 || req.OutputLevel > MaxLevel {
		return CompactionLease{}, ErrInvalidLevel
	}

	for _, ref := range req.Inputs {
		if ref.ID == "" || ref.Generation == 0 {
			return CompactionLease{}, ErrInvalidInput
		}
	}
	seen := make(map[string]struct{}, inputCount)
	for _, ref := range req.Inputs {
		if _, ok := seen[ref.ID]; ok {
			return CompactionLease{}, ErrDuplicateInput
		}
		seen[ref.ID] = struct{}{}
	}

	tables := make([]SSTable, inputCount)
	for i, ref := range req.Inputs {
		table, ok := g.sstables[ref.ID]
		if !ok {
			return CompactionLease{}, ErrUnknownSSTable
		}
		if table.Generation != ref.Generation {
			return CompactionLease{}, ErrInputGeneration
		}
		tables[i] = table
	}

	inputLevel := tables[0].Level
	for _, table := range tables[1:] {
		if table.Level != inputLevel {
			return CompactionLease{}, ErrLevelMismatch
		}
	}
	if req.OutputLevel != inputLevel+1 {
		return CompactionLease{}, ErrLevelMismatch
	}
	for _, table := range tables {
		if !rangeContains(req.Range, table.Smallest, table.Largest) {
			return CompactionLease{}, ErrInputNotContained
		}
	}

	if g.hasRangeOverlapLocked(req.Range) {
		return CompactionLease{}, ErrLeaseConflict
	}
	if len(g.leases) >= g.cfg.MaxLeases {
		return CompactionLease{}, ErrLeaseLimit
	}

	refs := make([]SSTableRef, inputCount)
	copy(refs, req.Inputs)
	sort.Slice(refs, func(i, j int) bool { return refs[i].ID < refs[j].ID })

	lease := CompactionLease{
		ID:          g.nextLeaseID,
		Range:       cloneKeyRange(req.Range),
		Inputs:      cloneRefs(refs),
		OutputLevel: req.OutputLevel,
		Epoch:       g.epoch,
		FlushSeq:    g.flushSeq,
	}
	g.nextLeaseID++
	stored := cloneLease(lease)
	g.leases[lease.ID] = stored
	g.insertRangeIndexLocked(leaseRangeEntry{
		id:    lease.ID,
		start: stored.Range.Start,
		end:   stored.Range.End,
	})
	return lease, nil
}

// ValidateLease rechecks a handle against the current epoch, the active lease
// table and the pinned input generations. A changed generation returns
// ErrInputChanged, a removed input returns ErrInputMissing, an epoch or
// release mismatch returns ErrLeaseStale, and a zero or unknown ID returns
// ErrLeaseUnknown.
func (g *CompactionLeaseGate) ValidateLease(lease CompactionLease) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.validateLeaseLocked(lease)
}

func (g *CompactionLeaseGate) validateLeaseLocked(lease CompactionLease) error {
	if lease.ID == 0 {
		return ErrLeaseUnknown
	}
	if lease.Epoch != g.epoch {
		return ErrLeaseStale
	}
	if stored, ok := g.leases[lease.ID]; ok {
		if !sameLease(stored, lease) {
			return ErrLeaseStale
		}
		for _, ref := range stored.Inputs {
			table, ok := g.sstables[ref.ID]
			if !ok {
				return ErrInputMissing
			}
			if table.Generation != ref.Generation {
				return ErrInputChanged
			}
		}
		return nil
	}

	// The lease is not active. Report the most specific reason possible so a
	// caller can distinguish invalidation by generation from deletion and from
	// an ordinary release.
	if len(lease.Inputs) == 0 {
		return ErrLeaseUnknown
	}
	for _, ref := range lease.Inputs {
		table, ok := g.sstables[ref.ID]
		if !ok {
			return ErrInputMissing
		}
		if table.Generation != ref.Generation {
			return ErrInputChanged
		}
	}
	return ErrLeaseStale
}

// ReleaseLease releases one active lease. Releasing a zero or unknown ID is
// rejected.
func (g *CompactionLeaseGate) ReleaseLease(leaseID uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if leaseID == 0 {
		return ErrLeaseUnknown
	}
	if _, ok := g.leases[leaseID]; !ok {
		return ErrLeaseUnknown
	}
	g.removeLeaseLocked(leaseID)
	g.stats.LeasesReleased++
	return nil
}

// Lease returns a copy of one active lease.
func (g *CompactionLeaseGate) Lease(leaseID uint64) (CompactionLease, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	lease, ok := g.leases[leaseID]
	if !ok {
		return CompactionLease{}, false
	}
	return cloneLease(lease), true
}

// Leases returns every active lease sorted by ID.
func (g *CompactionLeaseGate) Leases() []CompactionLease {
	g.mu.Lock()
	defer g.mu.Unlock()

	ids := make([]uint64, 0, len(g.leases))
	for id := range g.leases {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]CompactionLease, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneLease(g.leases[id]))
	}
	return out
}

// LeaseCount returns the number of active leases.
func (g *CompactionLeaseGate) LeaseCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.leases)
}

// CompleteCompaction validates the lease and the outputs, then atomically
// removes the pinned inputs, registers the outputs and releases the lease.
// Any rejection leaves the registry, the lease and the flush watermark
// unchanged. Outputs must be non-empty, sit at the lease output level, lie
// inside the lease range, carry fresh IDs and not overlap each other.
func (g *CompactionLeaseGate) CompleteCompaction(lease CompactionLease, outputs []SSTable) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateLeaseLocked(lease); err != nil {
		return err
	}
	stored, ok := g.leases[lease.ID]
	if !ok {
		return ErrLeaseStale
	}
	if len(outputs) < 1 || len(outputs) > g.cfg.MaxInputsPerCompaction {
		return ErrInvalidOutput
	}

	seen := make(map[string]struct{}, len(outputs))
	for _, output := range outputs {
		if !validSSTable(output) {
			return ErrInvalidOutput
		}
		if output.Level != stored.OutputLevel {
			return ErrInvalidOutput
		}
		if !rangeContains(stored.Range, output.Smallest, output.Largest) {
			return ErrInvalidOutput
		}
		if _, exists := g.sstables[output.ID]; exists {
			return ErrInvalidOutput
		}
		if _, exists := seen[output.ID]; exists {
			return ErrInvalidOutput
		}
		seen[output.ID] = struct{}{}
	}
	for i := 0; i < len(outputs); i++ {
		for j := i + 1; j < len(outputs); j++ {
			if RangeOverlap(KeyRange{Start: outputs[i].Smallest, End: outputs[i].Largest},
				KeyRange{Start: outputs[j].Smallest, End: outputs[j].Largest}) {
				return ErrInvalidOutput
			}
		}
	}

	for _, ref := range stored.Inputs {
		delete(g.sstables, ref.ID)
	}
	for _, output := range outputs {
		g.sstables[output.ID] = cloneSSTable(output)
		g.stats.SSTablesRegistered++
	}
	g.removeLeaseLocked(stored.ID)
	g.stats.CompactionsCompleted++
	return nil
}

// Flush registers one level-zero table produced by a memtable flush. The table
// must not overlap an active compaction lease. The returned value is the
// monotonically increasing flush sequence assigned to this flush.
func (g *CompactionLeaseGate) Flush(table SSTable) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	seq, err := g.flushLocked(table)
	if err != nil {
		g.stats.FlushRejected++
		return 0, err
	}
	return seq, nil
}

func (g *CompactionLeaseGate) flushLocked(table SSTable) (uint64, error) {
	if table.ID == "" || table.Generation == 0 || len(table.Smallest) == 0 ||
		len(table.Largest) == 0 || bytes.Compare(table.Smallest, table.Largest) >= 0 {
		return 0, ErrInvalidSSTable
	}
	if table.Level != 0 {
		return 0, ErrInvalidLevel
	}
	if _, exists := g.sstables[table.ID]; exists {
		return 0, ErrDuplicateSSTable
	}
	if g.hasRangeOverlapLocked(KeyRange{Start: table.Smallest, End: table.Largest}) {
		return 0, ErrFlushConflict
	}
	g.sstables[table.ID] = cloneSSTable(table)
	g.stats.SSTablesRegistered++
	g.flushSeq++
	g.stats.Flushes++
	return g.flushSeq, nil
}

// FlushSequence returns the last assigned flush sequence.
func (g *CompactionLeaseGate) FlushSequence() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.flushSeq
}

const (
	snapshotVersion    uint32 = 1
	snapshotHeaderSize        = 8 + 4 + 8 + sha256.Size
	snapshotChecksumAt        = 20
)

var snapshotMagic = [8]byte{'L', 'S', 'M', 'G', 'A', 'T', '0', '1'}

// Snapshot serializes the configuration fingerprint, epoch, flush sequence,
// registry, active leases and counters behind a magic header, version, length
// and integrity checksum, and increments the snapshot-save counter.
func (g *CompactionLeaseGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.stats.SnapshotSaves++
	stats := g.stats
	stats.ActiveLeases = len(g.leases)
	stats.SSTableCount = len(g.sstables)
	payload := g.encodeSnapshotLocked(stats)
	digest := sha256.Sum256(payload)

	out := make([]byte, snapshotHeaderSize+len(payload))
	copy(out[:8], snapshotMagic[:])
	binary.BigEndian.PutUint32(out[8:12], snapshotVersion)
	binary.BigEndian.PutUint64(out[12:20], uint64(len(payload)))
	copy(out[snapshotChecksumAt:snapshotHeaderSize], digest[:])
	copy(out[snapshotHeaderSize:], payload)
	return out, nil
}

// Restore validates a snapshot in full and then atomically replaces the
// registry, active leases, flush sequence and counters while advancing the
// registry epoch. Every pre-restore lease handle becomes stale. Any failure
// leaves the gate untouched except for the snapshot-failure counter.
func (g *CompactionLeaseGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.restoreLocked(data); err != nil {
		g.stats.SnapshotFailures++
		return err
	}
	g.stats.SnapshotRestores++
	return nil
}

func (g *CompactionLeaseGate) restoreLocked(data []byte) error {
	if len(data) < snapshotHeaderSize {
		return ErrBadSnapshot
	}
	if !bytes.Equal(data[:8], snapshotMagic[:]) {
		return ErrBadSnapshot
	}
	if binary.BigEndian.Uint32(data[8:12]) != snapshotVersion {
		return ErrBadSnapshot
	}
	payloadLen := binary.BigEndian.Uint64(data[12:20])
	if payloadLen != uint64(len(data)-snapshotHeaderSize) {
		return ErrBadSnapshot
	}
	payload := data[snapshotHeaderSize:]
	digest := sha256.Sum256(payload)
	if !bytes.Equal(data[snapshotChecksumAt:snapshotHeaderSize], digest[:]) {
		return ErrSnapshotChecksum
	}

	r := &snapshotReader{data: payload}
	maxLeases := r.u32()
	maxInputs := r.u32()
	if r.err {
		return ErrBadSnapshot
	}
	if int(maxLeases) != g.cfg.MaxLeases || int(maxInputs) != g.cfg.MaxInputsPerCompaction {
		return ErrSnapshotConfig
	}

	snapshotEpoch := r.u64()
	snapshotFlushSeq := r.u64()
	snapshotNextLeaseID := r.u64()

	var counters LeaseStats
	counters.SSTablesRegistered = r.u64()
	counters.SSTablesRemoved = r.u64()
	counters.Flushes = r.u64()
	counters.FlushRejected = r.u64()
	counters.LeasesAcquired = r.u64()
	counters.AcquireRejected = r.u64()
	counters.LeasesReleased = r.u64()
	counters.LeasesInvalidated = r.u64()
	counters.CompactionsCompleted = r.u64()
	counters.SnapshotSaves = r.u64()
	counters.SnapshotRestores = r.u64()
	counters.SnapshotFailures = r.u64()
	snapshotActiveLeases := r.u64()
	snapshotSSTableCount := r.u64()
	if r.err {
		return ErrBadSnapshot
	}

	tableCount := r.u32()
	if r.err {
		return ErrBadSnapshot
	}
	if uint64(tableCount) > uint64(len(r.data)-r.off)/12+1 {
		return ErrBadSnapshot
	}
	tables := make(map[string]SSTable, int(tableCount))
	for i := uint32(0); i < tableCount; i++ {
		if r.err {
			break
		}
		id := string(r.blob())
		generation := r.u64()
		level := r.u32()
		smallest := r.blob()
		largest := r.blob()
		if r.err {
			return ErrBadSnapshot
		}
		table := SSTable{
			ID:         id,
			Generation: generation,
			Level:      int(level),
			Smallest:   smallest,
			Largest:    largest,
		}
		if !validSSTable(table) {
			return ErrBadSnapshot
		}
		if _, duplicate := tables[id]; duplicate {
			return ErrBadSnapshot
		}
		tables[id] = table
	}
	if r.err {
		return ErrBadSnapshot
	}

	leaseCount := r.u32()
	if r.err {
		return ErrBadSnapshot
	}
	if int(leaseCount) > g.cfg.MaxLeases {
		return ErrBadSnapshot
	}
	leases := make(map[uint64]CompactionLease, int(leaseCount))
	for i := uint32(0); i < leaseCount; i++ {
		if r.err {
			break
		}
		id := r.u64()
		start := r.blob()
		end := r.blob()
		inputCount := r.u32()
		if r.err {
			return ErrBadSnapshot
		}
		if inputCount < 1 || int(inputCount) > g.cfg.MaxInputsPerCompaction {
			return ErrBadSnapshot
		}
		refs := make([]SSTableRef, int(inputCount))
		for j := 0; j < len(refs); j++ {
			refs[j].ID = string(r.blob())
			refs[j].Generation = r.u64()
		}
		outputLevel := r.u32()
		leaseEpoch := r.u64()
		leaseFlushSeq := r.u64()
		if r.err {
			return ErrBadSnapshot
		}

		kr := KeyRange{Start: start, End: end}
		if id == 0 || !validKeyRange(kr) {
			return ErrBadSnapshot
		}
		if _, duplicate := leases[id]; duplicate {
			return ErrBadSnapshot
		}
		if outputLevel < 1 || outputLevel > MaxLevel {
			return ErrBadSnapshot
		}
		if leaseEpoch != snapshotEpoch || leaseFlushSeq > snapshotFlushSeq {
			return ErrBadSnapshot
		}

		seen := make(map[string]struct{}, len(refs))
		var inputLevel int
		for k, ref := range refs {
			if ref.ID == "" || ref.Generation == 0 {
				return ErrBadSnapshot
			}
			if _, duplicate := seen[ref.ID]; duplicate {
				return ErrBadSnapshot
			}
			seen[ref.ID] = struct{}{}
			table, ok := tables[ref.ID]
			if !ok || table.Generation != ref.Generation {
				return ErrBadSnapshot
			}
			if k == 0 {
				inputLevel = table.Level
			} else if table.Level != inputLevel {
				return ErrBadSnapshot
			}
			if !rangeContains(kr, table.Smallest, table.Largest) {
				return ErrBadSnapshot
			}
		}
		if int(outputLevel) != inputLevel+1 {
			return ErrBadSnapshot
		}
		sort.Slice(refs, func(i, j int) bool { return refs[i].ID < refs[j].ID })
		leases[id] = CompactionLease{
			ID:          id,
			Range:       cloneKeyRange(kr),
			Inputs:      refs,
			OutputLevel: int(outputLevel),
			Epoch:       leaseEpoch,
			FlushSeq:    leaseFlushSeq,
		}
	}
	if r.err {
		return ErrBadSnapshot
	}
	if r.off != len(r.data) {
		return ErrBadSnapshot
	}
	if uint64(len(tables)) != snapshotSSTableCount || uint64(len(leases)) != snapshotActiveLeases {
		return ErrBadSnapshot
	}
	if snapshotNextLeaseID == 0 {
		return ErrBadSnapshot
	}
	for id := range leases {
		if id >= snapshotNextLeaseID {
			return ErrBadSnapshot
		}
	}

	// Full validation includes the invariant that active leases never overlap.
	intervals := buildRangeIndex(leases)
	for i := 1; i < len(intervals); i++ {
		if bytes.Compare(intervals[i-1].end, intervals[i].start) > 0 {
			return ErrBadSnapshot
		}
	}
	if snapshotEpoch == ^uint64(0) || g.epoch == ^uint64(0) {
		return ErrBadSnapshot
	}
	newEpoch := g.epoch
	if snapshotEpoch > newEpoch {
		newEpoch = snapshotEpoch
	}
	newEpoch++

	restoredLeases := make(map[uint64]CompactionLease, len(leases))
	for id, lease := range leases {
		lease.Epoch = newEpoch
		restoredLeases[id] = lease
	}
	restoredIndex := buildRangeIndex(restoredLeases)

	g.epoch = newEpoch
	g.flushSeq = snapshotFlushSeq
	g.nextLeaseID = snapshotNextLeaseID
	g.sstables = tables
	g.leases = restoredLeases
	g.rangeIndex = restoredIndex
	g.stats = counters
	return nil
}

// Epoch returns the current registry epoch. It starts at zero and advances on
// every successful restore.
func (g *CompactionLeaseGate) Epoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// Stats returns a consistent copy of the gate counters and occupancy.
func (g *CompactionLeaseGate) Stats() LeaseStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := g.stats
	stats.ActiveLeases = len(g.leases)
	stats.SSTableCount = len(g.sstables)
	return stats
}

// RangeOverlap reports whether two valid half-open key ranges intersect.
// Invalid ranges never overlap.
func RangeOverlap(a, b KeyRange) bool {
	if !validKeyRange(a) || !validKeyRange(b) {
		return false
	}
	return bytes.Compare(a.Start, b.End) < 0 && bytes.Compare(b.Start, a.End) < 0
}

func validKeyRange(r KeyRange) bool {
	return len(r.Start) > 0 && len(r.End) > 0 && bytes.Compare(r.Start, r.End) < 0
}

func validSSTable(table SSTable) bool {
	return table.ID != "" &&
		table.Generation != 0 &&
		table.Level >= 0 && table.Level <= MaxLevel &&
		len(table.Smallest) > 0 && len(table.Largest) > 0 &&
		bytes.Compare(table.Smallest, table.Largest) < 0
}

func rangeContains(outer KeyRange, innerStart, innerEnd []byte) bool {
	return bytes.Compare(outer.Start, innerStart) <= 0 && bytes.Compare(innerEnd, outer.End) <= 0
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func cloneKeyRange(r KeyRange) KeyRange {
	return KeyRange{Start: cloneBytes(r.Start), End: cloneBytes(r.End)}
}

func cloneSSTable(table SSTable) SSTable {
	return SSTable{
		ID:         table.ID,
		Generation: table.Generation,
		Level:      table.Level,
		Smallest:   cloneBytes(table.Smallest),
		Largest:    cloneBytes(table.Largest),
	}
}

func cloneRefs(refs []SSTableRef) []SSTableRef {
	if refs == nil {
		return nil
	}
	out := make([]SSTableRef, len(refs))
	copy(out, refs)
	return out
}

func cloneLease(lease CompactionLease) CompactionLease {
	return CompactionLease{
		ID:          lease.ID,
		Range:       cloneKeyRange(lease.Range),
		Inputs:      cloneRefs(lease.Inputs),
		OutputLevel: lease.OutputLevel,
		Epoch:       lease.Epoch,
		FlushSeq:    lease.FlushSeq,
	}
}

func sameLease(a, b CompactionLease) bool {
	if a.ID != b.ID || a.OutputLevel != b.OutputLevel || a.Epoch != b.Epoch || a.FlushSeq != b.FlushSeq {
		return false
	}
	if !bytes.Equal(a.Range.Start, b.Range.Start) || !bytes.Equal(a.Range.End, b.Range.End) {
		return false
	}
	if len(a.Inputs) != len(b.Inputs) {
		return false
	}
	for i := range a.Inputs {
		if a.Inputs[i] != b.Inputs[i] {
			return false
		}
	}
	return true
}

func (g *CompactionLeaseGate) invalidateLeasesForInputLocked(id string) {
	removed := 0
	for leaseID, lease := range g.leases {
		for _, ref := range lease.Inputs {
			if ref.ID == id {
				delete(g.leases, leaseID)
				removed++
				break
			}
		}
	}
	if removed == 0 {
		return
	}
	g.stats.LeasesInvalidated += uint64(removed)
	g.rebuildRangeIndexLocked()
}

func (g *CompactionLeaseGate) removeLeaseLocked(id uint64) {
	delete(g.leases, id)
	for i := range g.rangeIndex {
		if g.rangeIndex[i].id == id {
			g.rangeIndex = append(g.rangeIndex[:i], g.rangeIndex[i+1:]...)
			return
		}
	}
}

func (g *CompactionLeaseGate) rebuildRangeIndexLocked() {
	g.rangeIndex = buildRangeIndex(g.leases)
}

func buildRangeIndex(leases map[uint64]CompactionLease) []leaseRangeEntry {
	index := make([]leaseRangeEntry, 0, len(leases))
	for id, lease := range leases {
		index = append(index, leaseRangeEntry{
			id:    id,
			start: lease.Range.Start,
			end:   lease.Range.End,
		})
	}
	sort.Slice(index, func(i, j int) bool {
		if cmp := bytes.Compare(index[i].start, index[j].start); cmp != 0 {
			return cmp < 0
		}
		if cmp := bytes.Compare(index[i].end, index[j].end); cmp != 0 {
			return cmp < 0
		}
		return index[i].id < index[j].id
	})
	return index
}

func (g *CompactionLeaseGate) insertRangeIndexLocked(entry leaseRangeEntry) {
	position := sort.Search(len(g.rangeIndex), func(i int) bool {
		if cmp := bytes.Compare(g.rangeIndex[i].start, entry.start); cmp != 0 {
			return cmp >= 0
		}
		if cmp := bytes.Compare(g.rangeIndex[i].end, entry.end); cmp != 0 {
			return cmp >= 0
		}
		return g.rangeIndex[i].id >= entry.id
	})
	g.rangeIndex = append(g.rangeIndex, leaseRangeEntry{})
	copy(g.rangeIndex[position+1:], g.rangeIndex[position:])
	g.rangeIndex[position] = entry
}

func (g *CompactionLeaseGate) hasRangeOverlapLocked(r KeyRange) bool {
	position := sort.Search(len(g.rangeIndex), func(i int) bool {
		return bytes.Compare(g.rangeIndex[i].start, r.Start) >= 0
	})
	if position > 0 {
		previous := g.rangeIndex[position-1]
		if bytes.Compare(previous.end, r.Start) > 0 {
			return true
		}
	}
	if position < len(g.rangeIndex) {
		next := g.rangeIndex[position]
		if bytes.Compare(next.start, r.End) < 0 {
			return true
		}
	}
	return false
}

func (g *CompactionLeaseGate) encodeSnapshotLocked(stats LeaseStats) []byte {
	var payload []byte
	payload = appendU32(payload, uint32(g.cfg.MaxLeases))
	payload = appendU32(payload, uint32(g.cfg.MaxInputsPerCompaction))
	payload = appendU64(payload, g.epoch)
	payload = appendU64(payload, g.flushSeq)
	payload = appendU64(payload, g.nextLeaseID)
	payload = appendStats(payload, stats)

	tableIDs := make([]string, 0, len(g.sstables))
	for id := range g.sstables {
		tableIDs = append(tableIDs, id)
	}
	sort.Strings(tableIDs)
	payload = appendU32(payload, uint32(len(tableIDs)))
	for _, id := range tableIDs {
		table := g.sstables[id]
		payload = appendBlob(payload, []byte(table.ID))
		payload = appendU64(payload, table.Generation)
		payload = appendU32(payload, uint32(table.Level))
		payload = appendBlob(payload, table.Smallest)
		payload = appendBlob(payload, table.Largest)
	}

	leaseIDs := make([]uint64, 0, len(g.leases))
	for id := range g.leases {
		leaseIDs = append(leaseIDs, id)
	}
	sort.Slice(leaseIDs, func(i, j int) bool { return leaseIDs[i] < leaseIDs[j] })
	payload = appendU32(payload, uint32(len(leaseIDs)))
	for _, id := range leaseIDs {
		lease := g.leases[id]
		payload = appendU64(payload, lease.ID)
		payload = appendBlob(payload, lease.Range.Start)
		payload = appendBlob(payload, lease.Range.End)
		payload = appendU32(payload, uint32(len(lease.Inputs)))
		for _, ref := range lease.Inputs {
			payload = appendBlob(payload, []byte(ref.ID))
			payload = appendU64(payload, ref.Generation)
		}
		payload = appendU32(payload, uint32(lease.OutputLevel))
		payload = appendU64(payload, lease.Epoch)
		payload = appendU64(payload, lease.FlushSeq)
	}
	return payload
}

func appendStats(dst []byte, stats LeaseStats) []byte {
	dst = appendU64(dst, stats.SSTablesRegistered)
	dst = appendU64(dst, stats.SSTablesRemoved)
	dst = appendU64(dst, stats.Flushes)
	dst = appendU64(dst, stats.FlushRejected)
	dst = appendU64(dst, stats.LeasesAcquired)
	dst = appendU64(dst, stats.AcquireRejected)
	dst = appendU64(dst, stats.LeasesReleased)
	dst = appendU64(dst, stats.LeasesInvalidated)
	dst = appendU64(dst, stats.CompactionsCompleted)
	dst = appendU64(dst, stats.SnapshotSaves)
	dst = appendU64(dst, stats.SnapshotRestores)
	dst = appendU64(dst, stats.SnapshotFailures)
	dst = appendU64(dst, uint64(stats.ActiveLeases))
	dst = appendU64(dst, uint64(stats.SSTableCount))
	return dst
}

func appendU32(dst []byte, value uint32) []byte {
	return binary.BigEndian.AppendUint32(dst, value)
}

func appendU64(dst []byte, value uint64) []byte {
	return binary.BigEndian.AppendUint64(dst, value)
}

func appendBlob(dst []byte, blob []byte) []byte {
	dst = appendU32(dst, uint32(len(blob)))
	return append(dst, blob...)
}

type snapshotReader struct {
	data []byte
	off  int
	err  bool
}

func (r *snapshotReader) u32() uint32 {
	if r.err || len(r.data)-r.off < 4 {
		r.err = true
		return 0
	}
	value := binary.BigEndian.Uint32(r.data[r.off:])
	r.off += 4
	return value
}

func (r *snapshotReader) u64() uint64 {
	if r.err || len(r.data)-r.off < 8 {
		r.err = true
		return 0
	}
	value := binary.BigEndian.Uint64(r.data[r.off:])
	r.off += 8
	return value
}

func (r *snapshotReader) blob() []byte {
	length := r.u32()
	if r.err {
		return nil
	}
	if int64(length) > int64(len(r.data)-r.off) {
		r.err = true
		return nil
	}
	out := make([]byte, int(length))
	copy(out, r.data[r.off:r.off+int(length)])
	r.off += int(length)
	return out
}
