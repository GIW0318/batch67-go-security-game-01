package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sync"
)

// errNotImplemented is retained for compatibility with the original stub.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the inventory slot compactor.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrInventoryUnknown = errors.New("inventory not found")
	ErrInventoryExists  = errors.New("inventory already open")
	ErrPlayerLimit      = errors.New("player capacity reached")
	ErrSlotRange        = errors.New("slot out of range")
	ErrSlotEmpty        = errors.New("slot is empty")
	ErrSlotOccupied     = errors.New("slot holds a different item")
	ErrSlotLimit        = errors.New("no free slot available")
	ErrStackLimit       = errors.New("stack limit reached")
	ErrItemUnknown      = errors.New("item not found")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// InventoryConfig bounds one compactor.
type InventoryConfig struct {
	MaxSlots      int // slots one inventory may hold
	MaxStack      int // units one slot may hold
	MaxPlayers    int // inventories that may stay open at once
	MoveBudget    int // candidate slots one move may compare
	CompactBudget int // empty slots one compaction pass may reclaim
}

// SlotState is the visible state of one occupied slot.
type SlotState struct {
	PlayerID string
	Slot     int
	ItemID   string
	Count    int
	Revision uint64
}

// ItemView is the visible location of one item.
type ItemView struct {
	PlayerID string
	ItemID   string
	Slot     int
	Count    int
}

// SlotMove is the outcome of one accepted move.
type SlotMove struct {
	PlayerID string
	From     int
	To       int
	ItemID   string
	Count    int // stack now held by the destination slot
	Merged   bool
	Revision uint64
}

// SlotSwap is the outcome of one accepted swap.
type SlotSwap struct {
	PlayerID string
	First    SlotState
	Second   SlotState
	Revision uint64
}

// CompactionReport is the outcome of one slot compaction pass.
type CompactionReport struct {
	PlayerID       string // empty for a pass over every inventory
	SlotsBefore    int
	SlotsAfter     int
	SlotsInspected int
	Reclaimed      int // empty slots removed
	ItemsMoved     int // occupied stacks pulled down
	BudgetLeft     int // reclaims the pass was allowed but did not use
	Done           bool
	Generation     uint64
}

// InventoryStats counts the activity of one compactor.
type InventoryStats struct {
	Players    int
	Slots      int // occupied slots across open inventories
	Items      int // distinct item identifiers across open inventories
	Free       int // free slots across open inventories
	Puts       int64
	Moves      int64
	Merges     int64
	Swaps      int64
	Removed    int64
	Reclaimed  int64
	Rejected   int64
	Examined   int // slots inspected by the last compaction pass
	Revision   uint64
	Generation uint64
}

const (
	snapshotMagic             = "GSBINVC1"
	snapshotVersion    uint16 = 1
	snapshotHeaderSize        = 20
)

// inventorySlot is one position in the sparse slot table. The tree fields use
// one-based node identifiers; zero means no child.
type inventorySlot struct {
	itemID   string
	count    int
	revision uint64
	priority uint32
	occupied bool
	left     int
	right    int
}

// freeMinHeap is an exact indexed min-heap of free slot positions in the
// currently configured range.
type freeMinHeap struct {
	items    []int
	position []int
}

func newFreeMinHeap(size int) *freeMinHeap {
	heap := &freeMinHeap{
		items:    make([]int, 0, size),
		position: make([]int, size),
	}
	for i := range heap.position {
		heap.position[i] = -1
	}
	for slot := 0; slot < size; slot++ {
		heap.push(slot)
	}
	return heap
}

func buildFreeMinHeap(slots []inventorySlot, limit int) *freeMinHeap {
	if limit > len(slots) {
		limit = len(slots)
	}
	heap := &freeMinHeap{
		items:    make([]int, 0, limit),
		position: make([]int, len(slots)),
	}
	for i := range heap.position {
		heap.position[i] = -1
	}
	for slot := 0; slot < limit; slot++ {
		if !slots[slot].occupied {
			heap.push(slot)
		}
	}
	return heap
}

func (h *freeMinHeap) Len() int { return len(h.items) }

func (h *freeMinHeap) swap(i, j int) {
	h.items[i], h.items[j] = h.items[j], h.items[i]
	h.position[h.items[i]] = i
	h.position[h.items[j]] = j
}

func (h *freeMinHeap) less(i, j int) bool { return h.items[i] < h.items[j] }

func (h *freeMinHeap) siftUp(index int) {
	for index > 0 {
		parent := (index - 1) / 2
		if !h.less(index, parent) {
			break
		}
		h.swap(index, parent)
		index = parent
	}
}

func (h *freeMinHeap) siftDown(index int) {
	size := len(h.items)
	for {
		left := 2*index + 1
		right := left + 1
		best := index
		if left < size && h.less(left, best) {
			best = left
		}
		if right < size && h.less(right, best) {
			best = right
		}
		if best == index {
			return
		}
		h.swap(index, best)
		index = best
	}
}

func (h *freeMinHeap) push(slot int) {
	if slot < 0 || slot >= len(h.position) || h.position[slot] >= 0 {
		return
	}
	h.position[slot] = len(h.items)
	h.items = append(h.items, slot)
	h.siftUp(len(h.items) - 1)
}

