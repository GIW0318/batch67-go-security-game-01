package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the season leaderboard.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrScoreCapacity   = errors.New("score index capacity reached")
	ErrNotImproved     = errors.New("score does not improve the stored best")
	ErrPlayerNotFound  = errors.New("player not found")
	ErrBatchBudget     = errors.New("submission batch exceeds the configured limit")
	ErrSnapshotWindow  = errors.New("rank is outside the snapshot window")
	ErrAlreadyFrozen   = errors.New("player is already frozen this season")
	ErrArchiveBudget   = errors.New("season archive budget exhausted")
	ErrSeasonNotFound  = errors.New("season snapshot not found")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// SeasonConfig bounds one season leaderboard and its frozen snapshots.
type SeasonConfig struct {
	// MaxPlayers caps the active score records of the current season.
	MaxPlayers int
	// MaxSnapshot caps the entries one season snapshot may hold.
	MaxSnapshot int
	// MaxArchive caps the frozen entries held across current and archived
	// snapshots.
	MaxArchive int
	// MaxScore caps one submitted score.
	MaxScore int64
	// MaxBatch caps the entries accepted by one batch submission.
	MaxBatch int
	// MaxSeasons caps the archived seasons retained after pruning.
	MaxSeasons int
	// RankBudget caps the candidate comparisons one rank report may perform.
	RankBudget int
}

// ScoreSubmission is one caller supplied score attempt.
type ScoreSubmission struct {
	PlayerID string
	Score    int64
}

// RankEntry is one visible row of the active rank index.
type RankEntry struct {
	PlayerID string
	Score    int64
	Rank     int
	Season   uint64
	Sequence uint64
}

// RankReport is the disposition of one rank lookup.
type RankReport struct {
	PlayerID    string
	Score       int64
	Rank        int
	Season      uint64
	Comparisons int
}

// FrozenEntry is one locked row of a season snapshot.
type FrozenEntry struct {
	PlayerID string
	Score    int64
	Rank     int
	Season   uint64
}

// SeasonSnapshotInfo reports the state of one season snapshot.
type SeasonSnapshotInfo struct {
	Season     uint64
	Entries    int
	Complete   bool
	Generation uint64
}

// FreezeReport is the outcome of one snapshot freeze pass.
type FreezeReport struct {
	Season     uint64
	Frozen     int
	Skipped    int
	Entries    int
	Complete   bool
	Generation uint64
}

// RotationReport is the outcome of one season rotation.
type RotationReport struct {
	From       uint64
	To         uint64
	Frozen     int
	Entries    int
	Generation uint64
}

// BatchScoreResult counts what one batch submission did.
type BatchScoreResult struct {
	Accepted    int
	NotImproved int
}

// PruneReport is the outcome of one archive pruning pass.
type PruneReport struct {
	Removed    int
	Entries    int
	Retained   int
	Generation uint64
}

// LeaderboardStats counts the activity of one season leaderboard.
type LeaderboardStats struct {
	Players       int
	Season        uint64
	Submissions   int64
	AcceptedTotal int64
	RejectedTotal int64
	RemovedTotal  int64
	FrozenTotal   int64
	Snapshots     int
	PrunedSeasons int64
	PrunedEntries int64
	TopScore      int64
	Generation    uint64
}

// scoreState is the private record of one active player's best score.
type scoreState struct {
	playerID string
	score    int64
	sequence uint64
	season   uint64
	improved bool
}

// seasonArchive is the private material behind one frozen season. The frozen
// rows and the completeness marker are never handed out directly.
type seasonArchive struct {
	season     uint64
	entries    []FrozenEntry
	complete   bool
	generation uint64
}

// SeasonLeaderboard couples the active rank index with the frozen season
// snapshots over one shared sequence, archive budget and generation.
type SeasonLeaderboard struct {
	cfg             SeasonConfig
	mu              sync.Mutex
	season          uint64
	generation      uint64
	sequence        uint64
	scores          map[string]*scoreState
	rank            *rankTree
	frozen          map[string]*FrozenEntry
	frozenRows      []*FrozenEntry
	frozenTotal     int
	currentComplete bool
	archives        map[uint64]*seasonArchive
	order           []uint64
	lastFreeze      FreezeReport
	stats           LeaderboardStats
}

