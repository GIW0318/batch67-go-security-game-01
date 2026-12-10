package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

// Errors reported by the leaderboard reward index.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBandExists      = errors.New("reward band already defined")
	ErrBandMissing     = errors.New("reward band not found")
	ErrBandOverlap     = errors.New("reward band overlaps another band")
	ErrBandLimit       = errors.New("reward band budget reached")
	ErrBandQuota       = errors.New("reward band quota exhausted")
	ErrRankExists      = errors.New("rank already occupied")
	ErrRankMissing     = errors.New("rank not found")
	ErrRankLimit       = errors.New("rank budget reached")
	ErrPlayerRanked    = errors.New("player already holds a rank")
	ErrAwardLimit      = errors.New("award budget reached")
	ErrAlreadyAwarded  = errors.New("rank reward already paid")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Config bounds one leaderboard reward index.
type Config struct {
	MaxBands      int
	MaxRank       int
	MaxRanks      int
	MaxAwards     int
	SettleBudget  int
	CompactBudget int
}

// RewardBand is one registered rank band of one season.
type RewardBand struct {
	BandID   string
	Season   uint64
	FromRank int
	ToRank   int
	Amount   int64
	Quota    int
	Sequence uint64
}

// RankEntry is the externally visible state of one occupied rank.
type RankEntry struct {
	Season   uint64
	Rank     int
	PlayerID string
	Awarded  bool
	Sequence uint64
}

// AwardRecord is one immutable rank reward in the ledger.
type AwardRecord struct {
	Season   uint64
	Rank     int
	PlayerID string
	BandID   string
	Amount   int64
	Sequence uint64
}

// AwardReceipt is the outcome of one accepted award.
type AwardReceipt struct {
	Season   uint64
	Rank     int
	PlayerID string
	BandID   string
	Amount   int64
	Sequence uint64
}