func (h *freeMinHeap) remove(slot int) {
	index := h.position[slot]
	if index < 0 {
		return
	}
	last := len(h.items) - 1
	if index != last {
		h.swap(index, last)
	}
	h.items = h.items[:last]
	h.position[slot] = -1
	if index < len(h.items) {
		h.siftUp(index)
		h.siftDown(index)
	}
}

func (h *freeMinHeap) popMin() int {
	slot := h.items[0]
	h.remove(slot)
	return slot
}

// inventory is one player inventory and its ordered item-slot tree.
type inventory struct {
	playerID  string
	slots     []inventorySlot
	root      int
	occupied  int
	itemKinds int
	free      *freeMinHeap
}

// InventorySlotCompactor arbitrates item placement, slot moves and swaps, and
// the slot and item index compaction passes that keep empty positions out of
// the layout.
type InventorySlotCompactor struct {
	cfg InventoryConfig

	mu          sync.Mutex
	generation  uint64
	revision    uint64
	inventories map[string]*inventory
	itemRefs    map[string]int
	stats       InventoryStats
}

func normalizeConfig(cfg InventoryConfig) InventoryConfig {
	if cfg.MaxSlots <= 0 {
		cfg.MaxSlots = 64
	}
	if cfg.MaxStack <= 0 {
		cfg.MaxStack = 9
	}
	if cfg.MaxPlayers <= 0 {
		cfg.MaxPlayers = 8
	}
	if cfg.MoveBudget < 0 {
		cfg.MoveBudget = 16
	}
	if cfg.CompactBudget < 0 {
		cfg.CompactBudget = 16
	}
	return cfg
}

func validConfig(cfg InventoryConfig) bool {
	return cfg.MaxSlots > 0 && cfg.MaxStack > 0 && cfg.MaxPlayers > 0 &&
		cfg.MoveBudget >= 0 && cfg.CompactBudget >= 0
}

// NewInventorySlotCompactor builds a usable, empty compactor with the given
// bounds. The compactor starts at generation 1 and revision 0.
func NewInventorySlotCompactor(cfg InventoryConfig) *InventorySlotCompactor {
	cfg = normalizeConfig(cfg)
	return &InventorySlotCompactor{
		cfg:         cfg,
		generation:  1,
		inventories: make(map[string]*inventory),
		itemRefs:    make(map[string]int),
		stats:       InventoryStats{Generation: 1},
	}
}

// Config returns the bounds the compactor was built with.
func (s *InventorySlotCompactor) Config() InventoryConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Configure replaces the bounds without touching open inventories, their slots
// or their item indexes. Existing positions outside a shrunk range remain
// readable as historical slots.
func (s *InventorySlotCompactor) Configure(cfg InventoryConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validConfig(cfg) {
		s.stats.Rejected++
		return ErrInvalidArgument
	}
	s.cfg = cfg
	for _, inv := range s.inventories {
		if len(inv.slots) < cfg.MaxSlots {
			grown := make([]inventorySlot, cfg.MaxSlots)
			copy(grown, inv.slots)
			inv.slots = grown
		}
		inv.free = buildFreeMinHeap(inv.slots, cfg.MaxSlots)
	}
	s.stats.Free = 0
	for _, inv := range s.inventories {
		s.stats.Free += inv.free.Len()
	}
	return nil
}

// Generation reports the current compactor generation.
func (s *InventorySlotCompactor) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// Revision reports the current compactor revision.
func (s *InventorySlotCompactor) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

// Stats returns a consistent copy of the counters.
func (s *InventorySlotCompactor) Stats() InventoryStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *InventorySlotCompactor) rejectLocked() {
	s.stats.Rejected++
}

func (s *InventorySlotCompactor) bumpRevisionLocked() uint64 {
	s.revision++
	s.stats.Revision = s.revision
	return s.revision
}

func slotPriority(slot int) uint32 {
	x := uint32(slot) + 0x9e3779b9
	x = (x ^ (x >> 16)) * 0x85ebca6b
	x = (x ^ (x >> 13)) * 0xc2b2ae35
	return x ^ (x >> 16)
}

func slotView(playerID string, slot int, state inventorySlot) SlotState {
	return SlotState{
		PlayerID: playerID,
		Slot:     slot,
		ItemID:   state.itemID,
		Count:    state.count,
		Revision: state.revision,
	}
}

// compareTreapKeys orders nodes by item identifier and then by slot index.
func compareTreapKeys(rootSlot, nodeSlot int, slots []inventorySlot) int {
	leftItem := slots[rootSlot].itemID
	rightItem := slots[nodeSlot].itemID
	if leftItem < rightItem {
		return -1
	}
	if leftItem > rightItem {
		return 1
	}
	if rootSlot < nodeSlot {
		return -1
	}
	if rootSlot > nodeSlot {
		return 1
	}
	return 0
}

func rotateTreapRight(rootID int, slots []inventorySlot) int {
	root := rootID - 1
	leftID := slots[root].left
	left := leftID - 1
	slots[root].left = slots[left].right
	slots[left].right = rootID
	return leftID
}

func rotateTreapLeft(rootID int, slots []inventorySlot) int {
	root := rootID - 1
	rightID := slots[root].right
	right := rightID - 1
	slots[root].right = slots[right].left
	slots[right].left = rootID
	return rightID
}