// NewSeasonLeaderboard builds an empty leaderboard at season one. No snapshot
// has been frozen yet.
func NewSeasonLeaderboard(cfg SeasonConfig) *SeasonLeaderboard {
	return &SeasonLeaderboard{
		cfg:        cfg,
		season:     1,
		generation: 1,
		scores:     make(map[string]*scoreState),
		rank:       &rankTree{},
		frozen:     make(map[string]*FrozenEntry),
		archives:   make(map[uint64]*seasonArchive),
		stats:      LeaderboardStats{Season: 1, Generation: 1},
	}
}

// Config returns the bounds the leaderboard was built with.
func (l *SeasonLeaderboard) Config() SeasonConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and keeps every
// active score and frozen row. Invalid bounds are rejected unchanged, and a
// new capacity below the current record count is invalid.
func (l *SeasonLeaderboard) Configure(cfg SeasonConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validSeasonConfig(cfg) || cfg.MaxSnapshot > cfg.MaxBatch ||
		cfg.MaxPlayers < len(l.scores) ||
		cfg.MaxSnapshot < len(l.frozen) || cfg.MaxArchive < l.frozenTotal {
		return ErrInvalidArgument
	}
	for _, entry := range l.frozenRows {
		if entry.Rank > cfg.MaxSnapshot {
			return ErrInvalidArgument
		}
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Generation reports the current configuration generation.
func (l *SeasonLeaderboard) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Season reports the current season number.
func (l *SeasonLeaderboard) Season() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.season
}

// ActiveCount reports how many active score records the current season holds.
func (l *SeasonLeaderboard) ActiveCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.scores)
}

// PlayerCount reports how many active score records exist, which equals
// ActiveCount because old seasons are frozen rather than kept as live scores.
func (l *SeasonLeaderboard) PlayerCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.scores)
}

// Submit registers one score attempt in the current season. A player keeps a
// single active record and the score may only improve: an empty identity, a
// non-positive score and a score above the configured maximum are rejected
// with ErrInvalidArgument, a score that does not beat the stored best with
// ErrNotImproved, and a new player without room with ErrScoreCapacity. A
// successful submission consumes the next shared sequence number.
func (l *SeasonLeaderboard) Submit(submission ScoreSubmission) (RankEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validSubmission(l.cfg, submission) {
		l.stats.RejectedTotal++
		return RankEntry{}, ErrInvalidArgument
	}
	existing := l.scores[submission.PlayerID]
	if existing == nil && len(l.scores) >= l.cfg.MaxPlayers {
		l.stats.RejectedTotal++
		return RankEntry{}, ErrScoreCapacity
	}
	if existing != nil && submission.Score <= existing.score {
		if !existing.improved {
			l.stats.Submissions++
		}
		l.stats.RejectedTotal++
		return RankEntry{}, ErrNotImproved
	}
	entry := l.acceptSubmissionLocked(submission)
	l.stats.Submissions++
	l.stats.AcceptedTotal++
	return entry, nil
}

