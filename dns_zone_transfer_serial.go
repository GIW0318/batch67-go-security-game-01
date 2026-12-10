package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the slave zone.
var (
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrSerialOrder          = errors.New("serial must move strictly forward")
	ErrSerialGap            = errors.New("incremental transfer leaves a gap")
	ErrFullTransferRequired = errors.New("zone must be resynchronised in full")
	ErrRecordLimit          = errors.New("zone record limit reached")
	ErrRecordBytes          = errors.New("record payload exceeds the limit")
	ErrBatchLimit           = errors.New("batch operation limit reached")
	ErrZoneClosed           = errors.New("zone is closed")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// Record operations carried by one incremental transfer.
const (
	OpAdd    = "add"
	OpDelete = "delete"
)

// States reported by State.
const (
	ZoneOpen   = "open"
	ZoneClosed = "closed"
)

// ZoneConfig bounds one slave zone.
type ZoneConfig struct {
	ZoneName       string
	InitialSerial  uint64 // serial of the empty zone and of every reset
	MaxRecords     int    // user records the zone may hold
	MaxRecordBytes int    // largest value one record may carry
	MaxBatchOps    int    // operations one incremental transfer may carry
	SnapshotBudget int    // records one continuation export may examine
}

// Record is one resource record held by the zone.
type Record struct {
	Name  string
	Type  string
	Value string
}

// RecordOp is one operation of an incremental transfer. A delete removes every
// record of the given name and type.
type RecordOp struct {
	Kind  string
	Name  string
	Type  string
	Value string
}

// ApplyReport is the outcome of one accepted incremental transfer.
type ApplyReport struct {
	FromSerial uint64
	ToSerial   uint64
	Applied    int
	Added      int
	Removed    int
	Generation uint64
}

// FullReport is the outcome of one accepted full transfer.
type FullReport struct {
	Serial     uint64
	Records    int
	Generation uint64
}

// BatchInfo describes the last accepted incremental transfer.
type BatchInfo struct {
	FromSerial uint64
	ToSerial   uint64
	Applied    int
	Records    int
	Generation uint64
}

// DeltaReport is the outcome of one bounded continuation export.
type DeltaReport struct {
	FromSerial uint64
	ToSerial   uint64
	Records    int
	Examined   int
	BudgetLeft int
	Complete   bool
	Generation uint64
}

// ZoneStats counts the activity of one slave zone.
type ZoneStats struct {
	Serial        uint64
	SOASerial     uint64
	Records       int
	Names         int
	Batches       int64
	FullTransfers int64
	Deltas        int64
	Rejected      int64
	Generation    uint64
}

// IntegrityReport reconciles the serial mirror, the record table and the
// rrset index.
type IntegrityReport struct {
	Serial     uint64
	SOASerial  uint64
	Records    int
	RRsets     int
	Names      int
	Pending    int
	Consistent bool
	Generation uint64
}

// rrset is the record set of one name and type.
type rrset struct {
	values []string
}

// pendingBatch is the last accepted incremental transfer.
type pendingBatch struct {
	info BatchInfo
}

const snapshotMagic = "DZTS1\n"

type snapshotState struct {
	Version    int
	Config     ZoneConfig
	State      string
	Serial     uint64
	SOASerial  uint64
	DeltaFrom  uint64
	Generation uint64
	RequireAll bool
	Records    []Record
	Pending    []string
	LastBatch  *BatchInfo
	Stats      ZoneStats
}

func encodeSnapshot(state snapshotState) ([]byte, error) {
	body, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	data := make([]byte, 0, len(snapshotMagic)+sha256.Size+1+len(body))
	data = append(data, snapshotMagic...)
	data = append(data, sum[:]...)
	data = append(data, '\n')
	data = append(data, body...)
	return data, nil
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	var state snapshotState
	if len(data) < len(snapshotMagic)+sha256.Size+1 {
		return state, ErrBadSnapshot
	}
	if !bytes.Equal(data[:len(snapshotMagic)], []byte(snapshotMagic)) {
		return state, ErrBadSnapshot
	}
	sumStart := len(snapshotMagic)
	sumEnd := sumStart + sha256.Size
	if data[sumEnd] != '\n' {
		return state, ErrBadSnapshot
	}
	body := data[sumEnd+1:]
	sum := sha256.Sum256(body)
	if !bytes.Equal(data[sumStart:sumEnd], sum[:]) {
		return state, ErrBadSnapshot
	}
	if err := json.Unmarshal(body, &state); err != nil {
		return state, ErrBadSnapshot
	}
	return state, nil
}

// SlaveZone is a secondary name server zone. It keeps one record table, one
// rrset index, one serial watermark, one SOA serial mirror, one resynchronise
// flag and one export cursor, and every transfer, read and export shares them.
type SlaveZone struct {
	cfg ZoneConfig

	mu          sync.Mutex
	state       string
	serial      uint64
	soaSerial   uint64
	deltaFrom   uint64
	generation  uint64
	records     map[string]map[string]*rrset
	recordCount int
	rrsetCount  int
	nameRecords map[string]int
	dirty       []string
	dirtyHead   int
	pending     map[string]struct{}
	requireAll  bool
	lastBatch   *pendingBatch
	stats       ZoneStats
}

// NewSlaveZone builds an empty, open zone with the given bounds. The zone
// starts at the configured initial serial with no records and no resynchronise
// request.
func NewSlaveZone(cfg ZoneConfig) *SlaveZone {
	return &SlaveZone{
		cfg:         cfg,
		state:       ZoneOpen,
		serial:      cfg.InitialSerial,
		soaSerial:   cfg.InitialSerial,
		deltaFrom:   cfg.InitialSerial,
		generation:  1,
		records:     make(map[string]map[string]*rrset),
		nameRecords: make(map[string]int),
		pending:     make(map[string]struct{}),
		stats:       ZoneStats{Serial: cfg.InitialSerial, SOASerial: cfg.InitialSerial, Generation: 1},
	}
}

func validZoneConfig(cfg ZoneConfig) bool {
	return cfg.ZoneName != "" &&
		cfg.InitialSerial != 0 &&
		cfg.MaxRecords > 0 &&
		cfg.MaxRecordBytes > 0 &&
		cfg.MaxBatchOps > 0 &&
		cfg.SnapshotBudget >= 0
}

func (z *SlaveZone) syncStats() {
	z.stats.Serial = z.serial
	z.stats.SOASerial = z.soaSerial
	z.stats.Records = z.recordCount
	z.stats.Names = len(z.records)
	z.stats.Generation = z.generation
}

func (z *SlaveZone) markName(name string) {
	if _, ok := z.pending[name]; ok {
		return
	}
	z.pending[name] = struct{}{}
	z.dirty = append(z.dirty, name)
}

func (z *SlaveZone) currentNameRecords(name string) int {
	if count, ok := z.nameRecords[name]; ok {
		return count
	}
	count := 0
	for _, set := range z.records[name] {
		count += len(set.values)
	}
	return count
}

func (z *SlaveZone) compactDirty() {
	if z.dirtyHead == 0 {
		return
	}
	if z.dirtyHead == len(z.dirty) {
		z.dirty = nil
		z.dirtyHead = 0
		return
	}
	if z.dirtyHead < 1024 || z.dirtyHead*2 < len(z.dirty) {
		return
	}
	n := copy(z.dirty, z.dirty[z.dirtyHead:])
	oldLen := len(z.dirty)
	for i := n; i < oldLen; i++ {
		z.dirty[i] = ""
	}
	z.dirty = z.dirty[:n]
	z.dirtyHead = 0
}

func insertValue(values []string, value string) ([]string, bool) {
	index := sort.SearchStrings(values, value)
	if index < len(values) && values[index] == value {
		return values, false
	}
	values = append(values, "")
	copy(values[index+1:], values[index:])
	values[index] = value
	return values, true
}

func countTypes(types map[string]*rrset) int {
	count := 0
	for _, set := range types {
		count += len(set.values)
	}
	return count
}

func countStringTypes(types map[string][]string) int {
	count := 0
	for _, values := range types {
		count += len(values)
	}
	return count
}

func cloneTypes(types map[string]*rrset) map[string][]string {
	clone := make(map[string][]string, len(types))
	for recordType, set := range types {
		clone[recordType] = append([]string(nil), set.values...)
	}
	return clone
}

// Config returns the bounds the zone was built with.
func (z *SlaveZone) Config() ZoneConfig {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.cfg
}

// State reports whether the zone is open or closed.
func (z *SlaveZone) State() string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.state
}

