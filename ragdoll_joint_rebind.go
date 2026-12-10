package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the ragdoll joint board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSkeletonUnknown = errors.New("skeleton is not registered")
	ErrSkeletonExists  = errors.New("skeleton is already registered")
	ErrSkeletonLimit   = errors.New("skeleton capacity reached")
	ErrBoneUnknown     = errors.New("bone is not part of the skeleton")
	ErrBoneLimit       = errors.New("skeleton bone count out of range")
	ErrRigUnknown      = errors.New("ragdoll is not tracked")
	ErrRigExists       = errors.New("ragdoll is already tracked")
	ErrRigLimit        = errors.New("ragdoll capacity reached")
	ErrRigState        = errors.New("ragdoll is not in a usable state")
	ErrJointExists     = errors.New("bone already has a joint")
	ErrJointMissing    = errors.New("joint is not bound")
	ErrJointLimit      = errors.New("joint capacity reached")
	ErrJointCycle      = errors.New("joint would close a cycle")
	ErrStaleGeneration = errors.New("handle belongs to an older generation")
	ErrStaleHandle     = errors.New("joint handle was superseded")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("board invariant violated")
)

// Ragdoll states kept by the board.
const (
	RagdollAwake      = "awake"
	RagdollAsleep     = "asleep"
	RagdollDespawning = "despawning"
)

const (
	ragdollSnapshotMagic   = "ragdoll-joint-board/v1"
	ragdollSnapshotVersion = 1
	minJointAngle          = -180
	maxJointAngle          = 180
)

// RagdollConfig bounds one joint board.
type RagdollConfig struct {
	MaxSkeletons int // skeletons the board may hold
	MaxBones     int // bones one skeleton may declare
	MaxRigs      int // ragdolls the board may track
	MaxJoints    int // joints one ragdoll may hold
	EvictBudget  int // despawning ragdolls one eviction pass may remove
}

// SkeletonDef declares one skeleton and its bones.
type SkeletonDef struct {
	ID    string
	Bones []string
}

// SkeletonView reports the shape of one registered skeleton.
type SkeletonView struct {
	ID    string
	Bones int
	Rigs  int
}

// JointLimit is the angular range one joint allows.
type JointLimit struct {
	Min int
	Max int
}

// RigHandle is the generation token of one ragdoll. Every operation that can
// change the bones of a ragdoll requires the current handle.
type RigHandle struct {
	RigID      string
	SkeletonID string
	Generation uint64
}

// JointHandle identifies one bound joint in one skeleton generation.
type JointHandle struct {
	RigID      string
	Parent     string
	Child      string
	Generation uint64
	Epoch      uint64
}

// RagdollView reports the visible state of one ragdoll.
type RagdollView struct {
	RigID      string
	SkeletonID string
	Generation uint64
	State      string
	Joints     int
	Revision   uint64
}

// JointView reports one bound joint.
type JointView struct {
	RigID      string
	Parent     string
	Child      string
	Min        int
	Max        int
	Generation uint64
	Epoch      uint64
}

// EvictReport is the outcome of one bounded eviction pass.
type EvictReport struct {
	Examined   int // despawning ragdolls inspected in this pass
	Evicted    int // ragdolls removed from the board
	Remaining  int // despawning ragdolls still on the board
	BudgetLeft int // ragdolls the pass was allowed to inspect but did not
	Generation uint64
}

// RagdollStats counts the activity of one joint board.
type RagdollStats struct {
	Skeletons  int
	Rigs       int
	Awake      int
	Asleep     int
	Despawning int
	Joints     int
	Spawns     int64
	Respawns   int64
	Rebinds    int64
	Sleeps     int64
	Wakes      int64
	Evicted    int64
	Rejected   int64
	Revision   uint64
	Generation uint64
}

// ragdollJointState is one joint slot. Slots are indexed by the child bone,
// which makes the child's single-parent and limit record one shared fact.
// Parent is stored as parent index plus one so the zero value means unbound.
type ragdollJointState struct {
	parent int32
	min    int16
	max    int16
	epoch  uint64
}

// ragdollSkeletonState stores the immutable bone table of a skeleton.
type ragdollSkeletonState struct {
	id        string
	bones     []string
	boneIndex map[string]int32
}

// componentState is a union-find over the bones of one ragdoll. union-by-size
// bounds a cycle check to ceil(log2(MaxBones)) parent links. For the accepted
// fifty-thousand-joint case that is at most sixteen links, below the required
// twenty-four.
type componentState struct {
	parent []int32
	size   []int32
	nature []int32 // only meaningful at a union-find root
	rootOf []int32 // only meaningful at a natural root
}

// ragdollRigState is one tracked ragdoll plus its per-bone joint table.
type ragdollRigState struct {
	view       RagdollView
	slots      []ragdollJointState
	firstChild []int32  // direct child index plus one; the chain is linear
	epochHigh  []uint64 // last epoch issued for each child in this generation
	components componentState
	jointCount int
}

type evictNode struct {
	id   string
	next *evictNode
	prev *evictNode
}

// RagdollJointBoard arbitrates skeletons, generation stamped ragdoll handles,
// the joint chains bound on each ragdoll, the limit table and the eviction
// queue shared by the rebind and wake paths.
type RagdollJointBoard struct {
	cfg RagdollConfig

	mu              sync.Mutex
	generation      uint64
	revision        uint64
	sequence        uint64
	skeletons       map[string]*ragdollSkeletonState
	rigs            map[string]*ragdollRigState
	generationFloor map[string]uint64
	evictHead       *evictNode
	evictTail       *evictNode
	evictCount      int
	stats           RagdollStats
}

// NewRagdollJointBoard builds a usable, empty board with the given bounds.
// The board starts at generation 1 and revision 0.
func NewRagdollJointBoard(cfg RagdollConfig) *RagdollJointBoard {
	return &RagdollJointBoard{
		cfg:             cfg,
		generation:      1,
		skeletons:       make(map[string]*ragdollSkeletonState),
		rigs:            make(map[string]*ragdollRigState),
		generationFloor: make(map[string]uint64),
		stats:           RagdollStats{Generation: 1},
	}
}

func validConfig(cfg RagdollConfig) bool {
	return cfg.MaxSkeletons > 0 && cfg.MaxBones > 0 && cfg.MaxRigs > 0 &&
		cfg.MaxJoints > 0 && cfg.EvictBudget > 0
}

