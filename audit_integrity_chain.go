package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the integrity chain.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrShardExists        = errors.New("shard already exists")
	ErrShardNotFound      = errors.New("shard not found")
	ErrShardSealed        = errors.New("shard already sealed")
	ErrShardNotSealed     = errors.New("shard not sealed")
	ErrShardArchived      = errors.New("shard archived")
	ErrShardCapacity      = errors.New("shard capacity reached")
	ErrEntryExists        = errors.New("audit entry already exists")
	ErrEntryNotFound      = errors.New("audit entry not found")
	ErrShardEntryCapacity = errors.New("shard entry capacity reached")
	ErrEntryCapacity      = errors.New("entry capacity reached")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Shard states kept by the chain.
const (
	ShardOpen     = "open"
	ShardSealed   = "sealed"
	ShardArchived = "archived"
)

// Config bounds one integrity chain.
type Config struct {
	MaxShards            int
	MaxEntriesPerShard   int
	MaxEntries           int
	RetentionGenerations uint64
}

// ShardSpec is the caller supplied definition of one audit shard.
type ShardSpec struct {
	ShardID     string
	Tenant      string
	Description string
}

// EntrySpec is the caller supplied definition of one audit entry.
type EntrySpec struct {
	EntryID string
	ShardID string
	Kind    string
	Payload string
}

// ShardRecord is the externally visible state of one shard.
type ShardRecord struct {
	ShardID     string
	Tenant      string
	Description string
	State       string
	EntryCount  int
	HeadDigest  string
	Revision    uint64
	Generation  uint64
}

// EntryRecord is the externally visible state of one audit entry.
type EntryRecord struct {
	EntryID    string
	ShardID    string
	Tenant     string
	Sequence   uint64
	Kind       string
	Payload    string
	Digest     string
	Revision   uint64
	Generation uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedShards  int
	RemainingShards  int
	RemainingTenants int
	Generation       uint64
}

// Stats counts the activity of one integrity chain.
type Stats struct {
	Shards          int
	OpenShards      int
	SealedShards    int
	Tenants         int
	Entries         int
	Created         uint64
	Appends         uint64
	Seals           uint64
	Archived        uint64
	Compactions     uint64
	ReclaimedShards uint64
	Generation      uint64
	Revision        uint64
}

// AuditIntegrityChain keeps the shard table, per-shard entry chains, entry
// identifier index and tenant shard index coupled through one revision, one
// generation and one set of capacity budgets.
type AuditIntegrityChain struct {
	cfg            Config
	mu             sync.RWMutex
	generation     uint64
	revision       uint64
	shards         map[string]*shardEntry
	entries        map[string]*entryEntry
	shardEntries   map[string][]*entryEntry
	tenantIndex    map[string][]*shardEntry
	stats          Stats
	lastCompaction CompactReport
}

// shardEntry is the private record of one shard. Archived shards stay as
// tombstones until the retention window is exhausted and keep only the sealed
// head proof.
type shardEntry struct {
	ShardID        string
	Tenant         string
	Description    string
	State          string
	Revision       uint64
	Generation     uint64
	HeadDigest     string
	EntryCount     int
	SealedHead     string
	SealedSequence uint64
	Removed        bool
	RemovedAt      uint64
}

// entryEntry is the private record of one audit entry. The previous digest
// stays implicit in the chain order and is never exposed.
type entryEntry struct {
	EntryID    string
	ShardID    string
	Tenant     string
	Sequence   uint64
	Kind       string
	Payload    string
	Digest     string
	Revision   uint64
	Generation uint64
}

// integrityChainSnapshot is the serialized form written by Snapshot.
type integrityChainSnapshot struct {
	Config         Config
	Generation     uint64
	Revision       uint64
	Shards         []shardEntry
	Entries        []entryEntry
	Stats          Stats
	LastCompaction CompactReport
}

