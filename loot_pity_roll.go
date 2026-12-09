package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the loot pity roller.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTableNotFound   = errors.New("loot table not found")
	ErrTableExists     = errors.New("loot table already registered")
	ErrTableFull       = errors.New("loot table limit reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// LootConfig bounds one pity roller.
type LootConfig struct {
	MaxTables     int
	PityThreshold int
	Seed          uint64
}

// LootEntry is one weighted item in a loot table.
type LootEntry struct {
	ItemID string
	Weight int
	Rare   bool
}

// LootTable is one registered loot table.
type LootTable struct {
	TableID       string
	PityThreshold int
	Entries       []LootEntry
}

// RollResult reports one loot roll.
type RollResult struct {
	TableID    string
	ItemID     string
	Rare       bool
	Guaranteed bool
	PityAfter  int
	Draw       uint64
	Sequence   uint64
}

// PityStatus reports the pity progress of one loot table.
type PityStatus struct {
	TableID             string
	Counter             int
	Threshold           int
	RollsUntilGuarantee int
}

// LootStats counts the activity of one pity roller.
type LootStats struct {
	Tables          int
	Rolls           int
	RareDrops       int
	GuaranteedDrops int
	PityTriggers    int
	RNGCalls        int
	LastRollDraws   int
	Generation      uint64
}

// LootPityRoller keeps loot tables, pity progress and the deterministic
// random stream.
type LootPityRoller struct {
	cfg        LootConfig
	mu         sync.Mutex
	generation uint64
	sequence   uint64
	tables     map[string]*pityTable
	stats      LootStats
}

// pityTable is one registered table and its pity progress.
type pityTable struct {
	spec LootTable
	pity int
}

// NewLootPityRoller builds an empty roller with the given bounds and seed.
func NewLootPityRoller(cfg LootConfig) *LootPityRoller {
	return &LootPityRoller{
		cfg:        cfg,
		generation: 1,
		tables:     make(map[string]*pityTable),
	}
}

// Config returns the bounds the roller was built with.
func (r *LootPityRoller) Config() LootConfig {
	return r.cfg
}

// Configure replaces the bounds of the roller.
func (r *LootPityRoller) Configure(cfg LootConfig) error {
	return errNotImplemented
}

// RegisterTable adds one loot table.
func (r *LootPityRoller) RegisterTable(spec LootTable) error {
	return errNotImplemented
}

// RemoveTable removes one loot table.
func (r *LootPityRoller) RemoveTable(tableID string) error {
	return errNotImplemented
}

// Roll makes one loot roll against a table.
func (r *LootPityRoller) Roll(tableID string) (RollResult, error) {
	return RollResult{}, errNotImplemented
}

// Pity reports the pity progress of one table.
func (r *LootPityRoller) Pity(tableID string) (PityStatus, error) {
	return PityStatus{}, errNotImplemented
}

// ResetPity clears the pity progress of one table.
func (r *LootPityRoller) ResetPity(tableID string) error {
	return errNotImplemented
}

// Lookup reports the effective registration of one table.
func (r *LootPityRoller) Lookup(tableID string) (LootTable, bool) {
	return LootTable{}, false
}

// Stats reports the counters of the roller.
func (r *LootPityRoller) Stats() LootStats {
	return r.stats
}

// Generation returns the current roller generation.
func (r *LootPityRoller) Generation() uint64 {
	return r.generation
}

// Snapshot exports the roller as opaque bytes.
func (r *LootPityRoller) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the roller state from opaque bytes.
func (r *LootPityRoller) Restore(data []byte) error {
	return errNotImplemented
}
