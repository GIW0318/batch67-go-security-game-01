package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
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
	tombstoned map[string]bool
	dirty      []*dirtyRef
	dirtySlots map[string]*dirtyRef
	dirtyHead  int
	stats      CatalogStats
}

// dirtyRef coalesces all changes to one name between seal passes. A zero
// generation represents a drop whose entry no longer exists.
type dirtyRef struct {
	name       string
	generation uint64
}

const (
	snapshotMagic  = "CGR1"
	snapshotFormat = "catalog-generation-rebuild"
	maxSealEntries = 32
)

type snapshotPayload struct {
	Format     string               `json:"format"`
	Config     CatalogConfig        `json:"config"`
	State      string               `json:"state"`
	Generation uint64               `json:"generation"`
	Sealed     uint64               `json:"sealed"`
	Floors     map[string]uint64    `json:"floors"`
	Tombstoned []string             `json:"tombstoned"`
	Tables     []snapshotTable      `json:"tables"`
	Dirty      []snapshotDirtyEntry `json:"dirty"`
	Stats      CatalogStats         `json:"stats"`
}

type snapshotTable struct {
	Name       string        `json:"name"`
	Generation uint64        `json:"generation"`
	Rows       []snapshotRow `json:"rows"`
}

type snapshotRow struct {
	Key      string `json:"key"`
	Value    []byte `json:"value"`
	Revision uint64 `json:"revision"`
}

type snapshotDirtyEntry struct {
	Name       string `json:"name"`
	Generation uint64 `json:"generation"`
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
		tombstoned: make(map[string]bool),
		dirtySlots: make(map[string]*dirtyRef),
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
	return len(c.names)
}

// Tombstones reports how many dropped names the directory remembers.
func (c *CatalogDirectory) Tombstones() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.tombstoned)
}

// Names reports the live table names in ascending order.
func (c *CatalogDirectory) Names() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := make([]string, 0, len(c.names))
	for name := range c.names {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Tables reports every live table in ascending name order.
func (c *CatalogDirectory) Tables() []TableInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	tables := make([]TableInfo, 0, len(c.names))
	for _, entry := range c.names {
		tables = append(tables, entry.info)
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i].Name < tables[j].Name })
	return tables
}

// Stats returns the counters of the directory.
func (c *CatalogDirectory) Stats() CatalogStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Tables = len(c.names)
	stats.Tombstones = len(c.tombstoned)
	stats.Generation = c.generation
	return stats
}

func (c *CatalogDirectory) reject(err error) error {
	c.stats.Rejected++
	c.stats.Generation = c.generation
	return err
}

func (c *CatalogDirectory) advanceGeneration() {
	c.generation++
	c.stats.Generation = c.generation
}

func (c *CatalogDirectory) syncTotals() {
	c.stats.Tables = len(c.names)
	c.stats.Tombstones = len(c.tombstoned)
	c.stats.Generation = c.generation
}

func (c *CatalogDirectory) markDirty(entry *tableEntry, name string) {
	entry.dirty = true
	if slot, ok := c.dirtySlots[name]; ok {
		slot.generation = entry.info.Generation
		return
	}
	slot := &dirtyRef{name: name, generation: entry.info.Generation}
	c.dirtySlots[name] = slot
	c.dirty = append(c.dirty, slot)
}

func (c *CatalogDirectory) invalidateDirtyForDrop(name string) {
	if slot, ok := c.dirtySlots[name]; ok {
		slot.generation = 0
		return
	}
	slot := &dirtyRef{name: name}
	c.dirtySlots[name] = slot
	c.dirty = append(c.dirty, slot)
}

func (c *CatalogDirectory) consumeDirty(limit int) int {
	examined := 0
	for examined < limit && c.dirtyHead < len(c.dirty) {
		slot := c.dirty[c.dirtyHead]
		c.dirtyHead++
		examined++

		if c.dirtySlots[slot.name] == slot {
			delete(c.dirtySlots, slot.name)
		}
		if slot.generation == 0 {
			continue
		}
		if entry, ok := c.names[slot.name]; ok && entry.info.Generation == slot.generation {
			entry.dirty = false
		}
	}
	c.compactDirty()
	return examined
}

