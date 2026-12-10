package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the trap arming network.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTrapUnknown     = errors.New("trap is not registered")
	ErrTrapExists      = errors.New("trap is already registered")
	ErrTrapLimit       = errors.New("trap capacity reached")
	ErrLinkUnknown     = errors.New("trigger link is not registered")
	ErrLinkExists      = errors.New("trigger link already exists")
	ErrLinkSelf        = errors.New("a trap may not trigger itself")
	ErrLinkLimit       = errors.New("trigger link capacity reached")
	ErrChainCycle      = errors.New("trigger chain would contain a cycle")
	ErrUnarmed         = errors.New("trap is not armed")
	ErrAlreadyArmed    = errors.New("trap is already armed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("network invariant violated")
)

const (
	snapshotMagic   = "TRAP-ARMING-NETWORK-1"
	snapshotVersion = 1
)

// TrapConfig bounds one trap arming network.
type TrapConfig struct {
	MaxTraps      int // traps the network may register
	MaxLinks      int // trigger links the network may hold
	TriggerBudget int // traps one trigger wave may inspect
	SealBudget    int // traps one reconciliation pass may inspect
}

// TrapView reports one registered trap. Generation is the arming generation:
// it starts at 1, advances when the trap is armed or disarmed, and stays fixed
// while the trap keeps its armed state.
type TrapView struct {
	TrapID     string
	Armed      bool
	Generation uint64
	Outgoing   int
	Incoming   int
	Revision   uint64
}

// LinkView reports one trigger link.
type LinkView struct {
	From  string
	To    string
	Delay int
}

// TriggerReport is the outcome of one trigger wave. Triggered lists the traps
// that fired, origin first and then depth first; successors fire in ascending
// delay order and ties in ascending identifier order.
type TriggerReport struct {
	TrapID     string
	Triggered  []string
	Visited    int // traps inspected in this wave
	Remaining  int // frontier traps the budget did not reach
	BudgetLeft int // inspections the wave was allowed but did not use
	Generation uint64
	Revision   uint64
}

// SealReport is the outcome of one bounded arming index reconciliation pass.
type SealReport struct {
	Examined   int // traps inspected in this pass
	Sealed     int // arming index entries rebuilt in this pass
	Stale      int // stale index entries removed in this pass
	Remaining  int // traps this cycle has not reached yet
	BudgetLeft int // traps the pass was allowed to inspect but did not
	Generation uint64
}

// TrapArmingStats counts the activity of one trap arming network.
type TrapArmingStats struct {
	Traps      int
	Links      int
	Armed      int
	Arms       int64
	Disarms    int64
	Triggers   int64
	Triggered  int64
	Seals      int64
	Rejected   int64
	Generation uint64
	Revision   uint64
}

// trapRecord is one registered trap. Its slices are compact adjacency indexes
// into the global link table; armed and generation are the authoritative
// arming fact projected into armingIndex.
type trapRecord struct {
	id               string
	armed            bool
	generation       uint64
	revision         uint64
	outgoing         []int32 // propagation order: delay, target identifier
	outgoingByTarget []int32 // target identifier order
	incoming         []int32 // source identifier order
}

// linkRecord is one directed trigger edge.
type linkRecord struct {
	from   int32
	to     int32
	delay  int
	active bool
}

type linkKey struct {
	from int32
	to   int32
}

type triggerFrame struct {
	node int32
	next int
}

type snapshotTrap struct {
	ID         string `json:"id"`
	Armed      bool   `json:"armed"`
	Generation uint64 `json:"generation"`
	Revision   uint64 `json:"revision"`
}

type snapshotLink struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Delay int    `json:"delay"`
}

type snapshotDocument struct {
	Magic      string          `json:"magic"`
	Version    int             `json:"version"`
	Config     TrapConfig      `json:"config"`
	Generation uint64          `json:"generation"`
	Revision   uint64          `json:"revision"`
	SealCursor int             `json:"seal_cursor"`
	Stats      TrapArmingStats `json:"stats"`
	Traps      []snapshotTrap  `json:"traps"`
	Links      []snapshotLink  `json:"links"`
}

// TrapArmingNetwork arbitrates traps, trigger links, arming generations,
// trigger waves and the arming index shared by the arm, trigger, unlink, seal
// and restore paths.
type TrapArmingNetwork struct {
	cfg TrapConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64

	traps       []trapRecord
	trapByID    map[string]int32
	order       []int32
	links       []linkRecord
	linkByKey   map[linkKey]int32
	freeTraps   []int32
	freeLinks   []int32
	armingIndex map[string]uint64

	visitMark  []uint64
	visitStamp uint64
	chainStack []int32

	sealCursor int
	stats      TrapArmingStats
}

