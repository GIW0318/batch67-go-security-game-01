package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the set bonus index.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSetUndefined    = errors.New("set is not defined")
	ErrSetExists       = errors.New("set definition already exists")
	ErrSetLimit        = errors.New("set definition capacity reached")
	ErrItemUndefined   = errors.New("item is not defined")
	ErrItemExists      = errors.New("item definition already exists")
	ErrItemLimit       = errors.New("item definition capacity reached")
	ErrPlayerLimit     = errors.New("player capacity reached")
	ErrWornLimit       = errors.New("worn item capacity reached")
	ErrSlotEmpty       = errors.New("slot is empty")
	ErrPiecesShort     = errors.New("not enough set pieces")
	ErrAlreadyActive   = errors.New("set bonus is already active")
	ErrNotActive       = errors.New("set bonus is not active")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Slots accepted by the index.
const (
	SlotHead    = "head"
	SlotChest   = "chest"
	SlotHands   = "hands"
	SlotLegs    = "legs"
	SlotFeet    = "feet"
	SlotWaist   = "waist"
	SlotWeapon  = "weapon"
	SlotOffhand = "offhand"
)

// slotNames is lexicographically ordered. Iterating this order also produces
// the required ascending slot view without sorting the eight-slot hot path.
var slotNames = []string{
	SlotChest,
	SlotFeet,
	SlotHands,
	SlotHead,
	SlotLegs,
	SlotOffhand,
	SlotWaist,
	SlotWeapon,
}

var (
	slotIndexByName = make(map[string]int, len(slotNames))
	validSlots      = make(map[string]struct{}, len(slotNames))
)

func init() {
	for index, name := range slotNames {
		slotIndexByName[name] = index
		validSlots[name] = struct{}{}
	}
}

// Config bounds one set bonus index.
type Config struct {
	MaxSets     int // set definitions that may be registered
	MaxItems    int // item definitions that may be registered
	MaxPlayers  int // players that may hold worn items or activations
	MaxWorn     int // worn item records across all players
	MaxPieces   int // highest piece count a set definition may declare
	PurgeBudget int // activations one purge pass may remove
}

// SetBonus is one threshold of a set definition. Reaching Required worn pieces
// of the set grants the listed bonus values.
type SetBonus struct {
	Required int
	Attack   int
	Defense  int
}

// SetDef is one registered set definition. Bonuses are ordered by ascending
// Required value.
type SetDef struct {
	SetID   string
	Bonuses []SetBonus
}

// Item is one registered item definition.
type Item struct {
	ItemID string
	SetID  string
	Slot   string
}

// EquippedItem is the visible state of one worn item.
type EquippedItem struct {
	PlayerID string
	ItemID   string
	SetID    string
	Slot     string
	Revision uint64
}

// Activation is the visible state of one active set bonus.
type Activation struct {
	PlayerID string
	SetID    string
	Pieces   int
	Attack   int
	Defense  int
	Cycle    uint64
	Revision uint64
}

// ActivationReceipt is the outcome of one accepted activation.
type ActivationReceipt struct {
	PlayerID string
	SetID    string
	Pieces   int
	Attack   int
	Defense  int
	Cycle    uint64
	Revision uint64
}

// BonusTotal is the sum of the active set bonuses of one player.
type BonusTotal struct {
	PlayerID string
	Attack   int
	Defense  int
	Sets     int
}

// SlotSummary is the index summary of one equipment slot.
type SlotSummary struct {
	Slot     string
	Occupied int // players wearing an item in the slot
	Sets     int // distinct sets represented in the slot
}

// IndexStats counts the activity of one index.
type IndexStats struct {
	Sets        int
	Items       int
	Players     int
	Worn        int
	Activations int
	Purged      int64
	Rejected    int64
	Generation  uint64
}

// PurgeReport is the outcome of one bounded purge pass over activations.
type PurgeReport struct {
	Cycle      uint64
	Removed    int // activations removed by this pass
	Retained   int // activations still active after the pass
	BudgetLeft int
	Generation uint64
}

// CompactionReport is the outcome of one compaction pass.
type CompactionReport struct {
	PlayersBefore int
	PlayersAfter  int
	Removed       int // player journals released by this pass
	Generation    uint64
}

type wornKey struct {
	playerID string
	slot     uint8
}

type activationKey struct {
	playerID string
	setID    string
}

type wornRecord struct {
	itemID   string
	setID    string
	revision uint64
}

// activationRecord stores the locked bonus and two intrusive orders: the
// global cycle/FIFO purge order and the per-player activation list.
type activationRecord struct {
	Activation
	seq uint64

	queuePrev *activationRecord
	queueNext *activationRecord

	playerPrev *activationRecord
	playerNext *activationRecord
}

// playerState is the compact per-player journal. The eight-bit mask represents
// the eight accepted slots; all worn payloads live in the global worn table.
type playerState struct {
	slotMask        uint8
	activationCount int
	bonusAttack     int
	bonusDefense    int
	activationHead  *activationRecord
	activationTail  *activationRecord
}

