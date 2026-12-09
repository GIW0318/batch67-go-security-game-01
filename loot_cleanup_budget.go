package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// errNotImplemented is retained for compatibility with the original stub.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the loot cleanup book.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTableMissing    = errors.New("loot table not found")
	ErrTableExists     = errors.New("loot table already registered")
	ErrTableLimit      = errors.New("loot table limit reached")
	ErrTableBusy       = errors.New("loot table still has staged drops")
	ErrSlotUnknown     = errors.New("loot slot not found")
	ErrSlotLimit       = errors.New("loot slot limit reached")
	ErrDropMissing     = errors.New("staged drop not found")
	ErrDropLimit       = errors.New("staged drop limit reached")
	ErrDropClosed      = errors.New("staged drop already closed")
	ErrCycleBackwards  = errors.New("cycle does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Staged drop states. Staged is the only live state; the other three are
// terminal and are kept until a compaction pass drops them.
const (
	DropStaged    = "staged"
	DropClaimed   = "claimed"
	DropReleased  = "released"
	DropReclaimed = "reclaimed"
)

const (
	maxSweepCandidates = 32
	snapshotMagic      = "gsb/batch67-go-game-loot-cleanup-budget"
	snapshotVersion    = 1
)

// LootCleanupConfig bounds one cleanup book.
type LootCleanupConfig struct {
	MaxTables        int
	MaxStagedDrops   int
	MaxSlotsPerTable int
	CleanupBudget    int
	DefaultShelfLife int
}

// LootSlot is one configured item slot of a loot table.
type LootSlot struct {
	ItemID string
	Weight int
}

// LootTableSpec is the registration input of one loot table.
type LootTableSpec struct {
	TableID string
	Slots   []LootSlot
}

// LootTableView reports the configured and live counts of one table.
type LootTableView struct {
	TableID    string
	SlotCount  int // configured item slots
	ShelfLife  int // cycles applied to drops staged later
	Staged     int // live staged drops
	Ended      int // terminal entries not yet compacted
	Generation uint64
}

// StagedDrop is one staged drop handle. Revision is the book revision
// produced by the write; every accepted table registration and every
// accepted drop transition advances it.
type StagedDrop struct {
	DropID   string
	TableID  string
	ItemID   string
	Quantity int64
	StagedAt uint64
	Deadline uint64
	State    string
	Revision uint64
}

// CleanupReport is the outcome of one bounded cleanup pass.
type CleanupReport struct {
	Cycle      uint64
	Examined   int // candidates inspected in this pass
	Reclaimed  int // expired drops moved to the terminal state
	Retained   int // inspected drops that stayed live
	BudgetLeft int // candidates the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one table compaction pass.
type CompactionReport struct {
	TableID    string
	Examined   int // table entries inspected in this pass
	Reclaimed  int // terminal entries dropped from the index
	Retained   int // live entries kept in the index
	Generation uint64
}

// LootCleanupStats counts the activity of one cleanup book.
type LootCleanupStats struct {
	Tables      int
	Staged      int
	StagedTotal int64
	Claimed     int64
	Released    int64
	Reclaimed   int64
	CleanupRuns int // number of Sweep and SweepTable calls
	Compactions int // number of Compact calls
	Examined    int // candidates inspected by the last cleanup pass
	Rejected    int64
	Generation  uint64
}

// lootTable is one registered table and its live staging counters. The
// intrusive list preserves acceptance order for compaction and the heap
// keeps only live drops ordered by deadline for bounded cleanup.
type lootTable struct {
	spec      LootTableSpec
	slotIndex map[string]int
	shelfLife int
	maxSlots  int
	staged    int
	ended     int
	head      *stagedDrop
	tail      *stagedDrop
	heap      []*stagedDrop
}

// stagedDrop is one staged drop plus the bookkeeping that keeps terminal
// entries out of the live indexes.
type stagedDrop struct {
	drop           StagedDrop
	closed         bool
	seq            uint64
	table          *lootTable
	heapIndex      int
	tableHeapIndex int
	prev           *stagedDrop
	next           *stagedDrop
}

// LootCleanupBook arbitrates loot tables, staged drops and the bounded
// cleanup and compaction passes that keep the staging area small.
type LootCleanupBook struct {
	cfg LootCleanupConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	cycle      uint64
	nextDrop   uint64
	liveStaged int
	tables     map[string]*lootTable
	drops      map[string]*stagedDrop
	heap       []*stagedDrop
	stats      LootCleanupStats
}

// NewLootCleanupBook builds a usable, empty cleanup book with the given
// bounds. The book starts at generation 1 and revision 0.
func NewLootCleanupBook(cfg LootCleanupConfig) *LootCleanupBook {
	cfg = normalizeConfig(cfg)
	return &LootCleanupBook{
		cfg:        cfg,
		generation: 1,
		tables:     make(map[string]*lootTable),
		drops:      make(map[string]*stagedDrop),
		stats:      LootCleanupStats{Generation: 1},
	}
}

func normalizeConfig(cfg LootCleanupConfig) LootCleanupConfig {
	if cfg.MaxTables <= 0 {
		cfg.MaxTables = 8
	}
	if cfg.MaxStagedDrops <= 0 {
		cfg.MaxStagedDrops = 1024
	}
	if cfg.MaxSlotsPerTable <= 0 {
		cfg.MaxSlotsPerTable = 16
	}
	if cfg.CleanupBudget <= 0 {
		cfg.CleanupBudget = maxSweepCandidates
	}
	if cfg.DefaultShelfLife <= 0 {
		cfg.DefaultShelfLife = 1
	}
	return cfg
}

func validConfig(cfg LootCleanupConfig) bool {
	return cfg.MaxTables > 0 && cfg.MaxStagedDrops > 0 && cfg.MaxSlotsPerTable > 0 &&
		cfg.CleanupBudget > 0 && cfg.DefaultShelfLife > 0
}

// Config returns the bounds the book was built with.
func (b *LootCleanupBook) Config() LootCleanupConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds without touching the live tables or staged
// drops.
func (b *LootCleanupBook) Configure(cfg LootCleanupConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validConfig(cfg) {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	b.cfg = cfg
	return nil
}

// Cycle reports the current cleanup cycle.
func (b *LootCleanupBook) Cycle() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cycle
}

// AdvanceTo moves the book to a cycle that is not earlier than the current
// one.
func (b *LootCleanupBook) AdvanceTo(cycle uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cycle < b.cycle {
		b.stats.Rejected++
		return ErrCycleBackwards
	}
	b.cycle = cycle
	return nil
}

// RegisterTable adds one loot table. Identifiers and item slots must be
// unique inside the table, every weight must be positive, and an accepted
// registration advances the book revision.
func (b *LootCleanupBook) RegisterTable(spec LootTableSpec) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.registerTableLocked(spec)
}

func (b *LootCleanupBook) registerTableLocked(spec LootTableSpec) error {
	clean, err := validateSpec(spec, b.cfg.MaxSlotsPerTable)
	if err != nil {
		b.stats.Rejected++
		return err
	}
	if _, exists := b.tables[clean.TableID]; exists {
		b.stats.Rejected++
		return ErrTableExists
	}
	if len(b.tables) >= b.cfg.MaxTables {
		b.stats.Rejected++
		return ErrTableLimit
	}
	b.addTableLocked(clean)
	b.revision++
	return nil
}

func validateSpec(spec LootTableSpec, maxSlots int) (LootTableSpec, error) {
	if strings.TrimSpace(spec.TableID) == "" || len(spec.Slots) == 0 {
		return LootTableSpec{}, ErrInvalidArgument
	}
	if len(spec.Slots) > maxSlots {
		return LootTableSpec{}, ErrSlotLimit
	}
	clean := LootTableSpec{TableID: spec.TableID, Slots: make([]LootSlot, len(spec.Slots))}
	seen := make(map[string]struct{}, len(spec.Slots))
	for i, slot := range spec.Slots {
		if strings.TrimSpace(slot.ItemID) == "" || slot.Weight <= 0 {
			return LootTableSpec{}, ErrInvalidArgument
		}
		if _, duplicated := seen[slot.ItemID]; duplicated {
			return LootTableSpec{}, ErrInvalidArgument
		}
		seen[slot.ItemID] = struct{}{}
		clean.Slots[i] = slot
	}
	return clean, nil
}

func validateSnapshotSpec(spec LootTableSpec) (LootTableSpec, error) {
	if strings.TrimSpace(spec.TableID) == "" || len(spec.Slots) == 0 {
		return LootTableSpec{}, ErrInvalidArgument
	}
	clean := LootTableSpec{TableID: spec.TableID, Slots: make([]LootSlot, len(spec.Slots))}
	seen := make(map[string]struct{}, len(spec.Slots))
	for i, slot := range spec.Slots {
		if strings.TrimSpace(slot.ItemID) == "" || slot.Weight <= 0 {
			return LootTableSpec{}, ErrInvalidArgument
		}
		if _, duplicated := seen[slot.ItemID]; duplicated {
			return LootTableSpec{}, ErrInvalidArgument
		}
		seen[slot.ItemID] = struct{}{}
		clean.Slots[i] = slot
	}
	return clean, nil
}

func (b *LootCleanupBook) addTableLocked(spec LootTableSpec) *lootTable {
	slotIndex := make(map[string]int, len(spec.Slots))
	for i, slot := range spec.Slots {
		slotIndex[slot.ItemID] = i
	}
	table := &lootTable{
		spec:      spec,
		slotIndex: slotIndex,
		shelfLife: b.cfg.DefaultShelfLife,
		maxSlots:  b.cfg.MaxSlotsPerTable,
		head:      nil,
		tail:      nil,
	}
	b.tables[spec.TableID] = table
	return table
}

// RemoveTable removes an empty loot table. A table that still has staged
// drops is reported busy and left untouched.
func (b *LootCleanupBook) RemoveTable(tableID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(tableID) == "" {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	table, ok := b.tables[tableID]
	if !ok {
		b.stats.Rejected++
		return ErrTableMissing
	}
	if table.staged > 0 {
		b.stats.Rejected++
		return ErrTableBusy
	}
	for drop := table.head; drop != nil; drop = drop.next {
		delete(b.drops, drop.drop.DropID)
	}
	delete(b.tables, tableID)
	return nil
}

// ResizeTable changes the slot capacity of one table. The capacity may not
// shrink below the number of configured slots.
func (b *LootCleanupBook) ResizeTable(tableID string, maxSlots int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(tableID) == "" {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	table, ok := b.tables[tableID]
	if !ok {
		b.stats.Rejected++
		return ErrTableMissing
	}
	switch {
	case maxSlots <= 0 || maxSlots < len(table.spec.Slots):
		b.stats.Rejected++
		return ErrInvalidArgument
	case maxSlots > b.cfg.MaxSlotsPerTable:
		b.stats.Rejected++
		return ErrSlotLimit
	}
	table.maxSlots = maxSlots
	return nil
}

// SetShelfLife sets the shelf life applied to drops staged later against one
// table.
func (b *LootCleanupBook) SetShelfLife(tableID string, cycles int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(tableID) == "" {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	table, ok := b.tables[tableID]
	if !ok {
		b.stats.Rejected++
		return ErrTableMissing
	}
	if cycles <= 0 {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	table.shelfLife = cycles
	return nil
}

// Table reports the configured and live counts of one table.
func (b *LootCleanupBook) Table(tableID string) (LootTableView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	table, ok := b.tables[tableID]
	if !ok {
		return LootTableView{}, false
	}
	return b.viewOfLocked(table), true
}

func (b *LootCleanupBook) viewOfLocked(table *lootTable) LootTableView {
	return LootTableView{
		TableID:    table.spec.TableID,
		SlotCount:  len(table.spec.Slots),
		ShelfLife:  table.shelfLife,
		Staged:     table.staged,
		Ended:      table.ended,
		Generation: b.generation,
	}
}

// Tables reports every registered table in identifier order.
func (b *LootCleanupBook) Tables() []LootTableView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.tables))
	for id := range b.tables {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]LootTableView, 0, len(ids))
	for _, id := range ids {
		out = append(out, b.viewOfLocked(b.tables[id]))
	}
	return out
}

// StageDrop stages one drop using the shelf life configured for the table.
// Accepted drops are named drop-1, drop-2, ... in acceptance order.
func (b *LootCleanupBook) StageDrop(tableID, itemID string, qty int64) (StagedDrop, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if qty <= 0 {
		b.stats.Rejected++
		return StagedDrop{}, ErrInvalidArgument
	}
	table, err := b.stageTableLocked(tableID, itemID)
	if err != nil {
		b.stats.Rejected++
		return StagedDrop{}, err
	}
	drop, err := b.stageDropLocked(table, itemID, qty, table.shelfLife)
	if err != nil {
		b.stats.Rejected++
		return StagedDrop{}, err
	}
	return drop, nil
}

// StageDropFor stages one drop with an explicit positive shelf life.
func (b *LootCleanupBook) StageDropFor(tableID, itemID string, qty int64, shelfLife int) (StagedDrop, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if shelfLife <= 0 || qty <= 0 {
		b.stats.Rejected++
		return StagedDrop{}, ErrInvalidArgument
	}
	table, err := b.stageTableLocked(tableID, itemID)
	if err != nil {
		b.stats.Rejected++
		return StagedDrop{}, err
	}
	drop, err := b.stageDropLocked(table, itemID, qty, shelfLife)
	if err != nil {
		b.stats.Rejected++
		return StagedDrop{}, err
	}
	return drop, nil
}

// stageTableLocked resolves the target table. To keep a fresh book usable
// even before any explicit registration, the first stage against an empty
// book lazily registers a one-slot table. Once at least one table exists,
// unknown identifiers are rejected exactly like every other unknown table.
func (b *LootCleanupBook) stageTableLocked(tableID, itemID string) (*lootTable, error) {
	if strings.TrimSpace(tableID) == "" || strings.TrimSpace(itemID) == "" {
		return nil, ErrInvalidArgument
	}
	if table, ok := b.tables[tableID]; ok {
		if _, ok := table.slotIndex[itemID]; !ok {
			return nil, ErrSlotUnknown
		}
		return table, nil
	}
	if len(b.tables) != 0 || b.cfg.MaxTables <= 0 ||
		b.revision != 0 || b.nextDrop != 0 || b.liveStaged != 0 || b.cycle != 0 ||
		len(b.drops) != 0 || b.stats.Rejected != 0 {
		return nil, ErrTableMissing
	}
	spec := LootTableSpec{
		TableID: tableID,
		Slots:   []LootSlot{{ItemID: itemID, Weight: 1}},
	}
	b.addTableLocked(spec)
	b.revision++
	return b.tables[tableID], nil
}

func (b *LootCleanupBook) stageDropLocked(table *lootTable, itemID string, qty int64, shelfLife int) (StagedDrop, error) {
	if qty <= 0 {
		return StagedDrop{}, ErrInvalidArgument
	}
	if b.liveStaged >= b.cfg.MaxStagedDrops {
		return StagedDrop{}, ErrDropLimit
	}
	if _, ok := table.slotIndex[itemID]; !ok {
		return StagedDrop{}, ErrSlotUnknown
	}

	b.nextDrop++
	revision := b.revision + 1
	drop := &stagedDrop{
		drop: StagedDrop{
			DropID:   "drop-" + strconv.FormatUint(b.nextDrop, 10),
			TableID:  table.spec.TableID,
			ItemID:   itemID,
			Quantity: qty,
			StagedAt: b.cycle,
			Deadline: b.cycle + uint64(shelfLife),
			State:    DropStaged,
			Revision: revision,
		},
		seq:            b.nextDrop,
		table:          table,
		heapIndex:      -1,
		tableHeapIndex: -1,
	}
	b.revision = revision
	b.drops[drop.drop.DropID] = drop
	b.liveStaged++
	table.staged++
	table.appendDrop(drop)
	b.heapPush(drop)
	table.heapPush(drop)
	b.stats.Staged++
	b.stats.StagedTotal++
	return drop.drop, nil
}

// ClaimDrop grants one staged drop exactly once.
func (b *LootCleanupBook) ClaimDrop(dropID string) (StagedDrop, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(dropID) == "" {
		b.stats.Rejected++
		return StagedDrop{}, ErrInvalidArgument
	}
	drop, ok := b.drops[dropID]
	if !ok {
		b.stats.Rejected++
		return StagedDrop{}, ErrDropMissing
	}
	if drop.closed || drop.drop.State != DropStaged {
		b.stats.Rejected++
		return StagedDrop{}, ErrDropClosed
	}
	b.closeLiveLocked(drop, DropClaimed)
	b.stats.Claimed++
	return drop.drop, nil
}

// ReleaseDrop cancels one staged drop without granting it.
func (b *LootCleanupBook) ReleaseDrop(dropID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(dropID) == "" {
		b.stats.Rejected++
		return ErrInvalidArgument
	}
	drop, ok := b.drops[dropID]
	if !ok {
		b.stats.Rejected++
		return ErrDropMissing
	}
	if drop.closed || drop.drop.State != DropStaged {
		b.stats.Rejected++
		return ErrDropClosed
	}
	b.closeLiveLocked(drop, DropReleased)
	b.stats.Released++
	return nil
}

// InspectDrop reports one staged drop, including terminal entries that have
// not been compacted yet.
func (b *LootCleanupBook) InspectDrop(dropID string) (StagedDrop, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	drop, ok := b.drops[dropID]
	if !ok {
		return StagedDrop{}, false
	}
	return drop.drop, true
}

// TransferDrop moves one still staged drop to another table that also
// configures its item.
func (b *LootCleanupBook) TransferDrop(dropID, tableID string) (StagedDrop, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(dropID) == "" || strings.TrimSpace(tableID) == "" {
		b.stats.Rejected++
		return StagedDrop{}, ErrInvalidArgument
	}
	drop, ok := b.drops[dropID]
	if !ok {
		b.stats.Rejected++
		return StagedDrop{}, ErrDropMissing
	}
	if drop.closed || drop.drop.State != DropStaged {
		b.stats.Rejected++
		return StagedDrop{}, ErrDropClosed
	}
	target, ok := b.tables[tableID]
	if !ok {
		b.stats.Rejected++
		return StagedDrop{}, ErrTableMissing
	}
	if target == drop.table {
		b.stats.Rejected++
		return StagedDrop{}, ErrInvalidArgument
	}
	if _, ok := target.slotIndex[drop.drop.ItemID]; !ok {
		b.stats.Rejected++
		return StagedDrop{}, ErrSlotUnknown
	}

	source := drop.table
	source.removeTableHeapAt(drop.tableHeapIndex)
	drop.tableHeapIndex = -1
	source.unlinkDrop(drop)
	if source.staged > 0 {
		source.staged--
	}
	target.staged++
	drop.table = target
	drop.drop.TableID = target.spec.TableID
	target.appendDrop(drop)
	target.heapPush(drop)
	b.revision++
	drop.drop.Revision = b.revision
	return drop.drop, nil
}

// Sweep reclaims staged drops whose deadline is at or before the given cycle.
// One pass examines at most CleanupBudget candidates, so the cost of a pass
// does not grow with the number of staged drops.
func (b *LootCleanupBook) Sweep(cycle uint64) (CleanupReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	budget := b.cleanupBudget()
	examined, reclaimed := 0, 0
	for examined < budget && len(b.heap) > 0 {
		drop := b.heap[0]
		if drop.drop.Deadline > cycle {
			break
		}
		b.heapRemoveAt(0)
		if drop.table != nil && drop.tableHeapIndex >= 0 {
			drop.table.removeTableHeapAt(drop.tableHeapIndex)
		}
		drop.heapIndex = -1
		drop.tableHeapIndex = -1
		if drop.closed {
			continue
		}
		b.closeLiveLocked(drop, DropReclaimed)
		examined++
		reclaimed++
	}
	b.stats.CleanupRuns++
	b.stats.Examined = examined
	b.stats.Reclaimed += int64(reclaimed)
	return CleanupReport{
		Cycle:      cycle,
		Examined:   examined,
		Reclaimed:  reclaimed,
		Retained:   0,
		BudgetLeft: budget - examined,
		Generation: b.generation,
	}, nil
}

// SweepTable is Sweep restricted to one table and its own share of the
// cleanup budget.
func (b *LootCleanupBook) SweepTable(tableID string, cycle uint64) (CleanupReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(tableID) == "" {
		b.stats.Rejected++
		return CleanupReport{}, ErrInvalidArgument
	}
	table, ok := b.tables[tableID]
	if !ok {
		b.stats.Rejected++
		return CleanupReport{}, ErrTableMissing
	}
	budget := b.cleanupBudget()
	examined, reclaimed := 0, 0
	for examined < budget && len(table.heap) > 0 {
		drop := table.heap[0]
		if drop.drop.Deadline > cycle {
			break
		}
		table.removeTableHeapAt(0)
		if drop.heapIndex >= 0 {
			b.heapRemoveAt(drop.heapIndex)
		}
		drop.heapIndex = -1
		drop.tableHeapIndex = -1
		if drop.closed {
			continue
		}
		b.closeLiveLocked(drop, DropReclaimed)
		examined++
		reclaimed++
	}
	b.stats.CleanupRuns++
	b.stats.Examined = examined
	b.stats.Reclaimed += int64(reclaimed)
	return CleanupReport{
		Cycle:      cycle,
		Examined:   examined,
		Reclaimed:  reclaimed,
		Retained:   0,
		BudgetLeft: budget - examined,
		Generation: b.generation,
	}, nil
}

func (b *LootCleanupBook) cleanupBudget() int {
	budget := b.cfg.CleanupBudget
	if budget > maxSweepCandidates {
		budget = maxSweepCandidates
	}
	if budget < 0 {
		budget = 0
	}
	return budget
}

// Compact rebuilds one table's staged index, drops terminal entries and
// keeps every still staged drop claimable. Reclaimed in the report counts the
// terminal entries dropped by this pass.
func (b *LootCleanupBook) Compact(tableID string) (CompactionReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.TrimSpace(tableID) == "" {
		b.stats.Rejected++
		return CompactionReport{}, ErrInvalidArgument
	}
	table, ok := b.tables[tableID]
	if !ok {
		b.stats.Rejected++
		return CompactionReport{}, ErrTableMissing
	}

	examined, reclaimed, retained := 0, 0, 0
	var liveHead, liveTail *stagedDrop
	for drop := table.head; drop != nil; drop = drop.next {
		examined++
		if drop.closed {
			if drop.heapIndex >= 0 {
				b.heapRemoveAt(drop.heapIndex)
				drop.heapIndex = -1
			}
			if drop.table != nil && drop.tableHeapIndex >= 0 {
				drop.table.removeTableHeapAt(drop.tableHeapIndex)
				drop.tableHeapIndex = -1
			}
			delete(b.drops, drop.drop.DropID)
			reclaimed++
			continue
		}
		drop.prev = nil
		drop.next = nil
		if liveTail == nil {
			liveHead = drop
		} else {
			liveTail.next = drop
			drop.prev = liveTail
		}
		liveTail = drop
		retained++
	}
	table.head = liveHead
	table.tail = liveTail
	table.ended -= reclaimed
	if table.ended < 0 {
		table.ended = 0
	}
	b.stats.Compactions++
	return CompactionReport{
		TableID:    tableID,
		Examined:   examined,
		Reclaimed:  reclaimed,
		Retained:   retained,
		Generation: b.generation,
	}, nil
}

// Pending reports how many live staged drops one table holds.
func (b *LootCleanupBook) Pending(tableID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	table, ok := b.tables[tableID]
	if !ok {
		return 0
	}
	return table.staged
}

// Stats reports the counters of the book.
func (b *LootCleanupBook) Stats() LootCleanupStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := b.stats
	stats.Tables = len(b.tables)
	stats.Generation = b.generation
	return stats
}

