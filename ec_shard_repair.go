package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// ErrNotImplemented is kept for source compatibility with early exercise
// scaffolds. A completed pool never returns it.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the shard pool.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrObjectMissing   = errors.New("object not found")
	ErrObjectLimit     = errors.New("object capacity reached")
	ErrObjectBytes     = errors.New("payload exceeds the object size limit")
	ErrShardRange      = errors.New("shard index is outside the pool")
	ErrShardHealthy    = errors.New("shard is not missing")
	ErrShardState      = errors.New("shard is not in a usable state")
	ErrShardsShort     = errors.New("too few usable shards remain to read the object")
	ErrGeneration      = errors.New("object generation moved on")
	ErrTicketMissing   = errors.New("repair ticket is not known")
	ErrTicketExists    = errors.New("repair ticket already exists")
	ErrRepairBudget    = errors.New("repair budget exhausted")
	ErrPoolClosed      = errors.New("pool is closed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// States reported for one shard chunk.
const (
	ShardHealthy    = "healthy"
	ShardMissing    = "missing"
	ShardRebuilding = "rebuilding"
)

// PoolConfig bounds one erasure coded shard pool.
type PoolConfig struct {
	DataShards     int // data shards one object is split into
	ParityShards   int // parity shards one object carries
	MaxObjects     int // objects the pool may hold
	MaxObjectBytes int // largest payload one object may carry
	RepairBudget   int // repair tickets that may stay open at once
	SweepBudget    int // gap entries one inspection pass may examine
}

// ObjectRecord is the visible state of one object.
type ObjectRecord struct {
	ObjectID     string
	Generation   uint64
	Bytes        int
	DataShards   int
	ParityShards int
	Healthy      int
	Missing      int
}

// ShardInfo is the visible state of one shard chunk of one object.
type ShardInfo struct {
	ObjectID   string
	ShardIndex int
	State      string
	Generation uint64
}

// RepairTicket identifies one prepared shard rebuild.
type RepairTicket struct {
	ID         string
	ObjectID   string
	ShardIndex int
	Generation uint64
}

// RepairReport is the outcome of one accepted rebuild.
type RepairReport struct {
	TicketID   string
	ObjectID   string
	ShardIndex int
	Generation uint64
	Rebuilt    int
	Bytes      int
}

// PutReport is the outcome of one accepted write.
type PutReport struct {
	ObjectID      string
	Generation    uint64
	Bytes         int
	ShardsWritten int
}

// ReadReport describes how one read was served.
type ReadReport struct {
	ObjectID   string
	Bytes      int
	Recovered  int
	Degraded   bool
	Generation uint64
}

// SweepReport is the outcome of one bounded gap inspection.
type SweepReport struct {
	Examined   int
	Cleared    int
	Pending    int
	BudgetLeft int
	Generation uint64
}

// PoolStats counts the activity of one shard pool.
type PoolStats struct {
	Objects        int
	ShardSlots     int
	Missing        int
	Rebuilding     int
	PendingRepairs int
	Puts           int64
	Reads          int64
	DegradedReads  int64
	Repairs        int64
	Rejected       int64
	Generation     uint64
}

// IntegrityReport reconciles the gap index with the shard table.
type IntegrityReport struct {
	Objects    int
	Chunks     int
	Gaps       int
	Pending    int
	Consistent bool
	Generation uint64
}

// shardChunk is one object slice stored in one pool slot. Both epoch and
// generation are checked before a chunk may participate in a read.
type shardChunk struct {
	body       []byte
	state      string
	epoch      uint64 // physical slot epoch
	generation uint64 // object generation
	digest     uint64
	ticket     *repairTicket
	gap        *gapEntry
}

// repairTicket is one open rebuild plus the physical-slot and object
// generations it was prepared against.
type repairTicket struct {
	ticket RepairTicket
	epoch  uint64
}

// gapEntry is one gap index entry awaiting inspection. It is linked into the
// pool's FIFO gap index so insertion and removal are O(1).
type gapEntry struct {
	objectID   string
	shardIndex int
	epoch      uint64
	chunk      *shardChunk
	prev       *gapEntry
	next       *gapEntry
}

// ErasureShardPool holds objects split into data and parity chunks. It keeps
// one shard table, one gap index, one repair queue and one generation counter,
// and every read, write, fail, rebuild and inspection shares them.
type ErasureShardPool struct {
	cfg PoolConfig

	mu         sync.Mutex
	state      string
	generation uint64
	sequence   uint64
	objects    map[string]*shardObject
	order      []string

	gapHead   *gapEntry
	gapTail   *gapEntry
	gapCursor *gapEntry
	gapCount  int

	tickets   map[string]*repairTicket
	slotEpoch []uint64
	stats     PoolStats
}

// shardObject is one object plus its chunk table.
type shardObject struct {
	record ObjectRecord
	chunks []*shardChunk
}

// NewErasureShardPool builds an empty, open pool with the given bounds. The
// pool starts at generation 1 and with every slot healthy.
func NewErasureShardPool(cfg PoolConfig) *ErasureShardPool {
	slots := cfg.DataShards + cfg.ParityShards
	if slots < 0 {
		slots = 0
	}
	return &ErasureShardPool{
		cfg:        cfg,
		state:      "open",
		generation: 1,
		objects:    make(map[string]*shardObject),
		tickets:    make(map[string]*repairTicket),
		slotEpoch:  make([]uint64, slots),
		stats:      PoolStats{ShardSlots: slots, Generation: 1},
	}
}

// Config returns the bounds the pool was built with.
func (p *ErasureShardPool) Config() PoolConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

// State reports whether the pool is open or closed.
func (p *ErasureShardPool) State() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// DataShards reports how many data shards one object is split into.
func (p *ErasureShardPool) DataShards() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg.DataShards
}

// ParityShards reports how many parity shards one object carries.
func (p *ErasureShardPool) ParityShards() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg.ParityShards
}

// ShardSlots reports the number of shard slots one object occupies.
func (p *ErasureShardPool) ShardSlots() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.cfg.DataShards + p.cfg.ParityShards
	if n < 0 {
		return 0
	}
	return n
}

// Generation reports the current pool generation.
func (p *ErasureShardPool) Generation() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation
}