func validLimit(limit JointLimit) bool {
	return limit.Min >= minJointAngle && limit.Max <= maxJointAngle && limit.Min <= limit.Max
}

func makeSkeletonState(id string, bones []string) (*ragdollSkeletonState, error) {
	if id == "" || len(bones) == 0 {
		return nil, ErrInvalidArgument
	}
	sorted := make([]string, len(bones))
	for index, bone := range bones {
		if bone == "" {
			return nil, ErrInvalidArgument
		}
		sorted[index] = bone
	}
	sort.Strings(sorted)
	for index := 1; index < len(sorted); index++ {
		if sorted[index] == sorted[index-1] {
			return nil, ErrInvalidArgument
		}
	}
	state := &ragdollSkeletonState{
		id:        id,
		bones:     sorted,
		boneIndex: make(map[string]int32, len(sorted)),
	}
	for index, bone := range sorted {
		state.boneIndex[bone] = int32(index)
	}
	return state, nil
}

func newComponentState(size int) componentState {
	parent := make([]int32, size)
	rankSize := make([]int32, size)
	nature := make([]int32, size)
	rootOf := make([]int32, size)
	for index := 0; index < size; index++ {
		parent[index] = int32(index)
		rankSize[index] = 1
		nature[index] = int32(index)
		rootOf[index] = int32(index)
	}
	return componentState{parent: parent, size: rankSize, nature: nature, rootOf: rootOf}
}

func (c *componentState) find(index int32) int32 {
	root := index
	for c.parent[root] != root {
		root = c.parent[root]
	}
	for index != root {
		next := c.parent[index]
		c.parent[index] = root
		index = next
	}
	return root
}

func (c *componentState) reset(size int) {
	if cap(c.parent) < size {
		*c = newComponentState(size)
		return
	}
	c.parent = c.parent[:size]
	c.size = c.size[:size]
	c.nature = c.nature[:size]
	c.rootOf = c.rootOf[:size]
	for index := 0; index < size; index++ {
		c.parent[index] = int32(index)
		c.size[index] = 1
		c.nature[index] = int32(index)
		c.rootOf[index] = int32(index)
	}
}

func (c *componentState) union(parent, child int32) bool {
	parentRoot := c.find(parent)
	childRoot := c.rootOf[child]
	if parentRoot == childRoot {
		return false
	}
	parentNature := c.nature[parentRoot]
	var root int32
	if c.size[parentRoot] >= c.size[childRoot] {
		c.parent[childRoot] = parentRoot
		c.size[parentRoot] += c.size[childRoot]
		root = parentRoot
	} else {
		c.parent[parentRoot] = childRoot
		c.size[childRoot] += c.size[parentRoot]
		root = childRoot
	}
	c.nature[root] = parentNature
	c.rootOf[parentNature] = root
	return true
}

func (c *componentState) rebuild(slots []ragdollJointState) {
	c.reset(len(slots))
	for child, slot := range slots {
		if slot.parent == 0 {
			continue
		}
		parent := slot.parent - 1
		parentRoot := c.find(parent)
		childRoot := c.find(int32(child))
		if parentRoot == childRoot {
			continue
		}
		if c.size[parentRoot] >= c.size[childRoot] {
			c.parent[childRoot] = parentRoot
			c.size[parentRoot] += c.size[childRoot]
		} else {
			c.parent[parentRoot] = childRoot
			c.size[childRoot] += c.size[parentRoot]
		}
	}
	for index := range slots {
		if slots[index].parent != 0 {
			continue
		}
		root := c.find(int32(index))
		c.nature[root] = int32(index)
		c.rootOf[index] = root
	}
}

func newRigState(id string, generation uint64, skeletonID, state string, boneCount int) *ragdollRigState {
	rig := &ragdollRigState{
		view: RagdollView{
			RigID:      id,
			SkeletonID: skeletonID,
			Generation: generation,
			State:      state,
		},
		slots:      make([]ragdollJointState, boneCount),
		firstChild: make([]int32, boneCount),
		epochHigh:  make([]uint64, boneCount),
		components: newComponentState(boneCount),
	}
	return rig
}

func (b *RagdollJointBoard) skeletonFor(rig *ragdollRigState) *ragdollSkeletonState {
	return b.skeletons[rig.view.SkeletonID]
}

func (b *RagdollJointBoard) viewOf(rig *ragdollRigState) RagdollView {
	view := rig.view
	view.Joints = rig.jointCount
	view.Revision = b.revision
	return view
}

func (b *RagdollJointBoard) reject(err error) error {
	b.stats.Rejected++
	return err
}

func (b *RagdollJointBoard) advance(generation bool) {
	b.revision++
	if generation {
		b.generation++
	}
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
}

func (b *RagdollJointBoard) statsLocked() RagdollStats {
	stats := b.stats
	stats.Skeletons = len(b.skeletons)
	stats.Rigs = len(b.rigs)
	stats.Awake = 0
	stats.Asleep = 0
	stats.Despawning = 0
	stats.Joints = 0
	for _, rig := range b.rigs {
		switch rig.view.State {
		case RagdollAwake:
			stats.Awake++
		case RagdollAsleep:
			stats.Asleep++
		case RagdollDespawning:
			stats.Despawning++
		}
		stats.Joints += rig.jointCount
	}
	stats.Revision = b.revision
	stats.Generation = b.generation
	return stats
}

func (b *RagdollJointBoard) requireRig(rigID string) (*ragdollRigState, error) {
	rig, ok := b.rigs[rigID]
	if !ok {
		return nil, ErrRigUnknown
	}
	return rig, nil
}

func (b *RagdollJointBoard) requireHandle(rigID string, handle RigHandle) (*ragdollRigState, error) {
	rig, err := b.requireRig(rigID)
	if err != nil {
		return nil, err
	}
	if handle.RigID != rigID || handle.SkeletonID != rig.view.SkeletonID || handle.Generation != rig.view.Generation {
		return nil, ErrStaleGeneration
	}
	return rig, nil
}

