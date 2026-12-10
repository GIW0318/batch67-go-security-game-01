package task

import (
	"bytes"
	"container/heap"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"sort"
	"strings"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the consumer group.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrMemberExists       = errors.New("member is already joined")
	ErrMemberMissing      = errors.New("member is not known")
	ErrMemberInactive     = errors.New("member has left the group")
	ErrMemberLimit        = errors.New("member capacity reached")
	ErrPartitionMissing   = errors.New("partition is outside the group range")
	ErrPartitionNotOwned  = errors.New("member does not own the partition")
	ErrOffsetStale        = errors.New("offset does not move the watermark forward")
	ErrStaleGeneration    = errors.New("generation is no longer current")
	ErrGenerationRollback = errors.New("snapshot generation moves backwards")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// GroupConfig bounds one consumer group. InitialGeneration is the generation
// the group starts at; MaxMembers counts active and departed member records;
// PartitionCount is the number of partitions the group hands out; SweepBudget
// is the number of departed members one sweep pass may remove.
type GroupConfig struct {
	MaxMembers        int
	PartitionCount    int
	InitialGeneration uint64
	SweepBudget       int
}

// MemberInfo is the visible state of one member record.
type MemberInfo struct {
	ID         string
	Generation uint64
	Partitions []int
	Active     bool
	Sequence   uint64
	Heartbeats int64
}

// Assignment is the partition set held by one member.
type Assignment struct {
	MemberID   string
	Partitions []int
}

// CommitReceipt is the outcome of one accepted offset commit.
type CommitReceipt struct {
	MemberID   string
	Partition  int
	Offset     int64
	Previous   int64
	Generation uint64
}

// HeartbeatReceipt is the outcome of one accepted heartbeat.
type HeartbeatReceipt struct {
	MemberID   string
	Generation uint64
	Sequence   uint64
}

// RebalanceReport is the outcome of one accepted rebalance.
type RebalanceReport struct {
	From       uint64
	To         uint64
	Members    int
	Partitions int
	Assigned   int
	Unassigned int
	Generation uint64
}

// SweepReport is the outcome of one bounded removal pass over departed
// members. Retained counts the departed records still held after the pass.
type SweepReport struct {
	Examined   int
	Removed    []string
	Retained   int
	BudgetLeft int
	Generation uint64
}

// PartitionInfo is the visible state of one partition.
type PartitionInfo struct {
	Partition  int
	Owner      string
	Offset     int64
	Generation uint64
}

// PartitionOffset is one committed partition watermark.
type PartitionOffset struct {
	Partition  int
	Offset     int64
	Generation uint64
}

// GroupStats counts the activity of one group.
type GroupStats struct {
	Members    int
	Active     int
	Departed   int
	Partitions int
	Assigned   int
	Unassigned int
	Commits    int64
	Heartbeats int64
	Rebalances int64
	Sweeps     int64
	Removed    int64
	Rejected   int64
	Generation uint64
}

// AuditReport reconciles the member table, the assignment table and the offset
// watermarks.
type AuditReport struct {
	Members    int
	Active     int
	Departed   int
	Partitions int
	Assigned   int
	Offsets    int
	Consistent bool
	Generation uint64
}

// groupMember is one member record plus its assignment and activity flags.
type groupMember struct {
	info       MemberInfo
	active     bool
	departed   bool
	heartbeats int64

	left     *groupMember
	right    *groupMember
	priority uint64
}

// sweepEntry identifies one departed record. The sequence distinguishes a
// stale heap entry left behind when the same identifier rejoined before a
// sweep.
type sweepEntry struct {
	id       string
	sequence uint64
}

type sweepHeap []sweepEntry

func (h sweepHeap) Len() int { return len(h) }
func (h sweepHeap) Less(i, j int) bool {
	if h[i].id != h[j].id {
		return h[i].id < h[j].id
	}
	return h[i].sequence < h[j].sequence
}
func (h sweepHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *sweepHeap) Push(value any) {
	*h = append(*h, value.(sweepEntry))
}
func (h *sweepHeap) Pop() any {
	old := *h
	last := len(old) - 1
	value := old[last]
	*h = old[:last]
	return value
}

// ConsumerGroup arbitrates membership generations, partition assignments and
// offset watermarks.
type ConsumerGroup struct {
	cfg GroupConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	members    map[string]*groupMember

	// owners is the assignment table. A partition maps to at most one active
	// member; an empty string means the partition is unassigned.
	owners       []string
	assignedN    int
	activeN      int
	departedN    int
	activeRoot   *groupMember
	departedHeap sweepHeap

	offsets   map[int]int64
	offsetGen map[int]uint64
	stats     GroupStats
}

// NewConsumerGroup builds an empty group at the configured initial generation.
// No member is joined, no partition is assigned and no offset is committed.
func NewConsumerGroup(cfg GroupConfig) *ConsumerGroup {
	partitions := cfg.PartitionCount
	if partitions < 0 {
		partitions = 0
	}
	group := &ConsumerGroup{
		cfg:        cfg,
		generation: cfg.InitialGeneration,
		members:    make(map[string]*groupMember),
		owners:     make([]string, partitions),
		offsets:    make(map[int]int64),
		offsetGen:  make(map[int]uint64),
	}
	group.refreshStats()
	return group
}

func splitmix64(value uint64) uint64 {
	value += 0x9e3779b97f4a7c15
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	return value ^ (value >> 31)
}

func rotateLeft(root *groupMember) *groupMember {
	next := root.right
	root.right = next.left
	next.left = root
	return next
}

func rotateRight(root *groupMember) *groupMember {
	next := root.left
	root.left = next.right
	next.right = root
	return next
}

func treapInsert(root, node *groupMember) *groupMember {
	if root == nil {
		return node
	}
	if node.info.ID < root.info.ID {
		root.left = treapInsert(root.left, node)
		if root.left.priority > root.priority {
			return rotateRight(root)
		}
	} else {
		root.right = treapInsert(root.right, node)
		if root.right.priority > root.priority {
			return rotateLeft(root)
		}
	}
	return root
}

func treapMerge(left, right *groupMember) *groupMember {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	if left.priority > right.priority {
		left.right = treapMerge(left.right, right)
		return left
	}
	right.left = treapMerge(left, right.left)
	return right
}

func treapDelete(root *groupMember, memberID string) *groupMember {
	if root == nil {
		return nil
	}
	switch {
	case memberID < root.info.ID:
		root.left = treapDelete(root.left, memberID)
		return root
	case memberID > root.info.ID:
		root.right = treapDelete(root.right, memberID)
		return root
	default:
		result := treapMerge(root.left, root.right)
		root.left = nil
		root.right = nil
		return result
	}
}

func walkActive(root *groupMember, limit int, visit func(*groupMember, int)) {
	if root == nil || limit <= 0 {
		return
	}
	stack := make([]*groupMember, 0, 64)
	for node := root; node != nil; node = node.left {
		stack = append(stack, node)
	}
	count := 0
	for len(stack) > 0 && count < limit {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		visit(node, count)
		count++
		if node.right != nil {
			for next := node.right; next != nil; next = next.left {
				stack = append(stack, next)
			}
		}
	}
}

func (g *ConsumerGroup) refreshStats() {
	g.stats.Members = len(g.members)
	g.stats.Active = g.activeN
	g.stats.Departed = g.departedN
	g.stats.Partitions = g.cfg.PartitionCount
	g.stats.Assigned = g.assignedN
	unassigned := g.cfg.PartitionCount - g.assignedN
	if unassigned < 0 {
		unassigned = 0
	}
	g.stats.Unassigned = unassigned
	g.stats.Generation = g.generation
}

func (g *ConsumerGroup) reject(err error) error {
	g.stats.Rejected++
	g.refreshStats()
	return err
}

func (g *ConsumerGroup) effectiveInfo(member *groupMember) MemberInfo {
	info := member.info
	if member.active {
		info.Active = true
		info.Generation = g.generation
		info.Partitions = nil
		if partitions := member.info.Partitions; len(partitions) > 0 {
			info.Partitions = append([]int(nil), partitions...)
		}
	} else {
		info.Active = false
		info.Partitions = nil
	}
	return info
}

// Config returns the bounds the group was built with.
func (g *ConsumerGroup) Config() GroupConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generation reports the current group generation.
func (g *ConsumerGroup) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// MemberCount reports how many member records are retained, active or
// departed.
func (g *ConsumerGroup) MemberCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.members)
}

