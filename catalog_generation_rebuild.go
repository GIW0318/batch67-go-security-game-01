package task

import (
	"errors"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the catalog directory.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTableExists     = errors.New("table already exists")
	ErrTableMissing    = errors.New("table is not in the directory")
	ErrHandleStale     = errors.New("handle generation is no longer live")
	ErrRowMissing      = errors.New("row is not in the table")
	ErrRowLimit        = errors.New("table row limit reached")
	ErrRowBytes        = errors.New("row payload exceeds the limit")
	ErrTableLimit      = errors.New("catalog table limit reached")
	ErrCatalogClosed   = errors.New("catalog is closed")
	ErrSealState       = errors.New("catalog cannot be sealed in its current state")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// States reported by State.
const (
	CatalogOpen   = "open"
	CatalogClosed = "closed"
)

// CatalogConfig bounds one catalog directory.
type CatalogConfig struct {
	MaxTables       int // live tables the directory may hold
	MaxRowsPerTable int // rows one table may hold
	MaxRowBytes     int // largest value one row may carry
	SealBudget      int // directory entries one seal pass may examine
}

// TableHandle identifies one generation of one table.
type TableHandle struct {
	Name       string
	Generation uint64
}

// TableInfo is the visible state of one live table.
type TableInfo struct {
	Name       string
	Generation uint64
	Rows       int
	Bytes      int
}

// RowRecord is one stored row.
type RowRecord struct {
	Table      string
	Generation uint64
	Key        string
	Value      []byte
	Revision   uint64
}

// DropReport is the outcome of one accepted table drop.
type DropReport struct {
	Name       string
	Generation uint64
	Rows       int
	Tombstoned bool
	Directory  uint64
}

// SealReport is the outcome of one bounded seal pass.
type SealReport struct {
	Sealed     uint64
	Tables     int
	Rows       int
	Tombstones int
	Examined   int
	BudgetLeft int
}

// CatalogStats counts the activity of one directory.
type CatalogStats struct {
	Tables     int
	Rows       int
	Tombstones int
	Creates    int64
	Drops      int64
	Puts       int64
	Deletes    int64
	Seals      int64
	Rejected   int64
	Generation uint64
}

// IntegrityReport reconciles the name index, the live tables and the row
// counters.
type IntegrityReport struct {
	Tables     int
	Rows       int
	Tombstones int
	Orphans    int
	Consistent bool
	Generation uint64
}

// tableEntry is one live table plus its rows.
type tableEntry struct {
	info  TableInfo
	rows  map[string]*rowEntry
	dirty bool
}

// rowEntry is one stored row plus its revision.
type rowEntry struct {
	record RowRecord
}

// CatalogDirectory is a metadata directory of tables and rows. One name index,
// one table map, one per-name generation floor, one dirty set and one
// directory generation are shared by every operation.
type CatalogDirectory struct {
	cfg CatalogConfig

	mu         sync.Mutex
	state      string
	generation uint64
	sealed     uint64
	names      map[string]*tableEntry
	floors     map[string]uint64
	dirty      []string
	stats      CatalogStats
}

// NewCatalogDirectory builds an empty, open directory with the given bounds.
// The directory starts at generation 1 with nothing sealed.
func NewCatalogDirectory(cfg CatalogConfig) *CatalogDirectory {
	return &CatalogDirectory{
		cfg:        cfg,
		state:      CatalogOpen,
		generation: 1,
		names:      make(map[string]*tableEntry),
		floors:     make(map[string]uint64),
		stats:      CatalogStats{Generation: 1},
	}
}

// Config returns the bounds the directory was built with.
func (c *CatalogDirectory) Config() CatalogConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// State reports whether the directory is open or closed.
func (c *CatalogDirectory) State() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Generation reports the current directory generation.
func (c *CatalogDirectory) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// SealedGeneration reports the generation the last seal pass published.
func (c *CatalogDirectory) SealedGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sealed
}

// TableCount reports how many live tables the directory holds.
func (c *CatalogDirectory) TableCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return 0
}

// Tombstones reports how many dropped names the directory remembers.
func (c *CatalogDirectory) Tombstones() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return 0
}

// Names reports the live table names in ascending order.
func (c *CatalogDirectory) Names() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nil
}

// Tables reports every live table in ascending name order.
func (c *CatalogDirectory) Tables() []TableInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nil
}

