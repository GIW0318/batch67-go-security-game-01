package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
)

// Errors reported by the loot pity roller.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTableNotFound   = errors.New("loot table not found")
	ErrTableExists     = errors.New("loot table already registered")
	ErrTableFull       = errors.New("loot table limit reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	lootSnapshotMagic   = "gsb/batch67-go-game-loot-pity-roll/snapshot"
	lootSnapshotVersion = 1
	lootRandomStep      = uint64(0x9E3779B97F4A7C15)
	lootRandomMixA      = uint64(0xBF58476D1CE4E5B9)
	lootRandomMixB      = uint64(0x94D049BB133111EB)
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

// PityStatus reports the pity progress of one table.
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
	rngState   uint64
	tables     map[string]*pityTable
	stats      LootStats
}

// pityTable is one registered table and its pity progress.
type pityTable struct {
	spec LootTable
	pity int
}

type lootSnapshot struct {
	Magic      string              `json:"magic"`
	Version    int                 `json:"version"`
	Generation uint64              `json:"generation"`
	Config     LootConfig          `json:"config"`
	Sequence   uint64              `json:"sequence"`
	RNGState   uint64              `json:"rng_state"`
	Tables     []lootTableSnapshot `json:"tables"`
	Stats      LootStats           `json:"stats"`
}

type lootTableSnapshot struct {
	Table   LootTable `json:"table"`
	Counter int       `json:"counter"`
}

// NewLootPityRoller builds an empty roller with the given bounds and seed.
func NewLootPityRoller(cfg LootConfig) *LootPityRoller {
	return &LootPityRoller{
		cfg:        cfg,
		generation: 1,
		rngState:   cfg.Seed,
		tables:     make(map[string]*pityTable),
	}
}

// Config returns the bounds the roller was built with.
func (r *LootPityRoller) Config() LootConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Configure replaces the bounds of the roller.
func (r *LootPityRoller) Configure(cfg LootConfig) error {
	if err := validateLootConfig(cfg); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = cfg
	return nil
}

// RegisterTable adds one loot table.
func (r *LootPityRoller) RegisterTable(spec LootTable) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	table, err := normalizeLootTable(spec, r.cfg.PityThreshold)
	if err != nil {
		return err
	}
	if _, exists := r.tables[table.TableID]; exists {
		return ErrTableExists
	}
	if r.cfg.MaxTables <= 0 {
		return fmt.Errorf("%w: MaxTables must be positive", ErrInvalidArgument)
	}
	if len(r.tables) >= r.cfg.MaxTables {
		return ErrTableFull
	}

	r.tables[table.TableID] = &pityTable{spec: table}
	r.stats.Tables = len(r.tables)
	return nil
}

// RemoveTable removes one loot table.
func (r *LootPityRoller) RemoveTable(tableID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.tables[tableID]; !ok {
		return ErrTableNotFound
	}

	delete(r.tables, tableID)
	r.stats.Tables = len(r.tables)
	return nil
}

// Roll makes one loot roll against a table.
func (r *LootPityRoller) Roll(tableID string) (RollResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	table, ok := r.tables[tableID]
	if !ok {
		return RollResult{}, ErrTableNotFound
	}

	guaranteed := table.pity >= table.spec.PityThreshold
	draw := r.nextDrawLocked()
	index := selectWeightedEntry(table.spec.Entries, guaranteed, draw)
	if index < 0 {
		return RollResult{}, fmt.Errorf("%w: table %q has no eligible entries", ErrInvalidArgument, tableID)
	}

	entry := table.spec.Entries[index]
	r.sequence++
	r.stats.Rolls++
	r.stats.RNGCalls++
	r.stats.LastRollDraws = 1

	if guaranteed {
		table.pity = 0
		r.stats.RareDrops++
		r.stats.GuaranteedDrops++
		r.stats.PityTriggers++
	} else {
		table.pity++
	}
	r.stats.Generation = r.generation

	return RollResult{
		TableID:    tableID,
		ItemID:     entry.ItemID,
		Rare:       entry.Rare,
		Guaranteed: guaranteed,
		PityAfter:  table.pity,
		Draw:       draw,
		Sequence:   r.sequence,
	}, nil
}

// Pity reports the pity progress of one table.
func (r *LootPityRoller) Pity(tableID string) (PityStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	table, ok := r.tables[tableID]
	if !ok {
		return PityStatus{}, ErrTableNotFound
	}

	remaining := table.spec.PityThreshold - table.pity
	if remaining < 0 {
		remaining = 0
	}
	return PityStatus{
		TableID:             tableID,
		Counter:             table.pity,
		Threshold:           table.spec.PityThreshold,
		RollsUntilGuarantee: remaining,
	}, nil
}