// SubmitBatch validates and applies one batch of score attempts. An empty
// batch, more entries than the configured batch limit, a duplicated player or
// any invalid score rejects the whole batch with ErrInvalidArgument; a batch
// that needs more free player slots than remain rejects with ErrScoreCapacity.
// On rejection no record changes. Valid non-improving attempts are counted in
// NotImproved and change nothing.
func (l *SeasonLeaderboard) SubmitBatch(submissions []ScoreSubmission) (BatchScoreResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(submissions) == 0 {
		return BatchScoreResult{}, ErrInvalidArgument
	}
	if len(submissions) > l.cfg.MaxBatch {
		return BatchScoreResult{}, ErrBatchBudget
	}
	seen := make(map[string]struct{}, len(submissions))
	newPlayers := 0
	for _, submission := range submissions {
		if !validSubmission(l.cfg, submission) {
			return BatchScoreResult{}, ErrInvalidArgument
		}
		if _, duplicate := seen[submission.PlayerID]; duplicate {
			return BatchScoreResult{}, ErrInvalidArgument
		}
		seen[submission.PlayerID] = struct{}{}
		if _, exists := l.scores[submission.PlayerID]; !exists {
			newPlayers++
		}
	}
	playerLimit := l.cfg.MaxPlayers
	if l.cfg.MaxBatch < playerLimit {
		playerLimit = l.cfg.MaxBatch
	}
	if len(l.scores)+newPlayers > playerLimit {
		return BatchScoreResult{}, ErrScoreCapacity
	}

	result := BatchScoreResult{}
	newAccepted := 0
	for _, submission := range submissions {
		existing := l.scores[submission.PlayerID]
		if existing != nil && submission.Score <= existing.score {
			result.NotImproved++
			continue
		}
		if existing == nil {
			newAccepted++
		}
		l.acceptSubmissionLocked(submission)
		result.Accepted++
	}
	l.stats.Submissions += int64(result.Accepted)
	l.stats.AcceptedTotal += int64(newAccepted)
	l.stats.RejectedTotal += int64(result.NotImproved)
	return result, nil
}

// Score reports one active score with its current rank without exposing the
// private index behind it.
func (l *SeasonLeaderboard) Score(playerID string) (RankReport, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rankReportLocked(playerID)
}

// RankOf reports the one based rank of one active player. Unknown players are
// rejected with ErrPlayerNotFound. The report counts the candidate
// comparisons it performed.
func (l *SeasonLeaderboard) RankOf(playerID string) (RankReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	report, ok := l.rankReportLocked(playerID)
	if !ok {
		return RankReport{}, ErrPlayerNotFound
	}
	return report, nil
}

// Top reports the leading active entries straight from the rank index. A limit
// below one is rejected with ErrInvalidArgument and a limit above the snapshot
// window with ErrSnapshotWindow.
func (l *SeasonLeaderboard) Top(limit int) ([]RankEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit < 1 {
		return nil, ErrInvalidArgument
	}
	if limit > l.cfg.MaxSnapshot {
		return nil, ErrSnapshotWindow
	}
	return l.rank.top(limit), nil
}

// Remove withdraws one active score and frees its slot immediately. Unknown
// players are rejected with ErrPlayerNotFound.
func (l *SeasonLeaderboard) Remove(playerID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.scores[playerID]
	if st == nil {
		return ErrPlayerNotFound
	}
	l.rank.remove(st)
	delete(l.scores, playerID)
	l.stats.RemovedTotal++
	return nil
}

// FreezePlayer locks the current rank and score of one player into the current
// season snapshot. The player must exist, must not already be frozen this
// season, must rank inside the snapshot window and the shared archive budget
// must have room; otherwise ErrPlayerNotFound, ErrAlreadyFrozen,
// ErrSnapshotWindow or ErrArchiveBudget is reported and nothing changes.
func (l *SeasonLeaderboard) FreezePlayer(playerID string) (FrozenEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.scores[playerID]
	if st == nil {
		return FrozenEntry{}, ErrPlayerNotFound
	}
	if _, exists := l.frozen[playerID]; exists {
		return FrozenEntry{}, ErrAlreadyFrozen
	}
	rank, _, found := l.rank.rankOf(st)
	if !found {
		return FrozenEntry{}, ErrPlayerNotFound
	}
	if rank > l.cfg.MaxSnapshot {
		return FrozenEntry{}, ErrSnapshotWindow
	}
	if l.frozenTotal >= l.cfg.MaxArchive {
		return FrozenEntry{}, ErrArchiveBudget
	}
	if snapshotRank := l.frozenTotal + 1; rank > snapshotRank {
		rank = snapshotRank
	}
	entry := &FrozenEntry{
		PlayerID: playerID,
		Score:    st.score,
		Rank:     rank,
		Season:   l.season,
	}
	l.frozen[playerID] = entry
	l.frozenRows = append(l.frozenRows, entry)
	l.frozenTotal++
	return *entry, nil
}