// restoredChain contains fully rebuilt indexes that can replace a live chain
// only after the snapshot has passed validation.
type restoredChain struct {
	cfg            Config
	generation     uint64
	revision       uint64
	shards         map[string]*shardEntry
	entries        map[string]*entryEntry
	shardEntries   map[string][]*entryEntry
	tenantIndex    map[string][]*shardEntry
	stats          Stats
	lastCompaction CompactReport
}

// NewAuditIntegrityChain builds an empty integrity chain with the given bounds.
func NewAuditIntegrityChain(cfg Config) *AuditIntegrityChain {
	return &AuditIntegrityChain{
		cfg:          cfg,
		generation:   1,
		shards:       make(map[string]*shardEntry),
		entries:      make(map[string]*entryEntry),
		shardEntries: make(map[string][]*entryEntry),
		tenantIndex:  make(map[string][]*shardEntry),
		stats: Stats{
			Generation: 1,
		},
	}
}

// Config returns the bounds the chain was built with.
func (c *AuditIntegrityChain) Config() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// Configure replaces the bounds of the chain. A degenerate configuration is
// rejected without changing the chain or its existing records.
func (c *AuditIntegrityChain) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// CreateShard installs one open shard at the current generation and inserts it
// into the tenant index.
func (c *AuditIntegrityChain) CreateShard(spec ShardSpec) (ShardRecord, error) {
	if spec.ShardID == "" || spec.Tenant == "" || spec.Description == "" {
		return ShardRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.shards[spec.ShardID]; exists {
		return ShardRecord{}, ErrShardExists
	}
	if c.stats.Shards >= c.cfg.MaxShards {
		return ShardRecord{}, ErrShardCapacity
	}

	revision := c.advanceRevisionLocked()
	shard := &shardEntry{
		ShardID:     spec.ShardID,
		Tenant:      spec.Tenant,
		Description: spec.Description,
		State:       ShardOpen,
		Revision:    revision,
		Generation:  c.generation,
	}

	c.shards[spec.ShardID] = shard
	c.tenantIndex[spec.Tenant] = insertTenantShard(c.tenantIndex[spec.Tenant], shard)
	c.stats.Created++
	c.stats.Shards++
	c.stats.OpenShards++
	c.stats.Tenants = len(c.tenantIndex)

	return shardRecord(shard), nil
}

// AppendEntry appends one entry to one open shard at the next sequence and
// advances the shard head and global revision in the same critical section.
func (c *AuditIntegrityChain) AppendEntry(spec EntrySpec) (EntryRecord, error) {
	if spec.EntryID == "" || spec.ShardID == "" || spec.Kind == "" || spec.Payload == "" {
		return EntryRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	shard, exists := c.shards[spec.ShardID]
	if !exists {
		return EntryRecord{}, ErrShardNotFound
	}
	switch shard.State {
	case ShardArchived:
		return EntryRecord{}, ErrShardArchived
	case ShardSealed:
		return EntryRecord{}, ErrShardSealed
	case ShardOpen:
	default:
		return EntryRecord{}, ErrInvalidArgument
	}

	if _, exists := c.entries[spec.EntryID]; exists {
		return EntryRecord{}, ErrEntryExists
	}
	shardCapacityReached := shard.EntryCount >= c.cfg.MaxEntriesPerShard
	globalCapacityReached := c.stats.Entries >= c.cfg.MaxEntries
	if shardCapacityReached && globalCapacityReached {
		return EntryRecord{}, &entryCapacityConflictError{
			shardLimit:  true,
			globalLimit: true,
		}
	}
	if shardCapacityReached {
		return EntryRecord{}, ErrShardEntryCapacity
	}
	if globalCapacityReached {
		return EntryRecord{}, ErrEntryCapacity
	}

	sequence := uint64(shard.EntryCount + 1)
	revision := c.advanceRevisionLocked()
	digest := chainDigest(
		shard.HeadDigest,
		shard.ShardID,
		shard.Tenant,
		spec.EntryID,
		sequence,
		spec.Kind,
		spec.Payload,
	)
	entry := &entryEntry{
		EntryID:    spec.EntryID,
		ShardID:    shard.ShardID,
		Tenant:     shard.Tenant,
		Sequence:   sequence,
		Kind:       spec.Kind,
		Payload:    spec.Payload,
		Digest:     digest,
		Revision:   revision,
		Generation: c.generation,
	}

	c.entries[entry.EntryID] = entry
	c.shardEntries[shard.ShardID] = append(c.shardEntries[shard.ShardID], entry)
	shard.HeadDigest = digest
	shard.EntryCount++
	shard.Revision = revision
	c.stats.Appends++
	c.stats.Entries++

	return entryRecord(entry), nil
}

// SealShard atomically freezes one open shard. The state transition and the
// single revision/counter increment happen under one mutex, so concurrent
// callers serialize and only the first seal succeeds.
func (c *AuditIntegrityChain) SealShard(shardID string) (ShardRecord, error) {
	if shardID == "" {
		return ShardRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	shard, exists := c.shards[shardID]
	if !exists {
		return ShardRecord{}, ErrShardNotFound
	}
	switch shard.State {
	case ShardArchived:
		return ShardRecord{}, ErrShardArchived
	case ShardSealed:
		return ShardRecord{}, ErrShardSealed
	case ShardOpen:
	default:
		return ShardRecord{}, ErrInvalidArgument
	}

	revision := c.advanceRevisionLocked()
	shard.State = ShardSealed
	shard.SealedHead = shard.HeadDigest
	shard.SealedSequence = uint64(shard.EntryCount)
	shard.Revision = revision
	c.stats.Seals++
	c.stats.OpenShards--
	c.stats.SealedShards++

	return shardRecord(shard), nil
}

// ArchiveShard releases the live entries and shard slot while retaining the
// sealed head as an archived tombstone.
func (c *AuditIntegrityChain) ArchiveShard(shardID string) (ShardRecord, error) {
	if shardID == "" {
		return ShardRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	shard, exists := c.shards[shardID]
	if !exists {
		return ShardRecord{}, ErrShardNotFound
	}
	switch shard.State {
	case ShardArchived:
		return ShardRecord{}, ErrShardArchived
	case ShardOpen:
		return ShardRecord{}, ErrShardNotSealed
	case ShardSealed:
	default:
		return ShardRecord{}, ErrInvalidArgument
	}

	chain := c.shardEntries[shardID]
	for _, entry := range chain {
		delete(c.entries, entry.EntryID)
	}
	delete(c.shardEntries, shardID)
	c.stats.Entries -= len(chain)

	tenantShards := removeTenantShard(c.tenantIndex[shard.Tenant], shardID)
	if len(tenantShards) == 0 {
		delete(c.tenantIndex, shard.Tenant)
	} else {
		c.tenantIndex[shard.Tenant] = tenantShards
	}

	revision := c.advanceRevisionLocked()
	shard.State = ShardArchived
	shard.Removed = true
	shard.RemovedAt = c.generation
	shard.Revision = revision
	if shard.SealedHead == "" {
		shard.SealedHead = shard.HeadDigest
	}

	c.stats.Archived++
	c.stats.Shards--
	c.stats.SealedShards--
	c.stats.Tenants = len(c.tenantIndex)

	return shardRecord(shard), nil
}

// Shard reports one live shard without exposing the private record.
func (c *AuditIntegrityChain) Shard(shardID string) (ShardRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	shard, ok := c.shards[shardID]
	if !ok || shard.State == ShardArchived {
		return ShardRecord{}, false
	}
	return shardRecord(shard), true
}

// Shards reports every live shard ordered by identifier.
func (c *AuditIntegrityChain) Shards() []ShardRecord {
	c.mu.RLock()
	defer c.mu.RUnlock()

	records := make([]ShardRecord, 0, len(c.shards))
	for _, shard := range c.shards {
		if shard.State != ShardArchived {
			records = append(records, shardRecord(shard))
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].ShardID < records[j].ShardID
	})
	return records
}

// ShardsByTenant resolves the sorted tenant index and touches only shards in
// that tenant's index.
func (c *AuditIntegrityChain) ShardsByTenant(tenant string) []ShardRecord {
	c.mu.RLock()
	defer c.mu.RUnlock()

	indexedShards := c.tenantIndex[tenant]
	records := make([]ShardRecord, 0, len(indexedShards))
	for _, shard := range indexedShards {
		records = append(records, shardRecord(shard))
	}
	return records
}

// ShardCount reports how many live shards the chain holds.
func (c *AuditIntegrityChain) ShardCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats.Shards
}

// ShardCountByTenant reports how many live shards one tenant carries.
func (c *AuditIntegrityChain) ShardCountByTenant(tenant string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.tenantIndex[tenant])
}

// TenantCount reports how many tenants have at least one live shard.
func (c *AuditIntegrityChain) TenantCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.tenantIndex)
}

