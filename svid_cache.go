package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unsafe"
)

var (
	ErrInvalidArgument     = errors.New("invalid argument")
	ErrRegistrationUnknown = errors.New("registration does not exist")
	ErrRegistrationExists  = errors.New("registration already exists")
	ErrEntryLimit          = errors.New("registration capacity reached")
	ErrDomainLimit         = errors.New("trust domain capacity reached")
	ErrSelectorMismatch    = errors.New("selectors do not match the registration")
	ErrSVIDUnknown         = errors.New("SVID is not cached")
	ErrSVIDExpired         = errors.New("SVID has expired")
	ErrBadSnapshot         = errors.New("malformed snapshot")
)

const (
	SVIDLive    = "live"
	SVIDExpired = "expired"
)

const (
	SVIDAccepted         = "accepted"
	SVIDExpiredReason    = "expired"
	SVIDRegistrationGone = "registration-missing"
)

const (
	snapshotMagic   = "GSB-SVID-CACHE"
	snapshotVersion = 1
)

type BundleConfig struct {
	MaxEntries   int
	SVIDTTL      int
	TrustDomains int
	ExpireBudget int
}

type RegistrationRecord struct {
	EntryID     string
	TrustDomain string
	Path        string
	Selectors   []string
	Round       uint64
}

type SVIDRecord struct {
	SVIDID       string
	EntryID      string
	TrustDomain  string
	IssuedRound  uint64
	ExpiresRound uint64
	State        string
}

type FetchQuery struct {
	SPIFFEID  string
	Selectors []string
}

type SVIDVerdict struct {
	SVIDID      string
	EntryID     string
	TrustDomain string
	Reason      string
	Accepted    bool
	Round       uint64
}

type RoundReport struct {
	Round      uint64
	Generation uint64
}

type ExpireReport struct {
	Round      uint64
	Examined   int
	Expired    int
	BudgetLeft int
	Generation uint64
}

type BundleAudit struct {
	Entries    int
	Domains    int
	Cached     int
	Orphans    int
	Agree      bool
	Generation uint64
	Round      uint64
}

type BundleStats struct {
	Entries         int
	Domains         int
	Cached          int
	Fetches         int64
	Hits            int64
	Misses          int64
	Issued          int64
	Validations     int64
	Accepted        int64
	Expired         int64
	Rejected        int64
	Renewals        int64
	Registrations   int64
	Deregistrations int64
	Generation      uint64
	Round           uint64
}

type entryState struct {
	record RegistrationRecord
	svid   *svidState
}

type svidState struct {
	record SVIDRecord
	entry  *entryState
	node   *expiryNode
}

type expiryNode struct {
	svidID   string
	expires  uint64
	bucket   *expiryBucket
	position int
}

type expiryBucket struct {
	expires   uint64
	nodes     []*expiryNode
	roundNode *expiryRoundNode
}

type expiryRoundNode struct {
	expires uint64
	index   int
}

type expiryRoundHeap []*expiryRoundNode

func (h expiryRoundHeap) Len() int { return len(h) }

func (h expiryRoundHeap) Less(i, j int) bool {
	return h[i].expires < h[j].expires
}

func (h expiryRoundHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *expiryRoundHeap) Push(value any) {
	node := value.(*expiryRoundNode)
	node.index = len(*h)
	*h = append(*h, node)
}

func (h *expiryRoundHeap) Pop() any {
	old := *h
	n := len(old)
	node := old[n-1]
	old[n-1] = nil
	node.index = -1
	*h = old[:n-1]
	return node
}

type snapshotDTO struct {
	Magic        string               `json:"magic"`
	Version      int                  `json:"version"`
	Config       BundleConfig         `json:"config"`
	Generation   uint64               `json:"generation"`
	Round        uint64               `json:"round"`
	SVIDSequence uint64               `json:"svid_sequence"`
	Stats        BundleStats          `json:"stats"`
	Entries      []RegistrationRecord `json:"entries"`
	SVIDs        []SVIDRecord         `json:"svids"`
	Revoked      []SVIDRecord         `json:"revoked"`
}

type IdentityBundle struct {
	cfg BundleConfig

	mu           sync.Mutex
	generation   uint64
	round        uint64
	svidSequence uint64
	stats        BundleStats

	entries       map[string]int
	slots         []*entryState
	freeSlots     []int
	domainCounts  map[string]int
	selectorIndex map[string][]int
	svids         map[string]*svidState
	expiryBuckets map[uint64]*expiryBucket
	expiryRounds  expiryRoundHeap
	revoked       map[string]SVIDRecord
}