func (b *RagdollJointBoard) requireJoint(rig *ragdollRigState, handle JointHandle) (int32, *ragdollJointState, string, error) {
	if handle.RigID != rig.view.RigID || handle.Generation != rig.view.Generation {
		return 0, nil, "", ErrStaleGeneration
	}
	sk := b.skeletonFor(rig)
	if sk == nil {
		return 0, nil, "", ErrSkeletonUnknown
	}
	child, ok := sk.boneIndex[handle.Child]
	if !ok || child < 0 || int(child) >= len(rig.slots) {
		return 0, nil, "", ErrJointMissing
	}
	slot := &rig.slots[child]
	if slot.parent == 0 {
		return 0, nil, "", ErrJointMissing
	}
	parentIndex := slot.parent - 1
	if parentIndex < 0 || int(parentIndex) >= len(sk.bones) || sk.bones[parentIndex] != handle.Parent {
		return 0, nil, "", ErrJointMissing
	}
	if slot.epoch != handle.Epoch {
		return 0, nil, "", ErrStaleHandle
	}
	return child, slot, sk.bones[parentIndex], nil
}

func (b *RagdollJointBoard) appendEvict(rigID string) {
	node := &evictNode{id: rigID}
	if b.evictTail == nil {
		b.evictHead = node
		b.evictTail = node
	} else {
		node.prev = b.evictTail
		b.evictTail.next = node
		b.evictTail = node
	}
	b.evictCount++
}

func (b *RagdollJointBoard) popEvict() string {
	if b.evictHead == nil {
		return ""
	}
	node := b.evictHead
	b.evictHead = node.next
	if b.evictHead == nil {
		b.evictTail = nil
	} else {
		b.evictHead.prev = nil
	}
	b.evictCount--
	return node.id
}

func (b *RagdollJointBoard) clearRigJoints(rig *ragdollRigState) {
	if rig.jointCount == 0 {
		return
	}
	for index := range rig.slots {
		rig.slots[index] = ragdollJointState{}
		rig.firstChild[index] = 0
		rig.epochHigh[index] = 0
	}
	rig.jointCount = 0
	rig.components.reset(len(rig.slots))
}

// Config returns the bounds the board was built with.
func (b *RagdollJointBoard) Config() (RagdollConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg, nil
}

// Configure replaces the bounds without touching skeletons, ragdolls or bound
// joints. Every bound must be positive. A successful configuration advances
// the generation and the revision; existing records are preserved even when a
// new bound is smaller than the current population.
func (b *RagdollJointBoard) Configure(cfg RagdollConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validConfig(cfg) {
		return b.reject(ErrInvalidArgument)
	}
	b.cfg = cfg
	b.advance(true)
	return nil
}

// Generation reports the current constraint index generation.
func (b *RagdollJointBoard) Generation() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation, nil
}

// Revision reports the current revision of the board.
func (b *RagdollJointBoard) Revision() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision, nil
}

// Stats returns the counters of the board.
func (b *RagdollJointBoard) Stats() (RagdollStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statsLocked(), nil
}

// DefineSkeleton registers one skeleton. The identifier must not be empty,
// the bone list must not be empty, carry no blank or repeated bone, the bone
// count must fit MaxBones, the identifier must be unused and the board must
// stay within MaxSkeletons. An accepted definition advances the revision and
// the generation.
func (b *RagdollJointBoard) DefineSkeleton(def SkeletonDef) (SkeletonView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if def.ID == "" || len(def.Bones) == 0 {
		return SkeletonView{}, b.reject(ErrInvalidArgument)
	}
	if len(def.Bones) > b.cfg.MaxBones {
		return SkeletonView{}, b.reject(ErrBoneLimit)
	}
	state, err := makeSkeletonState(def.ID, def.Bones)
	if err != nil {
		return SkeletonView{}, b.reject(err)
	}
	if _, ok := b.skeletons[def.ID]; ok {
		return SkeletonView{}, b.reject(ErrSkeletonExists)
	}
	if len(b.skeletons) >= b.cfg.MaxSkeletons {
		return SkeletonView{}, b.reject(ErrSkeletonLimit)
	}
	b.skeletons[def.ID] = state
	b.advance(true)
	return SkeletonView{ID: def.ID, Bones: len(state.bones), Rigs: 0}, nil
}

// Skeleton reports one registered skeleton.
func (b *RagdollJointBoard) Skeleton(skeletonID string) (SkeletonView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	state, ok := b.skeletons[skeletonID]
	if !ok {
		return SkeletonView{}, false, nil
	}
	rigs := 0
	for _, rig := range b.rigs {
		if rig.view.SkeletonID == skeletonID {
			rigs++
		}
	}
	return SkeletonView{ID: skeletonID, Bones: len(state.bones), Rigs: rigs}, true, nil
}

// Skeletons reports every registered skeleton in ascending identifier order.
func (b *RagdollJointBoard) Skeletons() ([]SkeletonView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.skeletons))
	for id := range b.skeletons {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	result := make([]SkeletonView, 0, len(ids))
	for _, id := range ids {
		state := b.skeletons[id]
		rigs := 0
		for _, rig := range b.rigs {
			if rig.view.SkeletonID == id {
				rigs++
			}
		}
		result = append(result, SkeletonView{ID: id, Bones: len(state.bones), Rigs: rigs})
	}
	return result, nil
}

// Spawn tracks one ragdoll on a registered skeleton. The identifier must not
// be empty and must be unused, the skeleton must be registered and the board
// must stay within MaxRigs. The ragdoll starts awake, at skeleton generation
// one and without joints. An accepted spawn advances the revision and the
// generation.
func (b *RagdollJointBoard) Spawn(rigID, skeletonID string) (RigHandle, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if rigID == "" {
		return RigHandle{}, b.reject(ErrInvalidArgument)
	}
	if _, ok := b.rigs[rigID]; ok {
		return RigHandle{}, b.reject(ErrRigExists)
	}
	sk, ok := b.skeletons[skeletonID]
	if !ok {
		return RigHandle{}, b.reject(ErrSkeletonUnknown)
	}
	if len(b.rigs) >= b.cfg.MaxRigs {
		return RigHandle{}, b.reject(ErrRigLimit)
	}
	generation := uint64(1)
	if floor := b.generationFloor[rigID]; floor >= generation {
		generation = floor + 1
	}
	b.generationFloor[rigID] = generation
	rig := newRigState(rigID, generation, skeletonID, RagdollAwake, len(sk.bones))
	b.rigs[rigID] = rig
	b.stats.Spawns++
	b.advance(true)
	return RigHandle{RigID: rigID, SkeletonID: skeletonID, Generation: generation}, nil
}