// InventorySetBonusIndex arbitrates set definitions, item definitions, the
// per-player slot occupancy index, the per-set piece counts and the active set
// bonus ledger.
type InventorySetBonusIndex struct {
	cfg Config

	mu            sync.Mutex
	generation    uint64
	cycle         uint64
	revision      uint64
	activationSeq uint64

	sets  map[string]SetDef
	items map[string]Item

	players     map[string]*playerState
	worn        map[wornKey]wornRecord
	activations map[activationKey]*activationRecord

	slotOccupancy  map[string]int
	slotSets       map[string]map[string]int
	setActivations map[string]int
	emptyPlayers   map[string]struct{}

	queueHead *activationRecord
	queueTail *activationRecord

	stats IndexStats
}

// NewInventorySetBonusIndex builds a usable, empty index with the given bounds.
// The index starts at generation 1, cycle 0 and revision 0.
func NewInventorySetBonusIndex(cfg Config) *InventorySetBonusIndex {
	return &InventorySetBonusIndex{
		cfg:            cfg,
		generation:     1,
		sets:           make(map[string]SetDef),
		items:          make(map[string]Item),
		players:        make(map[string]*playerState),
		worn:           make(map[wornKey]wornRecord),
		activations:    make(map[activationKey]*activationRecord),
		slotOccupancy:  make(map[string]int),
		slotSets:       make(map[string]map[string]int),
		setActivations: make(map[string]int),
		emptyPlayers:   make(map[string]struct{}),
		stats:          IndexStats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxSets > 0 &&
		cfg.MaxItems > 0 &&
		cfg.MaxPlayers > 0 &&
		cfg.MaxWorn > 0 &&
		cfg.MaxPieces > 0 &&
		cfg.PurgeBudget > 0
}

func knownSlot(slot string) bool {
	_, ok := validSlots[slot]
	return ok
}

func cloneSetDef(def SetDef) SetDef {
	def.Bonuses = append([]SetBonus(nil), def.Bonuses...)
	return def
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (x *InventorySetBonusIndex) rejectLocked(err error) error {
	x.stats.Rejected++
	return err
}

func (x *InventorySetBonusIndex) bumpRevisionLocked() uint64 {
	x.revision++
	return x.revision
}

func (x *InventorySetBonusIndex) adjustSlotSetLocked(slot, setID string, delta int) {
	counts := x.slotSets[slot]
	if counts == nil {
		counts = make(map[string]int)
		x.slotSets[slot] = counts
	}
	count := counts[setID] + delta
	if count <= 0 {
		delete(counts, setID)
		return
	}
	counts[setID] = count
}

func (x *InventorySetBonusIndex) appendQueueLocked(record *activationRecord) {
	if x.queueTail == nil {
		x.queueHead = record
		x.queueTail = record
		return
	}
	x.queueTail.queueNext = record
	record.queuePrev = x.queueTail
	x.queueTail = record
}

func (x *InventorySetBonusIndex) unlinkQueueLocked(record *activationRecord) {
	if record.queuePrev != nil {
		record.queuePrev.queueNext = record.queueNext
	} else if x.queueHead == record {
		x.queueHead = record.queueNext
	}
	if record.queueNext != nil {
		record.queueNext.queuePrev = record.queuePrev
	} else if x.queueTail == record {
		x.queueTail = record.queuePrev
	}
	record.queuePrev = nil
	record.queueNext = nil
}

func appendPlayerActivationLocked(state *playerState, record *activationRecord) {
	if state.activationTail == nil {
		state.activationHead = record
		state.activationTail = record
		return
	}
	state.activationTail.playerNext = record
	record.playerPrev = state.activationTail
	state.activationTail = record
}

func unlinkPlayerActivationLocked(state *playerState, record *activationRecord) {
	if record.playerPrev != nil {
		record.playerPrev.playerNext = record.playerNext
	} else if state.activationHead == record {
		state.activationHead = record.playerNext
	}
	if record.playerNext != nil {
		record.playerNext.playerPrev = record.playerPrev
	} else if state.activationTail == record {
		state.activationTail = record.playerPrev
	}
	record.playerPrev = nil
	record.playerNext = nil
}

func bonusForPieces(set SetDef, pieces int) (attack int, defense int) {
	for _, bonus := range set.Bonuses {
		if bonus.Required > pieces {
			break
		}
		attack += bonus.Attack
		defense += bonus.Defense
	}
	return attack, defense
}

func (x *InventorySetBonusIndex) pieceCountLocked(playerID, setID string) int {
	state := x.players[playerID]
	if state == nil {
		return 0
	}
	count := 0
	for slotIndex := range slotNames {
		if state.slotMask&(1<<uint(slotIndex)) == 0 {
			continue
		}
		key := wornKey{playerID: playerID, slot: uint8(slotIndex)}
		if x.worn[key].setID == setID {
			count++
		}
	}
	return count
}

func wornView(playerID string, key wornKey, record wornRecord) EquippedItem {
	return EquippedItem{
		PlayerID: playerID,
		ItemID:   record.itemID,
		SetID:    record.setID,
		Slot:     slotNames[key.slot],
		Revision: record.revision,
	}
}

// Config returns the bounds the index was built with.
func (x *InventorySetBonusIndex) Config() Config {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cfg
}

// Configure replaces the bounds without touching set definitions, item
// definitions, worn items or activations. A bound that is not positive is
// rejected and leaves the configuration unchanged. Existing state above a
// narrowed bound is retained; only new growth is blocked.
func (x *InventorySetBonusIndex) Configure(cfg Config) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !validConfig(cfg) {
		return x.rejectLocked(ErrInvalidArgument)
	}
	x.cfg = cfg
	return nil
}

// Generation reports the current index generation.
func (x *InventorySetBonusIndex) Generation() uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.generation
}