// Stats returns the counters of the pool.
func (p *ErasureShardPool) Stats() PoolStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.stats
	s.Objects = len(p.objects)
	s.ShardSlots = p.cfg.DataShards + p.cfg.ParityShards
	if s.ShardSlots < 0 {
		s.ShardSlots = 0
	}
	s.PendingRepairs = p.gapCount
	s.Generation = p.generation
	return s
}

func validPoolConfig(cfg PoolConfig) bool {
	if cfg.DataShards <= 0 || cfg.ParityShards <= 0 || cfg.MaxObjects <= 0 || cfg.MaxObjectBytes <= 0 || cfg.RepairBudget <= 0 || cfg.SweepBudget < 0 {
		return false
	}
	return cfg.DataShards+cfg.ParityShards <= 256
}

func (p *ErasureShardPool) reject(err error) error {
	p.stats.Rejected++
	return err
}

func (p *ErasureShardPool) advance() {
	p.generation++
	p.stats.Generation = p.generation
}

func (p *ErasureShardPool) closedErr() error {
	if p.state != "open" {
		return p.reject(ErrPoolClosed)
	}
	return nil
}

func (p *ErasureShardPool) inRange(shardIndex int) bool {
	return shardIndex >= 0 && shardIndex < p.cfg.DataShards+p.cfg.ParityShards
}

// Configure replaces the shard layout and the budgets. The layout may not
// change while objects exist, and every bound must be positive. A successful
// configuration advances the generation.
func (p *ErasureShardPool) Configure(cfg PoolConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return err
	}
	if !validPoolConfig(cfg) {
		return p.reject(ErrInvalidArgument)
	}
	oldSlots := p.cfg.DataShards + p.cfg.ParityShards
	newSlots := cfg.DataShards + cfg.ParityShards
	if len(p.objects) != 0 && (cfg.DataShards != p.cfg.DataShards || cfg.ParityShards != p.cfg.ParityShards) {
		return p.reject(ErrInvalidArgument)
	}
	p.cfg = cfg
	if len(p.slotEpoch) != newSlots {
		epochs := make([]uint64, newSlots)
		copy(epochs, p.slotEpoch)
		p.slotEpoch = epochs
	}
	p.stats.ShardSlots = newSlots
	if len(p.objects) == 0 && newSlots != oldSlots {
		p.clearGapsLocked()
		p.tickets = make(map[string]*repairTicket)
	}
	p.advance()
	return nil
}

func (p *ErasureShardPool) putLocked(objectID string, body []byte, versioned bool, expected uint64) (PutReport, error) {
	if err := p.closedErr(); err != nil {
		return PutReport{}, err
	}
	if objectID == "" || len(body) == 0 {
		return PutReport{}, p.reject(ErrInvalidArgument)
	}
	if len(body) > p.cfg.MaxObjectBytes {
		return PutReport{}, p.reject(ErrObjectBytes)
	}

	obj := p.objects[objectID]
	if versioned {
		if obj == nil {
			if expected != 0 {
				return PutReport{}, p.reject(ErrGeneration)
			}
		} else if expected != obj.record.Generation {
			return PutReport{}, p.reject(ErrGeneration)
		}
	}
	if obj == nil && len(p.objects) >= p.cfg.MaxObjects {
		return PutReport{}, p.reject(ErrObjectLimit)
	}

	pieces, err := encodeObject(p.cfg.DataShards, p.cfg.ParityShards, body)
	if err != nil {
		return PutReport{}, p.reject(ErrInvalidArgument)
	}

	created := obj == nil
	var nextGeneration uint64
	if created {
		nextGeneration = 1
		obj = &shardObject{
			record: ObjectRecord{
				ObjectID:     objectID,
				Generation:   nextGeneration,
				Bytes:        len(body),
				DataShards:   p.cfg.DataShards,
				ParityShards: p.cfg.ParityShards,
			},
			chunks: make([]*shardChunk, len(pieces)),
		}
		for i, piece := range pieces {
			c := &shardChunk{state: ShardHealthy, epoch: p.slotEpoch[i], generation: nextGeneration, body: piece}
			c.digest = chunkDigest(c.body, c.epoch, c.generation)
			obj.chunks[i] = c
		}
		p.objects[objectID] = obj
		p.order = append(p.order, objectID)
		p.stats.Objects = len(p.objects)
	} else {
		nextGeneration = obj.record.Generation + 1
		obj.record.Generation = nextGeneration
		obj.record.Bytes = len(body)
		obj.record.DataShards = p.cfg.DataShards
		obj.record.ParityShards = p.cfg.ParityShards
		for i, c := range obj.chunks {
			if c.state != ShardHealthy {
				continue
			}
			c.body = pieces[i]
			c.epoch = p.slotEpoch[i]
			c.generation = nextGeneration
			c.digest = chunkDigest(c.body, c.epoch, c.generation)
		}
	}

	written := 0
	for _, c := range obj.chunks {
		if c.state == ShardHealthy {
			written++
		}
	}
	p.refreshRecord(obj)
	p.stats.Puts++
	p.advance()
	return PutReport{ObjectID: objectID, Generation: nextGeneration, Bytes: len(body), ShardsWritten: written}, nil
}

// Put stores a new object or a new version of an existing object. The payload
// must not be empty and must stay within the object size limit; a new object
// needs a free object slot. Chunks are written to every slot that is healthy;
// a slot that is missing or being rebuilt keeps its gap. The first version of
// an object is generation 1 and every accepted write advances it by one.
func (p *ErasureShardPool) Put(objectID string, body []byte) (PutReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.putLocked(objectID, body, false, 0)
}

// PutVersioned stores a new object or a new version only when the expected
// generation matches: zero for a new object, the current generation for an
// existing one. A mismatch is rejected with ErrGeneration.
func (p *ErasureShardPool) PutVersioned(objectID string, body []byte, expectedGeneration uint64) (PutReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.putLocked(objectID, body, true, expectedGeneration)
}

// Get reports one object.
func (p *ErasureShardPool) Get(objectID string) (ObjectRecord, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	obj := p.objects[objectID]
	if obj == nil {
		return ObjectRecord{}, false
	}
	p.refreshRecord(obj)
	return obj.record, true
}

