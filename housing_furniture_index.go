package task

import (
	"encoding/json"
	"errors"
	"math/bits"
	"sort"
	"sync"
)

// errNotImplemented remains as a package-level compatibility marker.
var errNotImplemented = errors.New("not implemented")

// Errors reported while registering houses, placing furniture, renewing leases
// and sweeping expired records.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrHouseExists     = errors.New("house already exists")
	ErrHouseMissing    = errors.New("house not found")
	ErrHouseLimit      = errors.New("house limit reached")
	ErrHouseExpired    = errors.New("house lease has expired")
	ErrSlotLimit       = errors.New("house has no free slot")
	ErrPieceExists     = errors.New("piece already placed")
	ErrPieceMissing    = errors.New("piece not found")
	ErrPieceLimit      = errors.New("piece limit reached for this kind")
	ErrOwnerLimit      = errors.New("placement budget exhausted for this owner")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	housingSnapshotVersion      = 1
	maxSweepHouseRecordsPerPass = 64
)

// HousingConfig bounds one housing and furniture index.
type HousingConfig struct {
	MaxHouses         int    // live houses, expired houses excluded
	MaxSlotsPerHouse  int    // slots one house may declare
	MaxPiecesPerKind  int    // placed pieces of one kind, across every house
	MaxPiecesPerOwner int    // default pieces placed in one owner's houses
	SweepBudget       int    // house records inspected by one sweep pass
	LeaseWindow       uint64 // generations a house lease stays valid
}

// HouseRequest asks to register one house.
type HouseRequest struct {
	HouseID string
	OwnerID string
	ZoneID  string
	Slots   int
}

// House is the visible record of one registered house.
type House struct {
	HouseID    string
	OwnerID    string
	ZoneID     string
	Slots      int
	Occupied   int
	Sequence   uint64
	LeaseUntil uint64
	Generation uint64
}

// PieceSpec asks to place one furniture piece into a house.
type PieceSpec struct {
	PieceID string
	HouseID string
	KindID  string
	Name    string
}

// Placement is the visible record of one placed furniture piece.
type Placement struct {
	PieceID    string
	HouseID    string
	KindID     string
	Name       string
	Slot       int
	Generation uint64
}

// KindSummary is the visible aggregate of one furniture kind.
type KindSummary struct {
	KindID string
	Pieces int
	Houses int
}

// SweepReport is the outcome of one bounded lease expiration pass.
type SweepReport struct {
	Examined       int
	Evicted        int
	PiecesReleased int
	Retained       int
	BudgetLeft     int
	Generation     uint64
}

// HousingStats counts the activity of one housing index.
type HousingStats struct {
	Houses     int
	Pieces     int
	Owners     int
	Kinds      int
	Slots      int
	Registered int64
	Placed     int64
	Removed    int64
	Moved      int64
	Renewed    int64
	Evicted    int64
	Released   int64
	Rejected   int64
	Generation uint64
}

// slotTable is a compact lowest-free-slot bitmap. Every allocation uses the
// lowest zero bit, so placement always takes the current smallest free slot.
type slotTable struct {
	used    []uint64
	nonFull []uint64
	top     uint64
	count   int
}

func newSlotTable(slots int) *slotTable {
	wordCount := (slots + 63) / 64
	table := &slotTable{
		used:    make([]uint64, wordCount),
		nonFull: make([]uint64, (wordCount+63)/64),
	}
	for word := 0; word < wordCount; word++ {
		table.setNonFull(word)
	}
	return table
}

func (t *slotTable) wordMask(slots, word int) uint64 {
	if word == len(t.used)-1 && slots%64 != 0 {
		return (uint64(1) << uint(slots%64)) - 1
	}
	return ^uint64(0)
}

func (t *slotTable) setNonFull(word int) {
	summaryWord := word / 64
	bit := uint(word % 64)
	previous := t.nonFull[summaryWord]
	t.nonFull[summaryWord] |= uint64(1) << bit
	if previous == 0 && summaryWord < 64 {
		t.top |= uint64(1) << uint(summaryWord)
	}
}

func (t *slotTable) clearNonFull(word int) {
	summaryWord := word / 64
	bit := uint(word % 64)
	t.nonFull[summaryWord] &^= uint64(1) << bit
	if t.nonFull[summaryWord] == 0 && summaryWord < 64 {
		t.top &^= uint64(1) << uint(summaryWord)
	}
}

func (t *slotTable) firstNonFullWord() int {
	if t.top != 0 {
		summaryWord := bits.TrailingZeros64(t.top)
		if summaryWord < len(t.nonFull) && t.nonFull[summaryWord] != 0 {
			return summaryWord*64 + bits.TrailingZeros64(t.nonFull[summaryWord])
		}
	}
	for summaryWord, summary := range t.nonFull {
		if summary != 0 {
			return summaryWord*64 + bits.TrailingZeros64(summary)
		}
	}
	return -1
}

