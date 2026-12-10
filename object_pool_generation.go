package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

const (
	maxEvictPerPass = 24
	snapshotMagic   = "gsb.pool-board.v1"
)

// Errors reported by the pool board.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrNoScene            = errors.New("no scene is loaded")
	ErrPoolUnknown        = errors.New("pool is not defined")
	ErrPoolExists         = errors.New("pool is already defined")
	ErrPoolLimit          = errors.New("pool capacity reached")
	ErrObjectUnknown      = errors.New("object is not in the pool")
	ErrObjectLimit        = errors.New("object capacity reached")
	ErrPoolExhausted      = errors.New("the pool has no object of the current generation")
	ErrNotLeased          = errors.New("object is not leased")
	ErrStaleGeneration    = errors.New("scene generation is out of date")
	ErrReservationUnknown = errors.New("reservation is not known")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// PoolConfig bounds one pool board. MaxPools and MaxObjects may become smaller
// than the current board after a configuration change; existing pools and
// objects are never dropped by a configuration or by a restore.
type PoolConfig struct {
	MaxPools    int // pools the board may hold
	MaxObjects  int // objects the board may hold across all pools
	EvictBudget int // quarantined objects one eviction pass may inspect
}

// SceneView reports the current scene.
type SceneView struct {
	SceneID    string
	Generation uint64
	Pools      int
	Objects    int // objects owned by the current scene generation
}

// PoolView reports one registered pool. Generation is the scene generation the
// pool was created in.
type PoolView struct {
	PoolID      string
	Capacity    int
	Idle        int
	Leased      int
	Reserved    int
	Quarantined int // objects owned by an older scene generation
	Generation  uint64
}

// ObjectView reports one pooled object.
type ObjectView struct {
	ObjectID   string
	PoolID     string
	SceneID    string
	Leased     bool
	Reserved   bool
	Generation uint64
	Revision   uint64
}

// LeaseView reports one accepted lease.
type LeaseView struct {
	ObjectID   string
	PoolID     string
	SceneID    string
	Generation uint64
	Revision   uint64
}

// Reservation identifies one prepared acquisition. It is an opaque handle: the
// object it holds is only visible as a lease after it is committed.
type Reservation struct {
	ReservationID string
	PoolID        string
	ObjectID      string
	SceneID       string
	Generation    uint64
	Revision      uint64
}

// SceneReport is the outcome of one cross-scene reclaim.
type SceneReport struct {
	SceneID     string
	Generation  uint64
	Reclaimed   []string // object identifiers, ascending
	Quarantined int      // objects still held by an older scene
	Revision    uint64
}

// EvictReport is the outcome of one bounded cross-scene eviction pass.
type EvictReport struct {
	Examined   int      // quarantined objects inspected in this pass
	Evicted    int      // objects reclaimed and relabelled
	EvictedIDs []string // reclaimed identifiers, ascending
	Remaining  int      // objects still quarantined
	BudgetLeft int      // objects the pass was allowed to inspect but did not
	Generation uint64
	Revision   uint64
}

// PoolStats counts the activity of one pool board.
type PoolStats struct {
	Pools       int
	Objects     int
	Idle        int
	Leased      int
	Reserved    int
	Quarantined int
	SceneLoads  int64
	Creates     int64
	Acquires    int64
	Releases    int64
	Uses        int64
	Commits     int64
	Reclaims    int64
	Evictions   int64
	Rejected    int64
	Generation  uint64
	Revision    uint64
}

// poolObject is one stored pooled object.
type poolObject struct {
	view          ObjectView
	reserved      bool
	reservationID string
	leaseSeq      uint64
	used          bool
}

// poolState is one registered pool plus its object table.
type poolState struct {
	view        PoolView
	objects     map[string]*poolObject
	idleUsed    []*poolObject
	idleFresh   []*poolObject
	quarantine  *quarantineNode
	evictCursor string
	seq         uint64
}

// poolReservation is one prepared acquisition.
type poolReservation struct {
	view         Reservation
	closed       bool
	autoReleased bool
}

// quarantineNode is the ordered set entry for an object owned by an older
// scene generation. The set is keyed by object identifier, so every traversal
// is deterministic and bounded by the requested budget rather than by the
// number of objects in the pool.
type quarantineNode struct {
	id       string
	object   *poolObject
	priority uint64
	left     *quarantineNode
	right    *quarantineNode
}

// PoolBoard arbitrates scenes, pools, pooled objects, per-generation leases,
// reservations, cross-scene quarantine and the eviction cursor shared by the
// acquire, release, reclaim and restore paths.
type PoolBoard struct {
	cfg PoolConfig

	mu           sync.Mutex
	generation   uint64
	revision     uint64
	sequence     uint64
	sceneID      string
	pools        map[string]*poolState
	objects      map[string]*poolObject
	reservations map[string]*poolReservation
	outstanding  map[uint64]int
	stats        PoolStats
}