// OpenShardCount reports how many live shards are still open.
func (c *AuditIntegrityChain) OpenShardCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats.OpenShards
}

// SealedShardCount reports how many live shards are sealed.
func (c *AuditIntegrityChain) SealedShardCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats.SealedShards
}

// Entry reports one live audit entry without exposing the private record.
func (c *AuditIntegrityChain) Entry(entryID string) (EntryRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	entry, ok := c.entries[entryID]
	if !ok {
		return EntryRecord{}, false
	}
	return entryRecord(entry), true
}

// Entries reports every live entry of one shard ordered by sequence.
func (c *AuditIntegrityChain) Entries(shardID string) []EntryRecord {
	c.mu.RLock()
	defer c.mu.RUnlock()

	chain := c.shardEntries[shardID]
	records := make([]EntryRecord, 0, len(chain))
	for _, entry := range chain {
		records = append(records, entryRecord(entry))
	}
	return records
}

// EntryCount reports how many live entries the chain holds.
func (c *AuditIntegrityChain) EntryCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats.Entries
}

// EntryCountByShard reports how many live entries one shard carries.
func (c *AuditIntegrityChain) EntryCountByShard(shardID string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.shardEntries[shardID])
}

// HeadDigest reports the frozen head of a sealed shard or the current head of
// an open shard.
func (c *AuditIntegrityChain) HeadDigest(shardID string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	shard, ok := c.shards[shardID]
	if !ok || shard.State == ShardArchived {
		return "", false
	}
	if shard.State == ShardSealed {
		return shard.SealedHead, true
	}
	return shard.HeadDigest, true
}