func NewIdentityBundle(cfg BundleConfig) *IdentityBundle {
	return &IdentityBundle{
		cfg:           cfg,
		generation:    1,
		stats:         BundleStats{Generation: 1},
		entries:       make(map[string]int),
		domainCounts:  make(map[string]int),
		selectorIndex: make(map[string][]int),
		svids:         make(map[string]*svidState),
		expiryBuckets: make(map[uint64]*expiryBucket),
		expiryRounds:  make(expiryRoundHeap, 0),
		revoked:       make(map[string]SVIDRecord),
	}
}

func (b *IdentityBundle) Config() BundleConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

func (b *IdentityBundle) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

func (b *IdentityBundle) Round() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.round
}

func (b *IdentityBundle) Stats() BundleStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

func (b *IdentityBundle) RegistrationCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.entries)
}

func (b *IdentityBundle) CachedCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.svids)
}

func (b *IdentityBundle) ResidentBytes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.residentBytesLocked()
}

func (b *IdentityBundle) Registration(entryID string) (RegistrationRecord, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	slot, ok := b.entries[entryID]
	if !ok || slot < 0 || slot >= len(b.slots) || b.slots[slot] == nil {
		return RegistrationRecord{}, false
	}
	return cloneRegistration(b.slots[slot].record), true
}

func (b *IdentityBundle) Registrations() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.entries))
	for entryID := range b.entries {
		ids = append(ids, entryID)
	}
	sort.Strings(ids)
	return ids
}

func (b *IdentityBundle) SVID(svidID string) (SVIDRecord, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	state, ok := b.svids[svidID]
	if !ok {
		return SVIDRecord{}, false
	}
	record := state.record
	if b.round >= record.ExpiresRound {
		record.State = SVIDExpired
	} else {
		record.State = SVIDLive
	}
	return record, true
}

func (b *IdentityBundle) Domains() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	domains := make([]string, 0, len(b.domainCounts))
	for domain, count := range b.domainCounts {
		if count > 0 {
			domains = append(domains, domain)
		}
	}
	sort.Strings(domains)
	return domains
}

func (b *IdentityBundle) Register(spiffeID string, selectors []string) (RegistrationRecord, error) {
	domain, path, err := parseSPIFFEID(spiffeID)
	if err != nil {
		return RegistrationRecord{}, err
	}
	if err := validateSelectors(selectors); err != nil {
		return RegistrationRecord{}, err
	}
	copiedSelectors := append([]string(nil), selectors...)
	indexedSelectors := uniqueSelectors(copiedSelectors)

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.entries[spiffeID]; exists {
		return RegistrationRecord{}, ErrRegistrationExists
	}
	if b.domainCounts[domain] == 0 && len(b.domainCounts) >= b.cfg.TrustDomains {
		return RegistrationRecord{}, ErrDomainLimit
	}
	if len(b.entries) >= b.cfg.MaxEntries {
		return RegistrationRecord{}, ErrEntryLimit
	}

	slot := b.allocateSlotLocked()
	record := RegistrationRecord{
		EntryID:     spiffeID,
		TrustDomain: domain,
		Path:        path,
		Selectors:   copiedSelectors,
		Round:       b.round,
	}
	entry := &entryState{record: record}
	b.slots[slot] = entry
	b.entries[spiffeID] = slot
	b.domainCounts[domain]++
	for _, selector := range indexedSelectors {
		b.selectorIndex[selector] = append(b.selectorIndex[selector], slot)
	}

	b.stats.Registrations++
	b.advanceGenerationLocked()
	b.syncStatsLocked()
	return cloneRegistration(record), nil
}