func (t *slotTable) allocate(slots int) int {
	word := t.firstNonFullWord()
	if word < 0 || word >= len(t.used) {
		for candidate, usedWord := range t.used {
			free := ^usedWord & t.wordMask(slots, candidate)
			if free != 0 {
				word = candidate
				break
			}
		}
		if word < 0 {
			return -1
		}
	}

	mask := t.wordMask(slots, word)
	free := ^t.used[word] & mask
	if free == 0 {
		for candidate, usedWord := range t.used {
			candidateFree := ^usedWord & t.wordMask(slots, candidate)
			if candidateFree != 0 {
				word = candidate
				free = candidateFree
				mask = t.wordMask(slots, word)
				break
			}
		}
		if free == 0 {
			return -1
		}
	}

	bit := uint(bits.TrailingZeros64(free))
	slot := word*64 + int(bit)
	t.used[word] |= uint64(1) << bit
	t.count++
	if t.used[word]&mask == mask {
		t.clearNonFull(word)
	}
	return slot
}

func (t *slotTable) release(slots, slot int) {
	word := slot / 64
	bit := uint(slot % 64)
	t.used[word] &^= uint64(1) << bit
	t.count--
	t.setNonFull(word)
}

func (t *slotTable) claim(slots, slot int) bool {
	word := slot / 64
	bit := uint(slot % 64)
	if t.used[word]&(uint64(1)<<bit) != 0 {
		return false
	}
	t.used[word] |= uint64(1) << bit
	t.count++
	mask := t.wordMask(slots, word)
	if t.used[word]&mask == mask {
		t.clearNonFull(word)
	}
	return true
}

func (t *slotTable) occupied() int {
	return t.count
}

// houseState is one house plus its slot table and intrusive order links.
type houseState struct {
	house     House
	slots     *slotTable
	live      bool
	sweepPrev *houseState
	sweepNext *houseState
	houseHead *pieceState
	houseTail *pieceState
}

// pieceState is one placed piece plus insertion-order links for its house and
// kind indexes.
type pieceState struct {
	placement Placement
	kindPrev  *pieceState
	kindNext  *pieceState
	housePrev *pieceState
	houseNext *pieceState
}

// kindState keeps the insertion-ordered piece list and house distribution.
type kindState struct {
	head        *pieceState
	tail        *pieceState
	count       int
	singleHouse string
	singleCount int
	houseCounts map[string]int
}

type ownerAccount struct {
	houses int
	pieces int
}

// HousingFurnitureIndex couples a house table with a furniture kind index over
// one shared generation, owner budget and sweep cursor.
type HousingFurnitureIndex struct {
	cfg            HousingConfig
	mu             sync.Mutex
	generation     uint64
	houseSeq       uint64
	houses         map[string]*houseState
	pieces         map[string]*pieceState
	kinds          map[string]*kindState
	houseHead      *houseState
	houseTail      *houseState
	sweepCursor    *houseState
	sweepCursorSeq uint64
	expiryBuckets  map[uint64][]*houseState
	liveHouses     int
	totalSlots     int
	ownerLimit     map[string]int
	owners         map[string]ownerAccount
	liveOwnerCount int
	stats          HousingStats
}

// NewHousingFurnitureIndex builds a usable, empty index with the given bounds.
// The index starts at generation 1.
func NewHousingFurnitureIndex(cfg HousingConfig) *HousingFurnitureIndex {
	return &HousingFurnitureIndex{
		cfg:           cfg,
		generation:    1,
		houses:        make(map[string]*houseState),
		pieces:        make(map[string]*pieceState),
		kinds:         make(map[string]*kindState),
		expiryBuckets: make(map[uint64][]*houseState),
		ownerLimit:    make(map[string]int),
		owners:        make(map[string]ownerAccount),
		stats:         HousingStats{Generation: 1},
	}
}

// Config returns the bounds the index was built with.
func (h *HousingFurnitureIndex) Config() HousingConfig {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}

// Configure replaces the bounds and advances the generation. Invalid bounds
// are rejected unchanged. Existing houses, pieces and kind counts stay in
// place; a bound below the current usage never evicts a record.
func (h *HousingFurnitureIndex) Configure(cfg HousingConfig) error {
	if !validHousingConfig(cfg) {
		h.mu.Lock()
		h.stats.Rejected++
		h.mu.Unlock()
		return ErrInvalidArgument
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg = cfg
	h.generation++
	h.advanceExpirationsLocked(h.generation)
	h.refreshStatsLocked()
	return nil
}

// Generation reports the current index generation.
func (h *HousingFurnitureIndex) Generation() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.generation
}

// RotateGeneration advances the generation and returns the new value. Leases
// are measured in generations.
func (h *HousingFurnitureIndex) RotateGeneration() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.generation++
	h.advanceExpirationsLocked(h.generation)
	h.refreshStatsLocked()
	return h.generation
}

func (h *HousingFurnitureIndex) rejectLocked(err error) error {
	h.stats.Rejected++
	return err
}

func (h *HousingFurnitureIndex) refreshStatsLocked() {
	h.stats.Generation = h.generation
	h.stats.Houses = h.liveHouses
	h.stats.Pieces = len(h.pieces)
	h.stats.Owners = h.liveOwnerCount
	h.stats.Kinds = len(h.kinds)
	h.stats.Slots = h.totalSlots
}

