package task

import (
	"encoding/json"
	"sort"
	"strings"
)

const dailySnapshotVersion = 1

type dailySnapshot struct {
	Version    int                  `json:"version"`
	Config     QuestDailyConfig     `json:"config"`
	Generation uint64               `json:"generation"`
	Revision   uint64               `json:"revision"`
	Sequence   uint64               `json:"sequence"`
	Day        uint64               `json:"day"`
	Quests     []DailyQuestDef      `json:"quests"`
	Entries    []dailyEntrySnapshot `json:"entries"`
	Due        []dailyKey           `json:"due"`
	Abandoned  []dailyKey           `json:"abandoned"`
	Stats      QuestDailyStats      `json:"stats"`
}

type dailyEntrySnapshot struct {
	Progress DailyQuestProgress `json:"progress"`
	Seq      uint64             `json:"seq"`
}

func validDailyConfig(cfg QuestDailyConfig) bool {
	return cfg.MaxPlayers > 0 &&
		cfg.MaxActive > 0 &&
		cfg.MaxQuests > 0 &&
		cfg.ResetBudget > 0 &&
		cfg.CompactBudget > 0
}

func validDailyID(id string) bool {
	return strings.TrimSpace(id) != ""
}

func (q *QuestDailyResetLedger) rejectLocked(err error) error {
	q.stats.Rejected++
	return err
}

func (q *QuestDailyResetLedger) advanceGenerationLocked() {
	q.generation++
	q.stats.Generation = q.generation
}

// Configure replaces the bounds without touching quest definitions, progress
// entries or the current day. Every bound must be positive. A successful
// configuration advances the generation.
func (q *QuestDailyResetLedger) Configure(cfg QuestDailyConfig) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !validDailyConfig(cfg) {
		return ErrInvalidArgument
	}
	q.cfg = cfg
	q.advanceGenerationLocked()
	return nil
}

// Define registers one daily quest definition.
func (q *QuestDailyResetLedger) Define(def DailyQuestDef) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !validDailyID(def.QuestID) || def.Target <= 0 || def.Reward < 0 {
		return q.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := q.quests[def.QuestID]; exists {
		return q.rejectLocked(ErrQuestExists)
	}
	if q.cfg.MaxQuests > 0 && len(q.quests) >= q.cfg.MaxQuests {
		return q.rejectLocked(ErrQuestLimit)
	}
	q.quests[def.QuestID] = def
	q.stats.Quests = len(q.quests)
	return nil
}

// Start starts one daily quest for one player.
func (q *QuestDailyResetLedger) Start(playerID, questID string) (DailyQuestProgress, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !validDailyID(playerID) || !validDailyID(questID) {
		return DailyQuestProgress{}, q.rejectLocked(ErrInvalidArgument)
	}
	definition, defined := q.quests[questID]
	if !defined {
		return DailyQuestProgress{}, q.rejectLocked(ErrQuestUndefined)
	}
	playerEntries := q.entries[playerID]
	if playerEntries != nil {
		if _, exists := playerEntries[questID]; exists {
			return DailyQuestProgress{}, q.rejectLocked(ErrQuestExists)
		}
	}
	if q.cfg.MaxActive > 0 && q.activeCounts[playerID] >= q.cfg.MaxActive {
		return DailyQuestProgress{}, q.rejectLocked(ErrQuestLimit)
	}
	if playerEntries == nil && q.cfg.MaxPlayers > 0 && len(q.entries) >= q.cfg.MaxPlayers {
		return DailyQuestProgress{}, q.rejectLocked(ErrPlayerLimit)
	}

	q.revision++
	q.sequence++
	entry := &dailyEntry{
		progress: DailyQuestProgress{
			PlayerID: playerID,
			QuestID:  questID,
			Progress: 0,
			Target:   definition.Target,
			State:    QuestDailyActive,
			Day:      q.day,
			Revision: q.revision,
		},
		seq: q.sequence,
	}
	if playerEntries == nil {
		playerEntries = make(map[string]*dailyEntry)
		q.entries[playerID] = playerEntries
	}
	playerEntries[questID] = entry

	q.addQuestIndexLocked(questID, playerID)
	q.addStateCountLocked(QuestDailyActive, playerID)
	q.activeCounts[playerID]++
	q.linkOrderTailLocked(entry)

	q.stats.Players = len(q.entries)
	q.stats.Active++
	q.stats.Indexed++
	return entry.progress, nil
}

