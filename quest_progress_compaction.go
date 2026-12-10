package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"sync"
)

// errNotImplemented retains the original stub marker symbol.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the quest progress compactor.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrQuestUndefined  = errors.New("quest is not defined")
	ErrQuestExists     = errors.New("quest entry already exists")
	ErrQuestMissing    = errors.New("quest progress not found")
	ErrQuestState      = errors.New("quest is not in a usable state")
	ErrQuestLimit      = errors.New("active quest limit reached")
	ErrPlayerLimit     = errors.New("player capacity reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Quest states kept by the compactor.
const (
	QuestActive    = "active"
	QuestReady     = "ready"
	QuestClaimed   = "claimed"
	QuestAbandoned = "abandoned"
)

// QuestConfig bounds one compactor.
type QuestConfig struct {
	MaxPlayers       int // players that may hold progress entries at once
	MaxActiveQuests  int // active or ready quests one player may hold
	MaxSteps         int // highest target a quest definition may declare
	ProgressBudget   int // progress records one reconcile pass may inspect
	CheckpointBudget int // progress records one checkpoint pass may fold
}

// QuestDef is one registered quest definition.
type QuestDef struct {
	QuestID string
	Target  int
	Reward  int
}

// QuestProgress is the visible state of one quest entry.
type QuestProgress struct {
	PlayerID string
	QuestID  string
	Progress int
	Target   int
	State    string
	Revision uint64
	Cycle    uint64
}

// ClaimReceipt is the outcome of one accepted reward claim.
type ClaimReceipt struct {
	PlayerID string
	QuestID  string
	Amount   int
	Revision uint64
	Cycle    uint64
}

// CheckpointReport is the outcome of one checkpoint pass for one player.
type CheckpointReport struct {
	PlayerID    string
	Folded      int // progress records folded into the checkpoint
	Retained    int // progress records still unprocessed for the player
	Checkpoints int // checkpoint records now held for the player
	Generation  uint64
}

// ReconcileReport is the outcome of one bounded reconcile pass.
type ReconcileReport struct {
	Cycle      uint64
	Examined   int // progress records inspected in this pass
	Folded     int // inspected records folded into a live checkpoint
	Dropped    int // inspected records of terminal quests
	Retained   int // inspected records that stayed unprocessed
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one progress compaction pass.
type CompactionReport struct {
	PlayerID       string // empty for a pass over every player
	EntriesBefore  int
	EntriesAfter   int
	Dropped        int // terminal quest entries removed
	RecordsDropped int // unprocessed records dropped with those entries
	Generation     uint64
}

// QuestStats counts the activity of one compactor.
type QuestStats struct {
	Players        int
	Active         int
	Ready          int
	Claimed        int
	Abandoned      int
	Claims         int64
	Rewards        int64 // reward amount paid by accepted claims
	Folded         int64 // progress records folded into checkpoints
	CheckpointRuns int64
	Reconciled     int64 // progress records consumed by reconcile passes
	Examined       int   // records inspected by the last reconcile pass
	Rejected       int64
	Generation     uint64
}

// entryKey identifies one player's one quest entry in the flat entry map.
type entryKey struct {
	playerID string
	questID  string
}

// questEntry is one player quest plus its authoritative visible progress.
type questEntry struct {
	progress QuestProgress
}

// progressRecord is one unprocessed progress record waiting for a checkpoint
// or reconcile pass. Seq is the global record sequence used for age order.
type progressRecord struct {
	seq      uint64
	PlayerID string
	QuestID  string
	Cycle    uint64
}

// recordNode links one pending record into the global oldest-first journal.
// The same node is referenced by exactly one per-player journal view, so a
// record is settled at most once regardless of which pass consumes it.
type recordNode struct {
	rec  progressRecord
	prev *recordNode
	next *recordNode
}

// playerJournal is the ordered per-player view of pending record nodes.
// items[:head] have been consumed; the live tail is items[head:].
type playerJournal struct {
	items []*recordNode
	head  int
}

func (j *playerJournal) pendingCount() int {
	return len(j.items) - j.head
}

// compactPrefix replaces a long consumed prefix with a fresh slice so dead
// nodes and their backing array can be reclaimed. The trigger is amortized
// O(1) and a single call only copies the surviving tail.
func (j *playerJournal) compactPrefix() {
	if j.head < 64 || j.head*2 < len(j.items) {
		return
	}
	tail := j.items[j.head:]
	kept := make([]*recordNode, len(tail))
	copy(kept, tail)
	j.items = kept
	j.head = 0
}

// QuestCheckpointCompactor arbitrates quest definitions, per-player progress
// entries, reward claims and the checkpoint and compaction passes that keep
// the progress journal small.
type QuestCheckpointCompactor struct {
	cfg QuestConfig

	mu          sync.Mutex
	generation  uint64
	revision    uint64
	cycle       uint64
	sequence    uint64
	defs        map[string]QuestDef
	entries     map[entryKey]*questEntry
	playerCount map[string]int // total entries per player (terminal included)
	liveCount   map[string]int // active or ready entries per player
	records     map[string]*playerJournal
	pending     int
	checkpoints map[string]int
	stats       QuestStats

	// globalHead/globalTail bracket the global oldest-first pending queue.
	globalHead *recordNode
	globalTail *recordNode

	// snapCache holds the canonical opaque payload produced by the most
	// recent Snapshot. Every mutating entry point invalidates it under the
	// lock, so a repeated save on an unchanged instance is an O(1) hand-out
	// instead of another full linearization. The byte slice is never mutated
	// after publication; callers receive the opaque payload as-is.
	snapCache []byte
}

// NewQuestCheckpointCompactor builds a usable, empty compactor with the given
// bounds. The compactor starts at generation 1, cycle 0 and revision 0.
func NewQuestCheckpointCompactor(cfg QuestConfig) *QuestCheckpointCompactor {
	return &QuestCheckpointCompactor{
		cfg:         cfg,
		generation:  1,
		defs:        make(map[string]QuestDef),
		entries:     make(map[entryKey]*questEntry),
		playerCount: make(map[string]int),
		liveCount:   make(map[string]int),
		records:     make(map[string]*playerJournal),
		checkpoints: make(map[string]int),
		stats:       QuestStats{Generation: 1},
	}
}

// Config returns the bounds the compactor was built with.
func (q *QuestCheckpointCompactor) Config() QuestConfig {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cfg
}

// Configure replaces the bounds without touching registered definitions,
// progress entries or pending records. New operations enforce the new bounds;
// already accepted entries keep their place.
func (q *QuestCheckpointCompactor) Configure(cfg QuestConfig) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	q.cfg = cfg
	return nil
}

// Cycle reports the current progress cycle.
func (q *QuestCheckpointCompactor) Cycle() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cycle
}