// Cycle reports the current bonus cycle.
func (x *InventorySetBonusIndex) Cycle() uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cycle
}

// AdvanceCycle moves the index to the next bonus cycle and returns it.
func (x *InventorySetBonusIndex) AdvanceCycle() uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.cycle++
	return x.cycle
}

// Stats returns the counters of the index.
func (x *InventorySetBonusIndex) Stats() IndexStats {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.stats.Sets = len(x.sets)
	x.stats.Items = len(x.items)
	x.stats.Players = len(x.players)
	x.stats.Worn = len(x.worn)
	x.stats.Activations = len(x.activations)
	x.stats.Generation = x.generation
	return x.stats
}

// DefineSet registers one set definition. The identifier must not be empty, the
// bonus list must not be empty, every threshold must be positive and strictly
// ascending, every threshold must not exceed MaxPieces and the bonus values
// must not be negative. Registering a set does not advance the revision.
func (x *InventorySetBonusIndex) DefineSet(def SetDef) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	if def.SetID == "" || len(def.Bonuses) == 0 {
		return x.rejectLocked(ErrInvalidArgument)
	}
	previous := 0
	for _, bonus := range def.Bonuses {
		if bonus.Required <= 0 || bonus.Required > x.cfg.MaxPieces ||
			bonus.Attack < 0 || bonus.Defense < 0 || bonus.Required <= previous {
			return x.rejectLocked(ErrInvalidArgument)
		}
		previous = bonus.Required
	}
	if _, exists := x.sets[def.SetID]; exists {
		return x.rejectLocked(ErrSetExists)
	}
	if len(x.sets) >= x.cfg.MaxSets {
		return x.rejectLocked(ErrSetLimit)
	}
	x.sets[def.SetID] = cloneSetDef(def)
	return nil
}

// Set reports one registered set definition.
func (x *InventorySetBonusIndex) Set(setID string) (SetDef, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	def, ok := x.sets[setID]
	if !ok {
		return SetDef{}, false
	}
	return cloneSetDef(def), true
}

// Sets reports every registered set definition in ascending identifier order.
func (x *InventorySetBonusIndex) Sets() []SetDef {
	x.mu.Lock()
	defer x.mu.Unlock()
	keys := sortedKeys(x.sets)
	result := make([]SetDef, 0, len(keys))
	for _, setID := range keys {
		result = append(result, cloneSetDef(x.sets[setID]))
	}
	return result
}

// DefineItem registers one item definition against an existing set.
func (x *InventorySetBonusIndex) DefineItem(item Item) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	if item.ItemID == "" {
		return x.rejectLocked(ErrInvalidArgument)
	}
	if _, ok := x.sets[item.SetID]; !ok {
		return x.rejectLocked(ErrSetUndefined)
	}
	if !knownSlot(item.Slot) {
		return x.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := x.items[item.ItemID]; exists {
		return x.rejectLocked(ErrItemExists)
	}
	if len(x.items) >= x.cfg.MaxItems {
		return x.rejectLocked(ErrItemLimit)
	}
	x.items[item.ItemID] = Item{ItemID: item.ItemID, SetID: item.SetID, Slot: item.Slot}
	return nil
}

// Item reports one registered item definition.
func (x *InventorySetBonusIndex) Item(itemID string) (Item, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	item, ok := x.items[itemID]
	return item, ok
}

// Items reports every registered item definition in ascending identifier order.
func (x *InventorySetBonusIndex) Items() []Item {
	x.mu.Lock()
	defer x.mu.Unlock()
	keys := sortedKeys(x.items)
	result := make([]Item, 0, len(keys))
	for _, itemID := range keys {
		result = append(result, x.items[itemID])
	}
	return result
}

// ItemsInSet reports the item definitions of one set in ascending identifier
// order.
func (x *InventorySetBonusIndex) ItemsInSet(setID string) []Item {
	x.mu.Lock()
	defer x.mu.Unlock()
	result := make([]Item, 0)
	for _, item := range x.items {
		if item.SetID == setID {
			result = append(result, item)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ItemID < result[j].ItemID })
	return result
}

// ItemSlots reports the item definitions registered for one slot in ascending
// identifier order.
func (x *InventorySetBonusIndex) ItemSlots(slot string) []Item {
	x.mu.Lock()
	defer x.mu.Unlock()
	result := make([]Item, 0)
	for _, item := range x.items {
		if item.Slot == slot {
			result = append(result, item)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ItemID < result[j].ItemID })
	return result
}

