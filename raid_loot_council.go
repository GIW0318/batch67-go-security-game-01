package task

import (
	"encoding/json"
	"errors"
	"math/bits"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the loot council.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrRaidUndefined   = errors.New("raid is not defined")
	ErrRaidExists      = errors.New("raid already exists")
	ErrRaidLimit       = errors.New("raid capacity reached")
	ErrRaidClosed      = errors.New("raid is closed")
	ErrPlayerLimit     = errors.New("player capacity reached")
	ErrPlayerMissing   = errors.New("player is not on the raid roster")
	ErrCouncilExists   = errors.New("council member already exists")
	ErrCouncilMissing  = errors.New("council member not found")
	ErrCouncilLimit    = errors.New("council capacity reached")
	ErrDropUndefined   = errors.New("drop is not defined")
	ErrDropExists      = errors.New("drop already exists")
	ErrDropLimit       = errors.New("drop capacity reached")
	ErrDropExpired     = errors.New("drop has expired")
	ErrAwardLimit      = errors.New("award capacity reached")
	ErrAlreadyAwarded  = errors.New("drop has already been awarded")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	snapshotMagic   = "gsb/batch67-go-game-raid-loot-council"
	snapshotVersion = 1
)

var errSnapshotState = errors.New("snapshot state is inconsistent")

// Config bounds one loot council.
type Config struct {
	MaxRaids    int // raids that may be created
	MaxDrops    int // drops that may be registered
	MaxPlayers  int // distinct players that may appear on raid rosters
	MaxCouncil  int // loot council members
	MaxAwards   int // award records
	AwardBudget int // drops one expiry pass may inspect
}

// RaidRecord is the visible state of one raid.
type RaidRecord struct {
	RaidID string
	Roster int // players on the roster
	Drops  int // drop entries currently retained for the raid
	Awards int // accepted awards
	Cycle  uint64
	Closed bool
}

// DropRecord is the visible state of one loot drop.
type DropRecord struct {
	DropID   string
	RaidID   string
	ItemID   string
	Awarded  bool
	Expired  bool
	Cycle    uint64
	Revision uint64
}

// AwardRecord is one immutable loot award.
type AwardRecord struct {
	DropID   string
	RaidID   string
	ItemID   string
	PlayerID string
	Cycle    uint64
	Sequence uint64
}

// AwardReceipt is the outcome of one accepted award.
type AwardReceipt struct {
	DropID   string
	RaidID   string
	ItemID   string
	PlayerID string
	Cycle    uint64
	Sequence uint64
}

// CouncilStats counts the activity of one council.
type CouncilStats struct {
	Raids      int
	Drops      int
	Awards     int
	Council    int
	Players    int
	Expired    int64
	Rejected   int64
	Generation uint64
}

// ReconcileReport is the outcome of one bounded expiry pass.
type ReconcileReport struct {
	Cycle      uint64
	Examined   int // closed-raid drops inspected by this pass
	Expired    int // inspected drops moved to the expired state
	Retained   int // closed-raid unawarded drops still waiting
	BudgetLeft int
	Generation uint64
}

// CompactionReport is the outcome of one compaction pass.
type CompactionReport struct {
	EntriesBefore int
	EntriesAfter  int
	Dropped       int // expired drops removed
	Generation    uint64
}

// raidEntry is the internal state of one raid: its roster set, its retained
// drops and its award count.
type raidEntry struct {
	record RaidRecord
	roster map[string]struct{}
	drops  map[string]*dropEntry
}

// dropEntry is one drop together with its position in registration order.
type dropEntry struct {
	record      DropRecord
	registerPos int
}

// awardEntry is retained for the documented internal ledger shape.
type awardEntry struct {
	record AwardRecord
}

type snapshotPayload struct {
	Magic      string         `json:"magic"`
	Version    int            `json:"version"`
	Config     Config         `json:"config"`
	Generation uint64         `json:"generation"`
	Cycle      uint64         `json:"cycle"`
	Revision   uint64         `json:"revision"`
	Sequence   uint64         `json:"sequence"`
	Rejected   int64          `json:"rejected"`
	Expired    int64          `json:"expired"`
	Raids      []snapshotRaid `json:"raids"`
	Council    []string       `json:"council"`
	Drops      []DropRecord   `json:"drops"`
	DropOrder  []string       `json:"dropOrder"`
	Awards     []AwardRecord  `json:"awards"`
}

