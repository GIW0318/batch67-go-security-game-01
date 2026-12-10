package task

import (
	"errors"
	"sort"
	"sync"
)

// Errors reported by the daily quest reset ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrQuestUndefined  = errors.New("quest is not defined")
	ErrQuestExists     = errors.New("quest entry already exists")
	ErrQuestMissing    = errors.New("quest progress not found")
	ErrQuestState      = errors.New("quest is not in a usable state")
	ErrQuestLimit      = errors.New("active quest limit reached")
	ErrPlayerLimit     = errors.New("player capacity reached")
	ErrDayOrder        = errors.New("day must move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Quest states kept by the reset ledger.
const (
	QuestDailyActive    = "active"
	QuestDailyReady     = "ready"
	QuestDailyClaimed   = "claimed"
	QuestDailyAbandoned = "abandoned"
)

// QuestDailyConfig bounds one reset ledger.
type QuestDailyConfig struct {
	MaxPlayers    int // players that may hold progress entries at once
	MaxActive     int // active or ready quests one player may hold
	MaxQuests     int // daily quest definitions the ledger may hold
	ResetBudget   int // entries one due-reset sweep may process
	CompactBudget int // entries one compaction pass may inspect
}

// DailyQuestDef is one registered daily quest definition.
type DailyQuestDef struct {
	QuestID string
	Target  int
	Reward  int
}

// DailyQuestProgress is the visible state of one daily quest entry.
type DailyQuestProgress struct {
	PlayerID string
	QuestID  string
	Progress int
	Target   int
	State    string
	Day      uint64
	Revision uint64
}

// DailyClaimReceipt is the outcome of one accepted reward claim.
type DailyClaimReceipt struct {
	PlayerID string
	QuestID  string
	Amount   int
	Day      uint64
	Revision uint64
}

// DailyResetReport is the outcome of one reset pass for one player.
type DailyResetReport struct {
	PlayerID string
	Reset    int // entries moved back to the active state
	Kept     int // entries that were not due
	Day      uint64
	Revision uint64
}

// DailyResetSweepReport is the outcome of one bounded due-reset sweep.
type DailyResetSweepReport struct {
	Day        uint64
	Examined   int // entries inspected in this pass
	Reset      int // entries moved back to the active state
	Players    int // distinct players whose entries were reset
	BudgetLeft int // entries the pass was allowed to inspect but did not
	Generation uint64
}

// DailyCompactionReport is the outcome of one entry compaction pass.
type DailyCompactionReport struct {
	EntriesBefore int
	EntriesAfter  int
	Dropped       int // abandoned entries removed
	Generation    uint64
}

// QuestDailyStats counts the activity of one reset ledger.
type QuestDailyStats struct {
	Players    int
	Quests     int
	Active     int
	Ready      int
	Claimed    int
	Abandoned  int
	Indexed    int // player/quest pairs held by the progress index
	Claims     int64
	Rewards    int64 // reward amount paid by accepted claims
	Resets     int64 // entries moved back to the active state
	ResetRuns  int64 // reset passes that changed an entry
	Rejected   int64
	Generation uint64
}

// dailyKey identifies one canonical player/quest completion.
type dailyKey struct {
	PlayerID string `json:"playerID"`
	QuestID  string `json:"questID"`
}

// dailyEntry is the single mutable completion fact. Its sequence preserves
// creation order, while intrusive queues keep bounded sweeps proportional to
// their configured budget rather than total ledger size.
type dailyEntry struct {
	progress DailyQuestProgress
	seq      uint64

	orderPrev *dailyEntry
	orderNext *dailyEntry

	duePrev   *dailyEntry
	dueNext   *dailyEntry
	dueQueued bool

	abandonPrev   *dailyEntry
	abandonNext   *dailyEntry
	abandonQueued bool
}

// QuestDailyResetLedger arbitrates daily quest definitions, per-player
// progress entries, day rollover, due resets and the shared progress index.
type QuestDailyResetLedger struct {
	cfg QuestDailyConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	day        uint64

	quests  map[string]DailyQuestDef
	entries map[string]map[string]*dailyEntry

	orderHead *dailyEntry
	orderTail *dailyEntry

	dueHead  *dailyEntry
	dueTail  *dailyEntry
	dueCount int

	abandonHead *dailyEntry
	abandonTail *dailyEntry

	byQuest      map[string]map[string]struct{}
	byState      map[string]map[string]int
	activeCounts map[string]int

	// Sorted view caches are rebuilt only when a player-set membership changes.
	// Query callers always receive a defensive copy.
	questListCache map[string][]string
	stateListCache map[string][]string

	stats QuestDailyStats
}

// NewQuestDailyResetLedger builds a usable, empty ledger with the given
// bounds. The ledger starts at day 0, generation 1 and revision 0.
func NewQuestDailyResetLedger(cfg QuestDailyConfig) *QuestDailyResetLedger {
	return &QuestDailyResetLedger{
		cfg:            cfg,
		generation:     1,
		quests:         make(map[string]DailyQuestDef),
		entries:        make(map[string]map[string]*dailyEntry),
		byQuest:        make(map[string]map[string]struct{}),
		byState:        make(map[string]map[string]int),
		activeCounts:   make(map[string]int),
		questListCache: make(map[string][]string),
		stateListCache: make(map[string][]string),
		stats:          QuestDailyStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (q *QuestDailyResetLedger) Config() QuestDailyConfig {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cfg
}

// Day reports the current daily cycle.
func (q *QuestDailyResetLedger) Day() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.day
}

// Generation reports the current index generation.
func (q *QuestDailyResetLedger) Generation() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.generation
}

// Stats returns the counters of the ledger.
func (q *QuestDailyResetLedger) Stats() QuestDailyStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.stats.Generation = q.generation
	return q.stats
}