// VerifyShard recomputes the entry chain of one live shard and checks the
// stored head.
func (c *AuditIntegrityChain) VerifyShard(shardID string) (bool, error) {
	if shardID == "" {
		return false, ErrInvalidArgument
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	shard, ok := c.shards[shardID]
	if !ok {
		return false, ErrShardNotFound
	}
	if shard.State == ShardArchived {
		return false, ErrShardArchived
	}

	chain := c.shardEntries[shardID]
	if len(chain) != shard.EntryCount {
		return false, nil
	}

	previousDigest := ""
	for position, entry := range chain {
		if entry.Sequence != uint64(position+1) {
			return false, nil
		}
		expectedDigest := chainDigest(
			previousDigest,
			entry.ShardID,
			entry.Tenant,
			entry.EntryID,
			entry.Sequence,
			entry.Kind,
			entry.Payload,
		)
		if expectedDigest != entry.Digest {
			return false, nil
		}
		previousDigest = entry.Digest
	}

	if shard.HeadDigest != previousDigest {
		return false, nil
	}
	if shard.State == ShardSealed && shard.SealedHead != previousDigest {
		return false, nil
	}
	return true, nil
}

// RotateGeneration advances the chain generation and returns the new value.
func (c *AuditIntegrityChain) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.generation++
	c.stats.Generation = c.generation
	return c.generation
}

// Generation returns the current chain generation.
func (c *AuditIntegrityChain) Generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.generation
}

// Revision returns the chain wide revision that records are stamped with.
func (c *AuditIntegrityChain) Revision() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.revision
}