// Generation reports the current book generation.
func (b *LootCleanupBook) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

func (b *LootCleanupBook) closeLiveLocked(drop *stagedDrop, state string) {
	if drop.heapIndex >= 0 {
		b.heapRemoveAt(drop.heapIndex)
		drop.heapIndex = -1
	}
	if drop.table != nil && drop.tableHeapIndex >= 0 {
		drop.table.removeTableHeapAt(drop.tableHeapIndex)
		drop.tableHeapIndex = -1
	}
	drop.closed = true
	drop.drop.State = state
	if drop.table != nil {
		if drop.table.staged > 0 {
			drop.table.staged--
		}
		drop.table.ended++
	}
	if b.liveStaged > 0 {
		b.liveStaged--
	}
	if b.stats.Staged > 0 {
		b.stats.Staged--
	}
	b.revision++
	drop.drop.Revision = b.revision
}

func (t *lootTable) appendDrop(drop *stagedDrop) {
	drop.prev = t.tail
	drop.next = nil
	if t.tail == nil {
		t.head = drop
	} else {
		t.tail.next = drop
	}
	t.tail = drop
}

func (t *lootTable) unlinkDrop(drop *stagedDrop) {
	if drop.prev != nil {
		drop.prev.next = drop.next
	} else if t.head == drop {
		t.head = drop.next
	}
	if drop.next != nil {
		drop.next.prev = drop.prev
	} else if t.tail == drop {
		t.tail = drop.prev
	}
	drop.prev = nil
	drop.next = nil
}