// AddProgress adds steps to one active quest and caps progress at target.
func (q *QuestDailyResetLedger) AddProgress(playerID, questID string, amount int) (DailyQuestProgress, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !validDailyID(playerID) || !validDailyID(questID) || amount <= 0 {
		return DailyQuestProgress{}, q.rejectLocked(ErrInvalidArgument)
	}
	if _, defined := q.quests[questID]; !defined {
		return DailyQuestProgress{}, q.rejectLocked(ErrQuestUndefined)
	}
	entry := q.lookupEntryLocked(playerID, questID)
	if entry == nil {
		return DailyQuestProgress{}, q.rejectLocked(ErrQuestMissing)
	}
	if entry.progress.State != QuestDailyActive {
		return DailyQuestProgress{}, q.rejectLocked(ErrQuestState)
	}

	remaining := entry.progress.Target - entry.progress.Progress
	if amount >= remaining {
		entry.progress.Progress = entry.progress.Target
	} else {
		entry.progress.Progress += amount
	}
	q.revision++
	entry.progress.Revision = q.revision

	if entry.progress.Progress == entry.progress.Target {
		q.removeStateCountLocked(QuestDailyActive, playerID)
		q.addStateCountLocked(QuestDailyReady, playerID)
		entry.progress.State = QuestDailyReady
		q.stats.Active--
		q.stats.Ready++
	}
	return entry.progress, nil
}

// Claim pays one ready completion exactly once.
func (q *QuestDailyResetLedger) Claim(playerID, questID string) (DailyClaimReceipt, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !validDailyID(playerID) || !validDailyID(questID) {
		return DailyClaimReceipt{}, q.rejectLocked(ErrInvalidArgument)
	}
	definition, defined := q.quests[questID]
	if !defined {
		return DailyClaimReceipt{}, q.rejectLocked(ErrQuestUndefined)
	}
	entry := q.lookupEntryLocked(playerID, questID)
	if entry == nil {
		return DailyClaimReceipt{}, q.rejectLocked(ErrQuestMissing)
	}
	if entry.progress.State != QuestDailyReady {
		return DailyClaimReceipt{}, q.rejectLocked(ErrQuestState)
	}

	q.removeStateCountLocked(QuestDailyReady, playerID)
	q.addStateCountLocked(QuestDailyClaimed, playerID)
	q.releaseActiveSlotLocked(playerID)

	q.revision++
	entry.progress.State = QuestDailyClaimed
	entry.progress.Revision = q.revision

	q.stats.Ready--
	q.stats.Claimed++
	q.stats.Claims++
	q.stats.Rewards += int64(definition.Reward)

	return DailyClaimReceipt{
		PlayerID: playerID,
		QuestID:  questID,
		Amount:   definition.Reward,
		Day:      entry.progress.Day,
		Revision: q.revision,
	}, nil
}

