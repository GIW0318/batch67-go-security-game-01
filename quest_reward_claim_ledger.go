package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the reward claim ledger.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrTierUndefined     = errors.New("reward tier is not defined")
	ErrTierExists        = errors.New("reward tier already exists")
	ErrTierLimit         = errors.New("reward tier capacity reached")
	ErrTierQuota         = errors.New("reward tier quota exhausted")
	ErrQuestUndefined    = errors.New("quest is not defined")
	ErrQuestExists       = errors.New("quest definition already exists")
	ErrQuestLimit        = errors.New("quest definition capacity reached")
	ErrPlayerLimit       = errors.New("player capacity reached")
	ErrCompletionLimit   = errors.New("completion capacity reached")
	ErrCompletionMissing = errors.New("completion record not found")
	ErrCompletionExpired = errors.New("completion record has expired")
	ErrAlreadyComplete   = errors.New("quest is already complete")
	ErrNotComplete       = errors.New("quest is not complete yet")
	ErrAlreadyClaimed    = errors.New("reward has already been claimed")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Config bounds one reward claim ledger.
type Config struct {
	MaxTiers       int // reward tiers that may be defined
	MaxQuests      int // quest definitions that may be registered
	MaxPlayers     int // players that may hold completion or claim records
	MaxCompletions int // live completion records
	MaxTarget      int // highest completion count a quest may declare
	ClaimBudget    int // completion records one settlement or expiry pass may inspect
}

// RewardTier is one registered reward tier. A claim at this tier pays Base
// plus Base*BonusPct/100, and the tier pays at most MaxClaims claims in total.
type RewardTier struct {
	TierID    string
	Base      int
	BonusPct  int
	MaxClaims int
}

// QuestDef is one registered quest definition.
type QuestDef struct {
	QuestID string
	TierID  string
	Target  int
}

// Completion is the visible state of one player quest completion.
type Completion struct {
	PlayerID string
	QuestID  string
	Count    int
	Target   int
	Claimed  bool
	Expired  bool
	Cycle    uint64
	Revision uint64
}

// ClaimRecord is one immutable reward claim in the ledger.
type ClaimRecord struct {
	PlayerID string
	QuestID  string
	TierID   string
	Amount   int
	Cycle    uint64
	Revision uint64
	Sequence uint64
}

// ClaimReceipt is the outcome of one accepted reward claim.
type ClaimReceipt struct {
	PlayerID string
	QuestID  string
	TierID   string
	Amount   int
	Cycle    uint64
	Revision uint64
	Sequence uint64
}

// SettlementReport is the outcome of one bounded settlement pass over a tier.
type SettlementReport struct {
	TierID     string
	Paid       int // claims paid by this pass
	Amount     int // reward amount paid by this pass
	Retained   int // eligible completions left unpaid in the tier
	BudgetLeft int // inspection budget the pass did not use
	Generation uint64
}

// ReconcileReport is the outcome of one bounded expiry pass.
type ReconcileReport struct {
	Cycle      uint64
	Examined   int // completion records inspected by this pass
	Expired    int // inspected records moved to the expired state
	Retained   int // unclaimed, unexpired completions still pending
	BudgetLeft int
	Generation uint64
}

// CompactionReport is the outcome of one compaction pass.
type CompactionReport struct {
	EntriesBefore int
	EntriesAfter  int
	Dropped       int // expired completion records removed
	PlayersBefore int
	PlayersAfter  int
	Generation    uint64
}

// LedgerStats counts the activity of one ledger.
type LedgerStats struct {
	Tiers       int
	Quests      int
	Players     int
	Completions int
	Pending     int
	Claims      int64
	Paid        int64
	Expired     int64
	Settled     int64
	Rejected    int64
	Generation  uint64
}

type completionKey struct {
	playerID string
	questID  string
}

type claimKey struct {
	playerID string
	questID  string
}

// completionEntry is one live completion record. The two heap indexes keep
// direct claims, settlement and expiry bounded without rescanning the ledger.
type completionEntry struct {
	completion  Completion
	tier        *tierState
	tierIndex   int
	expiryIndex int
}

type playerJournal struct {
	completions []*completionEntry
	claims      []*ClaimRecord
}

type tierState struct {
	def      RewardTier
	claims   int
	paid     int64
	quests   []string
	eligible tierQueue
}

// tierQueue orders eligible completions by revision. It is an indexed heap so
// an arbitrary claim can retire its entry in logarithmic time.
type tierQueue []*completionEntry

func (q tierQueue) Len() int { return len(q) }

func (q tierQueue) Less(i, j int) bool {
	return q[i].completion.Revision < q[j].completion.Revision
}

