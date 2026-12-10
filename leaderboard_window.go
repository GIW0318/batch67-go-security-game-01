package task

import (
	"container/heap"
	"errors"
	"slices"
	"sync"
)

// Errors reported by the leaderboard.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrScoreCapacity   = errors.New("score index capacity reached")
	ErrNotImproved     = errors.New("score does not improve the stored best")
	ErrPlayerNotFound  = errors.New("player not found")
	ErrSeasonStale     = errors.New("score belongs to an expired season")
	ErrBatchBudget     = errors.New("submission batch exceeds the configured limit")
	ErrWindowBudget    = errors.New("window size exceeds the configured maximum")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Score states kept by the leaderboard.
const (
	// ScoreActive marks a score submitted in the current season.
	ScoreActive = "active"
	// ScoreExpired marks a score from an earlier season.
	ScoreExpired = "expired"
)

// LeaderboardConfig bounds one leaderboard and its visible window.
type LeaderboardConfig struct {
	// MaxPlayers caps the number of score records the index holds, expired
	// records included.
	MaxPlayers int
	// MaxWindowSize caps how many entries the visible window may hold.
	MaxWindowSize int
	// WindowSize is the current window budget.
	WindowSize int
	// MaxScore caps one submitted score.
	MaxScore int64
	// MaxBatch caps the entries accepted by one batch submission.
	MaxBatch int
	// SeasonRetention is how many seasons an expired record stays on the
	// books before it may be reclaimed.
	SeasonRetention uint64
}

// Submission is one caller supplied score attempt.
type Submission struct {
	PlayerID string
	Score    int64
}

// ScoreRecord is the externally visible state of one stored score.
type ScoreRecord struct {
	PlayerID string
	Score    int64
	Season   uint64
	State    string
	Sequence uint64
}

// RankReport is the disposition of one rank lookup.
type RankReport struct {
	PlayerID string
	Rank     int
	Score    int64
	Season   uint64
}

// WindowEntry is one visible entry of the leaderboard window.
type WindowEntry struct {
	PlayerID string
	Rank     int
	Score    int64
}

// WindowReport reports the state of the materialised window.
type WindowReport struct {
	Season    uint64
	Size      int
	Entries   int
	Refreshed bool
	Stale     bool
}

// BatchResult counts what one batch submission did.
type BatchResult struct {
	Accepted    int
	NotImproved int
}

// CompactionStatus reports the outcome of one compaction pass.
type CompactionStatus struct {
	Applied int
	Pending int
	Season  uint64
}

// LeaderboardStats counts the activity of one leaderboard.
type LeaderboardStats struct {
	Players     int
	Active      int
	Expired     int
	Submissions int
	Accepted    int
	Rejected    int
	Removals    int
	Refreshes   int
	Compactions int
	Reclaimed   int
	Season      uint64
	TopScore    int64
}

// LeaderboardWindow keeps the score index, the materialised window and the
// season that couples them.
type LeaderboardWindow struct {
	cfg             LeaderboardConfig
	mu              sync.Mutex
	season          uint64
	seq             uint64
	scores          map[string]*scoreState
	activeOrder     []*scoreState
	orderDirty      bool
	window          []WindowEntry
	windowRefreshed bool
	windowFresh     bool
	lastCompaction  CompactionStatus
	stats           LeaderboardStats
}

// scoreState is the private record of one player's best score.
type scoreState struct {
	playerID     string
	score        int64
	season       uint64
	sequence     uint64
	rankPosition int
}

// NewLeaderboardWindow builds an empty leaderboard at season one. The visible
// window has never been materialised, so its status reports stale until the
// first refresh.
func NewLeaderboardWindow(cfg LeaderboardConfig) *LeaderboardWindow {
	return &LeaderboardWindow{
		cfg:        cfg,
		season:     1,
		scores:     make(map[string]*scoreState),
		orderDirty: true,
		stats:      LeaderboardStats{Season: 1},
	}
}