// ActiveCount reports how many retained members are active.
func (g *ConsumerGroup) ActiveCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.activeN
}

// DepartedCount reports how many retained members have left the group.
func (g *ConsumerGroup) DepartedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.departedN
}

// PartitionCount reports how many partitions the group hands out.
func (g *ConsumerGroup) PartitionCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.PartitionCount
}

// Stats returns the counters of the group.
func (g *ConsumerGroup) Stats() GroupStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refreshStats()
	return g.stats
}

// Audit reconciles the member table, the assignment table and the offset
// watermarks.
func (g *ConsumerGroup) Audit() (AuditReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.refreshStats()
	report := AuditReport{
		Members:    len(g.members),
		Partitions: g.cfg.PartitionCount,
		Offsets:    len(g.offsets),
		Generation: g.generation,
	}
	consistent := g.cfg.PartitionCount >= 0 && len(g.owners) == g.cfg.PartitionCount

	active := 0
	departed := 0
	partsSeen := make([]int, len(g.owners))
	for memberID, member := range g.members {
		if member.info.ID != memberID || member.active == member.departed || member.info.Active != member.active {
			consistent = false
		}
		if member.active {
			active++
		} else {
			departed++
		}
		if member.departed && len(member.info.Partitions) != 0 {
			consistent = false
		}
		for _, partition := range member.info.Partitions {
			if partition < 0 || partition >= len(g.owners) {
				consistent = false
				continue
			}
			if g.owners[partition] != memberID {
				consistent = false
			}
			partsSeen[partition]++
			if partsSeen[partition] != 1 {
				consistent = false
			}
		}
	}

	assigned := 0
	for partition, owner := range g.owners {
		if owner == "" {
			if partsSeen[partition] != 0 {
				consistent = false
			}
			continue
		}
		assigned++
		ownerRecord, ok := g.members[owner]
		if !ok || !ownerRecord.active || partsSeen[partition] != 1 {
			consistent = false
		}
	}

	if len(g.offsets) != len(g.offsetGen) {
		consistent = false
	}
	for partition, offset := range g.offsets {
		if partition < 0 || partition >= len(g.owners) || offset < 0 {
			consistent = false
		}
		generation, ok := g.offsetGen[partition]
		if !ok || generation == 0 || generation > g.generation {
			consistent = false
		}
	}

	if g.stats.Members != len(g.members) || g.stats.Active != active ||
		g.stats.Departed != departed || g.stats.Partitions != g.cfg.PartitionCount ||
		g.stats.Assigned != assigned || g.stats.Unassigned != g.cfg.PartitionCount-assigned {
		consistent = false
	}

	report.Active = active
	report.Departed = departed
	report.Assigned = assigned
	report.Consistent = consistent
	return report, nil
}