func (q tierQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].tierIndex = i
	q[j].tierIndex = j
}

func (q *tierQueue) Push(value any) {
	entry := value.(*completionEntry)
	entry.tierIndex = len(*q)
	*q = append(*q, entry)
}

func (q *tierQueue) Pop() any {
	old := *q
	last := len(old) - 1
	entry := old[last]
	old[last] = nil
	*q = old[:last]
	entry.tierIndex = -1
	return entry
}

func (q *tierQueue) push(entry *completionEntry) {
	heap.Push(q, entry)
}

func (q *tierQueue) pop() *completionEntry {
	if len(*q) == 0 {
		return nil
	}
	return heap.Pop(q).(*completionEntry)
}

func (q *tierQueue) remove(entry *completionEntry) {
	if entry.tierIndex >= 0 {
		heap.Remove(q, entry.tierIndex)
	}
}

func (q *tierQueue) fix(entry *completionEntry) {
	if entry.tierIndex >= 0 {
		heap.Fix(q, entry.tierIndex)
	}
}

// expiryQueue orders records by (cycle, revision), so an expiry pass can stop
// as soon as the first cycle that is not stale reaches the front.
type expiryQueue []*completionEntry

func (q expiryQueue) Len() int { return len(q) }

func (q expiryQueue) Less(i, j int) bool {
	left, right := q[i].completion, q[j].completion
	if left.Cycle != right.Cycle {
		return left.Cycle < right.Cycle
	}
	return left.Revision < right.Revision
}

func (q expiryQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].expiryIndex = i
	q[j].expiryIndex = j
}

func (q *expiryQueue) Push(value any) {
	entry := value.(*completionEntry)
	entry.expiryIndex = len(*q)
	*q = append(*q, entry)
}

func (q *expiryQueue) Pop() any {
	old := *q
	last := len(old) - 1
	entry := old[last]
	old[last] = nil
	*q = old[:last]
	entry.expiryIndex = -1
	return entry
}

func (q *expiryQueue) push(entry *completionEntry) {
	heap.Push(q, entry)
}

func (q *expiryQueue) pop() *completionEntry {
	if len(*q) == 0 {
		return nil
	}
	return heap.Pop(q).(*completionEntry)
}

func (q *expiryQueue) remove(entry *completionEntry) {
	if entry.expiryIndex >= 0 {
		heap.Remove(q, entry.expiryIndex)
	}
}

func (q *expiryQueue) fix(entry *completionEntry) {
	if entry.expiryIndex >= 0 {
		heap.Fix(q, entry.expiryIndex)
	}
}

func (q *expiryQueue) peek() *completionEntry {
	if len(*q) == 0 {
		return nil
	}
	return (*q)[0]
}

// QuestRewardClaimLedger arbitrates reward tiers, quest definitions, per-player
// completion records, single-shot reward claims and the indexes that keep
// per-tier and per-cycle work bounded.
type QuestRewardClaimLedger struct {
	cfg Config

	mu          sync.Mutex
	generation  uint64
	cycle       uint64
	revision    uint64
	sequence    uint64
	tiers       map[string]*tierState
	quests      map[string]QuestDef
	players     map[string]*playerJournal
	completions map[completionKey]*completionEntry
	claims      map[claimKey]*ClaimRecord
	expiry      expiryQueue
	expired     []*completionEntry
	stats       LedgerStats
}

// NewQuestRewardClaimLedger builds a usable, empty ledger with the given
// bounds. The ledger starts at generation 1, cycle 0, revision 0 and sequence 0.
func NewQuestRewardClaimLedger(cfg Config) *QuestRewardClaimLedger {
	return &QuestRewardClaimLedger{
		cfg:         cfg,
		generation:  1,
		tiers:       make(map[string]*tierState),
		quests:      make(map[string]QuestDef),
		players:     make(map[string]*playerJournal),
		completions: make(map[completionKey]*completionEntry),
		claims:      make(map[claimKey]*ClaimRecord),
		stats:       LedgerStats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxTiers > 0 &&
		cfg.MaxQuests > 0 &&
		cfg.MaxPlayers > 0 &&
		cfg.MaxCompletions > 0 &&
		cfg.MaxTarget > 0 &&
		cfg.ClaimBudget > 0
}

func (l *QuestRewardClaimLedger) reject(err error) error {
	l.stats.Rejected++
	return err
}

func (l *QuestRewardClaimLedger) advanceGeneration() {
	l.generation++
	l.stats.Generation = l.generation
}

// Config returns the bounds the ledger was built with.
func (l *QuestRewardClaimLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds without touching registered tiers, quest
// definitions, completion records or claim records. A bound that is not
// positive is rejected and leaves the configuration unchanged. Existing state
// above a narrowed bound is retained; only new growth is blocked.
func (l *QuestRewardClaimLedger) Configure(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(cfg) {
		return l.reject(ErrInvalidArgument)
	}
	l.cfg = cfg
	return nil
}

// Generation reports the current index generation.
func (l *QuestRewardClaimLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Cycle reports the current reward cycle.
func (l *QuestRewardClaimLedger) Cycle() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cycle
}

// AdvanceCycle moves the ledger to the next reward cycle and returns it.
func (l *QuestRewardClaimLedger) AdvanceCycle() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cycle++
	return l.cycle
}

// Stats returns the counters of the ledger.
func (l *QuestRewardClaimLedger) Stats() LedgerStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	stats := l.stats
	stats.Tiers = len(l.tiers)
	stats.Quests = len(l.quests)
	stats.Players = len(l.players)
	stats.Completions = len(l.completions)
	stats.Generation = l.generation
	return stats
}