// ZoneName reports the zone apex name.
func (z *SlaveZone) ZoneName() string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.cfg.ZoneName
}

// Serial reports the serial the zone has accepted up to.
func (z *SlaveZone) Serial() uint64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.serial
}

// SOASerial reports the serial carried by the zone start of authority record.
// It must always equal the accepted serial.
func (z *SlaveZone) SOASerial() uint64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.soaSerial
}

// Generation reports the zone generation. It advances on every accepted
// transfer, on every reset and on every accepted configuration.
func (z *SlaveZone) Generation() uint64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.generation
}

// RequireFullTransfer reports whether the zone is waiting for a full
// resynchronisation. A gap latches the flag; only an accepted full transfer
// clears it.
func (z *SlaveZone) RequireFullTransfer() bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.requireAll
}

// BatchCount reports how many incremental transfers were accepted.
func (z *SlaveZone) BatchCount() int64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.stats.Batches
}

// PendingChanges reports how many names are waiting for a continuation
// export.
func (z *SlaveZone) PendingChanges() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.pending)
}

// RecordCount reports how many user records the zone holds.
func (z *SlaveZone) RecordCount() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.recordCount
}

// RRSetCount reports how many name and type pairs the zone holds.
func (z *SlaveZone) RRSetCount() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.rrsetCount
}