func treapInsert(rootID, nodeSlot int, slots []inventorySlot) int {
	if rootID == 0 {
		slots[nodeSlot].left = 0
		slots[nodeSlot].right = 0
		if slots[nodeSlot].priority == 0 {
			slots[nodeSlot].priority = slotPriority(nodeSlot)
		}
		return nodeSlot + 1
	}
	rootSlot := rootID - 1
	comparison := compareTreapKeys(rootSlot, nodeSlot, slots)
	if comparison < 0 {
		slots[rootSlot].right = treapInsert(slots[rootSlot].right, nodeSlot, slots)
		childID := slots[rootSlot].right
		if slots[childID-1].priority > slots[rootSlot].priority {
			return rotateTreapLeft(rootID, slots)
		}
	} else if comparison > 0 {
		slots[rootSlot].left = treapInsert(slots[rootSlot].left, nodeSlot, slots)
		childID := slots[rootSlot].left
		if slots[childID-1].priority > slots[rootSlot].priority {
			return rotateTreapRight(rootID, slots)
		}
	}
	return rootID
}

func treapRemove(rootID, keySlot int, slots []inventorySlot) int {
	if rootID == 0 {
		return 0
	}
	rootSlot := rootID - 1
	comparison := compareTreapKeys(rootSlot, keySlot, slots)
	if comparison < 0 {
		slots[rootSlot].right = treapRemove(slots[rootSlot].right, keySlot, slots)
		return rootID
	}
	if comparison > 0 {
		slots[rootSlot].left = treapRemove(slots[rootSlot].left, keySlot, slots)
		return rootID
	}

	leftID := slots[rootSlot].left
	rightID := slots[rootSlot].right
	if leftID == 0 {
		return rightID
	}
	if rightID == 0 {
		return leftID
	}
	if slots[leftID-1].priority > slots[rightID-1].priority {
		newRoot := rotateTreapRight(rootID, slots)
		newRootSlot := newRoot - 1
		slots[newRootSlot].right = treapRemove(slots[newRootSlot].right, keySlot, slots)
		return newRoot
	}
	newRoot := rotateTreapLeft(rootID, slots)
	newRootSlot := newRoot - 1
	slots[newRootSlot].left = treapRemove(slots[newRootSlot].left, keySlot, slots)
	return newRoot
}

func firstItemSlot(rootID int, itemID string, slots []inventorySlot) (int, bool) {
	best := -1
	for currentID := rootID; currentID != 0; {
		currentSlot := currentID - 1
		currentItem := slots[currentSlot].itemID
		switch {
		case currentItem == itemID:
			best = currentSlot
			currentID = slots[currentSlot].left
		case itemID < currentItem:
			currentID = slots[currentSlot].left
		default:
			currentID = slots[currentSlot].right
		}
	}
	return best, best >= 0
}

// treapSuccessorSlot returns the node with the smallest composite key greater
// than the key currently stored at targetSlot.
func treapSuccessorSlot(rootID, targetSlot int, slots []inventorySlot) int {
	successorID := 0
	currentID := rootID
	for currentID != 0 {
		currentSlot := currentID - 1
		if compareTreapKeys(currentSlot, targetSlot, slots) > 0 {
			successorID = currentID
			currentID = slots[currentSlot].left
		} else {
			currentID = slots[currentSlot].right
		}
	}
	return successorID
}

// findMergeSlot returns the lowest occupied slot of itemID whose stack can
// receive count without exceeding maxStack.
func findMergeSlot(rootID int, itemID string, count, maxStack int, slots []inventorySlot) int {
	slot, ok := firstItemSlot(rootID, itemID, slots)
	if !ok {
		return -1
	}
	for {
		if slots[slot].count+count <= maxStack {
			return slot
		}
		nextID := treapSuccessorSlot(rootID, slot, slots)
		if nextID == 0 {
			return -1
		}
		nextSlot := nextID - 1
		if slots[nextSlot].itemID != itemID {
			return -1
		}
		slot = nextSlot
	}
}

func itemViewsLocked(inv *inventory) []ItemView {
	views := make([]ItemView, 0, inv.itemKinds)
	var stack []int
	currentID := inv.root
	lastItem := ""
	haveLast := false
	for currentID != 0 || len(stack) > 0 {
		for currentID != 0 {
			stack = append(stack, currentID)
			currentID = inv.slots[currentID-1].left
		}
		nodeID := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		slot := nodeID - 1
		state := inv.slots[slot]
		if !haveLast || state.itemID != lastItem {
			views = append(views, ItemView{
				PlayerID: inv.playerID,
				ItemID:   state.itemID,
				Slot:     slot,
				Count:    state.count,
			})
			lastItem = state.itemID
			haveLast = true
		}
		currentID = state.right
	}
	return views
}

func (s *InventorySlotCompactor) releaseItemKindsLocked(inv *inventory) {
	var stack []int
	currentID := inv.root
	lastItem := ""
	haveLast := false
	for currentID != 0 || len(stack) > 0 {
		for currentID != 0 {
			stack = append(stack, currentID)
			currentID = inv.slots[currentID-1].left
		}
		nodeID := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		slot := nodeID - 1
		itemID := inv.slots[slot].itemID
		if !haveLast || itemID != lastItem {
			s.itemRefs[itemID]--
			if s.itemRefs[itemID] <= 0 {
				delete(s.itemRefs, itemID)
				s.stats.Items--
			}
			lastItem = itemID
			haveLast = true
		}
		currentID = inv.slots[slot].right
	}
}