// NewPoolBoard builds a usable, empty board with the given bounds. The board
// starts at generation 1, revision 0 and no current scene.
func NewPoolBoard(cfg PoolConfig) *PoolBoard {
	return &PoolBoard{
		cfg:          cfg,
		generation:   1,
		pools:        make(map[string]*poolState),
		objects:      make(map[string]*poolObject),
		reservations: make(map[string]*poolReservation),
		outstanding:  make(map[uint64]int),
		stats:        PoolStats{Generation: 1},
	}
}

func (b *PoolBoard) bumpRevision() {
	b.revision++
	b.stats.Revision = b.revision
}

func (b *PoolBoard) reject(err error) error {
	b.stats.Rejected++
	return err
}

func (b *PoolBoard) addOutstanding(generation uint64) {
	b.outstanding[generation]++
}

func (b *PoolBoard) removeOutstanding(generation uint64) {
	if b.outstanding[generation] <= 1 {
		delete(b.outstanding, generation)
		return
	}
	b.outstanding[generation]--
}

func (b *PoolBoard) nextID(prefix string) string {
	b.sequence++
	return fmt.Sprintf("%s-%020d", prefix, b.sequence)
}

func (b *PoolBoard) currentSceneView() SceneView {
	objects := len(b.objects) - b.stats.Quarantined
	if objects < 0 {
		objects = 0
	}
	return SceneView{
		SceneID:    b.sceneID,
		Generation: b.generation,
		Pools:      len(b.pools),
		Objects:    objects,
	}
}

func (b *PoolBoard) validateAcquire(poolID string, generation uint64) (*poolState, error) {
	if poolID == "" {
		return nil, ErrInvalidArgument
	}
	pool, ok := b.pools[poolID]
	if !ok {
		return nil, ErrPoolUnknown
	}
	if generation != b.generation {
		return nil, ErrStaleGeneration
	}
	return pool, nil
}

func (b *PoolBoard) popIdle(queue *[]*poolObject, requireUsed bool) *poolObject {
	for len(*queue) > 0 {
		last := len(*queue) - 1
		object := (*queue)[last]
		(*queue)[last] = nil
		*queue = (*queue)[:last]
		if object.view.Generation != b.generation || object.view.Leased || object.view.Reserved {
			continue
		}
		if requireUsed && !object.used {
			continue
		}
		return object
	}
	return nil
}

func (b *PoolBoard) acquisitionObject(pool *poolState) (*poolObject, bool, error) {
	if object := b.popIdle(&pool.idleUsed, true); object != nil {
		return object, false, nil
	}
	if len(pool.objects) < pool.view.Capacity && len(b.objects) < b.cfg.MaxObjects {
		return b.newObject(pool), true, nil
	}
	if object := b.popIdle(&pool.idleFresh, false); object != nil {
		return object, false, nil
	}
	if len(pool.objects) >= pool.view.Capacity {
		return nil, false, ErrPoolExhausted
	}
	return nil, false, ErrObjectLimit
}

func (b *PoolBoard) newObject(pool *poolState) *poolObject {
	id := b.nextID("object")
	object := &poolObject{
		view: ObjectView{
			ObjectID:   id,
			PoolID:     pool.view.PoolID,
			SceneID:    b.sceneID,
			Generation: b.generation,
			Revision:   b.revision,
		},
	}
	pool.objects[id] = object
	b.objects[id] = object
	b.stats.Objects = len(b.objects)
	b.stats.Creates++
	return object
}

// recalcCounters rebuilds every structural count from the object records. It
// is used when a scene transition or restore changes the meaning of the
// partitions as a whole. Cumulative activity counters are left untouched.
func (b *PoolBoard) recalcCounters() {
	b.stats.Pools = len(b.pools)
	b.stats.Objects = len(b.objects)
	b.stats.Idle = 0
	b.stats.Leased = 0
	b.stats.Reserved = 0
	b.stats.Quarantined = 0
	for _, pool := range b.pools {
		pool.view.Idle = 0
		pool.view.Leased = 0
		pool.view.Reserved = 0
		pool.view.Quarantined = 0
		pool.idleUsed = pool.idleUsed[:0]
		pool.idleFresh = pool.idleFresh[:0]
		pool.quarantine = nil
		for _, object := range pool.objects {
			switch {
			case object.view.Generation != b.generation:
				pool.view.Quarantined++
				pool.quarantine = quarantineInsert(pool.quarantine, &quarantineNode{
					id:       object.view.ObjectID,
					object:   object,
					priority: quarantinePriority(object.view.ObjectID),
				})
			case object.view.Leased:
				pool.view.Leased++
			case object.view.Reserved:
				pool.view.Reserved++
			default:
				pool.view.Idle++
				object.used = true
				pool.idleUsed = append(pool.idleUsed, object)
			}
		}
		b.stats.Idle += pool.view.Idle
		b.stats.Leased += pool.view.Leased
		b.stats.Reserved += pool.view.Reserved
		b.stats.Quarantined += pool.view.Quarantined
	}
	b.stats.Generation = b.generation
	b.stats.Revision = b.revision
}

func (b *PoolBoard) rebuildOutstanding() {
	b.outstanding = make(map[uint64]int)
	for _, object := range b.objects {
		if object.view.Leased {
			b.addOutstanding(object.view.Generation)
		}
	}
}