func (b *IdentityBundle) Deregister(spiffeID string) (RegistrationRecord, error) {
	if spiffeID == "" {
		return RegistrationRecord{}, ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	slot, ok := b.entries[spiffeID]
	if !ok || slot < 0 || slot >= len(b.slots) || b.slots[slot] == nil {
		return RegistrationRecord{}, ErrRegistrationUnknown
	}
	entry := b.slots[slot]
	record := entry.record

	if entry.svid != nil {
		b.revoked[entry.svid.record.SVIDID] = entry.svid.record
		b.discardSVIDLocked(entry.svid)
	}
	for _, selector := range uniqueSelectors(record.Selectors) {
		removeSlotFromPosting(b.selectorIndex, selector, slot)
	}

	delete(b.entries, spiffeID)
	b.slots[slot] = nil
	b.freeSlots = append(b.freeSlots, slot)
	b.domainCounts[record.TrustDomain]--
	if b.domainCounts[record.TrustDomain] <= 0 {
		delete(b.domainCounts, record.TrustDomain)
	}

	b.stats.Deregistrations++
	b.advanceGenerationLocked()
	b.syncStatsLocked()
	return cloneRegistration(record), nil
}

func (b *IdentityBundle) Match(selectors []string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(selectors) == 0 {
		return nil
	}

	var candidates map[int]struct{}
	for _, selector := range selectors {
		posting, ok := b.selectorIndex[selector]
		if !ok || len(posting) == 0 {
			return nil
		}
		if candidates == nil {
			candidates = make(map[int]struct{}, len(posting))
			for _, slot := range posting {
				candidates[slot] = struct{}{}
			}
			continue
		}
		intersection := make(map[int]struct{}, len(candidates))
		for _, slot := range posting {
			if _, ok := candidates[slot]; ok {
				intersection[slot] = struct{}{}
			}
		}
		candidates = intersection
		if len(candidates) == 0 {
			return nil
		}
	}

	ids := make([]string, 0, len(candidates))
	for slot := range candidates {
		if slot >= 0 && slot < len(b.slots) && b.slots[slot] != nil {
			ids = append(ids, b.slots[slot].record.EntryID)
		}
	}
	sort.Strings(ids)
	return ids
}

func (b *IdentityBundle) Fetch(spiffeID string, selectors []string) (SVIDRecord, error) {
	if spiffeID == "" {
		return SVIDRecord{}, ErrInvalidArgument
	}
	if err := validateSelectors(selectors); err != nil {
		return SVIDRecord{}, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	slot, ok := b.entries[spiffeID]
	if !ok || slot < 0 || slot >= len(b.slots) || b.slots[slot] == nil {
		return SVIDRecord{}, ErrRegistrationUnknown
	}
	entry := b.slots[slot]
	if !selectorsContain(entry.record.Selectors, selectors) {
		return SVIDRecord{}, ErrSelectorMismatch
	}

	b.stats.Fetches++
	if current := entry.svid; current != nil {
		record := current.record
		if current.entry == entry &&
			b.svids[record.SVIDID] == current &&
			record.State == SVIDLive &&
			b.round < record.ExpiresRound {
			b.stats.Hits++
			b.syncStatsLocked()
			return record, nil
		}

		expired := b.round >= record.ExpiresRound
		b.discardSVIDLocked(current)
		b.stats.Misses++
		if expired {
			b.stats.Expired++
		}
	} else {
		b.stats.Misses++
	}

	record := b.issueSVIDLocked(entry)
	b.stats.Issued++
	b.syncStatsLocked()
	return record, nil
}

func (b *IdentityBundle) FetchBatch(queries []FetchQuery) ([]SVIDRecord, error) {
	records := make([]SVIDRecord, 0, len(queries))
	for _, query := range queries {
		record, err := b.Fetch(query.SPIFFEID, query.Selectors)
		if err != nil {
			return records, err
		}
		records = append(records, record)
	}
	return records, nil
}

func (b *IdentityBundle) Validate(svidID string) (SVIDVerdict, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if state, ok := b.svids[svidID]; ok {
		record := state.record
		verdict := SVIDVerdict{
			SVIDID:      record.SVIDID,
			EntryID:     record.EntryID,
			TrustDomain: record.TrustDomain,
			Round:       b.round,
		}
		b.stats.Validations++

		slot, exists := b.entries[record.EntryID]
		entryPresent := exists && slot >= 0 && slot < len(b.slots) && b.slots[slot] != nil
		entry := (*entryState)(nil)
		if entryPresent {
			entry = b.slots[slot]
		}
		if !entryPresent || entry != state.entry || entry.svid != state {
			b.stats.Rejected++
			verdict.Accepted = false
			verdict.Reason = SVIDRegistrationGone
			return verdict, nil
		}
		if b.round >= record.ExpiresRound {
			b.stats.Rejected++
			verdict.Accepted = false
			verdict.Reason = SVIDExpiredReason
			return verdict, nil
		}

		b.stats.Accepted++
		verdict.Accepted = true
		verdict.Reason = SVIDAccepted
		return verdict, nil
	}

	if record, ok := b.revoked[svidID]; ok {
		b.stats.Validations++
		b.stats.Rejected++
		return SVIDVerdict{
			SVIDID:      record.SVIDID,
			EntryID:     record.EntryID,
			TrustDomain: record.TrustDomain,
			Reason:      SVIDRegistrationGone,
			Accepted:    false,
			Round:       b.round,
		}, nil
	}

	return SVIDVerdict{}, ErrSVIDUnknown
}

func (b *IdentityBundle) Renew(svidID string) (SVIDRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	state, ok := b.svids[svidID]
	if !ok {
		return SVIDRecord{}, ErrSVIDUnknown
	}
	record := state.record
	slot, exists := b.entries[record.EntryID]
	if !exists || slot < 0 || slot >= len(b.slots) || b.slots[slot] == nil {
		return SVIDRecord{}, ErrRegistrationUnknown
	}
	entry := b.slots[slot]
	if entry != state.entry || entry.svid != state {
		return SVIDRecord{}, ErrRegistrationUnknown
	}
	if b.round >= record.ExpiresRound {
		return SVIDRecord{}, ErrSVIDExpired
	}

	b.discardSVIDLocked(state)
	renewed := b.issueSVIDLocked(entry)
	b.stats.Issued++
	b.stats.Renewals++
	b.advanceGenerationLocked()
	b.syncStatsLocked()
	return renewed, nil
}

func (b *IdentityBundle) AdvanceRound(rounds int) (RoundReport, error) {
	if rounds <= 0 {
		return RoundReport{}, ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.round += uint64(rounds)
	b.advanceGenerationLocked()
	b.stats.Round = b.round
	return RoundReport{Round: b.round, Generation: b.generation}, nil
}

func (b *IdentityBundle) Expire() (ExpireReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.ExpireBudget
	report := ExpireReport{Round: b.round, Generation: b.generation}
	examined := 0
	expired := 0

	if budget > 0 && budget >= len(b.svids) {
		examined, expired = b.expireFullBudgetLocked()
		report.Examined = examined
		report.Expired = expired
		report.BudgetLeft = budget - examined
		if expired > 0 {
			b.advanceGenerationLocked()
		}
		b.syncStatsLocked()
		report.Generation = b.generation
		return report, nil
	}

	for examined < budget && len(b.expiryRounds) > 0 {
		earliestRound := b.expiryRounds[0]
		if b.round < earliestRound.expires {
			examined++
			break
		}
		bucket := b.expiryBuckets[earliestRound.expires]
		if bucket == nil || len(bucket.nodes) == 0 {
			heap.Pop(&b.expiryRounds)
			continue
		}

		for len(bucket.nodes) > 0 && examined < budget {
			node := bucket.nodes[0]
			examined++
			state := b.svids[node.svidID]
			b.removeExpiryNodeLocked(node)
			if state == nil {
				continue
			}
			b.removeExpiredStateLocked(state)
			expired++
			b.stats.Expired++
		}
	}

	report.Examined = examined
	report.Expired = expired
	report.BudgetLeft = budget - examined
	if expired > 0 {
		b.advanceGenerationLocked()
	}
	b.syncStatsLocked()
	report.Generation = b.generation
	return report, nil
}

func (b *IdentityBundle) Audit() (BundleAudit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	audit := BundleAudit{
		Entries:    len(b.entries),
		Domains:    len(b.domainCounts),
		Cached:     len(b.svids),
		Generation: b.generation,
		Round:      b.round,
		Agree:      true,
	}

	for entryID, slot := range b.entries {
		if slot < 0 || slot >= len(b.slots) || b.slots[slot] == nil {
			audit.Agree = false
			continue
		}
		entry := b.slots[slot]
		if entry.record.EntryID != entryID || b.domainCounts[entry.record.TrustDomain] <= 0 {
			audit.Agree = false
		}
		if entry.svid != nil {
			state := entry.svid
			if b.svids[state.record.SVIDID] != state || state.entry != entry || state.record.EntryID != entryID {
				audit.Agree = false
				audit.Orphans++
			}
		}
	}

	for svidID, state := range b.svids {
		if state.record.SVIDID != svidID {
			audit.Agree = false
		}
		slot, ok := b.entries[state.record.EntryID]
		if !ok || slot < 0 || slot >= len(b.slots) || b.slots[slot] == nil {
			audit.Orphans++
			audit.Agree = false
			continue
		}
		if b.slots[slot] != state.entry || b.slots[slot].svid != state {
			audit.Agree = false
		}
	}

	for selector, posting := range b.selectorIndex {
		for _, slot := range posting {
			if slot < 0 || slot >= len(b.slots) || b.slots[slot] == nil {
				audit.Agree = false
				continue
			}
			if !hasSelector(b.slots[slot].record.Selectors, selector) {
				audit.Agree = false
			}
		}
	}

	return audit, nil
}

func (b *IdentityBundle) Configure(cfg BundleConfig) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if cfg.MaxEntries < len(b.entries) || cfg.TrustDomains < len(b.domainCounts) {
		return ErrInvalidArgument
	}

	b.cfg = cfg
	b.advanceGenerationLocked()
	b.syncStatsLocked()
	return nil
}

func (b *IdentityBundle) Snapshot() ([]byte, error) {
	b.mu.Lock()
	dto := snapshotDTO{
		Magic:        snapshotMagic,
		Version:      snapshotVersion,
		Config:       b.cfg,
		Generation:   b.generation,
		Round:        b.round,
		SVIDSequence: b.svidSequence,
		Stats:        b.stats,
		Entries:      make([]RegistrationRecord, 0, len(b.entries)),
		SVIDs:        make([]SVIDRecord, 0, len(b.svids)),
		Revoked:      make([]SVIDRecord, 0, len(b.revoked)),
	}

	for _, slot := range b.entries {
		dto.Entries = append(dto.Entries, cloneRegistration(b.slots[slot].record))
	}
	sort.Slice(dto.Entries, func(i, j int) bool {
		return dto.Entries[i].EntryID < dto.Entries[j].EntryID
	})

	for _, state := range b.svids {
		dto.SVIDs = append(dto.SVIDs, state.record)
	}
	sort.Slice(dto.SVIDs, func(i, j int) bool {
		return dto.SVIDs[i].SVIDID < dto.SVIDs[j].SVIDID
	})

	for _, record := range b.revoked {
		dto.Revoked = append(dto.Revoked, record)
	}
	sort.Slice(dto.Revoked, func(i, j int) bool {
		return dto.Revoked[i].SVIDID < dto.Revoked[j].SVIDID
	})

	data, err := json.Marshal(dto)
	b.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("%w: encode snapshot: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (b *IdentityBundle) Restore(data []byte) error {
	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	entries, slots, domainCounts, selectorIndex, svids, expiryBuckets, expiryRounds, revoked, err := buildRestoredState(dto)
	if err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.cfg = dto.Config
	b.generation = dto.Generation
	b.round = dto.Round
	b.svidSequence = dto.SVIDSequence
	b.stats = dto.Stats
	b.entries = entries
	b.slots = slots
	b.freeSlots = nil
	b.domainCounts = domainCounts
	b.selectorIndex = selectorIndex
	b.svids = svids
	b.expiryBuckets = expiryBuckets
	b.expiryRounds = expiryRounds
	b.revoked = revoked
	b.syncStatsLocked()
	return nil
}

func (b *IdentityBundle) advanceGenerationLocked() {
	b.generation++
	b.stats.Generation = b.generation
}

func (b *IdentityBundle) syncStatsLocked() {
	b.stats.Entries = len(b.entries)
	b.stats.Domains = len(b.domainCounts)
	b.stats.Cached = len(b.svids)
	b.stats.Generation = b.generation
	b.stats.Round = b.round
}

func (b *IdentityBundle) allocateSlotLocked() int {
	if count := len(b.freeSlots); count > 0 {
		slot := b.freeSlots[count-1]
		b.freeSlots = b.freeSlots[:count-1]
		return slot
	}
	slot := len(b.slots)
	b.slots = append(b.slots, nil)
	return slot
}

func (b *IdentityBundle) issueSVIDLocked(entry *entryState) SVIDRecord {
	b.svidSequence++
	svidID := fmt.Sprintf("svid-%d", b.svidSequence)
	record := SVIDRecord{
		SVIDID:       svidID,
		EntryID:      entry.record.EntryID,
		TrustDomain:  entry.record.TrustDomain,
		IssuedRound:  b.round,
		ExpiresRound: b.round + uint64(b.cfg.SVIDTTL),
		State:        SVIDLive,
	}
	state := &svidState{record: record, entry: entry}
	node := &expiryNode{svidID: svidID, expires: record.ExpiresRound}
	state.node = node
	b.svids[svidID] = state
	entry.svid = state
	b.addExpiryNodeLocked(node)
	return record
}

func (b *IdentityBundle) discardSVIDLocked(state *svidState) {
	if state == nil {
		return
	}
	b.removeExpiryNodeLocked(state.node)
	delete(b.svids, state.record.SVIDID)
	if state.entry != nil && state.entry.svid == state {
		state.entry.svid = nil
	}
}

func (b *IdentityBundle) removeExpiredStateLocked(state *svidState) {
	delete(b.svids, state.record.SVIDID)
	if state.entry != nil && state.entry.svid == state {
		state.entry.svid = nil
	}
}

func (b *IdentityBundle) expireFullBudgetLocked() (int, int) {
	dueRounds := make([]uint64, 0, len(b.expiryBuckets))
	for expires := range b.expiryBuckets {
		if expires <= b.round {
			dueRounds = append(dueRounds, expires)
		}
	}

	if len(dueRounds) == len(b.expiryBuckets) {
		examined := len(b.svids)
		expired := 0
		for _, state := range b.svids {
			if state.entry != nil && state.entry.svid == state {
				state.entry.svid = nil
			}
			expired++
			b.stats.Expired++
		}
		b.svids = make(map[string]*svidState)
		b.expiryBuckets = make(map[uint64]*expiryBucket)
		b.expiryRounds = expiryRoundHeap{}
		return examined, expired
	}

	sort.Slice(dueRounds, func(i, j int) bool {
		return dueRounds[i] < dueRounds[j]
	})

	examined := 0
	expired := 0
	for _, expires := range dueRounds {
		bucket := b.expiryBuckets[expires]
		if bucket == nil || len(bucket.nodes) == 0 {
			delete(b.expiryBuckets, expires)
			continue
		}
		for _, node := range bucket.nodes {
			examined++
			state := b.svids[node.svidID]
			delete(b.svids, node.svidID)
			if state == nil {
				continue
			}
			if state.entry != nil && state.entry.svid == state {
				state.entry.svid = nil
			}
			expired++
			b.stats.Expired++
		}
		delete(b.expiryBuckets, expires)
	}

	if len(b.expiryBuckets) > 0 {
		rounds := make(expiryRoundHeap, 0, len(b.expiryBuckets))
		for _, bucket := range b.expiryBuckets {
			roundNode := bucket.roundNode
			if roundNode == nil {
				roundNode = &expiryRoundNode{expires: bucket.expires}
				bucket.roundNode = roundNode
			}
			roundNode.expires = bucket.expires
			roundNode.index = -1
			rounds = append(rounds, roundNode)
		}
		heap.Init(&rounds)
		for index, roundNode := range rounds {
			roundNode.index = index
		}
		b.expiryRounds = rounds
		examined++
	} else {
		b.expiryRounds = expiryRoundHeap{}
	}
	return examined, expired
}

func (b *IdentityBundle) addExpiryNodeLocked(node *expiryNode) {
	bucket := b.expiryBuckets[node.expires]
	if bucket == nil {
		bucket = &expiryBucket{expires: node.expires}
		b.expiryBuckets[node.expires] = bucket
		roundNode := &expiryRoundNode{expires: node.expires}
		bucket.roundNode = roundNode
		heap.Push(&b.expiryRounds, roundNode)
	}

	node.bucket = bucket
	node.position = len(bucket.nodes)
	bucket.nodes = append(bucket.nodes, node)
}

func (b *IdentityBundle) removeExpiryNodeLocked(node *expiryNode) {
	if node == nil || node.bucket == nil {
		return
	}

	bucket := node.bucket
	position := node.position
	lastPosition := len(bucket.nodes) - 1
	if position != lastPosition {
		movedNode := bucket.nodes[lastPosition]
		bucket.nodes[position] = movedNode
		movedNode.position = position
	}
	bucket.nodes[lastPosition] = nil
	bucket.nodes = bucket.nodes[:lastPosition]
	node.bucket = nil
	node.position = -1

	if len(bucket.nodes) == 0 {
		delete(b.expiryBuckets, bucket.expires)
		roundNode := bucket.roundNode
		bucket.roundNode = nil
		if roundNode != nil && roundNode.index >= 0 {
			heap.Remove(&b.expiryRounds, roundNode.index)
		}
	}
}

func (b *IdentityBundle) residentBytesLocked() int {
	total := len(b.entries)*48 + len(b.domainCounts)*64 + len(b.selectorIndex)*96
	intSize := int(unsafe.Sizeof(int(0)))
	for entryID, slot := range b.entries {
		entry := b.slots[slot]
		total += 96 + 8 + len(entryID) + cap(entry.record.Selectors)*16
		for _, selector := range entry.record.Selectors {
			total += len(selector)
		}
		if entry.svid != nil {
			record := entry.svid.record
			total += 64 + 96 + int(unsafe.Sizeof(expiryNode{})) + len(record.SVIDID)
		}
	}
	for _, posting := range b.selectorIndex {
		total += cap(posting) * intSize
	}
	total += len(b.expiryBuckets)*96 + cap(b.expiryRounds)*intSize
	for _, bucket := range b.expiryBuckets {
		total += int(unsafe.Sizeof(expiryBucket{})) + cap(bucket.nodes)*intSize
		if bucket.roundNode != nil {
			total += int(unsafe.Sizeof(expiryRoundNode{}))
		}
	}
	for svidID, record := range b.revoked {
		total += 96 + len(svidID) + len(record.EntryID) + len(record.TrustDomain)
	}
	return total
}

func parseSPIFFEID(spiffeID string) (string, string, error) {
	const scheme = "spiffe://"
	if spiffeID == "" || !strings.HasPrefix(spiffeID, scheme) {
		return "", "", fmt.Errorf("%w: invalid SPIFFE identifier", ErrInvalidArgument)
	}
	authorityAndPath := spiffeID[len(scheme):]
	slash := strings.IndexByte(authorityAndPath, '/')
	if slash <= 0 {
		return "", "", fmt.Errorf("%w: missing trust domain or path", ErrInvalidArgument)
	}
	trustDomain := authorityAndPath[:slash]
	path := authorityAndPath[slash:]
	if trustDomain == "" || path == "/" || strings.ContainsAny(trustDomain+path, "?# \t\r\n\x00") {
		return "", "", fmt.Errorf("%w: malformed SPIFFE identifier", ErrInvalidArgument)
	}
	segments := strings.Split(path, "/")
	for _, segment := range segments[1:] {
		if segment == "" {
			return "", "", fmt.Errorf("%w: empty path segment", ErrInvalidArgument)
		}
	}
	return trustDomain, path, nil
}

func validateSelectors(selectors []string) error {
	if len(selectors) == 0 {
		return fmt.Errorf("%w: at least one selector is required", ErrInvalidArgument)
	}
	for _, selector := range selectors {
		if selector == "" {
			return fmt.Errorf("%w: empty selector", ErrInvalidArgument)
		}
	}
	return nil
}

func validConfig(cfg BundleConfig) bool {
	return cfg.MaxEntries > 0 && cfg.SVIDTTL > 0 && cfg.TrustDomains > 0 && cfg.ExpireBudget > 0
}

func uniqueSelectors(selectors []string) []string {
	seen := make(map[string]struct{}, len(selectors))
	unique := make([]string, 0, len(selectors))
	for _, selector := range selectors {
		if _, ok := seen[selector]; ok {
			continue
		}
		seen[selector] = struct{}{}
		unique = append(unique, selector)
	}
	return unique
}

func cloneRegistration(record RegistrationRecord) RegistrationRecord {
	clone := record
	clone.Selectors = append([]string(nil), record.Selectors...)
	return clone
}

func selectorsContain(registered, requested []string) bool {
	for _, wanted := range requested {
		if !hasSelector(registered, wanted) {
			return false
		}
	}
	return true
}

func hasSelector(selectors []string, wanted string) bool {
	for _, selector := range selectors {
		if selector == wanted {
			return true
		}
	}
	return false
}

func removeSlotFromPosting(index map[string][]int, selector string, slot int) {
	posting := index[selector]
	for i, candidate := range posting {
		if candidate != slot {
			continue
		}
		copy(posting[i:], posting[i+1:])
		posting = posting[:len(posting)-1]
		if len(posting) == 0 {
			delete(index, selector)
		} else {
			index[selector] = posting
		}
		return
	}
}

func decodeSnapshot(data []byte) (*snapshotDTO, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}
	var dto snapshotDTO
	if err := json.Unmarshal(data, &dto); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if dto.Magic != snapshotMagic || dto.Version != snapshotVersion || !validConfig(dto.Config) {
		return nil, fmt.Errorf("%w: unsupported snapshot", ErrBadSnapshot)
	}
	if len(dto.Entries) > dto.Config.MaxEntries {
		return nil, fmt.Errorf("%w: entry count exceeds configuration", ErrBadSnapshot)
	}

	entryIDs := make(map[string]struct{}, len(dto.Entries))
	domains := make(map[string]struct{})
	for i := range dto.Entries {
		record := dto.Entries[i]
		domain, path, err := parseSPIFFEID(record.EntryID)
		if err != nil || record.TrustDomain != domain || record.Path != path {
			return nil, fmt.Errorf("%w: inconsistent registration identity", ErrBadSnapshot)
		}
		if record.Round > dto.Round || validateSelectors(record.Selectors) != nil {
			return nil, fmt.Errorf("%w: invalid registration record", ErrBadSnapshot)
		}
		if _, exists := entryIDs[record.EntryID]; exists {
			return nil, fmt.Errorf("%w: duplicate registration", ErrBadSnapshot)
		}
		entryIDs[record.EntryID] = struct{}{}
		domains[domain] = struct{}{}
	}
	if len(domains) > dto.Config.TrustDomains {
		return nil, fmt.Errorf("%w: trust domain count exceeds configuration", ErrBadSnapshot)
	}

	svidIDs := make(map[string]struct{}, len(dto.SVIDs))
	entrySVID := make(map[string]string, len(dto.SVIDs))
	for _, record := range dto.SVIDs {
		if record.SVIDID == "" || record.EntryID == "" || record.State != SVIDLive {
			return nil, fmt.Errorf("%w: invalid SVID record", ErrBadSnapshot)
		}
		domain, _, err := parseSPIFFEID(record.EntryID)
		if err != nil || record.TrustDomain != domain {
			return nil, fmt.Errorf("%w: inconsistent SVID identity", ErrBadSnapshot)
		}
		if record.IssuedRound > dto.Round || record.ExpiresRound <= record.IssuedRound {
			return nil, fmt.Errorf("%w: invalid SVID round range", ErrBadSnapshot)
		}
		if _, exists := svidIDs[record.SVIDID]; exists {
			return nil, fmt.Errorf("%w: duplicate SVID", ErrBadSnapshot)
		}
		svidIDs[record.SVIDID] = struct{}{}
		if previous, exists := entrySVID[record.EntryID]; exists && previous != record.SVIDID {
			return nil, fmt.Errorf("%w: registration has multiple active SVIDs", ErrBadSnapshot)
		}
		entrySVID[record.EntryID] = record.SVIDID
		if _, exists := entryIDs[record.EntryID]; !exists {
			return nil, fmt.Errorf("%w: SVID references missing registration", ErrBadSnapshot)
		}
	}

	revokedIDs := make(map[string]struct{}, len(dto.Revoked))
	for _, record := range dto.Revoked {
		if record.SVIDID == "" || record.EntryID == "" {
			return nil, fmt.Errorf("%w: invalid revoked SVID", ErrBadSnapshot)
		}
		if _, exists := revokedIDs[record.SVIDID]; exists {
			return nil, fmt.Errorf("%w: duplicate revoked SVID", ErrBadSnapshot)
		}
		revokedIDs[record.SVIDID] = struct{}{}
	}

	return &dto, nil
}

func buildRestoredState(dto *snapshotDTO) (
	map[string]int,
	[]*entryState,
	map[string]int,
	map[string][]int,
	map[string]*svidState,
	map[uint64]*expiryBucket,
	expiryRoundHeap,
	map[string]SVIDRecord,
	error,
) {
	entries := make(map[string]int, len(dto.Entries))
	slots := make([]*entryState, 0, len(dto.Entries))
	domainCounts := make(map[string]int)
	selectorIndex := make(map[string][]int)

	for _, record := range dto.Entries {
		slot := len(slots)
		entry := &entryState{record: record}
		slots = append(slots, entry)
		entries[record.EntryID] = slot
		domainCounts[record.TrustDomain]++
		for _, selector := range uniqueSelectors(record.Selectors) {
			selectorIndex[selector] = append(selectorIndex[selector], slot)
		}
	}

	svids := make(map[string]*svidState, len(dto.SVIDs))
	expiryBuckets := make(map[uint64]*expiryBucket, len(dto.SVIDs))
	expiryRounds := make(expiryRoundHeap, 0, len(dto.SVIDs))
	for _, record := range dto.SVIDs {
		slot := entries[record.EntryID]
		entry := slots[slot]
		state := &svidState{record: record, entry: entry}
		node := &expiryNode{svidID: record.SVIDID, expires: record.ExpiresRound}
		state.node = node
		svids[record.SVIDID] = state
		entry.svid = state

		bucket := expiryBuckets[record.ExpiresRound]
		if bucket == nil {
			bucket = &expiryBucket{expires: record.ExpiresRound}
			expiryBuckets[record.ExpiresRound] = bucket
			roundNode := &expiryRoundNode{expires: record.ExpiresRound}
			bucket.roundNode = roundNode
			expiryRounds = append(expiryRounds, roundNode)
		}
		node.bucket = bucket
		node.position = len(bucket.nodes)
		bucket.nodes = append(bucket.nodes, node)
	}
	heap.Init(&expiryRounds)
	for i, roundNode := range expiryRounds {
		roundNode.index = i
	}

	revoked := make(map[string]SVIDRecord, len(dto.Revoked))
	for _, record := range dto.Revoked {
		revoked[record.SVIDID] = record
	}

	return entries, slots, domainCounts, selectorIndex, svids, expiryBuckets, expiryRounds, revoked, nil
}