// Read returns the payload of one object. A healthy copy is served directly;
// when data chunks are missing or being rebuilt the payload is reconstructed
// from the remaining chunks. A rebuild in progress never counts as a usable
// chunk. The read is rejected with ErrShardsShort when the remaining chunks
// cannot reconstruct the payload.
func (p *ErasureShardPool) Read(objectID string) ([]byte, ReadReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return nil, ReadReport{}, err
	}
	obj := p.objects[objectID]
	if obj == nil {
		return nil, ReadReport{}, p.reject(ErrObjectMissing)
	}

	k := p.cfg.DataShards
	parts := make([]shardValue, 0, k)
	dataUsable := true
	bad := 0
	for i, c := range obj.chunks {
		if p.chunkUsable(obj, i, c) {
			if len(parts) < k {
				parts = append(parts, shardValue{index: i, body: c.body})
			}
			continue
		}
		bad++
		if i < k {
			dataUsable = false
		}
	}
	if len(parts) < k {
		return nil, ReadReport{}, p.reject(ErrShardsShort)
	}

	var body []byte
	if dataUsable {
		body = assembleBody(obj.chunks[:k], obj.record.Bytes)
	} else {
		data, err := decodeData(k, parts)
		if err != nil {
			return nil, ReadReport{}, p.reject(ErrShardsShort)
		}
		body = assembleData(data, obj.record.Bytes)
	}
	if len(body) != obj.record.Bytes {
		return nil, ReadReport{}, p.reject(ErrShardState)
	}

	p.stats.Reads++
	if bad != 0 {
		p.stats.DegradedReads++
	}
	return body, ReadReport{
		ObjectID:   objectID,
		Bytes:      len(body),
		Recovered:  bad,
		Degraded:   bad != 0,
		Generation: obj.record.Generation,
	}, nil
}

// Shard reports one shard chunk of one object, including a chunk that is
// missing or being rebuilt.
func (p *ErasureShardPool) Shard(objectID string, shardIndex int) (ShardInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	obj := p.objects[objectID]
	if obj == nil || !p.inRange(shardIndex) || shardIndex >= len(obj.chunks) {
		return ShardInfo{}, false
	}
	c := obj.chunks[shardIndex]
	if c == nil {
		return ShardInfo{}, false
	}
	return ShardInfo{ObjectID: objectID, ShardIndex: shardIndex, State: c.state, Generation: obj.record.Generation}, true
}

// MissingShards reports, in ascending order, the slots whose chunk of one
// object is missing or being rebuilt.
func (p *ErasureShardPool) MissingShards(objectID string) []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	obj := p.objects[objectID]
	if obj == nil {
		return nil
	}
	var out []int
	for i, c := range obj.chunks {
		if c != nil && (c.state == ShardMissing || c.state == ShardRebuilding) {
			out = append(out, i)
		}
	}
	return out
}

// HealthyShards reports how many chunks of one object are healthy.
func (p *ErasureShardPool) HealthyShards(objectID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	obj := p.objects[objectID]
	if obj == nil {
		return 0
	}
	n := 0
	for _, c := range obj.chunks {
		if c != nil && c.state == ShardHealthy {
			n++
		}
	}
	return n
}

// PendingRepairs reports how many gap entries the index holds, including the
// entries that already have an open ticket.
func (p *ErasureShardPool) PendingRepairs() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gapCount
}

// Objects reports every object identifier in ascending order.
func (p *ErasureShardPool) Objects() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.objects))
	for id := range p.objects {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ObjectCount reports how many objects the pool holds.
func (p *ErasureShardPool) ObjectCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.objects)
}

// Fail marks one shard slot as lost for every object that has a healthy chunk
// there and records a gap entry for each of them. The slot must be inside the
// pool and at least one chunk must still be healthy.
func (p *ErasureShardPool) Fail(shardIndex int) (ShardInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return ShardInfo{}, err
	}
	if !p.inRange(shardIndex) {
		return ShardInfo{}, p.reject(ErrShardRange)
	}

	var first *shardObject
	healthy := 0
	for _, id := range p.order {
		obj := p.objects[id]
		if obj == nil || shardIndex >= len(obj.chunks) {
			continue
		}
		c := obj.chunks[shardIndex]
		if c != nil && c.state == ShardHealthy {
			healthy++
			if first == nil {
				first = obj
			}
		}
	}
	if healthy == 0 {
		return ShardInfo{}, p.reject(ErrShardState)
	}

	oldEpoch := p.slotEpoch[shardIndex]
	p.slotEpoch[shardIndex] = oldEpoch + 1
	for _, id := range p.order {
		obj := p.objects[id]
		if obj == nil || shardIndex >= len(obj.chunks) {
			continue
		}
		c := obj.chunks[shardIndex]
		if c == nil {
			continue
		}
		switch c.state {
		case ShardHealthy:
			c.state = ShardMissing
			c.body = nil
			c.digest = 0
			c.epoch = p.slotEpoch[shardIndex]
			p.stats.Missing++
			p.addGapLocked(obj, shardIndex, c)
		case ShardRebuilding:
			p.cancelChunkTicketLocked(c)
			c.state = ShardMissing
			c.body = nil
			c.digest = 0
			c.epoch = p.slotEpoch[shardIndex]
			p.stats.Rebuilding--
			p.stats.Missing++
			p.addGapLocked(obj, shardIndex, c)
		case ShardMissing:
			c.epoch = p.slotEpoch[shardIndex]
			p.addGapLocked(obj, shardIndex, c)
		}
		p.refreshRecord(obj)
	}
	p.advance()
	return ShardInfo{ObjectID: first.record.ObjectID, ShardIndex: shardIndex, State: ShardMissing, Generation: first.record.Generation}, nil
}