// Configure replaces the bounds without touching members, assignments or
// offsets. Every bound must be positive, the member ceiling must not be
// smaller than the retained member count and the partition count must not drop
// below a committed partition. A successful configuration advances the
// generation.
func (g *ConsumerGroup) Configure(cfg GroupConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if cfg.MaxMembers <= 0 || cfg.PartitionCount <= 0 || cfg.InitialGeneration == 0 || cfg.SweepBudget <= 0 {
		return g.reject(ErrInvalidArgument)
	}
	if cfg.MaxMembers < len(g.members) {
		return g.reject(ErrInvalidArgument)
	}
	for partition := range g.offsets {
		if partition < 0 || partition >= cfg.PartitionCount {
			return g.reject(ErrInvalidArgument)
		}
	}
	for partition, owner := range g.owners {
		if owner != "" && partition >= cfg.PartitionCount {
			return g.reject(ErrInvalidArgument)
		}
	}

	newOwners := make([]string, cfg.PartitionCount)
	copy(newOwners, g.owners)
	g.owners = newOwners
	g.cfg = cfg
	g.generation++
	g.stats.Generation = g.generation
	g.refreshStats()
	return nil
}

// Join adds one member under the given generation. The identifier must not be
// empty, the generation must equal the current group generation, the member
// must not already be active and the retained member count must stay within
// MaxMembers. A joined member starts without partitions until the next
// rebalance.
func (g *ConsumerGroup) Join(memberID string, generation uint64) (MemberInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if strings.TrimSpace(memberID) == "" {
		return MemberInfo{}, g.reject(ErrInvalidArgument)
	}
	if generation != g.generation {
		return MemberInfo{}, g.reject(ErrStaleGeneration)
	}

	if existing, ok := g.members[memberID]; ok {
		if existing.active {
			return MemberInfo{}, g.reject(ErrMemberExists)
		}
		g.sequence++
		existing.info = MemberInfo{
			ID:         memberID,
			Generation: g.generation,
			Active:     true,
			Sequence:   g.sequence,
		}
		existing.active = true
		existing.departed = false
		existing.heartbeats = 0
		existing.left = nil
		existing.right = nil
		existing.priority = splitmix64(g.sequence)
		g.activeRoot = treapInsert(g.activeRoot, existing)
		g.activeN++
		g.departedN--
		g.refreshStats()
		return g.effectiveInfo(existing), nil
	}

	if len(g.members) >= g.cfg.MaxMembers {
		return MemberInfo{}, g.reject(ErrMemberLimit)
	}

	g.sequence++
	member := &groupMember{
		info: MemberInfo{
			ID:         memberID,
			Generation: g.generation,
			Active:     true,
			Sequence:   g.sequence,
		},
		active:   true,
		priority: splitmix64(g.sequence),
	}
	g.members[memberID] = member
	g.activeRoot = treapInsert(g.activeRoot, member)
	g.activeN++
	g.refreshStats()
	return g.effectiveInfo(member), nil
}