// SettlementReport is the outcome of one bounded settlement pass over a band.
type SettlementReport struct {
	Season     uint64
	BandID     string
	Examined   int
	Paid       int
	Amount     int64
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// CompactionReport is the outcome of one compaction pass.
type CompactionReport struct {
	Removed    int
	Remaining  int
	Generation uint64
}

// LeaderboardStats counts the activity of one leaderboard reward index.
type LeaderboardStats struct {
	Bands      int
	Ranks      int
	Pending    int
	Awards     int64
	Paid       int64
	Rejected   int64
	Reclaimed  int64
	Generation uint64
	Season     uint64
	Sequence   uint64
}

type bandState struct {
	def       RewardBand
	paid      int
	paidTotal int64
}

type rankKey struct {
	season uint64
	rank   int
}

type rankState struct {
	entry   RankEntry
	awarded bool
}

type awardState struct {
	record AwardRecord
}

type rankSetNode struct {
	rank     int
	priority uint64
	left     *rankSetNode
	right    *rankSetNode
	size     int
}

func rankSetSize(node *rankSetNode) int {
	if node == nil {
		return 0
	}
	return node.size
}

func rankSetPriority(season uint64, rank int) uint64 {
	z := uint64(rank) + season*0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func rotateRankSetRight(root *rankSetNode) *rankSetNode {
	next := root.left
	root.left = next.right
	next.right = root
	root.size = rankSetSize(root.left) + rankSetSize(root.right) + 1
	next.size = rankSetSize(next.left) + rankSetSize(next.right) + 1
	return next
}

func rotateRankSetLeft(root *rankSetNode) *rankSetNode {
	next := root.right
	root.right = next.left
	next.left = root
	root.size = rankSetSize(root.left) + rankSetSize(root.right) + 1
	next.size = rankSetSize(next.left) + rankSetSize(next.right) + 1
	return next
}

func insertRankSetNode(root *rankSetNode, rank int, priority uint64) *rankSetNode {
	if root == nil {
		return &rankSetNode{rank: rank, priority: priority, size: 1}
	}
	if rank == root.rank {
		return root
	}
	if rank < root.rank {
		root.left = insertRankSetNode(root.left, rank, priority)
		if root.left.priority > root.priority {
			root = rotateRankSetRight(root)
		}
	} else {
		root.right = insertRankSetNode(root.right, rank, priority)
		if root.right.priority > root.priority {
			root = rotateRankSetLeft(root)
		}
	}
	root.size = rankSetSize(root.left) + rankSetSize(root.right) + 1
	return root
}

func deleteRankSetNode(root *rankSetNode, rank int) *rankSetNode {
	if root == nil {
		return nil
	}
	if rank < root.rank {
		root.left = deleteRankSetNode(root.left, rank)
	} else if rank > root.rank {
		root.right = deleteRankSetNode(root.right, rank)
	} else {
		if root.left == nil {
			return root.right
		}
		if root.right == nil {
			return root.left
		}
		if root.left.priority > root.right.priority {
			root = rotateRankSetRight(root)
			root.right = deleteRankSetNode(root.right, rank)
		} else {
			root = rotateRankSetLeft(root)
			root.left = deleteRankSetNode(root.left, rank)
		}
	}
	root.size = rankSetSize(root.left) + rankSetSize(root.right) + 1
	return root
}

func collectRankSetRange(root *rankSetNode, from, to, limit int, out []int) []int {
	if root == nil || limit <= 0 || len(out) >= limit {
		return out
	}
	if from < root.rank {
		out = collectRankSetRange(root.left, from, to, limit, out)
	}
	if root.rank >= from && root.rank <= to && len(out) < limit {
		out = append(out, root.rank)
	}
	if root.rank < to && len(out) < limit {
		out = collectRankSetRange(root.right, from, to, limit, out)
	}
	return out
}

func countRankSetLessEqual(root *rankSetNode, bound int) int {
	if root == nil {
		return 0
	}
	if root.rank <= bound {
		return rankSetSize(root.left) + 1 + countRankSetLessEqual(root.right, bound)
	}
	return countRankSetLessEqual(root.left, bound)
}

func countRankSetRange(root *rankSetNode, from, to int) int {
	if from > to {
		return 0
	}
	return countRankSetLessEqual(root, to) - countRankSetLessEqual(root, from-1)
}

func insertSortedInt(values []int, value int) []int {
	pos := sort.SearchInts(values, value)
	values = append(values, 0)
	copy(values[pos+1:], values[pos:])
	values[pos] = value
	return values
}

// LeaderboardRewardTiers couples the reward band catalogue with the rank index.
type LeaderboardRewardTiers struct {
	cfg Config

	mu         sync.Mutex
	generation uint64
	season     uint64
	sequence   uint64

	bands         map[string]*bandState
	bandOrder     []string
	bandsBySeason map[uint64][]string
	bandIntervals map[uint64][]string

	ranks        map[rankKey]*rankState
	rankOrder    map[uint64][]int
	rankSeasons  []uint64
	playerRank   map[uint64]map[string]int
	pendingRanks map[uint64]*rankSetNode

	awards       map[rankKey]*awardState
	awardOrder   []rankKey
	playerAward  map[uint64]map[string]*awardState
	playerLatest map[string]*awardState

	staleRanks  int
	lastCompact CompactionReport
	stats       LeaderboardStats
}

// NewLeaderboardRewardTiers builds an empty index with the given bounds.
func NewLeaderboardRewardTiers(cfg Config) *LeaderboardRewardTiers {
	return &LeaderboardRewardTiers{
		cfg:           cfg,
		generation:    1,
		season:        1,
		bands:         make(map[string]*bandState),
		bandsBySeason: make(map[uint64][]string),
		bandIntervals: make(map[uint64][]string),
		ranks:         make(map[rankKey]*rankState),
		rankOrder:     make(map[uint64][]int),
		rankSeasons:   []uint64{1},
		playerRank:    make(map[uint64]map[string]int),
		pendingRanks:  make(map[uint64]*rankSetNode),
		awards:        make(map[rankKey]*awardState),
		playerAward:   make(map[uint64]map[string]*awardState),
		playerLatest:  make(map[string]*awardState),
		stats:         LeaderboardStats{Generation: 1, Season: 1},
	}
}

func (l *LeaderboardRewardTiers) rejectLocked() {
	l.stats.Rejected++
}

func (l *LeaderboardRewardTiers) syncStatsLocked() {
	l.stats.Generation = l.generation
	l.stats.Season = l.season
	l.stats.Sequence = l.sequence
	l.stats.Bands = len(l.bands)
	l.stats.Ranks = len(l.ranks)
	l.stats.Awards = int64(len(l.awards))
	l.stats.Pending = rankSetSize(l.pendingRanks[l.season])
}

// Config returns the bounds the index was built with.
func (l *LeaderboardRewardTiers) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds and advances the generation while keeping state.
func (l *LeaderboardRewardTiers) Configure(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validLeaderboardConfig(cfg) {
		l.rejectLocked()
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Generation reports the current configuration generation.
func (l *LeaderboardRewardTiers) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Season reports the current leaderboard season.
func (l *LeaderboardRewardTiers) Season() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.season
}

// AdvanceSeason moves the index to the next season.
func (l *LeaderboardRewardTiers) AdvanceSeason() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()

	oldSeason := l.season
	l.staleRanks += len(l.rankOrder[oldSeason])
	l.season++
	if len(l.rankSeasons) == 0 || l.rankSeasons[len(l.rankSeasons)-1] < l.season {
		l.rankSeasons = append(l.rankSeasons, l.season)
	}
	l.stats.Season = l.season
	l.stats.Pending = 0
	return l.season
}

// Sequence reports the latest accepted event sequence.
func (l *LeaderboardRewardTiers) Sequence() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sequence
}

func (l *LeaderboardRewardTiers) bandAtLocked(season uint64, rank int) *bandState {
	ids := l.bandIntervals[season]
	pos := sort.Search(len(ids), func(i int) bool {
		return l.bands[ids[i]].def.FromRank >= rank
	})
	if pos > 0 {
		band := l.bands[ids[pos-1]]
		if rank >= band.def.FromRank && rank <= band.def.ToRank {
			return band
		}
	}
	if pos < len(ids) {
		band := l.bands[ids[pos]]
		if rank >= band.def.FromRank && rank <= band.def.ToRank {
			return band
		}
	}
	return nil
}

// DefineBand registers one inclusive rank band of the current season.
func (l *LeaderboardRewardTiers) DefineBand(band RewardBand) (RewardBand, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if band.BandID == "" || band.FromRank < 1 || band.ToRank < band.FromRank ||
		band.ToRank > l.cfg.MaxRank || band.Amount <= 0 || band.Quota <= 0 {
		l.rejectLocked()
		return RewardBand{}, ErrInvalidArgument
	}
	if _, exists := l.bands[band.BandID]; exists {
		l.rejectLocked()
		return RewardBand{}, ErrBandExists
	}
	if len(l.bands) >= l.cfg.MaxBands {
		l.rejectLocked()
		return RewardBand{}, ErrBandLimit
	}

	ids := l.bandIntervals[l.season]
	pos := sort.Search(len(ids), func(i int) bool {
		return l.bands[ids[i]].def.FromRank >= band.FromRank
	})
	if pos > 0 {
		previous := l.bands[ids[pos-1]]
		if band.FromRank <= previous.def.ToRank {
			l.rejectLocked()
			return RewardBand{}, ErrBandOverlap
		}
	}
	if pos < len(ids) {
		next := l.bands[ids[pos]]
		if band.ToRank >= next.def.FromRank {
			l.rejectLocked()
			return RewardBand{}, ErrBandOverlap
		}
	}

	l.sequence++
	stored := RewardBand{
		BandID:   band.BandID,
		Season:   l.season,
		FromRank: band.FromRank,
		ToRank:   band.ToRank,
		Amount:   band.Amount,
		Quota:    band.Quota,
		Sequence: l.sequence,
	}
	l.bands[stored.BandID] = &bandState{def: stored}
	l.bandOrder = append(l.bandOrder, stored.BandID)
	l.bandsBySeason[l.season] = append(l.bandsBySeason[l.season], stored.BandID)

	ids = append(ids, stored.BandID)
	copy(ids[pos+1:], ids[pos:])
	ids[pos] = stored.BandID
	l.bandIntervals[l.season] = ids

	l.stats.Bands = len(l.bands)
	return stored, nil
}

// Band reports one band by identifier.
func (l *LeaderboardRewardTiers) Band(bandID string) (RewardBand, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	band, ok := l.bands[bandID]
	if !ok {
		return RewardBand{}, false
	}
	return band.def, true
}

// Bands reports every band in registration order.
func (l *LeaderboardRewardTiers) Bands() []RewardBand {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]RewardBand, 0, len(l.bandOrder))
	for _, bandID := range l.bandOrder {
		out = append(out, l.bands[bandID].def)
	}
	return out
}