// Equip puts one item on one player. A worn item in the same slot is replaced.
// An accepted equip advances the revision.
func (x *InventorySetBonusIndex) Equip(playerID, itemID string) (EquippedItem, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	if playerID == "" || itemID == "" {
		return EquippedItem{}, x.rejectLocked(ErrInvalidArgument)
	}
	item, ok := x.items[itemID]
	if !ok {
		return EquippedItem{}, x.rejectLocked(ErrItemUndefined)
	}
	slotIndex, ok := slotIndexByName[item.Slot]
	if !ok {
		return EquippedItem{}, x.rejectLocked(ErrInvalidArgument)
	}

	key := wornKey{playerID: playerID, slot: uint8(slotIndex)}
	state := x.players[playerID]
	old, replacing := x.worn[key]

	if !replacing {
		if state == nil && len(x.players) >= x.cfg.MaxPlayers {
			return EquippedItem{}, x.rejectLocked(ErrPlayerLimit)
		}
		if len(x.worn) >= x.cfg.MaxWorn {
			return EquippedItem{}, x.rejectLocked(ErrWornLimit)
		}
		if state == nil {
			state = &playerState{}
			x.players[playerID] = state
		}
		delete(x.emptyPlayers, playerID)
		state.slotMask |= 1 << uint(slotIndex)
		x.slotOccupancy[item.Slot]++
		x.adjustSlotSetLocked(item.Slot, item.SetID, 1)
	} else {
		x.adjustSlotSetLocked(item.Slot, old.setID, -1)
		x.adjustSlotSetLocked(item.Slot, item.SetID, 1)
	}

	revision := x.bumpRevisionLocked()
	record := wornRecord{itemID: item.ItemID, setID: item.SetID, revision: revision}
	x.worn[key] = record
	return wornView(playerID, key, record), nil
}

// Unequip removes the item one player wears in one slot. An empty slot and a
// player without worn items are rejected. An accepted unequip advances the
// revision.
func (x *InventorySetBonusIndex) Unequip(playerID, slot string) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	if playerID == "" {
		return x.rejectLocked(ErrInvalidArgument)
	}
	slotIndex, ok := slotIndexByName[slot]
	if !ok {
		return x.rejectLocked(ErrInvalidArgument)
	}
	state := x.players[playerID]
	if state == nil {
		return x.rejectLocked(ErrSlotEmpty)
	}
	key := wornKey{playerID: playerID, slot: uint8(slotIndex)}
	worn, ok := x.worn[key]
	if !ok {
		return x.rejectLocked(ErrSlotEmpty)
	}

	x.adjustSlotSetLocked(slot, worn.setID, -1)
	delete(x.worn, key)
	state.slotMask &^= 1 << uint(slotIndex)
	if occupied := x.slotOccupancy[slot] - 1; occupied > 0 {
		x.slotOccupancy[slot] = occupied
	} else {
		delete(x.slotOccupancy, slot)
	}
	x.bumpRevisionLocked()

	if state.slotMask == 0 && state.activationCount == 0 {
		x.emptyPlayers[playerID] = struct{}{}
	}
	return nil
}

// Worn reports every worn item of one player in ascending slot order.
func (x *InventorySetBonusIndex) Worn(playerID string) []EquippedItem {
	x.mu.Lock()
	defer x.mu.Unlock()
	state := x.players[playerID]
	if state == nil || state.slotMask == 0 {
		return []EquippedItem{}
	}
	result := make([]EquippedItem, 0, len(slotNames))
	for slotIndex := range slotNames {
		if state.slotMask&(1<<uint(slotIndex)) == 0 {
			continue
		}
		key := wornKey{playerID: playerID, slot: uint8(slotIndex)}
		result = append(result, wornView(playerID, key, x.worn[key]))
	}
	return result
}

// WornInSlot reports the item one player wears in one slot.
func (x *InventorySetBonusIndex) WornInSlot(playerID, slot string) (EquippedItem, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	slotIndex, ok := slotIndexByName[slot]
	if !ok {
		return EquippedItem{}, false
	}
	key := wornKey{playerID: playerID, slot: uint8(slotIndex)}
	record, ok := x.worn[key]
	if !ok {
		return EquippedItem{}, false
	}
	return wornView(playerID, key, record), true
}

// PieceCount reports how many worn items of one set one player holds. The
// index has only eight slots, so this is a constant bounded scan.
func (x *InventorySetBonusIndex) PieceCount(playerID, setID string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.pieceCountLocked(playerID, setID)
}

// Activate locks the full bonus of one set onto one player.
func (x *InventorySetBonusIndex) Activate(playerID, setID string) (ActivationReceipt, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	if playerID == "" || setID == "" {
		return ActivationReceipt{}, x.rejectLocked(ErrInvalidArgument)
	}
	set, ok := x.sets[setID]
	if !ok {
		return ActivationReceipt{}, x.rejectLocked(ErrSetUndefined)
	}
	pieces := x.pieceCountLocked(playerID, setID)
	highestRequired := set.Bonuses[len(set.Bonuses)-1].Required
	if pieces < highestRequired {
		return ActivationReceipt{}, x.rejectLocked(ErrPiecesShort)
	}
	key := activationKey{playerID: playerID, setID: setID}
	if _, exists := x.activations[key]; exists {
		return ActivationReceipt{}, x.rejectLocked(ErrAlreadyActive)
	}
	state := x.players[playerID]
	if state == nil {
		return ActivationReceipt{}, x.rejectLocked(ErrPiecesShort)
	}

	attack, defense := bonusForPieces(set, pieces)
	revision := x.bumpRevisionLocked()
	activation := Activation{
		PlayerID: playerID,
		SetID:    setID,
		Pieces:   pieces,
		Attack:   attack,
		Defense:  defense,
		Cycle:    x.cycle,
		Revision: revision,
	}
	record := &activationRecord{Activation: activation, seq: x.activationSeq + 1}
	x.activationSeq++
	x.activations[key] = record
	x.appendQueueLocked(record)
	appendPlayerActivationLocked(state, record)

	state.bonusAttack += attack
	state.bonusDefense += defense
	state.activationCount++
	x.setActivations[setID]++
	delete(x.emptyPlayers, playerID)

	return ActivationReceipt{
		PlayerID: playerID,
		SetID:    setID,
		Pieces:   pieces,
		Attack:   attack,
		Defense:  defense,
		Cycle:    activation.Cycle,
		Revision: revision,
	}, nil
}