// Compact reclaims expired archived tombstones and rebuilds the tenant index
// from the remaining live shards.
func (c *AuditIntegrityChain) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := CompactReport{Generation: c.generation}
	retention := uint64(c.cfg.RetentionGenerations)

	for shardID, shard := range c.shards {
		if shard.State != ShardArchived {
			continue
		}
		age := c.generation - shard.RemovedAt
		if age > retention {
			delete(c.shards, shardID)
			report.ReclaimedShards++
			c.stats.ReclaimedShards++
		}
	}

	tenantIndex := make(map[string][]*shardEntry)
	for _, shard := range c.shards {
		if shard.State == ShardArchived {
			continue
		}
		tenantIndex[shard.Tenant] = insertTenantShard(tenantIndex[shard.Tenant], shard)
	}
	c.tenantIndex = tenantIndex

	c.stats.Compactions++
	c.stats.Tenants = len(tenantIndex)
	report.RemainingShards = c.stats.Shards
	report.RemainingTenants = len(tenantIndex)
	c.lastCompaction = report

	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *AuditIntegrityChain) LastCompaction() CompactReport {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastCompaction
}

// Stats reports the counters of the chain.
func (c *AuditIntegrityChain) Stats() Stats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats
}

// Snapshot exports a consistent JSON representation of the whole chain.
func (c *AuditIntegrityChain) Snapshot() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	snapshot := integrityChainSnapshot{
		Config:         c.cfg,
		Generation:     c.generation,
		Revision:       c.revision,
		Shards:         make([]shardEntry, 0, len(c.shards)),
		Entries:        make([]entryEntry, 0, len(c.entries)),
		Stats:          c.stats,
		LastCompaction: c.lastCompaction,
	}
	snapshot.Stats.Generation = c.generation
	snapshot.Stats.Revision = c.revision

	for _, shard := range c.shards {
		snapshot.Shards = append(snapshot.Shards, *shard)
	}
	sort.Slice(snapshot.Shards, func(i, j int) bool {
		return snapshot.Shards[i].ShardID < snapshot.Shards[j].ShardID
	})

	for _, entry := range c.entries {
		snapshot.Entries = append(snapshot.Entries, *entry)
	}
	sort.Slice(snapshot.Entries, func(i, j int) bool {
		if snapshot.Entries[i].ShardID != snapshot.Entries[j].ShardID {
			return snapshot.Entries[i].ShardID < snapshot.Entries[j].ShardID
		}
		return snapshot.Entries[i].Sequence < snapshot.Entries[j].Sequence
	})

	return marshalIntegrityChainSnapshot(snapshot)
}

// Restore validates and rebuilds a snapshot before atomically replacing the
// current chain. A rejected snapshot leaves the current chain untouched.
func (c *AuditIntegrityChain) Restore(data []byte) error {
	snapshot, err := parseIntegrityChainSnapshot(data)
	if err != nil {
		return err
	}
	restored, err := buildRestoredChain(snapshot)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = restored.cfg
	c.generation = restored.generation
	c.revision = restored.revision
	c.shards = restored.shards
	c.entries = restored.entries
	c.shardEntries = restored.shardEntries
	c.tenantIndex = restored.tenantIndex
	c.stats = restored.stats
	c.lastCompaction = restored.lastCompaction
	return nil
}

func (c *AuditIntegrityChain) advanceRevisionLocked() uint64 {
	c.revision++
	c.stats.Revision = c.revision
	return c.revision
}

func parseIntegrityChainSnapshot(data []byte) (*integrityChainSnapshot, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var snapshot integrityChainSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return &snapshot, nil
}