// BandsInSeason reports the bands of one season in registration order.
func (l *LeaderboardRewardTiers) BandsInSeason(season uint64) []RewardBand {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := l.bandsBySeason[season]
	out := make([]RewardBand, 0, len(ids))
	for _, bandID := range ids {
		out = append(out, l.bands[bandID].def)
	}
	return out
}

// BandForRank reports the current season band that covers one rank.
func (l *LeaderboardRewardTiers) BandForRank(rank int) (RewardBand, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	band := l.bandAtLocked(l.season, rank)
	if band == nil {
		return RewardBand{}, false
	}
	return band.def, true
}

// RegisterRank occupies one rank of the current season for one player.
func (l *LeaderboardRewardTiers) RegisterRank(rank int, playerID string) (RankEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if rank < 1 || rank > l.cfg.MaxRank || playerID == "" {
		l.rejectLocked()
		return RankEntry{}, ErrInvalidArgument
	}
	key := rankKey{season: l.season, rank: rank}
	if _, exists := l.ranks[key]; exists {
		l.rejectLocked()
		return RankEntry{}, ErrRankExists
	}
	if players := l.playerRank[l.season]; players != nil {
		if _, exists := players[playerID]; exists {
			l.rejectLocked()
			return RankEntry{}, ErrPlayerRanked
		}
	}
	if len(l.ranks) >= l.cfg.MaxRanks {
		l.rejectLocked()
		return RankEntry{}, ErrRankLimit
	}

	l.sequence++
	entry := RankEntry{
		Season:   l.season,
		Rank:     rank,
		PlayerID: playerID,
		Awarded:  false,
		Sequence: l.sequence,
	}
	l.ranks[key] = &rankState{entry: entry}
	l.rankOrder[l.season] = insertSortedInt(l.rankOrder[l.season], rank)
	if l.playerRank[l.season] == nil {
		l.playerRank[l.season] = make(map[string]int)
	}
	l.playerRank[l.season][playerID] = rank
	l.pendingRanks[l.season] = insertRankSetNode(
		l.pendingRanks[l.season], rank, rankSetPriority(l.season, rank),
	)
	l.stats.Ranks = len(l.ranks)
	return entry, nil
}