// NewTrapArmingNetwork builds a usable, empty network with the given bounds.
// The network starts at arming generation 1 and revision 0.
func NewTrapArmingNetwork(cfg TrapConfig) *TrapArmingNetwork {
	return &TrapArmingNetwork{
		cfg:         cfg,
		generation:  1,
		trapByID:    make(map[string]int32),
		linkByKey:   make(map[linkKey]int32),
		armingIndex: make(map[string]uint64),
		visitMark:   make([]uint64, 0),
		stats:       TrapArmingStats{Generation: 1},
	}
}

func configValid(cfg TrapConfig) bool {
	return cfg.MaxTraps > 0 && cfg.MaxLinks > 0 && cfg.TriggerBudget > 0 && cfg.SealBudget > 0
}

func (n *TrapArmingNetwork) rejectLocked(err error) error {
	n.stats.Rejected++
	return err
}

func (n *TrapArmingNetwork) advanceRevisionLocked() {
	n.revision++
	n.stats.Revision = n.revision
}

func (n *TrapArmingNetwork) viewLocked(index int32) TrapView {
	record := &n.traps[index]
	return TrapView{
		TrapID:     record.id,
		Armed:      record.armed,
		Generation: record.generation,
		Outgoing:   len(record.outgoing),
		Incoming:   len(record.incoming),
		Revision:   record.revision,
	}
}

func insertSortedInt32(items []int32, value int32, less func(int32, int32) bool) []int32 {
	position := sort.Search(len(items), func(i int) bool {
		return less(value, items[i])
	})
	items = append(items, 0)
	copy(items[position+1:], items[position:])
	items[position] = value
	return items
}

func removeInt32(items []int32, value int32) []int32 {
	for index, item := range items {
		if item == value {
			return append(items[:index], items[index+1:]...)
		}
	}
	return items
}

func (n *TrapArmingNetwork) lessTriggerEdge(left, right int32) bool {
	leftEdge := n.links[left]
	rightEdge := n.links[right]
	if leftEdge.delay != rightEdge.delay {
		return leftEdge.delay < rightEdge.delay
	}
	return n.traps[leftEdge.to].id < n.traps[rightEdge.to].id
}

func (n *TrapArmingNetwork) lessTargetEdge(left, right int32) bool {
	return n.traps[n.links[left].to].id < n.traps[n.links[right].to].id
}

func (n *TrapArmingNetwork) lessSourceEdge(left, right int32) bool {
	return n.traps[n.links[left].from].id < n.traps[n.links[right].from].id
}

func (n *TrapArmingNetwork) allocateTrapLocked(trapID string) int32 {
	var index int32
	if len(n.freeTraps) > 0 {
		index = n.freeTraps[len(n.freeTraps)-1]
		n.freeTraps = n.freeTraps[:len(n.freeTraps)-1]
		n.traps[index] = trapRecord{id: trapID, generation: 1}
	} else {
		index = int32(len(n.traps))
		n.traps = append(n.traps, trapRecord{id: trapID, generation: 1})
		n.visitMark = append(n.visitMark, 0)
	}
	n.trapByID[trapID] = index
	n.order = insertSortedInt32(n.order, index, func(left, right int32) bool {
		return n.traps[left].id < n.traps[right].id
	})
	return index
}

func (n *TrapArmingNetwork) allocateLinkLocked(from, to int32, delay int) int32 {
	var index int32
	if len(n.freeLinks) > 0 {
		index = n.freeLinks[len(n.freeLinks)-1]
		n.freeLinks = n.freeLinks[:len(n.freeLinks)-1]
		n.links[index] = linkRecord{from: from, to: to, delay: delay, active: true}
	} else {
		index = int32(len(n.links))
		n.links = append(n.links, linkRecord{from: from, to: to, delay: delay, active: true})
	}
	return index
}

func (n *TrapArmingNetwork) removeEdgeLocked(edgeID int32) {
	edge := &n.links[edgeID]
	if !edge.active {
		return
	}
	from, to := edge.from, edge.to
	n.traps[from].outgoing = removeInt32(n.traps[from].outgoing, edgeID)
	n.traps[from].outgoingByTarget = removeInt32(n.traps[from].outgoingByTarget, edgeID)
	n.traps[to].incoming = removeInt32(n.traps[to].incoming, edgeID)
	delete(n.linkByKey, linkKey{from: from, to: to})
	edge.active = false
	n.freeLinks = append(n.freeLinks, edgeID)
	n.stats.Links--
}