// Generation reports the current compactor generation.
func (q *QuestCheckpointCompactor) Generation() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.generation
}

// Stats returns the counters of the compactor.
func (q *QuestCheckpointCompactor) Stats() QuestStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.stats.Generation = q.generation
	return q.stats
}

// Uncheckpointed reports how many progress records have not been folded or
// dropped yet.
func (q *QuestCheckpointCompactor) Uncheckpointed() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pending
}

// Define registers one quest definition. The identifier must not be empty, the
// target must be positive and no larger than MaxSteps, the reward must not be
// negative and the identifier must not already be registered. Registering a
// definition does not advance the revision.
func (q *QuestCheckpointCompactor) Define(def QuestDef) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	if def.QuestID == "" {
		q.stats.Rejected++
		return ErrInvalidArgument
	}
	if def.Target <= 0 || def.Target > q.cfg.MaxSteps {
		q.stats.Rejected++
		return ErrInvalidArgument
	}
	if def.Reward < 0 {
		q.stats.Rejected++
		return ErrInvalidArgument
	}
	if _, exists := q.defs[def.QuestID]; exists {
		q.stats.Rejected++
		return ErrQuestExists
	}
	q.defs[def.QuestID] = def
	return nil
}

// Definition reports one registered quest definition.
func (q *QuestCheckpointCompactor) Definition(questID string) (QuestDef, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	def, ok := q.defs[questID]
	return def, ok
}

// Definitions reports every registered quest definition in ascending
// identifier order.
func (q *QuestCheckpointCompactor) Definitions() []QuestDef {
	q.mu.Lock()
	defer q.mu.Unlock()
	ids := make([]string, 0, len(q.defs))
	for id := range q.defs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]QuestDef, 0, len(ids))
	for _, id := range ids {
		out = append(out, q.defs[id])
	}
	return out
}

