package task

import (
	"errors"
	"hash/crc32"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Errors reported by the trust store.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrAnchorUnknown   = errors.New("trust anchor is not present")
	ErrAnchorExists    = errors.New("trust anchor is already present")
	ErrAnchorLimit     = errors.New("trust anchor capacity reached")
	ErrChainTooLong    = errors.New("chain exceeds the configured depth")
	ErrUnknownIssuer   = errors.New("chain does not reach a current anchor")
	ErrStaleGeneration = errors.New("anchor generation has moved on")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Chain decision reasons.
const (
	AnchorTrusted       = "trusted"
	AnchorUnknownIssuer = "unknown-issuer"
	AnchorStale         = "stale-generation"
)

// AnchorConfig bounds one trust store. MaxAnchors is how many anchors may be
// present, MaxChainDepth how long a chain may be, CacheCap how many chain
// verdicts may be cached, CacheBudget how many cached verdicts one compaction
// pass may inspect and SnapshotBudget how many cached verdicts one snapshot may
// carry.
type AnchorConfig struct {
	MaxAnchors     int
	MaxChainDepth  int
	CacheCap       int
	CacheBudget    int
	SnapshotBudget int
}

// AnchorRecord is the visible state of one present trust anchor. Reference is
// the opaque identifier of the anchor material.
type AnchorRecord struct {
	RootID     string
	Reference  string
	Generation uint64
	Chains     int64
}

// ChainQuery is one chain verification request. Chain lists the issuer chain
// from the leaf upwards and ends at the root that must be a present anchor.
type ChainQuery struct {
	Leaf       string
	Chain      []string
	Generation uint64
}

// ChainVerdict is the outcome of one chain verification. Generation is the
// anchor generation the decision was made under and Cached reports whether the
// decision came from the cache.
type ChainVerdict struct {
	Leaf       string
	Root       string
	Reason     string
	Trusted    bool
	Generation uint64
	Cached     bool
}

// AnchorLoad is the outcome of one bundle load.
type AnchorLoad struct {
	Loaded     int
	Retained   int
	Replaced   int
	Generation uint64
}

// CacheSweep is the outcome of one bounded cache compaction pass.
type CacheSweep struct {
	Examined   int
	Purged     int
	BudgetLeft int
	Generation uint64
}

// TrustAudit is a consistency read of the store.
type TrustAudit struct {
	Anchors    int
	Cached     int
	Trusted    int
	Orphans    int
	Agree      bool
	Generation uint64
}

// TrustStats counts the activity of one trust store.
type TrustStats struct {
	Anchors       int
	Cached        int
	Verifications int64
	Trusted       int64
	UnknownIssuer int64
	Stale         int64
	CacheHits     int64
	Additions     int64
	Removals      int64
	Loads         int64
	Purges        int64
	Rejected      int64
	Generation    uint64
}

// TrustStore arbitrates the trust anchor set, chain path decisions and the
// verdict cache that verification, reload and compaction share.
type TrustStore struct {
	cfg AnchorConfig

	mu         sync.Mutex
	generation uint64
	stats      TrustStats
	anchors    map[string]*anchorState
	cache      map[string]*cacheEntry
	cacheHead  *cacheEntry
	cacheTail  *cacheEntry
	cacheScan  *cacheEntry
}

type anchorState struct {
	reference  string
	generation uint64
	chains     int64
}

type cacheEntry struct {
	leaf       string
	root       string
	chain      string
	generation uint64
	prev       *cacheEntry
	next       *cacheEntry
}

// NewTrustStore builds an empty store with the given bounds. It starts at
// generation 1 with no anchors and an empty verdict cache.
func NewTrustStore(cfg AnchorConfig) *TrustStore {
	return &TrustStore{
		cfg:        cfg,
		generation: 1,
		stats:      TrustStats{Generation: 1},
		anchors:    make(map[string]*anchorState),
		cache:      make(map[string]*cacheEntry),
	}
}

func validConfig(cfg AnchorConfig) bool {
	return cfg.MaxAnchors > 0 && cfg.MaxChainDepth > 0 && cfg.CacheCap > 0 &&
		cfg.CacheBudget > 0 && cfg.SnapshotBudget > 0
}

func (s *TrustStore) advanceGeneration() {
	s.generation++
	if s.generation == 0 {
		s.generation = 1
	}
	s.stats.Generation = s.generation
	for _, anchor := range s.anchors {
		anchor.chains = 0
	}
}

func (s *TrustStore) linkCache(entry *cacheEntry) {
	entry.prev = s.cacheTail
	entry.next = nil
	if s.cacheTail == nil {
		s.cacheHead = entry
	} else {
		s.cacheTail.next = entry
	}
	s.cacheTail = entry
	s.cache[entry.leaf] = entry
	if anchor := s.anchors[entry.root]; anchor != nil {
		anchor.chains++
	}
}

// unlinkCache removes one entry from the map and list. Current-generation
// entries also adjust the per-anchor chain gauge.
func (s *TrustStore) unlinkCache(entry *cacheEntry) {
	if entry.prev == nil {
		s.cacheHead = entry.next
	} else {
		entry.prev.next = entry.next
	}
	if entry.next == nil {
		s.cacheTail = entry.prev
	} else {
		entry.next.prev = entry.prev
	}
	if s.cacheScan == entry {
		s.cacheScan = entry.next
	}
	delete(s.cache, entry.leaf)
	if entry.generation == s.generation {
		if anchor := s.anchors[entry.root]; anchor != nil && anchor.chains > 0 {
			anchor.chains--
		}
	}
	entry.prev = nil
	entry.next = nil
}

func (s *TrustStore) evictOldest() {
	if s.cacheHead != nil {
		s.unlinkCache(s.cacheHead)
		s.stats.Purges++
	}
}

func (s *TrustStore) anchorRecord(rootID string, anchor *anchorState) AnchorRecord {
	return AnchorRecord{
		RootID:     rootID,
		Reference:  anchor.reference,
		Generation: anchor.generation,
		Chains:     anchor.chains,
	}
}

func canonicalChain(chain []string) string {
	size := 0
	for _, id := range chain {
		size += len(strconv.Itoa(len(id))) + 1 + len(id)
	}
	var builder strings.Builder
	builder.Grow(size)
	for _, id := range chain {
		builder.WriteString(strconv.Itoa(len(id)))
		builder.WriteByte(':')
		builder.WriteString(id)
	}
	return builder.String()
}

func parseCanonicalChain(value string) ([]string, bool) {
	if value == "" {
		return nil, false
	}
	parts := make([]string, 0, 8)
	for offset := 0; offset < len(value); {
		colon := strings.IndexByte(value[offset:], ':')
		if colon <= 0 {
			return nil, false
		}
		length, err := strconv.Atoi(value[offset : offset+colon])
		if err != nil || length <= 0 {
			return nil, false
		}
		start := offset + colon + 1
		if length > len(value)-start {
			return nil, false
		}
		id := value[start : start+length]
		if id == "" {
			return nil, false
		}
		parts = append(parts, id)
		offset = start + length
	}
	return parts, true
}

func (s *TrustStore) currentCacheEntry(entry *cacheEntry) bool {
	if entry == nil || entry.generation != s.generation {
		return false
	}
	_, ok := s.anchors[entry.root]
	return ok
}

func (s *TrustStore) cacheVerdict(entry *cacheEntry) ChainVerdict {
	return ChainVerdict{
		Leaf:       entry.leaf,
		Root:       entry.root,
		Reason:     AnchorTrusted,
		Trusted:    true,
		Generation: entry.generation,
		Cached:     true,
	}
}

// Config returns the bounds the store was built with.
func (s *TrustStore) Config() AnchorConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Generation reports the current anchor generation.
func (s *TrustStore) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// Stats returns the counters of the store.
func (s *TrustStore) Stats() TrustStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := s.stats
	stats.Anchors = len(s.anchors)
	stats.Cached = len(s.cache)
	stats.Generation = s.generation
	return stats
}