func quarantinePriority(id string) uint64 {
	const (
		offset = 1469598103934665603
		prime  = 1099511628211
	)
	hash := uint64(offset)
	for i := 0; i < len(id); i++ {
		hash ^= uint64(id[i])
		hash *= prime
	}
	return hash
}

func quarantineSplit(root *quarantineNode, id string) (*quarantineNode, *quarantineNode) {
	if root == nil {
		return nil, nil
	}
	if root.id < id {
		left, right := quarantineSplit(root.right, id)
		root.right = left
		return root, right
	}
	left, right := quarantineSplit(root.left, id)
	root.left = right
	return left, root
}

func quarantineInsert(root, node *quarantineNode) *quarantineNode {
	if root == nil {
		return node
	}
	if node.priority > root.priority {
		node.left, node.right = quarantineSplit(root, node.id)
		return node
	}
	if node.id < root.id {
		root.left = quarantineInsert(root.left, node)
	} else {
		root.right = quarantineInsert(root.right, node)
	}
	return root
}

func quarantineMerge(left, right *quarantineNode) *quarantineNode {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	if left.priority > right.priority {
		left.right = quarantineMerge(left.right, right)
		return left
	}
	right.left = quarantineMerge(left, right.left)
	return right
}

func quarantineDelete(root *quarantineNode, id string) *quarantineNode {
	if root == nil {
		return nil
	}
	if id < root.id {
		root.left = quarantineDelete(root.left, id)
		return root
	}
	if id > root.id {
		root.right = quarantineDelete(root.right, id)
		return root
	}
	return quarantineMerge(root.left, root.right)
}

func quarantineFirst(root *quarantineNode) *quarantineNode {
	for root != nil && root.left != nil {
		root = root.left
	}
	return root
}

func quarantineSuccessor(root *quarantineNode, id string) *quarantineNode {
	var successor *quarantineNode
	for root != nil {
		if root.id > id {
			successor = root
			root = root.left
		} else {
			root = root.right
		}
	}
	return successor
}

func quarantineWalk(root *quarantineNode, visit func(*quarantineNode)) {
	if root == nil {
		return
	}
	quarantineWalk(root.left, visit)
	visit(root)
	quarantineWalk(root.right, visit)
}

// Config returns the bounds the board was built with.
func (b *PoolBoard) Config() PoolConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation reports the current scene generation. It advances on every
// accepted scene load that changes the current scene. Configuration, pool and
// object changes leave it unchanged.
func (b *PoolBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current revision of the board.
func (b *PoolBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the board.
func (b *PoolBoard) Stats() PoolStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// Scene reports the current scene.
func (b *PoolBoard) Scene() (SceneView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sceneID == "" {
		return SceneView{}, false
	}
	return b.currentSceneView(), true
}

// SceneOf reports the scene one pooled object belongs to. The answer comes from
// the object record and never from the pool's current partition or the current
// scene.
func (b *PoolBoard) SceneOf(objectID string) (ObjectView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	object, ok := b.objects[objectID]
	if !ok {
		return ObjectView{}, false
	}
	return object.view, true
}

// Pool reports one registered pool.
func (b *PoolBoard) Pool(poolID string) (PoolView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pool, ok := b.pools[poolID]
	if !ok {
		return PoolView{}, false
	}
	return pool.view, true
}

// Pools reports every registered pool in ascending identifier order.
func (b *PoolBoard) Pools() []PoolView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.pools))
	for id := range b.pools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]PoolView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.pools[id].view)
	}
	return views
}

// Object reports one pooled object.
func (b *PoolBoard) Object(objectID string) (ObjectView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	object, ok := b.objects[objectID]
	if !ok {
		return ObjectView{}, false
	}
	return object.view, true
}

// Objects reports every object of one pool, in ascending identifier order and
// including objects owned by older scene generations.
func (b *PoolBoard) Objects(poolID string) []ObjectView {
	b.mu.Lock()
	defer b.mu.Unlock()
	pool, ok := b.pools[poolID]
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(pool.objects))
	for id := range pool.objects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]ObjectView, 0, len(ids))
	for _, id := range ids {
		views = append(views, pool.objects[id].view)
	}
	return views
}

// Quarantined reports, in ascending object order, every object owned by an
// older scene generation.
func (b *PoolBoard) Quarantined() []ObjectView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, b.stats.Quarantined)
	for _, pool := range b.pools {
		quarantineWalk(pool.quarantine, func(node *quarantineNode) {
			ids = append(ids, node.id)
		})
	}
	sort.Strings(ids)
	views := make([]ObjectView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.objects[id].view)
	}
	return views
}

// EvictPending reports how many objects are quarantined.
func (b *PoolBoard) EvictPending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats.Quarantined
}

// Configure replaces the bounds without touching the current scene, pools,
// objects or leases. Every bound must be positive; an invalid bound is rejected
// with ErrInvalidArgument. Existing records are preserved even when a new bound
// is smaller than the current board. A successful configuration advances the
// revision and leaves the scene generation unchanged.
func (b *PoolBoard) Configure(cfg PoolConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cfg.MaxPools <= 0 || cfg.MaxObjects <= 0 || cfg.EvictBudget <= 0 {
		return b.reject(ErrInvalidArgument)
	}
	b.cfg = cfg
	b.bumpRevision()
	return nil
}