// Begin starts one quest for one player. The quest must be registered, the
// player and quest identifiers must not be empty, the player must hold fewer
// than MaxActiveQuests active or ready quests and the compactor must not hold
// more than MaxPlayers players with entries. A player may hold one entry per
// quest; a claimed or abandoned entry keeps its place until a compaction pass
// removes it. An accepted begin starts at progress 0, state active, the
// current cycle, advances the revision and appends one progress record.
func (q *QuestCheckpointCompactor) Begin(playerID, questID string) (QuestProgress, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	if playerID == "" || questID == "" {
		q.stats.Rejected++
		return QuestProgress{}, ErrInvalidArgument
	}
	def, ok := q.defs[questID]
	if !ok {
		q.stats.Rejected++
		return QuestProgress{}, ErrQuestUndefined
	}
	key := entryKey{playerID: playerID, questID: questID}
	if _, exists := q.entries[key]; exists {
		q.stats.Rejected++
		return QuestProgress{}, ErrQuestExists
	}
	if q.playerCount[playerID] == 0 && len(q.playerCount) >= q.cfg.MaxPlayers {
		q.stats.Rejected++
		return QuestProgress{}, ErrPlayerLimit
	}
	if q.liveCount[playerID] >= q.cfg.MaxActiveQuests {
		q.stats.Rejected++
		return QuestProgress{}, ErrQuestLimit
	}

	q.revision++
	progress := QuestProgress{
		PlayerID: playerID,
		QuestID:  questID,
		Progress: 0,
		Target:   def.Target,
		State:    QuestActive,
		Revision: q.revision,
		Cycle:    q.cycle,
	}
	q.entries[key] = &questEntry{progress: progress}
	q.playerCount[playerID]++
	q.liveCount[playerID]++
	q.stats.Players = len(q.playerCount)
	q.stats.Active++
	q.appendRecordLocked(playerID, questID, q.cycle)
	return progress, nil
}

// Advance adds steps to one active quest. steps must be positive, the progress
// is capped at the quest target and reaching the target moves the quest to
// ready. Advancing a ready, claimed or abandoned quest is rejected. An
// accepted advance advances the revision and appends one progress record.
func (q *QuestCheckpointCompactor) Advance(playerID, questID string, steps int) (QuestProgress, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	if steps <= 0 {
		q.stats.Rejected++
		return QuestProgress{}, ErrInvalidArgument
	}
	def, ok := q.defs[questID]
	if !ok {
		q.stats.Rejected++
		return QuestProgress{}, ErrQuestUndefined
	}
	entry := q.entries[entryKey{playerID: playerID, questID: questID}]
	if entry == nil {
		q.stats.Rejected++
		return QuestProgress{}, ErrQuestMissing
	}
	if entry.progress.State != QuestActive {
		q.stats.Rejected++
		return QuestProgress{}, ErrQuestState
	}

	remaining := entry.progress.Target - entry.progress.Progress
	if steps >= remaining {
		entry.progress.Progress = entry.progress.Target
	} else {
		entry.progress.Progress += steps
	}
	q.revision++
	entry.progress.Revision = q.revision
	entry.progress.Cycle = q.cycle
	if entry.progress.Progress >= entry.progress.Target {
		entry.progress.State = QuestReady
		q.stats.Active--
		q.stats.Ready++
	}
	_ = def
	q.appendRecordLocked(playerID, questID, q.cycle)
	return entry.progress, nil
}

// Claim pays the reward of one ready quest exactly once. An accepted claim
// moves the entry to claimed, advances the revision and returns the configured
// reward. Claiming twice, claiming an entry that is not ready and claiming an
// unknown entry are rejected. A claim does not append a progress record.
func (q *QuestCheckpointCompactor) Claim(playerID, questID string) (ClaimReceipt, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	entry := q.entries[entryKey{playerID: playerID, questID: questID}]
	if entry == nil {
		q.stats.Rejected++
		return ClaimReceipt{}, ErrQuestMissing
	}
	if entry.progress.State != QuestReady {
		q.stats.Rejected++
		return ClaimReceipt{}, ErrQuestState
	}
	def := q.defs[questID]
	q.revision++
	entry.progress.State = QuestClaimed
	entry.progress.Revision = q.revision
	q.liveCount[playerID]--
	q.stats.Ready--
	q.stats.Claimed++
	q.stats.Claims++
	q.stats.Rewards += int64(def.Reward)
	return ClaimReceipt{
		PlayerID: playerID,
		QuestID:  questID,
		Amount:   def.Reward,
		Revision: q.revision,
		Cycle:    q.cycle,
	}, nil
}