func (h *HousingFurnitureIndex) changeOwnerHouseCountLocked(ownerID string, delta int) {
	if ownerID == "" {
		return
	}
	account := h.owners[ownerID]
	wasLive := account.houses > 0
	account.houses += delta
	if account.houses < 0 {
		account.houses = 0
	}
	isLive := account.houses > 0
	if wasLive != isLive {
		if isLive {
			h.liveOwnerCount++
		} else {
			h.liveOwnerCount--
		}
	}
	if account.houses == 0 && account.pieces == 0 {
		delete(h.owners, ownerID)
		return
	}
	h.owners[ownerID] = account
}

func (h *HousingFurnitureIndex) changeOwnerUsageLocked(ownerID string, delta int) {
	if ownerID == "" {
		return
	}
	account := h.owners[ownerID]
	account.pieces += delta
	if account.pieces < 0 {
		account.pieces = 0
	}
	if account.houses == 0 && account.pieces == 0 {
		delete(h.owners, ownerID)
		return
	}
	h.owners[ownerID] = account
}

func (h *HousingFurnitureIndex) advanceExpirationsLocked(generation uint64) {
	due := h.expiryBuckets[generation]
	if len(due) == 0 {
		return
	}
	delete(h.expiryBuckets, generation)

	for _, house := range due {
		if house == nil || !house.live {
			continue
		}
		// A renewal moves the record to a later bucket; the old bucket entry
		// is stale and must not change the live-house counts.
		if house.house.LeaseUntil != generation {
			continue
		}
		house.live = false
		h.liveHouses--
		h.changeOwnerHouseCountLocked(house.house.OwnerID, -1)
	}
}

func appendHouseToOrderLocked(h *HousingFurnitureIndex, house *houseState) {
	house.sweepPrev = h.houseTail
	house.sweepNext = nil
	if h.houseTail != nil {
		h.houseTail.sweepNext = house
	} else {
		h.houseHead = house
	}
	h.houseTail = house
}

func unlinkHouseFromOrderLocked(h *HousingFurnitureIndex, house *houseState) {
	previous := house.sweepPrev
	next := house.sweepNext
	if previous != nil {
		previous.sweepNext = next
	} else {
		h.houseHead = next
	}
	if next != nil {
		next.sweepPrev = previous
	} else {
		h.houseTail = previous
	}

	if h.sweepCursor == house {
		h.sweepCursor = next
		if next != nil {
			h.sweepCursorSeq = next.house.Sequence
		} else {
			h.sweepCursorSeq = 0
		}
	}
	house.sweepPrev = nil
	house.sweepNext = nil
}

func appendPieceToHouseLocked(house *houseState, piece *pieceState) {
	piece.housePrev = house.houseTail
	piece.houseNext = nil
	if house.houseTail != nil {
		house.houseTail.houseNext = piece
	} else {
		house.houseHead = piece
	}
	house.houseTail = piece
}

func unlinkPieceFromHouseLocked(house *houseState, piece *pieceState) {
	if piece.housePrev != nil {
		piece.housePrev.houseNext = piece.houseNext
	} else {
		house.houseHead = piece.houseNext
	}
	if piece.houseNext != nil {
		piece.houseNext.housePrev = piece.housePrev
	} else {
		house.houseTail = piece.housePrev
	}
	piece.housePrev = nil
	piece.houseNext = nil
}

func appendPieceToKindLocked(kind *kindState, piece *pieceState) {
	piece.kindPrev = kind.tail
	piece.kindNext = nil
	if kind.tail != nil {
		kind.tail.kindNext = piece
	} else {
		kind.head = piece
	}
	kind.tail = piece
}

func unlinkPieceFromKindLocked(kind *kindState, piece *pieceState) {
	if piece.kindPrev != nil {
		piece.kindPrev.kindNext = piece.kindNext
	} else {
		kind.head = piece.kindNext
	}
	if piece.kindNext != nil {
		piece.kindNext.kindPrev = piece.kindPrev
	} else {
		kind.tail = piece.kindPrev
	}
	piece.kindPrev = nil
	piece.kindNext = nil
}

func (kind *kindState) changeHouseCount(houseID string, delta int) {
	if kind.houseCounts != nil {
		kind.houseCounts[houseID] += delta
		if kind.houseCounts[houseID] <= 0 {
			delete(kind.houseCounts, houseID)
		}
		if len(kind.houseCounts) == 0 {
			kind.houseCounts = nil
			kind.singleHouse = ""
			kind.singleCount = 0
		}
		return
	}
	if kind.singleHouse == "" {
		if delta > 0 {
			kind.singleHouse = houseID
			kind.singleCount = delta
		}
		return
	}
	if kind.singleHouse == houseID {
		kind.singleCount += delta
		if kind.singleCount <= 0 {
			kind.singleHouse = ""
			kind.singleCount = 0
		}
		return
	}
	kind.houseCounts = make(map[string]int, 2)
	kind.houseCounts[kind.singleHouse] = kind.singleCount
	kind.singleHouse = ""
	kind.singleCount = 0
	kind.houseCounts[houseID] += delta
	if kind.houseCounts[houseID] <= 0 {
		delete(kind.houseCounts, houseID)
	}
	if len(kind.houseCounts) == 0 {
		kind.houseCounts = nil
	}
}