type snapshotRaid struct {
	Record RaidRecord `json:"record"`
	Roster []string   `json:"roster"`
}

type restoredLedger struct {
	cfg           Config
	generation    uint64
	cycle         uint64
	revision      uint64
	sequence      uint64
	rejected      int64
	expired       int64
	raids         map[string]*raidEntry
	drops         map[string]*dropEntry
	awards        []AwardRecord
	awardByDrop   map[string]uint64
	playerAwards  map[string][]uint64
	itemAwards    map[string][]uint64
	raidAwards    map[string][]uint64
	council       map[string]struct{}
	players       map[string]struct{}
	registerOrder []*dropEntry
	expiryBits    []uint64
	closedPending int
}

// RaidLootCouncil arbitrates raids, rosters, drops, single-shot loot awards and
// the award index that keeps per-player and per-item totals available without
// rescanning the ledger.
type RaidLootCouncil struct {
	cfg Config

	mu         sync.Mutex
	generation uint64
	cycle      uint64
	revision   uint64
	sequence   uint64

	raids         map[string]*raidEntry
	drops         map[string]*dropEntry
	awardLedger   []AwardRecord
	awardByDrop   map[string]uint64
	playerAwards  map[string][]uint64
	itemAwards    map[string][]uint64
	raidAwards    map[string][]uint64
	council       map[string]struct{}
	players       map[string]struct{}
	registerOrder []*dropEntry
	expiryBits    []uint64
	closedPending int
	stats         CouncilStats
}

// NewRaidLootCouncil builds a usable, empty council with the given bounds. The
// council starts at generation 1, cycle 0, revision 0 and sequence 0.
func NewRaidLootCouncil(cfg Config) *RaidLootCouncil {
	return &RaidLootCouncil{
		cfg:          cfg,
		generation:   1,
		raids:        make(map[string]*raidEntry),
		drops:        make(map[string]*dropEntry),
		awardByDrop:  make(map[string]uint64),
		playerAwards: make(map[string][]uint64),
		itemAwards:   make(map[string][]uint64),
		raidAwards:   make(map[string][]uint64),
		council:      make(map[string]struct{}),
		players:      make(map[string]struct{}),
		stats:        CouncilStats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxRaids > 0 &&
		cfg.MaxDrops > 0 &&
		cfg.MaxPlayers > 0 &&
		cfg.MaxCouncil > 0 &&
		cfg.MaxAwards > 0 &&
		cfg.AwardBudget > 0
}

func (c *RaidLootCouncil) rejectLocked(err error) error {
	c.stats.Rejected++
	return err
}

func sortedStringSet(set map[string]struct{}) []string {
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func sortedDropRecords(records []DropRecord) []DropRecord {
	sort.Slice(records, func(i, j int) bool {
		return records[i].DropID < records[j].DropID
	})
	return records
}

func expiryBitSet(words []uint64, pos int) bool {
	if pos < 0 {
		return false
	}
	word := pos >> 6
	if word >= len(words) {
		return false
	}
	return words[word]&(uint64(1)<<uint(pos&63)) != 0
}

func expirySetBit(words []uint64, pos int) []uint64 {
	word := pos >> 6
	if word >= len(words) {
		words = append(words, make([]uint64, word+1-len(words))...)
	}
	words[word] |= uint64(1) << uint(pos&63)
	return words
}

func expiryClearBit(words []uint64, pos int) {
	word := pos >> 6
	if word < len(words) {
		words[word] &^= uint64(1) << uint(pos&63)
	}
}

func expiryNextSetBit(words []uint64, start int) (int, bool) {
	if start < 0 {
		start = 0
	}
	wordIndex := start >> 6
	if wordIndex >= len(words) {
		return 0, false
	}
	word := words[wordIndex] &^ (uint64(1)<<uint(start&63) - 1)
	for {
		if word != 0 {
			return wordIndex*64 + bits.TrailingZeros64(word), true
		}
		wordIndex++
		if wordIndex >= len(words) {
			return 0, false
		}
		word = words[wordIndex]
	}
}

func (c *RaidLootCouncil) rebuildExpiryIndexLocked() {
	c.expiryBits = make([]uint64, (len(c.registerOrder)+63)/64)
	c.closedPending = 0
	for pos, drop := range c.registerOrder {
		drop.registerPos = pos
		raid := c.raids[drop.record.RaidID]
		if raid != nil && raid.record.Closed && !drop.record.Awarded && !drop.record.Expired {
			c.expiryBits[pos>>6] |= uint64(1) << uint(pos&63)
			c.closedPending++
		}
	}
}

func awardRecordsForSequences(ledger []AwardRecord, sequences []uint64) []AwardRecord {
	if len(sequences) == 0 {
		return nil
	}
	result := make([]AwardRecord, 0, len(sequences))
	for _, sequence := range sequences {
		result = append(result, ledger[sequence-1])
	}
	return result
}

// Config returns the bounds the council was built with.
func (c *RaidLootCouncil) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds without touching raids, rosters, drops, awards
// or council membership. A bound that is not positive is rejected and leaves
// the configuration unchanged. Existing state above a narrowed bound is
// retained; only new growth is blocked.
func (c *RaidLootCouncil) Configure(cfg Config) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validConfig(cfg) {
		return c.rejectLocked(ErrInvalidArgument)
	}
	c.cfg = cfg
	return nil
}

// Generation reports the current award index generation.
func (c *RaidLootCouncil) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Cycle reports the current loot cycle.
func (c *RaidLootCouncil) Cycle() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cycle
}