func (c *CatalogDirectory) compactDirty() {
	if c.dirtyHead == len(c.dirty) {
		c.dirty = nil
		c.dirtyHead = 0
		return
	}
	if c.dirtyHead >= 64 && c.dirtyHead*2 >= len(c.dirty) {
		tail := c.dirty[c.dirtyHead:]
		next := make([]*dirtyRef, len(tail))
		copy(next, tail)
		c.dirty = next
		c.dirtyHead = 0
	}
}

func (c *CatalogDirectory) resolve(handle TableHandle) (*tableEntry, error) {
	if c.state != CatalogOpen {
		return nil, ErrCatalogClosed
	}
	if entry, ok := c.names[handle.Name]; ok {
		if entry.info.Generation != handle.Generation {
			return nil, ErrHandleStale
		}
		return entry, nil
	}
	if floor, ok := c.floors[handle.Name]; ok && handle.Generation <= floor {
		return nil, ErrHandleStale
	}
	return nil, ErrTableMissing
}

func cloneRow(record RowRecord) RowRecord {
	record.Value = bytes.Clone(record.Value)
	return record
}

func validConfig(cfg CatalogConfig) bool {
	return cfg.MaxTables > 0 &&
		cfg.MaxRowsPerTable > 0 &&
		cfg.MaxRowBytes > 0 &&
		cfg.SealBudget > 0
}

// Configure replaces the bounds without touching tables, rows or generations.
// Every bound must be positive, the row limit may not be smaller than the
// largest live table and the row size limit may not be smaller than the
// largest stored value. A successful configuration advances the generation.
func (c *CatalogDirectory) Configure(cfg CatalogConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != CatalogOpen {
		return c.reject(ErrCatalogClosed)
	}
	if !validConfig(cfg) || cfg.MaxTables < len(c.names) {
		return c.reject(ErrInvalidArgument)
	}
	for _, entry := range c.names {
		if len(entry.rows) > cfg.MaxRowsPerTable {
			return c.reject(ErrInvalidArgument)
		}
		for _, row := range entry.rows {
			if len(row.record.Value) > cfg.MaxRowBytes {
				return c.reject(ErrInvalidArgument)
			}
		}
	}

	c.cfg = cfg
	c.advanceGeneration()
	return nil
}

// CreateTable creates one table. The name must not be empty, must not already
// be live and the directory must hold fewer than MaxTables live tables. A name
// that was dropped before is created on a generation strictly above every
// generation the name has used, so an older handle never becomes live again.
// A successful create advances the directory generation.
func (c *CatalogDirectory) CreateTable(name string) (TableHandle, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != CatalogOpen {
		return TableHandle{}, c.reject(ErrCatalogClosed)
	}
	if name == "" {
		return TableHandle{}, c.reject(ErrInvalidArgument)
	}
	if _, ok := c.names[name]; ok {
		return TableHandle{}, c.reject(ErrTableExists)
	}
	if len(c.names) >= c.cfg.MaxTables {
		return TableHandle{}, c.reject(ErrTableLimit)
	}

	floor := c.floors[name]
	if floor == ^uint64(0) {
		return TableHandle{}, c.reject(ErrInvalidArgument)
	}
	generation := floor + 1
	c.floors[name] = generation
	entry := &tableEntry{
		info: TableInfo{Name: name, Generation: generation},
		rows: make(map[string]*rowEntry),
	}
	c.names[name] = entry
	delete(c.tombstoned, name)
	c.markDirty(entry, name)
	c.advanceGeneration()
	c.stats.Creates++
	c.syncTotals()
	return TableHandle{Name: name, Generation: generation}, nil
}

// DropTable drops one live table and every row it holds. The report carries
// the dropped generation, the number of rows that were released and the
// directory generation after the drop. The name stays tombstoned so the next
// table of that name starts on a higher generation. Dropping a name that is
// not live is rejected.
func (c *CatalogDirectory) DropTable(name string) (DropReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != CatalogOpen {
		return DropReport{}, c.reject(ErrCatalogClosed)
	}
	if name == "" {
		return DropReport{}, c.reject(ErrInvalidArgument)
	}
	entry, ok := c.names[name]
	if !ok {
		return DropReport{}, c.reject(ErrTableMissing)
	}

	generation := entry.info.Generation
	rows := len(entry.rows)
	delete(c.names, name)
	entry.rows = nil
	if floor := c.floors[name]; generation > floor {
		c.floors[name] = generation
	}
	c.tombstoned[name] = true
	c.invalidateDirtyForDrop(name)
	c.advanceGeneration()
	c.stats.Drops++
	c.stats.Rows -= rows
	c.syncTotals()

	return DropReport{
		Name:       name,
		Generation: generation,
		Rows:       rows,
		Tombstoned: true,
		Directory:  c.generation,
	}, nil
}