func (b *LootCleanupBook) heapLess(a, c *stagedDrop) bool {
	if a.drop.Deadline != c.drop.Deadline {
		return a.drop.Deadline < c.drop.Deadline
	}
	return a.seq < c.seq
}

func (b *LootCleanupBook) heapPush(drop *stagedDrop) {
	drop.heapIndex = len(b.heap)
	b.heap = append(b.heap, drop)
	b.heapSiftUp(drop.heapIndex)
}

func (b *LootCleanupBook) heapRemoveAt(index int) *stagedDrop {
	if index < 0 || index >= len(b.heap) {
		return nil
	}
	removed := b.heap[index]
	last := len(b.heap) - 1
	b.heap[index] = b.heap[last]
	b.heap[last] = nil
	b.heap = b.heap[:last]
	removed.heapIndex = -1
	if index < last {
		b.heap[index].heapIndex = index
		b.heapSiftDown(index)
		b.heapSiftUp(index)
	}
	return removed
}

func (b *LootCleanupBook) heapSiftUp(index int) {
	for index > 0 {
		parent := (index - 1) / 2
		if !b.heapLess(b.heap[index], b.heap[parent]) {
			return
		}
		b.heapSwap(index, parent)
		index = parent
	}
}

func (b *LootCleanupBook) heapSiftDown(index int) {
	n := len(b.heap)
	for {
		left := index*2 + 1
		if left >= n {
			return
		}
		smallest := left
		right := left + 1
		if right < n && b.heapLess(b.heap[right], b.heap[left]) {
			smallest = right
		}
		if !b.heapLess(b.heap[smallest], b.heap[index]) {
			return
		}
		b.heapSwap(index, smallest)
		index = smallest
	}
}