// Stats returns the counters of the directory.
func (c *CatalogDirectory) Stats() CatalogStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Configure replaces the bounds without touching tables, rows or generations.
// Every bound must be positive, the row limit may not be smaller than the
// largest live table and the row size limit may not be smaller than the
// largest stored value. A successful configuration advances the generation.
func (c *CatalogDirectory) Configure(cfg CatalogConfig) error {
	return ErrNotImplemented
}

// CreateTable creates one table. The name must not be empty, must not already
// be live and the directory must hold fewer than MaxTables live tables. A name
// that was dropped before is created on a generation strictly above every
// generation the name has used, so an older handle never becomes live again.
// A successful create advances the directory generation.
func (c *CatalogDirectory) CreateTable(name string) (TableHandle, error) {
	return TableHandle{}, ErrNotImplemented
}

// DropTable drops one live table and every row it holds. The report carries
// the dropped generation, the number of rows that were released and the
// directory generation after the drop. The name stays tombstoned so the next
// table of that name starts on a higher generation. Dropping a name that is
// not live is rejected.
func (c *CatalogDirectory) DropTable(name string) (DropReport, error) {
	return DropReport{}, ErrNotImplemented
}

// Handle reports the live handle of one table.
func (c *CatalogDirectory) Handle(name string) (TableHandle, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return TableHandle{}, false
}

// Table reports the visible state of one live table.
func (c *CatalogDirectory) Table(name string) (TableInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return TableInfo{}, false
}

// Put stores one row through a live handle. The handle generation must match
// the live generation of the named table, otherwise the write is rejected with
// ErrHandleStale. The key must not be empty, the value must not be empty and
// must stay within the row size limit, a new key needs free row space and an
// overwrite keeps the row footprint. An accepted write advances the row
// revision and marks the table for the next seal pass.
func (c *CatalogDirectory) Put(handle TableHandle, key string, value []byte) (RowRecord, error) {
	return RowRecord{}, ErrNotImplemented
}

// Get reports one row through a live handle. A stale handle is rejected with
// ErrHandleStale.
func (c *CatalogDirectory) Get(handle TableHandle, key string) (RowRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return RowRecord{}, false
}

// Delete removes one row through a live handle. A stale handle is rejected and
// a key that is not stored is rejected with ErrRowMissing. An accepted delete
// marks the table for the next seal pass.
func (c *CatalogDirectory) Delete(handle TableHandle, key string) error {
	return ErrNotImplemented
}

// RowCount reports how many rows the live table of one name holds.
func (c *CatalogDirectory) RowCount(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return 0
}

// Rows reports every row of one live handle in ascending key order. A stale
// handle is rejected.
func (c *CatalogDirectory) Rows(handle TableHandle) ([]RowRecord, error) {
	return nil, ErrNotImplemented
}

// Keys reports the row keys of one live handle in ascending order. A stale
// handle is rejected.
func (c *CatalogDirectory) Keys(handle TableHandle) ([]string, error) {
	return nil, ErrNotImplemented
}

// Seal publishes a checkpoint of the directory. It examines at most SealBudget
// entries from the set of tables changed since the previous seal, publishes
// the live table and row totals, keeps the tombstone count and reports how
// much of the budget was left. A pass that examines at least one entry
// advances the directory generation and the sealed generation; a pass that
// examines nothing leaves both unchanged.
func (c *CatalogDirectory) Seal() (SealReport, error) {
	return SealReport{}, ErrNotImplemented
}

// Integrity reconciles the name index, the live tables and the row counters.
func (c *CatalogDirectory) Integrity() (IntegrityReport, error) {
	return IntegrityReport{}, ErrNotImplemented
}

// Reset drops every table, row, tombstone and counter and returns the
// directory to an empty state. The generation advances.
func (c *CatalogDirectory) Reset() error {
	return ErrNotImplemented
}

// Close marks the directory closed. Closing twice is rejected.
func (c *CatalogDirectory) Close() error {
	return ErrNotImplemented
}

// Snapshot exports the whole directory state as opaque bytes.
func (c *CatalogDirectory) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole directory state with one snapshot atomically. The
// restored generations must not fall below the generations the snapshot was
// taken at, including the generations of names that were dropped before the
// snapshot. A malformed payload is rejected and leaves the current state
// untouched.
func (c *CatalogDirectory) Restore(data []byte) error {
	return ErrNotImplemented
}