// LoadScene makes one scene current. The identifier must not be empty; loading
// the scene that is already current changes nothing and leaves the generation
// alone. Loading a different scene advances the scene generation; every object
// of the previous scene stays where it is and becomes quarantined, and no new
// scene may lease it. An accepted load advances the revision.
func (b *PoolBoard) LoadScene(sceneID string) (SceneView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sceneID == "" {
		return SceneView{}, b.reject(ErrInvalidArgument)
	}
	if sceneID == b.sceneID {
		return b.currentSceneView(), nil
	}
	b.generation++
	b.sceneID = sceneID
	b.bumpRevision()
	b.stats.SceneLoads++
	b.recalcCounters()
	return b.currentSceneView(), nil
}

// CreatePool registers one pool with the given capacity. The identifier must
// not be empty and must be unused, the capacity must be positive, a scene must
// be loaded and the board must stay within MaxPools. The pool is created in the
// current scene generation and starts without objects. An accepted
// registration advances the revision.
func (b *PoolBoard) CreatePool(poolID string, capacity int) (PoolView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if poolID == "" || capacity <= 0 {
		return PoolView{}, b.reject(ErrInvalidArgument)
	}
	if b.sceneID == "" {
		return PoolView{}, b.reject(ErrNoScene)
	}
	if _, ok := b.pools[poolID]; ok {
		return PoolView{}, b.reject(ErrPoolExists)
	}
	if len(b.pools) >= b.cfg.MaxPools {
		return PoolView{}, b.reject(ErrPoolLimit)
	}
	pool := &poolState{
		view: PoolView{
			PoolID:     poolID,
			Capacity:   capacity,
			Generation: b.generation,
		},
		objects: make(map[string]*poolObject),
	}
	b.pools[poolID] = pool
	b.stats.Pools = len(b.pools)
	b.bumpRevision()
	return pool.view, nil
}

// RemovePool removes one pool together with every object it holds, leased
// objects included. The pool must exist. An accepted removal advances the
// revision.
func (b *PoolBoard) RemovePool(poolID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if poolID == "" {
		return b.reject(ErrInvalidArgument)
	}
	pool, ok := b.pools[poolID]
	if !ok {
		return b.reject(ErrPoolUnknown)
	}
	for _, object := range pool.objects {
		if object.view.Leased {
			b.removeOutstanding(object.view.Generation)
		}
		if object.view.Reserved {
			b.removeOutstanding(object.view.Generation)
			if object.reservationID != "" {
				delete(b.reservations, object.reservationID)
			}
		}
		delete(b.objects, object.view.ObjectID)
	}
	for reservationID, reservation := range b.reservations {
		if reservation.view.PoolID == poolID {
			delete(b.reservations, reservationID)
		}
	}
	delete(b.pools, poolID)
	b.bumpRevision()
	b.recalcCounters()
	return nil
}

// Acquire leases one object of the current scene generation from one pool. The
// caller must present the current generation, the pool must exist and the pool
// must either hold an idle object of the current generation or have room for a
// new object below its capacity and below MaxObjects. An idle object of the
// current generation is leased before a new object is created. A pool already
// at capacity reports ErrPoolExhausted even when the board is at MaxObjects;
// ErrObjectLimit is reported only when the pool has room and the board bound
// blocks the new object. The errors are ErrInvalidArgument, ErrPoolUnknown,
// ErrStaleGeneration, ErrPoolExhausted and ErrObjectLimit. An idle object of an
// older generation is never leased to the current scene. An accepted
// acquisition advances the revision.
func (b *PoolBoard) Acquire(poolID string, generation uint64) (LeaseView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pool, err := b.validateAcquire(poolID, generation)
	if err != nil {
		return LeaseView{}, b.reject(err)
	}
	object, created, err := b.acquisitionObject(pool)
	if err != nil {
		return LeaseView{}, b.reject(err)
	}
	if created {
		pool.view.Leased++
		b.stats.Leased++
	} else {
		pool.view.Idle--
		pool.view.Leased++
		b.stats.Idle--
		b.stats.Leased++
	}
	object.view.Leased = true
	object.view.Reserved = false
	object.reserved = false
	object.reservationID = ""
	object.used = false
	b.addOutstanding(object.view.Generation)
	b.stats.Acquires++
	b.bumpRevision()
	object.view.Revision = b.revision
	object.leaseSeq = b.revision
	return LeaseView{
		ObjectID:   object.view.ObjectID,
		PoolID:     object.view.PoolID,
		SceneID:    object.view.SceneID,
		Generation: object.view.Generation,
		Revision:   b.revision,
	}, nil
}