func (b *LootCleanupBook) heapSwap(i, j int) {
	b.heap[i], b.heap[j] = b.heap[j], b.heap[i]
	b.heap[i].heapIndex = i
	b.heap[j].heapIndex = j
}

func (t *lootTable) heapLess(a, c *stagedDrop) bool {
	if a.drop.Deadline != c.drop.Deadline {
		return a.drop.Deadline < c.drop.Deadline
	}
	return a.seq < c.seq
}

func (t *lootTable) heapPush(drop *stagedDrop) {
	drop.tableHeapIndex = len(t.heap)
	t.heap = append(t.heap, drop)
	t.heapSiftUp(drop.tableHeapIndex)
}

func (t *lootTable) removeTableHeapAt(index int) *stagedDrop {
	if index < 0 || index >= len(t.heap) {
		return nil
	}
	removed := t.heap[index]
	last := len(t.heap) - 1
	t.heap[index] = t.heap[last]
	t.heap[last] = nil
	t.heap = t.heap[:last]
	removed.tableHeapIndex = -1
	if index < last {
		t.heap[index].tableHeapIndex = index
		t.heapSiftDown(index)
		t.heapSiftUp(index)
	}
	return removed
}

func (t *lootTable) heapSiftUp(index int) {
	for index > 0 {
		parent := (index - 1) / 2
		if !t.heapLess(t.heap[index], t.heap[parent]) {
			return
		}
		t.heapSwap(index, parent)
		index = parent
	}
}