// StageRepair prepares the rebuild of one missing chunk of one object. The
// object generation must still be the generation the rebuild is prepared
// against, the chunk must be missing, no more than the configured number of
// tickets may stay open and a chunk must not already have a ticket. A staged
// chunk is marked rebuilding and is not usable for reads until the rebuild is
// completed.
func (p *ErasureShardPool) StageRepair(objectID string, shardIndex int, generation uint64) (RepairTicket, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return RepairTicket{}, err
	}
	if objectID == "" {
		return RepairTicket{}, p.reject(ErrInvalidArgument)
	}
	if !p.inRange(shardIndex) {
		return RepairTicket{}, p.reject(ErrShardRange)
	}
	obj := p.objects[objectID]
	if obj == nil {
		return RepairTicket{}, p.reject(ErrObjectMissing)
	}
	if generation != obj.record.Generation {
		return RepairTicket{}, p.reject(ErrGeneration)
	}
	c := obj.chunks[shardIndex]
	if c == nil {
		return RepairTicket{}, p.reject(ErrShardState)
	}
	switch c.state {
	case ShardHealthy:
		return RepairTicket{}, p.reject(ErrShardHealthy)
	case ShardRebuilding:
		return RepairTicket{}, p.reject(ErrTicketExists)
	case ShardMissing:
	default:
		return RepairTicket{}, p.reject(ErrShardState)
	}
	if c.ticket != nil {
		return RepairTicket{}, p.reject(ErrTicketExists)
	}
	if len(p.tickets) >= p.cfg.RepairBudget {
		return RepairTicket{}, p.reject(ErrRepairBudget)
	}

	p.sequence++
	id := fmt.Sprintf("repair-%d", p.sequence)
	for p.tickets[id] != nil {
		p.sequence++
		id = fmt.Sprintf("repair-%d", p.sequence)
	}
	ticket := RepairTicket{ID: id, ObjectID: objectID, ShardIndex: shardIndex, Generation: generation}
	stored := &repairTicket{ticket: ticket, epoch: p.slotEpoch[shardIndex]}
	p.tickets[id] = stored
	c.ticket = stored
	c.state = ShardRebuilding
	c.epoch = p.slotEpoch[shardIndex]
	p.stats.Missing--
	p.stats.Rebuilding++
	if c.gap == nil {
		p.addGapLocked(obj, shardIndex, c)
	}
	p.refreshRecord(obj)
	p.advance()
	return ticket, nil
}

// CompleteRepair installs the rebuilt chunk of one prepared ticket. The ticket
// must still be open and the object generation must still match the generation
// the rebuild was prepared against; a ticket prepared before the object moved
// on is rejected with ErrGeneration and the chunk table is left untouched. An
// accepted rebuild advances the generation and leaves the gap entry for the
// inspection pass to clear.
func (p *ErasureShardPool) CompleteRepair(ticket RepairTicket) (RepairReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return RepairReport{}, err
	}
	if ticket.ID == "" {
		return RepairReport{}, p.reject(ErrTicketMissing)
	}
	stored := p.tickets[ticket.ID]
	if stored == nil || stored.ticket != ticket {
		return RepairReport{}, p.reject(ErrTicketMissing)
	}
	obj := p.objects[ticket.ObjectID]
	if obj == nil {
		return RepairReport{}, p.reject(ErrObjectMissing)
	}
	if obj.record.Generation != ticket.Generation || stored.ticket.Generation != ticket.Generation {
		return RepairReport{}, p.reject(ErrGeneration)
	}
	if !p.inRange(ticket.ShardIndex) || ticket.ShardIndex >= len(obj.chunks) {
		return RepairReport{}, p.reject(ErrShardRange)
	}
	c := obj.chunks[ticket.ShardIndex]
	if c == nil || c.state != ShardRebuilding || c.ticket != stored {
		return RepairReport{}, p.reject(ErrShardState)
	}
	if stored.epoch != p.slotEpoch[ticket.ShardIndex] {
		return RepairReport{}, p.reject(ErrShardState)
	}

	k := p.cfg.DataShards
	parts := make([]shardValue, 0, k)
	for i, other := range obj.chunks {
		if i == ticket.ShardIndex {
			continue
		}
		if p.chunkUsable(obj, i, other) && len(parts) < k {
			parts = append(parts, shardValue{index: i, body: other.body})
		}
	}
	if len(parts) < k {
		return RepairReport{}, p.reject(ErrShardsShort)
	}
	data, err := decodeData(k, parts)
	if err != nil {
		return RepairReport{}, p.reject(ErrShardsShort)
	}
	body, err := encodeTargetChunk(p.cfg.DataShards, p.cfg.ParityShards, data, ticket.ShardIndex)
	if err != nil {
		return RepairReport{}, p.reject(ErrShardState)
	}
	if len(body) != shardSize(obj.record.Bytes, k) {
		return RepairReport{}, p.reject(ErrShardState)
	}

	c.body = body
	c.state = ShardHealthy
	c.epoch = p.slotEpoch[ticket.ShardIndex]
	c.generation = obj.record.Generation
	c.digest = chunkDigest(c.body, c.epoch, c.generation)
	c.ticket = nil
	delete(p.tickets, ticket.ID)
	p.stats.Rebuilding--
	p.stats.Repairs++
	if c.gap == nil {
		p.addGapLocked(obj, ticket.ShardIndex, c)
	}
	p.refreshRecord(obj)
	p.advance()
	return RepairReport{
		TicketID:   ticket.ID,
		ObjectID:   ticket.ObjectID,
		ShardIndex: ticket.ShardIndex,
		Generation: ticket.Generation,
		Rebuilt:    1,
		Bytes:      obj.record.Bytes,
	}, nil
}

// AbortRepair drops one open ticket and returns its chunk to the missing
// state. Aborting a ticket that is not known is rejected.
func (p *ErasureShardPool) AbortRepair(ticket RepairTicket) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return err
	}
	stored := p.tickets[ticket.ID]
	if ticket.ID == "" || stored == nil || stored.ticket != ticket {
		return p.reject(ErrTicketMissing)
	}
	delete(p.tickets, ticket.ID)
	obj := p.objects[ticket.ObjectID]
	if obj != nil && p.inRange(ticket.ShardIndex) && ticket.ShardIndex < len(obj.chunks) {
		c := obj.chunks[ticket.ShardIndex]
		if c != nil && c.ticket == stored {
			c.ticket = nil
			if c.state == ShardRebuilding {
				c.state = ShardMissing
				c.body = nil
				c.digest = 0
				c.epoch = p.slotEpoch[ticket.ShardIndex]
				p.stats.Rebuilding--
				p.stats.Missing++
				if c.gap == nil {
					p.addGapLocked(obj, ticket.ShardIndex, c)
				}
			}
			p.refreshRecord(obj)
		}
	}
	p.advance()
	return nil
}