// ResetPending reports how many entries are due for a daily reset.
func (q *QuestDailyResetLedger) ResetPending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dueCount
}

// Definition reports one registered daily quest definition.
func (q *QuestDailyResetLedger) Definition(questID string) (DailyQuestDef, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	definition, ok := q.quests[questID]
	return definition, ok
}

// Definitions reports every registered definition in ascending identifier
// order.
func (q *QuestDailyResetLedger) Definitions() []DailyQuestDef {
	q.mu.Lock()
	defer q.mu.Unlock()
	definitions := make([]DailyQuestDef, 0, len(q.quests))
	for _, definition := range q.quests {
		definitions = append(definitions, definition)
	}
	sort.Slice(definitions, func(i, j int) bool {
		return definitions[i].QuestID < definitions[j].QuestID
	})
	return definitions
}

// Lookup reports one entry, including entries that are claimed or abandoned
// and have not been compacted yet.
func (q *QuestDailyResetLedger) Lookup(playerID, questID string) (DailyQuestProgress, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	playerEntries, ok := q.entries[playerID]
	if !ok {
		return DailyQuestProgress{}, false
	}
	entry, ok := playerEntries[questID]
	if !ok {
		return DailyQuestProgress{}, false
	}
	return entry.progress, true
}

// PlayerProgress reports every entry of one player in ascending quest
// identifier order, including terminal entries that have not been compacted
// yet.
func (q *QuestDailyResetLedger) PlayerProgress(playerID string) []DailyQuestProgress {
	q.mu.Lock()
	defer q.mu.Unlock()
	playerEntries := q.entries[playerID]
	progress := make([]DailyQuestProgress, 0, len(playerEntries))
	for _, entry := range playerEntries {
		progress = append(progress, entry.progress)
	}
	sort.Slice(progress, func(i, j int) bool {
		return progress[i].QuestID < progress[j].QuestID
	})
	return progress
}

// ActiveCount reports how many active or ready quests one player holds.
func (q *QuestDailyResetLedger) ActiveCount(playerID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.activeCounts[playerID]
}

func (q *QuestDailyResetLedger) releaseActiveSlotLocked(playerID string) {
	if q.activeCounts[playerID] > 0 {
		q.activeCounts[playerID]--
	}
	if q.activeCounts[playerID] == 0 {
		delete(q.activeCounts, playerID)
	}
}

// PlayersByQuest reports, in ascending player order, every player holding an
// entry for one quest, including abandoned entries that have not been
// compacted yet.
func (q *QuestDailyResetLedger) PlayersByQuest(questID string) []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.questListCache[questID]
	if list == nil {
		list = sortedStringKeys(q.byQuest[questID])
		q.questListCache[questID] = list
	}
	return copyStringList(list)
}

// PlayersByState reports, in ascending player order, every player holding at
// least one entry in the given state.
func (q *QuestDailyResetLedger) PlayersByState(state string) []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.stateListCache[state]
	if list == nil {
		list = sortedStringKeys(q.byState[state])
		q.stateListCache[state] = list
	}
	return copyStringList(list)
}

func sortedStringKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func copyStringList(values []string) []string {
	copied := make([]string, len(values))
	copy(copied, values)
	return copied
}

func (q *QuestDailyResetLedger) addQuestIndexLocked(questID, playerID string) {
	players := q.byQuest[questID]
	if players == nil {
		players = make(map[string]struct{})
		q.byQuest[questID] = players
	}
	if _, exists := players[playerID]; !exists {
		delete(q.questListCache, questID)
	}
	players[playerID] = struct{}{}
}

func (q *QuestDailyResetLedger) removeQuestIndexLocked(questID, playerID string) {
	players := q.byQuest[questID]
	delete(players, playerID)
	delete(q.questListCache, questID)
	if len(players) == 0 {
		delete(q.byQuest, questID)
	}
}

func (q *QuestDailyResetLedger) addStateCountLocked(state, playerID string) {
	players := q.byState[state]
	if players == nil {
		players = make(map[string]int)
		q.byState[state] = players
	}
	if players[playerID] == 0 {
		delete(q.stateListCache, state)
	}
	players[playerID]++
}

func (q *QuestDailyResetLedger) removeStateCountLocked(state, playerID string) {
	players := q.byState[state]
	if players == nil {
		return
	}
	if players[playerID] <= 1 {
		delete(players, playerID)
		delete(q.stateListCache, state)
		if len(players) == 0 {
			delete(q.byState, state)
		}
		return
	}
	players[playerID]--
}

func (q *QuestDailyResetLedger) linkOrderTailLocked(entry *dailyEntry) {
	entry.orderPrev = q.orderTail
	entry.orderNext = nil
	if q.orderTail != nil {
		q.orderTail.orderNext = entry
	} else {
		q.orderHead = entry
	}
	q.orderTail = entry
}

func (q *QuestDailyResetLedger) unlinkOrderLocked(entry *dailyEntry) {
	if entry.orderPrev != nil {
		entry.orderPrev.orderNext = entry.orderNext
	} else if q.orderHead == entry {
		q.orderHead = entry.orderNext
	}
	if entry.orderNext != nil {
		entry.orderNext.orderPrev = entry.orderPrev
	} else if q.orderTail == entry {
		q.orderTail = entry.orderPrev
	}
	entry.orderPrev = nil
	entry.orderNext = nil
}

func (q *QuestDailyResetLedger) linkDueTailLocked(entry *dailyEntry) {
	entry.duePrev = q.dueTail
	entry.dueNext = nil
	entry.dueQueued = true
	if q.dueTail != nil {
		q.dueTail.dueNext = entry
	} else {
		q.dueHead = entry
	}
	q.dueTail = entry
	q.dueCount++
}

func (q *QuestDailyResetLedger) unlinkDueLocked(entry *dailyEntry) {
	if !entry.dueQueued {
		return
	}
	if entry.duePrev != nil {
		entry.duePrev.dueNext = entry.dueNext
	} else if q.dueHead == entry {
		q.dueHead = entry.dueNext
	}
	if entry.dueNext != nil {
		entry.dueNext.duePrev = entry.duePrev
	} else if q.dueTail == entry {
		q.dueTail = entry.duePrev
	}
	entry.duePrev = nil
	entry.dueNext = nil
	entry.dueQueued = false
	q.dueCount--
}

func (q *QuestDailyResetLedger) linkAbandonTailLocked(entry *dailyEntry) {
	entry.abandonPrev = q.abandonTail
	entry.abandonNext = nil
	entry.abandonQueued = true
	if q.abandonTail != nil {
		q.abandonTail.abandonNext = entry
	} else {
		q.abandonHead = entry
	}
	q.abandonTail = entry
}

func (q *QuestDailyResetLedger) unlinkAbandonLocked(entry *dailyEntry) {
	if !entry.abandonQueued {
		return
	}
	if entry.abandonPrev != nil {
		entry.abandonPrev.abandonNext = entry.abandonNext
	} else if q.abandonHead == entry {
		q.abandonHead = entry.abandonNext
	}
	if entry.abandonNext != nil {
		entry.abandonNext.abandonPrev = entry.abandonPrev
	} else if q.abandonTail == entry {
		q.abandonTail = entry.abandonPrev
	}
	entry.abandonPrev = nil
	entry.abandonNext = nil
	entry.abandonQueued = false
}