func (s *InventorySlotCompactor) removeOccupiedSlotLocked(inv *inventory, slot int) {
	itemID := inv.slots[slot].itemID
	inv.root = treapRemove(inv.root, slot, inv.slots)
	inv.slots[slot] = inventorySlot{priority: slotPriority(slot)}
	inv.occupied--
	s.stats.Slots--
	if slot < s.cfg.MaxSlots {
		inv.free.push(slot)
		s.stats.Free++
	}

	if _, ok := firstItemSlot(inv.root, itemID, inv.slots); !ok {
		inv.itemKinds--
		s.itemRefs[itemID]--
		if s.itemRefs[itemID] <= 0 {
			delete(s.itemRefs, itemID)
			s.stats.Items--
		}
	}
}

func (s *InventorySlotCompactor) relocateStackLocked(inv *inventory, from, to int, revision uint64) {
	oldStack := inv.slots[from]
	inv.root = treapRemove(inv.root, from, inv.slots)
	inv.slots[from] = inventorySlot{priority: slotPriority(from)}
	inv.free.push(from)
	inv.free.remove(to)

	destination := &inv.slots[to]
	destination.itemID = oldStack.itemID
	destination.count = oldStack.count
	destination.revision = revision
	destination.priority = slotPriority(to)
	destination.occupied = true
	destination.left = 0
	destination.right = 0
	inv.root = treapInsert(inv.root, to, inv.slots)
}

// Open creates an empty inventory for one player.
func (s *InventorySlotCompactor) Open(playerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if playerID == "" {
		s.rejectLocked()
		return ErrInvalidArgument
	}
	if _, exists := s.inventories[playerID]; exists {
		s.rejectLocked()
		return ErrInventoryExists
	}
	if len(s.inventories) >= s.cfg.MaxPlayers {
		s.rejectLocked()
		return ErrPlayerLimit
	}

	inv := &inventory{
		playerID: playerID,
		slots:    make([]inventorySlot, s.cfg.MaxSlots),
		free:     newFreeMinHeap(s.cfg.MaxSlots),
	}
	s.inventories[playerID] = inv
	s.stats.Players = len(s.inventories)
	s.stats.Free += s.cfg.MaxSlots
	return nil
}

// Close drops one open inventory together with its slots and item index.
func (s *InventorySlotCompactor) Close(playerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	inv, exists := s.inventories[playerID]
	if !exists {
		s.rejectLocked()
		return ErrInventoryUnknown
	}

	s.releaseItemKindsLocked(inv)
	s.stats.Slots -= inv.occupied
	s.stats.Free -= inv.free.Len()
	delete(s.inventories, playerID)
	s.stats.Players = len(s.inventories)
	return nil
}

// Put places count units of one item in the lowest occupied matching slot with
// room, otherwise in the lowest free slot.
func (s *InventorySlotCompactor) Put(playerID, itemID string, count int) (SlotState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if playerID == "" || itemID == "" || count <= 0 {
		s.rejectLocked()
		return SlotState{}, ErrInvalidArgument
	}
	inv := s.inventories[playerID]
	if inv == nil {
		s.rejectLocked()
		return SlotState{}, ErrInventoryUnknown
	}
	if count > s.cfg.MaxStack {
		s.rejectLocked()
		return SlotState{}, ErrStackLimit
	}

	if target := findMergeSlot(inv.root, itemID, count, s.cfg.MaxStack, inv.slots); target >= 0 {
		revision := s.bumpRevisionLocked()
		inv.slots[target].count += count
		inv.slots[target].revision = revision
		s.stats.Puts++
		return slotView(playerID, target, inv.slots[target]), nil
	}

	if inv.free.Len() == 0 {
		s.rejectLocked()
		return SlotState{}, ErrSlotLimit
	}
	slot := inv.free.popMin()
	revision := s.bumpRevisionLocked()
	state := &inv.slots[slot]
	wasKnown := false
	if _, ok := firstItemSlot(inv.root, itemID, inv.slots); ok {
		wasKnown = true
	}
	state.itemID = itemID
	state.count = count
	state.revision = revision
	state.priority = slotPriority(slot)
	state.occupied = true
	state.left = 0
	state.right = 0
	inv.root = treapInsert(inv.root, slot, inv.slots)
	inv.occupied++
	s.stats.Slots++
	s.stats.Free--
	s.stats.Puts++
	if !wasKnown {
		inv.itemKinds++
		if s.itemRefs[itemID] == 0 {
			s.stats.Items++
		}
		s.itemRefs[itemID]++
	}
	return slotView(playerID, slot, *state), nil
}

// Remove takes count units from the lowest slot holding itemID.
func (s *InventorySlotCompactor) Remove(playerID, itemID string, count int) (SlotState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if playerID == "" || itemID == "" || count <= 0 {
		s.rejectLocked()
		return SlotState{}, ErrInvalidArgument
	}
	inv := s.inventories[playerID]
	if inv == nil {
		s.rejectLocked()
		return SlotState{}, ErrInventoryUnknown
	}
	slot, ok := firstItemSlot(inv.root, itemID, inv.slots)
	if !ok {
		s.rejectLocked()
		return SlotState{}, ErrItemUnknown
	}
	state := inv.slots[slot]
	if count > state.count {
		s.rejectLocked()
		return SlotState{}, ErrInvalidArgument
	}

	revision := s.bumpRevisionLocked()
	s.stats.Removed++
	if count == state.count {
		result := SlotState{
			PlayerID: playerID,
			Slot:     slot,
			ItemID:   itemID,
			Count:    0,
			Revision: revision,
		}
		s.removeOccupiedSlotLocked(inv, slot)
		return result, nil
	}

	state.count -= count
	state.revision = revision
	inv.slots[slot] = state
	return slotView(playerID, slot, state), nil
}