// AdvanceCycle moves the council to the next loot cycle and returns it.
func (c *RaidLootCouncil) AdvanceCycle() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cycle++
	return c.cycle
}

// Stats returns the counters of the council.
func (c *RaidLootCouncil) Stats() CouncilStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Raids = len(c.raids)
	stats.Drops = len(c.drops)
	stats.Awards = len(c.awardLedger)
	stats.Council = len(c.council)
	stats.Players = len(c.players)
	stats.Generation = c.generation
	return stats
}

// CreateRaid creates one raid with a roster. The raid identifier and the roster
// must not be empty, roster entries must not be empty or duplicated, the raid
// capacity and the player capacity must not be exceeded and the identifier must
// not already exist.
func (c *RaidLootCouncil) CreateRaid(raidID string, roster []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if raidID == "" || len(roster) == 0 {
		return c.rejectLocked(ErrInvalidArgument)
	}
	rosterSet := make(map[string]struct{}, len(roster))
	for _, playerID := range roster {
		if playerID == "" {
			return c.rejectLocked(ErrInvalidArgument)
		}
		if _, duplicated := rosterSet[playerID]; duplicated {
			return c.rejectLocked(ErrInvalidArgument)
		}
		rosterSet[playerID] = struct{}{}
	}
	if _, exists := c.raids[raidID]; exists {
		return c.rejectLocked(ErrRaidExists)
	}
	if len(c.raids) >= c.cfg.MaxRaids {
		return c.rejectLocked(ErrRaidLimit)
	}
	newPlayers := 0
	for playerID := range rosterSet {
		if _, known := c.players[playerID]; !known {
			newPlayers++
		}
	}
	if newPlayers > 0 && len(c.players)+newPlayers > c.cfg.MaxPlayers {
		return c.rejectLocked(ErrPlayerLimit)
	}

	raid := &raidEntry{
		record: RaidRecord{
			RaidID: raidID,
			Roster: len(rosterSet),
			Cycle:  c.cycle,
		},
		roster: rosterSet,
		drops:  make(map[string]*dropEntry),
	}
	c.raids[raidID] = raid
	for playerID := range rosterSet {
		c.players[playerID] = struct{}{}
	}
	return nil
}

// Raid reports one raid record.
func (c *RaidLootCouncil) Raid(raidID string) (RaidRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	raid, ok := c.raids[raidID]
	if !ok {
		return RaidRecord{}, false
	}
	return raid.record, true
}