// PendingClaims reports how many completions are complete, unclaimed and not
// expired.
func (l *QuestRewardClaimLedger) PendingClaims() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Pending
}

// DefineTier registers one reward tier. The identifier must not be empty, the
// base must not be negative, the bonus percentage must be between 0 and 200 and
// the claim quota must be positive. Registering a tier does not advance the
// revision.
func (l *QuestRewardClaimLedger) DefineTier(tier RewardTier) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if tier.TierID == "" || tier.Base < 0 || tier.BonusPct < 0 || tier.BonusPct > 200 || tier.MaxClaims <= 0 {
		return l.reject(ErrInvalidArgument)
	}
	if _, exists := l.tiers[tier.TierID]; exists {
		return l.reject(ErrTierExists)
	}
	if len(l.tiers) >= l.cfg.MaxTiers {
		return l.reject(ErrTierLimit)
	}
	l.tiers[tier.TierID] = &tierState{def: tier}
	return nil
}

// Tier reports one registered reward tier.
func (l *QuestRewardClaimLedger) Tier(tierID string) (RewardTier, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	tier, ok := l.tiers[tierID]
	if !ok {
		return RewardTier{}, false
	}
	return tier.def, true
}

// Tiers reports every registered reward tier in ascending identifier order.
func (l *QuestRewardClaimLedger) Tiers() []RewardTier {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := make([]RewardTier, 0, len(l.tiers))
	for _, tier := range l.tiers {
		result = append(result, tier.def)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].TierID < result[j].TierID })
	return result
}

// DefineQuest registers one quest definition against an existing reward tier.
// The identifier must not be empty, the target must be between 1 and MaxTarget
// and the identifier must not already be registered. Registering a definition
// does not advance the revision.
func (l *QuestRewardClaimLedger) DefineQuest(def QuestDef) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if def.QuestID == "" || def.Target <= 0 || def.Target > l.cfg.MaxTarget {
		return l.reject(ErrInvalidArgument)
	}
	tier, ok := l.tiers[def.TierID]
	if !ok {
		return l.reject(ErrTierUndefined)
	}
	if _, exists := l.quests[def.QuestID]; exists {
		return l.reject(ErrQuestExists)
	}
	if len(l.quests) >= l.cfg.MaxQuests {
		return l.reject(ErrQuestLimit)
	}
	l.quests[def.QuestID] = def
	index := sort.SearchStrings(tier.quests, def.QuestID)
	tier.quests = append(tier.quests, "")
	copy(tier.quests[index+1:], tier.quests[index:])
	tier.quests[index] = def.QuestID
	return nil
}

// Quest reports one registered quest definition.
func (l *QuestRewardClaimLedger) Quest(questID string) (QuestDef, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	def, ok := l.quests[questID]
	return def, ok
}

// Quests reports every registered quest definition in ascending identifier
// order.
func (l *QuestRewardClaimLedger) Quests() []QuestDef {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := make([]QuestDef, 0, len(l.quests))
	for _, def := range l.quests {
		result = append(result, def)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].QuestID < result[j].QuestID })
	return result
}

// QuestsInTier reports the quest definitions of one tier in ascending
// identifier order.
func (l *QuestRewardClaimLedger) QuestsInTier(tierID string) []QuestDef {
	l.mu.Lock()
	defer l.mu.Unlock()
	tier, ok := l.tiers[tierID]
	if !ok {
		return []QuestDef{}
	}
	result := make([]QuestDef, 0, len(tier.quests))
	for _, questID := range tier.quests {
		result = append(result, l.quests[questID])
	}
	return result
}