// AnchorCount reports how many anchors are present.
func (s *TrustStore) AnchorCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.anchors)
}

// CachedChains reports how many chain verdicts the cache holds.
func (s *TrustStore) CachedChains() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.cache)
}

// ResidentBytes reports the resident size of the anchor table and the verdict
// cache.
func (s *TrustStore) ResidentBytes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	const anchorOverhead = 96
	const cacheOverhead = 112
	bytes := 0
	for rootID, anchor := range s.anchors {
		bytes += anchorOverhead + len(rootID) + len(anchor.reference)
	}
	for _, entry := range s.cache {
		bytes += cacheOverhead + len(entry.leaf) + len(entry.root) + len(entry.chain)
	}
	return bytes
}

// Anchor reports one present anchor.
func (s *TrustStore) Anchor(rootID string) (AnchorRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	anchor, ok := s.anchors[rootID]
	if !ok {
		return AnchorRecord{}, false
	}
	return s.anchorRecord(rootID, anchor), true
}

// Anchors reports every present anchor in ascending identifier order.
func (s *TrustStore) Anchors() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	roots := make([]string, 0, len(s.anchors))
	for rootID := range s.anchors {
		roots = append(roots, rootID)
	}
	sort.Strings(roots)
	return roots
}

// AddAnchor installs one trust anchor. Both identifiers must not be empty, the
// root must not already be present and the number of anchors must stay below
// MaxAnchors. A successful addition advances the generation and makes every
// cached verdict stale.
func (s *TrustStore) AddAnchor(rootID, reference string) (AnchorRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rootID == "" || reference == "" {
		s.stats.Rejected++
		return AnchorRecord{}, ErrInvalidArgument
	}
	if _, ok := s.anchors[rootID]; ok {
		s.stats.Rejected++
		return AnchorRecord{}, ErrAnchorExists
	}
	if len(s.anchors) >= s.cfg.MaxAnchors {
		s.stats.Rejected++
		return AnchorRecord{}, ErrAnchorLimit
	}

	s.advanceGeneration()
	anchor := &anchorState{
		reference:  reference,
		generation: s.generation,
	}
	s.anchors[rootID] = anchor
	s.stats.Additions++
	return s.anchorRecord(rootID, anchor), nil
}