// Handle reports the live handle of one table.
func (c *CatalogDirectory) Handle(name string) (TableHandle, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.names[name]
	if !ok {
		return TableHandle{}, false
	}
	return TableHandle{Name: name, Generation: entry.info.Generation}, true
}

// Table reports the visible state of one live table.
func (c *CatalogDirectory) Table(name string) (TableInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.names[name]
	if !ok {
		return TableInfo{}, false
	}
	return entry.info, true
}

// Put stores one row through a live handle. The handle generation must match
// the live generation of the named table, otherwise the write is rejected with
// ErrHandleStale. The key must not be empty, the value must not be empty and
// must stay within the row size limit, a new key needs free row space and an
// overwrite keeps the row footprint. An accepted write advances the row
// revision and marks the table for the next seal pass.
func (c *CatalogDirectory) Put(handle TableHandle, key string, value []byte) (RowRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, err := c.resolve(handle)
	if err != nil {
		return RowRecord{}, c.reject(err)
	}
	if key == "" || len(value) == 0 {
		return RowRecord{}, c.reject(ErrInvalidArgument)
	}
	if len(value) > c.cfg.MaxRowBytes {
		return RowRecord{}, c.reject(ErrRowBytes)
	}

	existing, exists := entry.rows[key]
	if !exists && len(entry.rows) >= c.cfg.MaxRowsPerTable {
		return RowRecord{}, c.reject(ErrRowLimit)
	}

	storedValue := bytes.Clone(value)
	revision := uint64(1)
	if exists {
		revision = existing.record.Revision + 1
		entry.info.Bytes += len(storedValue) - len(existing.record.Value)
	} else {
		entry.info.Rows++
		entry.info.Bytes += len(storedValue)
		c.stats.Rows++
	}

	record := RowRecord{
		Table:      handle.Name,
		Generation: entry.info.Generation,
		Key:        key,
		Value:      storedValue,
		Revision:   revision,
	}
	entry.rows[key] = &rowEntry{record: record}
	c.markDirty(entry, handle.Name)
	c.stats.Puts++
	c.stats.Generation = c.generation
	return cloneRow(record), nil
}

// Get reports one row through a live handle. A stale handle is rejected with
// ErrHandleStale.
func (c *CatalogDirectory) Get(handle TableHandle, key string) (RowRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != CatalogOpen {
		return RowRecord{}, false
	}
	entry, ok := c.names[handle.Name]
	if !ok || entry.info.Generation != handle.Generation {
		return RowRecord{}, false
	}
	row, ok := entry.rows[key]
	if !ok {
		return RowRecord{}, false
	}
	return cloneRow(row.record), true
}

// Delete removes one row through a live handle. A stale handle is rejected and
// a key that is not stored is rejected with ErrRowMissing. An accepted delete
// marks the table for the next seal pass.
func (c *CatalogDirectory) Delete(handle TableHandle, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, err := c.resolve(handle)
	if err != nil {
		return c.reject(err)
	}
	if key == "" {
		return c.reject(ErrInvalidArgument)
	}
	row, ok := entry.rows[key]
	if !ok {
		return c.reject(ErrRowMissing)
	}

	delete(entry.rows, key)
	entry.info.Rows--
	entry.info.Bytes -= len(row.record.Value)
	c.stats.Rows--
	c.markDirty(entry, handle.Name)
	c.stats.Deletes++
	c.stats.Generation = c.generation
	return nil
}

// RowCount reports how many rows the live table of one name holds.
func (c *CatalogDirectory) RowCount(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.names[name]
	if !ok {
		return 0
	}
	return len(entry.rows)
}