// Move transfers the whole stack from fromSlot to toSlot.
func (s *InventorySlotCompactor) Move(playerID string, fromSlot, toSlot int) (SlotMove, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if playerID == "" {
		s.rejectLocked()
		return SlotMove{}, ErrInvalidArgument
	}
	inv := s.inventories[playerID]
	if inv == nil {
		s.rejectLocked()
		return SlotMove{}, ErrInventoryUnknown
	}
	maxSlots := s.cfg.MaxSlots
	if fromSlot < 0 || fromSlot >= maxSlots || toSlot < 0 || toSlot >= maxSlots {
		s.rejectLocked()
		return SlotMove{}, ErrSlotRange
	}
	if fromSlot == toSlot {
		s.rejectLocked()
		return SlotMove{}, ErrInvalidArgument
	}
	if !inv.slots[fromSlot].occupied {
		s.rejectLocked()
		return SlotMove{}, ErrSlotEmpty
	}

	source := inv.slots[fromSlot]
	target := &inv.slots[toSlot]
	if target.occupied {
		if target.itemID != source.itemID {
			s.rejectLocked()
			return SlotMove{}, ErrSlotOccupied
		}
		if source.count+target.count > s.cfg.MaxStack {
			s.rejectLocked()
			return SlotMove{}, ErrStackLimit
		}

		revision := s.bumpRevisionLocked()
		mergedCount := source.count + target.count
		target.count = mergedCount
		target.revision = revision
		s.removeOccupiedSlotLocked(inv, fromSlot)
		s.stats.Moves++
		s.stats.Merges++
		return SlotMove{
			PlayerID: playerID,
			From:     fromSlot,
			To:       toSlot,
			ItemID:   source.itemID,
			Count:    mergedCount,
			Merged:   true,
			Revision: revision,
		}, nil
	}

	revision := s.bumpRevisionLocked()
	s.relocateStackLocked(inv, fromSlot, toSlot, revision)
	s.stats.Moves++
	return SlotMove{
		PlayerID: playerID,
		From:     fromSlot,
		To:       toSlot,
		ItemID:   source.itemID,
		Count:    source.count,
		Merged:   false,
		Revision: revision,
	}, nil
}

// Swap exchanges the complete stacks at two occupied distinct slots.
func (s *InventorySlotCompactor) Swap(playerID string, firstSlot, secondSlot int) (SlotSwap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if playerID == "" {
		s.rejectLocked()
		return SlotSwap{}, ErrInvalidArgument
	}
	inv := s.inventories[playerID]
	if inv == nil {
		s.rejectLocked()
		return SlotSwap{}, ErrInventoryUnknown
	}
	maxSlots := s.cfg.MaxSlots
	if firstSlot < 0 || firstSlot >= maxSlots || secondSlot < 0 || secondSlot >= maxSlots {
		s.rejectLocked()
		return SlotSwap{}, ErrSlotRange
	}
	if firstSlot == secondSlot {
		s.rejectLocked()
		return SlotSwap{}, ErrInvalidArgument
	}
	if !inv.slots[firstSlot].occupied || !inv.slots[secondSlot].occupied {
		s.rejectLocked()
		return SlotSwap{}, ErrSlotEmpty
	}

	first := inv.slots[firstSlot]
	second := inv.slots[secondSlot]
	inv.root = treapRemove(inv.root, firstSlot, inv.slots)
	inv.root = treapRemove(inv.root, secondSlot, inv.slots)

	revision := s.bumpRevisionLocked()
	inv.slots[firstSlot].itemID = second.itemID
	inv.slots[firstSlot].count = second.count
	inv.slots[firstSlot].revision = revision
	inv.slots[firstSlot].priority = slotPriority(firstSlot)
	inv.slots[firstSlot].occupied = true
	inv.slots[firstSlot].left = 0
	inv.slots[firstSlot].right = 0

	inv.slots[secondSlot].itemID = first.itemID
	inv.slots[secondSlot].count = first.count
	inv.slots[secondSlot].revision = revision
	inv.slots[secondSlot].priority = slotPriority(secondSlot)
	inv.slots[secondSlot].occupied = true
	inv.slots[secondSlot].left = 0
	inv.slots[secondSlot].right = 0

	inv.root = treapInsert(inv.root, firstSlot, inv.slots)
	inv.root = treapInsert(inv.root, secondSlot, inv.slots)
	s.stats.Swaps++

	return SlotSwap{
		PlayerID: playerID,
		First:    slotView(playerID, firstSlot, inv.slots[firstSlot]),
		Second:   slotView(playerID, secondSlot, inv.slots[secondSlot]),
		Revision: revision,
	}, nil
}