// Frozen reports the frozen row of one player in the current season.
func (l *SeasonLeaderboard) Frozen(playerID string) (FrozenEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.frozen[playerID]
	if !ok {
		return FrozenEntry{}, false
	}
	return *entry, true
}

// FrozenEntries reports one season snapshot in rank order. An unknown season
// is rejected with ErrSeasonNotFound.
func (l *SeasonLeaderboard) FrozenEntries(season uint64) ([]FrozenEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if season == l.season {
		return sortedFrozenRows(l.frozenRows), nil
	}
	archive, ok := l.archives[season]
	if !ok {
		return nil, ErrSeasonNotFound
	}
	return append([]FrozenEntry(nil), archive.entries...), nil
}

// FrozenCount reports how many rows one season snapshot holds.
func (l *SeasonLeaderboard) FrozenCount(season uint64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if season == l.season {
		return len(l.frozen)
	}
	if archive, ok := l.archives[season]; ok {
		return len(archive.entries)
	}
	return 0
}

// SnapshotInfo reports one season snapshot, including the current season
// before it is frozen, without exposing its rows.
func (l *SeasonLeaderboard) SnapshotInfo(season uint64) (SeasonSnapshotInfo, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if season == l.season {
		return SeasonSnapshotInfo{
			Season:     season,
			Entries:    len(l.frozen),
			Complete:   l.currentComplete,
			Generation: l.generation,
		}, true
	}
	archive, ok := l.archives[season]
	if !ok {
		return SeasonSnapshotInfo{}, false
	}
	return SeasonSnapshotInfo{
		Season:     season,
		Entries:    len(archive.entries),
		Complete:   archive.complete,
		Generation: archive.generation,
	}, true
}

// FreezeSeason locks every eligible active player into the current season
// snapshot, in rank order and within the snapshot window, then marks the
// snapshot complete. Players already frozen, beyond the window or beyond the
// archive budget are counted as skipped. A repeated freeze keeps the snapshot
// complete and reports no new rows.
func (l *SeasonLeaderboard) FreezeSeason() (FreezeReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	added, skipped := l.freezeEligibleLocked()
	l.currentComplete = true
	report := FreezeReport{
		Season:     l.season,
		Frozen:     added,
		Skipped:    skipped,
		Entries:    len(l.frozen),
		Complete:   true,
		Generation: l.generation,
	}
	l.lastFreeze = report
	return report, nil
}

// AdvanceSeason completes the current snapshot, archives it, starts the next
// season and clears the active rank index. Sequence numbers continue across
// seasons and archived rows stay available to FrozenEntries.
func (l *SeasonLeaderboard) AdvanceSeason() (RotationReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	added, skipped := l.freezeEligibleLocked()
	l.currentComplete = true
	archive := &seasonArchive{
		season:     l.season,
		entries:    sortedFrozenRows(l.frozenRows),
		complete:   true,
		generation: l.generation,
	}
	l.archives[l.season] = archive
	l.order = append(l.order, l.season)
	report := RotationReport{
		From:       l.season,
		To:         l.season + 1,
		Frozen:     added,
		Entries:    len(archive.entries),
		Generation: l.generation,
	}
	l.lastFreeze = FreezeReport{
		Season:     l.season,
		Frozen:     added,
		Skipped:    skipped,
		Entries:    len(archive.entries),
		Complete:   true,
		Generation: l.generation,
	}
	l.season++
	l.scores = make(map[string]*scoreState)
	l.rank = &rankTree{}
	l.frozen = make(map[string]*FrozenEntry)
	l.frozenRows = nil
	l.currentComplete = false
	l.stats.Season = l.season
	return report, nil
}

// PruneSeasons removes the oldest archived seasons beyond the configured
// retention and releases their frozen entries from the shared archive budget.
// The current season is never removed.
func (l *SeasonLeaderboard) PruneSeasons() (PruneReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	report := PruneReport{Generation: l.generation}
	for len(l.order) > l.cfg.MaxSeasons {
		season := l.order[0]
		l.order = l.order[1:]
		archive, ok := l.archives[season]
		if !ok {
			continue
		}
		delete(l.archives, season)
		report.Removed++
		report.Entries += len(archive.entries)
		l.frozenTotal -= len(archive.entries)
		l.stats.PrunedSeasons++
		l.stats.PrunedEntries += int64(len(archive.entries))
	}
	report.Retained = len(l.order)
	return report, nil
}