// Rows reports every row of one live handle in ascending key order. A stale
// handle is rejected.
func (c *CatalogDirectory) Rows(handle TableHandle) ([]RowRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, err := c.resolve(handle)
	if err != nil {
		return nil, c.reject(err)
	}
	rows := make([]RowRecord, 0, len(entry.rows))
	for _, row := range entry.rows {
		rows = append(rows, cloneRow(row.record))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows, nil
}

// Keys reports the row keys of one live handle in ascending order. A stale
// handle is rejected.
func (c *CatalogDirectory) Keys(handle TableHandle) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, err := c.resolve(handle)
	if err != nil {
		return nil, c.reject(err)
	}
	keys := make([]string, 0, len(entry.rows))
	for key := range entry.rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

// Seal publishes a checkpoint of the directory. It examines at most SealBudget
// entries from the set of tables changed since the previous seal, publishes
// the live table and row totals, keeps the tombstone count and reports how
// much of the budget was left. A pass that examines at least one entry
// advances the directory generation and the sealed generation; a pass that
// examines nothing leaves both unchanged.
func (c *CatalogDirectory) Seal() (SealReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != CatalogOpen {
		return SealReport{}, c.reject(ErrCatalogClosed)
	}
	if c.cfg.SealBudget <= 0 {
		return SealReport{}, c.reject(ErrSealState)
	}

	budget := c.cfg.SealBudget
	if budget > maxSealEntries {
		budget = maxSealEntries
	}
	examined := c.consumeDirty(budget)
	if examined > 0 {
		c.advanceGeneration()
		c.sealed = c.generation
	}
	c.stats.Seals++
	c.syncTotals()

	return SealReport{
		Sealed:     c.sealed,
		Tables:     len(c.names),
		Rows:       c.stats.Rows,
		Tombstones: len(c.tombstoned),
		Examined:   examined,
		BudgetLeft: c.cfg.SealBudget - examined,
	}, nil
}

// Integrity reconciles the name index, the live tables and the row counters.
func (c *CatalogDirectory) Integrity() (IntegrityReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := IntegrityReport{Generation: c.generation}
	consistent := validConfig(c.cfg) && len(c.names) <= c.cfg.MaxTables

	for name, entry := range c.names {
		if name == "" || entry.info.Name != name || entry.info.Generation == 0 {
			consistent = false
		}
		if floor := c.floors[name]; floor < entry.info.Generation {
			consistent = false
		}
		if c.tombstoned[name] {
			consistent = false
		}

		tableRows := 0
		tableBytes := 0
		for key, row := range entry.rows {
			if row == nil || row.record.Key != key || row.record.Table != name ||
				row.record.Generation != entry.info.Generation || row.record.Revision == 0 {
				report.Orphans++
				consistent = false
				continue
			}
			if key == "" || len(row.record.Value) == 0 || len(row.record.Value) > c.cfg.MaxRowBytes {
				consistent = false
			}
			tableRows++
			tableBytes += len(row.record.Value)
		}
		if tableRows != entry.info.Rows || tableBytes != entry.info.Bytes {
			consistent = false
		}
		if tableRows > c.cfg.MaxRowsPerTable {
			consistent = false
		}
		report.Rows += tableRows
	}

	for name := range c.tombstoned {
		if name == "" {
			consistent = false
		}
		if _, live := c.names[name]; live {
			consistent = false
		}
		if floor := c.floors[name]; floor == 0 {
			consistent = false
		}
	}

	if c.stats.Tables != len(c.names) ||
		c.stats.Rows != report.Rows ||
		c.stats.Tombstones != len(c.tombstoned) ||
		c.stats.Generation != c.generation ||
		len(c.names) > c.cfg.MaxTables {
		consistent = false
	}

	report.Tables = len(c.names)
	report.Tombstones = len(c.tombstoned)
	report.Consistent = consistent
	return report, nil
}

// Reset drops every table, row, tombstone and counter and returns the
// directory to an empty state. The generation advances.
func (c *CatalogDirectory) Reset() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != CatalogOpen {
		return c.reject(ErrCatalogClosed)
	}

	c.names = make(map[string]*tableEntry)
	c.tombstoned = make(map[string]bool)
	c.dirty = nil
	c.dirtySlots = make(map[string]*dirtyRef)
	c.dirtyHead = 0
	c.advanceGeneration()
	c.stats = CatalogStats{Generation: c.generation}
	return nil
}

// Close marks the directory closed. Closing twice is rejected.
func (c *CatalogDirectory) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state == CatalogClosed {
		return c.reject(ErrCatalogClosed)
	}
	c.state = CatalogClosed
	c.stats.Generation = c.generation
	return nil
}