// Abandon moves one active or ready quest to the abandoned state and releases
// its active slot. Abandoning a terminal entry is rejected. An accepted abandon
// advances the revision. An abandon does not append a progress record.
func (q *QuestCheckpointCompactor) Abandon(playerID, questID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	entry := q.entries[entryKey{playerID: playerID, questID: questID}]
	if entry == nil {
		q.stats.Rejected++
		return ErrQuestMissing
	}
	if entry.progress.State != QuestActive && entry.progress.State != QuestReady {
		q.stats.Rejected++
		return ErrQuestState
	}
	q.liveCount[playerID]--
	if entry.progress.State == QuestActive {
		q.stats.Active--
	} else {
		q.stats.Ready--
	}
	q.stats.Abandoned++
	q.revision++
	entry.progress.State = QuestAbandoned
	entry.progress.Revision = q.revision
	return nil
}

// Lookup reports one quest entry, including terminal entries that have not
// been compacted yet.
func (q *QuestCheckpointCompactor) Lookup(playerID, questID string) (QuestProgress, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	entry := q.entries[entryKey{playerID: playerID, questID: questID}]
	if entry == nil {
		return QuestProgress{}, false
	}
	return entry.progress, true
}

// PlayerProgress reports every entry of one player in ascending quest
// identifier order, including terminal entries that have not been compacted
// yet.
func (q *QuestCheckpointCompactor) PlayerProgress(playerID string) []QuestProgress {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]QuestProgress, 0, q.playerCount[playerID])
	for key, entry := range q.entries {
		if key.playerID == playerID {
			out = append(out, entry.progress)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].QuestID < out[j].QuestID })
	return out
}

// ActiveCount reports how many active or ready quests one player holds.
func (q *QuestCheckpointCompactor) ActiveCount(playerID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.liveCount[playerID]
}

// Checkpoint folds at most CheckpointBudget of the player's oldest
// unprocessed progress records into one checkpoint record. Folded counts the
// records consumed, Retained counts the records still unprocessed for that
// player and Checkpoints counts the checkpoint records now held for the
// player. A pass that folds nothing leaves the generation unchanged.
func (q *QuestCheckpointCompactor) Checkpoint(playerID string) (CheckpointReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	report := CheckpointReport{
		PlayerID:    playerID,
		Checkpoints: q.checkpoints[playerID],
		Generation:  q.generation,
	}
	journal := q.records[playerID]
	remaining := 0
	if journal != nil {
		remaining = journal.pendingCount()
	}
	budget := q.cfg.CheckpointBudget
	if budget < 0 {
		budget = 0
	}
	folded := budget
	if folded > remaining {
		folded = remaining
	}
	if folded > 0 {
		for i := 0; i < folded; i++ {
			node := journal.items[journal.head]
			q.consumeNodeLocked(node)
			q.stats.Folded++
		}
		q.checkpoints[playerID]++
		q.stats.CheckpointRuns++
		q.generation++
		q.stats.Generation = q.generation
		if current := q.records[playerID]; current != nil {
			report.Retained = current.pendingCount()
		}
		report.Checkpoints = q.checkpoints[playerID]
		report.Generation = q.generation
	}
	report.Folded = folded
	return report, nil
}

// Reconcile inspects at most ProgressBudget unprocessed progress records,
// oldest first, whose cycle is not after the given cycle. Records that belong
// to a live quest are folded into that player's checkpoint store; records that
// belong to a claimed or abandoned quest are dropped. Retained counts inspected
// records that were neither folded nor dropped. The generation advances when
// the pass changes anything.
func (q *QuestCheckpointCompactor) Reconcile(cycle uint64) (ReconcileReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	report := ReconcileReport{Cycle: cycle, Generation: q.generation}
	budget := q.cfg.ProgressBudget
	if budget < 0 {
		budget = 0
	}
	examined := 0
	folded := 0
	dropped := 0
	node := q.globalHead
	for node != nil && examined < budget {
		next := node.next
		if node.rec.Cycle <= cycle {
			examined++
			entry := q.entries[entryKey{playerID: node.rec.PlayerID, questID: node.rec.QuestID}]
			live := entry != nil && (entry.progress.State == QuestActive || entry.progress.State == QuestReady)
			q.consumeNodeLocked(node)
			q.stats.Reconciled++
			if live {
				folded++
				q.stats.Folded++
			} else {
				dropped++
			}
		}
		node = next
	}
	report.Examined = examined
	report.Folded = folded
	report.Dropped = dropped
	report.Retained = 0
	report.BudgetLeft = budget - examined
	q.stats.Examined = examined
	if examined > 0 {
		q.generation++
		q.stats.Generation = q.generation
	}
	report.Generation = q.generation
	return report, nil
}

// Compact removes every claimed or abandoned entry, drops the unprocessed
// records that belong to those entries and removes emptied player journals.
// Live entries, their pending records and their order are preserved. A pass
// that removes anything advances the generation and leaves the revision
// unchanged.
func (q *QuestCheckpointCompactor) Compact() (CompactionReport, error) {
	return q.compactLocked("")
}