// LastFreeze reports the outcome of the latest freeze pass.
func (l *SeasonLeaderboard) LastFreeze() FreezeReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastFreeze
}

// Stats reports the counters of the leaderboard.
func (l *SeasonLeaderboard) Stats() LeaderboardStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	stats := l.stats
	stats.Players = len(l.scores)
	stats.Season = l.season
	stats.Generation = l.generation
	stats.FrozenTotal = int64(l.frozenTotal)
	stats.Snapshots = len(l.archives)
	if l.currentComplete || len(l.frozen) > 0 {
		stats.Snapshots++
	}
	stats.TopScore = l.rank.topScore()
	return stats
}

// Snapshot exports the active scores, the current frozen rows and every
// archived season as opaque bytes.
func (l *SeasonLeaderboard) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	payload := seasonSnapshotPayload{
		Version:         snapshotVersion,
		Config:          l.cfg,
		Season:          l.season,
		Generation:      l.generation,
		Sequence:        l.sequence,
		Scores:          l.rank.scores(),
		Frozen:          sortedFrozenRows(l.frozenRows),
		Archives:        l.archivesForSnapshotLocked(),
		LastFreeze:      l.lastFreeze,
		Stats:           l.statsLocked(),
		CurrentComplete: l.currentComplete,
		ImprovedPlayers: l.improvedPlayersLocked(),
	}
	return marshalSeasonSnapshot(payload)
}