// Stats returns the counters of the zone.
func (z *SlaveZone) Stats() ZoneStats {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.stats
}

// Configure replaces the bounds and the initial serial used by a later reset.
// The current serial and the current records are not touched, every bound must
// be positive and the zone name must not be empty. A successful configuration
// advances the generation.
func (z *SlaveZone) Configure(cfg ZoneConfig) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.state == ZoneClosed {
		return ErrZoneClosed
	}
	if !validZoneConfig(cfg) {
		return ErrInvalidArgument
	}
	z.cfg = cfg
	z.generation++
	z.syncStats()
	return nil
}

// Apply applies one incremental transfer. The batch may only start at the
// accepted serial and must end strictly above it; a batch that starts above
// the accepted serial is a gap and latches the full transfer request, a batch
// that starts below the accepted serial is stale and is rejected on its own.
// While a full transfer is required every incremental transfer is rejected.
// Operations are validated as a whole before any record changes. An accepted
// transfer advances the serial, rewrites the SOA mirror, advances the
// generation and marks the touched names for the next continuation export.
func (z *SlaveZone) Apply(fromSerial, toSerial uint64, ops []RecordOp) (ApplyReport, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.state == ZoneClosed {
		z.stats.Rejected++
		return ApplyReport{}, ErrZoneClosed
	}
	if z.requireAll {
		z.stats.Rejected++
		return ApplyReport{}, ErrFullTransferRequired
	}
	if fromSerial < z.serial {
		z.stats.Rejected++
		return ApplyReport{}, ErrSerialOrder
	}
	if fromSerial > z.serial {
		z.requireAll = true
		z.stats.Rejected++
		return ApplyReport{}, ErrSerialGap
	}
	if toSerial <= z.serial {
		z.stats.Rejected++
		return ApplyReport{}, ErrSerialOrder
	}
	if len(ops) == 0 {
		z.stats.Rejected++
		return ApplyReport{}, ErrInvalidArgument
	}
	if len(ops) > z.cfg.MaxBatchOps {
		z.stats.Rejected++
		return ApplyReport{}, ErrBatchLimit
	}
	for _, op := range ops {
		if op.Kind != OpAdd && op.Kind != OpDelete {
			z.stats.Rejected++
			return ApplyReport{}, ErrInvalidArgument
		}
		if op.Name == "" || op.Type == "" {
			z.stats.Rejected++
			return ApplyReport{}, ErrInvalidArgument
		}
		if op.Kind == OpAdd {
			if op.Value == "" {
				z.stats.Rejected++
				return ApplyReport{}, ErrInvalidArgument
			}
			if len(op.Value) > z.cfg.MaxRecordBytes {
				z.stats.Rejected++
				return ApplyReport{}, ErrRecordBytes
			}
		}
	}

	work := make(map[string]map[string][]string, len(ops))
	touched := make(map[string]struct{}, len(ops))
	added := 0
	removed := 0
	for _, op := range ops {
		touched[op.Name] = struct{}{}
		types, ok := work[op.Name]
		if !ok {
			types = cloneTypes(z.records[op.Name])
			work[op.Name] = types
		}
		switch op.Kind {
		case OpAdd:
			values, inserted := insertValue(types[op.Type], op.Value)
			types[op.Type] = values
			if inserted {
				added++
			}
		case OpDelete:
			if values, ok := types[op.Type]; ok {
				removed += len(values)
				delete(types, op.Type)
			}
		}
	}

	finalRecords := z.recordCount
	for name, types := range work {
		finalRecords += countStringTypes(types) - countTypes(z.records[name])
	}
	if finalRecords > z.cfg.MaxRecords {
		z.stats.Rejected++
		return ApplyReport{}, ErrRecordLimit
	}

	rrsetDelta := 0
	for name, types := range work {
		oldTypes := z.records[name]
		nameRecords := 0
		fresh := make(map[string]*rrset, len(types))
		for recordType, values := range types {
			if len(values) == 0 {
				continue
			}
			fresh[recordType] = &rrset{values: values}
			nameRecords += len(values)
		}
		if len(fresh) == 0 {
			delete(z.records, name)
			delete(z.nameRecords, name)
		} else {
			z.records[name] = fresh
			z.nameRecords[name] = nameRecords
		}
		rrsetDelta += len(fresh) - len(oldTypes)
	}
	z.recordCount = finalRecords
	z.rrsetCount += rrsetDelta
	z.serial = toSerial
	z.soaSerial = toSerial
	z.generation++
	z.stats.Batches++
	for name := range touched {
		z.markName(name)
	}
	info := BatchInfo{
		FromSerial: fromSerial,
		ToSerial:   toSerial,
		Applied:    len(ops),
		Records:    z.recordCount,
		Generation: z.generation,
	}
	z.lastBatch = &pendingBatch{info: info}
	z.syncStats()
	return ApplyReport{
		FromSerial: fromSerial,
		ToSerial:   toSerial,
		Applied:    len(ops),
		Added:      added,
		Removed:    removed,
		Generation: z.generation,
	}, nil
}