// Remove drops one object, its chunks and its gap entries.
func (p *ErasureShardPool) Remove(objectID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return err
	}
	obj := p.objects[objectID]
	if obj == nil {
		return p.reject(ErrObjectMissing)
	}
	for _, c := range obj.chunks {
		if c == nil {
			continue
		}
		if c.ticket != nil {
			p.cancelChunkTicketLocked(c)
		}
		switch c.state {
		case ShardMissing:
			p.stats.Missing--
		case ShardRebuilding:
			p.stats.Rebuilding--
		}
		if c.gap != nil {
			p.removeGapLocked(c)
		}
	}
	delete(p.objects, objectID)
	for i, id := range p.order {
		if id == objectID {
			copy(p.order[i:], p.order[i+1:])
			p.order[len(p.order)-1] = ""
			p.order = p.order[:len(p.order)-1]
			break
		}
	}
	p.stats.Objects = len(p.objects)
	p.advance()
	return nil
}

// Sweep inspects at most SweepBudget gap entries in index order. An entry
// whose chunk is healthy again is removed from the index and counted as
// cleared; an entry whose chunk is still missing or being rebuilt stays in the
// index. The pass reports how many entries it examined, how many it cleared,
// how many entries remain and how much of the budget was left. A pass that
// clears an entry advances the generation.
func (p *ErasureShardPool) Sweep() (SweepReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return SweepReport{}, err
	}
	budget := p.cfg.SweepBudget
	if budget < 0 {
		budget = 0
	}
	if budget > 32 {
		budget = 32
	}
	examined := 0
	cleared := 0
	if p.gapCursor == nil {
		p.gapCursor = p.gapHead
	}
	for examined < budget && p.gapCursor != nil {
		e := p.gapCursor
		p.gapCursor = e.next
		examined++
		if p.gapEntryClearLocked(e) {
			p.removeGapEntryLocked(e)
			cleared++
		}
	}
	if p.gapCursor == nil && p.gapHead != nil {
		p.gapCursor = p.gapHead
	}
	if cleared != 0 {
		p.advance()
	}
	return SweepReport{
		Examined:   examined,
		Cleared:    cleared,
		Pending:    p.gapCount,
		BudgetLeft: budget - examined,
		Generation: p.generation,
	}, nil
}

// Integrity reconciles the gap index with the shard table and reports whether
// every gap entry has a missing chunk and every missing chunk has a gap entry.
func (p *ErasureShardPool) Integrity() (IntegrityReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return IntegrityReport{}, err
	}
	report := IntegrityReport{
		Objects:    len(p.objects),
		Gaps:       p.gapCount,
		Pending:    p.gapCount,
		Consistent: true,
		Generation: p.generation,
	}
	for _, id := range p.order {
		obj := p.objects[id]
		if obj == nil {
			report.Consistent = false
			continue
		}
		report.Chunks += len(obj.chunks)
		for _, c := range obj.chunks {
			if c == nil {
				report.Consistent = false
				continue
			}
			switch c.state {
			case ShardHealthy:
				if c.gap != nil {
					report.Consistent = false
				}
			case ShardMissing, ShardRebuilding:
				if c.gap == nil {
					report.Consistent = false
				}
			default:
				report.Consistent = false
			}
		}
	}
	seen := 0
	last := (*gapEntry)(nil)
	for e := p.gapHead; e != nil; e = e.next {
		seen++
		if e.prev != last {
			report.Consistent = false
		}
		last = e
		if e.chunk == nil || e.chunk.gap != e {
			report.Consistent = false
			continue
		}
		obj := p.objects[e.objectID]
		if obj == nil || e.shardIndex < 0 || e.shardIndex >= len(obj.chunks) || obj.chunks[e.shardIndex] != e.chunk {
			report.Consistent = false
		}
	}
	if last != p.gapTail || seen != p.gapCount {
		report.Consistent = false
	}
	return report, nil
}

// Reset drops every object, chunk, gap, ticket and counter and returns the
// pool to an empty state. The generation and the slot epochs advance.
func (p *ErasureShardPool) Reset() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.closedErr(); err != nil {
		return err
	}
	p.objects = make(map[string]*shardObject)
	p.order = nil
	p.gapHead = nil
	p.gapTail = nil
	p.gapCursor = nil
	p.gapCount = 0
	p.tickets = make(map[string]*repairTicket)
	p.sequence = 0
	slots := p.cfg.DataShards + p.cfg.ParityShards
	if slots < 0 {
		slots = 0
	}
	if len(p.slotEpoch) != slots {
		p.slotEpoch = make([]uint64, slots)
	}
	for i := range p.slotEpoch {
		p.slotEpoch[i]++
	}
	p.advance()
	p.stats = PoolStats{ShardSlots: slots, Generation: p.generation}
	return nil
}

// Close marks the pool closed. Closing twice is rejected.
func (p *ErasureShardPool) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == "closed" {
		return p.reject(ErrPoolClosed)
	}
	p.state = "closed"
	p.advance()
	return nil
}

const snapshotMagic = "ECSHARD-POOL-1\n"

type snapshotEnvelope struct {
	Version    int              `json:"version"`
	Config     PoolConfig       `json:"config"`
	State      string           `json:"state"`
	Generation uint64           `json:"generation"`
	Sequence   uint64           `json:"sequence"`
	Objects    []snapshotObject `json:"objects"`
	Gaps       []snapshotGap    `json:"gaps"`
	GapCursor  int              `json:"gap_cursor"`
	Tickets    []snapshotTicket `json:"tickets"`
	SlotEpoch  []uint64         `json:"slot_epoch"`
	Stats      PoolStats        `json:"stats"`
}

type snapshotObject struct {
	Record ObjectRecord    `json:"record"`
	Chunks []snapshotChunk `json:"chunks"`
}

type snapshotChunk struct {
	Body       []byte `json:"body,omitempty"`
	State      string `json:"state"`
	Epoch      uint64 `json:"epoch"`
	Generation uint64 `json:"generation"`
	Digest     uint64 `json:"digest"`
	TicketID   string `json:"ticket_id,omitempty"`
}

type snapshotGap struct {
	ObjectID   string `json:"object_id"`
	ShardIndex int    `json:"shard_index"`
	Epoch      uint64 `json:"epoch"`
}

type snapshotTicket struct {
	Ticket RepairTicket `json:"ticket"`
	Epoch  uint64       `json:"epoch"`
}