// Rig reports one tracked ragdoll, including a ragdoll that is waiting for
// eviction.
func (b *RagdollJointBoard) Rig(rigID string) (RagdollView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, ok := b.rigs[rigID]
	if !ok {
		return RagdollView{}, false, nil
	}
	return b.viewOf(rig), true, nil
}

// Rigs reports every tracked ragdoll in ascending identifier order, ragdolls
// waiting for eviction included.
func (b *RagdollJointBoard) Rigs() ([]RagdollView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.rigs))
	for id := range b.rigs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	result := make([]RagdollView, 0, len(ids))
	for _, id := range ids {
		result = append(result, b.viewOf(b.rigs[id]))
	}
	return result, nil
}

// Bones reports every bone of one tracked ragdoll in ascending order.
func (b *RagdollJointBoard) Bones(rigID string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireRig(rigID)
	if err != nil {
		return nil, err
	}
	sk := b.skeletonFor(rig)
	if sk == nil {
		return nil, ErrSkeletonUnknown
	}
	result := make([]string, len(sk.bones))
	copy(result, sk.bones)
	return result, nil
}

// BindJoint binds the child bone under the parent bone with the given limit.
// The handle must be the current handle of the ragdoll, the ragdoll must be
// awake, both bones must belong to its skeleton, the bones must differ, the
// child must not already carry a joint, the binding must not close a cycle and
// the limit must satisfy Min at most Max inside the closed range of minus one
// hundred eighty to one hundred eighty degrees. An accepted binding advances
// the revision and the generation. The first binding of a child in one bone
// generation has epoch one; epochs are monotonic across detach and rebind so a
// retired joint handle can never identify a newly bound joint. A parent may
// carry at most one direct child, and a second direct child is rejected as a
// joint-limit error.
func (b *RagdollJointBoard) BindJoint(rigID string, handle RigHandle, parent, child string, limit JointLimit) (JointHandle, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireHandle(rigID, handle)
	if err != nil {
		return JointHandle{}, b.reject(err)
	}
	if rig.view.State != RagdollAwake {
		return JointHandle{}, b.reject(ErrRigState)
	}
	sk := b.skeletonFor(rig)
	if sk == nil {
		return JointHandle{}, b.reject(ErrSkeletonUnknown)
	}
	if parent == child {
		return JointHandle{}, b.reject(ErrInvalidArgument)
	}
	parentIndex, okParent := sk.boneIndex[parent]
	childIndex, okChild := sk.boneIndex[child]
	if !okParent || !okChild {
		return JointHandle{}, b.reject(ErrBoneUnknown)
	}
	if !validLimit(limit) {
		return JointHandle{}, b.reject(ErrInvalidArgument)
	}
	if rig.slots[childIndex].parent != 0 {
		return JointHandle{}, b.reject(ErrJointExists)
	}
	if rig.firstChild[parentIndex] != 0 {
		return JointHandle{}, b.reject(ErrJointLimit)
	}
	if rig.jointCount >= b.cfg.MaxJoints {
		return JointHandle{}, b.reject(ErrJointLimit)
	}
	if !rig.components.union(parentIndex, childIndex) {
		return JointHandle{}, b.reject(ErrJointCycle)
	}
	epoch := rig.epochHigh[childIndex] + 1
	rig.epochHigh[childIndex] = epoch
	rig.slots[childIndex] = ragdollJointState{
		parent: parentIndex + 1,
		min:    int16(limit.Min),
		max:    int16(limit.Max),
		epoch:  epoch,
	}
	rig.firstChild[parentIndex] = childIndex + 1
	rig.jointCount++
	b.advance(true)
	return JointHandle{RigID: rigID, Parent: parent, Child: child, Generation: rig.view.Generation, Epoch: epoch}, nil
}

// Rebind replaces the limit of one bound joint. The ragdoll handle and the
// joint handle must both be current, the ragdoll must be awake and the limit
// must be valid. An accepted rebind advances the epoch of the joint and the
// revision, and returns the new handle; the previous joint handle stops
// working.
func (b *RagdollJointBoard) Rebind(rigID string, handle RigHandle, joint JointHandle, limit JointLimit) (JointHandle, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireHandle(rigID, handle)
	if err != nil {
		return JointHandle{}, b.reject(err)
	}
	childIndex, slot, _, err := b.requireJoint(rig, joint)
	if err != nil {
		return JointHandle{}, b.reject(err)
	}
	if rig.view.State != RagdollAwake {
		return JointHandle{}, b.reject(ErrRigState)
	}
	if !validLimit(limit) {
		return JointHandle{}, b.reject(ErrInvalidArgument)
	}
	slot.min = int16(limit.Min)
	slot.max = int16(limit.Max)
	slot.epoch++
	rig.epochHigh[childIndex] = slot.epoch
	b.stats.Rebinds++
	b.advance(true)
	return JointHandle{
		RigID:      rigID,
		Parent:     joint.Parent,
		Child:      joint.Child,
		Generation: rig.view.Generation,
		Epoch:      slot.epoch,
	}, nil
}

// Detach removes one bound joint together with the subtree bound below its
// child bone. Both handles must be current and the ragdoll must be awake.
// Detaching an already detached joint is rejected. An accepted detach
// advances the revision and the generation.
func (b *RagdollJointBoard) Detach(rigID string, handle RigHandle, joint JointHandle) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireHandle(rigID, handle)
	if err != nil {
		return b.reject(err)
	}
	childIndex, _, _, err := b.requireJoint(rig, joint)
	if err != nil {
		return b.reject(err)
	}
	if rig.view.State != RagdollAwake {
		return b.reject(ErrRigState)
	}

	boneCount := len(rig.slots)
	firstChild := make([]int32, boneCount)
	nextSibling := make([]int32, boneCount)
	for index := range firstChild {
		firstChild[index] = -1
		nextSibling[index] = -1
	}
	for child, slot := range rig.slots {
		if slot.parent == 0 {
			continue
		}
		parent := slot.parent - 1
		nextSibling[child] = firstChild[parent]
		firstChild[parent] = int32(child)
	}

	stack := make([]int32, 1, boneCount)
	stack[0] = childIndex
	removed := 0
	for len(stack) > 0 {
		index := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if slot := rig.slots[index]; slot.parent != 0 {
			parent := slot.parent - 1
			if rig.firstChild[parent] == index+1 {
				rig.firstChild[parent] = 0
			}
		}
		rig.slots[index] = ragdollJointState{}
		rig.firstChild[index] = 0
		removed++
		for child := firstChild[index]; child >= 0; child = nextSibling[child] {
			stack = append(stack, child)
		}
	}
	rig.jointCount -= removed
	rig.components.rebuild(rig.slots)
	b.advance(true)
	return nil
}