// CompactPlayer is Compact restricted to one player.
func (q *QuestCheckpointCompactor) CompactPlayer(playerID string) (CompactionReport, error) {
	return q.compactLocked(playerID)
}

// compactLocked implements both Compact and CompactPlayer and takes q.mu
// itself; the exported wrappers do not hold the lock.
func (q *QuestCheckpointCompactor) compactLocked(onlyPlayer string) (CompactionReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snapCache = nil
	report := CompactionReport{PlayerID: onlyPlayer, Generation: q.generation}

	before := 0
	for key := range q.entries {
		if onlyPlayer == "" || key.playerID == onlyPlayer {
			before++
		}
	}

	terminalByPlayer := make(map[string]map[string]struct{})
	removedEntries := 0
	for key, entry := range q.entries {
		if onlyPlayer != "" && key.playerID != onlyPlayer {
			continue
		}
		if entry.progress.State != QuestClaimed && entry.progress.State != QuestAbandoned {
			continue
		}
		quests := terminalByPlayer[key.playerID]
		if quests == nil {
			quests = make(map[string]struct{})
			terminalByPlayer[key.playerID] = quests
		}
		quests[key.questID] = struct{}{}
		delete(q.entries, key)
		removedEntries++
	}

	removedRecords := 0
	for playerID, terminalQuests := range terminalByPlayer {
		if journal := q.records[playerID]; journal != nil {
			pendingNodes := journal.items[journal.head:]
			kept := make([]*recordNode, 0, len(pendingNodes))
			for _, node := range pendingNodes {
				if _, isTerminal := terminalQuests[node.rec.QuestID]; isTerminal {
					q.unlinkNodeLocked(node)
					removedRecords++
					q.pending--
				} else {
					kept = append(kept, node)
				}
			}
			if len(kept) == 0 {
				delete(q.records, playerID)
			} else {
				journal.items = kept
				journal.head = 0
			}
		}
	}

	q.rebuildIndexesLocked()
	for playerID := range terminalByPlayer {
		if q.playerCount[playerID] == 0 {
			delete(q.checkpoints, playerID)
		}
	}
	report.EntriesBefore = before
	report.Dropped = removedEntries
	report.EntriesAfter = before - removedEntries
	report.RecordsDropped = removedRecords
	if removedEntries > 0 || removedRecords > 0 {
		q.generation++
		q.stats.Generation = q.generation
	}
	report.Generation = q.generation
	return report, nil
}

// Snapshot exports the compactor as opaque bytes.
func (q *QuestCheckpointCompactor) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.snapCache == nil {
		out := make([]byte, 9+snapshotBodySizeLocked(q))
		encoder := snapEnc{b: out[9:]}
		encodeSnapshotBodyLocked(q, &encoder)
		out[0] = snapshotMagic0
		out[1] = snapshotMagic1
		out[2] = snapshotMagic2
		out[3] = snapshotMagic3
		out[4] = snapshotVersion
		binary.LittleEndian.PutUint32(out[5:9], crc32.ChecksumIEEE(out[9:]))
		q.snapCache = out
	}
	return q.snapCache, nil
}

// Restore replaces the whole compactor state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (q *QuestCheckpointCompactor) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.loadSnapshotLocked(state)
	return nil
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

func (q *QuestCheckpointCompactor) appendRecordLocked(playerID, questID string, cycle uint64) {
	q.sequence++
	node := &recordNode{rec: progressRecord{
		seq:      q.sequence,
		PlayerID: playerID,
		QuestID:  questID,
		Cycle:    cycle,
	}}
	if q.globalTail == nil {
		q.globalHead = node
		q.globalTail = node
	} else {
		q.globalTail.next = node
		node.prev = q.globalTail
		q.globalTail = node
	}
	journal := q.records[playerID]
	if journal == nil {
		journal = &playerJournal{}
		q.records[playerID] = journal
	}
	journal.items = append(journal.items, node)
	q.pending++
}