// Config returns the bounds the leaderboard was built with.
func (l *LeaderboardWindow) Config() LeaderboardConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds of the leaderboard. Invalid bounds are
// rejected without changing the leaderboard or its records. A successful
// configure invalidates the materialised window and keeps the rotation usage
// already spent in the current season.
func (l *LeaderboardWindow) Configure(cfg LeaderboardConfig) error {
	if !validLeaderboardConfig(cfg) {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	l.windowFresh = false
	return nil
}

// ResizeWindow replaces the window budget. A size outside one through the
// configured maximum is rejected, and a successful resize invalidates the
// materialised window.
func (l *LeaderboardWindow) ResizeWindow(size int) error {
	if size < 1 {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if size > l.cfg.MaxWindowSize {
		return ErrWindowBudget
	}
	l.cfg.WindowSize = size
	l.windowFresh = false
	return nil
}

// WindowSize returns the current window budget.
func (l *LeaderboardWindow) WindowSize() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.WindowSize
}

// Window returns the materialised window as it was last refreshed. It never
// recomputes on its own, so a stale window keeps returning its previous
// entries until the next refresh.
func (l *LeaderboardWindow) Window() []WindowEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return cloneWindowEntries(l.window)
}

// WindowStatus reports the current season, the window budget, how many entries
// the materialised window holds, whether it was ever refreshed and whether it
// is stale.
func (l *LeaderboardWindow) WindowStatus() WindowReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return WindowReport{
		Season:    l.season,
		Size:      l.cfg.WindowSize,
		Entries:   len(l.window),
		Refreshed: l.windowRefreshed,
		Stale:     !l.windowFresh,
	}
}

// RefreshWindow recomputes the visible window from the score index and clears
// the stale marker.
func (l *LeaderboardWindow) RefreshWindow() (WindowReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	entries := l.topWindowEntriesLocked(l.cfg.WindowSize)
	l.window = entries
	l.windowRefreshed = true
	l.windowFresh = true
	l.stats.Refreshes++

	return WindowReport{
		Season:    l.season,
		Size:      l.cfg.WindowSize,
		Entries:   len(entries),
		Refreshed: true,
		Stale:     false,
	}, nil
}

// SubmitScore registers one score attempt. A player keeps a single record and
// the score may only improve within the current season: an empty identity, a
// non-positive or over the configured maximum score is rejected with
// ErrInvalidArgument, a score that does not beat the stored best is rejected
// with ErrNotImproved, a player without room in a full index is rejected with
// ErrScoreCapacity, and a submission for a player whose record belongs to an
// earlier season replaces that record at the current season. A successful
// submission consumes the next sequence number and invalidates the window.
func (l *LeaderboardWindow) SubmitScore(submission Submission) (ScoreRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validSubmission(submission, l.cfg.MaxScore) {
		return ScoreRecord{}, ErrInvalidArgument
	}

	l.stats.Submissions++
	existing := l.scores[submission.PlayerID]
	if existing != nil && existing.season == l.season && submission.Score <= existing.score {
		l.stats.Rejected++
		return ScoreRecord{}, ErrNotImproved
	}

	if existing == nil {
		if len(l.scores) >= l.cfg.MaxPlayers {
			l.stats.Rejected++
			return ScoreRecord{}, ErrScoreCapacity
		}

		l.seq++
		record := &scoreState{
			playerID:     submission.PlayerID,
			score:        submission.Score,
			season:       l.season,
			sequence:     l.seq,
			rankPosition: -1,
		}
		l.scores[submission.PlayerID] = record
		l.stats.Players++
		l.stats.Active++
		l.stats.Accepted++
		l.noteTopScoreLocked(record.score)
		l.orderDirty = true
		l.windowFresh = false
		return l.recordViewLocked(record), nil
	}

	wasActive := existing.season == l.season
	if !wasActive {
		l.stats.Expired--
		l.stats.Active++
	}

	l.seq++
	existing.score = submission.Score
	existing.season = l.season
	existing.sequence = l.seq
	existing.rankPosition = -1
	l.stats.Accepted++
	l.noteTopScoreLocked(existing.score)
	l.orderDirty = true
	l.windowFresh = false

	return l.recordViewLocked(existing), nil
}