// LoadBundle replaces the whole anchor set with one bundle atomically. Every
// identifier must not be empty, duplicates are rejected, and the bundle must not
// exceed MaxAnchors. A successful load advances the generation and makes every
// cached verdict stale.
func (s *TrustStore) LoadBundle(references []string) (AnchorLoad, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(references) > s.cfg.MaxAnchors {
		s.stats.Rejected++
		return AnchorLoad{}, ErrAnchorLimit
	}
	seen := make(map[string]struct{}, len(references))
	for _, rootID := range references {
		if rootID == "" {
			s.stats.Rejected++
			return AnchorLoad{}, ErrInvalidArgument
		}
		if _, ok := seen[rootID]; ok {
			s.stats.Rejected++
			return AnchorLoad{}, ErrInvalidArgument
		}
		seen[rootID] = struct{}{}
	}

	retained := 0
	for rootID := range seen {
		if _, ok := s.anchors[rootID]; ok {
			retained++
		}
	}
	replaced := len(s.anchors) - retained

	s.advanceGeneration()
	next := make(map[string]*anchorState, len(references))
	for _, rootID := range references {
		next[rootID] = &anchorState{
			reference:  rootID,
			generation: s.generation,
		}
	}
	s.anchors = next
	s.stats.Loads++
	return AnchorLoad{
		Loaded:     len(references),
		Retained:   retained,
		Replaced:   replaced,
		Generation: s.generation,
	}, nil
}

// RemoveAnchor retires one present anchor. A successful removal advances the
// generation, releases the anchor slot and makes every cached verdict stale.
func (s *TrustStore) RemoveAnchor(rootID string) (AnchorRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rootID == "" {
		s.stats.Rejected++
		return AnchorRecord{}, ErrInvalidArgument
	}
	anchor, ok := s.anchors[rootID]
	if !ok {
		s.stats.Rejected++
		return AnchorRecord{}, ErrAnchorUnknown
	}
	record := s.anchorRecord(rootID, anchor)
	s.advanceGeneration()
	delete(s.anchors, rootID)
	s.stats.Removals++
	return record, nil
}

