package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while publishing metadata, refreshing entities and purging
// expired records.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrEntityExists    = errors.New("entity already cached")
	ErrEntityMissing   = errors.New("entity not found")
	ErrEntityLimit     = errors.New("entity limit reached")
	ErrRoleLimit       = errors.New("role limit reached")
	ErrNotDue          = errors.New("entity metadata is not due for refresh")
	ErrClockBack       = errors.New("clock does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// maxPassBudget is the hard upper bound for a refresh or purge pass. The
// configured budget may be larger, but one pass never walks more records than
// this.
const maxPassBudget = 32

// MetadataConfig bounds one SAML metadata cache.
type MetadataConfig struct {
	MaxEntities   int    // cached entities
	MaxPerRole    int    // entities one role may hold
	MaxAttributes int    // attributes one metadata document may carry
	MetadataTTL   uint64 // ticks a metadata document stays fresh
	RefreshBudget int    // entity records inspected by one refresh pass
	PurgeBudget   int    // entity records inspected by one purge pass
}

// PublishRequest asks to cache one SAML metadata document.
type PublishRequest struct {
	EntityID   string
	Role       string
	Attributes int
}

// Metadata is the visible record of one cached SAML metadata document. The
// attribute breakdown behind Attributes stays inside the cache.
type Metadata struct {
	EntityID   string
	Role       string
	Version    uint64
	Attributes int
	Refreshed  uint64
	Expires    uint64
	Sequence   uint64
	Generation uint64
}

// RefreshReport is the outcome of refreshing one entity.
type RefreshReport struct {
	EntityID   string
	Version    uint64
	Refreshed  uint64
	Expires    uint64
	Generation uint64
}

// RefreshPassReport is the outcome of one bounded refresh pass.
type RefreshPassReport struct {
	Examined   int // entity records inspected in this pass
	Refreshed  int // entities whose metadata was rewritten
	Retained   int // inspected entities that were not due
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// PurgeReport is the outcome of one bounded purge pass.
type PurgeReport struct {
	Examined   int // entity records inspected in this pass
	Purged     int // expired records removed from the cache
	Retained   int // inspected records that stayed cached
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// RoleCount reports how many cached entities one role holds.
type RoleCount struct {
	Role     string
	Entities int
}

// MetadataStats counts the activity of one metadata cache.
type MetadataStats struct {
	Entities   int // cached entities
	Roles      int // roles with at least one cached entity
	Attributes int // attributes across cached entities
	Published  int64
	Refreshed  int64
	Dropped    int64
	Purged     int64
	Rejected   int64
	Generation uint64
}

// entityRecord is one cached metadata document plus its links in registration
// order and in its role index.
type entityRecord struct {
	metadata Metadata

	prevOrder *entityRecord
	nextOrder *entityRecord

	prevRole *entityRecord
	nextRole *entityRecord
}

// roleIndex is the head and tail of one role's linked entity list.
type roleIndex struct {
	head  *entityRecord
	tail  *entityRecord
	count int
}

// SAMLMetadataCache arbitrates metadata documents, the role index, the entity
// expiry window and the refresh and purge cursors over one shared generation
// and sequence.
type SAMLMetadataCache struct {
	cfg MetadataConfig

	mu          sync.Mutex
	generation  uint64
	sequence    uint64
	now         uint64
	cursor      *entityRecord
	purgeCursor *entityRecord
	first       *entityRecord
	last        *entityRecord
	records     map[string]*entityRecord
	roles       map[string]*roleIndex
	lastRefresh RefreshPassReport
	lastPurge   PurgeReport
	stats       MetadataStats
}

// NewSAMLMetadataCache builds a usable, empty cache with the given bounds.
// The cache starts at generation 1 and clock 0.
func NewSAMLMetadataCache(cfg MetadataConfig) *SAMLMetadataCache {
	return &SAMLMetadataCache{
		cfg:        cfg,
		generation: 1,
		records:    make(map[string]*entityRecord),
		roles:      make(map[string]*roleIndex),
		stats:      MetadataStats{Generation: 1},
	}
}

// Config returns the bounds the cache was built with.
func (c *SAMLMetadataCache) Config() MetadataConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// cached entity in place. Invalid bounds are rejected unchanged.
func (c *SAMLMetadataCache) Configure(cfg MetadataConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validMetadataConfig(cfg) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.advanceGeneration()
	return nil
}

// Generation reports the current cache generation. Configure and AdvanceTo
// advance it.
func (c *SAMLMetadataCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Now reports the current clock.
func (c *SAMLMetadataCache) Now() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AdvanceTo moves the clock to a tick that is not earlier than the current
// one and advances the generation. A smaller tick is rejected unchanged.
func (c *SAMLMetadataCache) AdvanceTo(now uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now < c.now {
		c.stats.Rejected++
		return ErrClockBack
	}
	c.now = now
	c.advanceGeneration()
	return nil
}

// Publish caches one metadata document with version one. The identifier and
// role must be set, the attributes must fit the configured limit and both the
// entity table and the role index must have room. Metadata expires
// MetadataTTL ticks after the current clock.
func (c *SAMLMetadataCache) Publish(req PublishRequest) (Metadata, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if req.EntityID == "" || req.Role == "" || req.Attributes < 0 || req.Attributes > c.cfg.MaxAttributes {
		c.stats.Rejected++
		return Metadata{}, ErrInvalidArgument
	}
	if _, exists := c.records[req.EntityID]; exists {
		c.stats.Rejected++
		return Metadata{}, ErrEntityExists
	}
	if role := c.roles[req.Role]; role != nil && role.count >= c.cfg.MaxPerRole {
		c.stats.Rejected++
		return Metadata{}, ErrRoleLimit
	}
	if len(c.records) >= c.cfg.MaxEntities {
		c.stats.Rejected++
		return Metadata{}, ErrEntityLimit
	}

	c.sequence++
	metadata := Metadata{
		EntityID:   req.EntityID,
		Role:       req.Role,
		Version:    1,
		Attributes: req.Attributes,
		Refreshed:  c.now,
		Expires:    c.expiryFrom(c.now),
		Sequence:   c.sequence,
		Generation: c.generation,
	}
	c.appendRecord(&entityRecord{metadata: metadata})
	c.stats.Published++
	c.stats.Entities++
	c.stats.Attributes += metadata.Attributes
	return c.visibleMetadata(c.records[req.EntityID]), nil
}

// Refresh rewrites one cached metadata document exactly once when its
// freshness ran out. The due check and the rewrite are one atomic step: when
// several callers race with the same entity exactly one may bump the version.
func (c *SAMLMetadataCache) Refresh(entityID string) (RefreshReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entityID == "" {
		c.stats.Rejected++
		return RefreshReport{}, ErrInvalidArgument
	}
	record, ok := c.records[entityID]
	if !ok {
		c.stats.Rejected++
		return RefreshReport{}, ErrEntityMissing
	}
	if record.metadata.Expires > c.now {
		c.stats.Rejected++
		return RefreshReport{}, ErrNotDue
	}

	record.metadata.Version++
	record.metadata.Refreshed = c.now
	record.metadata.Expires = c.expiryFrom(c.now)
	record.metadata.Generation = c.generation
	c.stats.Refreshed++
	return RefreshReport{
		EntityID:   entityID,
		Version:    record.metadata.Version,
		Refreshed:  record.metadata.Refreshed,
		Expires:    record.metadata.Expires,
		Generation: c.generation,
	}, nil
}

// RefreshDue rewrites due metadata documents in registration order. One pass
// inspects at most RefreshBudget entity records and resumes where the previous
// pass stopped.
func (c *SAMLMetadataCache) RefreshDue() (RefreshPassReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	budget := c.passBudget(c.cfg.RefreshBudget)
	report := RefreshPassReport{Generation: c.generation}
	if len(c.records) == 0 {
		report.BudgetLeft = budget
		c.lastRefresh = report
		return report, nil
	}

	limit := len(c.records)
	if budget < limit {
		limit = budget
	}
	cursor := c.cursor
	if cursor == nil {
		cursor = c.first
	}
	for examined := 0; examined < limit; examined++ {
		record := cursor
		next := record.nextOrder
		if next == nil {
			next = c.first
		}
		report.Examined++
		if record.metadata.Expires <= c.now {
			record.metadata.Version++
			record.metadata.Refreshed = c.now
			record.metadata.Expires = c.expiryFrom(c.now)
			record.metadata.Generation = c.generation
			c.stats.Refreshed++
			report.Refreshed++
		} else {
			report.Retained++
		}
		c.cursor = next
		cursor = next
	}
	report.BudgetLeft = budget - report.Examined
	c.lastRefresh = report
	return report, nil
}

// Metadata reports one cached metadata document.
func (c *SAMLMetadataCache) Metadata(entityID string) (Metadata, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.records[entityID]
	if !ok {
		return Metadata{}, false
	}
	return c.visibleMetadata(record), true
}

// EntityIndex reports the cached entities of one role in registration order,
// at most limit of them. A non-positive limit or an empty role reports no
// entity.
func (c *SAMLMetadataCache) EntityIndex(role string, limit int) []Metadata {
	if role == "" || limit <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	index := c.roles[role]
	if index == nil || index.count == 0 {
		return nil
	}
	if limit > index.count {
		limit = index.count
	}
	out := make([]Metadata, 0, limit)
	for record := index.head; record != nil && len(out) < limit; record = record.nextRole {
		out = append(out, c.visibleMetadata(record))
	}
	return out
}

// EntityCount reports how many entities one role holds.
func (c *SAMLMetadataCache) EntityCount(role string) int {
	if role == "" {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	index := c.roles[role]
	if index == nil {
		return 0
	}
	return index.count
}

// TotalEntities reports how many entities the cache holds.
func (c *SAMLMetadataCache) TotalEntities() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.records)
}

// Due reports how many cached metadata documents whose freshness ran out at
// or before the current clock.
func (c *SAMLMetadataCache) Due() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	due := 0
	for record := c.first; record != nil; record = record.nextOrder {
		if record.metadata.Expires <= c.now {
			due++
		}
	}
	return due
}

// Drop removes one cached entity and its role link.
func (c *SAMLMetadataCache) Drop(entityID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entityID == "" {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	record, ok := c.records[entityID]
	if !ok {
		c.stats.Rejected++
		return ErrEntityMissing
	}
	c.removeRecord(record)
	c.stats.Dropped++
	return nil
}

// Purge removes expired metadata documents in registration order. One pass
// inspects at most PurgeBudget entity records and resumes where the previous
// pass stopped.
func (c *SAMLMetadataCache) Purge() (PurgeReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	budget := c.passBudget(c.cfg.PurgeBudget)
	report := PurgeReport{Generation: c.generation}
	if len(c.records) == 0 {
		report.BudgetLeft = budget
		c.lastPurge = report
		return report, nil
	}

	limit := len(c.records)
	if budget < limit {
		limit = budget
	}
	cursor := c.purgeCursor
	if cursor == nil {
		cursor = c.first
	}
	for examined := 0; examined < limit; examined++ {
		record := cursor
		next := record.nextOrder
		if next == nil {
			next = c.first
		}
		report.Examined++
		if record.metadata.Expires <= c.now {
			c.removeRecord(record)
			c.stats.Purged++
			report.Purged++
			cursor = c.purgeCursor
			if cursor == nil {
				cursor = c.first
			}
		} else {
			c.purgeCursor = next
			cursor = next
			report.Retained++
		}
	}
	report.BudgetLeft = budget - report.Examined
	c.lastPurge = report
	return report, nil
}

// LastRefresh reports the outcome of the latest refresh pass.
func (c *SAMLMetadataCache) LastRefresh() RefreshPassReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastRefresh
}

// LastPurge reports the outcome of the latest purge pass.
func (c *SAMLMetadataCache) LastPurge() PurgeReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastPurge
}

// Roles reports the roles that hold at least one entity, in role order.
func (c *SAMLMetadataCache) Roles() []RoleCount {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.roles) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.roles))
	for role := range c.roles {
		names = append(names, role)
	}
	sort.Strings(names)
	out := make([]RoleCount, 0, len(names))
	for _, role := range names {
		out = append(out, RoleCount{Role: role, Entities: c.roles[role].count})
	}
	return out
}