// Config returns the bounds the network was built with.
func (n *TrapArmingNetwork) Config() TrapConfig {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.cfg
}

// Generation reports the current arming generation. It starts at 1 and
// advances once for every accepted arm or disarm. Registration, linking,
// unlinking, triggering and configuration leave it unchanged.
func (n *TrapArmingNetwork) Generation() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.generation
}

// Revision reports the current revision of the network.
func (n *TrapArmingNetwork) Revision() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.revision
}

// Stats returns the counters of the network.
func (n *TrapArmingNetwork) Stats() TrapArmingStats {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stats.Generation = n.generation
	n.stats.Revision = n.revision
	return n.stats
}

// Trap reports one registered trap.
func (n *TrapArmingNetwork) Trap(trapID string) (TrapView, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	index, ok := n.trapByID[trapID]
	if !ok {
		return TrapView{}, false
	}
	return n.viewLocked(index), true
}

// Traps reports every registered trap in ascending identifier order.
func (n *TrapArmingNetwork) Traps() []TrapView {
	n.mu.Lock()
	defer n.mu.Unlock()
	views := make([]TrapView, 0, len(n.order))
	for _, index := range n.order {
		views = append(views, n.viewLocked(index))
	}
	return views
}

// Links reports every trigger link in ascending source identifier order and,
// within one source, the trigger order: ascending delay followed by target id.
func (n *TrapArmingNetwork) Links() []LinkView {
	n.mu.Lock()
	defer n.mu.Unlock()
	links := make([]LinkView, 0, len(n.linkByKey))
	for _, sourceIndex := range n.order {
		source := &n.traps[sourceIndex]
		for _, edgeID := range source.outgoing {
			edge := n.links[edgeID]
			links = append(links, LinkView{
				From:  source.id,
				To:    n.traps[edge.to].id,
				Delay: edge.delay,
			})
		}
	}
	return links
}

// Downstream reports, in ascending identifier order, the direct successors of
// one trap.
func (n *TrapArmingNetwork) Downstream(trapID string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	index, ok := n.trapByID[trapID]
	if !ok {
		return nil
	}
	record := &n.traps[index]
	result := make([]string, 0, len(record.outgoingByTarget))
	for _, edgeID := range record.outgoingByTarget {
		result = append(result, n.traps[n.links[edgeID].to].id)
	}
	return result
}

// Upstream reports, in ascending identifier order, the direct predecessors of
// one trap.
func (n *TrapArmingNetwork) Upstream(trapID string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	index, ok := n.trapByID[trapID]
	if !ok {
		return nil
	}
	record := &n.traps[index]
	result := make([]string, 0, len(record.incoming))
	for _, edgeID := range record.incoming {
		result = append(result, n.traps[n.links[edgeID].from].id)
	}
	return result
}

// Armed reports, in ascending identifier order, every armed trap. The returned
// slice is a copy: changing it must not change the network.
func (n *TrapArmingNetwork) Armed() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	result := make([]string, 0, n.stats.Armed)
	for _, index := range n.order {
		if n.traps[index].armed {
			result = append(result, n.traps[index].id)
		}
	}
	return result
}

// ArmedCount reports how many traps are armed.
func (n *TrapArmingNetwork) ArmedCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.stats.Armed
}

// IsArmed reports whether one trap is armed.
func (n *TrapArmingNetwork) IsArmed(trapID string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	index, ok := n.trapByID[trapID]
	return ok && n.traps[index].armed
}

// ChainArmed reports, in ascending identifier order, every armed trap
// reachable from one trap through the trigger chain, the trap itself included
// when it is armed. The graph adjacency and arming projection are the same
// facts used by triggering and reconciliation, so a cut path is never reported.
func (n *TrapArmingNetwork) ChainArmed(trapID string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	root, ok := n.trapByID[trapID]
	if !ok {
		return nil
	}

	n.visitStamp++
	stamp := n.visitStamp
	stack := n.chainStack[:0]
	stack = append(stack, root)
	armedCount := 0
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.visitMark[current] == stamp {
			continue
		}
		n.visitMark[current] = stamp
		record := &n.traps[current]
		if record.armed {
			armedCount++
		}
		for _, edgeID := range record.outgoingByTarget {
			edge := n.links[edgeID]
			if edge.active {
				stack = append(stack, edge.to)
			}
		}
	}
	n.chainStack = stack
	if armedCount == 0 {
		return nil
	}

	result := make([]string, 0, armedCount)
	for _, index := range n.order {
		if n.visitMark[index] == stamp && n.traps[index].armed {
			result = append(result, n.traps[index].id)
		}
	}
	return result
}