// VerifyChain decides one chain against the current anchor set. The supplied
// generation must equal the current anchor generation; a request pinned to an
// older generation is rejected as stale. An empty leaf or an empty chain is
// rejected as invalid. A chain longer than MaxChainDepth is rejected, and a
// chain that does not end at a present anchor is reported as an unknown issuer.
// A trusted decision is cached for the same leaf, chain and generation and is
// reused only while the generation still matches.
func (s *TrustStore) VerifyChain(leaf string, chain []string, generation uint64) (ChainVerdict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.stats.Verifications++
	root := ""
	if len(chain) > 0 {
		root = chain[len(chain)-1]
	}
	if generation != s.generation {
		s.stats.Stale++
		s.stats.Rejected++
		return ChainVerdict{
			Leaf:       leaf,
			Root:       root,
			Reason:     AnchorStale,
			Generation: s.generation,
		}, ErrStaleGeneration
	}
	if leaf == "" || len(chain) == 0 {
		s.stats.Rejected++
		return ChainVerdict{Leaf: leaf, Root: root, Generation: s.generation}, ErrInvalidArgument
	}
	for _, id := range chain {
		if id == "" {
			s.stats.Rejected++
			return ChainVerdict{Leaf: leaf, Root: root, Generation: s.generation}, ErrInvalidArgument
		}
	}
	if len(chain) > s.cfg.MaxChainDepth {
		s.stats.Rejected++
		return ChainVerdict{Leaf: leaf, Root: root, Generation: s.generation}, ErrChainTooLong
	}

	chainKey := canonicalChain(chain)
	if entry, ok := s.cache[leaf]; ok && entry.generation == s.generation && entry.chain == chainKey {
		if _, anchorPresent := s.anchors[entry.root]; anchorPresent {
			s.stats.Trusted++
			s.stats.CacheHits++
			return s.cacheVerdict(entry), nil
		}
	}

	if _, ok := s.anchors[root]; !ok {
		if entry, held := s.cache[leaf]; held && entry.generation != s.generation {
			s.unlinkCache(entry)
		}
		s.stats.UnknownIssuer++
		s.stats.Rejected++
		return ChainVerdict{
			Leaf:       leaf,
			Root:       root,
			Reason:     AnchorUnknownIssuer,
			Generation: s.generation,
		}, ErrUnknownIssuer
	}

	if entry, held := s.cache[leaf]; held {
		s.unlinkCache(entry)
	}
	for s.cfg.CacheCap > 0 && len(s.cache) >= s.cfg.CacheCap {
		s.evictOldest()
	}
	if s.cfg.CacheCap > 0 {
		s.linkCache(&cacheEntry{
			leaf:       leaf,
			root:       root,
			chain:      chainKey,
			generation: s.generation,
		})
	}
	s.stats.Trusted++
	return ChainVerdict{
		Leaf:       leaf,
		Root:       root,
		Reason:     AnchorTrusted,
		Trusted:    true,
		Generation: s.generation,
	}, nil
}

// VerifyBatch decides every query in order and stops at the first rejected
// query, returning the verdicts produced so far together with that error.
func (s *TrustStore) VerifyBatch(queries []ChainQuery) ([]ChainVerdict, error) {
	verdicts := make([]ChainVerdict, 0, len(queries))
	for _, query := range queries {
		verdict, err := s.VerifyChain(query.Leaf, query.Chain, query.Generation)
		verdicts = append(verdicts, verdict)
		if err != nil {
			return verdicts, err
		}
	}
	return verdicts, nil
}

// CachedVerdict reports the verdict cached for one leaf.
func (s *TrustStore) CachedVerdict(leaf string) (ChainVerdict, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.cache[leaf]
	if !ok {
		return ChainVerdict{}, false
	}
	return s.cacheVerdict(entry), true
}

// PurgeChain drops the verdict cached for one leaf and reports whether one was
// held.
func (s *TrustStore) PurgeChain(leaf string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if leaf == "" {
		s.stats.Rejected++
		return false, ErrInvalidArgument
	}
	entry, ok := s.cache[leaf]
	if !ok {
		return false, nil
	}
	s.unlinkCache(entry)
	s.stats.Purges++
	return true, nil
}

// CompactCache inspects at most CacheBudget cached verdicts and drops the ones
// that were decided under an older anchor generation. A pass that drops nothing
// leaves the generation unchanged.
func (s *TrustStore) CompactCache() (CacheSweep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	budget := s.cfg.CacheBudget
	if budget <= 0 {
		return CacheSweep{}, ErrInvalidArgument
	}
	report := CacheSweep{Generation: s.generation}
	entry := s.cacheScan
	if entry == nil {
		entry = s.cacheHead
	}
	for report.Examined < budget && entry != nil {
		next := entry.next
		report.Examined++
		if !s.currentCacheEntry(entry) {
			s.unlinkCache(entry)
			report.Purged++
		}
		entry = next
	}
	s.cacheScan = entry
	if s.cacheScan == nil {
		s.cacheScan = s.cacheHead
	}
	s.stats.Purges += int64(report.Purged)
	report.BudgetLeft = budget - report.Examined
	return report, nil
}