// ApplyFull replaces the whole zone from one full transfer. The serial must be
// strictly above the accepted serial. Every record is validated before
// anything changes. An accepted full transfer replaces the record table and
// the rrset index, advances the serial, rewrites the SOA mirror, clears the
// full transfer request, advances the generation and marks every name for the
// next continuation export.
func (z *SlaveZone) ApplyFull(serial uint64, records []Record) (FullReport, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.state == ZoneClosed {
		z.stats.Rejected++
		return FullReport{}, ErrZoneClosed
	}
	if serial <= z.serial {
		z.stats.Rejected++
		return FullReport{}, ErrSerialOrder
	}

	newRecords := make(map[string]map[string]*rrset)
	for _, record := range records {
		if record.Name == "" || record.Type == "" || record.Value == "" {
			z.stats.Rejected++
			return FullReport{}, ErrInvalidArgument
		}
		if len(record.Value) > z.cfg.MaxRecordBytes {
			z.stats.Rejected++
			return FullReport{}, ErrRecordBytes
		}
		types, ok := newRecords[record.Name]
		if !ok {
			types = make(map[string]*rrset)
			newRecords[record.Name] = types
		}
		set, ok := types[record.Type]
		if !ok {
			set = &rrset{}
			types[record.Type] = set
		}
		set.values = append(set.values, record.Value)
	}

	newNameRecords := make(map[string]int, len(newRecords))
	newRecordCount := 0
	newRRSetCount := 0
	for name, types := range newRecords {
		nameRecords := 0
		for _, set := range types {
			sort.Strings(set.values)
			unique := set.values[:0]
			for _, value := range set.values {
				if len(unique) == 0 || unique[len(unique)-1] != value {
					unique = append(unique, value)
				}
			}
			if len(unique) == 0 {
				continue
			}
			set.values = unique
			nameRecords += len(unique)
			newRecordCount += len(unique)
			newRRSetCount++
		}
		if nameRecords == 0 {
			delete(newNameRecords, name)
			delete(newRecords, name)
		} else {
			newNameRecords[name] = nameRecords
		}
	}
	if newRecordCount > z.cfg.MaxRecords {
		z.stats.Rejected++
		return FullReport{}, ErrRecordLimit
	}

	for name := range z.records {
		z.markName(name)
	}
	for name := range newRecords {
		z.markName(name)
	}
	z.records = newRecords
	z.nameRecords = newNameRecords
	z.recordCount = newRecordCount
	z.rrsetCount = newRRSetCount
	z.serial = serial
	z.soaSerial = serial
	z.generation++
	z.requireAll = false
	z.stats.FullTransfers++
	z.syncStats()
	return FullReport{
		Serial:     serial,
		Records:    newRecordCount,
		Generation: z.generation,
	}, nil
}