func (kind *kindState) distributionHouseCount() int {
	if kind.houseCounts != nil {
		return len(kind.houseCounts)
	}
	if kind.singleHouse != "" {
		return 1
	}
	return 0
}

// RegisterHouse registers one house with its declared slot count. Empty
// identifiers, a non-positive or oversized slot count, a duplicate identifier
// and a full live house table are rejected and change nothing.
func (h *HousingFurnitureIndex) RegisterHouse(req HouseRequest) (House, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if req.HouseID == "" || req.OwnerID == "" || req.ZoneID == "" ||
		req.Slots <= 0 || req.Slots > h.cfg.MaxSlotsPerHouse {
		return House{}, h.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := h.houses[req.HouseID]; exists {
		return House{}, h.rejectLocked(ErrHouseExists)
	}
	if h.liveHouses >= h.cfg.MaxHouses {
		return House{}, h.rejectLocked(ErrHouseLimit)
	}

	h.houseSeq++
	leaseUntil := h.generation + h.cfg.LeaseWindow
	visible := House{
		HouseID:    req.HouseID,
		OwnerID:    req.OwnerID,
		ZoneID:     req.ZoneID,
		Slots:      req.Slots,
		Occupied:   0,
		Sequence:   h.houseSeq,
		LeaseUntil: leaseUntil,
		Generation: h.generation,
	}
	house := &houseState{
		house: visible,
		slots: newSlotTable(req.Slots),
		live:  true,
	}
	h.houses[req.HouseID] = house
	appendHouseToOrderLocked(h, house)
	h.expiryBuckets[leaseUntil] = append(h.expiryBuckets[leaseUntil], house)

	h.liveHouses++
	h.totalSlots += req.Slots
	h.changeOwnerHouseCountLocked(req.OwnerID, 1)
	h.stats.Registered++
	h.refreshStatsLocked()
	return visible, nil
}

// House reports one retained house, including a house whose lease has already
// expired but which has not been swept yet.
func (h *HousingFurnitureIndex) House(houseID string) (House, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	house, ok := h.houses[houseID]
	if !ok {
		return House{}, false
	}
	return house.house, true
}

// Houses reports every retained house in registration order.
func (h *HousingFurnitureIndex) Houses() []House {
	h.mu.Lock()
	defer h.mu.Unlock()

	result := make([]House, 0, len(h.houses))
	for house := h.houseHead; house != nil; house = house.sweepNext {
		result = append(result, house.house)
	}
	return result
}

// HouseCount reports how many live houses the index retains.
func (h *HousingFurnitureIndex) HouseCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.liveHouses
}

// PlacePiece places one furniture piece into a live house. The slot, kind count
// and owner usage are updated in the same critical section; a rejected
// placement changes nothing.
func (h *HousingFurnitureIndex) PlacePiece(spec PieceSpec) (Placement, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if spec.PieceID == "" || spec.HouseID == "" || spec.KindID == "" {
		return Placement{}, h.rejectLocked(ErrInvalidArgument)
	}

	house, ok := h.houses[spec.HouseID]
	if !ok {
		return Placement{}, h.rejectLocked(ErrHouseMissing)
	}
	if house.house.LeaseUntil <= h.generation {
		return Placement{}, h.rejectLocked(ErrHouseExpired)
	}
	if _, exists := h.pieces[spec.PieceID]; exists {
		return Placement{}, h.rejectLocked(ErrPieceExists)
	}
	if house.house.Occupied >= house.house.Slots {
		return Placement{}, h.rejectLocked(ErrSlotLimit)
	}

	kind := h.kinds[spec.KindID]
	if kind != nil && kind.count >= h.cfg.MaxPiecesPerKind {
		return Placement{}, h.rejectLocked(ErrPieceLimit)
	}

	ownerID := house.house.OwnerID
	ownerLimit := h.cfg.MaxPiecesPerOwner
	if override, exists := h.ownerLimit[ownerID]; exists {
		ownerLimit = override
	}
	if h.owners[ownerID].pieces >= ownerLimit {
		return Placement{}, h.rejectLocked(ErrOwnerLimit)
	}

	slot := house.slots.allocate(house.house.Slots)
	if slot < 0 {
		return Placement{}, h.rejectLocked(ErrSlotLimit)
	}

	placement := Placement{
		PieceID:    spec.PieceID,
		HouseID:    spec.HouseID,
		KindID:     spec.KindID,
		Name:       spec.Name,
		Slot:       slot,
		Generation: h.generation,
	}
	piece := &pieceState{placement: placement}
	h.pieces[spec.PieceID] = piece

	house.house.Occupied++
	appendPieceToHouseLocked(house, piece)

	if kind == nil {
		kind = &kindState{}
		h.kinds[spec.KindID] = kind
	}
	kind.count++
	appendPieceToKindLocked(kind, piece)
	kind.changeHouseCount(spec.HouseID, 1)

	h.changeOwnerUsageLocked(ownerID, 1)
	h.stats.Placed++
	h.refreshStatsLocked()
	return placement, nil
}