// Raids reports every raid record in ascending identifier order.
func (c *RaidLootCouncil) Raids() []RaidRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]RaidRecord, 0, len(c.raids))
	for _, raid := range c.raids {
		result = append(result, raid.record)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].RaidID < result[j].RaidID
	})
	return result
}

// Roster reports the roster of one raid in ascending identifier order.
func (c *RaidLootCouncil) Roster(raidID string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	raid, ok := c.raids[raidID]
	if !ok {
		return nil
	}
	return sortedStringSet(raid.roster)
}

// CloseRaid closes one raid. Closing an unknown raid and closing a closed raid
// are rejected. A closed raid accepts no new drops; drops registered before the
// close can still be awarded.
func (c *RaidLootCouncil) CloseRaid(raidID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	raid, ok := c.raids[raidID]
	if !ok {
		return c.rejectLocked(ErrRaidUndefined)
	}
	if raid.record.Closed {
		return c.rejectLocked(ErrRaidClosed)
	}

	raid.record.Closed = true
	for _, drop := range raid.drops {
		if !drop.record.Awarded && !drop.record.Expired &&
			!expiryBitSet(c.expiryBits, drop.registerPos) {
			c.expiryBits = expirySetBit(c.expiryBits, drop.registerPos)
			c.closedPending++
		}
	}
	return nil
}

// AddCouncilMember adds one player to the loot council. The identifier must not
// be empty, the capacity must not be exceeded and the player must not already
// be a member.
func (c *RaidLootCouncil) AddCouncilMember(playerID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if playerID == "" {
		return c.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := c.council[playerID]; exists {
		return c.rejectLocked(ErrCouncilExists)
	}
	if len(c.council) >= c.cfg.MaxCouncil {
		return c.rejectLocked(ErrCouncilLimit)
	}
	c.council[playerID] = struct{}{}
	return nil
}

// RemoveCouncilMember removes one player from the loot council. A player that
// is not a member is rejected.
func (c *RaidLootCouncil) RemoveCouncilMember(playerID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.council[playerID]; !exists {
		return c.rejectLocked(ErrCouncilMissing)
	}
	delete(c.council, playerID)
	return nil
}

// CouncilMembers reports the loot council in ascending identifier order.
func (c *RaidLootCouncil) CouncilMembers() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return sortedStringSet(c.council)
}

// CouncilSize reports how many players sit on the loot council.
func (c *RaidLootCouncil) CouncilSize() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.council)
}

// IsCouncilMember reports whether one player sits on the loot council.
func (c *RaidLootCouncil) IsCouncilMember(playerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.council[playerID]
	return ok
}

// RegisterDrop registers one drop for one open raid. The raid must exist and be
// open, the drop identifier and item identifier must not be empty, the drop
// identifier must not already exist and the drop capacity must not be exceeded.
// An accepted drop captures the current cycle and advances the revision.
func (c *RaidLootCouncil) RegisterDrop(raidID, dropID, itemID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if raidID == "" || dropID == "" || itemID == "" {
		return c.rejectLocked(ErrInvalidArgument)
	}
	raid, ok := c.raids[raidID]
	if !ok {
		return c.rejectLocked(ErrRaidUndefined)
	}
	if raid.record.Closed {
		return c.rejectLocked(ErrRaidClosed)
	}
	if _, exists := c.drops[dropID]; exists {
		return c.rejectLocked(ErrDropExists)
	}
	if len(c.drops) >= c.cfg.MaxDrops {
		return c.rejectLocked(ErrDropLimit)
	}

	c.revision++
	drop := &dropEntry{
		record: DropRecord{
			DropID:   dropID,
			RaidID:   raidID,
			ItemID:   itemID,
			Cycle:    c.cycle,
			Revision: c.revision,
		},
		registerPos: len(c.registerOrder),
	}
	c.drops[dropID] = drop
	raid.drops[dropID] = drop
	c.registerOrder = append(c.registerOrder, drop)
	raid.record.Drops++
	return nil
}