// Deactivate removes one active set bonus from one player. An inactive set is
// rejected. An accepted deactivation advances the revision.
func (x *InventorySetBonusIndex) Deactivate(playerID, setID string) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	if playerID == "" || setID == "" {
		return x.rejectLocked(ErrInvalidArgument)
	}
	key := activationKey{playerID: playerID, setID: setID}
	if _, ok := x.activations[key]; !ok {
		return x.rejectLocked(ErrNotActive)
	}
	x.removeActivationLocked(playerID, setID)
	x.bumpRevisionLocked()
	return nil
}

func (x *InventorySetBonusIndex) removeActivationLocked(playerID, setID string) {
	key := activationKey{playerID: playerID, setID: setID}
	record := x.activations[key]
	if record == nil {
		return
	}
	delete(x.activations, key)
	x.unlinkQueueLocked(record)

	if count := x.setActivations[setID] - 1; count > 0 {
		x.setActivations[setID] = count
	} else {
		delete(x.setActivations, setID)
	}

	state := x.players[playerID]
	if state != nil {
		unlinkPlayerActivationLocked(state, record)
		state.bonusAttack -= record.Attack
		state.bonusDefense -= record.Defense
		state.activationCount--
		if state.slotMask == 0 && state.activationCount == 0 {
			x.emptyPlayers[playerID] = struct{}{}
		}
	}
}

// Activation reports the active bonus of one player and one set.
func (x *InventorySetBonusIndex) Activation(playerID, setID string) (Activation, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	record, ok := x.activations[activationKey{playerID: playerID, setID: setID}]
	if !ok {
		return Activation{}, false
	}
	return record.Activation, true
}

// PlayerActivations reports every active set bonus of one player in ascending
// set identifier order.
func (x *InventorySetBonusIndex) PlayerActivations(playerID string) []Activation {
	x.mu.Lock()
	defer x.mu.Unlock()
	state := x.players[playerID]
	if state == nil || state.activationCount == 0 {
		return []Activation{}
	}
	result := make([]Activation, 0, state.activationCount)
	for record := state.activationHead; record != nil; record = record.playerNext {
		result = append(result, record.Activation)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].SetID < result[j].SetID })
	return result
}

// PlayerBonus reports the summed attack and defense of every active set bonus
// of one player.
func (x *InventorySetBonusIndex) PlayerBonus(playerID string) (BonusTotal, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	state := x.players[playerID]
	if state == nil || state.activationCount == 0 {
		return BonusTotal{}, false
	}
	return BonusTotal{
		PlayerID: playerID,
		Attack:   state.bonusAttack,
		Defense:  state.bonusDefense,
		Sets:     state.activationCount,
	}, true
}

// SetActivationCount reports how many players currently have one set active.
func (x *InventorySetBonusIndex) SetActivationCount(setID string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.setActivations[setID]
}

// SlotOccupancy reports how many players wear an item in one slot.
func (x *InventorySetBonusIndex) SlotOccupancy(slot string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.slotOccupancy[slot]
}

// SlotSummary reports the player and set counts of one slot.
func (x *InventorySetBonusIndex) SlotSummary(slot string) SlotSummary {
	x.mu.Lock()
	defer x.mu.Unlock()
	return SlotSummary{
		Slot:     slot,
		Occupied: x.slotOccupancy[slot],
		Sets:     len(x.slotSets[slot]),
	}
}

// Purge removes at most PurgeBudget active set bonuses whose cycle is older
// than the given cycle, oldest first. A pass that removes nothing leaves the
// generation unchanged.
func (x *InventorySetBonusIndex) Purge(cycle uint64) (PurgeReport, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	budget := x.cfg.PurgeBudget
	removed := 0
	for removed < budget && x.queueHead != nil {
		record := x.queueHead
		if record.Cycle >= cycle {
			break
		}
		playerID := record.PlayerID
		setID := record.SetID
		x.removeActivationLocked(playerID, setID)
		removed++
		x.stats.Purged++
	}

	if removed > 0 {
		x.generation++
	}
	return PurgeReport{
		Cycle:      cycle,
		Removed:    removed,
		Retained:   len(x.activations),
		BudgetLeft: budget - removed,
		Generation: x.generation,
	}, nil
}