// Joint reports one bound joint. A handle that was superseded, a handle from
// an older generation and a bone pair that was never bound all report no
// joint.
func (b *RagdollJointBoard) Joint(rigID string, joint JointHandle) (JointView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, ok := b.rigs[rigID]
	if !ok {
		return JointView{}, false, ErrRigUnknown
	}
	if joint.RigID != rigID || joint.Generation != rig.view.Generation {
		return JointView{}, false, nil
	}
	sk := b.skeletonFor(rig)
	if sk == nil {
		return JointView{}, false, nil
	}
	child, ok := sk.boneIndex[joint.Child]
	if !ok {
		return JointView{}, false, nil
	}
	slot := rig.slots[child]
	if slot.parent == 0 || slot.epoch != joint.Epoch {
		return JointView{}, false, nil
	}
	parentIndex := slot.parent - 1
	if parentIndex < 0 || int(parentIndex) >= len(sk.bones) || sk.bones[parentIndex] != joint.Parent {
		return JointView{}, false, nil
	}
	return JointView{
		RigID:      rigID,
		Parent:     joint.Parent,
		Child:      joint.Child,
		Min:        int(slot.min),
		Max:        int(slot.max),
		Generation: rig.view.Generation,
		Epoch:      slot.epoch,
	}, true, nil
}

// Joints reports every bound joint of one ragdoll in ascending child bone
// order.
func (b *RagdollJointBoard) Joints(rigID string) ([]JointView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireRig(rigID)
	if err != nil {
		return nil, err
	}
	sk := b.skeletonFor(rig)
	if sk == nil {
		return nil, ErrSkeletonUnknown
	}
	result := make([]JointView, 0, rig.jointCount)
	for child, slot := range rig.slots {
		if slot.parent == 0 {
			continue
		}
		parentIndex := slot.parent - 1
		result = append(result, JointView{
			RigID:      rigID,
			Parent:     sk.bones[parentIndex],
			Child:      sk.bones[child],
			Min:        int(slot.min),
			Max:        int(slot.max),
			Generation: rig.view.Generation,
			Epoch:      slot.epoch,
		})
	}
	return result, nil
}

// Children reports, in ascending bone order, the bones bound directly below
// one bone of one ragdoll.
func (b *RagdollJointBoard) Children(rigID, boneID string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireRig(rigID)
	if err != nil {
		return nil, err
	}
	sk := b.skeletonFor(rig)
	if sk == nil {
		return nil, ErrSkeletonUnknown
	}
	parentIndex, ok := sk.boneIndex[boneID]
	if !ok {
		return nil, ErrBoneUnknown
	}
	result := make([]string, 0)
	for child, slot := range rig.slots {
		if slot.parent != 0 && slot.parent-1 == parentIndex {
			result = append(result, sk.bones[child])
		}
	}
	return result, nil
}

// Sleep puts one awake ragdoll to sleep. The handle must be current. Sleeping
// an already sleeping ragdoll is rejected. An accepted sleep advances the
// revision.
func (b *RagdollJointBoard) Sleep(rigID string, handle RigHandle) (RagdollView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireHandle(rigID, handle)
	if err != nil {
		return RagdollView{}, b.reject(err)
	}
	if rig.view.State != RagdollAwake {
		return RagdollView{}, b.reject(ErrRigState)
	}
	rig.view.State = RagdollAsleep
	b.stats.Sleeps++
	b.advance(false)
	return b.viewOf(rig), nil
}

// Wake wakes one sleeping ragdoll. The handle must be current. Waking an awake
// ragdoll is rejected. An accepted wake advances the revision.
func (b *RagdollJointBoard) Wake(rigID string, handle RigHandle) (RagdollView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireHandle(rigID, handle)
	if err != nil {
		return RagdollView{}, b.reject(err)
	}
	if rig.view.State != RagdollAsleep {
		return RagdollView{}, b.reject(ErrRigState)
	}
	rig.view.State = RagdollAwake
	b.stats.Wakes++
	b.advance(false)
	return b.viewOf(rig), nil
}

// Respawn replaces the skeleton of one ragdoll and moves it to the next
// generation. The skeleton must be registered, every joint of the previous
// generation is dropped and the sleep state is preserved. The returned handle
// is the only one that works afterwards; handles and joint handles of earlier
// generations no longer drive the ragdoll. An accepted respawn advances the
// revision and the generation.
func (b *RagdollJointBoard) Respawn(rigID, skeletonID string) (RigHandle, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireRig(rigID)
	if err != nil {
		return RigHandle{}, b.reject(err)
	}
	if rig.view.State == RagdollDespawning {
		return RigHandle{}, b.reject(ErrRigState)
	}
	sk, ok := b.skeletons[skeletonID]
	if !ok {
		return RigHandle{}, b.reject(ErrSkeletonUnknown)
	}
	rig.view.SkeletonID = skeletonID
	rig.view.Generation++
	if rig.view.Generation > b.generationFloor[rigID] {
		b.generationFloor[rigID] = rig.view.Generation
	}
	rig.slots = make([]ragdollJointState, len(sk.bones))
	rig.firstChild = make([]int32, len(sk.bones))
	rig.epochHigh = make([]uint64, len(sk.bones))
	rig.components = newComponentState(len(sk.bones))
	rig.jointCount = 0
	b.stats.Respawns++
	b.advance(true)
	return RigHandle{RigID: rigID, SkeletonID: skeletonID, Generation: rig.view.Generation}, nil
}