// Drop reports one drop record, including awarded and expired drops that were
// not compacted yet.
func (c *RaidLootCouncil) Drop(dropID string) (DropRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	drop, ok := c.drops[dropID]
	if !ok {
		return DropRecord{}, false
	}
	return drop.record, true
}

// RaidDrops reports the drops of one raid in ascending identifier order.
func (c *RaidLootCouncil) RaidDrops(raidID string) []DropRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	raid, ok := c.raids[raidID]
	if !ok {
		return nil
	}
	result := make([]DropRecord, 0, len(raid.drops))
	for _, drop := range raid.drops {
		result = append(result, drop.record)
	}
	return sortedDropRecords(result)
}

// Drops reports every live drop in ascending identifier order.
func (c *RaidLootCouncil) Drops() []DropRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]DropRecord, 0, len(c.drops))
	for _, drop := range c.drops {
		result = append(result, drop.record)
	}
	return sortedDropRecords(result)
}

// Award hands one drop to one player exactly once. The drop and player
// identifiers must not be empty, the drop must exist, must not be awarded or
// expired, the player must be on the raid roster and the award capacity must
// not be exceeded. An accepted award appends one immutable award record, moves
// the drop to awarded, advances the revision and the award sequence and updates
// the raised award counters.
func (c *RaidLootCouncil) Award(dropID, playerID string) (AwardReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if dropID == "" || playerID == "" {
		return AwardReceipt{}, c.rejectLocked(ErrInvalidArgument)
	}
	drop, ok := c.drops[dropID]
	if !ok {
		return AwardReceipt{}, c.rejectLocked(ErrDropUndefined)
	}
	if drop.record.Awarded {
		return AwardReceipt{}, c.rejectLocked(ErrAlreadyAwarded)
	}
	if drop.record.Expired {
		return AwardReceipt{}, c.rejectLocked(ErrDropExpired)
	}
	raid, ok := c.raids[drop.record.RaidID]
	if !ok {
		return AwardReceipt{}, c.rejectLocked(ErrRaidUndefined)
	}
	if _, onRoster := raid.roster[playerID]; !onRoster {
		return AwardReceipt{}, c.rejectLocked(ErrPlayerMissing)
	}
	if len(c.awardLedger) >= c.cfg.MaxAwards {
		return AwardReceipt{}, c.rejectLocked(ErrAwardLimit)
	}

	c.sequence++
	c.revision++
	record := AwardRecord{
		DropID:   drop.record.DropID,
		RaidID:   drop.record.RaidID,
		ItemID:   drop.record.ItemID,
		PlayerID: playerID,
		Cycle:    c.cycle,
		Sequence: c.sequence,
	}

	drop.record.Awarded = true
	drop.record.Revision = c.revision
	c.awardLedger = append(c.awardLedger, record)
	c.awardByDrop[dropID] = c.sequence
	c.playerAwards[playerID] = append(c.playerAwards[playerID], c.sequence)
	c.itemAwards[drop.record.ItemID] = append(c.itemAwards[drop.record.ItemID], c.sequence)
	c.raidAwards[drop.record.RaidID] = append(c.raidAwards[drop.record.RaidID], c.sequence)
	raid.record.Awards++

	if raid.record.Closed && expiryBitSet(c.expiryBits, drop.registerPos) {
		expiryClearBit(c.expiryBits, drop.registerPos)
		c.closedPending--
	}

	return AwardReceipt(record), nil
}

// AwardRecord reports the award record of one drop.
func (c *RaidLootCouncil) AwardRecord(dropID string) (AwardRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sequence, ok := c.awardByDrop[dropID]
	if !ok || sequence == 0 || int(sequence-1) >= len(c.awardLedger) {
		return AwardRecord{}, false
	}
	return c.awardLedger[sequence-1], true
}

// PlayerAwards reports the awards of one player in award sequence order.
func (c *RaidLootCouncil) PlayerAwards(playerID string) []AwardRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return awardRecordsForSequences(c.awardLedger, c.playerAwards[playerID])
}