// Snapshot exports the whole pool state as opaque bytes.
func (p *ErasureShardPool) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	env := snapshotEnvelope{
		Version:    1,
		Config:     p.cfg,
		State:      p.state,
		Generation: p.generation,
		Sequence:   p.sequence,
		SlotEpoch:  append([]uint64(nil), p.slotEpoch...),
		Stats:      p.stats,
		GapCursor:  -1,
	}
	for _, id := range p.order {
		obj := p.objects[id]
		if obj == nil {
			continue
		}
		so := snapshotObject{Record: obj.record, Chunks: make([]snapshotChunk, len(obj.chunks))}
		for i, c := range obj.chunks {
			if c == nil {
				return nil, ErrShardState
			}
			sc := snapshotChunk{
				Body:       append([]byte(nil), c.body...),
				State:      c.state,
				Epoch:      c.epoch,
				Generation: c.generation,
				Digest:     c.digest,
				TicketID:   chunkTicketID(c),
			}
			if c.body == nil {
				sc.Body = nil
			}
			so.Chunks[i] = sc
		}
		env.Objects = append(env.Objects, so)
	}
	for e := p.gapHead; e != nil; e = e.next {
		if e == p.gapCursor {
			env.GapCursor = len(env.Gaps)
		}
		env.Gaps = append(env.Gaps, snapshotGap{ObjectID: e.objectID, ShardIndex: e.shardIndex, Epoch: e.epoch})
	}
	for _, t := range p.tickets {
		env.Tickets = append(env.Tickets, snapshotTicket{Ticket: t.ticket, Epoch: t.epoch})
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	out := make([]byte, 0, len(snapshotMagic)+len(sum)+len(payload))
	out = append(out, snapshotMagic...)
	out = append(out, sum[:]...)
	out = append(out, payload...)
	return out, nil
}

// Restore replaces the whole pool state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (p *ErasureShardPool) Restore(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(data) < len(snapshotMagic)+sha256.Size || !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return ErrBadSnapshot
	}
	want := data[len(snapshotMagic) : len(snapshotMagic)+sha256.Size]
	payload := data[len(snapshotMagic)+sha256.Size:]
	got := sha256.Sum256(payload)
	if !bytes.Equal(want, got[:]) {
		return ErrBadSnapshot
	}
	var env snapshotEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return ErrBadSnapshot
	}
	if env.Version != 1 || (env.State != "open" && env.State != "closed") {
		return ErrBadSnapshot
	}
	if !validPoolConfig(env.Config) {
		return ErrBadSnapshot
	}
	slots := env.Config.DataShards + env.Config.ParityShards
	if slots <= 0 || slots > 256 || len(env.SlotEpoch) != slots || env.Generation == 0 {
		return ErrBadSnapshot
	}

	objects := make(map[string]*shardObject, len(env.Objects))
	order := make([]string, 0, len(env.Objects))
	missingCount := 0
	rebuildingCount := 0
	for _, so := range env.Objects {
		id := so.Record.ObjectID
		if id == "" || objects[id] != nil || so.Record.Generation == 0 || so.Record.Bytes <= 0 || len(so.Chunks) != slots {
			return ErrBadSnapshot
		}
		size := shardSize(so.Record.Bytes, env.Config.DataShards)
		obj := &shardObject{
			record: ObjectRecord{
				ObjectID:     id,
				Generation:   so.Record.Generation,
				Bytes:        so.Record.Bytes,
				DataShards:   env.Config.DataShards,
				ParityShards: env.Config.ParityShards,
			},
			chunks: make([]*shardChunk, slots),
		}
		for i, sc := range so.Chunks {
			if sc.State != ShardHealthy && sc.State != ShardMissing && sc.State != ShardRebuilding {
				return ErrBadSnapshot
			}
			c := &shardChunk{state: sc.State, epoch: sc.Epoch, generation: sc.Generation, digest: sc.Digest}
			if sc.State == ShardHealthy {
				if sc.Body == nil || len(sc.Body) != size || chunkDigest(sc.Body, sc.Epoch, sc.Generation) != sc.Digest {
					return ErrBadSnapshot
				}
				c.body = append([]byte(nil), sc.Body...)
			}
			if sc.State == ShardMissing || sc.State == ShardRebuilding {
				if c.body != nil {
					return ErrBadSnapshot
				}
				if sc.State == ShardMissing {
					missingCount++
				} else {
					rebuildingCount++
				}
			}
			obj.chunks[i] = c
		}
		objects[id] = obj
		order = append(order, id)
	}

	var gapHead *gapEntry
	var gapTail *gapEntry
	gapCount := 0
	for _, sg := range env.Gaps {
		obj := objects[sg.ObjectID]
		if obj == nil || sg.ShardIndex < 0 || sg.ShardIndex >= slots {
			return ErrBadSnapshot
		}
		if sg.Epoch != env.SlotEpoch[sg.ShardIndex] {
			return ErrBadSnapshot
		}
		c := obj.chunks[sg.ShardIndex]
		if c == nil || c.gap != nil {
			return ErrBadSnapshot
		}
		e := &gapEntry{objectID: sg.ObjectID, shardIndex: sg.ShardIndex, epoch: sg.Epoch, chunk: c, prev: gapTail}
		if gapTail == nil {
			gapHead = e
		} else {
			gapTail.next = e
		}
		gapTail = e
		c.gap = e
		gapCount++
	}
	for _, obj := range objects {
		for i, c := range obj.chunks {
			if c.epoch != env.SlotEpoch[i] {
				return ErrBadSnapshot
			}
			if c.state == ShardHealthy && c.generation != obj.record.Generation {
				return ErrBadSnapshot
			}
			if (c.state == ShardMissing || c.state == ShardRebuilding) && c.gap == nil {
				return ErrBadSnapshot
			}
		}
	}
	var gapCursor *gapEntry
	if env.GapCursor >= 0 {
		if env.GapCursor >= gapCount {
			return ErrBadSnapshot
		}
		gapCursor = gapHead
		for i := 0; i < env.GapCursor; i++ {
			gapCursor = gapCursor.next
		}
	}

	tickets := make(map[string]*repairTicket, len(env.Tickets))
	chunkTickets := make(map[*shardChunk]string, len(env.Tickets))
	for _, so := range env.Objects {
		obj := objects[so.Record.ObjectID]
		for i, sc := range so.Chunks {
			if sc.TicketID != "" {
				chunkTickets[obj.chunks[i]] = sc.TicketID
			}
		}
	}
	for _, st := range env.Tickets {
		t := st.Ticket
		if t.ID == "" || tickets[t.ID] != nil {
			return ErrBadSnapshot
		}
		obj := objects[t.ObjectID]
		if obj == nil || t.ShardIndex < 0 || t.ShardIndex >= slots {
			return ErrBadSnapshot
		}
		if st.Epoch != env.SlotEpoch[t.ShardIndex] {
			return ErrBadSnapshot
		}
		c := obj.chunks[t.ShardIndex]
		if c == nil || c.state != ShardRebuilding || chunkTickets[c] != t.ID {
			return ErrBadSnapshot
		}
		tickets[t.ID] = &repairTicket{ticket: t, epoch: st.Epoch}
	}
	for _, obj := range objects {
		for _, c := range obj.chunks {
			id := chunkTickets[c]
			if c.state == ShardRebuilding && id == "" {
				return ErrBadSnapshot
			}
			if c.state != ShardRebuilding && id != "" {
				return ErrBadSnapshot
			}
			if id == "" {
				continue
			}
			t := tickets[id]
			if t == nil {
				return ErrBadSnapshot
			}
			c.ticket = t
		}
		refreshRecord(obj, env.Config.DataShards, env.Config.ParityShards)
	}

	stats := env.Stats
	if stats.Puts < 0 || stats.Reads < 0 || stats.DegradedReads < 0 || stats.Repairs < 0 || stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	stats.Objects = len(objects)
	stats.ShardSlots = slots
	stats.Missing = missingCount
	stats.Rebuilding = rebuildingCount
	stats.PendingRepairs = gapCount
	stats.Generation = env.Generation

	p.cfg = env.Config
	p.state = env.State
	p.generation = env.Generation
	p.sequence = env.Sequence
	p.objects = objects
	p.order = order
	p.gapHead = gapHead
	p.gapTail = gapTail
	p.gapCursor = gapCursor
	p.gapCount = gapCount
	p.tickets = tickets
	p.slotEpoch = append([]uint64(nil), env.SlotEpoch...)
	p.stats = stats
	return nil
}