// TriggerPending reports arming-index projection entries that no longer agree
// with the registered arming fact. Every accepted mutation updates the shared
// state atomically, so a healthy network reports zero.
func (n *TrapArmingNetwork) TriggerPending() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	pending := 0
	for trapID, generation := range n.armingIndex {
		index, ok := n.trapByID[trapID]
		if !ok || !n.traps[index].armed || n.traps[index].generation != generation {
			pending++
		}
	}
	for _, index := range n.order {
		record := &n.traps[index]
		if !record.armed {
			if _, exists := n.armingIndex[record.id]; exists {
				pending++
			}
		}
	}
	return pending
}

// Configure replaces the bounds without touching traps, links or armed states.
// Every bound must be positive; an invalid bound is rejected with
// ErrInvalidArgument and leaves the network untouched. A successful
// configuration advances the revision and leaves the arming generation alone.
func (n *TrapArmingNetwork) Configure(cfg TrapConfig) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !configValid(cfg) {
		return n.rejectLocked(ErrInvalidArgument)
	}
	n.cfg = cfg
	n.advanceRevisionLocked()
	return nil
}

// AddTrap registers one trap. The identifier must not be empty and must be
// unused and the network must stay within MaxTraps. The trap starts unarmed
// with generation 1 and without links. An accepted registration advances the
// revision.
func (n *TrapArmingNetwork) AddTrap(trapID string) (TrapView, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if trapID == "" {
		return TrapView{}, n.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := n.trapByID[trapID]; exists {
		return TrapView{}, n.rejectLocked(ErrTrapExists)
	}
	if n.cfg.MaxTraps <= 0 || len(n.trapByID) >= n.cfg.MaxTraps {
		return TrapView{}, n.rejectLocked(ErrTrapLimit)
	}

	index := n.allocateTrapLocked(trapID)
	n.advanceRevisionLocked()
	n.traps[index].revision = n.revision
	n.stats.Traps = len(n.trapByID)
	return n.viewLocked(index), nil
}

// RemoveTrap removes one trap together with every incident trigger link. The
// trap must exist. An accepted removal advances the revision and drops the
// trap from the arming index.
func (n *TrapArmingNetwork) RemoveTrap(trapID string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	index, ok := n.trapByID[trapID]
	if !ok {
		return n.rejectLocked(ErrTrapUnknown)
	}
	record := &n.traps[index]
	outgoing := append([]int32(nil), record.outgoing...)
	incoming := append([]int32(nil), record.incoming...)
	for _, edgeID := range outgoing {
		n.removeEdgeLocked(edgeID)
	}
	for _, edgeID := range incoming {
		n.removeEdgeLocked(edgeID)
	}

	if record.armed {
		n.stats.Armed--
		delete(n.armingIndex, record.id)
	}
	identifier := record.id
	position := sort.Search(len(n.order), func(i int) bool {
		return n.traps[n.order[i]].id >= identifier
	})
	n.order = append(n.order[:position], n.order[position+1:]...)
	if n.sealCursor > position {
		n.sealCursor--
	}
	if n.sealCursor >= len(n.order) {
		n.sealCursor = 0
	}

	delete(n.trapByID, identifier)
	n.traps[index] = trapRecord{}
	n.freeTraps = append(n.freeTraps, index)
	n.stats.Traps = len(n.trapByID)
	n.advanceRevisionLocked()
	return nil
}

// Link registers one directed trigger link with a delay. Both traps must
// exist, must differ, the delay must not be negative, the link must not already
// exist, the network must stay within MaxLinks and the link must not create a
// cycle. An accepted link advances the revision and makes every derived chain
// view observe the new adjacency immediately.
func (n *TrapArmingNetwork) Link(from, to string, delay int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if delay < 0 {
		return n.rejectLocked(ErrInvalidArgument)
	}
	fromIndex, fromOK := n.trapByID[from]
	toIndex, toOK := n.trapByID[to]
	if !fromOK || !toOK {
		return n.rejectLocked(ErrTrapUnknown)
	}
	if fromIndex == toIndex {
		return n.rejectLocked(ErrLinkSelf)
	}
	key := linkKey{from: fromIndex, to: toIndex}
	if _, exists := n.linkByKey[key]; exists {
		return n.rejectLocked(ErrLinkExists)
	}
	if n.cfg.MaxLinks <= 0 || len(n.linkByKey) >= n.cfg.MaxLinks {
		return n.rejectLocked(ErrLinkLimit)
	}
	if n.createsCycleLocked(fromIndex, toIndex) {
		return n.rejectLocked(ErrChainCycle)
	}

	edgeID := n.allocateLinkLocked(fromIndex, toIndex, delay)
	source := &n.traps[fromIndex]
	target := &n.traps[toIndex]
	source.outgoing = insertSortedInt32(source.outgoing, edgeID, n.lessTriggerEdge)
	source.outgoingByTarget = insertSortedInt32(source.outgoingByTarget, edgeID, n.lessTargetEdge)
	target.incoming = insertSortedInt32(target.incoming, edgeID, n.lessSourceEdge)
	n.linkByKey[key] = edgeID
	n.stats.Links = len(n.linkByKey)
	n.advanceRevisionLocked()
	n.traps[fromIndex].revision = n.revision
	n.traps[toIndex].revision = n.revision
	return nil
}

// Unlink removes one directed trigger link. The link must exist. An accepted
// removal advances the revision and removes the edge from every adjacency and
// chain query index at once.
func (n *TrapArmingNetwork) Unlink(from, to string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	fromIndex, fromOK := n.trapByID[from]
	toIndex, toOK := n.trapByID[to]
	if !fromOK || !toOK {
		return n.rejectLocked(ErrLinkUnknown)
	}
	key := linkKey{from: fromIndex, to: toIndex}
	edgeID, exists := n.linkByKey[key]
	if !exists {
		return n.rejectLocked(ErrLinkUnknown)
	}
	edge := n.links[edgeID]
	n.removeEdgeLocked(edgeID)
	n.advanceRevisionLocked()
	n.traps[edge.from].revision = n.revision
	n.traps[edge.to].revision = n.revision
	return nil
}

// Arm arms one trap. The trap must exist and must not already be armed. The
// trap generation and the network arming generation advance, the armed bit is
// set and the arming index records the new arming generation. An accepted arm
// advances the revision.
func (n *TrapArmingNetwork) Arm(trapID string) (TrapView, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	index, ok := n.trapByID[trapID]
	if !ok {
		return TrapView{}, n.rejectLocked(ErrTrapUnknown)
	}
	record := &n.traps[index]
	if record.armed {
		return TrapView{}, n.rejectLocked(ErrAlreadyArmed)
	}

	n.generation++
	record.generation++
	record.armed = true
	n.armingIndex[trapID] = record.generation
	n.stats.Armed++
	n.stats.Arms++
	n.stats.Generation = n.generation
	n.advanceRevisionLocked()
	record.revision = n.revision
	return n.viewLocked(index), nil
}

// Disarm disarms one trap. The trap must exist and must be armed. The trap
// generation and the network arming generation advance and the arming index
// entry is removed. Every chain query derives from the same graph and armed
// fact, so paths through the disarmed trap are reconciled on the next read.
// An accepted disarm advances the revision.
func (n *TrapArmingNetwork) Disarm(trapID string) (TrapView, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	index, ok := n.trapByID[trapID]
	if !ok {
		return TrapView{}, n.rejectLocked(ErrTrapUnknown)
	}
	record := &n.traps[index]
	if !record.armed {
		return TrapView{}, n.rejectLocked(ErrUnarmed)
	}

	n.generation++
	record.generation++
	record.armed = false
	delete(n.armingIndex, trapID)
	n.stats.Armed--
	n.stats.Disarms++
	n.stats.Generation = n.generation
	n.advanceRevisionLocked()
	record.revision = n.revision
	return n.viewLocked(index), nil
}

// Trigger fires one armed trap and propagates along the trigger chain depth
// first. Successors are inspected in ascending delay order, ties in ascending
// identifier order; an unarmed successor is inspected but does not fire and
// does not propagate. At most TriggerBudget traps are inspected. Triggering
// changes no armed state and leaves the revision alone.
func (n *TrapArmingNetwork) Trigger(trapID string) (TriggerReport, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	root, ok := n.trapByID[trapID]
	if !ok {
		return TriggerReport{}, n.rejectLocked(ErrTrapUnknown)
	}
	if !n.traps[root].armed {
		return TriggerReport{}, n.rejectLocked(ErrUnarmed)
	}
	if n.cfg.TriggerBudget <= 0 {
		return TriggerReport{Generation: n.generation}, n.rejectLocked(ErrInvalidArgument)
	}

	budget := n.cfg.TriggerBudget
	n.visitStamp++
	stamp := n.visitStamp
	mark := func(index int32) bool {
		if n.visitMark[index] == stamp {
			return false
		}
		n.visitMark[index] = stamp
		return true
	}
	mark(root)

	visited := 1
	triggered := []string{n.traps[root].id}
	stack := []triggerFrame{{node: root}}
	for visited < budget && len(stack) > 0 {
		frame := &stack[len(stack)-1]
		record := &n.traps[frame.node]
		if frame.next >= len(record.outgoing) {
			stack = stack[:len(stack)-1]
			continue
		}

		edgeID := record.outgoing[frame.next]
		frame.next++
		target := n.links[edgeID].to
		if !mark(target) {
			continue
		}
		visited++
		targetRecord := &n.traps[target]
		if targetRecord.armed {
			triggered = append(triggered, targetRecord.id)
			stack = append(stack, triggerFrame{node: target})
		}
	}

	remaining := 0
	for _, frame := range stack {
		remaining += len(n.traps[frame.node].outgoing) - frame.next
	}

	report := TriggerReport{
		TrapID:     trapID,
		Triggered:  triggered,
		Visited:    visited,
		Remaining:  remaining,
		BudgetLeft: budget - visited,
		Generation: n.generation,
		Revision:   n.revision,
	}
	n.stats.Triggers++
	n.stats.Triggered += int64(len(triggered))
	return report, nil
}

// Seal reconciles the arming index with the armed set for at most SealBudget
// traps, continuing where the previous pass stopped and wrapping at the end of
// the ordered trap table. It changes no armed state and leaves the revision
// alone.
func (n *TrapArmingNetwork) Seal() (SealReport, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cfg.SealBudget <= 0 {
		return SealReport{Generation: n.generation}, n.rejectLocked(ErrInvalidArgument)
	}
	n.stats.Seals++
	budget := n.cfg.SealBudget
	report := SealReport{Generation: n.generation, BudgetLeft: budget}
	if len(n.order) == 0 {
		return report, nil
	}

	cursor := n.sealCursor
	if cursor < 0 || cursor >= len(n.order) {
		cursor = 0
	}
	examined := 0
	for examined < budget && cursor < len(n.order) {
		index := n.order[cursor]
		record := &n.traps[index]
		examined++
		if record.armed {
			if generation, exists := n.armingIndex[record.id]; !exists || generation != record.generation {
				n.armingIndex[record.id] = record.generation
				report.Sealed++
			}
		} else if _, exists := n.armingIndex[record.id]; exists {
			delete(n.armingIndex, record.id)
			report.Stale++
		}
		cursor++
	}

	report.Examined = examined
	report.BudgetLeft = budget - examined
	if cursor >= len(n.order) {
		report.Remaining = 0
		n.sealCursor = 0
	} else {
		report.Remaining = len(n.order) - cursor
		n.sealCursor = cursor
	}
	return report, nil
}

func (n *TrapArmingNetwork) createsCycleLocked(from, to int32) bool {
	visited := make(map[int32]struct{})
	stack := []int32{to}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if current == from {
			return true
		}
		if _, exists := visited[current]; exists {
			continue
		}
		visited[current] = struct{}{}
		for _, edgeID := range n.traps[current].outgoing {
			edge := n.links[edgeID]
			if edge.active {
				stack = append(stack, edge.to)
			}
		}
	}
	return false
}