// RaidAwards reports the awards of one raid in award sequence order.
func (c *RaidLootCouncil) RaidAwards(raidID string) []AwardRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return awardRecordsForSequences(c.awardLedger, c.raidAwards[raidID])
}

// ItemAwards reports the awards of one item in award sequence order.
func (c *RaidLootCouncil) ItemAwards(itemID string) []AwardRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return awardRecordsForSequences(c.awardLedger, c.itemAwards[itemID])
}

// AwardCount reports how many awards one drop has received, which is zero or
// one.
func (c *RaidLootCouncil) AwardCount(dropID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.awardByDrop[dropID]; ok {
		return 1
	}
	return 0
}

// PlayerAwardTotal reports how many awards one player has received.
func (c *RaidLootCouncil) PlayerAwardTotal(playerID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.playerAwards[playerID])
}

// ItemAwardTotal reports how many awards one item has received.
func (c *RaidLootCouncil) ItemAwardTotal(itemID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.itemAwards[itemID])
}

// RaidAwardTotal reports how many awards one raid has handed out.
func (c *RaidLootCouncil) RaidAwardTotal(raidID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.raidAwards[raidID])
}

// Reconcile expires at most AwardBudget unawarded drops of closed raids, oldest
// first, whose cycle is older than the given cycle. Drops of open raids are
// never expired. A pass that expires nothing leaves the generation unchanged.
func (c *RaidLootCouncil) Reconcile(cycle uint64) (ReconcileReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	budget := c.cfg.AwardBudget
	if budget < 0 {
		budget = 0
	}
	report := ReconcileReport{
		Cycle:      cycle,
		BudgetLeft: budget,
		Generation: c.generation,
		Retained:   c.closedPending,
	}

	examined := 0
	searchFrom := 0
	for examined < budget {
		position, found := expiryNextSetBit(c.expiryBits, searchFrom)
		if !found {
			break
		}
		drop := c.registerOrder[position]
		if drop.record.Cycle >= cycle {
			break
		}
		raid := c.raids[drop.record.RaidID]
		if drop.record.Awarded || drop.record.Expired || raid == nil || !raid.record.Closed {
			expiryClearBit(c.expiryBits, position)
			searchFrom = position + 1
			continue
		}

		drop.record.Expired = true
		expiryClearBit(c.expiryBits, position)
		c.closedPending--
		c.stats.Expired++
		examined++
		searchFrom = position + 1
	}

	if examined > 0 {
		c.generation++
		c.stats.Generation = c.generation
	}
	report.Examined = examined
	report.Expired = examined
	report.Retained = c.closedPending
	report.BudgetLeft = budget - examined
	report.Generation = c.generation
	return report, nil
}

// Compact removes every expired drop and keeps awarded drops and award records.
// Raid drop counters follow the removals. A pass that removes anything advances
// the generation.
func (c *RaidLootCouncil) Compact() (CompactionReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	before := len(c.drops)
	removedIDs := make([]string, 0)
	for dropID, drop := range c.drops {
		if drop.record.Expired {
			removedIDs = append(removedIDs, dropID)
		}
	}

	for _, dropID := range removedIDs {
		drop := c.drops[dropID]
		delete(c.drops, dropID)
		if raid, ok := c.raids[drop.record.RaidID]; ok {
			delete(raid.drops, dropID)
			raid.record.Drops--
		}
	}

	if len(removedIDs) > 0 {
		keptOrder := make([]*dropEntry, 0, len(c.registerOrder)-len(removedIDs))
		for _, drop := range c.registerOrder {
			if _, retained := c.drops[drop.record.DropID]; retained {
				keptOrder = append(keptOrder, drop)
			}
		}
		c.registerOrder = keptOrder
		c.rebuildExpiryIndexLocked()
		c.generation++
		c.stats.Generation = c.generation
	}

	return CompactionReport{
		EntriesBefore: before,
		EntriesAfter:  len(c.drops),
		Dropped:       len(removedIDs),
		Generation:    c.generation,
	}, nil
}