// RecordCompletion adds one completion step for one player quest. The quest
// must be registered, the player and quest identifiers must not be empty, the
// completion count is capped at the quest target and a player may hold at most
// one completion record per quest. Starting a record captures the current cycle
// and advances the revision; every accepted step advances the revision.
// Completing a record that already reached its target, or one that was already
// claimed or expired, is rejected.
func (l *QuestRewardClaimLedger) RecordCompletion(playerID, questID string) (Completion, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if playerID == "" || questID == "" {
		return Completion{}, l.reject(ErrInvalidArgument)
	}
	def, ok := l.quests[questID]
	if !ok {
		return Completion{}, l.reject(ErrQuestUndefined)
	}
	key := completionKey{playerID: playerID, questID: def.QuestID}
	entry, exists := l.completions[key]
	if exists {
		switch {
		case entry.completion.Expired:
			return Completion{}, l.reject(ErrCompletionExpired)
		case entry.completion.Claimed:
			return Completion{}, l.reject(ErrAlreadyClaimed)
		case entry.completion.Count >= entry.completion.Target:
			return Completion{}, l.reject(ErrAlreadyComplete)
		}
		l.revision++
		entry.completion.Count++
		entry.completion.Revision = l.revision
		l.expiry.fix(entry)
		if entry.completion.Count >= entry.completion.Target {
			entry.tier.eligible.push(entry)
			l.stats.Pending++
		}
		return entry.completion, nil
	}

	journal := l.players[playerID]
	if journal == nil && len(l.players) >= l.cfg.MaxPlayers {
		return Completion{}, l.reject(ErrPlayerLimit)
	}
	if len(l.completions) >= l.cfg.MaxCompletions {
		return Completion{}, l.reject(ErrCompletionLimit)
	}
	if journal == nil {
		journal = &playerJournal{}
		l.players[playerID] = journal
	}
	l.revision++
	completion := Completion{
		PlayerID: playerID,
		QuestID:  def.QuestID,
		Count:    1,
		Target:   def.Target,
		Cycle:    l.cycle,
		Revision: l.revision,
	}
	entry = &completionEntry{
		completion:  completion,
		tier:        l.tiers[def.TierID],
		tierIndex:   -1,
		expiryIndex: -1,
	}
	l.completions[key] = entry
	journal.completions = append(journal.completions, entry)
	l.expiry.push(entry)
	if completion.Count >= completion.Target {
		entry.tier.eligible.push(entry)
		l.stats.Pending++
	}
	return completion, nil
}

// Completion reports one completion record, including records that were
// claimed or expired but not compacted yet.
func (l *QuestRewardClaimLedger) Completion(playerID, questID string) (Completion, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.completions[completionKey{playerID: playerID, questID: questID}]
	if !ok {
		return Completion{}, false
	}
	return entry.completion, true
}

// PlayerCompletions reports every completion record of one player in ascending
// quest identifier order, including claimed and expired records.
func (l *QuestRewardClaimLedger) PlayerCompletions(playerID string) []Completion {
	l.mu.Lock()
	defer l.mu.Unlock()
	journal := l.players[playerID]
	if journal == nil {
		return []Completion{}
	}
	result := make([]Completion, 0, len(journal.completions))
	for _, entry := range journal.completions {
		result = append(result, entry.completion)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].QuestID < result[j].QuestID })
	return result
}

func (l *QuestRewardClaimLedger) rewardAmount(tier *tierState) int {
	return tier.def.Base + tier.def.Base*tier.def.BonusPct/100
}

// pay claims one eligible completion. The caller has already made sure the
// completion is complete, unclaimed and unexpired and the tier has quota left.
func (l *QuestRewardClaimLedger) pay(entry *completionEntry) int {
	tier := entry.tier
	tier.eligible.remove(entry)
	l.expiry.remove(entry)
	if entry.completion.Count >= entry.completion.Target {
		l.stats.Pending--
	}

	l.revision++
	l.sequence++
	entry.completion.Claimed = true
	entry.completion.Revision = l.revision
	amount := l.rewardAmount(tier)
	record := &ClaimRecord{
		PlayerID: entry.completion.PlayerID,
		QuestID:  entry.completion.QuestID,
		TierID:   tier.def.TierID,
		Amount:   amount,
		Cycle:    l.cycle,
		Revision: l.revision,
		Sequence: l.sequence,
	}
	l.claims[claimKey{playerID: record.PlayerID, questID: record.QuestID}] = record
	journal := l.players[record.PlayerID]
	journal.claims = append(journal.claims, record)
	tier.claims++
	tier.paid += int64(amount)
	l.stats.Claims++
	l.stats.Paid += int64(amount)
	return amount
}