// Leave marks one active member as departed and releases its partitions. The
// member record stays retained until a sweep pass removes it. The identifier
// must be known, the generation must equal the current group generation and
// the member must still be active.
func (g *ConsumerGroup) Leave(memberID string, generation uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	member, ok := g.members[memberID]
	if !ok {
		return g.reject(ErrMemberMissing)
	}
	if generation != g.generation {
		return g.reject(ErrStaleGeneration)
	}
	if !member.active {
		return g.reject(ErrMemberInactive)
	}

	for _, partition := range member.info.Partitions {
		if partition >= 0 && partition < len(g.owners) && g.owners[partition] == memberID {
			g.owners[partition] = ""
			g.assignedN--
		}
	}
	member.info.Partitions = nil
	member.info.Active = false
	member.info.Generation = g.generation
	member.active = false
	member.departed = true
	g.activeRoot = treapDelete(g.activeRoot, memberID)
	g.activeN--
	g.departedN++
	heap.Push(&g.departedHeap, sweepEntry{id: memberID, sequence: member.info.Sequence})
	g.refreshStats()
	return nil
}

// Member reports one retained member record, including departed members.
func (g *ConsumerGroup) Member(memberID string) (MemberInfo, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	member, ok := g.members[memberID]
	if !ok {
		return MemberInfo{}, false
	}
	return g.effectiveInfo(member), true
}

// Members reports every retained member record in ascending identifier order.
func (g *ConsumerGroup) Members() []MemberInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := make([]string, 0, len(g.members))
	for memberID := range g.members {
		ids = append(ids, memberID)
	}
	sort.Strings(ids)
	members := make([]MemberInfo, 0, len(ids))
	for _, memberID := range ids {
		members = append(members, g.effectiveInfo(g.members[memberID]))
	}
	return members
}