// Lookup reports every record of one name, ordered by type and value.
func (z *SlaveZone) Lookup(name string) ([]Record, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	types, ok := z.records[name]
	if !ok || len(types) == 0 {
		return nil, false
	}
	names := make([]string, 0, len(types))
	for recordType := range types {
		names = append(names, recordType)
	}
	sort.Strings(names)
	records := make([]Record, 0, countTypes(types))
	for _, recordType := range names {
		for _, value := range types[recordType].values {
			records = append(records, Record{Name: name, Type: recordType, Value: value})
		}
	}
	return records, true
}

// RRSet reports the records of one name and type, ordered by value.
func (z *SlaveZone) RRSet(name, recordType string) ([]Record, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	types, ok := z.records[name]
	if !ok {
		return nil, false
	}
	set, ok := types[recordType]
	if !ok || set == nil || len(set.values) == 0 {
		return nil, false
	}
	records := make([]Record, len(set.values))
	for index, value := range set.values {
		records[index] = Record{Name: name, Type: recordType, Value: value}
	}
	return records, true
}

// Exists reports whether one name holds at least one record.
func (z *SlaveZone) Exists(name string) bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.records[name]) != 0
}

// Names reports every name holding at least one record, in ascending order.
func (z *SlaveZone) Names() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	names := make([]string, 0, len(z.records))
	for name := range z.records {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// LastBatch reports the last accepted incremental transfer.
func (z *SlaveZone) LastBatch() (BatchInfo, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.lastBatch == nil {
		return BatchInfo{}, false
	}
	return z.lastBatch.info, true
}

// SnapshotDelta exports at most SnapshotBudget names from the set of names
// changed since the previous export and reports how many names it examined,
// how many records those names hold, how much of the budget was left and
// whether the set is drained. A continuation export never changes the zone
// serial or the zone generation.
func (z *SlaveZone) SnapshotDelta() (DeltaReport, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	fromSerial := z.deltaFrom
	toSerial := z.serial
	budget := z.cfg.SnapshotBudget
	if budget < 0 {
		budget = 0
	}
	examined := 0
	records := 0
	for examined < budget && z.dirtyHead < len(z.dirty) {
		name := z.dirty[z.dirtyHead]
		z.dirtyHead++
		if _, ok := z.pending[name]; !ok {
			continue
		}
		delete(z.pending, name)
		examined++
		records += z.currentNameRecords(name)
	}
	complete := len(z.pending) == 0
	if complete {
		z.deltaFrom = z.serial
		z.dirty = nil
		z.dirtyHead = 0
	} else {
		z.compactDirty()
	}
	z.stats.Deltas++
	return DeltaReport{
		FromSerial: fromSerial,
		ToSerial:   toSerial,
		Records:    records,
		Examined:   examined,
		BudgetLeft: budget - examined,
		Complete:   complete,
		Generation: z.generation,
	}, nil
}

// Integrity reconciles the accepted serial, the SOA mirror, the record table
// and the rrset index.
func (z *SlaveZone) Integrity() (IntegrityReport, error) {
	z.mu.Lock()
	defer z.mu.Unlock()

	actualRecords := 0
	actualRRsets := 0
	actualNames := 0
	consistent := true
	for name, types := range z.records {
		if name == "" {
			consistent = false
		}
		if len(types) == 0 {
			consistent = false
			continue
		}
		actualNames++
		for recordType, set := range types {
			if recordType == "" || set == nil || len(set.values) == 0 {
				consistent = false
				continue
			}
			actualRRsets++
			for index, value := range set.values {
				if value == "" {
					consistent = false
				}
				if index != 0 && set.values[index-1] >= value {
					consistent = false
				}
			}
			actualRecords += len(set.values)
		}
	}
	if z.recordCount != actualRecords ||
		z.rrsetCount != actualRRsets ||
		z.serial != z.soaSerial ||
		z.deltaFrom > z.serial {
		consistent = false
	}
	if len(z.nameRecords) != actualNames {
		consistent = false
	}
	for name, types := range z.records {
		if len(types) == 0 {
			continue
		}
		if z.nameRecords[name] != countTypes(types) {
			consistent = false
		}
	}
	for name := range z.nameRecords {
		if _, ok := z.records[name]; !ok {
			consistent = false
		}
	}

	if z.dirtyHead < 0 || z.dirtyHead > len(z.dirty) {
		consistent = false
	}
	seenPending := make(map[string]struct{}, len(z.pending))
	if z.dirtyHead >= 0 && z.dirtyHead <= len(z.dirty) {
		for index := z.dirtyHead; index < len(z.dirty); index++ {
			name := z.dirty[index]
			if _, ok := z.pending[name]; !ok {
				continue
			}
			if _, duplicate := seenPending[name]; duplicate {
				consistent = false
			}
			seenPending[name] = struct{}{}
		}
	}
	if len(seenPending) != len(z.pending) {
		consistent = false
	}
	for name := range z.pending {
		if name == "" {
			consistent = false
		}
		if _, ok := seenPending[name]; !ok {
			consistent = false
		}
	}

	if z.stats.Serial != z.serial ||
		z.stats.SOASerial != z.soaSerial ||
		z.stats.Records != actualRecords ||
		z.stats.Names != actualNames ||
		z.stats.Generation != z.generation ||
		z.stats.Batches < 0 ||
		z.stats.FullTransfers < 0 ||
		z.stats.Deltas < 0 ||
		z.stats.Rejected < 0 {
		consistent = false
	}

	return IntegrityReport{
		Serial:     z.serial,
		SOASerial:  z.soaSerial,
		Records:    actualRecords,
		RRsets:     actualRRsets,
		Names:      actualNames,
		Pending:    len(z.pending),
		Consistent: consistent,
		Generation: z.generation,
	}, nil
}

// Reset empties the zone, returns the serial to the configured initial serial,
// clears the resynchronise request and advances the generation.
func (z *SlaveZone) Reset() error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.state == ZoneClosed {
		return ErrZoneClosed
	}
	z.records = make(map[string]map[string]*rrset)
	z.nameRecords = make(map[string]int)
	z.recordCount = 0
	z.rrsetCount = 0
	z.serial = z.cfg.InitialSerial
	z.soaSerial = z.cfg.InitialSerial
	z.deltaFrom = z.cfg.InitialSerial
	z.generation++
	z.requireAll = false
	z.pending = make(map[string]struct{})
	z.dirty = nil
	z.dirtyHead = 0
	z.lastBatch = nil
	z.syncStats()
	return nil
}

