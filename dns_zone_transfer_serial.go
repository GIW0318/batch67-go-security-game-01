package task

import (
	"errors"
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

// SlaveZone is a secondary name server zone. It keeps one record table, one
// rrset index, one serial watermark, one SOA serial mirror, one resynchronise
// flag and one export cursor, and every transfer, read and export shares them.
type SlaveZone struct {
	cfg ZoneConfig

	mu         sync.Mutex
	state      string
	serial     uint64
	soaSerial  uint64
	deltaFrom  uint64
	generation uint64
	records    map[string]map[string]*rrset
	dirty      []string
	pending    map[string]struct{}
	requireAll bool
	lastBatch  *pendingBatch
	stats      ZoneStats
}

// NewSlaveZone builds an empty, open zone with the given bounds. The zone
// starts at the configured initial serial with no records and no resynchronise
// request.
func NewSlaveZone(cfg ZoneConfig) *SlaveZone {
	return &SlaveZone{
		cfg:        cfg,
		state:      ZoneOpen,
		serial:     cfg.InitialSerial,
		soaSerial:  cfg.InitialSerial,
		deltaFrom:  cfg.InitialSerial,
		generation: 1,
		records:    make(map[string]map[string]*rrset),
		pending:    make(map[string]struct{}),
		stats:      ZoneStats{Serial: cfg.InitialSerial, SOASerial: cfg.InitialSerial, Generation: 1},
	}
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
	return 0
}

// RRSetCount reports how many name and type pairs the zone holds.
func (z *SlaveZone) RRSetCount() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return 0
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
	return ErrNotImplemented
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
	return ApplyReport{}, ErrNotImplemented
}

// ApplyFull replaces the whole zone from one full transfer. The serial must be
// strictly above the accepted serial. Every record is validated before
// anything changes. An accepted full transfer replaces the record table and
// the rrset index, advances the serial, rewrites the SOA mirror, clears the
// full transfer request, advances the generation and marks every name for the
// next continuation export.
func (z *SlaveZone) ApplyFull(serial uint64, records []Record) (FullReport, error) {
	return FullReport{}, ErrNotImplemented
}

// Lookup reports every record of one name, ordered by type and value.
func (z *SlaveZone) Lookup(name string) ([]Record, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	return nil, false
}

// RRSet reports the records of one name and type, ordered by value.
func (z *SlaveZone) RRSet(name, recordType string) ([]Record, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	return nil, false
}

// Exists reports whether one name holds at least one record.
func (z *SlaveZone) Exists(name string) bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	return false
}

// Names reports every name holding at least one record, in ascending order.
func (z *SlaveZone) Names() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return nil
}

// LastBatch reports the last accepted incremental transfer.
func (z *SlaveZone) LastBatch() (BatchInfo, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	return BatchInfo{}, false
}

// SnapshotDelta exports at most SnapshotBudget names from the set of names
// changed since the previous export and reports how many names it examined,
// how many records those names hold, how much of the budget was left and
// whether the set is drained. A continuation export never changes the zone
// serial or the zone generation.
func (z *SlaveZone) SnapshotDelta() (DeltaReport, error) {
	return DeltaReport{}, ErrNotImplemented
}

// Integrity reconciles the accepted serial, the SOA mirror, the record table
// and the rrset index.
func (z *SlaveZone) Integrity() (IntegrityReport, error) {
	return IntegrityReport{}, ErrNotImplemented
}

// Reset empties the zone, returns the serial to the configured initial serial,
// clears the resynchronise request and advances the generation.
func (z *SlaveZone) Reset() error {
	return ErrNotImplemented
}

// Close marks the zone closed. Closing twice is rejected.
func (z *SlaveZone) Close() error {
	return ErrNotImplemented
}

// Snapshot exports the whole zone state as opaque bytes.
func (z *SlaveZone) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole zone state with one snapshot atomically. A
// snapshot whose serial is below the accepted serial of a live zone is
// rejected with ErrSerialOrder, because a restore may never roll the accepted
// sequence backwards. A malformed payload is rejected and leaves the current
// state untouched.
func (z *SlaveZone) Restore(data []byte) error {
	return ErrNotImplemented
}