// Claim pays the reward of one complete, unclaimed completion exactly once.
// The player and quest identifiers must not be empty, the quest must be
// registered and the completion record must exist. An accepted claim moves the
// record to claimed, consumes one unit of the tier quota, appends one immutable
// claim record, advances the revision and the claim sequence and returns the
// paid amount. Repeating a claim, claiming an incomplete, expired or unknown
// record and claiming beyond the tier quota are rejected.
func (l *QuestRewardClaimLedger) Claim(playerID, questID string) (ClaimReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if playerID == "" || questID == "" {
		return ClaimReceipt{}, l.reject(ErrInvalidArgument)
	}
	def, ok := l.quests[questID]
	if !ok {
		return ClaimReceipt{}, l.reject(ErrQuestUndefined)
	}
	entry, ok := l.completions[completionKey{playerID: playerID, questID: def.QuestID}]
	if !ok {
		return ClaimReceipt{}, l.reject(ErrCompletionMissing)
	}
	switch {
	case entry.completion.Expired:
		return ClaimReceipt{}, l.reject(ErrCompletionExpired)
	case entry.completion.Claimed:
		return ClaimReceipt{}, l.reject(ErrAlreadyClaimed)
	case entry.completion.Count < entry.completion.Target:
		return ClaimReceipt{}, l.reject(ErrNotComplete)
	}
	tier := entry.tier
	if tier.claims >= tier.def.MaxClaims {
		return ClaimReceipt{}, l.reject(ErrTierQuota)
	}
	amount := l.pay(entry)
	return ClaimReceipt{
		PlayerID: entry.completion.PlayerID,
		QuestID:  entry.completion.QuestID,
		TierID:   tier.def.TierID,
		Amount:   amount,
		Cycle:    l.cycle,
		Revision: entry.completion.Revision,
		Sequence: l.sequence,
	}, nil
}

// LookupClaim reports the claim record of one player quest.
func (l *QuestRewardClaimLedger) LookupClaim(playerID, questID string) (ClaimRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, ok := l.claims[claimKey{playerID: playerID, questID: questID}]
	if !ok {
		return ClaimRecord{}, false
	}
	return *record, true
}

// PlayerClaims reports the claim records of one player in claim sequence order.
func (l *QuestRewardClaimLedger) PlayerClaims(playerID string) []ClaimRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	journal := l.players[playerID]
	if journal == nil {
		return []ClaimRecord{}
	}
	result := make([]ClaimRecord, 0, len(journal.claims))
	for _, record := range journal.claims {
		result = append(result, *record)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Sequence < result[j].Sequence })
	return result
}

// ClaimsInTier reports how many claims one tier has paid.
func (l *QuestRewardClaimLedger) ClaimsInTier(tierID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	tier, ok := l.tiers[tierID]
	if !ok {
		return 0
	}
	return tier.claims
}

// TierPaid reports the total reward amount one tier has paid.
func (l *QuestRewardClaimLedger) TierPaid(tierID string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	tier, ok := l.tiers[tierID]
	if !ok {
		return 0
	}
	return tier.paid
}

// TierRemaining reports how many claims one tier may still pay.
func (l *QuestRewardClaimLedger) TierRemaining(tierID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	tier, ok := l.tiers[tierID]
	if !ok {
		return 0
	}
	remaining := tier.def.MaxClaims - tier.claims
	if remaining < 0 {
		return 0
	}
	return remaining
}

// SettleTier pays eligible completions of one tier, oldest first, inspecting at
// most ClaimBudget records and paying at most the remaining tier quota. An
// unknown tier and a tier whose quota is already exhausted are rejected. Each
// accepted payment appends a claim record exactly like a direct claim. A pass
// that pays nothing leaves the generation unchanged.
func (l *QuestRewardClaimLedger) SettleTier(tierID string) (SettlementReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	tier, ok := l.tiers[tierID]
	if !ok {
		return SettlementReport{}, l.reject(ErrTierUndefined)
	}
	if tier.claims >= tier.def.MaxClaims {
		return SettlementReport{}, l.reject(ErrTierQuota)
	}
	budget := l.cfg.ClaimBudget
	if budget < 0 {
		budget = 0
	}
	paid := 0
	amount := 0
	for paid < budget && tier.claims < tier.def.MaxClaims {
		entry := tier.eligible.pop()
		if entry == nil {
			break
		}
		amount += l.pay(entry)
		paid++
	}
	if paid > 0 {
		l.advanceGeneration()
	}
	l.stats.Settled += int64(paid)
	return SettlementReport{
		TierID:     tierID,
		Paid:       paid,
		Amount:     amount,
		Retained:   len(tier.eligible),
		BudgetLeft: budget - paid,
		Generation: l.generation,
	}, nil
}