func (l *LeaderboardRewardTiers) ranksInSeasonLocked(season uint64) []RankEntry {
	orders := l.rankOrder[season]
	out := make([]RankEntry, 0, len(orders))
	for _, rank := range orders {
		state := l.ranks[rankKey{season: season, rank: rank}]
		if state != nil {
			out = append(out, state.entry)
		}
	}
	return out
}

// Rank reports one occupied rank of the current season.
func (l *LeaderboardRewardTiers) Rank(rank int) (RankEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.ranks[rankKey{season: l.season, rank: rank}]
	if !ok {
		return RankEntry{}, false
	}
	return state.entry, true
}

// RankInSeason reports one occupied rank of one season.
func (l *LeaderboardRewardTiers) RankInSeason(season uint64, rank int) (RankEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.ranks[rankKey{season: season, rank: rank}]
	if !ok {
		return RankEntry{}, false
	}
	return state.entry, true
}

// RankOf reports the current season rank of one player.
func (l *LeaderboardRewardTiers) RankOf(playerID string) (RankEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rank, ok := l.playerRank[l.season][playerID]
	if !ok {
		return RankEntry{}, false
	}
	state := l.ranks[rankKey{season: l.season, rank: rank}]
	if state == nil {
		return RankEntry{}, false
	}
	return state.entry, true
}

// Ranks reports every occupied rank of the current season in ascending order.
func (l *LeaderboardRewardTiers) Ranks() []RankEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ranksInSeasonLocked(l.season)
}

// RanksInSeason reports every occupied rank of one season in ascending order.
func (l *LeaderboardRewardTiers) RanksInSeason(season uint64) []RankEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ranksInSeasonLocked(season)
}

// TotalRanks reports how many rank entries the index holds across seasons.
func (l *LeaderboardRewardTiers) TotalRanks() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.ranks)
}

func receiptFromRecord(record AwardRecord) AwardReceipt {
	return AwardReceipt{
		Season:   record.Season,
		Rank:     record.Rank,
		PlayerID: record.PlayerID,
		BandID:   record.BandID,
		Amount:   record.Amount,
		Sequence: record.Sequence,
	}
}

func (l *LeaderboardRewardTiers) commitAwardLocked(key rankKey, rankState *rankState, band *bandState) (AwardRecord, error) {
	if rankState.awarded || l.awards[key] != nil {
		return AwardRecord{}, ErrAlreadyAwarded
	}
	if band.paid >= band.def.Quota {
		return AwardRecord{}, ErrBandQuota
	}
	if len(l.awards) >= l.cfg.MaxAwards {
		return AwardRecord{}, ErrAwardLimit
	}
	if band.paidTotal > math.MaxInt64-band.def.Amount || l.stats.Paid > math.MaxInt64-band.def.Amount {
		return AwardRecord{}, ErrInvalidArgument
	}

	l.sequence++
	record := AwardRecord{
		Season:   key.season,
		Rank:     key.rank,
		PlayerID: rankState.entry.PlayerID,
		BandID:   band.def.BandID,
		Amount:   band.def.Amount,
		Sequence: l.sequence,
	}
	rankState.entry.Awarded = true
	rankState.awarded = true
	award := &awardState{record: record}
	l.awards[key] = award
	l.awardOrder = append(l.awardOrder, key)
	if l.playerAward[key.season] == nil {
		l.playerAward[key.season] = make(map[string]*awardState)
	}
	l.playerAward[key.season][record.PlayerID] = award
	l.playerLatest[record.PlayerID] = award

	band.paid++
	band.paidTotal += record.Amount
	l.stats.Awards++
	l.stats.Paid += record.Amount
	l.stats.Sequence = l.sequence
	l.pendingRanks[key.season] = deleteRankSetNode(l.pendingRanks[key.season], key.rank)
	return record, nil
}

func (l *LeaderboardRewardTiers) awardKeyLocked(key rankKey) (AwardRecord, error) {
	rankState := l.ranks[key]
	if rankState == nil {
		return AwardRecord{}, ErrRankMissing
	}
	if rankState.awarded || l.awards[key] != nil {
		return AwardRecord{}, ErrAlreadyAwarded
	}
	band := l.bandAtLocked(key.season, key.rank)
	if band == nil {
		return AwardRecord{}, ErrBandMissing
	}
	if band.paid >= band.def.Quota {
		return AwardRecord{}, ErrBandQuota
	}
	if len(l.awards) >= l.cfg.MaxAwards {
		return AwardRecord{}, ErrAwardLimit
	}
	return l.commitAwardLocked(key, rankState, band)
}