// Lookup reports the lowest slot that holds one item.
func (s *InventorySlotCompactor) Lookup(playerID, itemID string) (ItemView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.inventories[playerID]
	if inv == nil {
		return ItemView{}, false
	}
	slot, ok := firstItemSlot(inv.root, itemID, inv.slots)
	if !ok {
		return ItemView{}, false
	}
	state := inv.slots[slot]
	return ItemView{
		PlayerID: playerID,
		ItemID:   itemID,
		Slot:     slot,
		Count:    state.count,
	}, true
}

// SlotAt reports one occupied slot.
func (s *InventorySlotCompactor) SlotAt(playerID string, slot int) (SlotState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.inventories[playerID]
	if inv == nil || slot < 0 || slot >= len(inv.slots) || !inv.slots[slot].occupied {
		return SlotState{}, false
	}
	return slotView(playerID, slot, inv.slots[slot]), true
}

// Slots reports every occupied slot in ascending slot order.
func (s *InventorySlotCompactor) Slots(playerID string) []SlotState {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.inventories[playerID]
	if inv == nil {
		return nil
	}
	var result []SlotState
	for slot := range inv.slots {
		if inv.slots[slot].occupied {
			result = append(result, slotView(playerID, slot, inv.slots[slot]))
		}
	}
	return result
}

// Items reports every distinct item in ascending identifier order.
func (s *InventorySlotCompactor) Items(playerID string) []ItemView {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.inventories[playerID]
	if inv == nil {
		return nil
	}
	return itemViewsLocked(inv)
}

// Occupied reports how many slots of one inventory hold an item.
func (s *InventorySlotCompactor) Occupied(playerID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inv := s.inventories[playerID]; inv != nil {
		return inv.occupied
	}
	return 0
}

// FreeSlots reports how many configured slots of one inventory are free.
func (s *InventorySlotCompactor) FreeSlots(playerID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inv := s.inventories[playerID]; inv != nil {
		return inv.free.Len()
	}
	return 0
}

func compactInventoryLocked(s *InventorySlotCompactor, inv *inventory, budget int) CompactionReport {
	before := inv.occupied
	report := CompactionReport{
		PlayerID:    inv.playerID,
		SlotsBefore: before,
		SlotsAfter:  before,
		Generation:  s.generation,
	}
	if budget <= 0 {
		return report
	}

	write := 0
	reclaimed := 0
	moved := 0
	inspected := 0
	completed := true
	for read := 0; read < s.cfg.MaxSlots; read++ {
		inspected++
		if !inv.slots[read].occupied {
			continue
		}
		if write != read {
			revision := inv.slots[read].revision
			s.relocateStackLocked(inv, read, write, revision)
			moved++
			reclaimed++
			write++
			if reclaimed >= budget {
				if read < s.cfg.MaxSlots-1 {
					completed = false
				}
				break
			}
		} else {
			write++
		}
	}

	report.SlotsInspected = inspected
	report.Reclaimed = reclaimed
	report.ItemsMoved = moved
	report.BudgetLeft = budget - reclaimed
	report.Done = completed
	return report
}

// Compact reclaims at most CompactBudget internal empty positions in one
// inventory and renumbers the affected item index entries.
func (s *InventorySlotCompactor) Compact(playerID string) (CompactionReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if playerID == "" {
		s.rejectLocked()
		return CompactionReport{}, ErrInvalidArgument
	}
	inv := s.inventories[playerID]
	if inv == nil {
		s.rejectLocked()
		return CompactionReport{}, ErrInventoryUnknown
	}
	report := compactInventoryLocked(s, inv, s.cfg.CompactBudget)
	s.stats.Reclaimed += int64(report.Reclaimed)
	s.stats.Examined = report.SlotsInspected
	return report, nil
}

// CompactAll runs one bounded compaction pass over every open inventory.
func (s *InventorySlotCompactor) CompactAll() (CompactionReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	aggregate := CompactionReport{Generation: s.generation, Done: true}
	totalBudget := 0
	totalInspected := 0
	for _, inv := range s.inventories {
		report := compactInventoryLocked(s, inv, s.cfg.CompactBudget)
		aggregate.SlotsBefore += report.SlotsBefore
		aggregate.SlotsAfter += report.SlotsAfter
		aggregate.SlotsInspected += report.SlotsInspected
		aggregate.Reclaimed += report.Reclaimed
		aggregate.ItemsMoved += report.ItemsMoved
		aggregate.BudgetLeft += report.BudgetLeft
		aggregate.Done = aggregate.Done && report.Done
		totalBudget += s.cfg.CompactBudget
		totalInspected += report.SlotsInspected
	}
	aggregate.PlayerID = ""
	aggregate.BudgetLeft = totalBudget - aggregate.Reclaimed
	s.stats.Reclaimed += int64(aggregate.Reclaimed)
	s.stats.Examined = totalInspected
	return aggregate, nil
}

type snapshotEncoder struct {
	buffer []byte
}

func (e *snapshotEncoder) u16(value uint16) {
	var encoded [2]byte
	binary.LittleEndian.PutUint16(encoded[:], value)
	e.buffer = append(e.buffer, encoded[:]...)
}

func (e *snapshotEncoder) u32(value uint32) {
	var encoded [4]byte
	binary.LittleEndian.PutUint32(encoded[:], value)
	e.buffer = append(e.buffer, encoded[:]...)
}

func (e *snapshotEncoder) u64(value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	e.buffer = append(e.buffer, encoded[:]...)
}