// Rebalance advances the group generation and hands every partition to the
// active members in a stable round-robin order. Departed members receive no
// partition. The report carries the previous and the new generation.
func (g *ConsumerGroup) Rebalance() (RebalanceReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	from := g.generation
	to := from + 1

	for partition, owner := range g.owners {
		if owner == "" {
			continue
		}
		if member, ok := g.members[owner]; ok {
			member.info.Partitions = member.info.Partitions[:0]
		}
		g.owners[partition] = ""
	}
	g.assignedN = 0

	partitions := len(g.owners)
	limit := g.activeN
	if limit > partitions {
		limit = partitions
	}
	if limit > 0 {
		walkActive(g.activeRoot, limit, func(member *groupMember, index int) {
			capacity := 0
			if g.activeN > partitions {
				capacity = 1
			} else if g.activeN > 0 {
				capacity = partitions / g.activeN
				if index < partitions%g.activeN {
					capacity++
				}
			}
			partitionsForMember := member.info.Partitions[:0]
			if cap(partitionsForMember) < capacity {
				partitionsForMember = make([]int, 0, capacity)
			}
			member.info.Partitions = partitionsForMember
			if g.activeN > partitions {
				member.info.Partitions = append(member.info.Partitions, index)
				g.owners[index] = member.info.ID
				return
			}
			for partition := index; partition < partitions; partition += g.activeN {
				member.info.Partitions = append(member.info.Partitions, partition)
				g.owners[partition] = member.info.ID
			}
		})
		g.assignedN = partitions
	}

	g.generation = to
	g.stats.Rebalances++
	g.refreshStats()
	assigned := g.assignedN
	return RebalanceReport{
		From:       from,
		To:         to,
		Members:    g.activeN,
		Partitions: partitions,
		Assigned:   assigned,
		Unassigned: partitions - assigned,
		Generation: to,
	}, nil
}

// Assignment reports the partitions held by one member in ascending order.
func (g *ConsumerGroup) Assignment(memberID string) []int {
	g.mu.Lock()
	defer g.mu.Unlock()
	member, ok := g.members[memberID]
	if !ok || !member.active {
		return nil
	}
	return append([]int(nil), member.info.Partitions...)
}

// Assignments reports the partitions held by every active member, ordered by
// member identifier.
func (g *ConsumerGroup) Assignments() []Assignment {
	g.mu.Lock()
	defer g.mu.Unlock()
	assignments := make([]Assignment, 0, g.activeN)
	walkActive(g.activeRoot, g.activeN, func(member *groupMember, _ int) {
		assignments = append(assignments, Assignment{
			MemberID:   member.info.ID,
			Partitions: append([]int(nil), member.info.Partitions...),
		})
	})
	return assignments
}

// Commit records one offset for one partition under an explicit generation.
// The generation must equal the current group generation, the member must be
// active and must own the partition, the offset must not be negative and must
// move the partition watermark strictly forward. An accepted commit does not
// advance the group generation.
func (g *ConsumerGroup) Commit(memberID string, partition int, offset int64, generation uint64) (CommitReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if generation != g.generation {
		return CommitReceipt{}, g.reject(ErrStaleGeneration)
	}
	member, ok := g.members[memberID]
	if !ok {
		return CommitReceipt{}, g.reject(ErrMemberMissing)
	}
	if !member.active {
		return CommitReceipt{}, g.reject(ErrMemberInactive)
	}
	if partition < 0 || partition >= len(g.owners) {
		return CommitReceipt{}, g.reject(ErrPartitionMissing)
	}
	if g.owners[partition] != memberID {
		return CommitReceipt{}, g.reject(ErrPartitionNotOwned)
	}
	if offset < 0 {
		return CommitReceipt{}, g.reject(ErrInvalidArgument)
	}
	previous, committed := g.offsets[partition]
	if committed && offset <= previous {
		return CommitReceipt{}, g.reject(ErrOffsetStale)
	}

	g.offsets[partition] = offset
	g.offsetGen[partition] = g.generation
	g.stats.Commits++
	g.refreshStats()
	return CommitReceipt{
		MemberID:   memberID,
		Partition:  partition,
		Offset:     offset,
		Previous:   previous,
		Generation: g.generation,
	}, nil
}

