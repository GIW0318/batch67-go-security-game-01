package task

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"runtime"
	"sort"
	"sync"
)

// Errors reported by the OAuth state ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrStateExists     = errors.New("state already exists")
	ErrStateNotFound   = errors.New("state not found")
	ErrStateCapacity   = errors.New("state capacity reached")
	ErrClientBudget    = errors.New("client state budget exhausted")
	ErrStateConsumed   = errors.New("state already redeemed")
	ErrStateExpired    = errors.New("state is expired")
	ErrStateRevoked    = errors.New("state is revoked")
	ErrStaleState      = errors.New("state generation is stale")
	ErrNonceExists     = errors.New("nonce already reserved")
	ErrNonceNotFound   = errors.New("nonce not found")
	ErrNonceMismatch   = errors.New("nonce does not belong to the state")
	ErrNonceReplayed   = errors.New("nonce has already been burned")
	ErrNonceState      = errors.New("nonce is not fresh")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Statuses kept for one authorization state.
const (
	StatePending  = "pending"
	StateRedeemed = "redeemed"
	StateExpired  = "expired"
	StateRevoked  = "revoked"
)

// Statuses kept for one single-use nonce.
const (
	NonceFresh   = "fresh"
	NonceBurned  = "burned"
	NonceRetired = "retired"
)

// Reasons recorded on verification verdicts.
const (
	ReasonUsable   = "usable"
	ReasonRedeemed = "redeemed"
	ReasonExpired  = "expired"
	ReasonRevoked  = "revoked"
	ReasonStale    = "stale-generation"
)

const (
	snapshotMagic      = "OAL1"
	snapshotVersion    = uint64(1)
	snapshotHeaderSize = 8
	indexShardCount    = 16
	parallelSweepLimit = 128
)

// LedgerConfig bounds one OAuth state ledger.
type LedgerConfig struct {
	MaxStates       int
	MaxClientStates int
	StateLifetime   uint64
	NonceRetention  uint64
}

// StateSpec is the caller supplied identity of one authorization state.
type StateSpec struct {
	StateID  string
	ClientID string
	Subject  string
}

// StateRecord is the externally visible state of one authorization state.
type StateRecord struct {
	StateID    string
	ClientID   string
	Subject    string
	Status     string
	Generation uint64
}

// Redemption is the record of one successful exchange of a state and its
// single-use nonce.
type Redemption struct {
	StateID    string
	ClientID   string
	Subject    string
	Nonce      string
	Generation uint64
}

// NonceRecord is the externally visible state of one nonce.
type NonceRecord struct {
	Nonce      string
	ClientID   string
	Status     string
	Generation uint64
}

// StateVerdict is the disposition of one verification attempt.
type StateVerdict struct {
	StateID    string
	Usable     bool
	Reason     string
	Generation uint64
}

// SweepReport reports the outcome of one reclaim pass.
type SweepReport struct {
	ReclaimedStates int
	ReclaimedNonces int
	Remaining       int
	Generation      uint64
}

// LedgerStats counts the activity of one ledger.
type LedgerStats struct {
	States          int
	Pending         int
	Redeemed        int
	Expired         int
	Revoked         int
	Issued          int
	Redemptions     int
	Expirations     int
	Revocations     int
	Nonces          int
	FreshNonces     int
	BurnedNonces    int
	RetiredNonces   int
	Sweeps          int
	ReclaimedStates int
	ReclaimedNonces int
	Generation      uint64
}

// generationBucket is an ordered prefix index of rows born or terminal at one
// generation. A sweep walks only aged bucket prefixes instead of the tables.
type generationBucket struct {
	generation uint64
	entries    []*ledgerEntry
}

type pendingGenerationBucket struct {
	generation uint64
	entries    map[string]*ledgerEntry
}

// ledgerEntry is the single fact row shared by a state and its bound nonce.
// The state and nonce maps are two O(1) indexes over the same row, so an
// atomic transition updates one fact and both views stay consistent.
type ledgerEntry struct {
	stateID         string
	clientID        string
	subject         string
	nonce           string
	stateStatus     string
	stateGeneration uint64
	stateTerminalAt uint64

	nonceStatus     string
	nonceGeneration uint64
	nonceTerminalAt uint64

	// nonceReclaimed records that the nonce index was removed by a sweep while
	// the owning pending state still lives until its own lifetime window.
	nonceReclaimed bool
	client         *clientAccount

	stateShard int
	nonceShard int
}

type clientAccount struct {
	id    string
	usage int
	limit int
}

// stringIndex is a fixed-shard hash index over the shared ledger rows. Each
// shard is an independent Go map, so a large bucket reclaim can delete one
// shard per worker without concurrent access to the same map.
type stringIndex struct {
	shards []map[string]*ledgerEntry
}

func newStringIndex(capacity int) *stringIndex {
	index := &stringIndex{shards: make([]map[string]*ledgerEntry, indexShardCount)}
	perShard := capacity / indexShardCount
	if perShard < 1 {
		perShard = 1
	}
	for i := range index.shards {
		index.shards[i] = make(map[string]*ledgerEntry, perShard)
	}
	return index
}

func shardForKey(key string) int {
	hashValue := uint32(2166136261)
	for i := 0; i < len(key); i++ {
		hashValue ^= uint32(key[i])
		hashValue *= 16777619
	}
	return int(hashValue & (indexShardCount - 1))
}

func (index *stringIndex) get(key string) (*ledgerEntry, bool) {
	shard := index.shards[shardForKey(key)]
	entry, ok := shard[key]
	return entry, ok
}

func (index *stringIndex) put(entry *ledgerEntry, key string) {
	index.shards[shardForKey(key)][key] = entry
}

func (index *stringIndex) putState(entry *ledgerEntry) {
	shard := shardForKey(entry.stateID)
	entry.stateShard = shard
	index.shards[shard][entry.stateID] = entry
}

func (index *stringIndex) putNonce(entry *ledgerEntry) {
	shard := shardForKey(entry.nonce)
	entry.nonceShard = shard
	index.shards[shard][entry.nonce] = entry
}

func (index *stringIndex) len() int {
	total := 0
	for _, shard := range index.shards {
		total += len(shard)
	}
	return total
}

func (index *stringIndex) forEach(visit func(*ledgerEntry)) {
	for _, shard := range index.shards {
		for _, entry := range shard {
			visit(entry)
		}
	}
}