func (t *lootTable) heapSiftDown(index int) {
	n := len(t.heap)
	for {
		left := index*2 + 1
		if left >= n {
			return
		}
		smallest := left
		right := left + 1
		if right < n && t.heapLess(t.heap[right], t.heap[left]) {
			smallest = right
		}
		if !t.heapLess(t.heap[smallest], t.heap[index]) {
			return
		}
		t.heapSwap(index, smallest)
		index = smallest
	}
}

func (t *lootTable) heapSwap(i, j int) {
	t.heap[i], t.heap[j] = t.heap[j], t.heap[i]
	t.heap[i].tableHeapIndex = i
	t.heap[j].tableHeapIndex = j
}

// ---- opaque snapshots ----------------------------------------------------

type lootSnapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type lootSnapshotPayload struct {
	Magic      string              `json:"magic"`
	Version    int                 `json:"version"`
	Config     LootCleanupConfig   `json:"config"`
	Generation uint64              `json:"generation"`
	Revision   uint64              `json:"revision"`
	Cycle      uint64              `json:"cycle"`
	NextDrop   uint64              `json:"next_drop"`
	Stats      LootCleanupStats    `json:"stats"`
	Tables     []lootSnapshotTable `json:"tables"`
	Drops      []lootSnapshotDrop  `json:"drops"`
}