func (e *snapshotEncoder) string(value string) {
	e.u32(uint32(len(value)))
	e.buffer = append(e.buffer, value...)
}

type snapshotDecoder struct {
	buffer []byte
	pos    int
}

func (d *snapshotDecoder) u32() (uint32, error) {
	if d.pos+4 > len(d.buffer) {
		return 0, ErrBadSnapshot
	}
	value := binary.LittleEndian.Uint32(d.buffer[d.pos:])
	d.pos += 4
	return value, nil
}

func (d *snapshotDecoder) u64() (uint64, error) {
	if d.pos+8 > len(d.buffer) {
		return 0, ErrBadSnapshot
	}
	value := binary.LittleEndian.Uint64(d.buffer[d.pos:])
	d.pos += 8
	return value, nil
}

func (d *snapshotDecoder) stringValue() (string, error) {
	length, err := d.u32()
	if err != nil {
		return "", err
	}
	if uint64(length) > uint64(len(d.buffer)-d.pos) {
		return "", ErrBadSnapshot
	}
	value := string(d.buffer[d.pos : d.pos+int(length)])
	d.pos += int(length)
	return value, nil
}

type snapshotSlotData struct {
	slot     int
	itemID   string
	count    int
	revision uint64
}

type snapshotInventoryData struct {
	playerID string
	slots    []snapshotSlotData
}

func encodeSnapshotLocked(s *InventorySlotCompactor) []byte {
	encoder := &snapshotEncoder{}
	encoder.u64(s.generation)
	encoder.u64(s.revision)
	encoder.u64(uint64(s.stats.Puts))
	encoder.u64(uint64(s.stats.Moves))
	encoder.u64(uint64(s.stats.Merges))
	encoder.u64(uint64(s.stats.Swaps))
	encoder.u64(uint64(s.stats.Removed))
	encoder.u64(uint64(s.stats.Reclaimed))
	encoder.u64(uint64(s.stats.Rejected))
	encoder.u32(uint32(s.stats.Examined))
	encoder.u32(uint32(s.cfg.MaxSlots))
	encoder.u32(uint32(s.cfg.MaxStack))
	encoder.u32(uint32(s.cfg.MaxPlayers))
	encoder.u32(uint32(s.cfg.MoveBudget))
	encoder.u32(uint32(s.cfg.CompactBudget))

	playerIDs := make([]string, 0, len(s.inventories))
	for playerID := range s.inventories {
		playerIDs = append(playerIDs, playerID)
	}
	// Sorting keeps emitted snapshots deterministic without changing semantics.
	for i := 0; i < len(playerIDs); i++ {
		for j := i + 1; j < len(playerIDs); j++ {
			if playerIDs[j] < playerIDs[i] {
				playerIDs[i], playerIDs[j] = playerIDs[j], playerIDs[i]
			}
		}
	}

	encoder.u32(uint32(len(playerIDs)))
	for _, playerID := range playerIDs {
		inv := s.inventories[playerID]
		encoder.string(playerID)
		occupiedCount := 0
		for slot := range inv.slots {
			if inv.slots[slot].occupied {
				occupiedCount++
			}
		}
		encoder.u32(uint32(occupiedCount))
		for slot := range inv.slots {
			state := inv.slots[slot]
			if !state.occupied {
				continue
			}
			encoder.u32(uint32(slot))
			encoder.string(state.itemID)
			encoder.u32(uint32(state.count))
			encoder.u64(state.revision)
		}
	}

	payload := encoder.buffer
	output := make([]byte, snapshotHeaderSize+len(payload))
	copy(output[0:8], snapshotMagic)
	binary.LittleEndian.PutUint16(output[8:10], snapshotVersion)
	binary.LittleEndian.PutUint16(output[10:12], 0)
	binary.LittleEndian.PutUint32(output[12:16], uint32(len(payload)))
	binary.LittleEndian.PutUint32(output[16:20], crc32.ChecksumIEEE(payload))
	copy(output[snapshotHeaderSize:], payload)
	return output
}