// Award pays the reward of one current season rank exactly once.
func (l *LeaderboardRewardTiers) Award(rank int) (AwardReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if rank < 1 {
		l.rejectLocked()
		return AwardReceipt{}, ErrInvalidArgument
	}
	record, err := l.awardKeyLocked(rankKey{season: l.season, rank: rank})
	if err != nil {
		l.rejectLocked()
		return AwardReceipt{}, err
	}
	return receiptFromRecord(record), nil
}

// AwardForPlayer pays the reward of the current season rank held by one player.
func (l *LeaderboardRewardTiers) AwardForPlayer(playerID string) (AwardReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if playerID == "" {
		l.rejectLocked()
		return AwardReceipt{}, ErrInvalidArgument
	}
	rank, ok := l.playerRank[l.season][playerID]
	if !ok {
		l.rejectLocked()
		return AwardReceipt{}, ErrRankMissing
	}
	record, err := l.awardKeyLocked(rankKey{season: l.season, rank: rank})
	if err != nil {
		l.rejectLocked()
		return AwardReceipt{}, err
	}
	return receiptFromRecord(record), nil
}

// LookupAward reports the award record of one current season rank.
func (l *LeaderboardRewardTiers) LookupAward(rank int) (AwardRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	award, ok := l.awards[rankKey{season: l.season, rank: rank}]
	if !ok {
		return AwardRecord{}, false
	}
	return award.record, true
}

// LookupAwardInSeason reports the award record of one rank of one season.
func (l *LeaderboardRewardTiers) LookupAwardInSeason(season uint64, rank int) (AwardRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	award, ok := l.awards[rankKey{season: season, rank: rank}]
	if !ok {
		return AwardRecord{}, false
	}
	return award.record, true
}

// PlayerAward reports the latest award record of one player across seasons.
func (l *LeaderboardRewardTiers) PlayerAward(playerID string) (AwardRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	award, ok := l.playerLatest[playerID]
	if !ok {
		return AwardRecord{}, false
	}
	return award.record, true
}

// BandAwardCount reports how many awards one band has paid.
func (l *LeaderboardRewardTiers) BandAwardCount(bandID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	band, ok := l.bands[bandID]
	if !ok {
		return 0
	}
	return band.paid
}

// BandPaid reports the total amount one band has paid.
func (l *LeaderboardRewardTiers) BandPaid(bandID string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	band, ok := l.bands[bandID]
	if !ok {
		return 0
	}
	return band.paidTotal
}

// BandRemaining reports how many awards one band may still pay.
func (l *LeaderboardRewardTiers) BandRemaining(bandID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	band, ok := l.bands[bandID]
	if !ok {
		return 0
	}
	return band.def.Quota - band.paid
}

// PendingAwards reports how many current season ranks are occupied but unpaid.
func (l *LeaderboardRewardTiers) PendingAwards() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return rankSetSize(l.pendingRanks[l.season])
}

// SettleBand pays eligible ranks of one band in ascending rank order.
func (l *LeaderboardRewardTiers) SettleBand(bandID string) (SettlementReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	band, ok := l.bands[bandID]
	if !ok {
		l.rejectLocked()
		return SettlementReport{Generation: l.generation}, ErrBandMissing
	}
	if !validLeaderboardConfig(l.cfg) || l.cfg.SettleBudget <= 0 {
		l.rejectLocked()
		return SettlementReport{Generation: l.generation}, ErrInvalidArgument
	}

	def := band.def
	report := SettlementReport{
		Season:     def.Season,
		BandID:     bandID,
		BudgetLeft: l.cfg.SettleBudget,
		Generation: l.generation,
	}
	pendingRoot := l.pendingRanks[def.Season]
	eligible := countRankSetRange(pendingRoot, def.FromRank, def.ToRank)
	if band.paid >= def.Quota && eligible > 0 {
		l.rejectLocked()
		return report, ErrBandQuota
	}

	candidates := collectRankSetRange(
		pendingRoot, def.FromRank, def.ToRank, l.cfg.SettleBudget, nil,
	)
	for _, rank := range candidates {
		if band.paid >= def.Quota || len(l.awards) >= l.cfg.MaxAwards {
			break
		}
		key := rankKey{season: def.Season, rank: rank}
		rankState := l.ranks[key]
		if rankState == nil || rankState.awarded {
			continue
		}
		report.Examined++
		record, err := l.commitAwardLocked(key, rankState, band)
		if err != nil {
			l.rejectLocked()
			return report, err
		}
		report.Paid++
		report.Amount += record.Amount
	}

	report.BudgetLeft = l.cfg.SettleBudget - report.Examined
	report.Remaining = countRankSetRange(l.pendingRanks[def.Season], def.FromRank, def.ToRank)
	return report, nil
}