// Release returns one lease. The object must belong to the pool, must currently
// be leased and the caller must present the generation the lease was taken
// under; that generation may belong to an older scene, which is how a lease is
// returned after a scene change. An accepted release advances the revision; the
// object becomes idle but stays quarantined until it is reclaimed.
func (b *PoolBoard) Release(poolID, objectID string, generation uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if poolID == "" || objectID == "" {
		return b.reject(ErrInvalidArgument)
	}
	pool, ok := b.pools[poolID]
	if !ok {
		return b.reject(ErrPoolUnknown)
	}
	object, ok := b.objects[objectID]
	if !ok || object.view.PoolID != poolID {
		return b.reject(ErrObjectUnknown)
	}
	if generation != object.view.Generation {
		return b.reject(ErrStaleGeneration)
	}
	if !object.view.Leased {
		return b.reject(ErrNotLeased)
	}
	object.view.Leased = false
	object.view.Reserved = false
	object.reserved = false
	object.reservationID = ""
	b.removeOutstanding(object.view.Generation)
	if object.view.Generation == b.generation {
		pool.view.Leased--
		pool.view.Idle++
		b.stats.Leased--
		b.stats.Idle++
		if object.used {
			pool.idleUsed = append(pool.idleUsed, object)
		} else {
			pool.idleFresh = append(pool.idleFresh, object)
		}
	}
	b.stats.Releases++
	b.bumpRevision()
	object.view.Revision = b.revision
	return nil
}

// Use validates that one object may be used in the current scene. The object
// must exist, must be leased and must belong to the current scene generation;
// the caller must present the current generation. An old-generation object is
// rejected with ErrStaleGeneration even when it is leased. Use does not change
// the revision.
func (b *PoolBoard) Use(objectID string, generation uint64) (ObjectView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if objectID == "" {
		return ObjectView{}, b.reject(ErrInvalidArgument)
	}
	object, ok := b.objects[objectID]
	if !ok {
		return ObjectView{}, b.reject(ErrObjectUnknown)
	}
	if generation != b.generation {
		return ObjectView{}, b.reject(ErrStaleGeneration)
	}
	if !object.view.Leased {
		return ObjectView{}, b.reject(ErrNotLeased)
	}
	if object.view.Generation != b.generation {
		return ObjectView{}, b.reject(ErrStaleGeneration)
	}
	object.used = true
	b.stats.Uses++
	return object.view, nil
}

// Reserve prepares one acquisition without leasing the object yet. It applies
// the same checks and the same idle-first preference as Acquire, marks the
// chosen object reserved and returns a handle bound to the current generation
// and revision. Reservations do not survive a snapshot.
func (b *PoolBoard) Reserve(poolID string, generation uint64) (Reservation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pool, err := b.validateAcquire(poolID, generation)
	if err != nil {
		return Reservation{}, b.reject(err)
	}
	object, created, err := b.acquisitionObject(pool)
	if err != nil {
		return Reservation{}, b.reject(err)
	}
	if created {
		pool.view.Reserved++
		b.stats.Reserved++
	} else {
		pool.view.Idle--
		pool.view.Reserved++
		b.stats.Idle--
		b.stats.Reserved++
	}
	reservationID := b.nextID("reservation")
	object.view.Leased = false
	object.view.Reserved = true
	object.reserved = true
	object.reservationID = reservationID
	object.used = false
	b.addOutstanding(object.view.Generation)
	b.bumpRevision()
	object.view.Revision = b.revision
	reservation := Reservation{
		ReservationID: reservationID,
		PoolID:        object.view.PoolID,
		ObjectID:      object.view.ObjectID,
		SceneID:       object.view.SceneID,
		Generation:    object.view.Generation,
		Revision:      b.revision,
	}
	b.reservations[reservationID] = &poolReservation{view: reservation}
	return reservation, nil
}

// CommitAcquire turns one prepared reservation into a lease atomically. The
// reservation must be known, must not have been closed, its generation must
// still be the current scene generation and the object must still be reserved.
// A reservation prepared before a scene change is rejected with
// ErrStaleGeneration, releases its object and becomes a closed tombstone so a
// following abort is a harmless no-op. An accepted commit advances the revision
// and consumes the reservation.
func (b *PoolBoard) CommitAcquire(res Reservation) (LeaseView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	stored, ok := b.reservations[res.ReservationID]
	if !ok || stored.closed {
		return LeaseView{}, b.reject(ErrReservationUnknown)
	}
	if stored.view != res {
		return LeaseView{}, b.reject(ErrReservationUnknown)
	}
	if stored.view.Generation != b.generation {
		if object, ok := b.objects[stored.view.ObjectID]; ok && object.reserved && object.reservationID == stored.view.ReservationID {
			object.view.Reserved = false
			object.reserved = false
			object.reservationID = ""
			b.removeOutstanding(object.view.Generation)
		}
		stored.closed = true
		stored.autoReleased = true
		b.bumpRevision()
		return LeaseView{}, b.reject(ErrStaleGeneration)
	}
	object, ok := b.objects[stored.view.ObjectID]
	if !ok || object.view.PoolID != stored.view.PoolID || !object.reserved || object.reservationID != stored.view.ReservationID {
		return LeaseView{}, b.reject(ErrReservationUnknown)
	}
	if object.view.Generation != b.generation {
		return LeaseView{}, b.reject(ErrStaleGeneration)
	}
	pool, ok := b.pools[stored.view.PoolID]
	if !ok {
		return LeaseView{}, b.reject(ErrReservationUnknown)
	}
	object.view.Reserved = false
	object.view.Leased = true
	object.reserved = false
	object.reservationID = ""
	stored.closed = true
	delete(b.reservations, stored.view.ReservationID)
	pool.view.Reserved--
	pool.view.Leased++
	b.stats.Reserved--
	b.stats.Leased++
	b.stats.Commits++
	b.stats.Acquires++
	b.bumpRevision()
	object.view.Revision = b.revision
	object.leaseSeq = b.revision
	return LeaseView{
		ObjectID:   object.view.ObjectID,
		PoolID:     object.view.PoolID,
		SceneID:    object.view.SceneID,
		Generation: object.view.Generation,
		Revision:   b.revision,
	}, nil
}

