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

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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
	// MaxShards caps the number of live shards. An archived shard releases its
	// slot immediately while its tombstone stays on the books.
	MaxShards int
	// MaxEntriesPerShard caps how many entries one shard may append.
	MaxEntriesPerShard int
	// MaxEntries caps the total number of live entries across every shard.
	MaxEntries int
	// RetentionGenerations is how many generations an archived shard stays
	// authoritative before it may be reclaimed.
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

// ShardRecord is the externally visible state of one shard. It carries the
// identifiers, the lifecycle state, the entry count and the chain head only.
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

// EntryRecord is the externally visible state of one audit entry. It carries
// the identifier, its position, the payload and the digest only.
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

// AuditIntegrityChain keeps the shard table, the per-shard entry chains, the
// entry identifier index and the tenant shard index coupled through one
// revision, one generation and one set of capacity budgets. A tenant listing
// resolves through the tenant index instead of walking every shard.
type AuditIntegrityChain struct {
	cfg            Config
	mu             sync.Mutex
	generation     uint64
	revision       uint64
	shards         map[string]*shardEntry
	entries        map[string]*entryEntry
	shardEntries   map[string][]*entryEntry
	tenantIndex    map[string][]string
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

// NewAuditIntegrityChain builds an empty integrity chain with the given
// bounds.
func NewAuditIntegrityChain(cfg Config) *AuditIntegrityChain {
	return &AuditIntegrityChain{
		cfg:          cfg,
		generation:   1,
		shards:       make(map[string]*shardEntry),
		entries:      make(map[string]*entryEntry),
		shardEntries: make(map[string][]*entryEntry),
		tenantIndex:  make(map[string][]string),
	}
}

// Config returns the bounds the chain was built with.
func (c *AuditIntegrityChain) Config() Config {
	return c.cfg
}

// Configure replaces the bounds of the chain. A degenerate configuration is
// rejected without changing the chain or its existing records. A new bound
// below the current usage never evicts a record.
func (c *AuditIntegrityChain) Configure(cfg Config) error {
	return errNotImplemented
}

// CreateShard installs one open shard at the current generation and inserts it
// into the tenant index. Empty identifiers, a duplicate shard identifier and a
// full shard table are rejected; a rejected shard changes nothing.
func (c *AuditIntegrityChain) CreateShard(spec ShardSpec) (ShardRecord, error) {
	return ShardRecord{}, errNotImplemented
}

// AppendEntry appends one entry to one open shard at the next sequence,
// advances the shard head and inserts the entry into the identifier index.
// Empty fields, an unknown, sealed or archived shard, a duplicate entry
// identifier, a full entry table and an exhausted per-shard entry budget are
// rejected.
func (c *AuditIntegrityChain) AppendEntry(spec EntrySpec) (EntryRecord, error) {
	return EntryRecord{}, errNotImplemented
}

// SealShard turns one open shard into the sealed state, freezes its head and
// advances the revision in the same critical section. Sealing the same shard
// concurrently must produce exactly one success; later arrivals return
// ErrShardSealed without changing counters. Unknown and archived shards are
// rejected.
func (c *AuditIntegrityChain) SealShard(shardID string) (ShardRecord, error) {
	return ShardRecord{}, errNotImplemented
}

// ArchiveShard turns one sealed shard into an archived tombstone, releases its
// entries and the shard slot, removes it from the tenant index and keeps the
// sealed head proof until the retention window is exhausted. Open, archived
// and unknown shards are rejected.
func (c *AuditIntegrityChain) ArchiveShard(shardID string) (ShardRecord, error) {
	return ShardRecord{}, errNotImplemented
}

// Shard reports one live shard without exposing the private record.
func (c *AuditIntegrityChain) Shard(shardID string) (ShardRecord, bool) {
	return ShardRecord{}, false
}

// Shards reports every live shard ordered by identifier.
func (c *AuditIntegrityChain) Shards() []ShardRecord {
	return nil
}

// ShardsByTenant reports every live shard of one tenant ordered by identifier
// through the tenant index.
func (c *AuditIntegrityChain) ShardsByTenant(tenant string) []ShardRecord {
	return nil
}

// ShardCount reports how many live shards the chain holds.
func (c *AuditIntegrityChain) ShardCount() int {
	return 0
}

// ShardCountByTenant reports how many live shards one tenant carries.
func (c *AuditIntegrityChain) ShardCountByTenant(tenant string) int {
	return 0
}

// TenantCount reports how many tenants have at least one live shard.
func (c *AuditIntegrityChain) TenantCount() int {
	return 0
}

// OpenShardCount reports how many live shards are still open.
func (c *AuditIntegrityChain) OpenShardCount() int {
	return 0
}

// SealedShardCount reports how many live shards are sealed.
func (c *AuditIntegrityChain) SealedShardCount() int {
	return 0
}

// Entry reports one live audit entry without exposing the private record.
func (c *AuditIntegrityChain) Entry(entryID string) (EntryRecord, bool) {
	return EntryRecord{}, false
}

// Entries reports every live entry of one shard ordered by sequence.
func (c *AuditIntegrityChain) Entries(shardID string) []EntryRecord {
	return nil
}

// EntryCount reports how many live entries the chain holds.
func (c *AuditIntegrityChain) EntryCount() int {
	return 0
}

// EntryCountByShard reports how many live entries one shard carries.
func (c *AuditIntegrityChain) EntryCountByShard(shardID string) int {
	return 0
}

// HeadDigest reports the frozen head of a sealed shard or the current head of
// an open shard.
func (c *AuditIntegrityChain) HeadDigest(shardID string) (string, bool) {
	return "", false
}

// VerifyShard recomputes the entry chain of one live shard and reports whether
// every digest and the shard head still match. Open and sealed shards can be
// verified; archived and unknown shards are rejected.
func (c *AuditIntegrityChain) VerifyShard(shardID string) (bool, error) {
	return false, errNotImplemented
}

// RotateGeneration advances the chain generation and returns the new value.
func (c *AuditIntegrityChain) RotateGeneration() uint64 {
	return 0
}

// Generation returns the current chain generation.
func (c *AuditIntegrityChain) Generation() uint64 {
	return 0
}

// Revision returns the chain wide revision that records are stamped with.
func (c *AuditIntegrityChain) Revision() uint64 {
	return 0
}

// Compact reclaims archived shard tombstones whose retention window is
// exhausted and rebuilds the tenant index from the live shards. Records inside
// their window must not be touched.
func (c *AuditIntegrityChain) Compact() (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *AuditIntegrityChain) LastCompaction() CompactReport {
	return CompactReport{}
}

// Stats reports the counters of the chain.
func (c *AuditIntegrityChain) Stats() Stats {
	return c.stats
}

// Snapshot exports the whole chain as opaque bytes.
func (c *AuditIntegrityChain) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole chain with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current shards,
// entries, indexes, revision, generation and counters stay untouched.
func (c *AuditIntegrityChain) Restore(data []byte) error {
	return errNotImplemented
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

// insertSortedID inserts one identifier into a sorted identifier slice.
func insertSortedID(ids []string, target string) []string {
	position := sort.SearchStrings(ids, target)
	if position < len(ids) && ids[position] == target {
		return ids
	}
	ids = append(ids, "")
	copy(ids[position+1:], ids[position:])
	ids[position] = target
	return ids
}

// removeSortedID removes one identifier from a sorted identifier slice.
func removeSortedID(ids []string, target string) []string {
	position := sort.SearchStrings(ids, target)
	if position >= len(ids) || ids[position] != target {
		return ids
	}
	return append(ids[:position], ids[position+1:]...)
}

// chainDigest renders the digest of one chained audit entry.
func chainDigest(previous, shardID, tenant, entryID string, sequence uint64, kind, payload string) string {
	hasher := sha256.New()
	fmt.Fprintf(hasher, "%s\x00%s\x00%s\x00%d\x00%s\x00%s\x00%s", previous, shardID, tenant, sequence, entryID, kind, payload)
	return hex.EncodeToString(hasher.Sum(nil))
}

// marshalIntegrityChainSnapshot encodes a snapshot.
func marshalIntegrityChainSnapshot(snap integrityChainSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