// Abandon moves one active or ready quest to abandoned and releases its slot.
func (q *QuestDailyResetLedger) Abandon(playerID, questID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !validDailyID(playerID) || !validDailyID(questID) {
		return q.rejectLocked(ErrInvalidArgument)
	}
	if _, defined := q.quests[questID]; !defined {
		return q.rejectLocked(ErrQuestUndefined)
	}
	entry := q.lookupEntryLocked(playerID, questID)
	if entry == nil {
		return q.rejectLocked(ErrQuestMissing)
	}
	if entry.progress.State != QuestDailyActive && entry.progress.State != QuestDailyReady {
		return q.rejectLocked(ErrQuestState)
	}

	q.unlinkDueLocked(entry)

	previousState := entry.progress.State
	q.removeStateCountLocked(previousState, playerID)
	q.addStateCountLocked(QuestDailyAbandoned, playerID)
	q.releaseActiveSlotLocked(playerID)

	q.revision++
	entry.progress.State = QuestDailyAbandoned
	entry.progress.Revision = q.revision

	if previousState == QuestDailyActive {
		q.stats.Active--
	} else {
		q.stats.Ready--
	}
	q.stats.Abandoned++
	q.linkAbandonTailLocked(entry)
	return nil
}

// AdvanceDay moves the ledger to a strictly later daily cycle and enqueues
// every older completion in creation order. Entry progress is not mutated.
func (q *QuestDailyResetLedger) AdvanceDay(day uint64) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if day <= q.day {
		return q.rejectLocked(ErrDayOrder)
	}
	q.day = day
	for entry := q.orderHead; entry != nil; entry = entry.orderNext {
		if !entry.dueQueued && entry.progress.State != QuestDailyAbandoned && entry.progress.Day < q.day {
			q.linkDueTailLocked(entry)
		}
	}
	return nil
}

// ResetPlayer idempotently clears every due completion for one player. A
// repeat after the reset has no effective entries and returns a zero report.
func (q *QuestDailyResetLedger) ResetPlayer(playerID string) (DailyResetReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !validDailyID(playerID) {
		return DailyResetReport{}, q.rejectLocked(ErrInvalidArgument)
	}
	report := DailyResetReport{PlayerID: playerID, Day: q.day, Revision: q.revision}
	playerEntries := q.entries[playerID]
	if len(playerEntries) == 0 {
		return report, nil
	}

	dueEntries := make([]*dailyEntry, 0)
	for _, entry := range playerEntries {
		if entry.dueQueued && entry.progress.Day < q.day {
			dueEntries = append(dueEntries, entry)
		}
	}
	sort.Slice(dueEntries, func(i, j int) bool {
		return dueEntries[i].progress.QuestID < dueEntries[j].progress.QuestID
	})
	report.Kept = len(playerEntries) - len(dueEntries)
	if len(dueEntries) == 0 {
		return report, nil
	}

	for _, entry := range dueEntries {
		q.resetDueEntryLocked(entry)
	}
	q.advanceGenerationLocked()
	q.stats.ResetRuns++

	report.Reset = len(dueEntries)
	report.Day = q.day
	report.Revision = q.revision
	return report, nil
}

// ResetDue resets at most ResetBudget oldest due entries.
func (q *QuestDailyResetLedger) ResetDue() (DailyResetSweepReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	budget := q.cfg.ResetBudget
	report := DailyResetSweepReport{
		Day:        q.day,
		BudgetLeft: budget,
		Generation: q.generation,
	}
	touchedPlayers := make(map[string]struct{})
	processed := 0

	for entry := q.dueHead; entry != nil && processed < budget; {
		next := entry.dueNext
		q.resetDueEntryLocked(entry)
		touchedPlayers[entry.progress.PlayerID] = struct{}{}
		processed++
		entry = next
	}

	report.Examined = processed
	report.Reset = processed
	report.Players = len(touchedPlayers)
	report.BudgetLeft = budget - processed
	if processed > 0 {
		q.advanceGenerationLocked()
		q.stats.ResetRuns++
		report.Generation = q.generation
	}
	return report, nil
}