func (l *LeaderboardRewardTiers) oldestCompactSeasonLocked() uint64 {
	for _, season := range l.rankSeasons {
		if season >= l.season {
			return 0
		}
		if len(l.rankOrder[season]) > 0 {
			return season
		}
	}
	return 0
}

// Compact removes rank entries of closed seasons within the configured budget.
func (l *LeaderboardRewardTiers) Compact() (CompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validLeaderboardConfig(l.cfg) || l.cfg.CompactBudget <= 0 {
		l.rejectLocked()
		return CompactionReport{Generation: l.generation}, ErrInvalidArgument
	}

	passRemoved := 0
	for removed := 0; removed < l.cfg.CompactBudget; removed++ {
		season := l.oldestCompactSeasonLocked()
		if season == 0 {
			break
		}
		orders := l.rankOrder[season]
		rank := orders[0]
		key := rankKey{season: season, rank: rank}
		rankState := l.ranks[key]
		if rankState == nil {
			l.rankOrder[season] = orders[1:]
			continue
		}

		delete(l.ranks, key)
		if players := l.playerRank[season]; players != nil {
			delete(players, rankState.entry.PlayerID)
		}
		if !rankState.awarded {
			l.pendingRanks[season] = deleteRankSetNode(l.pendingRanks[season], rank)
		}

		orders = orders[1:]
		if len(orders) == 0 {
			delete(l.rankOrder, season)
		} else {
			l.rankOrder[season] = orders
		}

		l.stats.Reclaimed++
		l.staleRanks--
		passRemoved++
	}

	l.stats.Ranks = len(l.ranks)
	report := CompactionReport{
		Removed:    passRemoved,
		Remaining:  l.staleRanks,
		Generation: l.generation,
	}
	l.lastCompact = report
	return report, nil
}

// LastCompact reports the outcome of the latest compaction pass.
func (l *LeaderboardRewardTiers) LastCompact() CompactionReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastCompact
}

// Stats reports the counters of the reward bands and rank index.
func (l *LeaderboardRewardTiers) Stats() LeaderboardStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncStatsLocked()
	return l.stats
}

type bandSnapshot struct {
	Def       RewardBand
	Paid      int
	PaidTotal int64
}

type rankSnapshot struct {
	Season   uint64
	Rank     int
	PlayerID string
	Awarded  bool
	Sequence uint64
}

type awardSnapshot struct {
	Season   uint64
	Rank     int
	PlayerID string
	BandID   string
	Amount   int64
	Sequence uint64
}

type leaderboardSnapshotPayload struct {
	Version     int
	Config      Config
	Generation  uint64
	Season      uint64
	Sequence    uint64
	Bands       []bandSnapshot
	Ranks       []rankSnapshot
	Awards      []awardSnapshot
	LastCompact CompactionReport
	Stats       LeaderboardStats
}

func (l *LeaderboardRewardTiers) snapshotPayloadLocked() leaderboardSnapshotPayload {
	l.syncStatsLocked()
	payload := leaderboardSnapshotPayload{
		Version:     1,
		Config:      l.cfg,
		Generation:  l.generation,
		Season:      l.season,
		Sequence:    l.sequence,
		LastCompact: l.lastCompact,
		Stats:       l.stats,
	}

	payload.Bands = make([]bandSnapshot, 0, len(l.bandOrder))
	for _, bandID := range l.bandOrder {
		band := l.bands[bandID]
		payload.Bands = append(payload.Bands, bandSnapshot{
			Def:       band.def,
			Paid:      band.paid,
			PaidTotal: band.paidTotal,
		})
	}

	seasons := make([]uint64, 0, len(l.rankOrder))
	for season := range l.rankOrder {
		seasons = append(seasons, season)
	}
	sort.Slice(seasons, func(i, j int) bool { return seasons[i] < seasons[j] })
	payload.Ranks = make([]rankSnapshot, 0, len(l.ranks))
	for _, season := range seasons {
		for _, rank := range l.rankOrder[season] {
			state := l.ranks[rankKey{season: season, rank: rank}]
			if state == nil {
				continue
			}
			payload.Ranks = append(payload.Ranks, rankSnapshot{
				Season:   state.entry.Season,
				Rank:     state.entry.Rank,
				PlayerID: state.entry.PlayerID,
				Awarded:  state.awarded,
				Sequence: state.entry.Sequence,
			})
		}
	}

	payload.Awards = make([]awardSnapshot, 0, len(l.awardOrder))
	for _, key := range l.awardOrder {
		award := l.awards[key]
		if award == nil {
			continue
		}
		payload.Awards = append(payload.Awards, awardSnapshot{
			Season:   award.record.Season,
			Rank:     award.record.Rank,
			PlayerID: award.record.PlayerID,
			BandID:   award.record.BandID,
			Amount:   award.record.Amount,
			Sequence: award.record.Sequence,
		})
	}
	return payload
}

