package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the bestiary codex.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrCreatureExists   = errors.New("creature already exists")
	ErrCreatureNotFound = errors.New("creature not found")
	ErrEntryNotFound    = errors.New("codex entry not found")
	ErrAlreadyUnlocked  = errors.New("codex entry already unlocked")
	ErrThresholdNotMet  = errors.New("kill threshold not met")
	ErrCreatureCap      = errors.New("creature capacity exhausted")
	ErrRegionCap        = errors.New("region capacity exhausted")
	ErrEntryCap         = errors.New("codex entry capacity exhausted")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Creature is one catalogued creature.
type Creature struct {
	ID         string
	Region     string
	Threshold  int
	Generation uint64
}

// Entry is one player's discovery record for one creature.
type Entry struct {
	Player     string
	Creature   string
	Kills      int
	Unlocked   bool
	Generation uint64
}

// CodexStats counts the activity of one bestiary codex.
type CodexStats struct {
	Creatures int
	Regions   int
	Entries   int
	Kills     int64
	Unlocked  int
	Players   int
}

// BestiaryCodex tracks creature definitions and per-player discovery entries.
type BestiaryCodex struct {
	cfg       CodexConfig
	mu        sync.Mutex
	seq       uint64
	creatures map[string]*creatureEntry
	entries   map[string]*entryEntry
	regions   map[string]int
	players   map[string]int
	order     []string
	stats     CodexStats
}

// CodexConfig bounds one bestiary codex.
type CodexConfig struct {
	MaxCreatures     int
	MaxRegions       int
	MaxEntries       int
	MaxKillsPerEntry int
}

// creatureEntry is one creature and its region index contribution.
type creatureEntry struct {
	creature Creature
}

// entryEntry is one player's discovery record.
type entryEntry struct {
	entry Entry
}

// NewBestiaryCodex builds an empty codex with the given bounds.
func NewBestiaryCodex(cfg CodexConfig) *BestiaryCodex {
	return &BestiaryCodex{
		cfg:       cfg,
		creatures: make(map[string]*creatureEntry),
		entries:   make(map[string]*entryEntry),
		regions:   make(map[string]int),
		players:   make(map[string]int),
	}
}

// Configure replaces the bounds of the codex.
func (c *BestiaryCodex) Configure(cfg CodexConfig) error {
	return errNotImplemented
}

// Config returns the bounds the codex was built with.
func (c *BestiaryCodex) Config() CodexConfig {
	return c.cfg
}

// AddCreature records one creature with its region and kill threshold.
func (c *BestiaryCodex) AddCreature(creatureID, region string, threshold int) (Creature, error) {
	return Creature{}, errNotImplemented
}

// RemoveCreature removes one creature and its discovery entries.
func (c *BestiaryCodex) RemoveCreature(creatureID string) error {
	return errNotImplemented
}

// Creature returns the public view of one creature.
func (c *BestiaryCodex) Creature(creatureID string) (Creature, bool) {
	return Creature{}, false
}

// Creatures lists creature identifiers in insertion order.
func (c *BestiaryCodex) Creatures() []string {
	return nil
}

// RecordKill records one kill and unlocks the entry when the threshold is met.
func (c *BestiaryCodex) RecordKill(playerID, creatureID string) (Entry, error) {
	return Entry{}, errNotImplemented
}

// Unlock manually unlocks one entry whose kill threshold has been met.
func (c *BestiaryCodex) Unlock(playerID, creatureID string) (Entry, error) {
	return Entry{}, errNotImplemented
}

// EntryOf returns one player's discovery record.
func (c *BestiaryCodex) EntryOf(playerID, creatureID string) (Entry, bool) {
	return Entry{}, false
}

// PlayerEntries lists the creatures one player has discovery records for.
func (c *BestiaryCodex) PlayerEntries(playerID string) []string {
	return nil
}

// Kills reports the recorded kills for one player and creature.
func (c *BestiaryCodex) Kills(playerID, creatureID string) int {
	return 0
}

// Unlocked reports whether one player has unlocked one entry.
func (c *BestiaryCodex) Unlocked(playerID, creatureID string) bool {
	return false
}

// UnlockedCount reports the unlocked entries of one player.
func (c *BestiaryCodex) UnlockedCount(playerID string) int {
	return 0
}

// RegionProgress reports the unlocked creatures of one region for one player.
func (c *BestiaryCodex) RegionProgress(playerID, region string) int {
	return 0
}

// CreaturesInRegion lists the creatures of one region.
func (c *BestiaryCodex) CreaturesInRegion(region string) []string {
	return nil
}

// EntryGeneration reports the current generation of one discovery entry.
func (c *BestiaryCodex) EntryGeneration(playerID, creatureID string) uint64 {
	return 0
}

// CreatureGeneration reports the current generation of one creature.
func (c *BestiaryCodex) CreatureGeneration(creatureID string) uint64 {
	return 0
}

// Threshold reports the kill threshold of one creature.
func (c *BestiaryCodex) Threshold(creatureID string) int {
	return 0
}

// RegionUsage reports the creature count of one region.
func (c *BestiaryCodex) RegionUsage(region string) int {
	return 0
}

// Stats reports the counters of the codex.
func (c *BestiaryCodex) Stats() CodexStats {
	return CodexStats{}
}

// Snapshot exports the creatures, entries, kill counts and counters.
func (c *BestiaryCodex) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole codex state with a snapshot.
func (c *BestiaryCodex) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the codex and its counters.
func (c *BestiaryCodex) Reset() error {
	return errNotImplemented
}

// Usage reports the number of discovery entries.
func (c *BestiaryCodex) Usage() int {
	return 0
}

// Order lists creature identifiers in insertion order.
func (c *BestiaryCodex) Order() []string {
	return nil
}

// codexSnapshot is the serialized form written by Snapshot.
type codexSnapshot struct {
	Config    CodexConfig
	Seq       uint64
	Creatures []Creature
	Entries   []Entry
	Stats     CodexStats
}

// marshalCodexSnapshot encodes a snapshot.
func marshalCodexSnapshot(snap codexSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validCodexConfig reports whether the bounds are usable.
func validCodexConfig(cfg CodexConfig) bool {
	return cfg.MaxCreatures > 0 && cfg.MaxRegions > 0 && cfg.MaxEntries > 0 && cfg.MaxKillsPerEntry > 0
}