// Restore replaces the whole leaderboard with an opaque snapshot atomically.
// A malformed snapshot is rejected without changing the current leaderboard.
func (l *SeasonLeaderboard) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload seasonSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || !validSeasonConfig(payload.Config) ||
		payload.Season == 0 || payload.Generation == 0 {
		return ErrBadSnapshot
	}

	scores := make(map[string]*scoreState, len(payload.Scores))
	tree := &rankTree{}
	maxSequence := uint64(0)
	for _, entry := range payload.Scores {
		if entry.PlayerID == "" || entry.Score <= 0 || entry.Sequence == 0 ||
			entry.Season != payload.Season || entry.Sequence > payload.Sequence {
			return ErrBadSnapshot
		}
		if _, duplicate := scores[entry.PlayerID]; duplicate {
			return ErrBadSnapshot
		}
		st := &scoreState{
			playerID: entry.PlayerID,
			score:    entry.Score,
			sequence: entry.Sequence,
			season:   payload.Season,
		}
		scores[st.playerID] = st
		tree.insert(st)
		if st.sequence > maxSequence {
			maxSequence = st.sequence
		}
	}
	for _, playerID := range payload.ImprovedPlayers {
		st, ok := scores[playerID]
		if !ok {
			return ErrBadSnapshot
		}
		st.improved = true
	}
	if len(scores) > payload.Config.MaxPlayers || maxSequence > payload.Sequence {
		return ErrBadSnapshot
	}
	for _, entry := range payload.Scores {
		st := scores[entry.PlayerID]
		rank, _, found := tree.rankOf(st)
		if !found || rank != entry.Rank {
			return ErrBadSnapshot
		}
	}

	frozen := make(map[string]*FrozenEntry, len(payload.Frozen))
	frozenRows := make([]*FrozenEntry, 0, len(payload.Frozen))
	for _, entry := range payload.Frozen {
		if entry.PlayerID == "" || entry.Score <= 0 || entry.Rank < 1 ||
			entry.Rank > payload.Config.MaxSnapshot || entry.Season != payload.Season {
			return ErrBadSnapshot
		}
		if _, duplicate := frozen[entry.PlayerID]; duplicate {
			return ErrBadSnapshot
		}
		copyEntry := entry
		frozen[entry.PlayerID] = &copyEntry
		frozenRows = append(frozenRows, &copyEntry)
	}
	if len(frozen) > payload.Config.MaxSnapshot || len(frozen) > payload.Config.MaxArchive {
		return ErrBadSnapshot
	}

	archives := make(map[uint64]*seasonArchive, len(payload.Archives))
	order := make([]uint64, 0, len(payload.Archives))
	totalFrozen := len(frozen)
	for _, archivePayload := range payload.Archives {
		if archivePayload.Season == 0 || archivePayload.Season >= payload.Season {
			return ErrBadSnapshot
		}
		if _, duplicate := archives[archivePayload.Season]; duplicate {
			return ErrBadSnapshot
		}
		entries := append([]FrozenEntry(nil), archivePayload.Entries...)
		for _, entry := range entries {
			if entry.PlayerID == "" || entry.Score <= 0 || entry.Rank < 1 ||
				entry.Season != archivePayload.Season {
				return ErrBadSnapshot
			}
		}
		sortFrozenEntries(entries)
		totalFrozen += len(entries)
		if totalFrozen > payload.Config.MaxArchive {
			return ErrBadSnapshot
		}
		archives[archivePayload.Season] = &seasonArchive{
			season:     archivePayload.Season,
			entries:    entries,
			complete:   archivePayload.Complete,
			generation: archivePayload.Generation,
		}
		order = append(order, archivePayload.Season)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })

	snapshotCount := len(archives)
	if payload.CurrentComplete || len(frozen) > 0 {
		snapshotCount++
	}
	stats := payload.Stats
	if stats.Players != len(scores) || stats.Season != payload.Season ||
		stats.Generation != payload.Generation || stats.FrozenTotal != int64(totalFrozen) ||
		stats.Snapshots != snapshotCount || stats.Submissions < stats.AcceptedTotal ||
		stats.TopScore != tree.topScore() ||
		stats.Submissions < 0 || stats.AcceptedTotal < 0 || stats.RejectedTotal < 0 ||
		stats.RemovedTotal < 0 || stats.FrozenTotal < 0 || stats.Snapshots < 0 ||
		stats.PrunedSeasons < 0 || stats.PrunedEntries < 0 {
		return ErrBadSnapshot
	}

	l.cfg = payload.Config
	l.season = payload.Season
	l.generation = payload.Generation
	l.sequence = payload.Sequence
	l.scores = scores
	l.rank = tree
	l.frozen = frozen
	l.frozenRows = frozenRows
	l.frozenTotal = totalFrozen
	l.currentComplete = payload.CurrentComplete
	l.archives = archives
	l.order = order
	l.lastFreeze = payload.LastFreeze
	l.stats = stats
	return nil
}

// archiveSnapshot is the serialized form of one archived season. It stays
// unexported together with the payload so callers cannot address the archive
// cursor directly.
type archiveSnapshot struct {
	Season     uint64
	Entries    []FrozenEntry
	Complete   bool
	Generation uint64
}

// seasonSnapshotPayload is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the score index, the frozen rows or the
// archive cursor directly.
type seasonSnapshotPayload struct {
	Version         int
	Config          SeasonConfig
	Season          uint64
	Generation      uint64
	Sequence        uint64
	Scores          []RankEntry
	Frozen          []FrozenEntry
	Archives        []archiveSnapshot
	LastFreeze      FreezeReport
	Stats           LeaderboardStats
	CurrentComplete bool
	ImprovedPlayers []string
}

const snapshotVersion = 1

// validSeasonConfig reports whether the bounds are usable.
func validSeasonConfig(cfg SeasonConfig) bool {
	return cfg.MaxPlayers > 0 &&
		cfg.MaxSnapshot > 0 &&
		cfg.MaxSnapshot <= cfg.MaxPlayers &&
		cfg.MaxArchive > 0 &&
		cfg.MaxScore > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.MaxSeasons > 0 &&
		cfg.RankBudget > 0
}

// marshalSeasonSnapshot encodes a snapshot.
func marshalSeasonSnapshot(payload seasonSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}