func buildRestoredChain(snapshot *integrityChainSnapshot) (*restoredChain, error) {
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Revision != snapshot.Revision {
		return nil, ErrBadSnapshot
	}

	shards := make(map[string]*shardEntry, len(snapshot.Shards))
	for index := range snapshot.Shards {
		shard := snapshot.Shards[index]
		if shard.ShardID == "" || shard.Tenant == "" || shard.Description == "" {
			return nil, ErrBadSnapshot
		}
		switch shard.State {
		case ShardOpen, ShardSealed, ShardArchived:
		default:
			return nil, ErrBadSnapshot
		}
		if shard.Generation == 0 || shard.Revision == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := shards[shard.ShardID]; exists {
			return nil, ErrBadSnapshot
		}
		if shard.State == ShardArchived {
			if !shard.Removed || shard.RemovedAt == 0 || shard.RemovedAt > snapshot.Generation {
				return nil, ErrBadSnapshot
			}
		}
		shardCopy := shard
		shards[shard.ShardID] = &shardCopy
	}

	entries := make(map[string]*entryEntry, len(snapshot.Entries))
	shardEntries := make(map[string][]*entryEntry)
	for index := range snapshot.Entries {
		entry := snapshot.Entries[index]
		if entry.EntryID == "" || entry.ShardID == "" || entry.Tenant == "" ||
			entry.Kind == "" || entry.Payload == "" || entry.Sequence == 0 || entry.Digest == "" ||
			entry.Generation == 0 || entry.Revision == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := entries[entry.EntryID]; exists {
			return nil, ErrBadSnapshot
		}
		shard, exists := shards[entry.ShardID]
		if !exists || shard.Tenant != entry.Tenant || shard.State == ShardArchived {
			return nil, ErrBadSnapshot
		}
		entryCopy := entry
		entries[entry.EntryID] = &entryCopy
		shardEntries[entry.ShardID] = append(shardEntries[entry.ShardID], &entryCopy)
	}

	tenantIndex := make(map[string][]*shardEntry)
	liveShards := 0
	openShards := 0
	sealedShards := 0
	liveEntries := 0

	for shardID, shard := range shards {
		if shard.State == ShardArchived {
			if len(shardEntries[shardID]) != 0 {
				return nil, ErrBadSnapshot
			}
			continue
		}

		liveShards++
		if shard.State == ShardOpen {
			openShards++
		} else {
			sealedShards++
		}

		chain := shardEntries[shardID]
		sort.Slice(chain, func(i, j int) bool {
			return chain[i].Sequence < chain[j].Sequence
		})
		if len(chain) != shard.EntryCount || len(chain) > snapshot.Config.MaxEntriesPerShard {
			return nil, ErrBadSnapshot
		}

		previousDigest := ""
		for position, entry := range chain {
			if entry.Sequence != uint64(position+1) {
				return nil, ErrBadSnapshot
			}
			expectedDigest := chainDigest(
				previousDigest,
				entry.ShardID,
				entry.Tenant,
				entry.EntryID,
				entry.Sequence,
				entry.Kind,
				entry.Payload,
			)
			if expectedDigest != entry.Digest {
				return nil, ErrBadSnapshot
			}
			previousDigest = entry.Digest
		}

		headDigest := previousDigest
		if shard.HeadDigest != headDigest {
			return nil, ErrBadSnapshot
		}
		if shard.State == ShardSealed && shard.SealedHead != headDigest {
			return nil, ErrBadSnapshot
		}

		tenantIndex[shard.Tenant] = insertTenantShard(tenantIndex[shard.Tenant], shard)
		liveEntries += len(chain)
	}

	if liveShards > snapshot.Config.MaxShards || liveEntries > snapshot.Config.MaxEntries ||
		liveEntries != len(entries) {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Created < uint64(liveShards) ||
		snapshot.Stats.Appends < uint64(liveEntries) ||
		snapshot.Stats.Seals < uint64(sealedShards) ||
		snapshot.Stats.Archived < uint64(countArchivedShards(shards)) ||
		snapshot.Stats.ReclaimedShards > snapshot.Stats.Archived {
		return nil, ErrBadSnapshot
	}

	snapshot.Stats.Shards = liveShards
	snapshot.Stats.OpenShards = openShards
	snapshot.Stats.SealedShards = sealedShards
	snapshot.Stats.Tenants = len(tenantIndex)
	snapshot.Stats.Entries = liveEntries
	snapshot.Stats.Generation = snapshot.Generation
	snapshot.Stats.Revision = snapshot.Revision

	return &restoredChain{
		cfg:            snapshot.Config,
		generation:     snapshot.Generation,
		revision:       snapshot.Revision,
		shards:         shards,
		entries:        entries,
		shardEntries:   shardEntries,
		tenantIndex:    tenantIndex,
		stats:          snapshot.Stats,
		lastCompaction: snapshot.LastCompaction,
	}, nil
}

func countArchivedShards(shards map[string]*shardEntry) int {
	count := 0
	for _, shard := range shards {
		if shard.State == ShardArchived {
			count++
		}
	}
	return count
}

// entryCapacityConflictError is returned when one append crosses both the
// per-shard and global entry budgets. It preserves either classification for
// callers that check the specific violated budget with errors.Is.
type entryCapacityConflictError struct {
	shardLimit  bool
	globalLimit bool
}

func (e *entryCapacityConflictError) Error() string {
	switch {
	case e.shardLimit && e.globalLimit:
		return "audit entry capacity reached: shard and global limits"
	case e.shardLimit:
		return ErrShardEntryCapacity.Error()
	default:
		return ErrEntryCapacity.Error()
	}
}

func (e *entryCapacityConflictError) Is(target error) bool {
	return (e.shardLimit && target == ErrShardEntryCapacity) ||
		(e.globalLimit && target == ErrEntryCapacity)
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxShards > 0 &&
		cfg.MaxEntriesPerShard > 0 &&
		cfg.MaxEntries > 0 &&
		cfg.RetentionGenerations > 0
}

// shardRecord renders the externally visible view of one shard.
func shardRecord(entry *shardEntry) ShardRecord {
	head := entry.HeadDigest
	if entry.State == ShardSealed {
		head = entry.SealedHead
	}
	return ShardRecord{
		ShardID:     entry.ShardID,
		Tenant:      entry.Tenant,
		Description: entry.Description,
		State:       entry.State,
		EntryCount:  entry.EntryCount,
		HeadDigest:  head,
		Revision:    entry.Revision,
		Generation:  entry.Generation,
	}
}

// entryRecord renders the externally visible view of one audit entry.
func entryRecord(entry *entryEntry) EntryRecord {
	return EntryRecord{
		EntryID:    entry.EntryID,
		ShardID:    entry.ShardID,
		Tenant:     entry.Tenant,
		Sequence:   entry.Sequence,
		Kind:       entry.Kind,
		Payload:    entry.Payload,
		Digest:     entry.Digest,
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

// insertTenantShard inserts one live shard pointer into a tenant's
// identifier-sorted index.
func insertTenantShard(indexed []*shardEntry, shard *shardEntry) []*shardEntry {
	position := sort.Search(len(indexed), func(index int) bool {
		return indexed[index].ShardID >= shard.ShardID
	})
	if position < len(indexed) && indexed[position].ShardID == shard.ShardID {
		return indexed
	}
	indexed = append(indexed, nil)
	copy(indexed[position+1:], indexed[position:])
	indexed[position] = shard
	return indexed
}

// removeTenantShard removes one shard pointer from a tenant's sorted index.
func removeTenantShard(indexed []*shardEntry, shardID string) []*shardEntry {
	position := sort.Search(len(indexed), func(index int) bool {
		return indexed[index].ShardID >= shardID
	})
	if position >= len(indexed) || indexed[position].ShardID != shardID {
		return indexed
	}
	return append(indexed[:position], indexed[position+1:]...)
}

// chainDigest renders the digest of one chained audit entry.
func chainDigest(previous, shardID, tenant, entryID string, sequence uint64, kind, payload string) string {
	hasher := sha256.New()
	fmt.Fprintf(hasher, "%s\x00%s\x00%s\x00%d\x00%s\x00%s\x00%s", previous, shardID, tenant, sequence, entryID, kind, payload)
	return hex.EncodeToString(hasher.Sum(nil))
}

// marshalIntegrityChainSnapshot encodes a snapshot.
func marshalIntegrityChainSnapshot(snapshot integrityChainSnapshot) ([]byte, error) {
	return json.Marshal(snapshot)
}