// Despawn retires one ragdoll and drops its joints. The ragdoll stays visible
// as despawning until an eviction pass removes it. An accepted despawn
// advances the revision and the generation.
func (b *RagdollJointBoard) Despawn(rigID string) (RagdollView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rig, err := b.requireRig(rigID)
	if err != nil {
		return RagdollView{}, b.reject(err)
	}
	if rig.view.State == RagdollDespawning {
		return RagdollView{}, b.reject(ErrRigState)
	}
	b.clearRigJoints(rig)
	rig.view.State = RagdollDespawning
	b.appendEvict(rigID)
	b.advance(true)
	return b.viewOf(rig), nil
}

// Evict removes at most EvictBudget despawning ragdolls, oldest first, and
// releases their records. A pass that removes anything advances the
// generation; a pass that removes nothing changes nothing.
func (b *RagdollJointBoard) Evict() (EvictReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	budget := b.cfg.EvictBudget
	examined := 0
	evicted := 0
	for examined < budget && b.evictHead != nil {
		rigID := b.popEvict()
		examined++
		rig, ok := b.rigs[rigID]
		if !ok || rig.view.State != RagdollDespawning {
			continue
		}
		delete(b.rigs, rigID)
		b.stats.Evicted++
		evicted++
		b.revision++
		b.generation++
	}
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return EvictReport{
		Examined:   examined,
		Evicted:    evicted,
		Remaining:  b.evictCount,
		BudgetLeft: budget - examined,
		Generation: b.generation,
	}, nil
}

func detectCycle(slots []ragdollJointState) bool {
	const (
		unseen uint8 = iota
		visiting
		done
	)
	state := make([]uint8, len(slots))
	path := make([]int32, 0, len(slots))
	for start := range slots {
		if slots[start].parent == 0 || state[start] == done {
			continue
		}
		path = path[:0]
		index := int32(start)
		for index >= 0 {
			if state[index] == visiting {
				return true
			}
			if state[index] == done {
				break
			}
			state[index] = visiting
			path = append(path, index)
			if slots[index].parent == 0 {
				index = -1
			} else {
				index = slots[index].parent - 1
			}
		}
		for _, node := range path {
			state[node] = done
		}
	}
	return false
}

func (b *RagdollJointBoard) validateLocked() error {
	if b.generation == 0 || !validConfig(b.cfg) {
		return ErrInvariant
	}
	for id, sk := range b.skeletons {
		if id == "" || sk == nil || sk.id != id || len(sk.bones) == 0 || len(sk.boneIndex) != len(sk.bones) {
			return ErrInvariant
		}
		for index, bone := range sk.bones {
			if bone == "" || sk.boneIndex[bone] != int32(index) {
				return ErrInvariant
			}
			if index > 0 && sk.bones[index-1] >= bone {
				return ErrInvariant
			}
		}
	}
	despawning := 0
	for id, rig := range b.rigs {
		if id == "" || rig == nil || rig.view.RigID != id || rig.view.SkeletonID == "" || rig.view.Generation == 0 {
			return ErrInvariant
		}
		if b.generationFloor[id] < rig.view.Generation {
			return ErrInvariant
		}
		switch rig.view.State {
		case RagdollAwake, RagdollAsleep, RagdollDespawning:
		default:
			return ErrInvariant
		}
		if rig.view.State == RagdollDespawning {
			despawning++
		}
		sk := b.skeletons[rig.view.SkeletonID]
		if sk == nil || len(rig.slots) != len(sk.bones) || len(rig.firstChild) != len(sk.bones) || len(rig.epochHigh) != len(sk.bones) {
			return ErrInvariant
		}
		active := 0
		childCount := make([]int, len(sk.bones))
		for child, slot := range rig.slots {
			if slot.parent == 0 {
				continue
			}
			parent := slot.parent - 1
			if parent < 0 || int(parent) >= len(sk.bones) || int(parent) == child {
				return ErrInvariant
			}
			if !validLimit(JointLimit{Min: int(slot.min), Max: int(slot.max)}) || slot.epoch == 0 {
				return ErrInvariant
			}
			if rig.epochHigh[child] < slot.epoch {
				return ErrInvariant
			}
			if rig.firstChild[parent] != int32(child+1) {
				return ErrInvariant
			}
			childCount[parent]++
			active++
		}
		for parent, count := range childCount {
			if count > 1 || (count == 1 && rig.firstChild[parent] == 0) || (count == 0 && rig.firstChild[parent] != 0) {
				return ErrInvariant
			}
		}
		if active != rig.jointCount || detectCycle(rig.slots) {
			return ErrInvariant
		}
	}
	if b.evictCount != despawning {
		return ErrInvariant
	}
	seen := make(map[string]struct{}, b.evictCount)
	queueCount := 0
	for node := b.evictHead; node != nil; node = node.next {
		if node.id == "" {
			return ErrInvariant
		}
		if _, ok := seen[node.id]; ok {
			return ErrInvariant
		}
		seen[node.id] = struct{}{}
		rig := b.rigs[node.id]
		if rig == nil || rig.view.State != RagdollDespawning {
			return ErrInvariant
		}
		queueCount++
	}
	if queueCount != b.evictCount {
		return ErrInvariant
	}
	if b.evictTail != nil && b.evictTail.next != nil {
		return ErrInvariant
	}
	if b.stats.Revision != b.revision || b.stats.Generation != b.generation {
		return ErrInvariant
	}
	return nil
}

// Validate checks that every joint chain, limit, bone table, eviction queue
// and counter agrees with the registered skeletons and tracked ragdolls.
func (b *RagdollJointBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.validateLocked(); err != nil {
		return ErrInvariant
	}
	return nil
}

type snapshotJoint struct {
	Parent     string `json:"parent"`
	Child      string `json:"child"`
	Min        int    `json:"min"`
	Max        int    `json:"max"`
	Generation uint64 `json:"generation"`
	Epoch      uint64 `json:"epoch"`
}

type snapshotEpoch struct {
	Child string `json:"child"`
	High  uint64 `json:"high"`
}

type snapshotRig struct {
	ID         string          `json:"id"`
	SkeletonID string          `json:"skeleton_id"`
	Generation uint64          `json:"generation"`
	State      string          `json:"state"`
	Joints     []snapshotJoint `json:"joints,omitempty"`
	Epochs     []snapshotEpoch `json:"epochs,omitempty"`
}