// Committed reports the watermark of one partition.
func (g *ConsumerGroup) Committed(partition int) (int64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if partition < 0 || partition >= len(g.owners) {
		return 0, false
	}
	offset, ok := g.offsets[partition]
	return offset, ok
}

// Offsets reports every committed watermark in ascending partition order.
func (g *ConsumerGroup) Offsets() []PartitionOffset {
	g.mu.Lock()
	defer g.mu.Unlock()
	partitions := make([]int, 0, len(g.offsets))
	for partition := range g.offsets {
		partitions = append(partitions, partition)
	}
	sort.Ints(partitions)
	offsets := make([]PartitionOffset, 0, len(partitions))
	for _, partition := range partitions {
		offsets = append(offsets, PartitionOffset{
			Partition:  partition,
			Offset:     g.offsets[partition],
			Generation: g.offsetGen[partition],
		})
	}
	return offsets
}

// Heartbeat records one heartbeat for an active member under an explicit
// generation. The generation must equal the current group generation. An
// accepted heartbeat does not advance the group generation.
func (g *ConsumerGroup) Heartbeat(memberID string, generation uint64) (HeartbeatReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if generation != g.generation {
		return HeartbeatReceipt{}, g.reject(ErrStaleGeneration)
	}
	member, ok := g.members[memberID]
	if !ok {
		return HeartbeatReceipt{}, g.reject(ErrMemberMissing)
	}
	if !member.active {
		return HeartbeatReceipt{}, g.reject(ErrMemberInactive)
	}

	member.heartbeats++
	member.info.Heartbeats = member.heartbeats
	g.stats.Heartbeats++
	g.refreshStats()
	return HeartbeatReceipt{
		MemberID:   memberID,
		Generation: g.generation,
		Sequence:   uint64(member.heartbeats),
	}, nil
}

// PartitionState reports the owner and watermark of one partition.
func (g *ConsumerGroup) PartitionState(partition int) (PartitionInfo, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if partition < 0 || partition >= len(g.owners) {
		return PartitionInfo{}, false
	}
	return PartitionInfo{
		Partition:  partition,
		Owner:      g.owners[partition],
		Offset:     g.offsets[partition],
		Generation: g.offsetGen[partition],
	}, true
}

// Sweep removes at most SweepBudget departed member records in ascending
// identifier order. Assignments and watermarks are untouched. A pass that
// removes nothing leaves the generation unchanged.
func (g *ConsumerGroup) Sweep() (SweepReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	budget := g.cfg.SweepBudget
	removed := make([]string, 0, budget)
	for len(removed) < budget && len(g.departedHeap) > 0 {
		entry := heap.Pop(&g.departedHeap).(sweepEntry)
		member, ok := g.members[entry.id]
		if !ok || !member.departed || member.info.Sequence != entry.sequence {
			continue
		}
		for _, partition := range member.info.Partitions {
			if partition >= 0 && partition < len(g.owners) && g.owners[partition] == entry.id {
				g.owners[partition] = ""
				g.assignedN--
			}
		}
		delete(g.members, entry.id)
		g.departedN--
		removed = append(removed, entry.id)
	}

	if len(removed) > 0 {
		g.generation++
		g.stats.Removed += int64(len(removed))
	}
	g.stats.Sweeps++
	g.refreshStats()
	return SweepReport{
		Examined:   len(removed),
		Removed:    removed,
		Retained:   g.departedN,
		BudgetLeft: budget - len(removed),
		Generation: g.generation,
	}, nil
}

const snapshotMagic = "CGR-SNAPSHOT-1\n"