// SubmitBatch validates and applies one batch of submissions. An empty batch,
// more entries than the configured batch limit, a duplicated player or any
// invalid score rejects the whole batch with ErrInvalidArgument, and a batch
// that needs more free slots than the index has left rejects it with
// ErrScoreCapacity; on rejection no record changes. Valid submissions that do
// not improve their record are counted in NotImproved and change nothing.
func (l *LeaderboardWindow) SubmitBatch(submissions []Submission) (BatchResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(submissions) == 0 {
		return BatchResult{}, ErrInvalidArgument
	}
	if len(submissions) > l.cfg.MaxBatch {
		return BatchResult{}, ErrBatchBudget
	}

	seen := make(map[string]struct{}, len(submissions))
	neededSlots := 0
	for _, submission := range submissions {
		if !validSubmission(submission, l.cfg.MaxScore) {
			return BatchResult{}, ErrInvalidArgument
		}
		if _, duplicated := seen[submission.PlayerID]; duplicated {
			return BatchResult{}, ErrInvalidArgument
		}
		seen[submission.PlayerID] = struct{}{}
		if _, exists := l.scores[submission.PlayerID]; !exists {
			neededSlots++
		}
	}
	if len(l.scores)+neededSlots > l.cfg.MaxPlayers {
		return BatchResult{}, ErrScoreCapacity
	}

	l.stats.Submissions += len(submissions)
	result := BatchResult{}
	accepted := 0

	for _, submission := range submissions {
		existing := l.scores[submission.PlayerID]
		if existing != nil && existing.season == l.season && submission.Score <= existing.score {
			result.NotImproved++
			l.stats.Rejected++
			continue
		}

		l.seq++
		if existing == nil {
			record := &scoreState{
				playerID:     submission.PlayerID,
				score:        submission.Score,
				season:       l.season,
				sequence:     l.seq,
				rankPosition: -1,
			}
			l.scores[submission.PlayerID] = record
			l.stats.Players++
			l.stats.Active++
			l.noteTopScoreLocked(record.score)
		} else {
			if existing.season != l.season {
				l.stats.Expired--
				l.stats.Active++
			}
			existing.score = submission.Score
			existing.season = l.season
			existing.sequence = l.seq
			existing.rankPosition = -1
			l.noteTopScoreLocked(existing.score)
		}

		result.Accepted++
		accepted++
		l.stats.Accepted++
	}

	if accepted > 0 {
		l.orderDirty = true
		l.windowFresh = false
	}
	return result, nil
}

// PlayerScore reports one record, expired records included, without exposing
// the private state behind it.
func (l *LeaderboardWindow) PlayerScore(playerID string) (ScoreRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	record, ok := l.scores[playerID]
	if !ok {
		return ScoreRecord{}, false
	}
	return l.recordViewLocked(record), true
}

// Players reports every active record in rank order.
func (l *LeaderboardWindow) Players() []ScoreRecord {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.ensureActiveOrderLocked()
	records := make([]ScoreRecord, 0, len(l.activeOrder))
	for _, record := range l.activeOrder {
		records = append(records, l.recordViewLocked(record))
	}
	return records
}

// PlayerCount reports how many records the index holds, expired records
// included.
func (l *LeaderboardWindow) PlayerCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.scores)
}

// ActiveCount reports how many records belong to the current season.
func (l *LeaderboardWindow) ActiveCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Active
}

// ExpiredCount reports how many records belong to an earlier season and have
// not been reclaimed yet.
func (l *LeaderboardWindow) ExpiredCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Expired
}

// RankOf reports the one based rank of one active player. Records from an
// earlier season are rejected with ErrSeasonStale and unknown or withdrawn
// players with ErrPlayerNotFound.
func (l *LeaderboardWindow) RankOf(playerID string) (RankReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	record, ok := l.scores[playerID]
	if !ok {
		return RankReport{}, ErrPlayerNotFound
	}
	if record.season != l.season {
		return RankReport{}, ErrSeasonStale
	}

	l.ensureActiveOrderLocked()
	return RankReport{
		PlayerID: record.playerID,
		Rank:     record.rankPosition + 1,
		Score:    record.score,
		Season:   record.season,
	}, nil
}