type snapshotSkeleton struct {
	ID    string   `json:"id"`
	Bones []string `json:"bones"`
}

type snapshotEnvelope struct {
	Magic      string             `json:"magic"`
	Version    int                `json:"version"`
	Config     RagdollConfig      `json:"config"`
	Generation uint64             `json:"generation"`
	Revision   uint64             `json:"revision"`
	Sequence   uint64             `json:"sequence"`
	Floors     map[string]uint64  `json:"floors,omitempty"`
	Stats      RagdollStats       `json:"stats"`
	Skeletons  []snapshotSkeleton `json:"skeletons"`
	Rigs       []snapshotRig      `json:"rigs"`
	Evicting   []string           `json:"evicting,omitempty"`
}

func (b *RagdollJointBoard) snapshotLocked() snapshotEnvelope {
	envelope := snapshotEnvelope{
		Magic:      ragdollSnapshotMagic,
		Version:    ragdollSnapshotVersion,
		Config:     b.cfg,
		Generation: b.generation,
		Revision:   b.revision,
		Sequence:   b.sequence,
		Stats:      b.statsLocked(),
		Floors:     make(map[string]uint64, len(b.generationFloor)),
	}
	for id, floor := range b.generationFloor {
		if floor > 0 {
			envelope.Floors[id] = floor
		}
	}
	skeletonIDs := make([]string, 0, len(b.skeletons))
	for id := range b.skeletons {
		skeletonIDs = append(skeletonIDs, id)
	}
	sort.Strings(skeletonIDs)
	for _, id := range skeletonIDs {
		sk := b.skeletons[id]
		bones := make([]string, len(sk.bones))
		copy(bones, sk.bones)
		envelope.Skeletons = append(envelope.Skeletons, snapshotSkeleton{ID: id, Bones: bones})
	}
	rigIDs := make([]string, 0, len(b.rigs))
	for id := range b.rigs {
		rigIDs = append(rigIDs, id)
	}
	sort.Strings(rigIDs)
	for _, id := range rigIDs {
		rig := b.rigs[id]
		sk := b.skeletonFor(rig)
		snapRig := snapshotRig{
			ID:         id,
			SkeletonID: rig.view.SkeletonID,
			Generation: rig.view.Generation,
			State:      rig.view.State,
		}
		for child, slot := range rig.slots {
			if slot.parent == 0 {
				continue
			}
			parent := sk.bones[slot.parent-1]
			snapRig.Joints = append(snapRig.Joints, snapshotJoint{
				Parent:     parent,
				Child:      sk.bones[child],
				Min:        int(slot.min),
				Max:        int(slot.max),
				Generation: rig.view.Generation,
				Epoch:      slot.epoch,
			})
			if rig.epochHigh[child] > 0 {
				snapRig.Epochs = append(snapRig.Epochs, snapshotEpoch{Child: sk.bones[child], High: rig.epochHigh[child]})
			}
		}
		for child, high := range rig.epochHigh {
			if high == 0 || rig.slots[child].parent != 0 {
				continue
			}
			snapRig.Epochs = append(snapRig.Epochs, snapshotEpoch{Child: sk.bones[child], High: high})
		}
		envelope.Rigs = append(envelope.Rigs, snapRig)
	}
	for node := b.evictHead; node != nil; node = node.next {
		envelope.Evicting = append(envelope.Evicting, node.id)
	}
	return envelope
}

// Snapshot exports the board as opaque bytes.
func (b *RagdollJointBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return json.Marshal(b.snapshotLocked())
}