// Reconcile expires at most ClaimBudget unclaimed completions, oldest first,
// whose cycle is older than the given cycle. Expired records stop counting as
// pending and can no longer be claimed or advanced. A pass that expires nothing
// leaves the generation unchanged.
func (l *QuestRewardClaimLedger) Reconcile(cycle uint64) (ReconcileReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	budget := l.cfg.ClaimBudget
	if budget < 0 {
		budget = 0
	}
	examined := 0
	for examined < budget {
		entry := l.expiry.peek()
		if entry == nil || entry.completion.Cycle >= cycle {
			break
		}
		l.expiry.pop()
		entry.tier.eligible.remove(entry)
		if entry.completion.Count >= entry.completion.Target {
			l.stats.Pending--
		}
		entry.completion.Expired = true
		l.expired = append(l.expired, entry)
		l.stats.Expired++
		examined++
	}
	if examined > 0 {
		l.advanceGeneration()
	}
	return ReconcileReport{
		Cycle:      cycle,
		Examined:   examined,
		Expired:    examined,
		Retained:   len(l.expiry),
		BudgetLeft: budget - examined,
		Generation: l.generation,
	}, nil
}

// Compact removes every expired completion record and every player journal
// that becomes empty. Claimed completion records, claim records, tiers and quest
// definitions are preserved. A pass that removes anything advances the
// generation.
func (l *QuestRewardClaimLedger) Compact() (CompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entriesBefore := len(l.completions)
	playersBefore := len(l.players)
	affected := make(map[string]struct{})
	dropped := 0
	for _, entry := range l.expired {
		key := completionKey{playerID: entry.completion.PlayerID, questID: entry.completion.QuestID}
		if l.completions[key] != entry {
			continue
		}
		delete(l.completions, key)
		affected[entry.completion.PlayerID] = struct{}{}
		dropped++
	}
	for playerID := range affected {
		journal := l.players[playerID]
		if journal == nil {
			continue
		}
		old := journal.completions
		kept := old[:0]
		for _, entry := range old {
			if !entry.completion.Expired {
				kept = append(kept, entry)
			}
		}
		for i := len(kept); i < len(old); i++ {
			old[i] = nil
		}
		journal.completions = kept
		if len(journal.completions) == 0 && len(journal.claims) == 0 {
			delete(l.players, playerID)
		}
	}
	l.expired = nil
	if dropped > 0 {
		// Compaction reclaims the ordering gaps left by dropped records. The
		// next live revision starts immediately after the retained maximum.
		maxRevision := uint64(0)
		for _, entry := range l.completions {
			if entry.completion.Revision > maxRevision {
				maxRevision = entry.completion.Revision
			}
		}
		for _, record := range l.claims {
			if record.Revision > maxRevision {
				maxRevision = record.Revision
			}
		}
		l.revision = maxRevision + 1
		l.advanceGeneration()
	}
	return CompactionReport{
		EntriesBefore: entriesBefore,
		EntriesAfter:  len(l.completions),
		Dropped:       dropped,
		PlayersBefore: playersBefore,
		PlayersAfter:  len(l.players),
		Generation:    l.generation,
	}, nil
}

const (
	snapshotMagic   = "quest-reward-claim-ledger"
	snapshotVersion = 1
)

type snapshotTier struct {
	TierID    string
	Base      int
	BonusPct  int
	MaxClaims int
	Claims    int
	Paid      int64
}

type snapshotData struct {
	Magic       string
	Version     int
	Config      Config
	Generation  uint64
	Cycle       uint64
	Revision    uint64
	Sequence    uint64
	Tiers       []snapshotTier
	Quests      []QuestDef
	Completions []Completion
	Claims      []ClaimRecord
	Stats       LedgerStats
}