// Piece reports one retained placement.
func (h *HousingFurnitureIndex) Piece(pieceID string) (Placement, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	piece, ok := h.pieces[pieceID]
	if !ok {
		return Placement{}, false
	}
	return piece.placement, true
}

// PiecesIn reports every piece placed in one house in slot order.
func (h *HousingFurnitureIndex) PiecesIn(houseID string) []Placement {
	h.mu.Lock()
	defer h.mu.Unlock()
	house, ok := h.houses[houseID]
	if !ok {
		return nil
	}

	result := make([]Placement, 0, house.house.Occupied)
	for piece := house.houseHead; piece != nil; piece = piece.houseNext {
		result = append(result, piece.placement)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Slot < result[j].Slot
	})
	return result
}

// PiecesOfKind reports every placed piece of one kind in placement order.
func (h *HousingFurnitureIndex) PiecesOfKind(kindID string) []Placement {
	h.mu.Lock()
	defer h.mu.Unlock()
	kind, ok := h.kinds[kindID]
	if !ok {
		return nil
	}

	result := make([]Placement, 0, kind.count)
	for piece := kind.head; piece != nil; piece = piece.kindNext {
		result = append(result, piece.placement)
	}
	return result
}

// KindCount reports how many placed pieces one kind retains.
func (h *HousingFurnitureIndex) KindCount(kindID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if kind, ok := h.kinds[kindID]; ok {
		return kind.count
	}
	return 0
}

// Kinds reports every kind that currently carries at least one placed piece.
func (h *HousingFurnitureIndex) Kinds() []KindSummary {
	h.mu.Lock()
	defer h.mu.Unlock()

	result := make([]KindSummary, 0, len(h.kinds))
	for kindID, kind := range h.kinds {
		result = append(result, KindSummary{
			KindID: kindID,
			Pieces: kind.count,
			Houses: kind.distributionHouseCount(),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].KindID < result[j].KindID
	})
	return result
}

func (h *HousingFurnitureIndex) removePieceLocked(piece *pieceState) {
	placement := piece.placement
	house := h.houses[placement.HouseID]
	ownerID := ""
	if house != nil {
		ownerID = house.house.OwnerID
		house.slots.release(house.house.Slots, placement.Slot)
		house.house.Occupied--
		unlinkPieceFromHouseLocked(house, piece)
	}

	if kind := h.kinds[placement.KindID]; kind != nil {
		kind.count--
		unlinkPieceFromKindLocked(kind, piece)
		kind.changeHouseCount(placement.HouseID, -1)
		if kind.count <= 0 {
			delete(h.kinds, placement.KindID)
		}
	}

	h.changeOwnerUsageLocked(ownerID, -1)
	delete(h.pieces, placement.PieceID)
	h.stats.Pieces--
}

// RemovePiece removes one placed piece and releases both its slot and its
// kind count. Removing an unknown piece is rejected.
func (h *HousingFurnitureIndex) RemovePiece(pieceID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if pieceID == "" {
		return h.rejectLocked(ErrInvalidArgument)
	}
	piece, ok := h.pieces[pieceID]
	if !ok {
		return h.rejectLocked(ErrPieceMissing)
	}

	h.removePieceLocked(piece)
	h.stats.Removed++
	h.refreshStatsLocked()
	return nil
}

// MovePiece moves one placed piece to another house of the same owner. The
// source slot is released and one target slot is taken in the same critical
// section; the kind count and owner usage are unchanged.
func (h *HousingFurnitureIndex) MovePiece(pieceID, targetHouseID string) (Placement, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if pieceID == "" || targetHouseID == "" {
		return Placement{}, h.rejectLocked(ErrInvalidArgument)
	}
	piece, ok := h.pieces[pieceID]
	if !ok {
		return Placement{}, h.rejectLocked(ErrPieceMissing)
	}
	target, ok := h.houses[targetHouseID]
	if !ok {
		return Placement{}, h.rejectLocked(ErrHouseMissing)
	}
	source := h.houses[piece.placement.HouseID]
	if source == nil {
		return Placement{}, h.rejectLocked(ErrPieceMissing)
	}

	if source.house.LeaseUntil <= h.generation {
		return Placement{}, h.rejectLocked(ErrHouseExpired)
	}

	if target == source {
		h.stats.Moved++
		return piece.placement, nil
	}
	if target.house.LeaseUntil <= h.generation {
		return Placement{}, h.rejectLocked(ErrHouseExpired)
	}
	if target.house.OwnerID != source.house.OwnerID {
		return Placement{}, h.rejectLocked(ErrInvalidArgument)
	}
	if target.house.Occupied >= target.house.Slots {
		return Placement{}, h.rejectLocked(ErrSlotLimit)
	}

	targetSlot := target.slots.allocate(target.house.Slots)
	if targetSlot < 0 {
		return Placement{}, h.rejectLocked(ErrSlotLimit)
	}

	oldHouseID := piece.placement.HouseID
	oldSlot := piece.placement.Slot
	kindID := piece.placement.KindID

	source.slots.release(source.house.Slots, oldSlot)
	source.house.Occupied--
	unlinkPieceFromHouseLocked(source, piece)

	target.house.Occupied++
	appendPieceToHouseLocked(target, piece)

	if kind := h.kinds[kindID]; kind != nil {
		kind.changeHouseCount(oldHouseID, -1)
		kind.changeHouseCount(targetHouseID, 1)
	}

	piece.placement.HouseID = targetHouseID
	piece.placement.Slot = targetSlot
	piece.placement.Generation = h.generation

	h.stats.Moved++
	h.refreshStatsLocked()
	return piece.placement, nil
}