// Snapshot exports the whole directory state as opaque bytes.
func (c *CatalogDirectory) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	payload := snapshotPayload{
		Format:     snapshotFormat,
		Config:     c.cfg,
		State:      c.state,
		Generation: c.generation,
		Sealed:     c.sealed,
		Floors:     make(map[string]uint64, len(c.floors)),
		Stats:      c.stats,
	}
	for name, floor := range c.floors {
		payload.Floors[name] = floor
	}
	for name := range c.tombstoned {
		payload.Tombstoned = append(payload.Tombstoned, name)
	}
	sort.Strings(payload.Tombstoned)

	names := make([]string, 0, len(c.names))
	for name := range c.names {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := c.names[name]
		table := snapshotTable{Name: name, Generation: entry.info.Generation}
		keys := make([]string, 0, len(entry.rows))
		for key := range entry.rows {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			row := entry.rows[key]
			table.Rows = append(table.Rows, snapshotRow{
				Key:      key,
				Value:    bytes.Clone(row.record.Value),
				Revision: row.record.Revision,
			})
		}
		payload.Tables = append(payload.Tables, table)
	}
	for index := c.dirtyHead; index < len(c.dirty); index++ {
		slot := c.dirty[index]
		payload.Dirty = append(payload.Dirty, snapshotDirtyEntry{Name: slot.name, Generation: slot.generation})
	}
	payload.Stats.Tables = len(c.names)
	payload.Stats.Rows = c.stats.Rows
	payload.Stats.Tombstones = len(c.tombstoned)
	payload.Stats.Generation = c.generation

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	checksum := sha256.Sum256(encoded)
	data := snapshotMagic + "\n" + hex.EncodeToString(checksum[:]) + "\n" + string(encoded)
	return []byte(data), nil
}

// Restore replaces the whole directory state with one snapshot atomically. The
// restored generations must not fall below the generations the snapshot was
// taken at, including the generations of names that were dropped before the
// snapshot. A malformed payload is rejected and leaves the current state
// untouched.
func (c *CatalogDirectory) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state != CatalogOpen {
		return c.reject(ErrCatalogClosed)
	}

	floors := make(map[string]uint64, len(payload.Floors)+len(c.floors))
	for name, floor := range payload.Floors {
		floors[name] = floor
	}
	for name, floor := range c.floors {
		if floor > floors[name] {
			floors[name] = floor
		}
	}

	names := make(map[string]*tableEntry, len(payload.Tables))
	remap := make(map[string]uint64, len(payload.Tables))
	totalRows := 0
	for _, table := range payload.Tables {
		currentFloor := c.floors[table.Name]
		if entry, ok := c.names[table.Name]; ok && entry.info.Generation > currentFloor {
			currentFloor = entry.info.Generation
		}
		sameCurrentGeneration := false
		if entry, ok := c.names[table.Name]; ok && entry.info.Generation == table.Generation {
			sameCurrentGeneration = true
		}

		generation := table.Generation
		if generation <= currentFloor && !sameCurrentGeneration {
			if currentFloor == ^uint64(0) {
				return ErrBadSnapshot
			}
			generation = currentFloor + 1
		}
		remap[table.Name] = generation
		if floor := floors[table.Name]; generation > floor {
			floors[table.Name] = generation
		}

		entry := &tableEntry{
			info: TableInfo{Name: table.Name, Generation: generation},
			rows: make(map[string]*rowEntry, len(table.Rows)),
		}
		for _, row := range table.Rows {
			value := bytes.Clone(row.Value)
			record := RowRecord{
				Table:      table.Name,
				Generation: generation,
				Key:        row.Key,
				Value:      value,
				Revision:   row.Revision,
			}
			entry.rows[row.Key] = &rowEntry{record: record}
			entry.info.Rows++
			entry.info.Bytes += len(value)
			totalRows++
		}
		names[table.Name] = entry
	}

	tombstoned := make(map[string]bool)
	for _, name := range payload.Tombstoned {
		tombstoned[name] = true
	}
	for name := range names {
		delete(tombstoned, name)
	}

	slots := make(map[string]*dirtyRef, len(payload.Dirty))
	dirty := make([]*dirtyRef, 0, len(payload.Dirty))
	for _, item := range payload.Dirty {
		generation := item.Generation
		if generation != 0 {
			mapped, ok := remap[item.Name]
			if !ok {
				continue
			}
			entry := names[item.Name]
			if entry == nil {
				continue
			}
			generation = mapped
			entry.dirty = true
		} else if _, live := names[item.Name]; live {
			continue
		}
		slot := &dirtyRef{name: item.Name, generation: generation}
		slots[item.Name] = slot
		dirty = append(dirty, slot)
	}

	generation := c.generation
	if payload.Generation > generation {
		generation = payload.Generation
	}
	sealed := c.sealed
	if payload.Sealed > sealed {
		sealed = payload.Sealed
	}
	if sealed > generation {
		sealed = generation
	}

	stats := payload.Stats
	stats.Tables = len(names)
	stats.Rows = totalRows
	stats.Tombstones = len(tombstoned)
	stats.Generation = generation

	c.cfg = payload.Config
	c.state = payload.State
	c.generation = generation
	c.sealed = sealed
	c.names = names
	c.floors = floors
	c.tombstoned = tombstoned
	c.dirty = dirty
	c.dirtySlots = slots
	c.dirtyHead = 0
	c.stats = stats
	return nil
}