func (p *ErasureShardPool) refreshRecord(obj *shardObject) {
	refreshRecord(obj, p.cfg.DataShards, p.cfg.ParityShards)
}

func refreshRecord(obj *shardObject, dataShards, parityShards int) {
	healthy := 0
	missing := 0
	for _, c := range obj.chunks {
		if c != nil && c.state == ShardHealthy {
			healthy++
		} else {
			missing++
		}
	}
	obj.record.DataShards = dataShards
	obj.record.ParityShards = parityShards
	obj.record.Healthy = healthy
	obj.record.Missing = missing
}

func (p *ErasureShardPool) chunkUsable(obj *shardObject, shardIndex int, c *shardChunk) bool {
	if obj == nil || c == nil || c.state != ShardHealthy || c.body == nil {
		return false
	}
	if shardIndex < 0 || shardIndex >= len(p.slotEpoch) {
		return false
	}
	if c.epoch != p.slotEpoch[shardIndex] || c.generation != obj.record.Generation {
		return false
	}
	if len(c.body) != shardSize(obj.record.Bytes, p.cfg.DataShards) {
		return false
	}
	return c.digest == chunkDigest(c.body, c.epoch, c.generation)
}

func (p *ErasureShardPool) addGapLocked(obj *shardObject, shardIndex int, c *shardChunk) {
	if obj == nil || c == nil {
		return
	}
	if c.gap != nil {
		c.gap.epoch = p.slotEpoch[shardIndex]
		return
	}
	e := &gapEntry{
		objectID:   obj.record.ObjectID,
		shardIndex: shardIndex,
		epoch:      p.slotEpoch[shardIndex],
		chunk:      c,
		prev:       p.gapTail,
	}
	if p.gapTail == nil {
		p.gapHead = e
	} else {
		p.gapTail.next = e
	}
	p.gapTail = e
	c.gap = e
	p.gapCount++
	p.stats.PendingRepairs = p.gapCount
}

func (p *ErasureShardPool) removeGapLocked(c *shardChunk) {
	if c == nil || c.gap == nil {
		return
	}
	p.removeGapEntryLocked(c.gap)
}

func (p *ErasureShardPool) removeGapEntryLocked(e *gapEntry) {
	if e == nil {
		return
	}
	if e.prev == nil {
		p.gapHead = e.next
	} else {
		e.prev.next = e.next
	}
	if e.next == nil {
		p.gapTail = e.prev
	} else {
		e.next.prev = e.prev
	}
	if p.gapCursor == e {
		p.gapCursor = e.next
	}
	if e.chunk != nil && e.chunk.gap == e {
		e.chunk.gap = nil
	}
	e.prev = nil
	e.next = nil
	e.chunk = nil
	p.gapCount--
	if p.gapCount < 0 {
		p.gapCount = 0
	}
	p.stats.PendingRepairs = p.gapCount
}

func (p *ErasureShardPool) clearGapsLocked() {
	for e := p.gapHead; e != nil; e = e.next {
		e.chunk = nil
		e.prev = nil
		e.next = nil
	}
	p.gapHead = nil
	p.gapTail = nil
	p.gapCursor = nil
	p.gapCount = 0
	p.stats.PendingRepairs = 0
}

func (p *ErasureShardPool) gapEntryClearLocked(e *gapEntry) bool {
	if e == nil || e.chunk == nil || e.chunk.gap != e {
		return true
	}
	obj := p.objects[e.objectID]
	if obj == nil || e.shardIndex < 0 || e.shardIndex >= len(obj.chunks) || obj.chunks[e.shardIndex] != e.chunk {
		return true
	}
	return p.chunkUsable(obj, e.shardIndex, e.chunk)
}

func (p *ErasureShardPool) cancelChunkTicketLocked(c *shardChunk) {
	if c == nil || c.ticket == nil {
		return
	}
	delete(p.tickets, c.ticket.ticket.ID)
	c.ticket = nil
}

func chunkTicketID(c *shardChunk) string {
	if c == nil || c.ticket == nil {
		return ""
	}
	return c.ticket.ticket.ID
}

// shardValue is one codeword fragment considered by a decoder.
type shardValue struct {
	index int
	body  []byte
}

func shardSize(payloadBytes, dataShards int) int {
	if payloadBytes <= 0 || dataShards <= 0 {
		return 0
	}
	return (payloadBytes + dataShards - 1) / dataShards
}