// RenewLease extends the lease of one live house to the current generation
// plus the configured lease window. Unknown houses and houses whose lease has
// already run out are rejected.
func (h *HousingFurnitureIndex) RenewLease(houseID string) (House, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if houseID == "" {
		return House{}, h.rejectLocked(ErrInvalidArgument)
	}
	house, ok := h.houses[houseID]
	if !ok {
		return House{}, h.rejectLocked(ErrHouseMissing)
	}
	if house.house.LeaseUntil <= h.generation {
		return House{}, h.rejectLocked(ErrHouseExpired)
	}

	house.house.LeaseUntil = h.generation + h.cfg.LeaseWindow
	house.house.Generation = h.generation
	h.expiryBuckets[house.house.LeaseUntil] = append(
		h.expiryBuckets[house.house.LeaseUntil], house,
	)
	h.stats.Renewed++
	return house.house, nil
}

func (h *HousingFurnitureIndex) evictHouseLocked(house *houseState) int {
	released := 0
	for piece := house.houseHead; piece != nil; {
		next := piece.houseNext
		h.removePieceLocked(piece)
		released++
		piece = next
	}

	houseID := house.house.HouseID
	ownerID := house.house.OwnerID
	if house.live {
		h.liveHouses--
		h.changeOwnerHouseCountLocked(ownerID, -1)
	}
	unlinkHouseFromOrderLocked(h, house)
	delete(h.houses, houseID)
	h.totalSlots -= house.house.Slots

	h.stats.Evicted++
	h.stats.Released += int64(released)

	// The expiry bucket may still reference this node until its generation
	// is processed; detach large state so the retained pointer stays small.
	house.house = House{}
	house.slots = nil
	house.sweepPrev = nil
	house.sweepNext = nil
	return released
}

// ExpireHouse ends the lease of one retained house immediately and releases
// every piece it holds. Unknown houses and houses already evicted are rejected.
func (h *HousingFurnitureIndex) ExpireHouse(houseID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if houseID == "" {
		return h.rejectLocked(ErrInvalidArgument)
	}
	house, ok := h.houses[houseID]
	if !ok {
		return h.rejectLocked(ErrHouseMissing)
	}
	h.evictHouseLocked(house)
	h.refreshStatsLocked()
	return nil
}

// Sweep evicts houses whose lease ran out at or before the current
// generation. One pass inspects at most SweepBudget house records and resumes
// from the previous position; every piece of an evicted house is released.
func (h *HousingFurnitureIndex) Sweep() (SweepReport, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	budget := effectiveSweepBudget(h.cfg.SweepBudget)
	report := SweepReport{
		BudgetLeft: budget,
		Generation: h.generation,
	}

	current := h.sweepCursor
	if current == nil {
		current = h.houseHead
	}

	for report.Examined < budget && current != nil {
		next := current.sweepNext
		report.Examined++

		if current.house.LeaseUntil <= h.generation {
			released := h.evictHouseLocked(current)
			report.Evicted++
			report.PiecesReleased += released
		} else {
			report.Retained++
		}

		h.sweepCursor = next
		if next != nil {
			h.sweepCursorSeq = next.house.Sequence
		} else {
			// The bounded cursor has reached the end. The next pass resumes
			// at registration order's head.
			h.sweepCursor = h.houseHead
			if h.sweepCursor != nil {
				h.sweepCursorSeq = h.sweepCursor.house.Sequence
			} else {
				h.sweepCursorSeq = 0
			}
		}
		current = next
	}

	report.Retained = report.Examined - report.Evicted
	report.BudgetLeft = budget - report.Examined
	report.Generation = h.generation
	h.refreshStatsLocked()
	return report, nil
}

// Occupancy reports how many slots one house currently uses.
func (h *HousingFurnitureIndex) Occupancy(houseID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if house, ok := h.houses[houseID]; ok {
		return house.house.Occupied
	}
	return 0
}

// Pending reports how many live houses one owner holds.
func (h *HousingFurnitureIndex) Pending(ownerID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.owners[ownerID].houses
}

// OwnerUsage reports how many pieces are placed in one owner's houses.
func (h *HousingFurnitureIndex) OwnerUsage(ownerID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.owners[ownerID].pieces
}

// SetOwnerLimit overrides the placement budget of one owner. Existing pieces
// are never evicted; the new limit applies to later placements.
func (h *HousingFurnitureIndex) SetOwnerLimit(ownerID string, limit int) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if ownerID == "" || limit <= 0 {
		return h.rejectLocked(ErrInvalidArgument)
	}
	h.ownerLimit[ownerID] = limit
	return nil
}