// AbortReservation drops one prepared reservation and returns its object to the
// idle state. An unknown or already committed reservation is rejected with
// ErrReservationUnknown; aborting a reservation closed by a stale commit is a
// no-op.
func (b *PoolBoard) AbortReservation(res Reservation) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	stored, ok := b.reservations[res.ReservationID]
	if !ok || stored.view != res {
		return b.reject(ErrReservationUnknown)
	}
	if stored.closed {
		if stored.autoReleased {
			delete(b.reservations, stored.view.ReservationID)
			return nil
		}
		return b.reject(ErrReservationUnknown)
	}
	stored.closed = true
	delete(b.reservations, stored.view.ReservationID)
	object, ok := b.objects[stored.view.ObjectID]
	if !ok || !object.reserved || object.reservationID != stored.view.ReservationID {
		return b.reject(ErrReservationUnknown)
	}
	object.view.Reserved = false
	object.reserved = false
	object.reservationID = ""
	b.removeOutstanding(object.view.Generation)
	if object.view.Generation == b.generation {
		pool := b.pools[object.view.PoolID]
		pool.view.Reserved--
		pool.view.Idle++
		b.stats.Reserved--
		b.stats.Idle++
		object.used = true
		pool.idleUsed = append(pool.idleUsed, object)
	}
	b.bumpRevision()
	object.view.Revision = b.revision
	return nil
}

// Free reclaims every quarantined object of one pool whose owning generation no
// longer has an outstanding lease or reservation, relabels it to the current
// scene generation and makes it idle. Generations that still hold an
// outstanding lease or reservation keep all their objects quarantined. It
// reports the reclaimed identifiers in ascending order and how many objects
// remain quarantined. An accepted reclaim advances the revision.
func (b *PoolBoard) Free(poolID string) (SceneReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if poolID == "" {
		return SceneReport{}, b.reject(ErrInvalidArgument)
	}
	pool, ok := b.pools[poolID]
	if !ok {
		return SceneReport{}, b.reject(ErrPoolUnknown)
	}
	nodes := make([]*quarantineNode, 0, pool.view.Quarantined)
	quarantineWalk(pool.quarantine, func(node *quarantineNode) {
		nodes = append(nodes, node)
	})
	reclaimed := make([]string, 0, len(nodes))
	reclaimedObjects := make([]*poolObject, 0, len(nodes))
	for _, node := range nodes {
		object := node.object
		if b.outstanding[object.view.Generation] != 0 {
			continue
		}
		pool.quarantine = quarantineDelete(pool.quarantine, node.id)
		pool.view.Quarantined--
		pool.view.Idle++
		b.stats.Quarantined--
		b.stats.Idle++
		object.view.SceneID = b.sceneID
		object.view.Generation = b.generation
		object.view.Leased = false
		object.view.Reserved = false
		object.reserved = false
		object.reservationID = ""
		object.used = true
		pool.idleUsed = append(pool.idleUsed, object)
		reclaimed = append(reclaimed, node.id)
		reclaimedObjects = append(reclaimedObjects, object)
	}
	if len(reclaimed) > 0 {
		b.stats.Reclaims += int64(len(reclaimed))
		b.bumpRevision()
		for _, object := range reclaimedObjects {
			object.view.Revision = b.revision
		}
	}
	report := SceneReport{
		SceneID:     b.sceneID,
		Generation:  b.generation,
		Reclaimed:   reclaimed,
		Quarantined: pool.view.Quarantined,
		Revision:    b.revision,
	}
	return report, nil
}