func chunkDigest(body []byte, epoch, generation uint64) uint64 {
	const offset = uint64(1469598103934665603)
	const prime = uint64(1099511628211)
	h := offset
	mix := func(v uint64) {
		for i := 0; i < 8; i++ {
			h ^= v & 0xff
			h *= prime
			v >>= 8
		}
	}
	mix(uint64(len(body)))
	mix(epoch)
	mix(generation)
	for _, b := range body {
		h ^= uint64(b)
		h *= prime
	}
	return h
}

var gfExp [512]byte
var gfLog [256]byte

func init() {
	x := byte(1)
	for i := 0; i < 255; i++ {
		gfExp[i] = x
		gfLog[x] = byte(i)
		x = gfMulNoTable(x, 2)
	}
	for i := 255; i < len(gfExp); i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMulNoTable(a, b byte) byte {
	var product byte
	for b != 0 {
		if b&1 != 0 {
			product ^= a
		}
		high := a & 0x80
		a <<= 1
		if high != 0 {
			a ^= 0x1d
		}
		b >>= 1
	}
	return product
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

func gfInv(a byte) byte {
	if a == 0 {
		return 0
	}
	return gfExp[255-int(gfLog[a])]
}

func codeCoefficient(row, col, dataShards int) byte {
	if row < dataShards {
		if row == col {
			return 1
		}
		return 0
	}
	return gfInv(byte(row) ^ byte(col))
}

func encodeObject(dataShards, parityShards int, body []byte) ([][]byte, error) {
	if dataShards <= 0 || parityShards <= 0 || dataShards+parityShards > 256 || len(body) == 0 {
		return nil, ErrInvalidArgument
	}
	slots := dataShards + parityShards
	size := shardSize(len(body), dataShards)
	pieces := make([][]byte, slots)
	for i := 0; i < dataShards; i++ {
		piece := make([]byte, size)
		start := i * size
		if start < len(body) {
			end := start + size
			if end > len(body) {
				end = len(body)
			}
			copy(piece, body[start:end])
		}
		pieces[i] = piece
	}
	for row := dataShards; row < slots; row++ {
		piece := make([]byte, size)
		for col := 0; col < dataShards; col++ {
			coefficient := codeCoefficient(row, col, dataShards)
			if coefficient == 0 {
				continue
			}
			source := pieces[col]
			for pos := 0; pos < size; pos++ {
				piece[pos] ^= gfMul(coefficient, source[pos])
			}
		}
		pieces[row] = piece
	}
	return pieces, nil
}

func decodeData(dataShards int, parts []shardValue) ([][]byte, error) {
	if dataShards <= 0 || len(parts) < dataShards {
		return nil, ErrShardsShort
	}
	selected := parts[:dataShards]
	size := len(selected[0].body)
	if size == 0 {
		return nil, ErrShardState
	}
	for _, part := range selected {
		if len(part.body) != size {
			return nil, ErrShardState
		}
	}
	matrix := make([][]byte, dataShards)
	for i, part := range selected {
		row := make([]byte, dataShards*2)
		for col := 0; col < dataShards; col++ {
			row[col] = codeCoefficient(part.index, col, dataShards)
		}
		row[dataShards+i] = 1
		matrix[i] = row
	}
	inverted, ok := invertMatrix(matrix, dataShards)
	if !ok {
		return nil, ErrShardState
	}
	data := make([][]byte, dataShards)
	for i := 0; i < dataShards; i++ {
		data[i] = make([]byte, size)
	}
	for pos := 0; pos < size; pos++ {
		for col := 0; col < dataShards; col++ {
			var value byte
			for i := 0; i < dataShards; i++ {
				coefficient := inverted[col][i]
				if coefficient != 0 {
					value ^= gfMul(coefficient, selected[i].body[pos])
				}
			}
			data[col][pos] = value
		}
	}
	return data, nil
}

func invertMatrix(matrix [][]byte, n int) ([][]byte, bool) {
	for col := 0; col < n; col++ {
		pivot := -1
		for row := col; row < n; row++ {
			if matrix[row][col] != 0 {
				pivot = row
				break
			}
		}
		if pivot < 0 {
			return nil, false
		}
		if pivot != col {
			matrix[pivot], matrix[col] = matrix[col], matrix[pivot]
		}
		inverse := gfInv(matrix[col][col])
		for j := 0; j < 2*n; j++ {
			matrix[col][j] = gfMul(matrix[col][j], inverse)
		}
		for row := 0; row < n; row++ {
			if row == col || matrix[row][col] == 0 {
				continue
			}
			factor := matrix[row][col]
			for j := 0; j < 2*n; j++ {
				matrix[row][j] ^= gfMul(factor, matrix[col][j])
			}
		}
	}
	out := make([][]byte, n)
	for row := 0; row < n; row++ {
		out[row] = make([]byte, n)
		copy(out[row], matrix[row][n:])
	}
	return out, true
}

func encodeTargetChunk(dataShards, parityShards int, data [][]byte, target int) ([]byte, error) {
	if target < 0 || target >= dataShards+parityShards || len(data) != dataShards {
		return nil, ErrShardState
	}
	if target < dataShards {
		return append([]byte(nil), data[target]...), nil
	}
	size := len(data[0])
	if size == 0 {
		return nil, ErrShardState
	}
	piece := make([]byte, size)
	for col := 0; col < dataShards; col++ {
		coefficient := codeCoefficient(target, col, dataShards)
		if coefficient == 0 {
			continue
		}
		for pos := 0; pos < size; pos++ {
			piece[pos] ^= gfMul(coefficient, data[col][pos])
		}
	}
	return piece, nil
}

func assembleBody(chunks []*shardChunk, bytesWanted int) []byte {
	if len(chunks) == 0 {
		return nil
	}
	out := make([]byte, 0, bytesWanted)
	for _, c := range chunks {
		if c == nil {
			continue
		}
		if len(out) >= bytesWanted {
			break
		}
		take := len(c.body)
		if take > bytesWanted-len(out) {
			take = bytesWanted - len(out)
		}
		out = append(out, c.body[:take]...)
	}
	return out
}

func assembleData(data [][]byte, bytesWanted int) []byte {
	out := make([]byte, 0, bytesWanted)
	for _, piece := range data {
		if len(out) >= bytesWanted {
			break
		}
		take := len(piece)
		if take > bytesWanted-len(out) {
			take = bytesWanted - len(out)
		}
		out = append(out, piece[:take]...)
	}
	return out
}