func (n *TrapArmingNetwork) adjacencyOrderValidLocked(record *trapRecord) bool {
	for index := 1; index < len(record.outgoing); index++ {
		if !n.lessTriggerEdge(record.outgoing[index-1], record.outgoing[index]) {
			return false
		}
	}
	for index := 1; index < len(record.outgoingByTarget); index++ {
		if !n.lessTargetEdge(record.outgoingByTarget[index-1], record.outgoingByTarget[index]) {
			return false
		}
	}
	for index := 1; index < len(record.incoming); index++ {
		if !n.lessSourceEdge(record.incoming[index-1], record.incoming[index]) {
			return false
		}
	}
	return true
}

func (n *TrapArmingNetwork) hasCycleLocked() bool {
	indegree := make([]int, len(n.traps))
	for _, edge := range n.links {
		if edge.active {
			indegree[edge.to]++
		}
	}
	queue := make([]int32, 0, len(n.order))
	for _, index := range n.order {
		if indegree[index] == 0 {
			queue = append(queue, index)
		}
	}
	visited := 0
	for len(queue) > 0 {
		current := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		visited++
		for _, edgeID := range n.traps[current].outgoingByTarget {
			edge := n.links[edgeID]
			if !edge.active {
				continue
			}
			indegree[edge.to]--
			if indegree[edge.to] == 0 {
				queue = append(queue, edge.to)
			}
		}
	}
	return visited != len(n.order)
}