// Close marks the zone closed. Closing twice is rejected.
func (z *SlaveZone) Close() error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.state == ZoneClosed {
		return ErrZoneClosed
	}
	z.state = ZoneClosed
	return nil
}

// Snapshot exports the whole zone state as opaque bytes.
func (z *SlaveZone) Snapshot() ([]byte, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.syncStats()

	state := snapshotState{
		Version:    1,
		Config:     z.cfg,
		State:      z.state,
		Serial:     z.serial,
		SOASerial:  z.soaSerial,
		DeltaFrom:  z.deltaFrom,
		Generation: z.generation,
		RequireAll: z.requireAll,
		Stats:      z.stats,
	}

	names := make([]string, 0, len(z.records))
	for name := range z.records {
		names = append(names, name)
	}
	sort.Strings(names)
	state.Records = make([]Record, 0, z.recordCount)
	for _, name := range names {
		types := z.records[name]
		typeNames := make([]string, 0, len(types))
		for recordType := range types {
			typeNames = append(typeNames, recordType)
		}
		sort.Strings(typeNames)
		for _, recordType := range typeNames {
			for _, value := range types[recordType].values {
				state.Records = append(state.Records, Record{Name: name, Type: recordType, Value: value})
			}
		}
	}

	seenPending := make(map[string]struct{}, len(z.pending))
	state.Pending = make([]string, 0, len(z.pending))
	for index := z.dirtyHead; index < len(z.dirty); index++ {
		name := z.dirty[index]
		if _, ok := z.pending[name]; !ok {
			continue
		}
		if _, duplicate := seenPending[name]; duplicate {
			continue
		}
		seenPending[name] = struct{}{}
		state.Pending = append(state.Pending, name)
	}
	if len(seenPending) != len(z.pending) {
		extra := make([]string, 0, len(z.pending)-len(seenPending))
		for name := range z.pending {
			if _, ok := seenPending[name]; !ok {
				extra = append(extra, name)
			}
		}
		sort.Strings(extra)
		state.Pending = append(state.Pending, extra...)
	}

	if z.lastBatch != nil {
		info := z.lastBatch.info
		state.LastBatch = &info
	}
	return encodeSnapshot(state)
}