// Evict inspects at most EvictBudget quarantined objects of one pool,
// continuing where the previous pass stopped and wrapping at the end, and
// reclaims the ones whose owning generation has no outstanding lease or
// reservation. It reports how many objects it examined, how many it reclaimed,
// their identifiers in ascending order, how many remain quarantined and how
// much of the budget was left. A pass that reclaims anything advances the
// revision.
func (b *PoolBoard) Evict(poolID string) (EvictReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if poolID == "" {
		return EvictReport{}, b.reject(ErrInvalidArgument)
	}
	pool, ok := b.pools[poolID]
	if !ok {
		return EvictReport{}, b.reject(ErrPoolUnknown)
	}
	budget := b.cfg.EvictBudget
	if budget > maxEvictPerPass {
		budget = maxEvictPerPass
	}
	var start *quarantineNode
	if pool.evictCursor == "" {
		start = quarantineFirst(pool.quarantine)
	} else {
		start = quarantineSuccessor(pool.quarantine, pool.evictCursor)
	}
	if start == nil {
		start = quarantineFirst(pool.quarantine)
	}
	examined := make([]*quarantineNode, 0, budget)
	for node := start; node != nil && len(examined) < budget; {
		examined = append(examined, node)
		node = quarantineSuccessor(pool.quarantine, node.id)
	}
	evicted := make([]string, 0, len(examined))
	evictedObjects := make([]*poolObject, 0, len(examined))
	for _, node := range examined {
		pool.evictCursor = node.id
		object := node.object
		if b.outstanding[object.view.Generation] != 0 {
			continue
		}
		pool.quarantine = quarantineDelete(pool.quarantine, node.id)
		pool.view.Quarantined--
		pool.view.Idle++
		b.stats.Quarantined--
		b.stats.Idle++
		object.view.SceneID = b.sceneID
		object.view.Generation = b.generation
		object.view.Leased = false
		object.view.Reserved = false
		object.reserved = false
		object.reservationID = ""
		object.used = true
		pool.idleUsed = append(pool.idleUsed, object)
		evicted = append(evicted, node.id)
		evictedObjects = append(evictedObjects, object)
	}
	if len(evicted) > 0 {
		b.stats.Evictions++
		b.bumpRevision()
		for _, object := range evictedObjects {
			object.view.Revision = b.revision
		}
	}
	if pool.view.Quarantined == 0 {
		pool.evictCursor = ""
	}
	report := EvictReport{
		Examined:   len(examined),
		Evicted:    len(evicted),
		EvictedIDs: evicted,
		Remaining:  pool.view.Quarantined,
		BudgetLeft: budget - len(examined),
		Generation: b.generation,
		Revision:   b.revision,
	}
	return report, nil
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Checksum uint64          `json:"checksum"`
	Body     json.RawMessage `json:"body"`
}

type poolBoardSnapshot struct {
	Config     PoolConfig     `json:"config"`
	Generation uint64         `json:"generation"`
	Revision   uint64         `json:"revision"`
	Sequence   uint64         `json:"sequence"`
	SceneID    string         `json:"scene_id"`
	Stats      PoolStats      `json:"stats"`
	Pools      []poolSnapshot `json:"pools"`
}

type poolSnapshot struct {
	PoolID      string           `json:"pool_id"`
	Capacity    int              `json:"capacity"`
	Generation  uint64           `json:"generation"`
	EvictCursor string           `json:"evict_cursor"`
	Objects     []objectSnapshot `json:"objects"`
}

type objectSnapshot struct {
	ObjectID   string `json:"object_id"`
	PoolID     string `json:"pool_id"`
	SceneID    string `json:"scene_id"`
	Leased     bool   `json:"leased"`
	Reserved   bool   `json:"reserved"`
	Generation uint64 `json:"generation"`
	Revision   uint64 `json:"revision"`
	LeaseSeq   uint64 `json:"lease_seq"`
}

func snapshotChecksum(data []byte) uint64 {
	const (
		offset = 1469598103934665603
		prime  = 1099511628211
	)
	hash := uint64(offset)
	for i := 0; i < len(data); i++ {
		hash ^= uint64(data[i])
		hash *= prime
	}
	return hash
}

// Snapshot exports the board as opaque bytes. The payload carries the bounds,
// the scene generation, the current scene, the revision, every pool, every
// object with its scene, generation and lease state, and the counters. Open
// reservations are not part of the payload.
func (b *PoolBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	poolIDs := make([]string, 0, len(b.pools))
	for id := range b.pools {
		poolIDs = append(poolIDs, id)
	}
	sort.Strings(poolIDs)
	stats := b.stats
	stats.Pools = len(b.pools)
	stats.Objects = len(b.objects)
	stats.Idle = 0
	stats.Leased = 0
	stats.Reserved = 0
	stats.Quarantined = 0
	payload := poolBoardSnapshot{
		Config:     b.cfg,
		Generation: b.generation,
		Revision:   b.revision,
		Sequence:   b.sequence,
		SceneID:    b.sceneID,
		Stats:      stats,
		Pools:      make([]poolSnapshot, 0, len(poolIDs)),
	}
	for _, poolID := range poolIDs {
		pool := b.pools[poolID]
		objectIDs := make([]string, 0, len(pool.objects))
		for id := range pool.objects {
			objectIDs = append(objectIDs, id)
		}
		sort.Strings(objectIDs)
		objects := make([]objectSnapshot, 0, len(objectIDs))
		for _, objectID := range objectIDs {
			object := pool.objects[objectID]
			leased := object.view.Leased
			reserved := false // open reservations do not survive snapshots
			switch {
			case object.view.Generation != b.generation:
				stats.Quarantined++
			case leased:
				stats.Leased++
			case reserved:
				stats.Reserved++
			default:
				stats.Idle++
			}
			objects = append(objects, objectSnapshot{
				ObjectID:   object.view.ObjectID,
				PoolID:     object.view.PoolID,
				SceneID:    object.view.SceneID,
				Leased:     leased,
				Reserved:   reserved,
				Generation: object.view.Generation,
				Revision:   object.view.Revision,
				LeaseSeq:   object.leaseSeq,
			})
		}
		payload.Pools = append(payload.Pools, poolSnapshot{
			PoolID:      pool.view.PoolID,
			Capacity:    pool.view.Capacity,
			Generation:  pool.view.Generation,
			EvictCursor: pool.evictCursor,
			Objects:     objects,
		})
	}
	payload.Stats = stats
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Checksum: snapshotChecksum(body),
		Body:     body,
	}
	return json.Marshal(envelope)
}