func decodeSnapshot(data []byte) (*snapshotPayload, error) {
	parts := strings.SplitN(string(data), "\n", 3)
	if len(parts) != 3 || parts[0] != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	checksum, err := hex.DecodeString(parts[1])
	if err != nil || len(checksum) != sha256.Size {
		return nil, ErrBadSnapshot
	}
	expected := sha256.Sum256([]byte(parts[2]))
	if !bytes.Equal(checksum, expected[:]) {
		return nil, ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal([]byte(parts[2]), &payload); err != nil {
		return nil, ErrBadSnapshot
	}
	if err := validateSnapshot(&payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

func validateSnapshot(payload *snapshotPayload) error {
	if payload == nil || payload.Format != snapshotFormat {
		return ErrBadSnapshot
	}
	if payload.State != CatalogOpen && payload.State != CatalogClosed {
		return ErrBadSnapshot
	}
	if !validConfig(payload.Config) || payload.Generation == 0 || payload.Sealed > payload.Generation {
		return ErrBadSnapshot
	}
	if payload.Stats.Generation != payload.Generation ||
		payload.Stats.Tables < 0 || payload.Stats.Rows < 0 || payload.Stats.Tombstones < 0 ||
		payload.Stats.Creates < 0 || payload.Stats.Drops < 0 || payload.Stats.Puts < 0 ||
		payload.Stats.Deletes < 0 || payload.Stats.Seals < 0 || payload.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}

	for name, floor := range payload.Floors {
		if name == "" || floor == 0 {
			return ErrBadSnapshot
		}
	}

	tombstoned := make(map[string]bool, len(payload.Tombstoned))
	for _, name := range payload.Tombstoned {
		if name == "" || tombstoned[name] || payload.Floors[name] == 0 {
			return ErrBadSnapshot
		}
		tombstoned[name] = true
	}

	if len(payload.Tables) > payload.Config.MaxTables {
		return ErrBadSnapshot
	}
	live := make(map[string]uint64, len(payload.Tables))
	rows := 0
	for _, table := range payload.Tables {
		if table.Name == "" || table.Generation == 0 || live[table.Name] != 0 ||
			payload.Floors[table.Name] < table.Generation || tombstoned[table.Name] {
			return ErrBadSnapshot
		}
		live[table.Name] = table.Generation
		if len(table.Rows) > payload.Config.MaxRowsPerTable {
			return ErrBadSnapshot
		}
		keys := make(map[string]bool, len(table.Rows))
		for _, row := range table.Rows {
			if row.Key == "" || keys[row.Key] || len(row.Value) == 0 ||
				len(row.Value) > payload.Config.MaxRowBytes || row.Revision == 0 {
				return ErrBadSnapshot
			}
			keys[row.Key] = true
			rows++
		}
	}

	if payload.Stats.Tables != len(payload.Tables) ||
		payload.Stats.Rows != rows ||
		payload.Stats.Tombstones != len(tombstoned) {
		return ErrBadSnapshot
	}

	seenDirty := make(map[string]bool, len(payload.Dirty))
	for _, item := range payload.Dirty {
		if item.Name == "" || seenDirty[item.Name] {
			return ErrBadSnapshot
		}
		seenDirty[item.Name] = true
		if item.Generation == 0 {
			if live[item.Name] != 0 {
				return ErrBadSnapshot
			}
			continue
		}
		if live[item.Name] == 0 || payload.Floors[item.Name] < item.Generation ||
			live[item.Name] != item.Generation {
			return ErrBadSnapshot
		}
	}
	return nil
}
