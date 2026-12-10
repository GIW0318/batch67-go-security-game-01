package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the enchant ledger.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrMaterialUndefined = errors.New("material is not defined")
	ErrMaterialExists    = errors.New("material already exists")
	ErrMaterialShort     = errors.New("material balance is too low")
	ErrMaterialLimit     = errors.New("material capacity reached")
	ErrItemExists        = errors.New("item already exists")
	ErrItemMissing       = errors.New("item not found")
	ErrItemLimit         = errors.New("item capacity reached")
	ErrItemState         = errors.New("item is not in a usable state")
	ErrLevelLimit        = errors.New("enchant level limit reached")
	ErrAttributeLimit    = errors.New("attribute capacity reached")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// EnchantConfig bounds one enchant ledger.
type EnchantConfig struct {
	MaxItems      int // live items the ledger may hold
	MaxMaterials  int // material definitions the ledger may hold
	MaxLevel      int // enchant levels one item may reach
	MaxAttributes int // distinct attributes one item may hold
	CompactBudget int // entries one compaction pass may inspect
}

// EnchantMaterial is one registered enchant material.
type EnchantMaterial struct {
	MaterialID string
	Attribute  string
	Value      int // attribute value one enchant adds
	Cost       int // units consumed by one enchant
}

// AttributeValue is one named attribute amount.
type AttributeValue struct {
	Name  string
	Value int
}

// EnchantItemRequest registers one item with its base attributes.
type EnchantItemRequest struct {
	ItemID         string
	PlayerID       string
	BaseAttributes []AttributeValue
}

// EnchantedItem is the visible state of one item.
type EnchantedItem struct {
	ItemID     string
	PlayerID   string
	Level      int
	Revision   uint64
	Attributes []AttributeValue
}

// MaterialHolding is one material balance held by a player.
type MaterialHolding struct {
	MaterialID string
	Units      int
}

// EnchantReceipt is the outcome of one accepted enchant.
type EnchantReceipt struct {
	ItemID     string
	PlayerID   string
	MaterialID string
	Consumed   int
	Level      int
	Revision   uint64
	Attributes []AttributeValue
}

// EnchantCompactionReport is the outcome of one compaction pass.
type EnchantCompactionReport struct {
	EntriesBefore    int
	EntriesAfter     int
	Dropped          int // dismantled items purged
	MaterialsDropped int // zero material balances removed
	Generation       uint64
}

// EnchantStats counts the activity of one enchant ledger.
type EnchantStats struct {
	Items      int
	Players    int
	Materials  int
	Attributes int // distinct attribute names held by the index
	Grants     int64
	Enchants   int64
	Removals   int64
	Dismantled int64
	Rejected   int64
	Generation uint64
}

// enchantEntry is one item plus the application order needed to roll back the
// last enchant.
type enchantEntry struct {
	item    EnchantedItem
	applied []AttributeValue
	removed bool
}

// balanceKey names one player/material balance row.
type balanceKey struct {
	player   string
	material string
}

// attributeRank is one row of the shared attribute index. Ranks for an
// attribute are kept sorted by item id, so threshold queries stream results
// in ascending item order without sorting and value updates stay local.
type attributeRank struct {
	itemID string
	value  int
}

// snapshotMagic prefixes every ledger snapshot.
const snapshotMagic = "ENCHLEDG"

// snapshotVersion is the supported snapshot encoding version.
const snapshotVersion = 1

// snapDTO is the opaque, serializable representation of the whole ledger.
type snapDTO struct {
	Version    int
	Cfg        EnchantConfig
	Generation uint64
	Revision   uint64
	Stats      EnchantStats

	Materials []EnchantMaterial
	Balances  []snapBalance
	Items     []snapItem

	TombQueue []string
	ZeroQueue []snapKey
}

type snapBalance struct {
	Player   string
	Material string
	Units    int
}

type snapKey struct {
	Player   string
	Material string
}

type snapItem struct {
	ID         string
	Player     string
	Level      int
	Revision   uint64
	Attributes []AttributeValue
	Applied    []AttributeValue
	Removed    bool
}