type snapshotMember struct {
	ID         string
	Generation uint64
	Active     bool
	Departed   bool
	Sequence   uint64
	Heartbeats int64
	Partitions []int
}

type groupSnapshot struct {
	Version    int
	Config     GroupConfig
	Generation uint64
	Sequence   uint64
	Members    []snapshotMember
	Owners     []string
	Offsets    []PartitionOffset
	Stats      GroupStats
}

// Snapshot exports the whole group state as opaque bytes.
func (g *ConsumerGroup) Snapshot() ([]byte, error) {
	g.mu.Lock()
	members := make([]snapshotMember, 0, len(g.members))
	ids := make([]string, 0, len(g.members))
	for memberID := range g.members {
		ids = append(ids, memberID)
	}
	sort.Strings(ids)
	for _, memberID := range ids {
		member := g.members[memberID]
		info := g.effectiveInfo(member)
		members = append(members, snapshotMember{
			ID:         info.ID,
			Generation: info.Generation,
			Active:     member.active,
			Departed:   member.departed,
			Sequence:   info.Sequence,
			Heartbeats: info.Heartbeats,
			Partitions: append([]int(nil), member.info.Partitions...),
		})
	}
	owners := append([]string(nil), g.owners...)
	partitions := make([]int, 0, len(g.offsets))
	for partition := range g.offsets {
		partitions = append(partitions, partition)
	}
	sort.Ints(partitions)
	offsets := make([]PartitionOffset, 0, len(partitions))
	for _, partition := range partitions {
		offsets = append(offsets, PartitionOffset{
			Partition:  partition,
			Offset:     g.offsets[partition],
			Generation: g.offsetGen[partition],
		})
	}
	g.refreshStats()
	snapshot := groupSnapshot{
		Version:    1,
		Config:     g.cfg,
		Generation: g.generation,
		Sequence:   g.sequence,
		Members:    members,
		Owners:     owners,
		Offsets:    offsets,
		Stats:      g.stats,
	}
	g.mu.Unlock()

	var payload bytes.Buffer
	if err := gob.NewEncoder(&payload).Encode(snapshot); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload.Bytes())
	data := make([]byte, 0, len(snapshotMagic)+len(sum)+payload.Len())
	data = append(data, snapshotMagic...)
	data = append(data, sum[:]...)
	data = append(data, payload.Bytes()...)
	return data, nil
}

func decodeSnapshot(data []byte) (groupSnapshot, error) {
	var snapshot groupSnapshot
	header := len(snapshotMagic) + sha256.Size
	if len(data) < header || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return snapshot, ErrBadSnapshot
	}
	payload := data[len(snapshotMagic)+sha256.Size:]
	sum := sha256.Sum256(payload)
	if !bytes.Equal(sum[:], data[len(snapshotMagic):len(snapshotMagic)+sha256.Size]) {
		return snapshot, ErrBadSnapshot
	}
	if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&snapshot); err != nil {
		return groupSnapshot{}, ErrBadSnapshot
	}
	if snapshot.Version != 1 {
		return groupSnapshot{}, ErrBadSnapshot
	}
	return snapshot, nil
}