// Compact releases every player journal that holds neither a worn item nor an
// active set bonus. Worn items and activations of live players are preserved.
// A pass that removes anything advances the generation.
func (x *InventorySetBonusIndex) Compact() (CompactionReport, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	before := len(x.players)
	removed := 0
	for playerID := range x.emptyPlayers {
		state := x.players[playerID]
		if state != nil && state.slotMask == 0 && state.activationCount == 0 {
			delete(x.players, playerID)
			removed++
		}
		delete(x.emptyPlayers, playerID)
	}
	after := len(x.players)
	if removed > 0 {
		x.generation++
	}
	return CompactionReport{
		PlayersBefore: before,
		PlayersAfter:  after,
		Removed:       removed,
		Generation:    x.generation,
	}, nil
}

const (
	snapshotMagic   = "GSBSET01"
	snapshotVersion = uint16(1)
)

type snapshotWriter struct {
	buffer []byte
}

func (w *snapshotWriter) u16(value uint16) {
	w.buffer = binary.BigEndian.AppendUint16(w.buffer, value)
}

func (w *snapshotWriter) u64(value uint64) {
	w.buffer = binary.BigEndian.AppendUint64(w.buffer, value)
}

func (w *snapshotWriter) i64(value int64) {
	w.u64(uint64(value))
}

func (w *snapshotWriter) string(value string) {
	w.u64(uint64(len(value)))
	w.buffer = append(w.buffer, value...)
}

type snapshotReader struct {
	buffer []byte
	pos    int
	failed bool
}

func (r *snapshotReader) read(count int) []byte {
	if r.failed || count < 0 || r.pos+count > len(r.buffer) {
		r.failed = true
		return nil
	}
	value := r.buffer[r.pos : r.pos+count]
	r.pos += count
	return value
}

func (r *snapshotReader) u16() uint16 {
	value := r.read(2)
	if value == nil {
		return 0
	}
	return binary.BigEndian.Uint16(value)
}

func (r *snapshotReader) u64() uint64 {
	value := r.read(8)
	if value == nil {
		return 0
	}
	return binary.BigEndian.Uint64(value)
}

func (r *snapshotReader) i64() int64 {
	return int64(r.u64())
}

func (r *snapshotReader) string() string {
	length := r.u64()
	if r.failed || length > uint64(len(r.buffer)-r.pos) {
		r.failed = true
		return ""
	}
	value := r.read(int(length))
	if value == nil {
		return ""
	}
	return string(value)
}

func writeSnapshotConfig(w *snapshotWriter, cfg Config) {
	w.i64(int64(cfg.MaxSets))
	w.i64(int64(cfg.MaxItems))
	w.i64(int64(cfg.MaxPlayers))
	w.i64(int64(cfg.MaxWorn))
	w.i64(int64(cfg.MaxPieces))
	w.i64(int64(cfg.PurgeBudget))
}

func readSnapshotConfig(r *snapshotReader) Config {
	return Config{
		MaxSets:     int(r.i64()),
		MaxItems:    int(r.i64()),
		MaxPlayers:  int(r.i64()),
		MaxWorn:     int(r.i64()),
		MaxPieces:   int(r.i64()),
		PurgeBudget: int(r.i64()),
	}
}

// Snapshot exports the complete index as an opaque, checksummed binary payload.
func (x *InventorySetBonusIndex) Snapshot() ([]byte, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	w := &snapshotWriter{}
	w.u64(x.generation)
	w.u64(x.cycle)
	w.u64(x.revision)
	w.u64(x.activationSeq)
	writeSnapshotConfig(w, x.cfg)
	w.i64(x.stats.Rejected)
	w.i64(x.stats.Purged)

	setIDs := sortedKeys(x.sets)
	w.u64(uint64(len(setIDs)))
	for _, setID := range setIDs {
		setDef := x.sets[setID]
		w.string(setDef.SetID)
		w.u64(uint64(len(setDef.Bonuses)))
		for _, bonus := range setDef.Bonuses {
			w.i64(int64(bonus.Required))
			w.i64(int64(bonus.Attack))
			w.i64(int64(bonus.Defense))
		}
	}

	itemIDs := sortedKeys(x.items)
	w.u64(uint64(len(itemIDs)))
	for _, itemID := range itemIDs {
		item := x.items[itemID]
		w.string(item.ItemID)
		w.string(item.SetID)
		w.string(item.Slot)
	}

	playerIDs := sortedKeys(x.players)
	w.u64(uint64(len(playerIDs)))
	for _, playerID := range playerIDs {
		state := x.players[playerID]
		w.string(playerID)

		wornRecords := make([]struct {
			slot   string
			record wornRecord
		}, 0, len(slotNames))
		pieceCounts := make(map[string]int)
		for slotIndex, slotName := range slotNames {
			if state.slotMask&(1<<uint(slotIndex)) == 0 {
				continue
			}
			key := wornKey{playerID: playerID, slot: uint8(slotIndex)}
			record := x.worn[key]
			wornRecords = append(wornRecords, struct {
				slot   string
				record wornRecord
			}{slot: slotName, record: record})
			pieceCounts[record.setID]++
		}
		w.u64(uint64(len(wornRecords)))
		for _, entry := range wornRecords {
			w.string(entry.slot)
			w.string(entry.record.itemID)
			w.string(entry.record.setID)
			w.u64(entry.record.revision)
		}

		pieceSetIDs := sortedKeys(pieceCounts)
		w.u64(uint64(len(pieceSetIDs)))
		for _, setID := range pieceSetIDs {
			w.string(setID)
			w.i64(int64(pieceCounts[setID]))
		}

		activationRecords := make([]*activationRecord, 0, state.activationCount)
		for record := state.activationHead; record != nil; record = record.playerNext {
			activationRecords = append(activationRecords, record)
		}
		sort.Slice(activationRecords, func(i, j int) bool {
			return activationRecords[i].SetID < activationRecords[j].SetID
		})
		w.u64(uint64(len(activationRecords)))
		for _, record := range activationRecords {
			activation := record.Activation
			w.string(activation.PlayerID)
			w.string(activation.SetID)
			w.i64(int64(activation.Pieces))
			w.i64(int64(activation.Attack))
			w.i64(int64(activation.Defense))
			w.u64(activation.Cycle)
			w.u64(activation.Revision)
			w.u64(record.seq)
		}
	}

	frame := make([]byte, 0, len(snapshotMagic)+2+8+len(w.buffer)+4)
	frame = append(frame, snapshotMagic...)
	frame = binary.BigEndian.AppendUint16(frame, snapshotVersion)
	frame = binary.BigEndian.AppendUint64(frame, uint64(len(w.buffer)))
	frame = append(frame, w.buffer...)
	checksum := crc32.ChecksumIEEE(frame)
	frame = binary.BigEndian.AppendUint32(frame, checksum)
	return frame, nil
}