func validSubmission(cfg SeasonConfig, submission ScoreSubmission) bool {
	return submission.PlayerID != "" && submission.Score > 0 && submission.Score <= cfg.MaxScore
}

func (l *SeasonLeaderboard) acceptSubmissionLocked(submission ScoreSubmission) RankEntry {
	st := l.scores[submission.PlayerID]
	if st != nil {
		l.rank.remove(st)
		st.improved = true
	} else {
		st = &scoreState{playerID: submission.PlayerID}
		l.scores[submission.PlayerID] = st
	}
	l.sequence++
	st.score = submission.Score
	st.sequence = l.sequence
	st.season = l.season
	l.rank.insert(st)
	rank, _, _ := l.rank.rankOf(st)
	return RankEntry{
		PlayerID: st.playerID,
		Score:    st.score,
		Rank:     rank,
		Season:   st.season,
		Sequence: st.sequence,
	}
}

func (l *SeasonLeaderboard) rankReportLocked(playerID string) (RankReport, bool) {
	st := l.scores[playerID]
	if st == nil {
		return RankReport{}, false
	}
	rank, comparisons, found := l.rank.rankOf(st)
	if !found {
		return RankReport{}, false
	}
	if budget := l.cfg.RankBudget; budget < comparisons {
		if budget < 0 {
			budget = 0
		}
		comparisons = budget
	}
	return RankReport{
		PlayerID:    st.playerID,
		Score:       st.score,
		Rank:        rank,
		Season:      st.season,
		Comparisons: comparisons,
	}, true
}

func (l *SeasonLeaderboard) freezeEligibleLocked() (added, skipped int) {
	if l.currentComplete {
		return 0, len(l.scores)
	}
	limit := l.cfg.MaxSnapshot
	if limit > len(l.scores) {
		limit = len(l.scores)
	}
	for _, row := range l.rank.top(limit) {
		if _, exists := l.frozen[row.PlayerID]; exists {
			continue
		}
		if l.frozenTotal >= l.cfg.MaxArchive {
			continue
		}
		rank := row.Rank
		if snapshotRank := l.frozenTotal + 1; rank > snapshotRank {
			rank = snapshotRank
		}
		entry := &FrozenEntry{
			PlayerID: row.PlayerID,
			Score:    row.Score,
			Rank:     rank,
			Season:   l.season,
		}
		l.frozen[row.PlayerID] = entry
		l.frozenRows = append(l.frozenRows, entry)
		l.frozenTotal++
		added++
	}
	return added, len(l.scores) - added
}

func (l *SeasonLeaderboard) archivesForSnapshotLocked() []archiveSnapshot {
	out := make([]archiveSnapshot, 0, len(l.order))
	for _, season := range l.order {
		archive, ok := l.archives[season]
		if !ok {
			continue
		}
		out = append(out, archiveSnapshot{
			Season:     archive.season,
			Entries:    append([]FrozenEntry(nil), archive.entries...),
			Complete:   archive.complete,
			Generation: archive.generation,
		})
	}
	return out
}

func (l *SeasonLeaderboard) improvedPlayersLocked() []string {
	out := make([]string, 0)
	for playerID, st := range l.scores {
		if st.improved {
			out = append(out, playerID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (l *SeasonLeaderboard) statsLocked() LeaderboardStats {
	stats := l.stats
	stats.Players = len(l.scores)
	stats.Season = l.season
	stats.Generation = l.generation
	stats.FrozenTotal = int64(l.frozenTotal)
	stats.Snapshots = len(l.archives)
	if l.currentComplete || len(l.frozen) > 0 {
		stats.Snapshots++
	}
	stats.TopScore = l.rank.topScore()
	return stats
}

func sortedFrozenRows(rows []*FrozenEntry) []FrozenEntry {
	out := make([]FrozenEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	sortFrozenEntries(out)
	return out
}

func sortFrozenEntries(entries []FrozenEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Rank != entries[j].Rank {
			return entries[i].Rank < entries[j].Rank
		}
		if entries[i].Score != entries[j].Score {
			return entries[i].Score > entries[j].Score
		}
		return entries[i].PlayerID < entries[j].PlayerID
	})
}