// Compact removes at most CompactBudget abandoned entries per pass, in the
// order abandonment happened. Repeated passes drain the abandoned queue.
func (q *QuestDailyResetLedger) Compact() (DailyCompactionReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	entriesBefore := q.stats.Indexed
	budget := q.cfg.CompactBudget
	dropped := 0
	for entry := q.abandonHead; entry != nil && dropped < budget; {
		next := entry.abandonNext
		q.deleteEntryLocked(entry)
		dropped++
		entry = next
	}
	if dropped > 0 {
		q.advanceGenerationLocked()
	}
	return DailyCompactionReport{
		EntriesBefore: entriesBefore,
		EntriesAfter:  q.stats.Indexed,
		Dropped:       dropped,
		Generation:    q.generation,
	}, nil
}

func (q *QuestDailyResetLedger) lookupEntryLocked(playerID, questID string) *dailyEntry {
	playerEntries := q.entries[playerID]
	if playerEntries == nil {
		return nil
	}
	return playerEntries[questID]
}

func (q *QuestDailyResetLedger) resetDueEntryLocked(entry *dailyEntry) {
	playerID := entry.progress.PlayerID
	previousState := entry.progress.State

	q.unlinkDueLocked(entry)
	if previousState == QuestDailyAbandoned {
		q.unlinkAbandonLocked(entry)
	}

	// An active entry remains in the same player/state membership, so its
	// sorted query cache and active slot count need no churn. Other terminal
	// states move through the shared state index exactly once.
	if previousState != QuestDailyActive {
		q.removeStateCountLocked(previousState, playerID)
		q.addStateCountLocked(QuestDailyActive, playerID)
	}
	if previousState == QuestDailyClaimed || previousState == QuestDailyAbandoned {
		q.activeCounts[playerID]++
	}

	entry.progress.Progress = 0
	entry.progress.State = QuestDailyActive
	entry.progress.Day = q.day
	q.revision++
	entry.progress.Revision = q.revision

	switch previousState {
	case QuestDailyReady:
		q.stats.Ready--
		q.stats.Active++
	case QuestDailyClaimed:
		q.stats.Claimed--
		q.stats.Active++
	case QuestDailyAbandoned:
		q.stats.Abandoned--
		q.stats.Active++
	}
	q.stats.Resets++
}

func (q *QuestDailyResetLedger) deleteEntryLocked(entry *dailyEntry) {
	playerID := entry.progress.PlayerID
	questID := entry.progress.QuestID
	state := entry.progress.State

	q.unlinkOrderLocked(entry)
	q.unlinkDueLocked(entry)
	q.unlinkAbandonLocked(entry)
	q.removeQuestIndexLocked(questID, playerID)
	q.removeStateCountLocked(state, playerID)
	if state == QuestDailyActive || state == QuestDailyReady {
		q.releaseActiveSlotLocked(playerID)
	}

	delete(q.entries[playerID], questID)
	if len(q.entries[playerID]) == 0 {
		delete(q.entries, playerID)
		delete(q.activeCounts, playerID)
	}
	q.stats.Players = len(q.entries)
	q.stats.Indexed--
	if state == QuestDailyAbandoned {
		q.stats.Abandoned--
	}
}

// Snapshot exports the complete opaque ledger state.
func (q *QuestDailyResetLedger) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.stats.Generation = q.generation

	snapshot := dailySnapshot{
		Version:    dailySnapshotVersion,
		Config:     q.cfg,
		Generation: q.generation,
		Revision:   q.revision,
		Sequence:   q.sequence,
		Day:        q.day,
		Quests:     make([]DailyQuestDef, 0, len(q.quests)),
		Entries:    make([]dailyEntrySnapshot, 0, q.stats.Indexed),
		Due:        make([]dailyKey, 0, q.dueCount),
		Abandoned:  make([]dailyKey, 0, q.stats.Abandoned),
		Stats:      q.stats,
	}
	for _, definition := range q.quests {
		snapshot.Quests = append(snapshot.Quests, definition)
	}
	sort.Slice(snapshot.Quests, func(i, j int) bool {
		return snapshot.Quests[i].QuestID < snapshot.Quests[j].QuestID
	})

	for _, playerEntries := range q.entries {
		for _, entry := range playerEntries {
			snapshot.Entries = append(snapshot.Entries, dailyEntrySnapshot{
				Progress: entry.progress,
				Seq:      entry.seq,
			})
		}
	}
	for entry := q.dueHead; entry != nil; entry = entry.dueNext {
		snapshot.Due = append(snapshot.Due, dailyKey{
			PlayerID: entry.progress.PlayerID,
			QuestID:  entry.progress.QuestID,
		})
	}
	for entry := q.abandonHead; entry != nil; entry = entry.abandonNext {
		snapshot.Abandoned = append(snapshot.Abandoned, dailyKey{
			PlayerID: entry.progress.PlayerID,
			QuestID:  entry.progress.QuestID,
		})
	}
	return json.Marshal(snapshot)
}