// Snapshot exports bands, rank entries, award records and counters as bytes.
func (l *LeaderboardRewardTiers) Snapshot() ([]byte, error) {
	l.mu.Lock()
	payload := l.snapshotPayloadLocked()
	l.mu.Unlock()
	return marshalLeaderboardSnapshot(payload)
}

func buildLeaderboardSnapshot(payload leaderboardSnapshotPayload) (*LeaderboardRewardTiers, error) {
	if payload.Version != 1 || !validLeaderboardConfig(payload.Config) ||
		payload.Generation == 0 || payload.Season == 0 ||
		payload.Stats.Generation != payload.Generation ||
		payload.Stats.Season != payload.Season ||
		payload.Stats.Sequence != payload.Sequence ||
		payload.Stats.Rejected < 0 || payload.Stats.Reclaimed < 0 ||
		payload.LastCompact.Removed < 0 || payload.LastCompact.Remaining < 0 ||
		payload.LastCompact.Generation > payload.Generation {
		return nil, ErrBadSnapshot
	}

	restored := NewLeaderboardRewardTiers(payload.Config)
	restored.generation = payload.Generation
	restored.season = payload.Season
	restored.sequence = payload.Sequence
	restored.lastCompact = payload.LastCompact
	restored.stats = payload.Stats

	seenSequences := make(map[uint64]struct{})
	checkSequence := func(sequence uint64) bool {
		if sequence == 0 || sequence > payload.Sequence {
			return false
		}
		if _, exists := seenSequences[sequence]; exists {
			return false
		}
		seenSequences[sequence] = struct{}{}
		return true
	}

	for _, item := range payload.Bands {
		def := item.Def
		if def.BandID == "" || def.Season == 0 || def.Season > payload.Season ||
			def.FromRank < 1 || def.ToRank < def.FromRank || def.Amount <= 0 || def.Quota <= 0 ||
			item.Paid < 0 || item.PaidTotal < 0 || item.Paid > def.Quota ||
			!checkSequence(def.Sequence) {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.bands[def.BandID]; exists {
			return nil, ErrBadSnapshot
		}
		restored.bands[def.BandID] = &bandState{def: def, paid: item.Paid, paidTotal: item.PaidTotal}
		restored.bandOrder = append(restored.bandOrder, def.BandID)
		restored.bandsBySeason[def.Season] = append(restored.bandsBySeason[def.Season], def.BandID)
		restored.bandIntervals[def.Season] = append(restored.bandIntervals[def.Season], def.BandID)
	}

	for season, ids := range restored.bandIntervals {
		sort.Slice(ids, func(i, j int) bool {
			return restored.bands[ids[i]].def.FromRank < restored.bands[ids[j]].def.FromRank
		})
		restored.bandIntervals[season] = ids
		var previous *RewardBand
		for _, bandID := range ids {
			def := &restored.bands[bandID].def
			if previous != nil && def.FromRank <= previous.ToRank {
				return nil, ErrBadSnapshot
			}
			previous = def
		}
	}

	rankKeys := make(map[rankKey]struct{})
	awardedRanks := make(map[rankKey]struct{})
	for _, item := range payload.Ranks {
		if item.Season == 0 || item.Season > payload.Season || item.Rank < 1 ||
			item.PlayerID == "" || !checkSequence(item.Sequence) {
			return nil, ErrBadSnapshot
		}
		key := rankKey{season: item.Season, rank: item.Rank}
		if _, exists := rankKeys[key]; exists {
			return nil, ErrBadSnapshot
		}
		rankKeys[key] = struct{}{}
		if restored.playerRank[item.Season] == nil {
			restored.playerRank[item.Season] = make(map[string]int)
		}
		if _, exists := restored.playerRank[item.Season][item.PlayerID]; exists {
			return nil, ErrBadSnapshot
		}
		restored.playerRank[item.Season][item.PlayerID] = item.Rank

		state := &rankState{
			entry: RankEntry{
				Season:   item.Season,
				Rank:     item.Rank,
				PlayerID: item.PlayerID,
				Awarded:  item.Awarded,
				Sequence: item.Sequence,
			},
			awarded: item.Awarded,
		}
		restored.ranks[key] = state
		restored.rankOrder[item.Season] = append(restored.rankOrder[item.Season], item.Rank)
		if item.Awarded {
			awardedRanks[key] = struct{}{}
		} else {
			restored.pendingRanks[item.Season] = insertRankSetNode(
				restored.pendingRanks[item.Season], item.Rank,
				rankSetPriority(item.Season, item.Rank),
			)
		}
	}
	for season := range restored.rankOrder {
		sort.Ints(restored.rankOrder[season])
	}

	awardKeys := make(map[rankKey]struct{})
	bandPaid := make(map[string]int)
	bandPaidTotal := make(map[string]int64)
	var paidTotal int64
	for _, item := range payload.Awards {
		if item.Season == 0 || item.Season > payload.Season || item.Rank < 1 ||
			item.PlayerID == "" || item.BandID == "" || item.Amount <= 0 ||
			!checkSequence(item.Sequence) {
			return nil, ErrBadSnapshot
		}
		key := rankKey{season: item.Season, rank: item.Rank}
		if _, exists := awardKeys[key]; exists {
			return nil, ErrBadSnapshot
		}
		awardKeys[key] = struct{}{}

		band, exists := restored.bands[item.BandID]
		if !exists || band.def.Season != item.Season || item.Amount != band.def.Amount {
			return nil, ErrBadSnapshot
		}
		seasonPlayers := restored.playerAward[item.Season]
		if seasonPlayers == nil {
			seasonPlayers = make(map[string]*awardState)
			restored.playerAward[item.Season] = seasonPlayers
		}
		if _, exists := seasonPlayers[item.PlayerID]; exists {
			return nil, ErrBadSnapshot
		}

		if paidTotal > math.MaxInt64-item.Amount {
			return nil, ErrBadSnapshot
		}
		paidTotal += item.Amount
		bandPaid[item.BandID]++
		bandPaidTotal[item.BandID] += item.Amount

		record := AwardRecord{
			Season:   item.Season,
			Rank:     item.Rank,
			PlayerID: item.PlayerID,
			BandID:   item.BandID,
			Amount:   item.Amount,
			Sequence: item.Sequence,
		}
		award := &awardState{record: record}
		restored.awards[key] = award
		restored.awardOrder = append(restored.awardOrder, key)
		seasonPlayers[item.PlayerID] = award
		if latest, exists := restored.playerLatest[item.PlayerID]; !exists ||
			item.Sequence > latest.record.Sequence {
			restored.playerLatest[item.PlayerID] = award
		}
	}

	for key := range awardedRanks {
		if _, exists := restored.awards[key]; !exists {
			return nil, ErrBadSnapshot
		}
	}
	for key, state := range restored.ranks {
		_, hasAward := restored.awards[key]
		if state.awarded != hasAward {
			return nil, ErrBadSnapshot
		}
	}
	for bandID, band := range restored.bands {
		if band.paid != bandPaid[bandID] || band.paidTotal != bandPaidTotal[bandID] {
			return nil, ErrBadSnapshot
		}
	}

	pendingCurrent := rankSetSize(restored.pendingRanks[payload.Season])
	expectedSequence := uint64(len(payload.Bands)) + uint64(len(payload.Ranks)) +
		uint64(len(payload.Awards)) + uint64(payload.Stats.Reclaimed)
	if payload.Stats.Bands != len(restored.bands) ||
		payload.Stats.Ranks != len(restored.ranks) ||
		payload.Stats.Pending != pendingCurrent ||
		payload.Stats.Awards != int64(len(restored.awards)) ||
		payload.Stats.Paid != paidTotal ||
		payload.Sequence != expectedSequence {
		return nil, ErrBadSnapshot
	}

	seasonSet := make(map[uint64]struct{})
	seasonSet[payload.Season] = struct{}{}
	for season := range restored.rankOrder {
		seasonSet[season] = struct{}{}
	}
	restored.rankSeasons = make([]uint64, 0, len(seasonSet))
	for season := range seasonSet {
		restored.rankSeasons = append(restored.rankSeasons, season)
		if season < payload.Season {
			restored.staleRanks += len(restored.rankOrder[season])
		}
	}
	sort.Slice(restored.rankSeasons, func(i, j int) bool {
		return restored.rankSeasons[i] < restored.rankSeasons[j]
	})

	return restored, nil
}

// Restore replaces the whole index with a validated snapshot atomically.
func (l *LeaderboardRewardTiers) Restore(data []byte) error {
	var payload leaderboardSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildLeaderboardSnapshot(payload)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.season = restored.season
	l.sequence = restored.sequence
	l.bands = restored.bands
	l.bandOrder = restored.bandOrder
	l.bandsBySeason = restored.bandsBySeason
	l.bandIntervals = restored.bandIntervals
	l.ranks = restored.ranks
	l.rankOrder = restored.rankOrder
	l.rankSeasons = restored.rankSeasons
	l.playerRank = restored.playerRank
	l.pendingRanks = restored.pendingRanks
	l.awards = restored.awards
	l.awardOrder = restored.awardOrder
	l.playerAward = restored.playerAward
	l.playerLatest = restored.playerLatest
	l.staleRanks = restored.staleRanks
	l.lastCompact = restored.lastCompact
	l.stats = restored.stats
	return nil
}

// validLeaderboardConfig reports whether the bounds are usable.
func validLeaderboardConfig(cfg Config) bool {
	return cfg.MaxBands > 0 &&
		cfg.MaxRank > 0 &&
		cfg.MaxRanks > 0 &&
		cfg.MaxAwards > 0 &&
		cfg.SettleBudget > 0 &&
		cfg.CompactBudget > 0
}

// marshalLeaderboardSnapshot encodes a snapshot.
func marshalLeaderboardSnapshot(payload leaderboardSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}