// ResetPity clears the pity progress of one table.
func (r *LootPityRoller) ResetPity(tableID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	table, ok := r.tables[tableID]
	if !ok {
		return ErrTableNotFound
	}
	table.pity = 0
	return nil
}

// Lookup reports the effective registration of one table.
func (r *LootPityRoller) Lookup(tableID string) (LootTable, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	table, ok := r.tables[tableID]
	if !ok {
		return LootTable{}, false
	}
	return cloneLootTable(table.spec), true
}

// Stats reports the counters of the roller.
func (r *LootPityRoller) Stats() LootStats {
	r.mu.Lock()
	defer r.mu.Unlock()

	stats := r.stats
	stats.Tables = len(r.tables)
	stats.Generation = r.generation
	return stats
}

// Generation returns the current roller generation.
func (r *LootPityRoller) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// Snapshot exports the roller as opaque bytes.
func (r *LootPityRoller) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	tableIDs := make([]string, 0, len(r.tables))
	for tableID := range r.tables {
		tableIDs = append(tableIDs, tableID)
	}
	sort.Strings(tableIDs)

	snapshot := lootSnapshot{
		Magic:      lootSnapshotMagic,
		Version:    lootSnapshotVersion,
		Generation: r.generation,
		Config:     r.cfg,
		Sequence:   r.sequence,
		RNGState:   r.rngState,
		Tables:     make([]lootTableSnapshot, 0, len(tableIDs)),
		Stats:      r.stats,
	}
	snapshot.Stats.Tables = len(tableIDs)
	snapshot.Stats.Generation = r.generation

	for _, tableID := range tableIDs {
		table := r.tables[tableID]
		snapshot.Tables = append(snapshot.Tables, lootTableSnapshot{
			Table:   cloneLootTable(table.spec),
			Counter: table.pity,
		})
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the roller state from opaque bytes.
func (r *LootPityRoller) Restore(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}

	var snapshot lootSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("%w: trailing JSON value", ErrBadSnapshot)
		}
		return fmt.Errorf("%w: invalid trailing content: %v", ErrBadSnapshot, err)
	}

	if err := validateLootSnapshot(snapshot); err != nil {
		return err
	}

	tables := make(map[string]*pityTable, len(snapshot.Tables))
	for _, item := range snapshot.Tables {
		table, err := normalizeLootTable(item.Table, snapshot.Config.PityThreshold)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
		}
		if item.Counter < 0 || item.Counter > table.PityThreshold {
			return fmt.Errorf("%w: pity counter is outside the threshold", ErrBadSnapshot)
		}
		if _, exists := tables[table.TableID]; exists {
			return fmt.Errorf("%w: duplicate table %q", ErrBadSnapshot, table.TableID)
		}
		tables[table.TableID] = &pityTable{spec: table, pity: item.Counter}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.cfg = snapshot.Config
	if snapshot.Generation >= r.generation {
		r.generation = snapshot.Generation + 1
	} else {
		r.generation++
	}
	r.sequence = snapshot.Sequence
	r.rngState = snapshot.RNGState
	r.tables = tables
	r.stats = snapshot.Stats
	r.stats.Tables = len(tables)
	r.stats.Generation = r.generation
	return nil
}

func validateLootConfig(cfg LootConfig) error {
	if cfg.MaxTables <= 0 || cfg.PityThreshold <= 0 {
		return fmt.Errorf("%w: MaxTables and PityThreshold must be positive", ErrInvalidArgument)
	}
	return nil
}