// Restore replaces the whole ledger state with one validated snapshot.
// Malformed payloads leave the current ledger untouched.
func (q *QuestDailyResetLedger) Restore(data []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot dailySnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	quests, err := validateDailySnapshot(&snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	q.cfg = snapshot.Config
	q.generation = snapshot.Generation
	q.revision = snapshot.Revision
	q.sequence = snapshot.Sequence
	q.day = snapshot.Day
	q.quests = quests
	q.entries = make(map[string]map[string]*dailyEntry)
	q.byQuest = make(map[string]map[string]struct{})
	q.byState = make(map[string]map[string]int)
	q.activeCounts = make(map[string]int)
	q.questListCache = make(map[string][]string)
	q.stateListCache = make(map[string][]string)
	q.orderHead = nil
	q.orderTail = nil
	q.dueHead = nil
	q.dueTail = nil
	q.dueCount = 0
	q.abandonHead = nil
	q.abandonTail = nil

	q.stats = snapshot.Stats
	q.stats.Players = 0
	q.stats.Quests = len(q.quests)
	q.stats.Active = 0
	q.stats.Ready = 0
	q.stats.Claimed = 0
	q.stats.Abandoned = 0
	q.stats.Indexed = 0
	q.stats.Generation = q.generation

	records := append([]dailyEntrySnapshot(nil), snapshot.Entries...)
	sort.Slice(records, func(i, j int) bool {
		return records[i].Seq < records[j].Seq
	})
	entriesByKey := make(map[dailyKey]*dailyEntry, len(records))
	for _, record := range records {
		progress := record.Progress
		key := dailyKey{PlayerID: progress.PlayerID, QuestID: progress.QuestID}
		entry := &dailyEntry{progress: progress, seq: record.Seq}
		playerEntries := q.entries[key.PlayerID]
		if playerEntries == nil {
			playerEntries = make(map[string]*dailyEntry)
			q.entries[key.PlayerID] = playerEntries
		}
		playerEntries[key.QuestID] = entry
		entriesByKey[key] = entry

		q.addQuestIndexLocked(key.QuestID, key.PlayerID)
		q.addStateCountLocked(progress.State, key.PlayerID)
		if progress.State == QuestDailyActive || progress.State == QuestDailyReady {
			q.activeCounts[key.PlayerID]++
		}
		q.linkOrderTailLocked(entry)
		q.stats.Indexed++
		switch progress.State {
		case QuestDailyActive:
			q.stats.Active++
		case QuestDailyReady:
			q.stats.Ready++
		case QuestDailyClaimed:
			q.stats.Claimed++
		case QuestDailyAbandoned:
			q.stats.Abandoned++
		}
	}

	for _, key := range snapshot.Due {
		entry := entriesByKey[key]
		if entry == nil {
			return ErrBadSnapshot
		}
		q.linkDueTailLocked(entry)
	}
	for _, key := range snapshot.Abandoned {
		entry := entriesByKey[key]
		if entry == nil {
			return ErrBadSnapshot
		}
		q.linkAbandonTailLocked(entry)
	}
	q.stats.Players = len(q.entries)
	return nil
}

func validateDailySnapshot(snapshot *dailySnapshot) (map[string]DailyQuestDef, error) {
	if snapshot.Version != dailySnapshotVersion ||
		!validDailyConfig(snapshot.Config) ||
		snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	quests := make(map[string]DailyQuestDef, len(snapshot.Quests))
	for _, definition := range snapshot.Quests {
		if !validDailyID(definition.QuestID) || definition.Target <= 0 || definition.Reward < 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := quests[definition.QuestID]; exists {
			return nil, ErrBadSnapshot
		}
		quests[definition.QuestID] = definition
	}

	entriesByKey := make(map[dailyKey]DailyQuestProgress, len(snapshot.Entries))
	sequences := make(map[uint64]struct{}, len(snapshot.Entries))
	for _, record := range snapshot.Entries {
		progress := record.Progress
		key := dailyKey{PlayerID: progress.PlayerID, QuestID: progress.QuestID}
		if !validDailyID(key.PlayerID) || !validDailyID(key.QuestID) {
			return nil, ErrBadSnapshot
		}
		definition, defined := quests[key.QuestID]
		if !defined || progress.Target != definition.Target {
			return nil, ErrBadSnapshot
		}
		if record.Seq == 0 || record.Seq > snapshot.Sequence ||
			progress.Revision == 0 || progress.Revision > snapshot.Revision ||
			progress.Day > snapshot.Day || progress.Progress < 0 ||
			progress.Progress > progress.Target {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := sequences[record.Seq]; duplicate {
			return nil, ErrBadSnapshot
		}
		sequences[record.Seq] = struct{}{}
		if _, duplicate := entriesByKey[key]; duplicate {
			return nil, ErrBadSnapshot
		}
		switch progress.State {
		case QuestDailyActive:
			if progress.Progress >= progress.Target {
				return nil, ErrBadSnapshot
			}
		case QuestDailyReady, QuestDailyClaimed:
			if progress.Progress != progress.Target {
				return nil, ErrBadSnapshot
			}
		case QuestDailyAbandoned:
		default:
			return nil, ErrBadSnapshot
		}
		entriesByKey[key] = progress
	}

	dueKeys := make(map[dailyKey]struct{}, len(snapshot.Due))
	for _, key := range snapshot.Due {
		progress, exists := entriesByKey[key]
		if !exists || progress.Day >= snapshot.Day {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := dueKeys[key]; duplicate {
			return nil, ErrBadSnapshot
		}
		dueKeys[key] = struct{}{}
	}
	abandonedKeys := make(map[dailyKey]struct{}, len(snapshot.Abandoned))
	for _, key := range snapshot.Abandoned {
		progress, exists := entriesByKey[key]
		if !exists || progress.State != QuestDailyAbandoned {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := abandonedKeys[key]; duplicate {
			return nil, ErrBadSnapshot
		}
		abandonedKeys[key] = struct{}{}
	}

	expectedDueKeys := make(map[dailyKey]struct{})
	expectedAbandonedKeys := make(map[dailyKey]struct{})
	for key, progress := range entriesByKey {
		if progress.State != QuestDailyAbandoned && progress.Day < snapshot.Day {
			expectedDueKeys[key] = struct{}{}
		}
		if progress.State == QuestDailyAbandoned {
			expectedAbandonedKeys[key] = struct{}{}
		}
	}
	if len(dueKeys) != len(expectedDueKeys) {
		return nil, ErrBadSnapshot
	}
	for key := range expectedDueKeys {
		if _, ok := dueKeys[key]; !ok {
			return nil, ErrBadSnapshot
		}
	}
	if len(abandonedKeys) != len(expectedAbandonedKeys) {
		return nil, ErrBadSnapshot
	}
	for key := range expectedAbandonedKeys {
		if _, ok := abandonedKeys[key]; !ok {
			return nil, ErrBadSnapshot
		}
	}
	return quests, nil
}