// Validate checks that every link references two registered traps, that no
// link is duplicated or self-referential, that the trigger graph is acyclic,
// that every armed trap has an index entry for its arming generation, that no
// disarmed trap has one, and that every counter agrees with stored records.
func (n *TrapArmingNetwork) Validate() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.validateLocked()
}

func (n *TrapArmingNetwork) validateLocked() error {
	if len(n.order) != len(n.trapByID) || len(n.visitMark) != len(n.traps) {
		return ErrInvariant
	}

	armedCount := 0
	previousID := ""
	for position, index := range n.order {
		if int(index) >= len(n.traps) {
			return ErrInvariant
		}
		record := &n.traps[index]
		if record.id == "" {
			return ErrInvariant
		}
		if position > 0 && previousID >= record.id {
			return ErrInvariant
		}
		previousID = record.id

		mapped, exists := n.trapByID[record.id]
		if !exists || mapped != index || record.generation == 0 {
			return ErrInvariant
		}
		if record.armed {
			armedCount++
			if n.armingIndex[record.id] != record.generation {
				return ErrInvariant
			}
		} else if _, exists := n.armingIndex[record.id]; exists {
			return ErrInvariant
		}
		if !n.adjacencyOrderValidLocked(record) {
			return ErrInvariant
		}
	}

	for trapID, generation := range n.armingIndex {
		index, exists := n.trapByID[trapID]
		if !exists {
			return ErrInvariant
		}
		record := &n.traps[index]
		if record.id != trapID || !record.armed || record.generation != generation {
			return ErrInvariant
		}
	}

	referenceBits := make([]uint8, len(n.links))
	for _, index := range n.order {
		record := &n.traps[index]
		for _, edgeID := range record.outgoing {
			if int(edgeID) >= len(n.links) || referenceBits[edgeID]&1 != 0 {
				return ErrInvariant
			}
			referenceBits[edgeID] |= 1
			edge := &n.links[edgeID]
			if !edge.active || edge.from != index || edge.delay < 0 || int(edge.to) >= len(n.traps) {
				return ErrInvariant
			}
			if n.linkByKey[linkKey{from: edge.from, to: edge.to}] != edgeID {
				return ErrInvariant
			}
		}
		for _, edgeID := range record.outgoingByTarget {
			if int(edgeID) >= len(n.links) || referenceBits[edgeID]&2 != 0 {
				return ErrInvariant
			}
			referenceBits[edgeID] |= 2
			edge := &n.links[edgeID]
			if !edge.active || edge.from != index {
				return ErrInvariant
			}
		}
		for _, edgeID := range record.incoming {
			if int(edgeID) >= len(n.links) || referenceBits[edgeID]&4 != 0 {
				return ErrInvariant
			}
			referenceBits[edgeID] |= 4
			edge := &n.links[edgeID]
			if !edge.active || edge.to != index {
				return ErrInvariant
			}
		}
	}

	activeLinks := 0
	for edgeID, edge := range n.links {
		if !edge.active {
			continue
		}
		activeLinks++
		if referenceBits[edgeID] != 7 {
			return ErrInvariant
		}
		if n.linkByKey[linkKey{from: edge.from, to: edge.to}] != int32(edgeID) {
			return ErrInvariant
		}
	}
	if len(n.linkByKey) != activeLinks || len(n.armingIndex) != armedCount {
		return ErrInvariant
	}
	if n.stats.Traps != len(n.trapByID) || n.stats.Links != activeLinks || n.stats.Armed != armedCount {
		return ErrInvariant
	}
	if n.stats.Generation != n.generation || n.stats.Revision != n.revision {
		return ErrInvariant
	}
	if n.sealCursor < 0 || (len(n.order) > 0 && n.sealCursor >= len(n.order)) {
		return ErrInvariant
	}
	if n.hasCycleLocked() {
		return ErrInvariant
	}
	return nil
}