// Restore replaces the whole zone state with one snapshot atomically. A
// snapshot whose serial is below the accepted serial of a live zone is
// rejected with ErrSerialOrder, because a restore may never roll the accepted
// sequence backwards. A malformed payload is rejected and leaves the current
// state untouched.
func (z *SlaveZone) Restore(data []byte) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.state == ZoneClosed {
		return ErrZoneClosed
	}
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	if state.Version != 1 ||
		!validZoneConfig(state.Config) ||
		(state.State != ZoneOpen && state.State != ZoneClosed) ||
		state.Serial == 0 ||
		state.SOASerial != state.Serial ||
		state.Generation == 0 ||
		state.DeltaFrom > state.Serial {
		return ErrBadSnapshot
	}

	records := make(map[string]map[string]*rrset)
	for _, record := range state.Records {
		if record.Name == "" || record.Type == "" || record.Value == "" {
			return ErrBadSnapshot
		}
		types, ok := records[record.Name]
		if !ok {
			types = make(map[string]*rrset)
			records[record.Name] = types
		}
		set, ok := types[record.Type]
		if !ok {
			set = &rrset{}
			types[record.Type] = set
		}
		set.values = append(set.values, record.Value)
	}
	nameRecords := make(map[string]int, len(records))
	recordCount := 0
	rrsetCount := 0
	for name, types := range records {
		nameCount := 0
		for _, set := range types {
			sort.Strings(set.values)
			for index := 1; index < len(set.values); index++ {
				if set.values[index-1] == set.values[index] {
					return ErrBadSnapshot
				}
			}
			nameCount += len(set.values)
			recordCount += len(set.values)
			rrsetCount++
		}
		if nameCount == 0 {
			delete(records, name)
		} else {
			nameRecords[name] = nameCount
		}
	}
	if state.Stats.Serial != state.Serial ||
		state.Stats.SOASerial != state.SOASerial ||
		state.Stats.Records != recordCount ||
		state.Stats.Names != len(records) ||
		state.Stats.Generation != state.Generation ||
		state.Stats.Batches < 0 ||
		state.Stats.FullTransfers < 0 ||
		state.Stats.Deltas < 0 ||
		state.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	if state.LastBatch != nil {
		info := *state.LastBatch
		if info.FromSerial >= info.ToSerial ||
			info.Applied <= 0 ||
			info.Records < 0 ||
			info.Generation == 0 ||
			info.Generation > state.Generation ||
			info.ToSerial > state.Serial {
			return ErrBadSnapshot
		}
	}

	pending := make(map[string]struct{}, len(state.Pending))
	for _, name := range state.Pending {
		if name == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := pending[name]; duplicate {
			return ErrBadSnapshot
		}
		pending[name] = struct{}{}
	}
	if state.Serial < z.serial {
		return ErrSerialOrder
	}

	z.cfg = state.Config
	z.state = state.State
	z.serial = state.Serial
	z.soaSerial = state.SOASerial
	z.deltaFrom = state.DeltaFrom
	z.generation = state.Generation
	z.requireAll = state.RequireAll
	z.records = records
	z.nameRecords = nameRecords
	z.recordCount = recordCount
	z.rrsetCount = rrsetCount
	z.pending = pending
	z.dirty = append([]string(nil), state.Pending...)
	z.dirtyHead = 0
	if state.LastBatch == nil {
		z.lastBatch = nil
	} else {
		z.lastBatch = &pendingBatch{info: *state.LastBatch}
	}
	z.stats = state.Stats
	z.syncStats()
	return nil
}