// Audit reports whether the anchor table and the verdict cache agree. Orphans
// counts cached verdicts decided under an older anchor generation.
func (s *TrustStore) Audit() (TrustAudit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	audit := TrustAudit{
		Anchors:    len(s.anchors),
		Cached:     len(s.cache),
		Generation: s.generation,
	}
	cachedByRoot := make(map[string]int64, len(s.anchors))
	for _, entry := range s.cache {
		if entry.generation != s.generation {
			audit.Orphans++
			continue
		}
		_, ok := s.anchors[entry.root]
		if !ok {
			audit.Orphans++
			continue
		}
		parts, ok := parseCanonicalChain(entry.chain)
		if !ok || len(parts) == 0 || len(parts) > s.cfg.MaxChainDepth || parts[len(parts)-1] != entry.root {
			audit.Orphans++
			continue
		}
		audit.Trusted++
		cachedByRoot[entry.root]++
	}
	audit.Agree = audit.Orphans == 0
	for rootID, anchor := range s.anchors {
		if cachedByRoot[rootID] != anchor.chains {
			audit.Agree = false
			break
		}
	}
	return audit, nil
}

// Configure replaces the bounds without touching anchors, generations or cached
// verdicts. Every bound must be positive and the new bounds must be able to hold
// the anchors already present. A successful configuration advances the
// generation.
func (s *TrustStore) Configure(cfg AnchorConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validConfig(cfg) || cfg.MaxAnchors < len(s.anchors) {
		s.stats.Rejected++
		return ErrInvalidArgument
	}
	s.advanceGeneration()
	s.cfg = cfg
	for len(s.cache) > s.cfg.CacheCap {
		s.evictOldest()
	}
	return nil
}

// Snapshot exports the store as opaque bytes. At most SnapshotBudget cached
// verdicts are carried in one payload.
func (s *TrustStore) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validConfig(s.cfg) {
		s.stats.Rejected++
		return nil, ErrInvalidArgument
	}
	budget := s.cfg.SnapshotBudget
	if budget > s.cfg.CacheCap {
		budget = s.cfg.CacheCap
	}
	selected := make([]*cacheEntry, 0, budget)
	for entry := s.cacheHead; entry != nil && len(selected) < budget; entry = entry.next {
		if s.currentCacheEntry(entry) {
			selected = append(selected, entry)
		}
	}
	roots := make([]string, 0, len(s.anchors))
	for rootID := range s.anchors {
		roots = append(roots, rootID)
	}
	sort.Strings(roots)

	size := len(snapshotMagic) + 8 + 5*8 + 10*8 + 4 + 4 + 8
	for _, rootID := range roots {
		anchor := s.anchors[rootID]
		size += 4 + len(rootID) + 4 + len(anchor.reference) + 8
	}
	for _, entry := range selected {
		size += 4 + len(entry.leaf) + 4 + len(entry.root) + 4 + len(entry.chain) + 8
	}
	data := make([]byte, 0, size)
	data = append(data, snapshotMagic...)
	data = appendUint64(data, s.generation)
	data = appendUint64(data, uint64(s.cfg.MaxAnchors))
	data = appendUint64(data, uint64(s.cfg.MaxChainDepth))
	data = appendUint64(data, uint64(s.cfg.CacheCap))
	data = appendUint64(data, uint64(s.cfg.CacheBudget))
	data = appendUint64(data, uint64(s.cfg.SnapshotBudget))
	data = appendUint64(data, uint64(s.stats.Verifications))
	data = appendUint64(data, uint64(s.stats.Trusted))
	data = appendUint64(data, uint64(s.stats.UnknownIssuer))
	data = appendUint64(data, uint64(s.stats.Stale))
	data = appendUint64(data, uint64(s.stats.CacheHits))
	data = appendUint64(data, uint64(s.stats.Additions))
	data = appendUint64(data, uint64(s.stats.Removals))
	data = appendUint64(data, uint64(s.stats.Loads))
	data = appendUint64(data, uint64(s.stats.Purges))
	data = appendUint64(data, uint64(s.stats.Rejected))

	if len(roots) > math.MaxUint32 {
		return nil, ErrInvalidArgument
	}
	data = appendUint32(data, uint32(len(roots)))
	for _, rootID := range roots {
		anchor := s.anchors[rootID]
		var err error
		data, err = appendSnapshotString(data, rootID)
		if err != nil {
			return nil, err
		}
		data, err = appendSnapshotString(data, anchor.reference)
		if err != nil {
			return nil, err
		}
		data = appendUint64(data, anchor.generation)
	}

	if len(selected) > math.MaxUint32 {
		return nil, ErrInvalidArgument
	}
	data = appendUint32(data, uint32(len(selected)))
	for _, entry := range selected {
		var err error
		data, err = appendSnapshotString(data, entry.leaf)
		if err != nil {
			return nil, err
		}
		data, err = appendSnapshotString(data, entry.root)
		if err != nil {
			return nil, err
		}
		data, err = appendSnapshotString(data, entry.chain)
		if err != nil {
			return nil, err
		}
		data = appendUint64(data, entry.generation)
	}
	data = appendUint64(data, snapshotChecksum(data))
	return data, nil
}