// Stats reports the counters of the index.
func (h *HousingFurnitureIndex) Stats() HousingStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refreshStatsLocked()
	return h.stats
}

// housingSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the private slot tables or indexes.
type housingSnapshot struct {
	Version    int
	Config     HousingConfig
	Generation uint64
	HouseSeq   uint64
	Cursor     int
	Houses     []House
	Pieces     []Placement
	OwnerLimit map[string]int
	OwnerUsage map[string]int
	Stats      HousingStats
}

// validHousingConfig reports whether the bounds are usable.
func validHousingConfig(cfg HousingConfig) bool {
	return cfg.MaxHouses > 0 &&
		cfg.MaxSlotsPerHouse > 0 &&
		cfg.MaxPiecesPerKind > 0 &&
		cfg.MaxPiecesPerOwner > 0 &&
		cfg.SweepBudget > 0 &&
		cfg.LeaseWindow > 0
}

func effectiveSweepBudget(configured int) int {
	if configured > maxSweepHouseRecordsPerPass {
		return maxSweepHouseRecordsPerPass
	}
	return configured
}

// marshalHousingSnapshot encodes a snapshot.
func marshalHousingSnapshot(snap housingSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func cloneIntMap(source map[string]int) map[string]int {
	result := make(map[string]int, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func (h *HousingFurnitureIndex) ownerUsageSnapshotLocked() map[string]int {
	result := make(map[string]int, len(h.owners))
	for ownerID, account := range h.owners {
		if account.pieces > 0 {
			result[ownerID] = account.pieces
		}
	}
	return result
}

// Snapshot exports the whole index as opaque bytes.
func (h *HousingFurnitureIndex) Snapshot() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refreshStatsLocked()

	cursorSequence := uint64(0)
	if h.sweepCursor != nil {
		cursorSequence = h.sweepCursor.house.Sequence
	}

	snapshot := housingSnapshot{
		Version:    housingSnapshotVersion,
		Config:     h.cfg,
		Generation: h.generation,
		HouseSeq:   h.houseSeq,
		Cursor:     int(cursorSequence),
		Houses:     make([]House, 0, len(h.houses)),
		Pieces:     make([]Placement, 0, len(h.pieces)),
		OwnerLimit: cloneIntMap(h.ownerLimit),
		OwnerUsage: h.ownerUsageSnapshotLocked(),
		Stats:      h.stats,
	}

	for house := h.houseHead; house != nil; house = house.sweepNext {
		snapshot.Houses = append(snapshot.Houses, house.house)
	}
	for _, kind := range h.kinds {
		for piece := kind.head; piece != nil; piece = piece.kindNext {
			snapshot.Pieces = append(snapshot.Pieces, piece.placement)
		}
	}

	return marshalHousingSnapshot(snapshot)
}

// Restore replaces the whole index with one opaque snapshot atomically. A
// malformed, truncated or empty payload is rejected as a whole and leaves the
// current index untouched.
func (h *HousingFurnitureIndex) Restore(data []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(data) == 0 {
		h.stats.Rejected++
		return ErrBadSnapshot
	}

	var snapshot housingSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		h.stats.Rejected++
		return errors.Join(ErrBadSnapshot, err)
	}
	if err := h.restoreSnapshotLocked(snapshot); err != nil {
		h.stats.Rejected++
		return err
	}
	return nil
}

func (h *HousingFurnitureIndex) restoreSnapshotLocked(snapshot housingSnapshot) error {
	if snapshot.Version != housingSnapshotVersion || !validHousingConfig(snapshot.Config) {
		return ErrBadSnapshot
	}
	if snapshot.Generation == 0 || snapshot.Cursor < 0 {
		return ErrBadSnapshot
	}
	if snapshot.Stats.Generation != snapshot.Generation ||
		snapshot.Stats.Registered != int64(snapshot.HouseSeq) {
		return ErrBadSnapshot
	}
	if snapshot.Stats.Placed < 0 || snapshot.Stats.Removed < 0 || snapshot.Stats.Released < 0 {
		return ErrBadSnapshot
	}
	if int64(len(snapshot.Pieces)) != snapshot.Stats.Placed-snapshot.Stats.Removed-snapshot.Stats.Released {
		return ErrBadSnapshot
	}

	newHouses := make(map[string]*houseState, len(snapshot.Houses))
	seenSequences := make(map[uint64]struct{}, len(snapshot.Houses))
	var head, tail *houseState
	liveHouses := 0
	totalSlots := 0
	ownerHouseCounts := make(map[string]int)
	expiryBuckets := make(map[uint64][]*houseState)

	for _, view := range snapshot.Houses {
		if view.HouseID == "" || view.OwnerID == "" || view.ZoneID == "" ||
			view.Slots <= 0 || view.Sequence == 0 || view.LeaseUntil == 0 {
			return ErrBadSnapshot
		}
		if _, exists := newHouses[view.HouseID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := seenSequences[view.Sequence]; exists {
			return ErrBadSnapshot
		}
		if view.Occupied < 0 || view.Occupied > view.Slots {
			return ErrBadSnapshot
		}

		seenSequences[view.Sequence] = struct{}{}
		house := &houseState{
			house: view,
			slots: newSlotTable(view.Slots),
			live:  view.LeaseUntil > snapshot.Generation,
		}
		newHouses[view.HouseID] = house
		appendHouseToOrderInto(&head, &tail, house)

		totalSlots += view.Slots
		if house.live {
			liveHouses++
			ownerHouseCounts[view.OwnerID]++
			expiryBuckets[view.LeaseUntil] = append(expiryBuckets[view.LeaseUntil], house)
		}
	}

	if snapshot.HouseSeq > 0 && snapshot.HouseSeq < uint64(len(seenSequences)) {
		return ErrBadSnapshot
	}

	newPieces := make(map[string]*pieceState, len(snapshot.Pieces))
	newKinds := make(map[string]*kindState)
	restoredOwnerUsage := make(map[string]int)

	for _, view := range snapshot.Pieces {
		if view.PieceID == "" || view.HouseID == "" || view.KindID == "" {
			return ErrBadSnapshot
		}
		if _, exists := newPieces[view.PieceID]; exists {
			return ErrBadSnapshot
		}
		house := newHouses[view.HouseID]
		if house == nil {
			return ErrBadSnapshot
		}
		if view.Slot < 0 || view.Slot >= house.house.Slots {
			return ErrBadSnapshot
		}
		piece := &pieceState{placement: view}
		newPieces[view.PieceID] = piece
		appendPieceToHouseLocked(house, piece)
		if !house.slots.claim(house.house.Slots, view.Slot) {
			return ErrBadSnapshot
		}

		kind := newKinds[view.KindID]
		if kind == nil {
			kind = &kindState{}
			newKinds[view.KindID] = kind
		}
		kind.count++
		appendPieceToKindLocked(kind, piece)
		kind.changeHouseCount(view.HouseID, 1)

		restoredOwnerUsage[house.house.OwnerID]++
	}

	for _, house := range newHouses {
		if house.slots.occupied() != house.house.Occupied {
			return ErrBadSnapshot
		}
	}
	if len(restoredOwnerUsage) != len(snapshot.OwnerUsage) {
		return ErrBadSnapshot
	}
	for ownerID, usage := range restoredOwnerUsage {
		if snapshot.OwnerUsage[ownerID] != usage {
			return ErrBadSnapshot
		}
	}

	newOwners := make(map[string]ownerAccount, len(ownerHouseCounts)+len(restoredOwnerUsage))
	for ownerID, houseCount := range ownerHouseCounts {
		account := newOwners[ownerID]
		account.houses = houseCount
		newOwners[ownerID] = account
	}
	for ownerID, pieceCount := range restoredOwnerUsage {
		account := newOwners[ownerID]
		account.pieces = pieceCount
		newOwners[ownerID] = account
	}
	liveOwnerCount := len(ownerHouseCounts)

	newOwnerLimits := make(map[string]int, len(snapshot.OwnerLimit))
	for ownerID, limit := range snapshot.OwnerLimit {
		if ownerID == "" || limit <= 0 {
			return ErrBadSnapshot
		}
		newOwnerLimits[ownerID] = limit
	}

	if snapshot.Stats.Houses != liveHouses ||
		snapshot.Stats.Pieces != len(newPieces) ||
		snapshot.Stats.Owners != len(ownerHouseCounts) ||
		snapshot.Stats.Kinds != len(newKinds) ||
		snapshot.Stats.Slots != totalSlots {
		return ErrBadSnapshot
	}

	var cursor *houseState
	cursorSequence := uint64(snapshot.Cursor)
	if cursorSequence != 0 {
		for house := head; house != nil; house = house.sweepNext {
			if house.house.Sequence == cursorSequence {
				cursor = house
				break
			}
		}
		if cursor == nil {
			return ErrBadSnapshot
		}
	}

	restoredStats := snapshot.Stats
	restoredStats.Generation = snapshot.Generation
	restoredStats.Houses = liveHouses
	restoredStats.Pieces = len(newPieces)
	restoredStats.Owners = len(ownerHouseCounts)
	restoredStats.Kinds = len(newKinds)
	restoredStats.Slots = totalSlots

	h.cfg = snapshot.Config
	h.generation = snapshot.Generation
	h.houseSeq = snapshot.HouseSeq
	h.houses = newHouses
	h.pieces = newPieces
	h.kinds = newKinds
	h.houseHead = head
	h.houseTail = tail
	h.sweepCursor = cursor
	h.sweepCursorSeq = cursorSequence
	h.expiryBuckets = expiryBuckets
	h.liveHouses = liveHouses
	h.totalSlots = totalSlots
	h.ownerLimit = newOwnerLimits
	h.owners = newOwners
	h.liveOwnerCount = liveOwnerCount
	h.stats = restoredStats
	return nil
}

func appendHouseToOrderInto(head **houseState, tail **houseState, house *houseState) {
	house.sweepPrev = *tail
	house.sweepNext = nil
	if *tail != nil {
		(*tail).sweepNext = house
	} else {
		*head = house
	}
	*tail = house
}