func decodeSnapshot(data []byte) (*snapshotEnvelope, map[string]*ragdollSkeletonState, error) {
	if len(data) == 0 {
		return nil, nil, ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, nil, ErrBadSnapshot
	}
	if envelope.Magic != ragdollSnapshotMagic || envelope.Version != ragdollSnapshotVersion || envelope.Generation == 0 || !validConfig(envelope.Config) {
		return nil, nil, ErrBadSnapshot
	}
	skeletons := make(map[string]*ragdollSkeletonState, len(envelope.Skeletons))
	for _, snapSkeleton := range envelope.Skeletons {
		if _, exists := skeletons[snapSkeleton.ID]; exists {
			return nil, nil, ErrBadSnapshot
		}
		state, err := makeSkeletonState(snapSkeleton.ID, snapSkeleton.Bones)
		if err != nil {
			return nil, nil, ErrBadSnapshot
		}
		skeletons[snapSkeleton.ID] = state
	}
	rigIDs := make(map[string]struct{}, len(envelope.Rigs))
	for _, snapRig := range envelope.Rigs {
		if snapRig.ID == "" || snapRig.Generation == 0 {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := rigIDs[snapRig.ID]; exists {
			return nil, nil, ErrBadSnapshot
		}
		rigIDs[snapRig.ID] = struct{}{}
		if _, exists := skeletons[snapRig.SkeletonID]; !exists {
			return nil, nil, ErrBadSnapshot
		}
		switch snapRig.State {
		case RagdollAwake, RagdollAsleep, RagdollDespawning:
		default:
			return nil, nil, ErrBadSnapshot
		}
		for _, joint := range snapRig.Joints {
			if joint.Generation > snapRig.Generation {
				return nil, nil, ErrBadSnapshot
			}
		}
	}
	return &envelope, skeletons, nil
}

func buildRestoredRig(snapRig snapshotRig, sk *ragdollSkeletonState, generation uint64, applyJoints bool) (*ragdollRigState, error) {
	rig := newRigState(snapRig.ID, generation, snapRig.SkeletonID, snapRig.State, len(sk.bones))
	if applyJoints {
		high := make(map[string]uint64, len(snapRig.Epochs))
		for _, item := range snapRig.Epochs {
			child, ok := sk.boneIndex[item.Child]
			if !ok || item.High == 0 {
				return nil, ErrBadSnapshot
			}
			if prior := high[item.Child]; prior > item.High {
				return nil, ErrBadSnapshot
			}
			high[item.Child] = item.High
			rig.epochHigh[child] = item.High
		}
		for _, item := range snapRig.Joints {
			if item.Generation < generation {
				continue
			}
			if item.Generation > generation || item.Epoch == 0 || !validLimit(JointLimit{Min: item.Min, Max: item.Max}) {
				return nil, ErrBadSnapshot
			}
			if item.Parent == item.Child {
				return nil, ErrBadSnapshot
			}
			parent, okParent := sk.boneIndex[item.Parent]
			child, okChild := sk.boneIndex[item.Child]
			if !okParent || !okChild || rig.slots[child].parent != 0 {
				return nil, ErrBadSnapshot
			}
			rig.slots[child] = ragdollJointState{
				parent: parent + 1,
				min:    int16(item.Min),
				max:    int16(item.Max),
				epoch:  item.Epoch,
			}
			rig.firstChild[parent] = child + 1
			if rig.epochHigh[child] < item.Epoch {
				rig.epochHigh[child] = item.Epoch
			}
			rig.jointCount++
		}
		if snapRig.State == RagdollDespawning && rig.jointCount != 0 {
			return nil, ErrBadSnapshot
		}
	}
	if detectCycle(rig.slots) {
		return nil, ErrBadSnapshot
	}
	rig.components.rebuild(rig.slots)
	return rig, nil
}

func skeletonBonesEqual(left, right *ragdollSkeletonState) bool {
	if left == nil || right == nil || len(left.bones) != len(right.bones) {
		return false
	}
	for index := range left.bones {
		if left.bones[index] != right.bones[index] {
			return false
		}
	}
	return true
}

func maxUint64(left, right uint64) uint64 {
	if left > right {
		return left
	}
	return right
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

func mergeStats(current, saved RagdollStats) RagdollStats {
	result := saved
	result.Spawns = maxInt64(current.Spawns, saved.Spawns)
	result.Respawns = maxInt64(current.Respawns, saved.Respawns)
	result.Rebinds = maxInt64(current.Rebinds, saved.Rebinds)
	result.Sleeps = maxInt64(current.Sleeps, saved.Sleeps)
	result.Wakes = maxInt64(current.Wakes, saved.Wakes)
	result.Evicted = maxInt64(current.Evicted, saved.Evicted)
	result.Rejected = maxInt64(current.Rejected, saved.Rejected)
	return result
}

// Restore replaces the whole board state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// generation never moves backwards, and joints recorded under an older
// generation than the one a ragdoll already reached are not restored.
func (b *RagdollJointBoard) Restore(data []byte) error {
	envelope, snapshotSkeletons, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	currentStats := b.statsLocked()
	generation := maxUint64(b.generation, envelope.Generation)
	revision := maxUint64(b.revision, envelope.Revision)
	sequence := maxUint64(b.sequence, envelope.Sequence)
	floors := make(map[string]uint64, len(b.generationFloor)+len(envelope.Floors))
	for id, floor := range b.generationFloor {
		floors[id] = floor
	}
	for id, floor := range envelope.Floors {
		if id != "" && floor > floors[id] {
			floors[id] = floor
		}
	}

	nextSkeletons := make(map[string]*ragdollSkeletonState, len(snapshotSkeletons))
	for id, sk := range snapshotSkeletons {
		nextSkeletons[id] = sk
	}
	nextRigs := make(map[string]*ragdollRigState, len(envelope.Rigs))
	for _, snapRig := range envelope.Rigs {
		current, exists := b.rigs[snapRig.ID]
		if exists && current.view.Generation > snapRig.Generation {
			sk, ok := nextSkeletons[current.view.SkeletonID]
			if !ok {
				old := b.skeletons[current.view.SkeletonID]
				if old == nil {
					return ErrBadSnapshot
				}
				sk, _ = makeSkeletonState(old.id, old.bones)
				nextSkeletons[old.id] = sk
			}
			if !skeletonBonesEqual(sk, b.skeletonFor(current)) || len(current.slots) != len(sk.bones) {
				return ErrBadSnapshot
			}
			nextRigs[snapRig.ID] = current
			if floors[snapRig.ID] < current.view.Generation {
				floors[snapRig.ID] = current.view.Generation
			}
			continue
		}
		effectiveGeneration := snapRig.Generation
		if floors[snapRig.ID] > effectiveGeneration {
			effectiveGeneration = floors[snapRig.ID]
		}
		if exists && current.view.Generation > effectiveGeneration {
			effectiveGeneration = current.view.Generation
		}
		sk := nextSkeletons[snapRig.SkeletonID]
		if sk == nil {
			return ErrBadSnapshot
		}
		applyJoints := effectiveGeneration == snapRig.Generation
		rig, buildErr := buildRestoredRig(snapRig, sk, effectiveGeneration, applyJoints)
		if buildErr != nil {
			return ErrBadSnapshot
		}
		nextRigs[snapRig.ID] = rig
		floors[snapRig.ID] = effectiveGeneration
	}

	evicting := make([]string, 0, len(envelope.Evicting))
	seen := make(map[string]struct{}, len(envelope.Evicting))
	for _, id := range envelope.Evicting {
		rig := nextRigs[id]
		if rig == nil || rig.view.State != RagdollDespawning {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		evicting = append(evicting, id)
	}
	extraIDs := make([]string, 0)
	for id, rig := range nextRigs {
		if rig.view.State != RagdollDespawning {
			continue
		}
		if _, ok := seen[id]; !ok {
			extraIDs = append(extraIDs, id)
		}
	}
	sort.Strings(extraIDs)
	evicting = append(evicting, extraIDs...)

	stats := mergeStats(currentStats, envelope.Stats)
	stats.Revision = revision
	stats.Generation = generation

	nextBoard := &RagdollJointBoard{
		cfg:             envelope.Config,
		generation:      generation,
		revision:        revision,
		sequence:        sequence,
		skeletons:       nextSkeletons,
		rigs:            nextRigs,
		generationFloor: floors,
		stats:           stats,
	}
	for _, id := range evicting {
		nextBoard.appendEvict(id)
	}
	if err := nextBoard.validateLocked(); err != nil {
		return ErrBadSnapshot
	}

	b.cfg = nextBoard.cfg
	b.generation = nextBoard.generation
	b.revision = nextBoard.revision
	b.sequence = nextBoard.sequence
	b.skeletons = nextBoard.skeletons
	b.rigs = nextBoard.rigs
	b.generationFloor = nextBoard.generationFloor
	b.evictHead = nextBoard.evictHead
	b.evictTail = nextBoard.evictTail
	b.evictCount = nextBoard.evictCount
	b.stats = nextBoard.stats
	return nil
}