func (l *QuestRewardClaimLedger) snapshotData() snapshotData {
	stats := l.stats
	stats.Tiers = len(l.tiers)
	stats.Quests = len(l.quests)
	stats.Players = len(l.players)
	stats.Completions = len(l.completions)
	stats.Generation = l.generation
	data := snapshotData{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     l.cfg,
		Generation: l.generation,
		Cycle:      l.cycle,
		Revision:   l.revision,
		Sequence:   l.sequence,
		Stats:      stats,
	}
	tierIDs := make([]string, 0, len(l.tiers))
	for tierID := range l.tiers {
		tierIDs = append(tierIDs, tierID)
	}
	sort.Strings(tierIDs)
	data.Tiers = make([]snapshotTier, 0, len(tierIDs))
	for _, tierID := range tierIDs {
		tier := l.tiers[tierID]
		data.Tiers = append(data.Tiers, snapshotTier{
			TierID:    tier.def.TierID,
			Base:      tier.def.Base,
			BonusPct:  tier.def.BonusPct,
			MaxClaims: tier.def.MaxClaims,
			Claims:    tier.claims,
			Paid:      tier.paid,
		})
	}
	for _, def := range l.quests {
		data.Quests = append(data.Quests, def)
	}
	sort.Slice(data.Quests, func(i, j int) bool { return data.Quests[i].QuestID < data.Quests[j].QuestID })
	for _, entry := range l.completions {
		data.Completions = append(data.Completions, entry.completion)
	}
	sort.Slice(data.Completions, func(i, j int) bool {
		if data.Completions[i].PlayerID != data.Completions[j].PlayerID {
			return data.Completions[i].PlayerID < data.Completions[j].PlayerID
		}
		return data.Completions[i].QuestID < data.Completions[j].QuestID
	})
	for _, record := range l.claims {
		data.Claims = append(data.Claims, *record)
	}
	sort.Slice(data.Claims, func(i, j int) bool { return data.Claims[i].Sequence < data.Claims[j].Sequence })
	return data
}

// Snapshot exports the ledger as opaque bytes.
func (l *QuestRewardClaimLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	data := l.snapshotData()
	l.mu.Unlock()
	return json.Marshal(data)
}