// Top reports the leading entries straight from the score index without
// touching the materialised window. A limit below one is rejected with
// ErrInvalidArgument and a limit above the configured maximum window size with
// ErrWindowBudget.
func (l *LeaderboardWindow) Top(limit int) ([]WindowEntry, error) {
	if limit < 1 {
		return nil, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if limit > l.cfg.MaxWindowSize {
		return nil, ErrWindowBudget
	}

	entries := l.topWindowEntriesLocked(limit)
	return entries, nil
}

// RemoveScore withdraws one record, active or expired, and frees its slot
// immediately. Unknown players are rejected and a successful removal
// invalidates the window.
func (l *LeaderboardWindow) RemoveScore(playerID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	record, ok := l.scores[playerID]
	if !ok {
		return ErrPlayerNotFound
	}

	wasActive := record.season == l.season
	topScoreNeedsRecompute := wasActive && record.score == l.stats.TopScore
	delete(l.scores, playerID)

	l.stats.Removals++
	l.stats.Players--
	if wasActive {
		l.stats.Active--
		if topScoreNeedsRecompute {
			l.stats.TopScore = l.scanTopScoreLocked()
		}
	} else {
		l.stats.Expired--
	}

	l.orderDirty = true
	l.windowFresh = false
	return nil
}

// RotateSeason advances the season and returns the new value. Every record of
// an earlier season becomes expired, so it leaves the rank order and the
// visible window but keeps occupying a slot until reclaimed.
func (l *LeaderboardWindow) RotateSeason() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.season++
	l.stats.Season = l.season
	l.stats.Active = 0
	l.stats.Expired = len(l.scores)
	l.stats.TopScore = 0
	l.activeOrder = l.activeOrder[:0]
	l.orderDirty = true
	l.windowFresh = false
	return l.season
}

// Season returns the current season.
func (l *LeaderboardWindow) Season() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.season
}

// Compact reclaims expired records that lie more than SeasonRetention seasons
// behind the current season and reports how many were reclaimed together with
// how many expired records are still retained. Reclaiming never changes any
// active record.
func (l *LeaderboardWindow) Compact() (CompactionStatus, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	reclaimed := 0
	for playerID, record := range l.scores {
		if l.reclaimableLocked(record) {
			delete(l.scores, playerID)
			reclaimed++
		}
	}

	active := 0
	expired := 0
	topScore := int64(0)
	for _, record := range l.scores {
		if record.season == l.season {
			active++
			if record.score > topScore {
				topScore = record.score
			}
		} else {
			expired++
		}
	}

	l.stats.Players = len(l.scores)
	l.stats.Active = active
	l.stats.Expired = expired
	l.stats.TopScore = topScore
	l.stats.Compactions++
	l.stats.Reclaimed += reclaimed
	l.lastCompaction = CompactionStatus{
		Applied: reclaimed,
		Pending: expired,
		Season:  l.season,
	}
	l.orderDirty = true
	l.windowFresh = false

	return l.lastCompaction, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (l *LeaderboardWindow) Compaction() CompactionStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastCompaction
}

// Stats reports the counters of the leaderboard.
func (l *LeaderboardWindow) Stats() LeaderboardStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

func validSubmission(submission Submission, maxScore int64) bool {
	return submission.PlayerID != "" &&
		submission.Score > 0 &&
		submission.Score <= maxScore
}

func (l *LeaderboardWindow) recordViewLocked(record *scoreState) ScoreRecord {
	state := ScoreExpired
	if record.season == l.season {
		state = ScoreActive
	}
	return ScoreRecord{
		PlayerID: record.playerID,
		Score:    record.score,
		Season:   record.season,
		State:    state,
		Sequence: record.sequence,
	}
}

func (l *LeaderboardWindow) noteTopScoreLocked(score int64) {
	if score > l.stats.TopScore {
		l.stats.TopScore = score
	}
}

func (l *LeaderboardWindow) scanTopScoreLocked() int64 {
	topScore := int64(0)
	for _, record := range l.scores {
		if record.season == l.season && record.score > topScore {
			topScore = record.score
		}
	}
	return topScore
}