// Snapshot exports the council as opaque bytes.
func (c *RaidLootCouncil) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	payload := snapshotPayload{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     c.cfg,
		Generation: c.generation,
		Cycle:      c.cycle,
		Revision:   c.revision,
		Sequence:   c.sequence,
		Rejected:   c.stats.Rejected,
		Expired:    c.stats.Expired,
		Council:    sortedStringSet(c.council),
		DropOrder:  make([]string, 0, len(c.registerOrder)),
		Awards:     append([]AwardRecord(nil), c.awardLedger...),
	}

	payload.Raids = make([]snapshotRaid, 0, len(c.raids))
	for _, raid := range c.raids {
		payload.Raids = append(payload.Raids, snapshotRaid{
			Record: raid.record,
			Roster: sortedStringSet(raid.roster),
		})
	}
	payload.Drops = make([]DropRecord, 0, len(c.drops))
	for _, drop := range c.drops {
		payload.Drops = append(payload.Drops, drop.record)
	}
	for _, drop := range c.registerOrder {
		payload.DropOrder = append(payload.DropOrder, drop.record.DropID)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func buildRestoredLedger(payload *snapshotPayload) (*restoredLedger, error) {
	if !validConfig(payload.Config) || payload.Generation == 0 {
		return nil, errSnapshotState
	}
	if payload.Rejected < 0 || payload.Expired < 0 || payload.Sequence != uint64(len(payload.Awards)) {
		return nil, errSnapshotState
	}
	if payload.Revision < payload.Sequence {
		return nil, errSnapshotState
	}

	state := &restoredLedger{
		cfg:          payload.Config,
		generation:   payload.Generation,
		cycle:        payload.Cycle,
		revision:     payload.Revision,
		sequence:     payload.Sequence,
		rejected:     payload.Rejected,
		expired:      payload.Expired,
		raids:        make(map[string]*raidEntry, len(payload.Raids)),
		drops:        make(map[string]*dropEntry, len(payload.Drops)),
		awards:       append([]AwardRecord(nil), payload.Awards...),
		awardByDrop:  make(map[string]uint64, len(payload.Awards)),
		playerAwards: make(map[string][]uint64),
		itemAwards:   make(map[string][]uint64),
		raidAwards:   make(map[string][]uint64),
		council:      make(map[string]struct{}, len(payload.Council)),
		players:      make(map[string]struct{}),
	}

	for _, snapshotRaid := range payload.Raids {
		record := snapshotRaid.Record
		if record.RaidID == "" || record.Roster != len(snapshotRaid.Roster) || record.Drops < 0 || record.Awards < 0 {
			return nil, errSnapshotState
		}
		if _, exists := state.raids[record.RaidID]; exists {
			return nil, errSnapshotState
		}
		if len(snapshotRaid.Roster) == 0 {
			return nil, errSnapshotState
		}
		roster := make(map[string]struct{}, len(snapshotRaid.Roster))
		for _, playerID := range snapshotRaid.Roster {
			if playerID == "" {
				return nil, errSnapshotState
			}
			if _, duplicated := roster[playerID]; duplicated {
				return nil, errSnapshotState
			}
			roster[playerID] = struct{}{}
			state.players[playerID] = struct{}{}
		}
		state.raids[record.RaidID] = &raidEntry{
			record: record,
			roster: roster,
			drops:  make(map[string]*dropEntry),
		}
	}

	for _, playerID := range payload.Council {
		if playerID == "" {
			return nil, errSnapshotState
		}
		if _, exists := state.council[playerID]; exists {
			return nil, errSnapshotState
		}
		state.council[playerID] = struct{}{}
	}

	for _, record := range payload.Drops {
		if record.DropID == "" || record.RaidID == "" || record.ItemID == "" {
			return nil, errSnapshotState
		}
		if _, exists := state.drops[record.DropID]; exists {
			return nil, errSnapshotState
		}
		raid, ok := state.raids[record.RaidID]
		if !ok {
			return nil, errSnapshotState
		}
		if record.Awarded && record.Expired {
			return nil, errSnapshotState
		}
		if record.Cycle > payload.Cycle || record.Revision == 0 || record.Revision > payload.Revision {
			return nil, errSnapshotState
		}
		drop := &dropEntry{record: record}
		state.drops[record.DropID] = drop
		raid.drops[record.DropID] = drop
	}

	if len(payload.DropOrder) != len(payload.Drops) {
		return nil, errSnapshotState
	}
	state.registerOrder = make([]*dropEntry, 0, len(payload.DropOrder))
	orderedDrops := make(map[string]struct{}, len(payload.DropOrder))
	for position, dropID := range payload.DropOrder {
		drop, ok := state.drops[dropID]
		if !ok {
			return nil, errSnapshotState
		}
		if _, duplicated := orderedDrops[dropID]; duplicated {
			return nil, errSnapshotState
		}
		orderedDrops[dropID] = struct{}{}
		drop.registerPos = position
		state.registerOrder = append(state.registerOrder, drop)
	}

	raidAwardCounts := make(map[string]int, len(state.raids))
	for index, record := range payload.Awards {
		expectedSequence := uint64(index + 1)
		if record.Sequence != expectedSequence || record.DropID == "" || record.RaidID == "" ||
			record.ItemID == "" || record.PlayerID == "" || record.Cycle > payload.Cycle {
			return nil, errSnapshotState
		}
		drop, ok := state.drops[record.DropID]
		if !ok || !drop.record.Awarded {
			return nil, errSnapshotState
		}
		if drop.record.RaidID != record.RaidID || drop.record.ItemID != record.ItemID {
			return nil, errSnapshotState
		}
		raid := state.raids[record.RaidID]
		if raid == nil {
			return nil, errSnapshotState
		}
		if _, onRoster := raid.roster[record.PlayerID]; !onRoster {
			return nil, errSnapshotState
		}
		if _, exists := state.awardByDrop[record.DropID]; exists {
			return nil, errSnapshotState
		}
		state.awardByDrop[record.DropID] = record.Sequence
		state.playerAwards[record.PlayerID] = append(state.playerAwards[record.PlayerID], record.Sequence)
		state.itemAwards[record.ItemID] = append(state.itemAwards[record.ItemID], record.Sequence)
		state.raidAwards[record.RaidID] = append(state.raidAwards[record.RaidID], record.Sequence)
		raidAwardCounts[record.RaidID]++
	}

	for dropID, drop := range state.drops {
		_, hasAward := state.awardByDrop[dropID]
		if drop.record.Awarded != hasAward {
			return nil, errSnapshotState
		}
	}
	for raidID, raid := range state.raids {
		if raid.record.Drops != len(raid.drops) || raid.record.Awards != raidAwardCounts[raidID] {
			return nil, errSnapshotState
		}
	}

	state.expiryBits = make([]uint64, (len(state.registerOrder)+63)/64)
	for position, drop := range state.registerOrder {
		raid := state.raids[drop.record.RaidID]
		if raid.record.Closed && !drop.record.Awarded && !drop.record.Expired {
			state.expiryBits[position>>6] |= uint64(1) << uint(position&63)
			state.closedPending++
		}
	}
	return state, nil
}

// Restore replaces the whole council state with one snapshot atomically. A
// malformed or inconsistent payload is rejected and the live ledger is left
// untouched.
func (c *RaidLootCouncil) Restore(payload []byte) error {
	var payloadData snapshotPayload
	if len(payload) == 0 || json.Unmarshal(payload, &payloadData) != nil ||
		payloadData.Magic != snapshotMagic || payloadData.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	state, err := buildRestoredLedger(&payloadData)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = state.cfg
	c.generation = state.generation
	c.cycle = state.cycle
	c.revision = state.revision
	c.sequence = state.sequence
	c.raids = state.raids
	c.drops = state.drops
	c.awardLedger = state.awards
	c.awardByDrop = state.awardByDrop
	c.playerAwards = state.playerAwards
	c.itemAwards = state.itemAwards
	c.raidAwards = state.raidAwards
	c.council = state.council
	c.players = state.players
	c.registerOrder = state.registerOrder
	c.expiryBits = state.expiryBits
	c.closedPending = state.closedPending
	c.stats = CouncilStats{
		Rejected:   state.rejected,
		Expired:    state.expired,
		Generation: state.generation,
	}
	return nil
}