func (q *QuestCheckpointCompactor) unlinkNodeLocked(node *recordNode) {
	if node.prev != nil {
		node.prev.next = node.next
	} else if q.globalHead == node {
		q.globalHead = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else if q.globalTail == node {
		q.globalTail = node.prev
	}
}

// consumeNodeLocked settles one pending node: it is removed from the global
// queue, released from its per-player journal and counted as no longer
// pending. The caller must hold q.mu.
func (q *QuestCheckpointCompactor) consumeNodeLocked(node *recordNode) {
	q.unlinkNodeLocked(node)
	if journal := q.records[node.rec.PlayerID]; journal != nil &&
		journal.head < len(journal.items) && journal.items[journal.head] == node {
		journal.items[journal.head] = nil
		journal.head++
		if journal.head == len(journal.items) {
			delete(q.records, node.rec.PlayerID)
		} else {
			journal.compactPrefix()
		}
	}
	q.pending--
}

// rebuildIndexesLocked rebuilds the per-player entry/live indexes and the
// visible count gauges from the flat entry map.
func (q *QuestCheckpointCompactor) rebuildIndexesLocked() {
	playerCount := make(map[string]int)
	liveCount := make(map[string]int)
	var active, ready, claimed, abandoned int
	for key, entry := range q.entries {
		playerCount[key.playerID]++
		switch entry.progress.State {
		case QuestActive:
			active++
			liveCount[key.playerID]++
		case QuestReady:
			ready++
			liveCount[key.playerID]++
		case QuestClaimed:
			claimed++
		case QuestAbandoned:
			abandoned++
		}
	}
	q.playerCount = playerCount
	q.liveCount = liveCount
	q.stats.Players = len(playerCount)
	q.stats.Active = active
	q.stats.Ready = ready
	q.stats.Claimed = claimed
	q.stats.Abandoned = abandoned
}

// ---------------------------------------------------------------------------
// Opaque snapshot codec: magic + version + CRC32 + self-describing
// little-endian body. The encoding is a single linear pass over flat state
// with no reflection, so a 50k-record snapshot stays inside the save budget.
// ---------------------------------------------------------------------------

const (
	snapshotMagic0  byte = 'Q'
	snapshotMagic1  byte = 'P'
	snapshotMagic2  byte = 'C'
	snapshotMagic3  byte = '1'
	snapshotVersion byte = 2
)

// snapEnc writes the snapshot body at a fixed offset into an exactly sized
// buffer, avoiding append growth and per-field slice bookkeeping.
type snapEnc struct {
	b []byte
	p int
}

func (e *snapEnc) uint64Value(v uint64) {
	binary.LittleEndian.PutUint64(e.b[e.p:], v)
	e.p += 8
}

func (e *snapEnc) uvarint(v uint64) {
	e.p += binary.PutUvarint(e.b[e.p:], v)
}

func (e *snapEnc) stringValue(s string) {
	e.uvarint(uint64(len(s)))
	copy(e.b[e.p:], s)
	e.p += len(s)
}

type snapshotReader struct {
	b   []byte
	pos int
}

func (r *snapshotReader) uint64Value() (uint64, error) {
	if r.pos+8 > len(r.b) {
		return 0, ErrBadSnapshot
	}
	v := binary.LittleEndian.Uint64(r.b[r.pos:])
	r.pos += 8
	return v, nil
}

func (r *snapshotReader) uvarint() (uint64, error) {
	v, n := binary.Uvarint(r.b[r.pos:])
	if n <= 0 {
		return 0, ErrBadSnapshot
	}
	r.pos += n
	return v, nil
}

func (r *snapshotReader) stringValue() (string, error) {
	length, err := r.uvarint()
	if err != nil {
		return "", err
	}
	if length > uint64(len(r.b)-r.pos) {
		return "", ErrBadSnapshot
	}
	s := string(r.b[r.pos : r.pos+int(length)])
	r.pos += int(length)
	return s, nil
}

type snapshotState struct {
	generation  uint64
	revision    uint64
	cycle       uint64
	sequence    uint64
	stats       QuestStats
	defs        []QuestDef
	entries     []QuestProgress
	records     []progressRecord
	checkpoints map[string]int
}

func uvarintSize(v uint64) int {
	n := 1
	for v >= 0x80 {
		v >>= 7
		n++
	}
	return n
}

func stringSize(s string) int { return uvarintSize(uint64(len(s))) + len(s) }

// snapshotBodySizeLocked returns the exact encoded body size, mirroring
// encodeSnapshotBodyLocked field by field.
func snapshotBodySizeLocked(q *QuestCheckpointCompactor) int {
	size := 32 // generation, revision, cycle, sequence
	stats := q.stats
	size += uvarintSize(uint64(stats.Players))
	size += uvarintSize(uint64(stats.Active))
	size += uvarintSize(uint64(stats.Ready))
	size += uvarintSize(uint64(stats.Claimed))
	size += uvarintSize(uint64(stats.Abandoned))
	size += 40 // Claims, Rewards, Folded, CheckpointRuns, Reconciled
	size += uvarintSize(uint64(stats.Examined))
	size += 8 // Rejected

	size += uvarintSize(uint64(len(q.defs)))
	for _, def := range q.defs {
		size += stringSize(def.QuestID) + uvarintSize(uint64(def.Target)) + uvarintSize(uint64(def.Reward))
	}

	size += uvarintSize(uint64(len(q.entries)))
	for key, entry := range q.entries {
		progress := &entry.progress
		size += stringSize(key.playerID) + stringSize(key.questID)
		size += uvarintSize(uint64(progress.Progress))
		size += uvarintSize(uint64(progress.Target))
		size += stringSize(progress.State) + 16 // Revision, Cycle
	}

	size += uvarintSize(uint64(q.pending))
	for node := q.globalHead; node != nil; node = node.next {
		record := &node.rec
		size += 8 + stringSize(record.PlayerID) + stringSize(record.QuestID) + 8
	}

	size += uvarintSize(uint64(len(q.checkpoints)))
	for playerID, count := range q.checkpoints {
		size += stringSize(playerID) + uvarintSize(uint64(count))
	}
	return size
}

func encodeSnapshotBodyLocked(q *QuestCheckpointCompactor, w *snapEnc) {
	w.uint64Value(q.generation)
	w.uint64Value(q.revision)
	w.uint64Value(q.cycle)
	w.uint64Value(q.sequence)

	stats := q.stats
	w.uvarint(uint64(stats.Players))
	w.uvarint(uint64(stats.Active))
	w.uvarint(uint64(stats.Ready))
	w.uvarint(uint64(stats.Claimed))
	w.uvarint(uint64(stats.Abandoned))
	w.uint64Value(uint64(stats.Claims))
	w.uint64Value(uint64(stats.Rewards))
	w.uint64Value(uint64(stats.Folded))
	w.uint64Value(uint64(stats.CheckpointRuns))
	w.uint64Value(uint64(stats.Reconciled))
	w.uvarint(uint64(stats.Examined))
	w.uint64Value(uint64(stats.Rejected))

	w.uvarint(uint64(len(q.defs)))
	for _, def := range q.defs {
		w.stringValue(def.QuestID)
		w.uvarint(uint64(def.Target))
		w.uvarint(uint64(def.Reward))
	}

	w.uvarint(uint64(len(q.entries)))
	for key, entry := range q.entries {
		progress := &entry.progress
		w.stringValue(key.playerID)
		w.stringValue(key.questID)
		w.uvarint(uint64(progress.Progress))
		w.uvarint(uint64(progress.Target))
		w.stringValue(progress.State)
		w.uint64Value(progress.Revision)
		w.uint64Value(progress.Cycle)
	}

	w.uvarint(uint64(q.pending))
	for node := q.globalHead; node != nil; node = node.next {
		record := &node.rec
		w.uint64Value(record.seq)
		w.stringValue(record.PlayerID)
		w.stringValue(record.QuestID)
		w.uint64Value(record.Cycle)
	}

	w.uvarint(uint64(len(q.checkpoints)))
	for playerID, count := range q.checkpoints {
		w.stringValue(playerID)
		w.uvarint(uint64(count))
	}
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	if len(data) < 9 {
		return nil, ErrBadSnapshot
	}
	if data[0] != snapshotMagic0 || data[1] != snapshotMagic1 ||
		data[2] != snapshotMagic2 || data[3] != snapshotMagic3 || data[4] != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	wantCRC := binary.LittleEndian.Uint32(data[5:9])
	body := data[9:]
	if crc32.ChecksumIEEE(body) != wantCRC {
		return nil, ErrBadSnapshot
	}
	r := snapshotReader{b: body}
	state := &snapshotState{checkpoints: make(map[string]int)}
	var err error

	if state.generation, err = r.uint64Value(); err != nil {
		return nil, err
	}
	if state.revision, err = r.uint64Value(); err != nil {
		return nil, err
	}
	if state.cycle, err = r.uint64Value(); err != nil {
		return nil, err
	}
	if state.sequence, err = r.uint64Value(); err != nil {
		return nil, err
	}

	if state.stats.Players, err = readInt(&r); err != nil {
		return nil, err
	}
	if state.stats.Active, err = readInt(&r); err != nil {
		return nil, err
	}
	if state.stats.Ready, err = readInt(&r); err != nil {
		return nil, err
	}
	if state.stats.Claimed, err = readInt(&r); err != nil {
		return nil, err
	}
	if state.stats.Abandoned, err = readInt(&r); err != nil {
		return nil, err
	}
	if v, err := r.uint64Value(); err != nil {
		return nil, err
	} else {
		state.stats.Claims = int64(v)
	}
	if v, err := r.uint64Value(); err != nil {
		return nil, err
	} else {
		state.stats.Rewards = int64(v)
	}
	if v, err := r.uint64Value(); err != nil {
		return nil, err
	} else {
		state.stats.Folded = int64(v)
	}
	if v, err := r.uint64Value(); err != nil {
		return nil, err
	} else {
		state.stats.CheckpointRuns = int64(v)
	}
	if v, err := r.uint64Value(); err != nil {
		return nil, err
	} else {
		state.stats.Reconciled = int64(v)
	}
	if state.stats.Examined, err = readInt(&r); err != nil {
		return nil, err
	}
	if v, err := r.uint64Value(); err != nil {
		return nil, err
	} else {
		state.stats.Rejected = int64(v)
	}

	defCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < defCount; i++ {
		def := QuestDef{}
		if def.QuestID, err = r.stringValue(); err != nil {
			return nil, err
		}
		target, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		reward, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		def.Target = int(target)
		def.Reward = int(reward)
		state.defs = append(state.defs, def)
	}

	entryCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < entryCount; i++ {
		progress := QuestProgress{}
		if progress.PlayerID, err = r.stringValue(); err != nil {
			return nil, err
		}
		if progress.QuestID, err = r.stringValue(); err != nil {
			return nil, err
		}
		progressValue, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		progress.Progress = int(progressValue)
		targetValue, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		progress.Target = int(targetValue)
		if progress.State, err = r.stringValue(); err != nil {
			return nil, err
		}
		if progress.Revision, err = r.uint64Value(); err != nil {
			return nil, err
		}
		if progress.Cycle, err = r.uint64Value(); err != nil {
			return nil, err
		}
		state.entries = append(state.entries, progress)
	}

	recordCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < recordCount; i++ {
		record := progressRecord{}
		if record.seq, err = r.uint64Value(); err != nil {
			return nil, err
		}
		if record.PlayerID, err = r.stringValue(); err != nil {
			return nil, err
		}
		if record.QuestID, err = r.stringValue(); err != nil {
			return nil, err
		}
		if record.Cycle, err = r.uint64Value(); err != nil {
			return nil, err
		}
		state.records = append(state.records, record)
	}

	checkpointCount, err := r.uvarint()
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < checkpointCount; i++ {
		playerID, err := r.stringValue()
		if err != nil {
			return nil, err
		}
		count, err := r.uvarint()
		if err != nil {
			return nil, err
		}
		state.checkpoints[playerID] = int(count)
	}

	if r.pos != len(r.b) {
		return nil, ErrBadSnapshot
	}
	return state, nil
}

func readInt(r *snapshotReader) (int, error) {
	v, err := r.uvarint()
	if err != nil {
		return 0, err
	}
	return int(v), nil
}

func (q *QuestCheckpointCompactor) loadSnapshotLocked(state *snapshotState) {
	q.snapCache = nil
	q.generation = state.generation
	q.revision = state.revision
	q.cycle = state.cycle
	q.sequence = state.sequence
	q.defs = make(map[string]QuestDef, len(state.defs))
	for _, def := range state.defs {
		q.defs[def.QuestID] = def
	}
	q.entries = make(map[entryKey]*questEntry, len(state.entries))
	for i := range state.entries {
		progress := state.entries[i]
		q.entries[entryKey{playerID: progress.PlayerID, questID: progress.QuestID}] = &questEntry{progress: progress}
	}
	q.records = make(map[string]*playerJournal)
	q.checkpoints = make(map[string]int, len(state.checkpoints))
	for playerID, count := range state.checkpoints {
		q.checkpoints[playerID] = count
	}
	q.globalHead = nil
	q.globalTail = nil
	q.pending = 0
	for i := range state.records {
		record := state.records[i]
		node := &recordNode{rec: record}
		if q.globalTail == nil {
			q.globalHead = node
			q.globalTail = node
		} else {
			q.globalTail.next = node
			node.prev = q.globalTail
			q.globalTail = node
		}
		journal := q.records[record.PlayerID]
		if journal == nil {
			journal = &playerJournal{}
			q.records[record.PlayerID] = journal
		}
		journal.items = append(journal.items, node)
		q.pending++
	}
	q.stats = state.stats
	q.rebuildIndexesLocked()
	q.stats.Generation = q.generation
}