func (l *LeaderboardWindow) reclaimableLocked(record *scoreState) bool {
	return record.season < l.season && l.season-record.season > l.cfg.SeasonRetention
}

func (l *LeaderboardWindow) ensureActiveOrderLocked() {
	if !l.orderDirty {
		return
	}

	order := l.activeOrder[:0]
	for _, record := range l.scores {
		if record.season == l.season {
			order = append(order, record)
		}
	}
	slices.SortFunc(order, compareScoreRank)
	for position, record := range order {
		record.rankPosition = position
	}

	l.activeOrder = order
	l.orderDirty = false
}

const topHeapScanLimit = 64

func (l *LeaderboardWindow) topWindowEntriesLocked(limit int) []WindowEntry {
	if limit <= 0 {
		return []WindowEntry{}
	}
	if !l.orderDirty {
		return entriesFromActiveOrder(l.activeOrder, limit)
	}
	if limit <= topHeapScanLimit {
		return l.topEntriesByHeapLocked(limit)
	}
	l.ensureActiveOrderLocked()
	return entriesFromActiveOrder(l.activeOrder, limit)
}

func entriesFromActiveOrder(order []*scoreState, limit int) []WindowEntry {
	if len(order) == 0 {
		return []WindowEntry{}
	}
	if limit > len(order) {
		limit = len(order)
	}
	entries := make([]WindowEntry, limit)
	for position := 0; position < limit; position++ {
		record := order[position]
		entries[position] = WindowEntry{
			PlayerID: record.playerID,
			Rank:     position + 1,
			Score:    record.score,
		}
	}
	return entries
}

func (l *LeaderboardWindow) topEntriesByHeapLocked(limit int) []WindowEntry {
	candidates := make(rankCandidateHeap, 0, limit)
	for _, record := range l.scores {
		if record.season != l.season {
			continue
		}
		if len(candidates) < limit {
			heap.Push(&candidates, record)
			continue
		}
		if compareScoreRank(record, candidates[0]) < 0 {
			candidates[0] = record
			heap.Fix(&candidates, 0)
		}
	}
	if len(candidates) == 0 {
		return []WindowEntry{}
	}

	entries := make([]WindowEntry, len(candidates))
	for position := len(entries) - 1; position >= 0; position-- {
		record := heap.Pop(&candidates).(*scoreState)
		entries[position] = WindowEntry{
			PlayerID: record.playerID,
			Rank:     position + 1,
			Score:    record.score,
		}
	}
	return entries
}

type rankCandidateHeap []*scoreState

func (h rankCandidateHeap) Len() int { return len(h) }

func (h rankCandidateHeap) Less(left int, right int) bool {
	return compareScoreRank(h[left], h[right]) > 0
}

func (h rankCandidateHeap) Swap(left int, right int) {
	h[left], h[right] = h[right], h[left]
}

func (h *rankCandidateHeap) Push(value any) {
	*h = append(*h, value.(*scoreState))
}

func (h *rankCandidateHeap) Pop() any {
	old := *h
	last := len(old) - 1
	value := old[last]
	*h = old[:last]
	return value
}

func compareScoreRank(left *scoreState, right *scoreState) int {
	if left.score != right.score {
		if left.score > right.score {
			return -1
		}
		return 1
	}
	if left.sequence < right.sequence {
		return -1
	}
	if left.sequence > right.sequence {
		return 1
	}
	return 0
}

func cloneWindowEntries(entries []WindowEntry) []WindowEntry {
	if len(entries) == 0 {
		return nil
	}
	cloned := make([]WindowEntry, len(entries))
	copy(cloned, entries)
	return cloned
}

// validLeaderboardConfig reports whether the bounds are usable.
func validLeaderboardConfig(cfg LeaderboardConfig) bool {
	return cfg.MaxPlayers > 0 &&
		cfg.MaxWindowSize > 0 &&
		cfg.WindowSize > 0 &&
		cfg.WindowSize <= cfg.MaxWindowSize &&
		cfg.MaxScore > 0 &&
		cfg.MaxBatch > 0
}