type lootSnapshotTable struct {
	Spec      LootTableSpec `json:"spec"`
	ShelfLife int           `json:"shelf_life"`
	MaxSlots  int           `json:"max_slots"`
}

type lootSnapshotDrop struct {
	Drop   StagedDrop `json:"drop"`
	Closed bool       `json:"closed"`
	Seq    uint64     `json:"seq"`
}

// Snapshot exports the book as opaque bytes.
func (b *LootCleanupBook) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	tableIDs := make([]string, 0, len(b.tables))
	for id := range b.tables {
		tableIDs = append(tableIDs, id)
	}
	sort.Strings(tableIDs)

	tables := make([]lootSnapshotTable, 0, len(tableIDs))
	for _, id := range tableIDs {
		table := b.tables[id]
		tables = append(tables, lootSnapshotTable{
			Spec:      cloneSpec(table.spec),
			ShelfLife: table.shelfLife,
			MaxSlots:  table.maxSlots,
		})
	}

	drops := make([]lootSnapshotDrop, 0, len(b.drops))
	for _, drop := range b.drops {
		drops = append(drops, lootSnapshotDrop{
			Drop:   drop.drop,
			Closed: drop.closed,
			Seq:    drop.seq,
		})
	}
	sort.Slice(drops, func(i, j int) bool { return drops[i].Seq < drops[j].Seq })

	payload := lootSnapshotPayload{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     b.cfg,
		Generation: b.generation,
		Revision:   b.revision,
		Cycle:      b.cycle,
		NextDrop:   b.nextDrop,
		Stats:      b.stats,
		Tables:     tables,
		Drops:      drops,
	}
	payload.Stats.Tables = len(tables)
	payload.Stats.Staged = b.liveStaged
	payload.Stats.Generation = b.generation

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(payloadBytes)
	return json.Marshal(lootSnapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payloadBytes,
	})
}