func decodeSnapshot(data []byte) (uint64, uint64, InventoryStats, InventoryConfig, []snapshotInventoryData, error) {
	if len(data) < snapshotHeaderSize || string(data[0:8]) != snapshotMagic {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
	}
	version := binary.LittleEndian.Uint16(data[8:10])
	if version != snapshotVersion {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
	}
	payloadLength := binary.LittleEndian.Uint32(data[12:16])
	if int(payloadLength) != len(data)-snapshotHeaderSize {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
	}
	checksum := binary.LittleEndian.Uint32(data[16:20])
	payload := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(payload) != checksum {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
	}

	decoder := &snapshotDecoder{buffer: payload}
	generation, err := decoder.u64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	revision, err := decoder.u64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	readInt64 := func() (int64, error) {
		value, err := decoder.u64()
		return int64(value), err
	}
	puts, err := readInt64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	moves, err := readInt64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	merges, err := readInt64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	swaps, err := readInt64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	removed, err := readInt64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	reclaimed, err := readInt64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	rejected, err := readInt64()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	examined, err := decoder.u32()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	maxSlots, err := decoder.u32()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	maxStack, err := decoder.u32()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	maxPlayers, err := decoder.u32()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	moveBudget, err := decoder.u32()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	compactBudget, err := decoder.u32()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	config := InventoryConfig{
		MaxSlots:      int(maxSlots),
		MaxStack:      int(maxStack),
		MaxPlayers:    int(maxPlayers),
		MoveBudget:    int(moveBudget),
		CompactBudget: int(compactBudget),
	}
	stats := InventoryStats{
		Puts:      puts,
		Moves:     moves,
		Merges:    merges,
		Swaps:     swaps,
		Removed:   removed,
		Reclaimed: reclaimed,
		Rejected:  rejected,
		Examined:  int(examined),
	}

	playerCount, err := decoder.u32()
	if err != nil {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
	}
	// Every player record needs a non-empty identifier length/body and the
	// slot-count field. This also keeps a forged count from reserving a huge
	// slice before the bounded payload is parsed.
	if uint64(playerCount)*9 > uint64(len(decoder.buffer)-decoder.pos) {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
	}
	players := make([]snapshotInventoryData, 0, playerCount)
	seenPlayers := make(map[string]struct{}, playerCount)
	for i := uint32(0); i < playerCount; i++ {
		playerID, err := decoder.stringValue()
		if err != nil || playerID == "" {
			return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
		}
		if _, exists := seenPlayers[playerID]; exists {
			return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
		}
		seenPlayers[playerID] = struct{}{}

		slotCount, err := decoder.u32()
		if err != nil {
			return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
		}
		// Each occupied slot needs its position, item length/body, count and
		// revision; item identifiers are rejected when empty.
		if uint64(slotCount)*21 > uint64(len(decoder.buffer)-decoder.pos) {
			return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
		}
		player := snapshotInventoryData{playerID: playerID, slots: make([]snapshotSlotData, 0, slotCount)}
		seenSlots := make(map[int]struct{}, slotCount)
		for j := uint32(0); j < slotCount; j++ {
			slotValue, err := decoder.u32()
			if err != nil {
				return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
			}
			slot := int(slotValue)
			if _, exists := seenSlots[slot]; exists {
				return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
			}
			seenSlots[slot] = struct{}{}
			itemID, err := decoder.stringValue()
			if err != nil || itemID == "" {
				return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
			}
			countValue, err := decoder.u32()
			if err != nil || countValue == 0 {
				return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
			}
			revisionValue, err := decoder.u64()
			if err != nil {
				return 0, 0, InventoryStats{}, InventoryConfig{}, nil, err
			}
			player.slots = append(player.slots, snapshotSlotData{
				slot:     slot,
				itemID:   itemID,
				count:    int(countValue),
				revision: revisionValue,
			})
		}
		players = append(players, player)
	}
	if decoder.pos != len(decoder.buffer) {
		return 0, 0, InventoryStats{}, InventoryConfig{}, nil, ErrBadSnapshot
	}
	return generation, revision, stats, config, players, nil
}

// Snapshot exports the complete compactor state as an opaque checksummed byte
// payload.
func (s *InventorySlotCompactor) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return encodeSnapshotLocked(s), nil
}

// Restore validates a complete snapshot before atomically replacing all live
// inventories and counters. The receiver's current configuration remains in
// effect for new range and capacity decisions.
func (s *InventorySlotCompactor) Restore(data []byte) error {
	generation, revision, restoredStats, _, players, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	newInventories := make(map[string]*inventory, len(players))
	itemRefs := make(map[string]int)
	totalSlots := 0
	totalFree := 0
	for _, playerData := range players {
		maxSlot := -1
		for _, slotData := range playerData.slots {
			if slotData.slot > maxSlot {
				maxSlot = slotData.slot
			}
		}
		tableLength := s.cfg.MaxSlots
		if maxSlot+1 > tableLength {
			tableLength = maxSlot + 1
		}
		inv := &inventory{
			playerID: playerData.playerID,
			slots:    make([]inventorySlot, tableLength),
			occupied: len(playerData.slots),
		}
		for _, slotData := range playerData.slots {
			inv.slots[slotData.slot] = inventorySlot{
				itemID:   slotData.itemID,
				count:    slotData.count,
				revision: slotData.revision,
				priority: slotPriority(slotData.slot),
				occupied: true,
			}
		}
		inv.free = buildFreeMinHeap(inv.slots, s.cfg.MaxSlots)
		for slot := range inv.slots {
			if inv.slots[slot].occupied {
				inv.root = treapInsert(inv.root, slot, inv.slots)
			}
		}

		var stack []int
		currentID := inv.root
		lastItem := ""
		haveLast := false
		for currentID != 0 || len(stack) > 0 {
			for currentID != 0 {
				stack = append(stack, currentID)
				currentID = inv.slots[currentID-1].left
			}
			nodeID := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			slot := nodeID - 1
			itemID := inv.slots[slot].itemID
			if !haveLast || itemID != lastItem {
				inv.itemKinds++
				itemRefs[itemID]++
				lastItem = itemID
				haveLast = true
			}
			currentID = inv.slots[slot].right
		}

		newInventories[playerData.playerID] = inv
		totalSlots += inv.occupied
		totalFree += inv.free.Len()
	}

	s.inventories = newInventories
	s.itemRefs = itemRefs
	s.generation = generation
	s.revision = revision
	restoredStats.Players = len(newInventories)
	restoredStats.Slots = totalSlots
	restoredStats.Items = len(itemRefs)
	restoredStats.Free = totalFree
	restoredStats.Revision = revision
	restoredStats.Generation = generation
	s.stats = restoredStats
	return nil
}