// Restore replaces the bounds, scene, pools, objects, leases, scene
// generation, revision and counters with one snapshot atomically. The scene
// generation and the current scene are installed exactly as saved, so objects
// of the saved current scene stay current and are not quarantined by the
// restore. No pool is trimmed to the receiver's bounds. A malformed payload is
// rejected with ErrBadSnapshot and leaves the current board untouched.
func (b *PoolBoard) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || len(envelope.Body) == 0 || envelope.Checksum != snapshotChecksum(envelope.Body) {
		return ErrBadSnapshot
	}
	var payload poolBoardSnapshot
	if err := json.Unmarshal(envelope.Body, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Config.MaxPools <= 0 || payload.Config.MaxObjects <= 0 || payload.Config.EvictBudget <= 0 {
		return ErrBadSnapshot
	}
	if payload.Generation == 0 {
		return ErrBadSnapshot
	}
	if payload.SceneID == "" {
		if payload.Generation != 1 || len(payload.Pools) != 0 {
			return ErrBadSnapshot
		}
	} else if payload.Generation < 2 {
		return ErrBadSnapshot
	}
	if payload.Stats.SceneLoads < 0 || payload.Stats.Creates < 0 || payload.Stats.Acquires < 0 ||
		payload.Stats.Releases < 0 || payload.Stats.Uses < 0 || payload.Stats.Commits < 0 ||
		payload.Stats.Reclaims < 0 || payload.Stats.Evictions < 0 || payload.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	restoredPools := make(map[string]*poolState, len(payload.Pools))
	restoredObjects := make(map[string]*poolObject)
	for _, savedPool := range payload.Pools {
		if savedPool.PoolID == "" || savedPool.Capacity <= 0 || savedPool.Generation == 0 || savedPool.Generation > payload.Generation {
			return ErrBadSnapshot
		}
		if _, exists := restoredPools[savedPool.PoolID]; exists || len(savedPool.Objects) > savedPool.Capacity {
			return ErrBadSnapshot
		}
		pool := &poolState{
			view: PoolView{
				PoolID:     savedPool.PoolID,
				Capacity:   savedPool.Capacity,
				Generation: savedPool.Generation,
			},
			objects:     make(map[string]*poolObject, len(savedPool.Objects)),
			evictCursor: savedPool.EvictCursor,
		}
		for _, savedObject := range savedPool.Objects {
			if savedObject.ObjectID == "" || savedObject.PoolID != savedPool.PoolID ||
				savedObject.SceneID == "" || savedObject.Generation == 0 || savedObject.Generation > payload.Generation {
				return ErrBadSnapshot
			}
			if savedObject.Leased && savedObject.Reserved {
				return ErrBadSnapshot
			}
			if savedObject.Reserved {
				return ErrBadSnapshot
			}
			if savedObject.Generation == payload.Generation && savedObject.SceneID != payload.SceneID {
				return ErrBadSnapshot
			}
			if _, exists := restoredObjects[savedObject.ObjectID]; exists {
				return ErrBadSnapshot
			}
			object := &poolObject{
				view: ObjectView{
					ObjectID:   savedObject.ObjectID,
					PoolID:     savedObject.PoolID,
					SceneID:    savedObject.SceneID,
					Leased:     savedObject.Leased,
					Reserved:   false,
					Generation: savedObject.Generation,
					Revision:   savedObject.Revision,
				},
				leaseSeq: savedObject.LeaseSeq,
			}
			pool.objects[object.view.ObjectID] = object
			restoredObjects[object.view.ObjectID] = object
		}
		restoredPools[pool.view.PoolID] = pool
	}
	restored := &PoolBoard{
		cfg:          payload.Config,
		generation:   payload.Generation,
		revision:     payload.Revision,
		sequence:     payload.Sequence,
		sceneID:      payload.SceneID,
		pools:        restoredPools,
		objects:      restoredObjects,
		reservations: make(map[string]*poolReservation),
		outstanding:  make(map[uint64]int),
		stats:        payload.Stats,
	}
	restored.recalcCounters()
	restored.rebuildOutstanding()

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = restored.cfg
	b.generation = restored.generation
	b.revision = restored.revision
	b.sequence = restored.sequence
	b.sceneID = restored.sceneID
	b.pools = restored.pools
	b.objects = restored.objects
	b.reservations = restored.reservations
	b.outstanding = restored.outstanding
	b.stats = restored.stats
	return nil
}