// InventoryEnchantLedger arbitrates material definitions and balances, item
// registration, enchant and rollback actions, and the attribute index shared
// by the enchant and query paths.
//
// Every mutating command validates and commits inside one critical section,
// so a single Enchant call performs exactly one balance deduction and one
// attribute application even when callers race on the same item.
type InventoryEnchantLedger struct {
	cfg EnchantConfig

	mu          sync.Mutex
	generation  uint64
	revision    uint64
	materials   map[string]EnchantMaterial
	balances    map[balanceKey]int
	items       map[string]*enchantEntry
	attrIndex   map[string][]attributeRank
	playerOrder map[string][]string

	// tombQueue is the FIFO of dismantled item ids awaiting purge.
	tombQueue []string
	// zeroQueue is the FIFO of player/material rows that reached zero and
	// zeroPending deduplicates rows already waiting in the queue.
	zeroQueue   []balanceKey
	zeroPending map[balanceKey]struct{}

	stats EnchantStats
}

// NewInventoryEnchantLedger builds a usable, empty ledger with the given
// bounds. The ledger starts at generation 1 and revision 0.
func NewInventoryEnchantLedger(cfg EnchantConfig) *InventoryEnchantLedger {
	return &InventoryEnchantLedger{
		cfg:         cfg,
		generation:  1,
		materials:   make(map[string]EnchantMaterial),
		balances:    make(map[balanceKey]int),
		items:       make(map[string]*enchantEntry),
		attrIndex:   make(map[string][]attributeRank),
		playerOrder: make(map[string][]string),
		zeroPending: make(map[balanceKey]struct{}),
		stats:       EnchantStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *InventoryEnchantLedger) Config() EnchantConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds without touching materials, balances, items or
// the attribute index. Every bound must be positive. A successful
// configuration advances the generation.
func (l *InventoryEnchantLedger) Configure(cfg EnchantConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(cfg) {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	return nil
}

// Generation reports the current index generation.
func (l *InventoryEnchantLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Stats returns the counters of the ledger.
func (l *InventoryEnchantLedger) Stats() EnchantStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	stats := l.stats
	stats.Generation = l.generation
	return stats
}

// DefineMaterial registers one enchant material. The identifier and attribute
// must not be empty, the value and cost must be positive, the identifier must
// not already be registered and the definition capacity must not be reached.
// DefineMaterial does not advance the revision.
func (l *InventoryEnchantLedger) DefineMaterial(material EnchantMaterial) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if material.MaterialID == "" || material.Attribute == "" ||
		material.Value <= 0 || material.Cost <= 0 {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	if _, exists := l.materials[material.MaterialID]; exists {
		l.stats.Rejected++
		return ErrMaterialExists
	}
	if len(l.materials) >= l.cfg.MaxMaterials {
		l.stats.Rejected++
		return ErrMaterialLimit
	}
	l.materials[material.MaterialID] = material
	l.stats.Materials = len(l.materials)
	return nil
}

// Material reports one registered material definition.
func (l *InventoryEnchantLedger) Material(materialID string) (EnchantMaterial, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	material, ok := l.materials[materialID]
	return material, ok
}

// Materials reports every registered material in ascending identifier order.
func (l *InventoryEnchantLedger) Materials() []EnchantMaterial {
	l.mu.Lock()
	defer l.mu.Unlock()
	materials := make([]EnchantMaterial, 0, len(l.materials))
	for _, material := range l.materials {
		materials = append(materials, material)
	}
	sort.Slice(materials, func(i, j int) bool {
		return materials[i].MaterialID < materials[j].MaterialID
	})
	return materials
}

// GrantMaterial adds units of one material to one player. The player must not
// be empty, the material must be registered and the amount must be positive.
// A rejected grant leaves every balance unchanged.
func (l *InventoryEnchantLedger) GrantMaterial(playerID, materialID string, units int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if playerID == "" {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	if _, ok := l.materials[materialID]; !ok {
		l.stats.Rejected++
		return ErrMaterialUndefined
	}
	if units <= 0 {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	key := balanceKey{player: playerID, material: materialID}
	l.balances[key] += units
	l.stats.Grants += int64(units)
	return nil
}

// MaterialBalance reports how many units of one material one player holds.
// Unknown players and materials report zero.
func (l *InventoryEnchantLedger) MaterialBalance(playerID, materialID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.balances[balanceKey{player: playerID, material: materialID}]
}

// PlayerMaterials reports every positive material balance of one player in
// ascending material identifier order.
func (l *InventoryEnchantLedger) PlayerMaterials(playerID string) []MaterialHolding {
	l.mu.Lock()
	defer l.mu.Unlock()
	var holdings []MaterialHolding
	for key, units := range l.balances {
		if key.player == playerID && units > 0 {
			holdings = append(holdings, MaterialHolding{MaterialID: key.material, Units: units})
		}
	}
	sort.Slice(holdings, func(i, j int) bool {
		return holdings[i].MaterialID < holdings[j].MaterialID
	})
	return holdings
}

// RegisterItem registers one item with its base attributes. Both identifiers
// must not be empty, the item must not already exist, the ledger must not hold
// more than MaxItems live items and the base attributes must be positive,
// uniquely named and no more than MaxAttributes. A registered item starts at
// level 0, advances the revision and enters the attribute index.
func (l *InventoryEnchantLedger) RegisterItem(req EnchantItemRequest) (EnchantedItem, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if req.ItemID == "" || req.PlayerID == "" {
		l.stats.Rejected++
		return EnchantedItem{}, ErrInvalidArgument
	}
	if _, exists := l.items[req.ItemID]; exists {
		l.stats.Rejected++
		return EnchantedItem{}, ErrItemExists
	}
	if l.stats.Items >= l.cfg.MaxItems {
		l.stats.Rejected++
		return EnchantedItem{}, ErrItemLimit
	}
	attributes, err := validateBaseAttributes(req.BaseAttributes, l.cfg.MaxAttributes)
	if err != nil {
		l.stats.Rejected++
		return EnchantedItem{}, err
	}

	l.revision++
	item := EnchantedItem{
		ItemID:     req.ItemID,
		PlayerID:   req.PlayerID,
		Level:      0,
		Revision:   l.revision,
		Attributes: attributes,
	}
	l.items[req.ItemID] = &enchantEntry{item: item}

	for _, attribute := range attributes {
		l.indexAdd(attribute.Name, req.ItemID, attribute.Value)
	}
	l.playerAddItem(req.PlayerID, req.ItemID)

	l.stats.Items++
	l.stats.Players = len(l.playerOrder)
	l.stats.Attributes = len(l.attrIndex)
	return cloneItem(item), nil
}

// Item reports one live item.
func (l *InventoryEnchantLedger) Item(itemID string) (EnchantedItem, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.items[itemID]
	if !ok || entry.removed {
		return EnchantedItem{}, false
	}
	return cloneItem(entry.item), true
}

// PlayerItems reports every live item of one player in ascending identifier
// order.
func (l *InventoryEnchantLedger) PlayerItems(playerID string) []EnchantedItem {
	l.mu.Lock()
	defer l.mu.Unlock()
	itemIDs := l.playerOrder[playerID]
	if len(itemIDs) == 0 {
		return nil
	}
	items := make([]EnchantedItem, 0, len(itemIDs))
	for _, itemID := range itemIDs {
		entry := l.items[itemID]
		if entry != nil && !entry.removed {
			items = append(items, cloneItem(entry.item))
		}
	}
	return items
}

// ItemCount reports how many live items one player holds.
func (l *InventoryEnchantLedger) ItemCount(playerID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.playerOrder[playerID])
}

// Enchant applies one material to one item. The item must be live, the
// material must be registered, the owner must hold at least the material cost,
// the item must be below MaxLevel and adding a new attribute must stay within
// MaxAttributes. An accepted enchant consumes the cost, raises the level,
// merges the attribute value, advances the revision and updates the attribute
// index. Same-attribute enchants merge; repeated enchants on one item share
// one material balance.
func (l *InventoryEnchantLedger) Enchant(itemID, materialID string) (EnchantReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.items[itemID]
	if !ok || entry.removed {
		l.stats.Rejected++
		return EnchantReceipt{}, ErrItemMissing
	}
	material, ok := l.materials[materialID]
	if !ok {
		l.stats.Rejected++
		return EnchantReceipt{}, ErrMaterialUndefined
	}

	playerID := entry.item.PlayerID
	balanceKey := balanceKey{player: playerID, material: materialID}
	balance := l.balances[balanceKey]
	if balance < material.Cost {
		l.stats.Rejected++
		return EnchantReceipt{}, ErrMaterialShort
	}
	if entry.item.Level >= l.cfg.MaxLevel {
		l.stats.Rejected++
		return EnchantReceipt{}, ErrLevelLimit
	}
	attributePos := findAttribute(entry.item.Attributes, material.Attribute)
	if attributePos < 0 && len(entry.item.Attributes) >= l.cfg.MaxAttributes {
		l.stats.Rejected++
		return EnchantReceipt{}, ErrAttributeLimit
	}

	// Every validation passed: commit the single deduction and the single
	// application atomically. There is no error return after this point.
	l.balances[balanceKey] = balance - material.Cost
	if l.balances[balanceKey] == 0 {
		l.enqueueZeroBalance(playerID, materialID)
	}

	if attributePos >= 0 {
		entry.item.Attributes[attributePos].Value += material.Value
		l.indexSetValue(material.Attribute, itemID, entry.item.Attributes[attributePos].Value)
	} else {
		entry.item.Attributes = insertAttribute(entry.item.Attributes, AttributeValue{
			Name:  material.Attribute,
			Value: material.Value,
		})
		l.indexAdd(material.Attribute, itemID, material.Value)
		l.stats.Attributes = len(l.attrIndex)
	}

	entry.applied = append(entry.applied, AttributeValue{
		Name:  material.Attribute,
		Value: material.Value,
	})
	entry.item.Level++
	l.revision++
	entry.item.Revision = l.revision
	l.stats.Enchants++

	return EnchantReceipt{
		ItemID:     itemID,
		PlayerID:   playerID,
		MaterialID: materialID,
		Consumed:   material.Cost,
		Level:      entry.item.Level,
		Revision:   entry.item.Revision,
		Attributes: cloneAttributes(entry.item.Attributes),
	}, nil
}

// RemoveEnchant rolls back the most recent enchant of one live item. The item
// must have a positive level. The applied attribute value is subtracted, the
// level drops by one and the revision advances; consumed material is not
// refunded.
func (l *InventoryEnchantLedger) RemoveEnchant(itemID string) (EnchantedItem, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.items[itemID]
	if !ok || entry.removed {
		l.stats.Rejected++
		return EnchantedItem{}, ErrItemMissing
	}
	if entry.item.Level <= 0 || len(entry.applied) == 0 {
		l.stats.Rejected++
		return EnchantedItem{}, ErrItemState
	}

	last := entry.applied[len(entry.applied)-1]
	entry.applied = entry.applied[:len(entry.applied)-1]

	attributePos := findAttribute(entry.item.Attributes, last.Name)
	if attributePos < 0 {
		l.stats.Rejected++
		return EnchantedItem{}, ErrItemState
	}
	entry.item.Attributes[attributePos].Value -= last.Value
	if entry.item.Attributes[attributePos].Value <= 0 {
		// The enchant that introduced this attribute is being undone, so the
		// attribute disappears from the item and the shared index.
		entry.item.Attributes = removeAttributeAt(entry.item.Attributes, attributePos)
		l.indexRemove(last.Name, itemID)
		l.stats.Attributes = len(l.attrIndex)
	} else {
		l.indexSetValue(last.Name, itemID, entry.item.Attributes[attributePos].Value)
	}

	entry.item.Level--
	l.revision++
	entry.item.Revision = l.revision
	l.stats.Removals++
	return cloneItem(entry.item), nil
}

// Dismantle removes one live item from the player and the attribute index. The
// record stays as a tombstone until a compaction pass purges it. Dismantling a
// missing or already dismantled item is rejected.
func (l *InventoryEnchantLedger) Dismantle(itemID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.items[itemID]
	if !ok || entry.removed {
		l.stats.Rejected++
		return ErrItemMissing
	}

	entry.removed = true
	for _, attribute := range entry.item.Attributes {
		l.indexRemove(attribute.Name, itemID)
	}
	l.playerRemoveItem(entry.item.PlayerID, itemID)

	l.tombQueue = append(l.tombQueue, itemID)
	l.stats.Items--
	l.stats.Players = len(l.playerOrder)
	l.stats.Attributes = len(l.attrIndex)
	l.stats.Dismantled++
	l.revision++
	return nil
}

// Attributes reports every attribute of one live item in ascending name order.
func (l *InventoryEnchantLedger) Attributes(itemID string) []AttributeValue {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.items[itemID]
	if !ok || entry.removed {
		return nil
	}
	return cloneAttributes(entry.item.Attributes)
}

// ItemsByAttribute reports, in ascending item order, every live item whose
// value for the attribute is at least the given minimum. The index rows for
// one attribute are already ordered by item id, so the scan streams matches
// in the required order.
func (l *InventoryEnchantLedger) ItemsByAttribute(attribute string, minimum int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	ranks := l.attrIndex[attribute]
	if len(ranks) == 0 {
		return nil
	}
	matchCount := 0
	for _, rank := range ranks {
		if rank.value >= minimum {
			matchCount++
		}
	}
	if matchCount == 0 {
		return nil
	}
	itemIDs := make([]string, 0, matchCount)
	for _, rank := range ranks {
		if rank.value >= minimum {
			itemIDs = append(itemIDs, rank.itemID)
		}
	}
	return itemIDs
}

// AttributeCount reports how many live items carry one attribute.
func (l *InventoryEnchantLedger) AttributeCount(attribute string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.attrIndex[attribute])
}

// Compact purges dismantled item tombstones and zero material balances. Live
// items, their attributes and positive balances are preserved. At most
// CompactBudget pending entries are inspected in one pass, so a pass costs
// O(budget) regardless of the total record count. A pass that removes
// anything advances the generation and leaves the revision unchanged.
func (l *InventoryEnchantLedger) Compact() (EnchantCompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	report := EnchantCompactionReport{
		EntriesBefore: len(l.items),
		Generation:    l.generation,
	}
	budget := l.cfg.CompactBudget
	if budget < 0 {
		budget = 0
	}
	remaining := budget

	for remaining > 0 && len(l.tombQueue) > 0 {
		itemID := l.tombQueue[0]
		l.tombQueue = l.tombQueue[1:]
		remaining--
		if entry := l.items[itemID]; entry != nil && entry.removed {
			delete(l.items, itemID)
			report.Dropped++
		}
	}
	if len(l.tombQueue) == 0 {
		l.tombQueue = nil
	}

	for remaining > 0 && len(l.zeroQueue) > 0 {
		key := l.zeroQueue[0]
		l.zeroQueue = l.zeroQueue[1:]
		delete(l.zeroPending, key)
		remaining--
		if units, exists := l.balances[key]; exists && units == 0 {
			delete(l.balances, key)
			report.MaterialsDropped++
		}
	}
	if len(l.zeroQueue) == 0 {
		l.zeroQueue = nil
	}

	report.EntriesAfter = len(l.items)
	if report.Dropped > 0 || report.MaterialsDropped > 0 {
		l.generation++
	}
	report.Generation = l.generation
	return report, nil
}

// Snapshot exports the ledger as opaque bytes.
func (l *InventoryEnchantLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dto := l.buildSnapshotLocked()
	var body bytes.Buffer
	encoder := gob.NewEncoder(&body)
	if err := encoder.Encode(&dto); err != nil {
		return nil, err
	}
	payload := body.Bytes()

	snapshot := make([]byte, 0, len(snapshotMagic)+1+4+len(payload))
	snapshot = append(snapshot, snapshotMagic...)
	snapshot = append(snapshot, snapshotVersion)
	var checksum [4]byte
	binary.BigEndian.PutUint32(checksum[:], crc32.ChecksumIEEE(payload))
	snapshot = append(snapshot, checksum[:]...)
	snapshot = append(snapshot, payload...)
	return snapshot, nil
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (l *InventoryEnchantLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	const headerLen = len(snapshotMagic) + 1 + 4
	if len(data) < headerLen || string(data[:len(snapshotMagic)]) != snapshotMagic ||
		data[len(snapshotMagic)] != snapshotVersion {
		return ErrBadSnapshot
	}
	wantChecksum := binary.BigEndian.Uint32(data[len(snapshotMagic)+1 : headerLen])
	payload := data[headerLen:]
	if crc32.ChecksumIEEE(payload) != wantChecksum {
		return ErrBadSnapshot
	}

	var dto snapDTO
	if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&dto); err != nil || dto.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	restored, err := buildRestoredLedger(&dto)
	if err != nil {
		return ErrBadSnapshot
	}

	l.cfg = restored.cfg
	l.generation = restored.generation
	l.revision = restored.revision
	l.materials = restored.materials
	l.balances = restored.balances
	l.items = restored.items
	l.attrIndex = restored.attrIndex
	l.playerOrder = restored.playerOrder
	l.tombQueue = restored.tombQueue
	l.zeroQueue = restored.zeroQueue
	l.zeroPending = restored.zeroPending
	l.stats = restored.stats
	return nil
}

// buildSnapshotLocked collects the whole state into the serializable DTO.
// The caller must hold l.mu.
func (l *InventoryEnchantLedger) buildSnapshotLocked() snapDTO {
	dto := snapDTO{
		Version:    snapshotVersion,
		Cfg:        l.cfg,
		Generation: l.generation,
		Revision:   l.revision,
		Stats:      l.stats,
	}
	dto.Stats.Generation = l.generation

	dto.Materials = make([]EnchantMaterial, 0, len(l.materials))
	for _, material := range l.materials {
		dto.Materials = append(dto.Materials, material)
	}
	sort.Slice(dto.Materials, func(i, j int) bool {
		return dto.Materials[i].MaterialID < dto.Materials[j].MaterialID
	})

	for key, units := range l.balances {
		dto.Balances = append(dto.Balances, snapBalance{
			Player:   key.player,
			Material: key.material,
			Units:    units,
		})
	}

	for itemID, entry := range l.items {
		dto.Items = append(dto.Items, snapItem{
			ID:         itemID,
			Player:     entry.item.PlayerID,
			Level:      entry.item.Level,
			Revision:   entry.item.Revision,
			Attributes: cloneAttributes(entry.item.Attributes),
			Applied:    cloneAttributes(entry.applied),
			Removed:    entry.removed,
		})
	}

	dto.TombQueue = append([]string(nil), l.tombQueue...)
	dto.ZeroQueue = make([]snapKey, 0, len(l.zeroQueue))
	for _, key := range l.zeroQueue {
		dto.ZeroQueue = append(dto.ZeroQueue, snapKey{
			Player:   key.player,
			Material: key.material,
		})
	}
	return dto
}

// buildRestoredLedger reconstructs an independent ledger state from a DTO and
// rebuilds the derived attribute and player indexes from the item records.
func buildRestoredLedger(dto *snapDTO) (*InventoryEnchantLedger, error) {
	if !validConfig(dto.Cfg) {
		return nil, errors.New("snapshot configuration is invalid")
	}

	ledger := NewInventoryEnchantLedger(dto.Cfg)
	ledger.generation = dto.Generation
	ledger.revision = dto.Revision
	ledger.stats = dto.Stats
	ledger.stats.Generation = dto.Generation

	ledger.materials = make(map[string]EnchantMaterial, len(dto.Materials))
	for _, material := range dto.Materials {
		ledger.materials[material.MaterialID] = material
	}

	ledger.balances = make(map[balanceKey]int, len(dto.Balances))
	for _, balance := range dto.Balances {
		ledger.balances[balanceKey{player: balance.Player, material: balance.Material}] = balance.Units
	}

	ledger.items = make(map[string]*enchantEntry, len(dto.Items))
	for _, saved := range dto.Items {
		attributes := normalizeAttributes(saved.Attributes)
		applied := cloneAttributes(saved.Applied)
		entry := &enchantEntry{
			item: EnchantedItem{
				ItemID:     saved.ID,
				PlayerID:   saved.Player,
				Level:      saved.Level,
				Revision:   saved.Revision,
				Attributes: attributes,
			},
			applied: applied,
			removed: saved.Removed,
		}
		ledger.items[saved.ID] = entry

		if !saved.Removed {
			for _, attribute := range attributes {
				ledger.indexAdd(attribute.Name, saved.ID, attribute.Value)
			}
			ledger.playerAddItem(saved.Player, saved.ID)
		}
	}

	ledger.tombQueue = append([]string(nil), dto.TombQueue...)
	ledger.zeroQueue = make([]balanceKey, 0, len(dto.ZeroQueue))
	ledger.zeroPending = make(map[balanceKey]struct{}, len(dto.ZeroQueue))
	for _, key := range dto.ZeroQueue {
		balanceKey := balanceKey{player: key.Player, material: key.Material}
		ledger.zeroQueue = append(ledger.zeroQueue, balanceKey)
		ledger.zeroPending[balanceKey] = struct{}{}
	}

	// Gauge counters are derived from the reconstructed indexes so the
	// restored Stats() always agrees with the visible state.
	liveItems := 0
	for _, entry := range ledger.items {
		if !entry.removed {
			liveItems++
		}
	}
	ledger.stats.Items = liveItems
	ledger.stats.Players = len(ledger.playerOrder)
	ledger.stats.Materials = len(ledger.materials)
	ledger.stats.Attributes = len(ledger.attrIndex)
	return ledger, nil
}

// validConfig reports whether every bound is strictly positive.
func validConfig(cfg EnchantConfig) bool {
	return cfg.MaxItems > 0 && cfg.MaxMaterials > 0 &&
		cfg.MaxLevel > 0 && cfg.MaxAttributes > 0 && cfg.CompactBudget > 0
}

// validateBaseAttributes validates and returns a sorted defensive copy of the
// base attributes of a new item.
func validateBaseAttributes(input []AttributeValue, maxAttributes int) ([]AttributeValue, error) {
	if len(input) > maxAttributes {
		return nil, ErrAttributeLimit
	}
	attributes := cloneAttributes(input)
	seen := make(map[string]struct{}, len(attributes))
	for i := range attributes {
		attribute := &attributes[i]
		if attribute.Name == "" || attribute.Value <= 0 {
			return nil, ErrInvalidArgument
		}
		if _, duplicate := seen[attribute.Name]; duplicate {
			return nil, ErrInvalidArgument
		}
		seen[attribute.Name] = struct{}{}
	}
	sortAttributes(attributes)
	return attributes, nil
}

// normalizeAttributes returns a sorted copy suitable for restored state.
func normalizeAttributes(input []AttributeValue) []AttributeValue {
	attributes := cloneAttributes(input)
	sortAttributes(attributes)
	return attributes
}

func sortAttributes(attributes []AttributeValue) {
	sort.Slice(attributes, func(i, j int) bool {
		return attributes[i].Name < attributes[j].Name
	})
}

func cloneAttributes(input []AttributeValue) []AttributeValue {
	if len(input) == 0 {
		return nil
	}
	return append([]AttributeValue(nil), input...)
}

func cloneItem(item EnchantedItem) EnchantedItem {
	item.Attributes = cloneAttributes(item.Attributes)
	return item
}

// findAttribute returns the index of the named attribute in a sorted
// attribute slice, or -1 when absent.
func findAttribute(attributes []AttributeValue, name string) int {
	pos := sort.Search(len(attributes), func(i int) bool {
		return attributes[i].Name >= name
	})
	if pos < len(attributes) && attributes[pos].Name == name {
		return pos
	}
	return -1
}

// insertAttribute inserts one attribute while keeping the slice sorted by
// name.
func insertAttribute(attributes []AttributeValue, attribute AttributeValue) []AttributeValue {
	pos := sort.Search(len(attributes), func(i int) bool {
		return attributes[i].Name >= attribute.Name
	})
	attributes = append(attributes, AttributeValue{})
	copy(attributes[pos+1:], attributes[pos:])
	attributes[pos] = attribute
	return attributes
}

// removeAttributeAt removes the attribute at index pos from a sorted slice.
func removeAttributeAt(attributes []AttributeValue, pos int) []AttributeValue {
	return append(attributes[:pos], attributes[pos+1:]...)
}

// indexAdd inserts a live item into one attribute's sorted rank list.
func (l *InventoryEnchantLedger) indexAdd(attributeName, itemID string, value int) {
	ranks := l.attrIndex[attributeName]
	pos := sort.Search(len(ranks), func(i int) bool {
		return ranks[i].itemID >= itemID
	})
	ranks = append(ranks, attributeRank{})
	copy(ranks[pos+1:], ranks[pos:])
	ranks[pos] = attributeRank{itemID: itemID, value: value}
	l.attrIndex[attributeName] = ranks
}

// indexSetValue updates one indexed attribute value without changing order.
func (l *InventoryEnchantLedger) indexSetValue(attributeName, itemID string, value int) {
	ranks := l.attrIndex[attributeName]
	pos := sort.Search(len(ranks), func(i int) bool {
		return ranks[i].itemID >= itemID
	})
	if pos < len(ranks) && ranks[pos].itemID == itemID {
		ranks[pos].value = value
	}
}

// indexRemove deletes one live item from an attribute rank list, pruning empty
// attribute buckets.
func (l *InventoryEnchantLedger) indexRemove(attributeName, itemID string) {
	ranks := l.attrIndex[attributeName]
	pos := sort.Search(len(ranks), func(i int) bool {
		return ranks[i].itemID >= itemID
	})
	if pos < len(ranks) && ranks[pos].itemID == itemID {
		ranks = append(ranks[:pos], ranks[pos+1:]...)
		if len(ranks) == 0 {
			delete(l.attrIndex, attributeName)
		} else {
			l.attrIndex[attributeName] = ranks
		}
	}
}

// playerAddItem inserts an item id into a player's sorted live item list.
func (l *InventoryEnchantLedger) playerAddItem(playerID, itemID string) {
	itemIDs := l.playerOrder[playerID]
	pos := sort.SearchStrings(itemIDs, itemID)
	itemIDs = append(itemIDs, "")
	copy(itemIDs[pos+1:], itemIDs[pos:])
	itemIDs[pos] = itemID
	l.playerOrder[playerID] = itemIDs
}

// playerRemoveItem deletes an item id from a player's sorted live item list and
// drops the player when no live items remain.
func (l *InventoryEnchantLedger) playerRemoveItem(playerID, itemID string) {
	itemIDs := l.playerOrder[playerID]
	pos := sort.SearchStrings(itemIDs, itemID)
	if pos < len(itemIDs) && itemIDs[pos] == itemID {
		itemIDs = append(itemIDs[:pos], itemIDs[pos+1:]...)
		if len(itemIDs) == 0 {
			delete(l.playerOrder, playerID)
		} else {
			l.playerOrder[playerID] = itemIDs
		}
	}
}

// enqueueZeroBalance records a player/material row that just reached zero for
// the next compaction pass, deduplicating rows already queued.
func (l *InventoryEnchantLedger) enqueueZeroBalance(playerID, materialID string) {
	key := balanceKey{player: playerID, material: materialID}
	if _, pending := l.zeroPending[key]; pending {
		return
	}
	l.zeroPending[key] = struct{}{}
	l.zeroQueue = append(l.zeroQueue, key)
}