// Snapshot exports the network as opaque bytes. The payload carries the bounds,
// arming generation, revision, every trap with its armed bit and generation,
// every link, the seal cursor and counters as one atomic document.
func (n *TrapArmingNetwork) Snapshot() ([]byte, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stats.Generation = n.generation
	n.stats.Revision = n.revision

	document := snapshotDocument{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     n.cfg,
		Generation: n.generation,
		Revision:   n.revision,
		SealCursor: n.sealCursor,
		Stats:      n.stats,
		Traps:      make([]snapshotTrap, 0, len(n.order)),
		Links:      make([]snapshotLink, 0, len(n.linkByKey)),
	}
	for _, index := range n.order {
		record := &n.traps[index]
		document.Traps = append(document.Traps, snapshotTrap{
			ID:         record.id,
			Armed:      record.armed,
			Generation: record.generation,
			Revision:   record.revision,
		})
	}
	for _, edge := range n.links {
		if !edge.active {
			continue
		}
		document.Links = append(document.Links, snapshotLink{
			From:  n.traps[edge.from].id,
			To:    n.traps[edge.to].id,
			Delay: edge.delay,
		})
	}
	return json.Marshal(document)
}

func decodeSnapshot(data []byte) (*TrapArmingNetwork, error) {
	var document snapshotDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, ErrBadSnapshot
	}
	if document.Magic != snapshotMagic || document.Version != snapshotVersion ||
		document.Generation == 0 || !configValid(document.Config) {
		return nil, ErrBadSnapshot
	}

	candidate := &TrapArmingNetwork{
		cfg:         document.Config,
		generation:  document.Generation,
		revision:    document.Revision,
		trapByID:    make(map[string]int32, len(document.Traps)),
		linkByKey:   make(map[linkKey]int32, len(document.Links)),
		armingIndex: make(map[string]uint64, len(document.Traps)),
		visitMark:   make([]uint64, 0, len(document.Traps)),
		stats:       document.Stats,
	}

	for _, trap := range document.Traps {
		if trap.ID == "" || trap.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := candidate.trapByID[trap.ID]; exists {
			return nil, ErrBadSnapshot
		}
		index := int32(len(candidate.traps))
		candidate.traps = append(candidate.traps, trapRecord{
			id:         trap.ID,
			armed:      trap.Armed,
			generation: trap.Generation,
			revision:   trap.Revision,
		})
		candidate.visitMark = append(candidate.visitMark, 0)
		candidate.trapByID[trap.ID] = index
		candidate.order = insertSortedInt32(candidate.order, index, func(left, right int32) bool {
			return candidate.traps[left].id < candidate.traps[right].id
		})
		if trap.Armed {
			candidate.armingIndex[trap.ID] = trap.Generation
		}
	}

	for _, link := range document.Links {
		if link.From == "" || link.To == "" || link.Delay < 0 {
			return nil, ErrBadSnapshot
		}
		from, fromExists := candidate.trapByID[link.From]
		to, toExists := candidate.trapByID[link.To]
		if !fromExists || !toExists || from == to {
			return nil, ErrBadSnapshot
		}
		key := linkKey{from: from, to: to}
		if _, exists := candidate.linkByKey[key]; exists {
			return nil, ErrBadSnapshot
		}
		edgeID := int32(len(candidate.links))
		candidate.links = append(candidate.links, linkRecord{
			from:   from,
			to:     to,
			delay:  link.Delay,
			active: true,
		})
		candidate.linkByKey[key] = edgeID
		source := &candidate.traps[from]
		target := &candidate.traps[to]
		source.outgoing = insertSortedInt32(source.outgoing, edgeID, candidate.lessTriggerEdge)
		source.outgoingByTarget = insertSortedInt32(source.outgoingByTarget, edgeID, candidate.lessTargetEdge)
		target.incoming = insertSortedInt32(target.incoming, edgeID, candidate.lessSourceEdge)
	}

	if document.SealCursor < 0 || document.SealCursor >= len(candidate.order) {
		candidate.sealCursor = 0
	} else {
		candidate.sealCursor = document.SealCursor
	}
	if err := candidate.Validate(); err != nil {
		return nil, ErrBadSnapshot
	}
	return candidate, nil
}

// Restore replaces the bounds, traps, links, armed states, arming generation,
// revision, index and counters with one snapshot atomically. No trap and no
// link is trimmed to the receiver's bounds. A malformed payload is rejected
// with ErrBadSnapshot and leaves the current network untouched.
func (n *TrapArmingNetwork) Restore(data []byte) error {
	candidate, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	n.cfg = candidate.cfg
	n.generation = candidate.generation
	n.revision = candidate.revision
	n.traps = candidate.traps
	n.trapByID = candidate.trapByID
	n.order = candidate.order
	n.links = candidate.links
	n.linkByKey = candidate.linkByKey
	n.freeTraps = nil
	n.freeLinks = nil
	n.armingIndex = candidate.armingIndex
	n.visitMark = candidate.visitMark
	n.visitStamp = 0
	n.chainStack = nil
	n.sealCursor = candidate.sealCursor
	n.stats = candidate.stats
	return nil
}