// Restore replaces the whole store state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (s *TrustStore) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = state.cfg
	s.generation = state.generation
	s.stats = state.stats
	s.anchors = state.anchors
	s.cache = state.cache
	s.cacheHead = state.cacheHead
	s.cacheTail = state.cacheTail
	s.cacheScan = state.cacheHead
	return nil
}

const snapshotMagic = "TAUTHSN1"

func appendUint32(dst []byte, value uint32) []byte {
	return append(dst, byte(value), byte(value>>8), byte(value>>16), byte(value>>24))
}

func appendUint64(dst []byte, value uint64) []byte {
	return append(dst,
		byte(value), byte(value>>8), byte(value>>16), byte(value>>24),
		byte(value>>32), byte(value>>40), byte(value>>48), byte(value>>56))
}

func appendSnapshotString(dst []byte, value string) ([]byte, error) {
	if len(value) > math.MaxUint32 {
		return nil, ErrInvalidArgument
	}
	dst = appendUint32(dst, uint32(len(value)))
	return append(dst, value...), nil
}

func snapshotChecksum(data []byte) uint64 {
	return uint64(crc32.ChecksumIEEE(data))
}

func loadUint64(data []byte) uint64 {
	var value uint64
	for index := 0; index < 8; index++ {
		value |= uint64(data[index]) << uint(index*8)
	}
	return value
}

type snapshotReader struct {
	data   []byte
	offset int
}

func (r *snapshotReader) uint32() (uint32, error) {
	if r.offset > len(r.data)-4 {
		return 0, ErrBadSnapshot
	}
	value := uint64(r.data[r.offset]) | uint64(r.data[r.offset+1])<<8 |
		uint64(r.data[r.offset+2])<<16 | uint64(r.data[r.offset+3])<<24
	r.offset += 4
	return uint32(value), nil
}

func (r *snapshotReader) uint64() (uint64, error) {
	if r.offset > len(r.data)-8 {
		return 0, ErrBadSnapshot
	}
	var value uint64
	for shift := uint(0); shift < 64; shift += 8 {
		value |= uint64(r.data[r.offset+int(shift/8)]) << shift
	}
	r.offset += 8
	return value, nil
}

func (r *snapshotReader) string() (string, error) {
	length, err := r.uint32()
	if err != nil {
		return "", err
	}
	if uint64(length) > uint64(len(r.data)-r.offset) {
		return "", ErrBadSnapshot
	}
	value := string(r.data[r.offset : r.offset+int(length)])
	r.offset += int(length)
	return value, nil
}

func snapshotPositiveInt(value uint64) (int, bool) {
	if value == 0 || value > uint64(math.MaxInt) {
		return 0, false
	}
	return int(value), true
}

type restoredState struct {
	cfg        AnchorConfig
	generation uint64
	stats      TrustStats
	anchors    map[string]*anchorState
	cache      map[string]*cacheEntry
	cacheHead  *cacheEntry
	cacheTail  *cacheEntry
}