func decodeSnapshot(data []byte) (decoded *InventorySetBonusIndex, err error) {
	defer func() {
		if recover() != nil {
			decoded = nil
			err = ErrBadSnapshot
		}
	}()
	headerSize := len(snapshotMagic) + 2 + 8
	if len(data) < headerSize+4 || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	version := binary.BigEndian.Uint16(data[len(snapshotMagic) : len(snapshotMagic)+2])
	if version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	bodyLength := binary.BigEndian.Uint64(data[len(snapshotMagic)+2 : headerSize])
	if uint64(len(data)) != uint64(headerSize)+bodyLength+4 {
		return nil, ErrBadSnapshot
	}
	expectedChecksum := binary.BigEndian.Uint32(data[len(data)-4:])
	if crc32.ChecksumIEEE(data[:len(data)-4]) != expectedChecksum {
		return nil, ErrBadSnapshot
	}

	reader := &snapshotReader{buffer: data[headerSize : headerSize+int(bodyLength)]}
	generation := reader.u64()
	cycle := reader.u64()
	revision := reader.u64()
	activationSeq := reader.u64()
	cfg := readSnapshotConfig(reader)
	rejected := reader.i64()
	purged := reader.i64()
	if reader.failed || !validConfig(cfg) || generation == 0 {
		return nil, ErrBadSnapshot
	}

	x := NewInventorySetBonusIndex(cfg)
	x.generation = generation
	x.cycle = cycle
	x.revision = revision
	x.activationSeq = activationSeq
	x.stats.Rejected = rejected
	x.stats.Purged = purged

	setCount := reader.u64()
	if reader.failed || setCount > uint64(cfg.MaxSets) {
		return nil, ErrBadSnapshot
	}
	for i := uint64(0); i < setCount; i++ {
		setID := reader.string()
		bonusCount := reader.u64()
		if reader.failed || setID == "" || len(x.sets) >= cfg.MaxSets || bonusCount == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := x.sets[setID]; exists {
			return nil, ErrBadSnapshot
		}
		var bonusList []SetBonus
		previousRequired := 0
		for j := uint64(0); j < bonusCount; j++ {
			required := int(reader.i64())
			attack := int(reader.i64())
			defense := int(reader.i64())
			if reader.failed || required <= 0 || required > cfg.MaxPieces ||
				required <= previousRequired || attack < 0 || defense < 0 {
				return nil, ErrBadSnapshot
			}
			previousRequired = required
			bonusList = append(bonusList, SetBonus{Required: required, Attack: attack, Defense: defense})
		}
		x.sets[setID] = SetDef{SetID: setID, Bonuses: bonusList}
	}

	itemCount := reader.u64()
	if reader.failed || itemCount > uint64(cfg.MaxItems) {
		return nil, ErrBadSnapshot
	}
	for i := uint64(0); i < itemCount; i++ {
		itemID := reader.string()
		setID := reader.string()
		slot := reader.string()
		if reader.failed || itemID == "" || len(x.items) >= cfg.MaxItems {
			return nil, ErrBadSnapshot
		}
		if _, exists := x.items[itemID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, ok := x.sets[setID]; !ok || !knownSlot(slot) {
			return nil, ErrBadSnapshot
		}
		x.items[itemID] = Item{ItemID: itemID, SetID: setID, Slot: slot}
	}

	playerCount := reader.u64()
	if reader.failed || playerCount > uint64(cfg.MaxPlayers) {
		return nil, ErrBadSnapshot
	}

	totalWorn := 0
	totalActivations := 0
	seenSequence := make(map[uint64]struct{})
	var orderedRecords []*activationRecord

	for i := uint64(0); i < playerCount; i++ {
		playerID := reader.string()
		if reader.failed || playerID == "" || len(x.players) >= cfg.MaxPlayers {
			return nil, ErrBadSnapshot
		}
		if _, exists := x.players[playerID]; exists {
			return nil, ErrBadSnapshot
		}
		state := &playerState{}
		x.players[playerID] = state
		expectedPieces := make(map[string]int)

		wornCount := reader.u64()
		if reader.failed {
			return nil, ErrBadSnapshot
		}
		for j := uint64(0); j < wornCount; j++ {
			slot := reader.string()
			itemID := reader.string()
			setID := reader.string()
			revisionValue := reader.u64()
			slotIndex, slotOK := slotIndexByName[slot]
			item, itemOK := x.items[itemID]
			if reader.failed || !slotOK || !itemOK || item.SetID != setID || item.Slot != slot {
				return nil, ErrBadSnapshot
			}
			key := wornKey{playerID: playerID, slot: uint8(slotIndex)}
			if _, exists := x.worn[key]; exists {
				return nil, ErrBadSnapshot
			}
			x.worn[key] = wornRecord{itemID: itemID, setID: setID, revision: revisionValue}
			state.slotMask |= 1 << uint(slotIndex)
			x.slotOccupancy[slot]++
			x.adjustSlotSetLocked(slot, setID, 1)
			expectedPieces[setID]++
			totalWorn++
		}

		pieceCount := reader.u64()
		if reader.failed {
			return nil, ErrBadSnapshot
		}
		encodedPieces := make(map[string]int)
		for j := uint64(0); j < pieceCount; j++ {
			setID := reader.string()
			count := int(reader.i64())
			if reader.failed || count <= 0 {
				return nil, ErrBadSnapshot
			}
			if _, ok := x.sets[setID]; !ok || expectedPieces[setID] != count {
				return nil, ErrBadSnapshot
			}
			if _, exists := encodedPieces[setID]; exists {
				return nil, ErrBadSnapshot
			}
			encodedPieces[setID] = count
		}
		if len(encodedPieces) != len(expectedPieces) {
			return nil, ErrBadSnapshot
		}

		activationCount := reader.u64()
		if reader.failed {
			return nil, ErrBadSnapshot
		}
		for j := uint64(0); j < activationCount; j++ {
			activationPlayer := reader.string()
			setID := reader.string()
			pieces := int(reader.i64())
			attack := int(reader.i64())
			defense := int(reader.i64())
			activationCycle := reader.u64()
			activationRevision := reader.u64()
			sequence := reader.u64()
			if reader.failed || activationPlayer != playerID || pieces <= 0 {
				return nil, ErrBadSnapshot
			}
			setDef, ok := x.sets[setID]
			if !ok {
				return nil, ErrBadSnapshot
			}
			expectedAttack, expectedDefense := bonusForPieces(setDef, pieces)
			if attack != expectedAttack || defense != expectedDefense {
				return nil, ErrBadSnapshot
			}
			key := activationKey{playerID: playerID, setID: setID}
			if _, exists := x.activations[key]; exists {
				return nil, ErrBadSnapshot
			}
			if _, exists := seenSequence[sequence]; exists {
				return nil, ErrBadSnapshot
			}
			seenSequence[sequence] = struct{}{}

			record := &activationRecord{
				Activation: Activation{
					PlayerID: activationPlayer,
					SetID:    setID,
					Pieces:   pieces,
					Attack:   attack,
					Defense:  defense,
					Cycle:    activationCycle,
					Revision: activationRevision,
				},
				seq: sequence,
			}
			x.activations[key] = record
			appendPlayerActivationLocked(state, record)
			state.bonusAttack += attack
			state.bonusDefense += defense
			state.activationCount++
			x.setActivations[setID]++
			totalActivations++
			orderedRecords = append(orderedRecords, record)
		}

		if state.slotMask == 0 && state.activationCount == 0 {
			x.emptyPlayers[playerID] = struct{}{}
		}
	}

	if reader.failed || reader.pos != len(reader.buffer) || totalWorn > cfg.MaxWorn {
		return nil, ErrBadSnapshot
	}

	sort.Slice(orderedRecords, func(i, j int) bool {
		return orderedRecords[i].seq < orderedRecords[j].seq
	})
	for _, record := range orderedRecords {
		x.appendQueueLocked(record)
	}
	return x, nil
}

// Restore replaces the whole index state with one snapshot atomically. A
// malformed payload is rejected and leaves the current index untouched.
func (x *InventorySetBonusIndex) Restore(data []byte) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	x.cfg = restored.cfg
	x.generation = restored.generation
	x.cycle = restored.cycle
	x.revision = restored.revision
	x.activationSeq = restored.activationSeq
	x.sets = restored.sets
	x.items = restored.items
	x.players = restored.players
	x.worn = restored.worn
	x.activations = restored.activations
	x.slotOccupancy = restored.slotOccupancy
	x.slotSets = restored.slotSets
	x.setActivations = restored.setActivations
	x.emptyPlayers = restored.emptyPlayers
	x.queueHead = restored.queueHead
	x.queueTail = restored.queueTail
	x.stats.Rejected = restored.stats.Rejected
	x.stats.Purged = restored.stats.Purged
	x.stats.Generation = x.generation
	return nil
}