func restoreBadSnapshot() error {
	return ErrBadSnapshot
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current ledger untouched.
func (l *QuestRewardClaimLedger) Restore(data []byte) error {
	var wire snapshotData
	if err := json.Unmarshal(data, &wire); err != nil {
		return restoreBadSnapshot()
	}
	if wire.Magic != snapshotMagic || wire.Version != snapshotVersion || !validConfig(wire.Config) ||
		wire.Generation == 0 || wire.Stats.Generation != wire.Generation {
		return restoreBadSnapshot()
	}

	tiers := make(map[string]*tierState, len(wire.Tiers))
	for _, tier := range wire.Tiers {
		if tier.TierID == "" || tier.Base < 0 || tier.BonusPct < 0 || tier.BonusPct > 200 ||
			tier.MaxClaims <= 0 || tier.Claims < 0 || tier.Claims > tier.MaxClaims || tier.Paid < 0 {
			return restoreBadSnapshot()
		}
		if _, exists := tiers[tier.TierID]; exists {
			return restoreBadSnapshot()
		}
		tiers[tier.TierID] = &tierState{
			def: RewardTier{
				TierID:    tier.TierID,
				Base:      tier.Base,
				BonusPct:  tier.BonusPct,
				MaxClaims: tier.MaxClaims,
			},
			claims: tier.Claims,
			paid:   tier.Paid,
		}
	}

	quests := make(map[string]QuestDef, len(wire.Quests))
	for _, def := range wire.Quests {
		if def.QuestID == "" || def.Target <= 0 {
			return restoreBadSnapshot()
		}
		tier, ok := tiers[def.TierID]
		if !ok {
			return restoreBadSnapshot()
		}
		if _, exists := quests[def.QuestID]; exists {
			return restoreBadSnapshot()
		}
		quests[def.QuestID] = def
		index := sort.SearchStrings(tier.quests, def.QuestID)
		tier.quests = append(tier.quests, "")
		copy(tier.quests[index+1:], tier.quests[index:])
		tier.quests[index] = def.QuestID
	}

	players := make(map[string]*playerJournal)
	completions := make(map[completionKey]*completionEntry, len(wire.Completions))
	expiry := make(expiryQueue, 0, len(wire.Completions))
	expired := make([]*completionEntry, 0)
	pending := 0
	for _, completion := range wire.Completions {
		if completion.PlayerID == "" || completion.QuestID == "" || completion.Count <= 0 ||
			completion.Revision == 0 || (completion.Claimed && completion.Expired) {
			return restoreBadSnapshot()
		}
		def, ok := quests[completion.QuestID]
		if !ok || completion.Target != def.Target || completion.Count > def.Target {
			return restoreBadSnapshot()
		}
		key := completionKey{playerID: completion.PlayerID, questID: def.QuestID}
		if _, exists := completions[key]; exists {
			return restoreBadSnapshot()
		}
		entry := &completionEntry{
			completion:  completion,
			tier:        tiers[def.TierID],
			tierIndex:   -1,
			expiryIndex: -1,
		}
		completions[key] = entry
		journal := players[completion.PlayerID]
		if journal == nil {
			journal = &playerJournal{}
			players[completion.PlayerID] = journal
		}
		journal.completions = append(journal.completions, entry)
		if !completion.Claimed && !completion.Expired {
			expiry.push(entry)
		}
		if completion.Expired {
			expired = append(expired, entry)
		}
		if !completion.Claimed && !completion.Expired && completion.Count >= completion.Target {
			entry.tier.eligible.push(entry)
			pending++
		}
	}

	claims := make(map[claimKey]*ClaimRecord, len(wire.Claims))
	sequences := make(map[uint64]struct{}, len(wire.Claims))
	tierClaimCounts := make(map[string]int, len(tiers))
	tierPaidByID := make(map[string]int64, len(tiers))
	maxSequence := uint64(0)
	maxRevision := uint64(0)
	var paidTotal int64
	for i := range wire.Claims {
		record := wire.Claims[i]
		if record.PlayerID == "" || record.QuestID == "" || record.Amount < 0 ||
			record.Revision == 0 || record.Sequence == 0 {
			return restoreBadSnapshot()
		}
		def, ok := quests[record.QuestID]
		if !ok {
			return restoreBadSnapshot()
		}
		tier, ok := tiers[record.TierID]
		if !ok || def.TierID != record.TierID {
			return restoreBadSnapshot()
		}
		completion, ok := completions[completionKey{playerID: record.PlayerID, questID: def.QuestID}]
		if !ok || !completion.completion.Claimed {
			return restoreBadSnapshot()
		}
		expectedAmount := tier.def.Base + tier.def.Base*tier.def.BonusPct/100
		if record.Amount != expectedAmount {
			return restoreBadSnapshot()
		}
		key := claimKey{playerID: record.PlayerID, questID: def.QuestID}
		if _, exists := claims[key]; exists {
			return restoreBadSnapshot()
		}
		if _, exists := sequences[record.Sequence]; exists {
			return restoreBadSnapshot()
		}
		sequences[record.Sequence] = struct{}{}
		recordCopy := record
		claims[key] = &recordCopy
		journal := players[record.PlayerID]
		if journal == nil {
			return restoreBadSnapshot()
		}
		journal.claims = append(journal.claims, &recordCopy)
		if record.Sequence > maxSequence {
			maxSequence = record.Sequence
		}
		if record.Revision > maxRevision {
			maxRevision = record.Revision
		}
		paidTotal += int64(record.Amount)
		tierClaimCounts[record.TierID]++
		tierPaidByID[record.TierID] += int64(record.Amount)
	}
	if wire.Sequence != maxSequence {
		return restoreBadSnapshot()
	}
	if maxSequence > 0 {
		for sequence := uint64(1); sequence <= maxSequence; sequence++ {
			if _, ok := sequences[sequence]; !ok {
				return restoreBadSnapshot()
			}
		}
	}
	for _, entry := range completions {
		if entry.completion.Revision > maxRevision {
			maxRevision = entry.completion.Revision
		}
	}
	if wire.Revision < maxRevision {
		return restoreBadSnapshot()
	}
	for _, journal := range players {
		sort.Slice(journal.claims, func(i, j int) bool {
			return journal.claims[i].Sequence < journal.claims[j].Sequence
		})
	}
	if len(players) == 0 && (wire.Stats.Players != 0 || wire.Stats.Claims != 0) {
		return restoreBadSnapshot()
	}
	expectedClaims := int64(len(claims))
	if wire.Stats.Tiers != len(tiers) || wire.Stats.Quests != len(quests) ||
		wire.Stats.Players != len(players) || wire.Stats.Completions != len(completions) ||
		wire.Stats.Pending != pending || wire.Stats.Claims != expectedClaims ||
		wire.Stats.Paid != paidTotal || wire.Stats.Expired < int64(len(expired)) ||
		wire.Stats.Settled < 0 || wire.Stats.Settled > wire.Stats.Claims || wire.Stats.Rejected < 0 {
		return restoreBadSnapshot()
	}
	var tierPaid int64
	for tierID, tier := range tiers {
		if tier.claims != tierClaimCounts[tierID] || tier.paid != tierPaidByID[tierID] {
			return restoreBadSnapshot()
		}
		tierPaid += tier.paid
	}
	if tierPaid != paidTotal {
		return restoreBadSnapshot()
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = wire.Config
	l.generation = wire.Generation
	l.cycle = wire.Cycle
	l.revision = wire.Revision
	l.sequence = wire.Sequence
	l.tiers = tiers
	l.quests = quests
	l.players = players
	l.completions = completions
	l.claims = claims
	l.expiry = expiry
	l.expired = expired
	l.stats = wire.Stats
	return nil
}