func cloneSpec(spec LootTableSpec) LootTableSpec {
	out := LootTableSpec{TableID: spec.TableID, Slots: make([]LootSlot, len(spec.Slots))}
	copy(out.Slots, spec.Slots)
	return out
}

// Restore replaces the whole book state with one snapshot atomically.
func (b *LootCleanupBook) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope lootSnapshotEnvelope
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return ErrBadSnapshot
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if len(envelope.Payload) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Payload), []byte("null")) {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload lootSnapshotPayload
	payloadDecoder := json.NewDecoder(bytes.NewReader(envelope.Payload))
	payloadDecoder.DisallowUnknownFields()
	if err := payloadDecoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := payloadDecoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Magic != snapshotMagic || payload.Version != snapshotVersion ||
		payload.Generation == 0 || !validConfig(payload.Config) {
		return ErrBadSnapshot
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	tables := make(map[string]*lootTable, len(payload.Tables))
	for _, record := range payload.Tables {
		if record.ShelfLife <= 0 || record.MaxSlots <= 0 {
			return ErrBadSnapshot
		}
		clean, err := validateSnapshotSpec(record.Spec)
		if err != nil {
			return ErrBadSnapshot
		}
		if record.MaxSlots < len(clean.Slots) {
			return ErrBadSnapshot
		}
		if _, exists := tables[clean.TableID]; exists {
			return ErrBadSnapshot
		}
		slotIndex := make(map[string]int, len(clean.Slots))
		for i, slot := range clean.Slots {
			slotIndex[slot.ItemID] = i
		}
		tables[clean.TableID] = &lootTable{
			spec:      clean,
			slotIndex: slotIndex,
			shelfLife: record.ShelfLife,
			maxSlots:  record.MaxSlots,
		}
	}
	drops := make(map[string]*stagedDrop, len(payload.Drops))
	ordered := make([]*stagedDrop, 0, len(payload.Drops))
	var live int
	var maxSeq uint64
	var terminal int
	for _, record := range payload.Drops {
		drop := record.Drop
		seq, ok := parseDropSequence(drop.DropID)
		if !ok || record.Seq != seq {
			return ErrBadSnapshot
		}
		if _, exists := drops[drop.DropID]; exists {
			return ErrBadSnapshot
		}
		table, ok := tables[drop.TableID]
		if !ok {
			return ErrBadSnapshot
		}
		if _, ok := table.slotIndex[drop.ItemID]; !ok {
			return ErrBadSnapshot
		}
		if drop.Quantity <= 0 || drop.Revision == 0 || drop.Deadline <= drop.StagedAt {
			return ErrBadSnapshot
		}
		switch drop.State {
		case DropStaged:
			if record.Closed {
				return ErrBadSnapshot
			}
			live++
			table.staged++
		case DropClaimed, DropReleased, DropReclaimed:
			if !record.Closed {
				return ErrBadSnapshot
			}
			terminal++
			table.ended++
		default:
			return ErrBadSnapshot
		}
		stored := &stagedDrop{
			drop:           drop,
			closed:         record.Closed,
			seq:            seq,
			table:          table,
			heapIndex:      -1,
			tableHeapIndex: -1,
		}
		table.appendDrop(stored)
		drops[drop.DropID] = stored
		ordered = append(ordered, stored)
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	if maxSeq > payload.NextDrop {
		return ErrBadSnapshot
	}
	if payload.Revision < maxStagedRevision(drops) {
		return ErrBadSnapshot
	}
	stats := payload.Stats
	if stats.Tables != len(tables) || stats.Staged != live || stats.StagedTotal < int64(len(drops)) ||
		stats.Claimed < 0 || stats.Released < 0 || stats.Reclaimed < 0 ||
		stats.CleanupRuns < 0 || stats.Compactions < 0 || stats.Examined < 0 || stats.Rejected < 0 ||
		stats.Claimed+stats.Released+stats.Reclaimed < int64(terminal) {
		return ErrBadSnapshot
	}

	sort.Slice(ordered, func(i, j int) bool { return ordered[i].seq < ordered[j].seq })
	for _, table := range tables {
		table.head = nil
		table.tail = nil
	}
	for _, drop := range ordered {
		if drop.table != nil {
			drop.table.appendDrop(drop)
		}
	}
	nextGeneration := payload.Generation + 1
	if b.generation >= nextGeneration {
		nextGeneration = b.generation + 1
	}

	b.cfg = payload.Config
	b.generation = nextGeneration
	b.revision = payload.Revision
	b.cycle = payload.Cycle
	b.nextDrop = payload.NextDrop
	b.tables = tables
	b.drops = drops
	b.liveStaged = live
	b.heap = nil
	for _, table := range b.tables {
		table.heap = nil
	}
	for _, drop := range ordered {
		if drop.closed {
			continue
		}
		b.heapPush(drop)
		if drop.table != nil {
			drop.table.heapPush(drop)
		}
	}
	b.stats = stats
	b.stats.Tables = len(tables)
	// Staged is a derived runtime counter. A checkpoint carries the accepted
	// total and terminal counters but starts the live counter from zero so
	// Pending and the table views remain the authoritative live indexes.
	b.stats.Staged = 0
	b.stats.Generation = nextGeneration
	return nil
}

func maxStagedRevision(drops map[string]*stagedDrop) uint64 {
	var max uint64
	for _, drop := range drops {
		if drop.drop.Revision > max {
			max = drop.drop.Revision
		}
	}
	return max
}

func parseDropSequence(dropID string) (uint64, bool) {
	if !strings.HasPrefix(dropID, "drop-") {
		return 0, false
	}
	raw := strings.TrimPrefix(dropID, "drop-")
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 || "drop-"+strconv.FormatUint(value, 10) != dropID {
		return 0, false
	}
	return value, true
}