func buildSnapshotState(snapshot groupSnapshot) (*ConsumerGroup, error) {
	cfg := snapshot.Config
	if cfg.MaxMembers <= 0 || cfg.PartitionCount <= 0 || cfg.InitialGeneration == 0 ||
		cfg.SweepBudget <= 0 || cfg.MaxMembers < len(snapshot.Members) ||
		len(snapshot.Owners) != cfg.PartitionCount || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	state := &ConsumerGroup{
		cfg:        cfg,
		generation: snapshot.Generation,
		sequence:   snapshot.Sequence,
		members:    make(map[string]*groupMember, len(snapshot.Members)),
		owners:     append([]string(nil), snapshot.Owners...),
		offsets:    make(map[int]int64, len(snapshot.Offsets)),
		offsetGen:  make(map[int]uint64, len(snapshot.Offsets)),
		stats:      snapshot.Stats,
	}
	partsSeen := make([]int, len(state.owners))
	for _, saved := range snapshot.Members {
		if strings.TrimSpace(saved.ID) == "" || saved.Active == saved.Departed || saved.Heartbeats < 0 ||
			saved.Sequence == 0 || saved.Sequence > snapshot.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.members[saved.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if saved.Active && saved.Generation != snapshot.Generation {
			return nil, ErrBadSnapshot
		}
		if saved.Departed && (saved.Generation == 0 || saved.Generation > snapshot.Generation) {
			return nil, ErrBadSnapshot
		}
		if saved.Departed && len(saved.Partitions) != 0 {
			return nil, ErrBadSnapshot
		}
		member := &groupMember{
			info: MemberInfo{
				ID:         saved.ID,
				Generation: saved.Generation,
				Active:     saved.Active,
				Sequence:   saved.Sequence,
				Heartbeats: saved.Heartbeats,
			},
			active:     saved.Active,
			departed:   saved.Departed,
			heartbeats: saved.Heartbeats,
			priority:   splitmix64(saved.Sequence),
		}
		for _, partition := range saved.Partitions {
			if partition < 0 || partition >= len(state.owners) || state.owners[partition] != saved.ID {
				return nil, ErrBadSnapshot
			}
			partsSeen[partition]++
			if partsSeen[partition] != 1 {
				return nil, ErrBadSnapshot
			}
			member.info.Partitions = append(member.info.Partitions, partition)
		}
		if saved.Active {
			state.activeRoot = treapInsert(state.activeRoot, member)
			state.activeN++
		} else {
			state.departedN++
		}
		state.members[saved.ID] = member
	}
	for partition, owner := range state.owners {
		if owner == "" {
			if partsSeen[partition] != 0 {
				return nil, ErrBadSnapshot
			}
			continue
		}
		ownerRecord, ok := state.members[owner]
		if !ok || !ownerRecord.active || partsSeen[partition] != 1 {
			return nil, ErrBadSnapshot
		}
		state.assignedN++
	}
	for _, watermark := range snapshot.Offsets {
		if watermark.Partition < 0 || watermark.Partition >= len(state.owners) ||
			watermark.Offset < 0 || watermark.Generation == 0 || watermark.Generation > snapshot.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.offsets[watermark.Partition]; exists {
			return nil, ErrBadSnapshot
		}
		state.offsets[watermark.Partition] = watermark.Offset
		state.offsetGen[watermark.Partition] = watermark.Generation
	}
	state.stats.Members = len(state.members)
	state.stats.Active = state.activeN
	state.stats.Departed = state.departedN
	state.stats.Partitions = cfg.PartitionCount
	state.stats.Assigned = state.assignedN
	state.stats.Unassigned = cfg.PartitionCount - state.assignedN
	state.stats.Generation = state.generation
	for _, member := range state.members {
		if member.departed {
			state.departedHeap = append(state.departedHeap, sweepEntry{id: member.info.ID, sequence: member.info.Sequence})
		}
	}
	heap.Init(&state.departedHeap)
	return state, nil
}

// Restore replaces the whole group state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot whose generation is older than the current one is rejected, so the
// group generation never moves backwards.
func (g *ConsumerGroup) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.reject(ErrBadSnapshot)
	}
	state, err := buildSnapshotState(snapshot)
	if err != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.reject(ErrBadSnapshot)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if snapshot.Generation < g.generation {
		return g.reject(ErrGenerationRollback)
	}
	g.cfg = state.cfg
	g.generation = state.generation
	g.sequence = state.sequence
	g.members = state.members
	g.owners = state.owners
	g.assignedN = state.assignedN
	g.activeN = state.activeN
	g.departedN = state.departedN
	g.activeRoot = state.activeRoot
	g.departedHeap = state.departedHeap
	g.offsets = state.offsets
	g.offsetGen = state.offsetGen
	g.stats = state.stats
	g.refreshStats()
	return nil
}