func decodeSnapshot(data []byte) (*restoredState, error) {
	if len(data) < len(snapshotMagic)+8+8 || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	body := data[len(snapshotMagic) : len(data)-8]
	if snapshotChecksum(data[:len(data)-8]) != loadUint64(data[len(data)-8:]) {
		return nil, ErrBadSnapshot
	}
	reader := &snapshotReader{data: body}
	generation, err := reader.uint64()
	if err != nil || generation == 0 {
		return nil, ErrBadSnapshot
	}
	var cfg AnchorConfig
	fields := []*int{&cfg.MaxAnchors, &cfg.MaxChainDepth, &cfg.CacheCap, &cfg.CacheBudget, &cfg.SnapshotBudget}
	for _, field := range fields {
		value, err := reader.uint64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		parsed, ok := snapshotPositiveInt(value)
		if !ok {
			return nil, ErrBadSnapshot
		}
		*field = parsed
	}
	if !validConfig(cfg) {
		return nil, ErrBadSnapshot
	}

	counters := make([]int64, 10)
	for index := range counters {
		value, err := reader.uint64()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		counters[index] = int64(value)
	}

	anchorCount, err := reader.uint32()
	if err != nil || int(anchorCount) > cfg.MaxAnchors {
		return nil, ErrBadSnapshot
	}
	if int(anchorCount) > (len(body)-reader.offset)/16 {
		return nil, ErrBadSnapshot
	}
	anchors := make(map[string]*anchorState, int(anchorCount))
	for index := 0; index < int(anchorCount); index++ {
		rootID, err := reader.string()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		reference, err := reader.string()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		anchorGeneration, err := reader.uint64()
		if err != nil || rootID == "" || reference == "" || anchorGeneration == 0 || anchorGeneration > generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := anchors[rootID]; exists {
			return nil, ErrBadSnapshot
		}
		anchors[rootID] = &anchorState{reference: reference, generation: anchorGeneration}
	}

	cacheCount, err := reader.uint32()
	if err != nil || int(cacheCount) > cfg.CacheCap || int(cacheCount) > cfg.SnapshotBudget {
		return nil, ErrBadSnapshot
	}
	if int(cacheCount) > (len(body)-reader.offset)/12 {
		return nil, ErrBadSnapshot
	}
	cache := make(map[string]*cacheEntry, int(cacheCount))
	var head, tail *cacheEntry
	seenLeaves := make(map[string]struct{}, int(cacheCount))
	for index := 0; index < int(cacheCount); index++ {
		leaf, err := reader.string()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		root, err := reader.string()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		chain, err := reader.string()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		entryGeneration, err := reader.uint64()
		if err != nil || leaf == "" || root == "" || chain == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := seenLeaves[leaf]; exists {
			return nil, ErrBadSnapshot
		}
		seenLeaves[leaf] = struct{}{}
		if entryGeneration != generation {
			continue
		}
		anchor, present := anchors[root]
		if !present {
			continue
		}
		parts, valid := parseCanonicalChain(chain)
		if !valid || len(parts) == 0 || len(parts) > cfg.MaxChainDepth || parts[len(parts)-1] != root {
			continue
		}
		entry := &cacheEntry{
			leaf:       leaf,
			root:       root,
			chain:      chain,
			generation: entryGeneration,
			prev:       tail,
		}
		if tail == nil {
			head = entry
		} else {
			tail.next = entry
		}
		tail = entry
		cache[leaf] = entry
		anchor.chains++
	}
	if reader.offset != len(body) {
		return nil, ErrBadSnapshot
	}

	stats := TrustStats{
		Anchors:       len(anchors),
		Cached:        len(cache),
		Verifications: counters[0],
		Trusted:       counters[1],
		UnknownIssuer: counters[2],
		Stale:         counters[3],
		CacheHits:     counters[4],
		Additions:     counters[5],
		Removals:      counters[6],
		Loads:         counters[7],
		Purges:        counters[8],
		Rejected:      counters[9],
		Generation:    generation,
	}
	return &restoredState{
		cfg:        cfg,
		generation: generation,
		stats:      stats,
		anchors:    anchors,
		cache:      cache,
		cacheHead:  head,
		cacheTail:  tail,
	}, nil
}