// Stats reports the counters of the cache.
func (c *SAMLMetadataCache) Stats() MetadataStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Generation = c.generation
	return stats
}

// Snapshot exports the cache as opaque bytes.
func (c *SAMLMetadataCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	snap := samlMetadataSnapshot{
		Version:     1,
		Config:      c.cfg,
		Generation:  c.generation,
		Sequence:    c.sequence,
		Now:         c.now,
		Cursor:      c.cursorIndex(c.cursor),
		PurgeCursor: c.cursorIndex(c.purgeCursor),
		Metadata:    c.orderedMetadata(),
		Stats:       c.stats,
	}
	snap.Stats.Generation = snap.Generation
	c.mu.Unlock()
	return marshalSAMLMetadataSnapshot(snap)
}

// Restore replaces the whole cache state with one snapshot atomically. The
// snapshot carries its own bounds.
func (c *SAMLMetadataCache) Restore(data []byte) error {
	var snap samlMetadataSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		c.mu.Lock()
		c.stats.Rejected++
		c.mu.Unlock()
		return ErrBadSnapshot
	}

	state, err := cacheFromSnapshot(snap)
	if err != nil {
		c.mu.Lock()
		c.stats.Rejected++
		c.mu.Unlock()
		return ErrBadSnapshot
	}

	c.mu.Lock()
	c.cfg = state.cfg
	c.generation = state.generation
	c.sequence = state.sequence
	c.now = state.now
	c.cursor = state.cursor
	c.purgeCursor = state.purgeCursor
	c.first = state.first
	c.last = state.last
	c.records = state.records
	c.roles = state.roles
	c.lastRefresh = state.lastRefresh
	c.lastPurge = state.lastPurge
	c.stats = state.stats
	c.mu.Unlock()
	return nil
}

// samlMetadataSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal registration order, the
// role index or the refresh cursors directly.
type samlMetadataSnapshot struct {
	Version     int
	Config      MetadataConfig
	Generation  uint64
	Sequence    uint64
	Now         uint64
	Cursor      int
	PurgeCursor int
	Metadata    []Metadata
	Stats       MetadataStats
}

// validMetadataConfig reports whether the bounds are usable.
func validMetadataConfig(cfg MetadataConfig) bool {
	return cfg.MaxEntities > 0 &&
		cfg.MaxPerRole > 0 &&
		cfg.MaxAttributes > 0 &&
		cfg.MetadataTTL > 0 &&
		cfg.RefreshBudget > 0 &&
		cfg.PurgeBudget > 0
}

// marshalSAMLMetadataSnapshot encodes a snapshot.
func marshalSAMLMetadataSnapshot(snap samlMetadataSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// advanceGeneration bumps the shared generation and keeps the visible stats in
// sync with it.
func (c *SAMLMetadataCache) advanceGeneration() {
	c.generation++
	c.stats.Generation = c.generation
}

// passBudget applies the hard cap to one configured pass budget.
func (c *SAMLMetadataCache) passBudget(configured int) int {
	if configured > maxPassBudget {
		return maxPassBudget
	}
	if configured < 1 {
		return 1
	}
	return configured
}

// expiryFrom returns the expiry tick for metadata refreshed at tick. It
// saturates instead of wrapping around past the end of the clock range.
func (c *SAMLMetadataCache) expiryFrom(tick uint64) uint64 {
	if tick > ^uint64(0)-c.cfg.MetadataTTL {
		return ^uint64(0)
	}
	return tick + c.cfg.MetadataTTL
}

// visibleMetadata returns the current view of a record. Every record shares
// the cache's current generation, so readers always observe the same
// generation as Stats and the pass reports without rewriting every record on
// each clock advance.
func (c *SAMLMetadataCache) visibleMetadata(record *entityRecord) Metadata {
	metadata := record.metadata
	metadata.Generation = c.generation
	return metadata
}

// appendRecord links a new record into both the global registration order and
// its role index.
func (c *SAMLMetadataCache) appendRecord(record *entityRecord) {
	c.records[record.metadata.EntityID] = record

	record.prevOrder = c.last
	if c.last == nil {
		c.first = record
	} else {
		c.last.nextOrder = record
	}
	c.last = record

	index := c.roles[record.metadata.Role]
	if index == nil {
		index = &roleIndex{}
		c.roles[record.metadata.Role] = index
	}
	record.prevRole = index.tail
	if index.tail == nil {
		index.head = record
	} else {
		index.tail.nextRole = record
	}
	index.tail = record
	index.count++
	c.stats.Roles = len(c.roles)

	if c.cursor == nil {
		c.cursor = record
	}
	if c.purgeCursor == nil {
		c.purgeCursor = record
	}
}

// removeRecord unlinks one record from every shared structure and adjusts the
// counters that describe the current population.
func (c *SAMLMetadataCache) removeRecord(record *entityRecord) {
	delete(c.records, record.metadata.EntityID)

	prevOrder := record.prevOrder
	nextOrder := record.nextOrder
	if prevOrder == nil {
		c.first = nextOrder
	} else {
		prevOrder.nextOrder = nextOrder
	}
	if nextOrder == nil {
		c.last = prevOrder
	} else {
		nextOrder.prevOrder = prevOrder
	}
	if c.cursor == record {
		c.cursor = nextOrder
		if c.cursor == nil {
			c.cursor = c.first
		}
	}
	if c.purgeCursor == record {
		c.purgeCursor = nextOrder
		if c.purgeCursor == nil {
			c.purgeCursor = c.first
		}
	}
	record.prevOrder = nil
	record.nextOrder = nil

	index := c.roles[record.metadata.Role]
	if index != nil {
		if record.prevRole == nil {
			index.head = record.nextRole
		} else {
			record.prevRole.nextRole = record.nextRole
		}
		if record.nextRole == nil {
			index.tail = record.prevRole
		} else {
			record.nextRole.prevRole = record.prevRole
		}
		index.count--
		if index.count == 0 {
			delete(c.roles, record.metadata.Role)
		}
	}
	record.prevRole = nil
	record.nextRole = nil

	c.stats.Entities--
	c.stats.Attributes -= record.metadata.Attributes
	c.stats.Roles = len(c.roles)
}

// cursorIndex converts a cursor record into its index in the registration
// order. A nil cursor is encoded as zero; restore validates the range.
func (c *SAMLMetadataCache) cursorIndex(cursor *entityRecord) int {
	index := 0
	for record := c.first; record != nil; record = record.nextOrder {
		if record == cursor {
			return index
		}
		index++
	}
	return 0
}

// orderedMetadata returns one copy of every record, in registration order, for
// the serialized snapshot.
func (c *SAMLMetadataCache) orderedMetadata() []Metadata {
	out := make([]Metadata, 0, len(c.records))
	for record := c.first; record != nil; record = record.nextOrder {
		out = append(out, c.visibleMetadata(record))
	}
	return out
}

// cacheFromSnapshot validates and rebuilds a complete cache state. It never
// touches the receiver, which keeps Restore atomic on malformed input.
func cacheFromSnapshot(snap samlMetadataSnapshot) (*SAMLMetadataCache, error) {
	if snap.Version != 1 || !validMetadataConfig(snap.Config) || snap.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snap.Cursor < 0 || snap.PurgeCursor < 0 {
		return nil, ErrBadSnapshot
	}

	state := &SAMLMetadataCache{
		cfg:        snap.Config,
		generation: snap.Generation,
		sequence:   snap.Sequence,
		now:        snap.Now,
		records:    make(map[string]*entityRecord, len(snap.Metadata)),
		roles:      make(map[string]*roleIndex),
		stats:      snap.Stats,
	}

	var lastSequence uint64
	attributes := 0
	for position, metadata := range snap.Metadata {
		if metadata.EntityID == "" || metadata.Role == "" || metadata.Version == 0 ||
			metadata.Attributes < 0 || metadata.Refreshed > snap.Now ||
			metadata.Expires < metadata.Refreshed ||
			metadata.Sequence == 0 || metadata.Generation == 0 ||
			metadata.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if position > 0 && metadata.Sequence <= lastSequence {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.records[metadata.EntityID]; exists {
			return nil, ErrBadSnapshot
		}
		metadata.Generation = snap.Generation
		record := &entityRecord{metadata: metadata}
		state.appendRecord(record)
		lastSequence = metadata.Sequence
		attributes += metadata.Attributes
	}
	if snap.Sequence < lastSequence {
		return nil, ErrBadSnapshot
	}

	stats := snap.Stats
	if stats.Generation != snap.Generation ||
		stats.Entities != len(state.records) ||
		stats.Roles != len(state.roles) ||
		stats.Attributes != attributes ||
		stats.Published < 0 || stats.Refreshed < 0 || stats.Dropped < 0 || stats.Purged < 0 || stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}
	if stats.Published != int64(stats.Entities)+stats.Dropped+stats.Purged {
		return nil, ErrBadSnapshot
	}
	state.stats = stats

	if len(state.records) == 0 {
		if snap.Cursor != 0 || snap.PurgeCursor != 0 {
			return nil, ErrBadSnapshot
		}
	} else {
		if snap.Cursor >= len(state.records) || snap.PurgeCursor >= len(state.records) {
			return nil, ErrBadSnapshot
		}
		state.cursor = recordAt(state.first, snap.Cursor)
		state.purgeCursor = recordAt(state.first, snap.PurgeCursor)
		if state.cursor == nil || state.purgeCursor == nil {
			return nil, ErrBadSnapshot
		}
	}
	return state, nil
}

// recordAt returns the nth record in global registration order.
func recordAt(first *entityRecord, index int) *entityRecord {
	for record := first; record != nil; record = record.nextOrder {
		if index == 0 {
			return record
		}
		index--
	}
	return nil
}