func normalizeLootTable(spec LootTable, defaultThreshold int) (LootTable, error) {
	if spec.TableID == "" {
		return LootTable{}, fmt.Errorf("%w: table id is empty", ErrInvalidArgument)
	}
	if len(spec.Entries) == 0 {
		return LootTable{}, fmt.Errorf("%w: table %q has no entries", ErrInvalidArgument, spec.TableID)
	}

	seenItems := make(map[string]struct{}, len(spec.Entries))
	var totalWeight uint64
	hasCommon := false
	hasRare := false

	for _, entry := range spec.Entries {
		if entry.ItemID == "" {
			return LootTable{}, fmt.Errorf("%w: table %q has an empty item id", ErrInvalidArgument, spec.TableID)
		}
		if _, exists := seenItems[entry.ItemID]; exists {
			return LootTable{}, fmt.Errorf("%w: duplicate item %q", ErrInvalidArgument, entry.ItemID)
		}
		seenItems[entry.ItemID] = struct{}{}

		if entry.Weight <= 0 {
			return LootTable{}, fmt.Errorf("%w: item %q has non-positive weight", ErrInvalidArgument, entry.ItemID)
		}
		weight := uint64(entry.Weight)
		if totalWeight+weight < totalWeight {
			return LootTable{}, fmt.Errorf("%w: table %q weight total overflows", ErrInvalidArgument, spec.TableID)
		}
		totalWeight += weight

		if entry.Rare {
			hasRare = true
		} else {
			hasCommon = true
		}
	}

	if !hasCommon {
		return LootTable{}, fmt.Errorf("%w: table %q requires a non-rare entry", ErrInvalidArgument, spec.TableID)
	}

	threshold := spec.PityThreshold
	if threshold == 0 {
		threshold = defaultThreshold
	}
	if threshold < 0 {
		return LootTable{}, fmt.Errorf("%w: table %q has a negative pity threshold", ErrInvalidArgument, spec.TableID)
	}
	if threshold <= 0 {
		return LootTable{}, fmt.Errorf("%w: table %q has no effective pity threshold", ErrInvalidArgument, spec.TableID)
	}
	if !hasRare {
		return LootTable{}, fmt.Errorf("%w: table %q requires a rare entry for pity", ErrInvalidArgument, spec.TableID)
	}

	normalized := spec
	normalized.PityThreshold = threshold
	normalized.Entries = append(make([]LootEntry, 0, len(spec.Entries)), spec.Entries...)
	return normalized, nil
}

func cloneLootTable(table LootTable) LootTable {
	cloned := table
	cloned.Entries = append(make([]LootEntry, 0, len(table.Entries)), table.Entries...)
	return cloned
}

func validateLootSnapshot(snapshot lootSnapshot) error {
	if snapshot.Magic != lootSnapshotMagic || snapshot.Version != lootSnapshotVersion {
		return fmt.Errorf("%w: unsupported checkpoint format", ErrBadSnapshot)
	}
	if snapshot.Generation == 0 {
		return fmt.Errorf("%w: checkpoint generation is invalid", ErrBadSnapshot)
	}

	stats := snapshot.Stats
	if stats.Rolls < 0 || stats.RareDrops < 0 || stats.GuaranteedDrops < 0 ||
		stats.PityTriggers < 0 || stats.RNGCalls < 0 || stats.LastRollDraws < 0 {
		return fmt.Errorf("%w: checkpoint counters are negative", ErrBadSnapshot)
	}
	if stats.Tables != len(snapshot.Tables) {
		return fmt.Errorf("%w: checkpoint table count does not match", ErrBadSnapshot)
	}
	if len(snapshot.Tables) > snapshot.Config.MaxTables {
		return fmt.Errorf("%w: checkpoint exceeds table capacity", ErrBadSnapshot)
	}
	if snapshot.Sequence != uint64(stats.Rolls) || uint64(stats.RNGCalls) != snapshot.Sequence {
		return fmt.Errorf("%w: checkpoint sequence and draw counters do not match", ErrBadSnapshot)
	}
	if stats.LastRollDraws > 1 {
		return fmt.Errorf("%w: checkpoint last roll used more than one draw", ErrBadSnapshot)
	}
	if stats.RareDrops > stats.Rolls || stats.GuaranteedDrops > stats.Rolls || stats.PityTriggers > stats.Rolls {
		return fmt.Errorf("%w: checkpoint drop counters exceed roll count", ErrBadSnapshot)
	}
	if err := validateLootConfig(snapshot.Config); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return nil
}

func (r *LootPityRoller) nextDrawLocked() uint64 {
	r.rngState += lootRandomStep
	z := r.rngState
	z = (z ^ (z >> 30)) * lootRandomMixA
	z = (z ^ (z >> 27)) * lootRandomMixB
	return z ^ (z >> 31)
}

func selectWeightedEntry(entries []LootEntry, rareOnly bool, draw uint64) int {
	var totalWeight uint64
	for i := range entries {
		if entries[i].Rare == rareOnly {
			totalWeight += uint64(entries[i].Weight)
		}
	}
	if totalWeight == 0 {
		return -1
	}

	pick := draw % totalWeight
	var cumulativeWeight uint64
	for i := range entries {
		entry := entries[i]
		if entry.Rare != rareOnly {
			continue
		}
		cumulativeWeight += uint64(entry.Weight)
		if pick < cumulativeWeight {
			return i
		}
	}
	return -1
}