// OAuthStateLedger keeps authorization states, the single-use nonces bound to
// them and the generation and client budget that couple both tables.
type OAuthStateLedger struct {
	cfg         LedgerConfig
	mu          sync.Mutex
	generation  uint64
	states      *stringIndex
	nonces      *stringIndex
	redemptions map[string]*Redemption
	clients     map[string]*clientAccount

	pendingBuckets       []pendingGenerationBucket
	terminalStateBuckets []generationBucket
	retiredNonceBuckets  []generationBucket

	stats     LedgerStats
	lastSweep SweepReport
}

// NewOAuthStateLedger builds an empty ledger with the given bounds.
func NewOAuthStateLedger(cfg LedgerConfig) *OAuthStateLedger {
	return &OAuthStateLedger{
		cfg:         cfg,
		generation:  1,
		states:      newStringIndex(cfg.MaxStates),
		nonces:      newStringIndex(cfg.MaxStates),
		redemptions: make(map[string]*Redemption),
		clients:     make(map[string]*clientAccount),
		stats:       LedgerStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *OAuthStateLedger) Config() LedgerConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds of the ledger. Invalid bounds are rejected
// without changing the ledger or its existing records. A new bound below the
// current usage never evicts an existing record.
func (l *OAuthStateLedger) Configure(cfg LedgerConfig) error {
	if !validLedgerConfig(cfg) {
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

// IssueState registers one pending state together with its single-use nonce at
// the current generation. Empty identities, a duplicate state identifier, a
// nonce that is already reserved, a full state table and an exhausted client
// budget are rejected; a rejected issue changes nothing.
func (l *OAuthStateLedger) IssueState(spec StateSpec, nonce string) (StateRecord, error) {
	if spec.StateID == "" || spec.ClientID == "" || spec.Subject == "" || nonce == "" {
		return StateRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.states.get(spec.StateID); exists {
		return StateRecord{}, ErrStateExists
	}
	if _, exists := l.nonces.get(nonce); exists {
		return StateRecord{}, ErrNonceExists
	}
	if l.states.len() >= l.cfg.MaxStates {
		return StateRecord{}, ErrStateCapacity
	}

	account := l.clients[spec.ClientID]
	limit := l.cfg.MaxClientStates
	currentUsage := 0
	if account != nil {
		currentUsage = account.usage
		if account.limit > 0 {
			limit = account.limit
		}
	}
	if currentUsage >= limit {
		return StateRecord{}, ErrClientBudget
	}
	if account == nil {
		account = &clientAccount{id: spec.ClientID}
		l.clients[spec.ClientID] = account
	}

	entry := &ledgerEntry{
		stateID:         spec.StateID,
		clientID:        spec.ClientID,
		subject:         spec.Subject,
		nonce:           nonce,
		stateStatus:     StatePending,
		stateGeneration: l.generation,
		nonceStatus:     NonceFresh,
		nonceGeneration: l.generation,
		client:          account,
	}
	l.states.putState(entry)
	l.nonces.putNonce(entry)
	account.usage++

	appendPendingBucket(&l.pendingBuckets, l.generation, entry)

	l.stats.States++
	l.stats.Pending++
	l.stats.Issued++
	l.stats.Nonces++
	l.stats.FreshNonces++
	l.stats.Generation = l.generation

	return stateView(entry), nil
}

// State reports one authorization state without exposing the private record.
func (l *OAuthStateLedger) State(stateID string) (StateRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.states.get(stateID)
	if !ok {
		return StateRecord{}, false
	}
	return stateView(entry), true
}

// States reports every live state ordered by identifier.
func (l *OAuthStateLedger) States() []StateRecord {
	l.mu.Lock()
	defer l.mu.Unlock()

	records := make([]StateRecord, 0, l.states.len())
	l.states.forEach(func(entry *ledgerEntry) {
		records = append(records, stateView(entry))
	})
	sort.Slice(records, func(i, j int) bool { return records[i].StateID < records[j].StateID })
	return records
}

// StateCount reports how many live state records the ledger holds.
func (l *OAuthStateLedger) StateCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.states.len()
}

// Redeem exchanges one pending state for a redemption together with the
// single-use nonce it was issued with. The status check, the nonce check and
// the transition to redeemed are one atomic step.
func (l *OAuthStateLedger) Redeem(stateID, nonce string) (Redemption, error) {
	if stateID == "" || nonce == "" {
		return Redemption{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	state, ok := l.states.get(stateID)
	if !ok {
		return Redemption{}, ErrStateNotFound
	}

	switch state.stateStatus {
	case StateRedeemed:
		return Redemption{}, ErrStateConsumed
	case StateExpired:
		return Redemption{}, ErrStateExpired
	case StateRevoked:
		return Redemption{}, ErrStateRevoked
	}

	if l.generation-state.stateGeneration > l.cfg.StateLifetime {
		return Redemption{}, ErrStaleState
	}

	providedNonce, ok := l.nonces.get(nonce)
	if !ok {
		return Redemption{}, ErrNonceNotFound
	}
	if providedNonce != state || providedNonce.stateID != stateID || providedNonce.nonce != nonce {
		return Redemption{}, ErrNonceMismatch
	}

	switch providedNonce.nonceStatus {
	case NonceBurned:
		return Redemption{}, ErrNonceReplayed
	case NonceRetired:
		return Redemption{}, ErrNonceState
	}

	now := l.generation
	state.stateStatus = StateRedeemed
	state.stateTerminalAt = now
	state.nonceStatus = NonceBurned
	state.nonceTerminalAt = now

	record := Redemption{
		StateID:    state.stateID,
		ClientID:   state.clientID,
		Subject:    state.subject,
		Nonce:      state.nonce,
		Generation: now,
	}
	l.redemptions[record.StateID] = &record

	removePendingBucketEntry(&l.pendingBuckets, state)
	appendGenerationBucket(&l.terminalStateBuckets, now, state)

	l.stats.Pending--
	l.stats.Redeemed++
	l.stats.Redemptions++
	l.stats.FreshNonces--
	l.stats.BurnedNonces++
	l.stats.Generation = now

	return record, nil
}

// Redemption reports one redemption record.
func (l *OAuthStateLedger) Redemption(stateID string) (Redemption, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, ok := l.redemptions[stateID]
	if !ok {
		return Redemption{}, false
	}
	return *record, true
}

// Redemptions reports every redemption ordered by state identifier.
func (l *OAuthStateLedger) Redemptions() []Redemption {
	l.mu.Lock()
	defer l.mu.Unlock()

	records := make([]Redemption, 0, len(l.redemptions))
	for _, record := range l.redemptions {
		records = append(records, *record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].StateID < records[j].StateID })
	return records
}

// RedemptionCount reports how many redemptions the ledger holds.
func (l *OAuthStateLedger) RedemptionCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.redemptions)
}

// Nonce reports one nonce without exposing the private record.
func (l *OAuthStateLedger) Nonce(nonce string) (NonceRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.nonces.get(nonce)
	if !ok {
		return NonceRecord{}, false
	}
	return nonceView(entry), true
}

// Nonces reports every nonce ordered by identifier.
func (l *OAuthStateLedger) Nonces() []NonceRecord {
	l.mu.Lock()
	defer l.mu.Unlock()

	records := make([]NonceRecord, 0, l.nonces.len())
	l.nonces.forEach(func(entry *ledgerEntry) {
		records = append(records, nonceView(entry))
	})
	sort.Slice(records, func(i, j int) bool { return records[i].Nonce < records[j].Nonce })
	return records
}

// NonceCount reports how many nonce records the ledger holds.
func (l *OAuthStateLedger) NonceCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nonces.len()
}

// RetireNonce marks one fresh nonce as retired without redeeming it. The state
// that was issued with the nonce stays pending but can no longer be redeemed.
// Unknown nonces and nonces that are not fresh are rejected.
func (l *OAuthStateLedger) RetireNonce(nonce string) error {
	if nonce == "" {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.nonces.get(nonce)
	if !ok {
		return ErrNonceNotFound
	}
	if entry.nonceStatus != NonceFresh {
		return ErrNonceState
	}

	entry.nonceStatus = NonceRetired
	entry.nonceTerminalAt = l.generation
	appendGenerationBucket(&l.retiredNonceBuckets, l.generation, entry)

	l.stats.FreshNonces--
	l.stats.RetiredNonces++
	l.stats.Generation = l.generation
	return nil
}

// Expire moves one pending state to the expired status and retires its nonce.
// Unknown and terminal states are rejected with the error that matches their
// status.
func (l *OAuthStateLedger) Expire(stateID string) error {
	return l.transitionTerminal(stateID, StateExpired, &l.stats.Expirations)
}

// RevokeState moves one pending state to the revoked status and retires its
// nonce. Unknown and terminal states are rejected with the error that matches
// their status.
func (l *OAuthStateLedger) RevokeState(stateID string) error {
	return l.transitionTerminal(stateID, StateRevoked, &l.stats.Revocations)
}

func (l *OAuthStateLedger) transitionTerminal(stateID, stateStatus string, cumulative *int) error {
	if stateID == "" {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.states.get(stateID)
	if !ok {
		return ErrStateNotFound
	}

	switch entry.stateStatus {
	case StateExpired:
		return ErrStateExpired
	case StateRevoked:
		return ErrStateRevoked
	case StateRedeemed:
		return ErrStateConsumed
	case StatePending:
	default:
		return ErrInvalidArgument
	}

	now := l.generation
	entry.stateStatus = stateStatus
	entry.stateTerminalAt = now
	removePendingBucketEntry(&l.pendingBuckets, entry)
	appendGenerationBucket(&l.terminalStateBuckets, now, entry)

	if entry.nonceStatus == NonceFresh {
		entry.nonceStatus = NonceRetired
		entry.nonceTerminalAt = now
		l.stats.FreshNonces--
		l.stats.RetiredNonces++
	}

	l.stats.Pending--
	if stateStatus == StateExpired {
		l.stats.Expired++
	} else {
		l.stats.Revoked++
	}
	*cumulative++
	l.stats.Generation = now
	return nil
}

// VerifyState reports whether one state could still be redeemed without
// changing any state.
func (l *OAuthStateLedger) VerifyState(stateID string) (StateVerdict, error) {
	verdict := StateVerdict{StateID: stateID, Generation: l.Generation()}
	if stateID == "" {
		return verdict, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	verdict.Generation = l.generation

	entry, ok := l.states.get(stateID)
	if !ok {
		return verdict, ErrStateNotFound
	}

	switch entry.stateStatus {
	case StateRedeemed:
		verdict.Reason = ReasonRedeemed
	case StateExpired:
		verdict.Reason = ReasonExpired
	case StateRevoked:
		verdict.Reason = ReasonRevoked
	default:
		if l.generation-entry.stateGeneration > l.cfg.StateLifetime {
			verdict.Reason = ReasonStale
		} else {
			verdict.Usable = true
			verdict.Reason = ReasonUsable
		}
	}
	return verdict, nil
}

// RotateGeneration advances the ledger generation and returns the new value.
func (l *OAuthStateLedger) RotateGeneration() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.stats.Generation = l.generation
	return l.generation
}

// Generation returns the current ledger generation.
func (l *OAuthStateLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Sweep reclaims records outside their windows using aged generation prefixes.
func (l *OAuthStateLedger) Sweep() SweepReport {
	l.mu.Lock()
	defer l.mu.Unlock()

	report := SweepReport{Generation: l.generation}

	pendingCount := 0
	for pendingCount < len(l.pendingBuckets) &&
		l.generation-l.pendingBuckets[pendingCount].generation > l.cfg.StateLifetime {
		pendingCount++
	}
	for bucketIndex := 0; bucketIndex < pendingCount; bucketIndex++ {
		bucket := l.pendingBuckets[bucketIndex]
		entries := make([]*ledgerEntry, 0, len(bucket.entries))
		for _, entry := range bucket.entries {
			entries = append(entries, entry)
		}
		reclaimedStates, reclaimedNonces := l.reclaimEntryBucketLocked(entries, reclaimPendingBucket)
		report.ReclaimedStates += reclaimedStates
		report.ReclaimedNonces += reclaimedNonces
		l.pendingBuckets[bucketIndex] = pendingGenerationBucket{}
	}
	if pendingCount > 0 {
		l.pendingBuckets = l.pendingBuckets[pendingCount:]
	}

	terminalCount := 0
	for terminalCount < len(l.terminalStateBuckets) &&
		l.generation-l.terminalStateBuckets[terminalCount].generation > l.cfg.NonceRetention {
		terminalCount++
	}
	for bucketIndex := 0; bucketIndex < terminalCount; bucketIndex++ {
		bucket := l.terminalStateBuckets[bucketIndex]
		reclaimedStates, reclaimedNonces := l.reclaimEntryBucketLocked(bucket.entries, reclaimTerminalBucket)
		report.ReclaimedStates += reclaimedStates
		report.ReclaimedNonces += reclaimedNonces
		l.terminalStateBuckets[bucketIndex] = generationBucket{}
	}
	if terminalCount > 0 {
		l.terminalStateBuckets = l.terminalStateBuckets[terminalCount:]
	}

	retiredCount := 0
	for retiredCount < len(l.retiredNonceBuckets) &&
		l.generation-l.retiredNonceBuckets[retiredCount].generation > l.cfg.NonceRetention {
		retiredCount++
	}
	for bucketIndex := 0; bucketIndex < retiredCount; bucketIndex++ {
		bucket := l.retiredNonceBuckets[bucketIndex]
		_, reclaimedNonces := l.reclaimEntryBucketLocked(bucket.entries, reclaimRetiredNonceBucket)
		report.ReclaimedNonces += reclaimedNonces
		l.retiredNonceBuckets[bucketIndex] = generationBucket{}
	}
	if retiredCount > 0 {
		l.retiredNonceBuckets = l.retiredNonceBuckets[retiredCount:]
	}

	report.Remaining = l.states.len()
	l.stats.Sweeps++
	l.stats.Generation = l.generation
	l.lastSweep = report
	return report
}

type reclaimBucketKind uint8

const (
	reclaimPendingBucket reclaimBucketKind = iota
	reclaimTerminalBucket
	reclaimRetiredNonceBucket
)

func reclaimBucketIncludesState(kind reclaimBucketKind, entry *ledgerEntry) bool {
	switch kind {
	case reclaimPendingBucket:
		return entry.stateStatus == StatePending
	case reclaimTerminalBucket:
		return entry.stateStatus != StatePending
	default:
		return false
	}
}

func reclaimBucketIncludesNonce(entry *ledgerEntry) bool {
	return !entry.nonceReclaimed
}

type sweepReclaimCounters struct {
	states        int
	nonces        int
	statePending  int
	stateRedeemed int
	stateExpired  int
	stateRevoked  int
	nonceFresh    int
	nonceBurned   int
	nonceRetired  int
	clientUsage   map[*clientAccount]int
}

// reclaimEntryBucketLocked reclaims one generation bucket. Large buckets use
// disjoint shard ranges: workers delete only their own map shards and aggregate
// the row counts. The caller still holds the ledger mutex, so the aggregated
// ledger and client counters are applied once after all workers finish.
func (l *OAuthStateLedger) reclaimEntryBucketLocked(entries []*ledgerEntry, kind reclaimBucketKind) (int, int) {
	if len(entries) < parallelSweepLimit || runtime.GOMAXPROCS(0) <= 1 {
		reclaimedStates := 0
		reclaimedNonces := 0
		for _, entry := range entries {
			if reclaimBucketIncludesState(kind, entry) {
				l.removeStateIndexLocked(entry)
				reclaimedStates++
			}
			if reclaimBucketIncludesNonce(entry) {
				l.removeNonceIndexLocked(entry)
				reclaimedNonces++
			}
		}
		return reclaimedStates, reclaimedNonces
	}

	workerCount := indexShardCount
	if available := runtime.GOMAXPROCS(0); available < workerCount {
		workerCount = available
	}
	if workerCount > 8 {
		workerCount = 8
	}
	results := make([]sweepReclaimCounters, workerCount)
	var workers sync.WaitGroup
	shardRanges := make([][2]int, workerCount)
	for worker := 0; worker < workerCount; worker++ {
		shardRanges[worker] = [2]int{
			worker * indexShardCount / workerCount,
			(worker + 1) * indexShardCount / workerCount,
		}
		results[worker].clientUsage = make(map[*clientAccount]int)
	}
	for worker := 1; worker < workerCount; worker++ {
		workers.Add(1)
		go func(worker int) {
			defer workers.Done()
			l.reclaimSweepShardRangeLocked(entries, kind, shardRanges[worker][0], shardRanges[worker][1], &results[worker])
		}(worker)
	}
	l.reclaimSweepShardRangeLocked(entries, kind, shardRanges[0][0], shardRanges[0][1], &results[0])
	workers.Wait()

	var reclaimedStates, reclaimedNonces int
	var statePending, stateRedeemed, stateExpired, stateRevoked int
	var nonceFresh, nonceBurned, nonceRetired int
	clientDeltas := make(map[*clientAccount]int)
	for worker := range results {
		counters := &results[worker]
		reclaimedStates += counters.states
		reclaimedNonces += counters.nonces
		statePending += counters.statePending
		stateRedeemed += counters.stateRedeemed
		stateExpired += counters.stateExpired
		stateRevoked += counters.stateRevoked
		nonceFresh += counters.nonceFresh
		nonceBurned += counters.nonceBurned
		nonceRetired += counters.nonceRetired
		for account, delta := range counters.clientUsage {
			clientDeltas[account] += delta
		}
	}
	for _, entry := range entries {
		if !entry.nonceReclaimed {
			entry.nonceReclaimed = true
		}
	}

	l.stats.States -= reclaimedStates
	l.stats.Pending -= statePending
	l.stats.Redeemed -= stateRedeemed
	l.stats.Expired -= stateExpired
	l.stats.Revoked -= stateRevoked
	l.stats.Nonces -= reclaimedNonces
	l.stats.FreshNonces -= nonceFresh
	l.stats.BurnedNonces -= nonceBurned
	l.stats.RetiredNonces -= nonceRetired
	l.stats.ReclaimedStates += reclaimedStates
	l.stats.ReclaimedNonces += reclaimedNonces

	for account, delta := range clientDeltas {
		account.usage -= delta
		if account.usage == 0 && account.limit == 0 {
			delete(l.clients, account.id)
		}
	}
	return reclaimedStates, reclaimedNonces
}

func (l *OAuthStateLedger) reclaimSweepShardRangeLocked(entries []*ledgerEntry, kind reclaimBucketKind, shardStart, shardEnd int, counters *sweepReclaimCounters) {
	for _, entry := range entries {
		if reclaimBucketIncludesState(kind, entry) && entry.stateShard >= shardStart && entry.stateShard < shardEnd {
			delete(l.states.shards[entry.stateShard], entry.stateID)
			counters.states++
			switch entry.stateStatus {
			case StatePending:
				counters.statePending++
			case StateRedeemed:
				counters.stateRedeemed++
			case StateExpired:
				counters.stateExpired++
			case StateRevoked:
				counters.stateRevoked++
			}
			if entry.client != nil {
				counters.clientUsage[entry.client]++
			}
		}
		if reclaimBucketIncludesNonce(entry) && entry.nonceShard >= shardStart && entry.nonceShard < shardEnd {
			delete(l.nonces.shards[entry.nonceShard], entry.nonce)
			counters.nonces++
			switch entry.nonceStatus {
			case NonceFresh:
				counters.nonceFresh++
			case NonceBurned:
				counters.nonceBurned++
			case NonceRetired:
				counters.nonceRetired++
			}
		}
	}
}

// LastSweep reports the outcome of the latest reclaim pass.
func (l *OAuthStateLedger) LastSweep() SweepReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastSweep
}

// ClientUsage reports how many live state records one client still holds.
func (l *OAuthStateLedger) ClientUsage(clientID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	account := l.clients[clientID]
	if account == nil {
		return 0
	}
	return account.usage
}

// SetClientLimit overrides the per-client state budget. Existing records are
// never evicted; the new limit applies to later issues.
func (l *OAuthStateLedger) SetClientLimit(clientID string, limit int) error {
	if clientID == "" || limit <= 0 {
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	account := l.clients[clientID]
	if account == nil {
		account = &clientAccount{id: clientID}
		l.clients[clientID] = account
	}
	account.limit = limit
	return nil
}

// Stats reports the counters of the ledger.
func (l *OAuthStateLedger) Stats() LedgerStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	stats := l.stats
	stats.Generation = l.generation
	return stats
}

// Snapshot exports the whole ledger as opaque bytes.
func (l *OAuthStateLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	writer := &snapshotWriter{buf: make([]byte, snapshotHeaderSize, 1<<20)}
	writer.uvarint(snapshotVersion)
	writer.uvarint(uint64(l.cfg.MaxStates))
	writer.uvarint(uint64(l.cfg.MaxClientStates))
	writer.uvarint(l.cfg.StateLifetime)
	writer.uvarint(l.cfg.NonceRetention)
	writer.uvarint(l.generation)
	writeStats(writer, l.stats)
	writeSweepReport(writer, l.lastSweep)

	limitCount := 0
	for _, account := range l.clients {
		if account.limit > 0 {
			limitCount++
		}
	}
	writer.uvarint(uint64(limitCount))
	for clientID, account := range l.clients {
		if account.limit <= 0 {
			continue
		}
		writer.str(clientID)
		writer.uvarint(uint64(account.limit))
	}

	writer.uvarint(uint64(l.states.len()))
	l.states.forEach(func(entry *ledgerEntry) {
		writeEntry(writer, entry)
	})

	writer.uvarint(uint64(len(l.redemptions)))
	for _, record := range l.redemptions {
		writer.str(record.StateID)
		writer.str(record.ClientID)
		writer.str(record.Subject)
		writer.str(record.Nonce)
		writer.uvarint(record.Generation)
	}

	writePendingBuckets(writer, l.pendingBuckets)
	writeBuckets(writer, l.terminalStateBuckets)
	writeBuckets(writer, l.retiredNonceBuckets)

	buf := writer.buf
	body := buf[snapshotHeaderSize:]
	checksum := crc32.ChecksumIEEE(body)
	copy(buf[:4], snapshotMagic)
	binary.BigEndian.PutUint32(buf[4:8], checksum)
	return buf, nil
}

// Restore replaces the whole ledger with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole.
func (l *OAuthStateLedger) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.cfg = snapshot.cfg
	l.generation = snapshot.generation
	l.states = newStringIndex(len(snapshot.states))
	for _, entry := range snapshot.states {
		l.states.putState(entry)
	}
	l.nonces = newStringIndex(len(snapshot.nonces))
	for _, entry := range snapshot.nonces {
		l.nonces.putNonce(entry)
	}
	l.redemptions = snapshot.redemptions
	l.clients = make(map[string]*clientAccount, len(snapshot.limits))
	for clientID, limit := range snapshot.limits {
		l.clients[clientID] = &clientAccount{id: clientID, limit: limit}
	}
	for _, entry := range snapshot.states {
		account := l.clients[entry.clientID]
		if account == nil {
			account = &clientAccount{id: entry.clientID}
			l.clients[entry.clientID] = account
		}
		entry.client = account
		account.usage++
	}

	l.pendingBuckets = snapshot.pendingBuckets
	l.terminalStateBuckets = snapshot.terminalStateBuckets
	l.retiredNonceBuckets = snapshot.retiredNonceBuckets
	l.lastSweep = snapshot.lastSweep

	stats := snapshot.stats
	stats.Generation = l.generation
	stats.States = 0
	stats.Pending = 0
	stats.Redeemed = 0
	stats.Expired = 0
	stats.Revoked = 0
	for _, entry := range snapshot.states {
		stats.States++
		switch entry.stateStatus {
		case StatePending:
			stats.Pending++
		case StateRedeemed:
			stats.Redeemed++
		case StateExpired:
			stats.Expired++
		case StateRevoked:
			stats.Revoked++
		}
	}

	stats.Nonces = 0
	stats.FreshNonces = 0
	stats.BurnedNonces = 0
	stats.RetiredNonces = 0
	for _, entry := range snapshot.nonces {
		stats.Nonces++
		switch entry.nonceStatus {
		case NonceFresh:
			stats.FreshNonces++
		case NonceBurned:
			stats.BurnedNonces++
		case NonceRetired:
			stats.RetiredNonces++
		}
	}
	l.stats = stats
	return nil
}

func (l *OAuthStateLedger) accountStateReclaimLocked(entry *ledgerEntry) {
	account := entry.client
	if account != nil {
		account.usage--
		if account.usage == 0 && account.limit == 0 {
			delete(l.clients, account.id)
		}
	}

	l.stats.States--
	switch entry.stateStatus {
	case StatePending:
		l.stats.Pending--
	case StateRedeemed:
		l.stats.Redeemed--
	case StateExpired:
		l.stats.Expired--
	case StateRevoked:
		l.stats.Revoked--
	}
	l.stats.ReclaimedStates++
}

func (l *OAuthStateLedger) accountNonceReclaimLocked(entry *ledgerEntry) {
	entry.nonceReclaimed = true
	l.stats.Nonces--
	switch entry.nonceStatus {
	case NonceFresh:
		l.stats.FreshNonces--
	case NonceBurned:
		l.stats.BurnedNonces--
	case NonceRetired:
		l.stats.RetiredNonces--
	}
	l.stats.ReclaimedNonces++
}

func (l *OAuthStateLedger) removeStateIndexLocked(entry *ledgerEntry) {
	delete(l.states.shards[entry.stateShard], entry.stateID)
	l.accountStateReclaimLocked(entry)
}

func (l *OAuthStateLedger) removeNonceIndexLocked(entry *ledgerEntry) {
	delete(l.nonces.shards[entry.nonceShard], entry.nonce)
	l.accountNonceReclaimLocked(entry)
}

func appendGenerationBucket(buckets *[]generationBucket, generation uint64, entry *ledgerEntry) {
	current := *buckets
	if count := len(current); count > 0 && current[count-1].generation == generation {
		current[count-1].entries = append(current[count-1].entries, entry)
		return
	}
	*buckets = append(current, generationBucket{generation: generation, entries: []*ledgerEntry{entry}})
}

func appendPendingBucket(buckets *[]pendingGenerationBucket, generation uint64, entry *ledgerEntry) {
	current := *buckets
	if count := len(current); count > 0 && current[count-1].generation == generation {
		if current[count-1].entries == nil {
			current[count-1].entries = make(map[string]*ledgerEntry)
		}
		current[count-1].entries[entry.stateID] = entry
		return
	}
	*buckets = append(current, pendingGenerationBucket{
		generation: generation,
		entries:    map[string]*ledgerEntry{entry.stateID: entry},
	})
}

func removePendingBucketEntry(buckets *[]pendingGenerationBucket, entry *ledgerEntry) {
	index := sort.Search(len(*buckets), func(i int) bool {
		return (*buckets)[i].generation >= entry.stateGeneration
	})
	if index == len(*buckets) || (*buckets)[index].generation != entry.stateGeneration {
		return
	}
	bucket := &(*buckets)[index]
	delete(bucket.entries, entry.stateID)
	if len(bucket.entries) == 0 {
		bucket.entries = nil
	}
}

func stateView(entry *ledgerEntry) StateRecord {
	return StateRecord{
		StateID:    entry.stateID,
		ClientID:   entry.clientID,
		Subject:    entry.subject,
		Status:     entry.stateStatus,
		Generation: entry.stateGeneration,
	}
}

func nonceView(entry *ledgerEntry) NonceRecord {
	return NonceRecord{
		Nonce:      entry.nonce,
		ClientID:   entry.clientID,
		Status:     entry.nonceStatus,
		Generation: entry.nonceGeneration,
	}
}

// validLedgerConfig reports whether the bounds are usable.
func validLedgerConfig(cfg LedgerConfig) bool {
	return cfg.MaxStates > 0 &&
		cfg.MaxClientStates > 0 &&
		cfg.StateLifetime > 0 &&
		cfg.NonceRetention > 0
}

type snapshotWriter struct {
	buf []byte
}

func (w *snapshotWriter) uvarint(value uint64) {
	var encoded [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(encoded[:], value)
	w.buf = append(w.buf, encoded[:n]...)
}

func (w *snapshotWriter) str(value string) {
	w.uvarint(uint64(len(value)))
	w.buf = append(w.buf, value...)
}

func (w *snapshotWriter) boolean(value bool) {
	if value {
		w.buf = append(w.buf, 1)
	} else {
		w.buf = append(w.buf, 0)
	}
}

func writeStats(w *snapshotWriter, stats LedgerStats) {
	w.uvarint(uint64(stats.States))
	w.uvarint(uint64(stats.Pending))
	w.uvarint(uint64(stats.Redeemed))
	w.uvarint(uint64(stats.Expired))
	w.uvarint(uint64(stats.Revoked))
	w.uvarint(uint64(stats.Issued))
	w.uvarint(uint64(stats.Redemptions))
	w.uvarint(uint64(stats.Expirations))
	w.uvarint(uint64(stats.Revocations))
	w.uvarint(uint64(stats.Nonces))
	w.uvarint(uint64(stats.FreshNonces))
	w.uvarint(uint64(stats.BurnedNonces))
	w.uvarint(uint64(stats.RetiredNonces))
	w.uvarint(uint64(stats.Sweeps))
	w.uvarint(uint64(stats.ReclaimedStates))
	w.uvarint(uint64(stats.ReclaimedNonces))
	w.uvarint(stats.Generation)
}

func writeSweepReport(w *snapshotWriter, report SweepReport) {
	w.uvarint(uint64(report.ReclaimedStates))
	w.uvarint(uint64(report.ReclaimedNonces))
	w.uvarint(uint64(report.Remaining))
	w.uvarint(report.Generation)
}

func writeEntry(w *snapshotWriter, entry *ledgerEntry) {
	w.str(entry.stateID)
	w.str(entry.clientID)
	w.str(entry.subject)
	w.str(entry.nonce)
	w.str(entry.stateStatus)
	w.uvarint(entry.stateGeneration)
	w.uvarint(entry.stateTerminalAt)
	w.str(entry.nonceStatus)
	w.uvarint(entry.nonceGeneration)
	w.uvarint(entry.nonceTerminalAt)
	w.boolean(entry.nonceReclaimed)
}

func writeBuckets(w *snapshotWriter, buckets []generationBucket) {
	w.uvarint(uint64(len(buckets)))
	for _, bucket := range buckets {
		w.uvarint(bucket.generation)
		w.uvarint(uint64(len(bucket.entries)))
		for _, entry := range bucket.entries {
			w.str(entry.stateID)
		}
	}
}

func writePendingBuckets(w *snapshotWriter, buckets []pendingGenerationBucket) {
	w.uvarint(uint64(len(buckets)))
	for _, bucket := range buckets {
		w.uvarint(bucket.generation)
		w.uvarint(uint64(len(bucket.entries)))
		for stateID := range bucket.entries {
			w.str(stateID)
		}
	}
}

type snapshotReader struct {
	data []byte
	off  int
}

func (r *snapshotReader) uvarint() (uint64, error) {
	if r.off >= len(r.data) {
		return 0, fmt.Errorf("%w: truncated varint", ErrBadSnapshot)
	}
	value, n := binary.Uvarint(r.data[r.off:])
	if n <= 0 {
		return 0, fmt.Errorf("%w: invalid varint", ErrBadSnapshot)
	}
	r.off += n
	return value, nil
}

func (r *snapshotReader) str() (string, error) {
	length, err := r.uvarint()
	if err != nil {
		return "", err
	}
	if length > uint64(len(r.data)-r.off) {
		return "", fmt.Errorf("%w: string out of bounds", ErrBadSnapshot)
	}
	start := r.off
	r.off += int(length)
	return string(r.data[start:r.off]), nil
}

func (r *snapshotReader) boolean() (bool, error) {
	if r.off >= len(r.data) {
		return false, fmt.Errorf("%w: truncated boolean", ErrBadSnapshot)
	}
	value := r.data[r.off]
	r.off++
	if value > 1 {
		return false, fmt.Errorf("%w: invalid boolean", ErrBadSnapshot)
	}
	return value == 1, nil
}

type snapshotState struct {
	cfg                  LedgerConfig
	generation           uint64
	stats                LedgerStats
	lastSweep            SweepReport
	limits               map[string]int
	states               map[string]*ledgerEntry
	nonces               map[string]*ledgerEntry
	redemptions          map[string]*Redemption
	pendingBuckets       []pendingGenerationBucket
	terminalStateBuckets []generationBucket
	retiredNonceBuckets  []generationBucket
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	if len(data) < snapshotHeaderSize || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, fmt.Errorf("%w: bad magic", ErrBadSnapshot)
	}
	storedChecksum := binary.BigEndian.Uint32(data[4:8])
	body := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != storedChecksum {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}

	r := &snapshotReader{data: body}
	version, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	if version != snapshotVersion {
		return nil, fmt.Errorf("%w: unsupported version", ErrBadSnapshot)
	}

	snapshot := &snapshotState{
		limits:      make(map[string]int),
		states:      make(map[string]*ledgerEntry),
		nonces:      make(map[string]*ledgerEntry),
		redemptions: make(map[string]*Redemption),
	}

	maxStates, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	maxClientStates, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	stateLifetime, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	nonceRetention, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	snapshot.cfg = LedgerConfig{
		MaxStates:       int(maxStates),
		MaxClientStates: int(maxClientStates),
		StateLifetime:   stateLifetime,
		NonceRetention:  nonceRetention,
	}
	if !validLedgerConfig(snapshot.cfg) {
		return nil, fmt.Errorf("%w: invalid configuration", ErrBadSnapshot)
	}

	snapshot.generation, err = r.uvarint()
	if err != nil {
		return nil, err
	}
	if snapshot.generation == 0 {
		return nil, fmt.Errorf("%w: invalid generation", ErrBadSnapshot)
	}

	stats, err := readSnapshotStats(r)
	if err != nil {
		return nil, err
	}
	snapshot.stats = stats

	report, err := readSnapshotReport(r)
	if err != nil {
		return nil, err
	}
	snapshot.lastSweep = report

	limitCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < limitCount; i++ {
		clientID, err := r.str()
		if err != nil {
			return nil, err
		}
		limit, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		if clientID == "" || limit == 0 {
			return nil, fmt.Errorf("%w: invalid client limit", ErrBadSnapshot)
		}
		if _, exists := snapshot.limits[clientID]; exists {
			return nil, fmt.Errorf("%w: duplicate client limit", ErrBadSnapshot)
		}
		snapshot.limits[clientID] = int(limit)
	}

	stateCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	rows := make([]*ledgerEntry, 0, stateCount)
	for i := uint64(0); i < stateCount; i++ {
		entry, err := readEntry(r, snapshot.generation)
		if err != nil {
			return nil, err
		}
		if _, exists := snapshot.states[entry.stateID]; exists {
			return nil, fmt.Errorf("%w: duplicate state", ErrBadSnapshot)
		}
		snapshot.states[entry.stateID] = entry
		rows = append(rows, entry)

		if !entry.nonceReclaimed {
			if _, exists := snapshot.nonces[entry.nonce]; exists {
				return nil, fmt.Errorf("%w: duplicate nonce", ErrBadSnapshot)
			}
			snapshot.nonces[entry.nonce] = entry
		}
	}

	redemptionCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < redemptionCount; i++ {
		record := &Redemption{}
		if record.StateID, err = r.str(); err != nil {
			return nil, err
		}
		if record.ClientID, err = r.str(); err != nil {
			return nil, err
		}
		if record.Subject, err = r.str(); err != nil {
			return nil, err
		}
		if record.Nonce, err = r.str(); err != nil {
			return nil, err
		}
		record.Generation, err = r.uvarint()
		if err != nil {
			return nil, err
		}
		if record.StateID == "" || record.ClientID == "" || record.Subject == "" || record.Nonce == "" || record.Generation == 0 {
			return nil, fmt.Errorf("%w: invalid redemption", ErrBadSnapshot)
		}
		if _, exists := snapshot.redemptions[record.StateID]; exists {
			return nil, fmt.Errorf("%w: duplicate redemption", ErrBadSnapshot)
		}
		if state, ok := snapshot.states[record.StateID]; ok {
			if state.stateStatus != StateRedeemed ||
				state.clientID != record.ClientID ||
				state.subject != record.Subject ||
				state.nonce != record.Nonce ||
				state.stateTerminalAt != record.Generation {
				return nil, fmt.Errorf("%w: redemption does not match state", ErrBadSnapshot)
			}
		}
		snapshot.redemptions[record.StateID] = record
	}
	for _, entry := range snapshot.states {
		if entry.stateStatus == StateRedeemed {
			if _, ok := snapshot.redemptions[entry.stateID]; !ok {
				return nil, fmt.Errorf("%w: redeemed state lacks redemption", ErrBadSnapshot)
			}
		}
	}

	if snapshot.pendingBuckets, err = readPendingBuckets(r, snapshot.states); err != nil {
		return nil, err
	}
	if snapshot.terminalStateBuckets, err = readBuckets(r, snapshot.states); err != nil {
		return nil, err
	}
	if snapshot.retiredNonceBuckets, err = readBuckets(r, snapshot.states); err != nil {
		return nil, err
	}

	if r.off != len(r.data) {
		return nil, fmt.Errorf("%w: trailing snapshot bytes", ErrBadSnapshot)
	}
	return snapshot, nil
}

func readSnapshotStats(r *snapshotReader) (LedgerStats, error) {
	values := make([]uint64, 17)
	for i := range values {
		value, err := r.uvarint()
		if err != nil {
			return LedgerStats{}, err
		}
		values[i] = value
	}
	return LedgerStats{
		States:          int(values[0]),
		Pending:         int(values[1]),
		Redeemed:        int(values[2]),
		Expired:         int(values[3]),
		Revoked:         int(values[4]),
		Issued:          int(values[5]),
		Redemptions:     int(values[6]),
		Expirations:     int(values[7]),
		Revocations:     int(values[8]),
		Nonces:          int(values[9]),
		FreshNonces:     int(values[10]),
		BurnedNonces:    int(values[11]),
		RetiredNonces:   int(values[12]),
		Sweeps:          int(values[13]),
		ReclaimedStates: int(values[14]),
		ReclaimedNonces: int(values[15]),
		Generation:      values[16],
	}, nil
}

func readSnapshotReport(r *snapshotReader) (SweepReport, error) {
	var report SweepReport
	values := make([]uint64, 4)
	for i := range values {
		value, err := r.uvarint()
		if err != nil {
			return SweepReport{}, err
		}
		values[i] = value
	}
	report.ReclaimedStates = int(values[0])
	report.ReclaimedNonces = int(values[1])
	report.Remaining = int(values[2])
	report.Generation = values[3]
	return report, nil
}

func readEntry(r *snapshotReader, currentGeneration uint64) (*ledgerEntry, error) {
	entry := &ledgerEntry{}
	var err error
	if entry.stateID, err = r.str(); err != nil {
		return nil, err
	}
	if entry.clientID, err = r.str(); err != nil {
		return nil, err
	}
	if entry.subject, err = r.str(); err != nil {
		return nil, err
	}
	if entry.nonce, err = r.str(); err != nil {
		return nil, err
	}
	if entry.stateStatus, err = r.str(); err != nil {
		return nil, err
	}
	if entry.stateGeneration, err = r.uvarint(); err != nil {
		return nil, err
	}
	if entry.stateTerminalAt, err = r.uvarint(); err != nil {
		return nil, err
	}
	if entry.nonceStatus, err = r.str(); err != nil {
		return nil, err
	}
	if entry.nonceGeneration, err = r.uvarint(); err != nil {
		return nil, err
	}
	if entry.nonceTerminalAt, err = r.uvarint(); err != nil {
		return nil, err
	}
	if entry.nonceReclaimed, err = r.boolean(); err != nil {
		return nil, err
	}
	if err := validateSnapshotEntry(entry, currentGeneration); err != nil {
		return nil, err
	}
	return entry, nil
}

func validateSnapshotEntry(entry *ledgerEntry, currentGeneration uint64) error {
	if entry.stateID == "" || entry.clientID == "" || entry.subject == "" || entry.nonce == "" {
		return fmt.Errorf("%w: empty identity", ErrBadSnapshot)
	}
	if entry.stateGeneration == 0 || entry.nonceGeneration != entry.stateGeneration {
		return fmt.Errorf("%w: invalid generation", ErrBadSnapshot)
	}
	if entry.stateGeneration > currentGeneration || entry.stateTerminalAt > currentGeneration || entry.nonceTerminalAt > currentGeneration {
		return fmt.Errorf("%w: generation beyond snapshot", ErrBadSnapshot)
	}

	switch entry.stateStatus {
	case StatePending:
		if entry.stateTerminalAt != 0 {
			return fmt.Errorf("%w: pending state has terminal generation", ErrBadSnapshot)
		}
	case StateRedeemed, StateExpired, StateRevoked:
		if entry.stateTerminalAt < entry.stateGeneration {
			return fmt.Errorf("%w: invalid state terminal generation", ErrBadSnapshot)
		}
	default:
		return fmt.Errorf("%w: invalid state status", ErrBadSnapshot)
	}

	switch entry.nonceStatus {
	case NonceFresh:
		if entry.nonceTerminalAt != 0 || entry.nonceReclaimed {
			return fmt.Errorf("%w: invalid fresh nonce", ErrBadSnapshot)
		}
	case NonceBurned, NonceRetired:
		if entry.nonceTerminalAt == 0 {
			return fmt.Errorf("%w: terminal nonce lacks generation", ErrBadSnapshot)
		}
	default:
		return fmt.Errorf("%w: invalid nonce status", ErrBadSnapshot)
	}

	switch entry.stateStatus {
	case StateRedeemed:
		if entry.nonceStatus != NonceBurned || entry.nonceTerminalAt != entry.stateTerminalAt {
			return fmt.Errorf("%w: redeemed state/nonce mismatch", ErrBadSnapshot)
		}
	case StateExpired, StateRevoked:
		if entry.nonceStatus != NonceRetired || entry.nonceTerminalAt > entry.stateTerminalAt {
			return fmt.Errorf("%w: terminal state/nonce mismatch", ErrBadSnapshot)
		}
	case StatePending:
		if entry.nonceStatus == NonceBurned {
			return fmt.Errorf("%w: pending state has burned nonce", ErrBadSnapshot)
		}
	}
	return nil
}

func readBuckets(r *snapshotReader, states map[string]*ledgerEntry) ([]generationBucket, error) {
	count, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	buckets := make([]generationBucket, 0, count)
	var previousGeneration uint64
	for i := uint64(0); i < count; i++ {
		generation, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		if i > 0 && generation <= previousGeneration {
			return nil, fmt.Errorf("%w: unsorted bucket generation", ErrBadSnapshot)
		}
		previousGeneration = generation

		entryCount, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		bucket := generationBucket{generation: generation, entries: make([]*ledgerEntry, 0, entryCount)}
		for j := uint64(0); j < entryCount; j++ {
			stateID, err := r.str()
			if err != nil {
				return nil, err
			}
			entry, ok := states[stateID]
			if !ok {
				return nil, fmt.Errorf("%w: bucket references unknown state", ErrBadSnapshot)
			}
			bucket.entries = append(bucket.entries, entry)
		}
		buckets = append(buckets, bucket)
	}
	return buckets, nil
}

func readPendingBuckets(r *snapshotReader, states map[string]*ledgerEntry) ([]pendingGenerationBucket, error) {
	count, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	buckets := make([]pendingGenerationBucket, 0, count)
	var previousGeneration uint64
	for i := uint64(0); i < count; i++ {
		generation, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		if i > 0 && generation <= previousGeneration {
			return nil, fmt.Errorf("%w: unsorted pending bucket generation", ErrBadSnapshot)
		}
		previousGeneration = generation

		entryCount, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		bucket := pendingGenerationBucket{
			generation: generation,
			entries:    make(map[string]*ledgerEntry, entryCount),
		}
		for j := uint64(0); j < entryCount; j++ {
			stateID, err := r.str()
			if err != nil {
				return nil, err
			}
			entry, ok := states[stateID]
			if !ok {
				return nil, fmt.Errorf("%w: pending bucket references unknown state", ErrBadSnapshot)
			}
			if _, exists := bucket.entries[stateID]; exists {
				return nil, fmt.Errorf("%w: duplicate pending bucket reference", ErrBadSnapshot)
			}
			bucket.entries[stateID] = entry
		}
		buckets = append(buckets, bucket)
	}
	return buckets, nil
}
