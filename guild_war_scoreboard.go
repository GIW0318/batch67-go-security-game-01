package task

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"sync"
)

// Errors reported by the scoreboard.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrGuildCapacity   = errors.New("guild roster capacity reached")
	ErrReceiptCapacity = errors.New("contribution receipt capacity reached")
	ErrReceiptConsumed = errors.New("contribution receipt already submitted")
	ErrGuildNotFound   = errors.New("guild not found")
	ErrWarStale        = errors.New("score belongs to an archived war")
	ErrBatchBudget     = errors.New("contribution batch exceeds the configured limit")
	ErrBoardBudget     = errors.New("ranking request exceeds the configured ceiling")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Guild states kept by the scoreboard.
const (
	// GuildActive marks a score earned in the current war.
	GuildActive = "active"
	// GuildArchived marks a score from an earlier war.
	GuildArchived = "archived"
)

// ScoreboardConfig bounds one war scoreboard and its visible board.
type ScoreboardConfig struct {
	// MaxGuilds caps the number of guild records the roster holds,
	// archived records included.
	MaxGuilds int
	// MaxReceipts caps how many submitted contribution receipts the ledger
	// retains.
	MaxReceipts int
	// MaxBatch caps the entries accepted by one batch call.
	MaxBatch int
	// MaxContribution caps the points one contribution may carry.
	MaxContribution int64
	// MaxTop caps one ranking request.
	MaxTop int
	// BoardSize is how many leading guilds the materialised board holds.
	BoardSize int
	// WarRetention is how many wars an archived record stays on the books
	// before it may be reclaimed.
	WarRetention uint64
}

// Contribution is one caller supplied war contribution.
type Contribution struct {
	ReceiptID string
	GuildID   string
	Points    int64
}

// GuildRecord is the externally visible state of one guild's war score.
type GuildRecord struct {
	GuildID       string
	Score         int64
	Contributions int
	War           uint64
	State         string
	Sequence      uint64
}

// SubmitResult is the disposition of one accepted contribution.
type SubmitResult struct {
	ReceiptID string
	GuildID   string
	Score     int64
	Points    int64
	War       uint64
	Sequence  uint64
}

// GuildRankReport is the disposition of one rank lookup.
type GuildRankReport struct {
	GuildID string
	Rank    int
	Score   int64
	War     uint64
}

// ScoreEntry is one visible entry of the guild ranking.
type ScoreEntry struct {
	GuildID string
	Rank    int
	Score   int64
}

// BoardReport reports the state of the materialised board.
type BoardReport struct {
	War       uint64
	Size      int
	Entries   int
	Refreshed bool
	Stale     bool
}

// BatchResult counts what one batch call did.
type BatchResult struct {
	Accepted int
	Rejected int
}

// CompactionStatus reports the outcome of one compaction pass.
type CompactionStatus struct {
	Guilds   int
	Receipts int
	Pending  int
	War      uint64
}

// ScoreboardStats counts the activity of one scoreboard.
type ScoreboardStats struct {
	Guilds            int
	Active            int
	Archived          int
	Receipts          int
	Registrations     int
	Submissions       int
	Rejections        int
	Removals          int
	Wars              uint64
	Refreshes         int
	Compactions       int
	Reclaimed         int
	ReceiptsReclaimed int
	War               uint64
	TopScore          int64
}

// GuildWarScoreboard keeps the guild score roster, the contribution receipt
// ledger, the materialised board and the war that couples them.
type GuildWarScoreboard struct {
	cfg       ScoreboardConfig
	mu        sync.Mutex
	war       uint64
	seq       uint64
	guilds    map[string]*guildState
	receipts  map[string]*receiptState
	board     []ScoreEntry
	fresh     bool
	refreshed bool
	stats     ScoreboardStats
	last      CompactionStatus
	rank      *rankNode
}

// guildState is the private record of one guild's war score.
type guildState struct {
	guildID       string
	score         int64
	contributions int
	war           uint64
	sequence      uint64
	rank          *rankNode
}

// receiptState is the private record of one submitted contribution receipt.
type receiptState struct {
	receiptID string
	guildID   string
	war       uint64
	sequence  uint64
}

// rankNode is a node in an augmented treap over the active guilds. Every node
// is also referenced by its guild state, so moves and withdrawals can remove
// the exact old ordering key without scanning the roster.
type rankNode struct {
	guild    *guildState
	priority uint64
	left     *rankNode
	right    *rankNode
	size     int
}

// NewGuildWarScoreboard builds an empty scoreboard in war one. The visible
// board has never been materialised, so its status reports stale until the
// first refresh.
func NewGuildWarScoreboard(cfg ScoreboardConfig) *GuildWarScoreboard {
	return &GuildWarScoreboard{
		cfg:      cfg,
		war:      1,
		guilds:   make(map[string]*guildState),
		receipts: make(map[string]*receiptState),
		stats:    ScoreboardStats{War: 1},
	}
}

// Config returns the bounds the scoreboard was built with.
func (s *GuildWarScoreboard) Config() ScoreboardConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Configure replaces the bounds of the scoreboard. Invalid bounds and bounds
// that would shrink the roster or the receipt ledger below their current
// population are rejected without changing anything. A successful configure
// keeps every stored score, receipt and board entry untouched but invalidates
// the visible board.
func (s *GuildWarScoreboard) Configure(cfg ScoreboardConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validScoreboardConfig(cfg) ||
		cfg.MaxGuilds < len(s.guilds) ||
		cfg.MaxReceipts < len(s.receipts) {
		return ErrInvalidArgument
	}
	s.cfg = cfg
	s.fresh = false
	return nil
}

// RegisterGuild enters one guild into the current war with a zero score. An
// empty identity or a guild already active is rejected with
// ErrInvalidArgument, a full roster rejects a new identity with
// ErrGuildCapacity, and an archived guild is reactivated without consuming a
// new slot. A successful registration consumes the next sequence number and
// invalidates the board.
func (s *GuildWarScoreboard) RegisterGuild(guildID string) (GuildRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if guildID == "" {
		return GuildRecord{}, s.reject(ErrInvalidArgument)
	}
	if guild := s.guilds[guildID]; guild != nil {
		if guild.war == s.war {
			return GuildRecord{}, s.reject(ErrInvalidArgument)
		}
		record := s.activateGuild(guild)
		s.stats.Registrations++
		s.stats.Active++
		s.stats.Archived--
		s.fresh = false
		return record, nil
	}
	if len(s.guilds) >= s.cfg.MaxGuilds {
		return GuildRecord{}, s.reject(ErrGuildCapacity)
	}

	guild := &guildState{guildID: guildID}
	record := s.activateGuild(guild)
	s.guilds[guildID] = guild
	s.stats.Registrations++
	s.stats.Guilds++
	s.stats.Active++
	s.fresh = false
	return record, nil
}

// RegisterGuilds enters several guilds into the current war. An empty batch,
// more entries than the configured batch limit, a duplicated or empty
// identity, or a guild already active rejects the whole batch with
// ErrInvalidArgument or ErrGuildCapacity and changes nothing. A batch that
// needs more free slots than the roster has left is rejected with
// ErrGuildCapacity as a whole.
func (s *GuildWarScoreboard) RegisterGuilds(guildIDs []string) (BatchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(guildIDs) == 0 {
		return BatchResult{}, s.reject(ErrInvalidArgument)
	}
	if len(guildIDs) > s.cfg.MaxBatch {
		return BatchResult{}, s.reject(ErrBatchBudget)
	}

	seen := make(map[string]struct{}, len(guildIDs))
	newCount := 0
	for _, guildID := range guildIDs {
		if guildID == "" {
			return BatchResult{}, s.reject(ErrInvalidArgument)
		}
		if _, duplicate := seen[guildID]; duplicate {
			return BatchResult{}, s.reject(ErrInvalidArgument)
		}
		seen[guildID] = struct{}{}
		guild := s.guilds[guildID]
		if guild != nil && guild.war == s.war {
			return BatchResult{}, s.reject(ErrInvalidArgument)
		}
		if guild == nil {
			newCount++
		}
	}
	if len(s.guilds)+newCount > s.cfg.MaxGuilds {
		return BatchResult{}, s.reject(ErrGuildCapacity)
	}

	reactivated := len(guildIDs) - newCount
	for _, guildID := range guildIDs {
		guild := s.guilds[guildID]
		if guild == nil {
			guild = &guildState{guildID: guildID}
			s.guilds[guildID] = guild
		}
		s.activateGuild(guild)
	}
	s.stats.Registrations += len(guildIDs)
	s.stats.Guilds += newCount
	s.stats.Active += len(guildIDs)
	s.stats.Archived -= reactivated
	s.fresh = false
	return BatchResult{Accepted: len(guildIDs)}, nil
}

// SubmitContribution applies one war contribution. An empty receipt or guild
// identity, and a non-positive or over the configured maximum amount are
// rejected with ErrInvalidArgument, an unknown guild with ErrGuildNotFound, an
// archived guild with ErrWarStale, an already submitted receipt with
// ErrReceiptConsumed, and a full receipt ledger with ErrReceiptCapacity. A
// successful contribution adds the points to the guild score, consumes the
// next sequence number, records the receipt and invalidates the board.
func (s *GuildWarScoreboard) SubmitContribution(contribution Contribution) (SubmitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.validateContribution(contribution); err != nil {
		return SubmitResult{}, s.reject(err)
	}
	guild := s.guilds[contribution.GuildID]
	if guild == nil {
		return SubmitResult{}, s.reject(ErrGuildNotFound)
	}
	if guild.war != s.war {
		return SubmitResult{}, s.reject(ErrWarStale)
	}
	if _, consumed := s.receipts[contribution.ReceiptID]; consumed {
		return SubmitResult{}, s.reject(ErrReceiptConsumed)
	}
	if len(s.receipts) >= s.cfg.MaxReceipts {
		return SubmitResult{}, s.reject(ErrReceiptCapacity)
	}
	if contribution.Points > math.MaxInt64-guild.score {
		return SubmitResult{}, s.reject(ErrInvalidArgument)
	}

	oldScore, oldSequence := guild.score, guild.sequence
	s.rank, _ = rankRemove(s.rank, oldScore, oldSequence, guild.guildID)

	sequence := s.nextSequence()
	guild.score += contribution.Points
	guild.contributions++
	guild.sequence = sequence
	s.placeGuild(guild, sequence)

	s.receipts[contribution.ReceiptID] = &receiptState{
		receiptID: contribution.ReceiptID,
		guildID:   contribution.GuildID,
		war:       s.war,
		sequence:  sequence,
	}
	s.stats.Submissions++
	s.stats.Receipts++
	if guild.score > s.stats.TopScore {
		s.stats.TopScore = guild.score
	}
	s.fresh = false
	return SubmitResult{
		ReceiptID: contribution.ReceiptID,
		GuildID:   contribution.GuildID,
		Score:     guild.score,
		Points:    contribution.Points,
		War:       s.war,
		Sequence:  sequence,
	}, nil
}

// SubmitBatch validates and applies one batch of contributions. An empty
// batch, more entries than the configured batch limit, a duplicated receipt,
// an empty identity or any invalid guild rejects the whole batch and changes
// nothing. A batch that needs more free receipt slots than the ledger has left
// is rejected with ErrReceiptCapacity as a whole. Every accepted contribution
// applies exactly as a single contribution would.
func (s *GuildWarScoreboard) SubmitBatch(contributions []Contribution) (BatchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(contributions) == 0 {
		return BatchResult{}, s.reject(ErrInvalidArgument)
	}
	if len(contributions) > s.cfg.MaxBatch {
		return BatchResult{}, s.reject(ErrBatchBudget)
	}

	receipts := make(map[string]struct{}, len(contributions))
	guildTotals := make(map[string]int64, len(contributions))
	for _, contribution := range contributions {
		if err := s.validateContribution(contribution); err != nil {
			return BatchResult{}, s.reject(err)
		}
		if _, duplicate := receipts[contribution.ReceiptID]; duplicate {
			return BatchResult{}, s.reject(ErrInvalidArgument)
		}
		receipts[contribution.ReceiptID] = struct{}{}
		guild := s.guilds[contribution.GuildID]
		if guild == nil {
			return BatchResult{}, s.reject(ErrGuildNotFound)
		}
		if guild.war != s.war {
			return BatchResult{}, s.reject(ErrWarStale)
		}
		if _, consumed := s.receipts[contribution.ReceiptID]; consumed {
			return BatchResult{}, s.reject(ErrReceiptConsumed)
		}
		total := guildTotals[contribution.GuildID]
		if contribution.Points > math.MaxInt64-guild.score-total {
			return BatchResult{}, s.reject(ErrInvalidArgument)
		}
		guildTotals[contribution.GuildID] = total + contribution.Points
	}
	if len(s.receipts)+len(contributions) > s.cfg.MaxReceipts {
		return BatchResult{}, s.reject(ErrReceiptCapacity)
	}

	touched := make([]*guildState, 0, len(guildTotals))
	seenGuilds := make(map[string]struct{}, len(guildTotals))
	for _, contribution := range contributions {
		if _, seen := seenGuilds[contribution.GuildID]; seen {
			continue
		}
		seenGuilds[contribution.GuildID] = struct{}{}
		guild := s.guilds[contribution.GuildID]
		s.rank, _ = rankRemove(s.rank, guild.score, guild.sequence, guild.guildID)
		touched = append(touched, guild)
	}
	for _, contribution := range contributions {
		guild := s.guilds[contribution.GuildID]
		sequence := s.nextSequence()
		guild.score += contribution.Points
		guild.contributions++
		guild.sequence = sequence
		s.receipts[contribution.ReceiptID] = &receiptState{
			receiptID: contribution.ReceiptID,
			guildID:   contribution.GuildID,
			war:       s.war,
			sequence:  sequence,
		}
	}
	for _, guild := range touched {
		s.placeGuild(guild, guild.sequence)
		if guild.score > s.stats.TopScore {
			s.stats.TopScore = guild.score
		}
	}
	s.stats.Submissions += len(contributions)
	s.stats.Receipts += len(contributions)
	s.fresh = false
	return BatchResult{Accepted: len(contributions)}, nil
}

// GuildScore reports one record, archived records included, without exposing
// the private state behind it.
func (s *GuildWarScoreboard) GuildScore(guildID string) (GuildRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	guild := s.guilds[guildID]
	if guild == nil {
		return GuildRecord{}, false
	}
	return s.recordOf(guild), true
}

// GuildCount reports how many records the roster holds, archived records
// included.
func (s *GuildWarScoreboard) GuildCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.guilds)
}

// ActiveGuildCount reports how many records belong to the current war.
func (s *GuildWarScoreboard) ActiveGuildCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.Active
}

// ArchivedGuildCount reports how many records belong to an earlier war and
// have not been reclaimed yet.
func (s *GuildWarScoreboard) ArchivedGuildCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.Archived
}

// ReceiptCount reports how many contribution receipts the ledger retains.
func (s *GuildWarScoreboard) ReceiptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.receipts)
}

// RankOf reports the one based rank of one active guild. Archived records are
// rejected with ErrWarStale and unknown guilds with ErrGuildNotFound. Guilds
// are ordered by score from high to low, ties by the earlier sequence.
func (s *GuildWarScoreboard) RankOf(guildID string) (GuildRankReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if guildID == "" {
		return GuildRankReport{}, ErrInvalidArgument
	}
	guild := s.guilds[guildID]
	if guild == nil {
		return GuildRankReport{}, ErrGuildNotFound
	}
	if guild.war != s.war {
		return GuildRankReport{}, ErrWarStale
	}
	return GuildRankReport{
		GuildID: guildID,
		Rank:    rankOf(s.rank, guild),
		Score:   guild.score,
		War:     s.war,
	}, nil
}

// TopGuilds reports the leading active guilds straight from the score roster.
// A limit below one is rejected with ErrInvalidArgument and a limit above the
// configured ceiling with ErrBoardBudget.
func (s *GuildWarScoreboard) TopGuilds(limit int) ([]ScoreEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit < 1 {
		return nil, ErrInvalidArgument
	}
	if limit > s.cfg.MaxTop {
		return nil, ErrBoardBudget
	}
	return topGuilds(s.rank, limit), nil
}

// Board returns the materialised board as it was last refreshed. It never
// recomputes on its own, so a stale board keeps returning its previous entries
// until the next refresh.
func (s *GuildWarScoreboard) Board() []ScoreEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneBoard(s.board)
}

// BoardStatus reports the current war, the board size, how many entries the
// materialised board holds, whether it was ever refreshed and whether it is
// stale.
func (s *GuildWarScoreboard) BoardStatus() BoardReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boardReport()
}

// RefreshBoard recomputes the visible board from the guild roster and clears
// the stale marker.
func (s *GuildWarScoreboard) RefreshBoard() (BoardReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.board = topGuilds(s.rank, s.cfg.BoardSize)
	s.fresh = true
	s.refreshed = true
	s.stats.Refreshes++
	return s.boardReport(), nil
}

// WithdrawGuild withdraws one guild record, active or archived, and frees its
// roster slot immediately. Unknown guilds are rejected and a successful
// withdrawal invalidates the board.
func (s *GuildWarScoreboard) WithdrawGuild(guildID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if guildID == "" {
		return s.reject(ErrInvalidArgument)
	}
	guild := s.guilds[guildID]
	if guild == nil {
		return s.reject(ErrGuildNotFound)
	}
	if guild.war == s.war {
		s.rank, _ = rankRemove(s.rank, guild.score, guild.sequence, guild.guildID)
		guild.rank = nil
		s.stats.Active--
		if guild.score >= s.stats.TopScore {
			s.stats.TopScore = currentTopScore(s.rank)
		}
	} else {
		s.stats.Archived--
	}
	delete(s.guilds, guildID)
	s.stats.Guilds--
	s.stats.Removals++
	s.fresh = false
	return nil
}

// RotateWar advances the war and returns the new value. Every active guild
// becomes archived, so it leaves the rank order and the visible board but
// keeps occupying a roster slot until reclaimed. Submitted receipts stay on
// the books.
func (s *GuildWarScoreboard) RotateWar() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.war++
	s.stats.Wars++
	s.stats.Archived += s.stats.Active
	s.stats.Active = 0
	s.stats.TopScore = 0
	s.stats.War = s.war
	clearRank(s.rank)
	s.rank = nil
	s.fresh = false
	return s.war
}

// War returns the current war.
func (s *GuildWarScoreboard) War() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.war
}

// Compact reclaims archived guilds and receipts that lie more than
// WarRetention wars behind the current war. It reports how many guilds and
// receipts were reclaimed together with how many archived guilds are still
// retained, and never changes an active guild.
func (s *GuildWarScoreboard) Compact() (CompactionStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	reclaimedGuilds := 0
	for guildID, guild := range s.guilds {
		if guild.war != s.war && s.war-guild.war > s.cfg.WarRetention {
			delete(s.guilds, guildID)
			guild.rank = nil
			s.stats.Guilds--
			s.stats.Archived--
			reclaimedGuilds++
		}
	}
	reclaimedReceipts := 0
	for receiptID, receipt := range s.receipts {
		if s.war-receipt.war > s.cfg.WarRetention {
			delete(s.receipts, receiptID)
			reclaimedReceipts++
		}
	}
	s.stats.Receipts -= reclaimedReceipts
	s.stats.Reclaimed += reclaimedGuilds
	s.stats.ReceiptsReclaimed += reclaimedReceipts
	s.stats.Compactions++
	s.last = CompactionStatus{
		Guilds:   reclaimedGuilds,
		Receipts: reclaimedReceipts,
		Pending:  s.stats.Archived,
		War:      s.war,
	}
	return s.last, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (s *GuildWarScoreboard) Compaction() CompactionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Stats reports the counters of the scoreboard.
func (s *GuildWarScoreboard) Stats() ScoreboardStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Snapshot exports the whole scoreboard, including scores, receipts, the
// materialised board and the stats, as opaque bytes.
func (s *GuildWarScoreboard) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var writer snapshotWriter
	writer.u64(uint64(s.cfg.MaxGuilds))
	writer.u64(uint64(s.cfg.MaxReceipts))
	writer.u64(uint64(s.cfg.MaxBatch))
	writer.u64(uint64(s.cfg.MaxContribution))
	writer.u64(uint64(s.cfg.MaxTop))
	writer.u64(uint64(s.cfg.BoardSize))
	writer.u64(s.cfg.WarRetention)
	writer.u64(s.war)
	writer.u64(s.seq)
	if s.refreshed {
		writer.bytes = append(writer.bytes, 1)
	} else {
		writer.bytes = append(writer.bytes, 0)
	}
	if s.fresh {
		writer.bytes = append(writer.bytes, 1)
	} else {
		writer.bytes = append(writer.bytes, 0)
	}

	stats := s.stats
	for _, value := range []int{
		stats.Guilds, stats.Active, stats.Archived, stats.Receipts,
		stats.Registrations, stats.Submissions, stats.Rejections,
		stats.Removals, stats.Refreshes, stats.Compactions,
		stats.Reclaimed, stats.ReceiptsReclaimed,
	} {
		writer.u64(uint64(value))
	}
	writer.u64(stats.Wars)
	writer.u64(stats.War)
	writer.i64(stats.TopScore)

	writer.u64(uint64(s.last.Guilds))
	writer.u64(uint64(s.last.Receipts))
	writer.u64(uint64(s.last.Pending))
	writer.u64(s.last.War)

	writer.u64(uint64(len(s.guilds)))
	for _, guild := range s.guilds {
		writer.str(guild.guildID)
		writer.i64(guild.score)
		writer.u64(uint64(guild.contributions))
		writer.u64(guild.war)
		writer.u64(guild.sequence)
	}
	writer.u64(uint64(len(s.receipts)))
	for _, receipt := range s.receipts {
		writer.str(receipt.receiptID)
		writer.str(receipt.guildID)
		writer.u64(receipt.war)
		writer.u64(receipt.sequence)
	}
	writer.u64(uint64(len(s.board)))
	for _, entry := range s.board {
		writer.str(entry.GuildID)
		writer.u64(uint64(entry.Rank))
		writer.i64(entry.Score)
	}

	payload := writer.bytes
	sum := sha256.Sum256(payload)
	data := make([]byte, 8+8+len(payload)+len(sum))
	copy(data[:8], snapshotMagic[:])
	binary.LittleEndian.PutUint64(data[8:16], uint64(len(payload)))
	copy(data[16:16+len(payload)], payload)
	copy(data[16+len(payload):], sum[:])
	return data, nil
}

// Restore replaces the whole scoreboard with an opaque snapshot. A malformed
// snapshot is rejected without changing the current scoreboard.
func (s *GuildWarScoreboard) Restore(data []byte) error {
	payload, err := decodeSnapshotPayload(data)
	if err != nil {
		return ErrBadSnapshot
	}
	reader := snapshotReader{data: payload}
	cfg, err := reader.config()
	if err != nil || !validScoreboardConfig(cfg) {
		return ErrBadSnapshot
	}
	war, err := reader.u64()
	if err != nil || war == 0 {
		return ErrBadSnapshot
	}
	seq, err := reader.u64()
	if err != nil {
		return ErrBadSnapshot
	}
	refreshed, err := reader.boolean()
	if err != nil {
		return ErrBadSnapshot
	}
	fresh, err := reader.boolean()
	if err != nil {
		return ErrBadSnapshot
	}
	if fresh && !refreshed {
		return ErrBadSnapshot
	}

	stats, err := reader.stats()
	if err != nil {
		return ErrBadSnapshot
	}
	last, err := reader.compaction()
	if err != nil {
		return ErrBadSnapshot
	}

	guildCount, err := reader.count()
	if err != nil || guildCount > cfg.MaxGuilds {
		return ErrBadSnapshot
	}
	if guildCount > reader.remaining()/41 {
		return ErrBadSnapshot
	}
	guilds := make(map[string]*guildState, guildCount)
	active := 0
	var top int64
	for i := 0; i < guildCount; i++ {
		guildID, err := reader.str()
		if err != nil || guildID == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := guilds[guildID]; duplicate {
			return ErrBadSnapshot
		}
		score, err := reader.i64()
		if err != nil || score < 0 {
			return ErrBadSnapshot
		}
		contributions, err := reader.count()
		if err != nil || contributions < 0 {
			return ErrBadSnapshot
		}
		guildWar, err := reader.u64()
		if err != nil || guildWar == 0 || guildWar > war {
			return ErrBadSnapshot
		}
		sequence, err := reader.u64()
		if err != nil || sequence > seq {
			return ErrBadSnapshot
		}
		guild := &guildState{
			guildID:       guildID,
			score:         score,
			contributions: contributions,
			war:           guildWar,
			sequence:      sequence,
		}
		guilds[guildID] = guild
		if guildWar == war {
			active++
			if score > top {
				top = score
			}
		}
	}
	if stats.Guilds != len(guilds) || stats.Active != active ||
		stats.Archived != len(guilds)-active || stats.War != war ||
		stats.TopScore != top {
		return ErrBadSnapshot
	}

	receiptCount, err := reader.count()
	if err != nil || receiptCount > cfg.MaxReceipts {
		return ErrBadSnapshot
	}
	if receiptCount > reader.remaining()/34 {
		return ErrBadSnapshot
	}
	receipts := make(map[string]*receiptState, receiptCount)
	for i := 0; i < receiptCount; i++ {
		receiptID, err := reader.str()
		if err != nil || receiptID == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := receipts[receiptID]; duplicate {
			return ErrBadSnapshot
		}
		guildID, err := reader.str()
		if err != nil || guildID == "" {
			return ErrBadSnapshot
		}
		receiptWar, err := reader.u64()
		if err != nil || receiptWar == 0 || receiptWar > war {
			return ErrBadSnapshot
		}
		sequence, err := reader.u64()
		if err != nil || sequence > seq {
			return ErrBadSnapshot
		}
		receipts[receiptID] = &receiptState{
			receiptID: receiptID,
			guildID:   guildID,
			war:       receiptWar,
			sequence:  sequence,
		}
	}
	if stats.Receipts != len(receipts) {
		return ErrBadSnapshot
	}

	boardCount, err := reader.count()
	if err != nil {
		return ErrBadSnapshot
	}
	if boardCount > reader.remaining()/25 {
		return ErrBadSnapshot
	}
	board := make([]ScoreEntry, 0, boardCount)
	boardIDs := make(map[string]struct{}, boardCount)
	for i := 0; i < boardCount; i++ {
		guildID, err := reader.str()
		if err != nil || guildID == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := boardIDs[guildID]; duplicate {
			return ErrBadSnapshot
		}
		boardIDs[guildID] = struct{}{}
		rank, err := reader.count()
		if err != nil || rank != i+1 {
			return ErrBadSnapshot
		}
		score, err := reader.i64()
		if err != nil || score < 0 {
			return ErrBadSnapshot
		}
		board = append(board, ScoreEntry{GuildID: guildID, Rank: rank, Score: score})
	}
	if reader.remaining() != 0 {
		return ErrBadSnapshot
	}
	if fresh {
		if len(board) > cfg.BoardSize {
			return ErrBadSnapshot
		}
		for _, entry := range board {
			guild := guilds[entry.GuildID]
			if guild == nil || guild.war != war || guild.score != entry.Score {
				return ErrBadSnapshot
			}
		}
	}

	rank := rebuildRank(guilds, war)
	if fresh && len(board) != min(active, cfg.BoardSize) {
		return ErrBadSnapshot
	}
	if fresh {
		materialised := topGuilds(rank, cfg.BoardSize)
		if len(materialised) != len(board) {
			return ErrBadSnapshot
		}
		for i := range board {
			if board[i] != materialised[i] {
				return ErrBadSnapshot
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
	s.war = war
	s.seq = seq
	s.guilds = guilds
	s.receipts = receipts
	s.board = board
	s.fresh = fresh
	s.refreshed = refreshed
	s.stats = stats
	s.last = last
	s.rank = rank
	return nil
}

func (s *GuildWarScoreboard) validateContribution(contribution Contribution) error {
	if contribution.ReceiptID == "" || contribution.GuildID == "" ||
		contribution.Points <= 0 || contribution.Points > s.cfg.MaxContribution {
		return ErrInvalidArgument
	}
	return nil
}

func (s *GuildWarScoreboard) reject(err error) error {
	s.stats.Rejections++
	return err
}

func (s *GuildWarScoreboard) nextSequence() uint64 {
	s.seq++
	return s.seq
}

func (s *GuildWarScoreboard) activateGuild(guild *guildState) GuildRecord {
	sequence := s.nextSequence()
	guild.score = 0
	guild.contributions = 0
	guild.war = s.war
	guild.sequence = sequence
	s.placeGuild(guild, sequence)
	return s.recordOf(guild)
}

func (s *GuildWarScoreboard) placeGuild(guild *guildState, sequence uint64) {
	node := guild.rank
	if node == nil {
		node = &rankNode{guild: guild}
	}
	node.left = nil
	node.right = nil
	node.size = 1
	node.priority = splitmix64(sequence)
	guild.rank = node
	s.rank = rankInsert(s.rank, node)
}

func (s *GuildWarScoreboard) recordOf(guild *guildState) GuildRecord {
	state := GuildArchived
	if guild.war == s.war {
		state = GuildActive
	}
	return GuildRecord{
		GuildID:       guild.guildID,
		Score:         guild.score,
		Contributions: guild.contributions,
		War:           guild.war,
		State:         state,
		Sequence:      guild.sequence,
	}
}

func (s *GuildWarScoreboard) boardReport() BoardReport {
	return BoardReport{
		War:       s.war,
		Size:      s.cfg.BoardSize,
		Entries:   len(s.board),
		Refreshed: s.refreshed,
		Stale:     !s.fresh,
	}
}

func cloneBoard(board []ScoreEntry) []ScoreEntry {
	if len(board) == 0 {
		return nil
	}
	return append([]ScoreEntry(nil), board...)
}

func rankSize(node *rankNode) int {
	if node == nil {
		return 0
	}
	return node.size
}

func rankUpdate(node *rankNode) {
	if node != nil {
		node.size = 1 + rankSize(node.left) + rankSize(node.right)
	}
}

func rankGuildLess(a, b *guildState) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if a.sequence != b.sequence {
		return a.sequence < b.sequence
	}
	return a.guildID < b.guildID
}

func rankNodeLess(a, b *rankNode) bool {
	return rankGuildLess(a.guild, b.guild)
}

func rankInsert(root, node *rankNode) *rankNode {
	if root == nil {
		return node
	}
	if rankNodeLess(node, root) {
		root.left = rankInsert(root.left, node)
		if root.left.priority > root.priority {
			root = rankRotateRight(root)
		}
	} else {
		root.right = rankInsert(root.right, node)
		if root.right.priority > root.priority {
			root = rankRotateLeft(root)
		}
	}
	rankUpdate(root)
	return root
}

func rankRotateRight(root *rankNode) *rankNode {
	pivot := root.left
	root.left = pivot.right
	pivot.right = root
	rankUpdate(root)
	rankUpdate(pivot)
	return pivot
}

func rankRotateLeft(root *rankNode) *rankNode {
	pivot := root.right
	root.right = pivot.left
	pivot.left = root
	rankUpdate(root)
	rankUpdate(pivot)
	return pivot
}

func rankRemove(root *rankNode, score int64, sequence uint64, guildID string) (*rankNode, *rankNode) {
	if root == nil {
		return nil, nil
	}
	if root.guild.score == score && root.guild.sequence == sequence && root.guild.guildID == guildID {
		removed := root
		merged := rankMerge(root.left, root.right)
		removed.left = nil
		removed.right = nil
		removed.size = 1
		removed.guild.rank = nil
		return merged, removed
	}
	want := &guildState{score: score, sequence: sequence, guildID: guildID}
	var next *rankNode
	if rankGuildLess(want, root.guild) {
		root.left, next = rankRemove(root.left, score, sequence, guildID)
	} else {
		root.right, next = rankRemove(root.right, score, sequence, guildID)
	}
	rankUpdate(root)
	return root, next
}

func rankMerge(left, right *rankNode) *rankNode {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	if left.priority > right.priority {
		left.right = rankMerge(left.right, right)
		rankUpdate(left)
		return left
	}
	right.left = rankMerge(left, right.left)
	rankUpdate(right)
	return right
}

func rankOf(root *rankNode, target *guildState) int {
	rank := 1
	for node := root; node != nil; {
		if rankGuildLess(node.guild, target) {
			rank += rankSize(node.left) + 1
			node = node.right
		} else {
			node = node.left
		}
	}
	return rank
}

func topGuilds(root *rankNode, limit int) []ScoreEntry {
	if limit <= 0 || root == nil {
		return nil
	}
	capacity := min(limit, rankSize(root))
	entries := make([]ScoreEntry, 0, capacity)
	stack := make([]*rankNode, 0, 32)
	for node := root; node != nil || len(stack) > 0; {
		for node != nil {
			stack = append(stack, node)
			node = node.left
		}
		node = stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries = append(entries, ScoreEntry{
			GuildID: node.guild.guildID,
			Rank:    len(entries) + 1,
			Score:   node.guild.score,
		})
		if len(entries) == limit {
			break
		}
		node = node.right
	}
	return entries
}

func currentTopScore(root *rankNode) int64 {
	if root == nil {
		return 0
	}
	node := root
	for node.left != nil {
		node = node.left
	}
	return node.guild.score
}

func clearRank(root *rankNode) {
	if root == nil {
		return
	}
	clearRank(root.left)
	clearRank(root.right)
	root.guild.rank = nil
	root.left = nil
	root.right = nil
}

func rebuildRank(guilds map[string]*guildState, war uint64) *rankNode {
	var root *rankNode
	for _, guild := range guilds {
		guild.rank = nil
	}
	for _, guild := range guilds {
		if guild.war == war {
			node := &rankNode{guild: guild, size: 1, priority: splitmix64(guild.sequence)}
			guild.rank = node
			root = rankInsert(root, node)
		}
	}
	return root
}

func splitmix64(value uint64) uint64 {
	value += 0x9e3779b97f4a7c15
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	return value ^ (value >> 31)
}

// validScoreboardConfig reports whether the bounds are usable.
func validScoreboardConfig(cfg ScoreboardConfig) bool {
	return cfg.MaxGuilds > 0 &&
		cfg.MaxReceipts > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.MaxBatch <= cfg.MaxGuilds &&
		cfg.MaxContribution > 0 &&
		cfg.MaxTop > 0 &&
		cfg.MaxTop <= cfg.MaxGuilds &&
		cfg.BoardSize > 0 &&
		cfg.BoardSize <= cfg.MaxTop
}

var snapshotMagic = [8]byte{'G', 'S', 'B', 'S', 'N', 'A', 'P', '1'}

const snapshotHeaderSize = 8 + 8 + sha256.Size

type snapshotWriter struct {
	bytes []byte
}

func (writer *snapshotWriter) u64(value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	writer.bytes = append(writer.bytes, encoded[:]...)
}

func (writer *snapshotWriter) i64(value int64) {
	writer.u64(uint64(value))
}

func (writer *snapshotWriter) str(value string) {
	writer.u64(uint64(len(value)))
	writer.bytes = append(writer.bytes, value...)
}

func decodeSnapshotPayload(data []byte) ([]byte, error) {
	if len(data) < snapshotHeaderSize {
		return nil, ErrBadSnapshot
	}
	if string(data[:8]) != string(snapshotMagic[:]) {
		return nil, ErrBadSnapshot
	}
	payloadSize := binary.LittleEndian.Uint64(data[8:16])
	if payloadSize > uint64(len(data)-snapshotHeaderSize) {
		return nil, ErrBadSnapshot
	}
	if snapshotHeaderSize+int(payloadSize) != len(data) {
		return nil, ErrBadSnapshot
	}
	payload := data[16 : 16+int(payloadSize)]
	sum := sha256.Sum256(payload)
	if !equalBytes(sum[:], data[16+int(payloadSize):]) {
		return nil, ErrBadSnapshot
	}
	return payload, nil
}

func equalBytes(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

type snapshotReader struct {
	data []byte
	off  int
}

func (reader *snapshotReader) remaining() int {
	return len(reader.data) - reader.off
}

func (reader *snapshotReader) u64() (uint64, error) {
	if reader.remaining() < 8 {
		return 0, ErrBadSnapshot
	}
	value := binary.LittleEndian.Uint64(reader.data[reader.off : reader.off+8])
	reader.off += 8
	return value, nil
}

func (reader *snapshotReader) i64() (int64, error) {
	value, err := reader.u64()
	return int64(value), err
}

func (reader *snapshotReader) count() (int, error) {
	value, err := reader.u64()
	if err != nil || value > uint64(maxInt()) {
		return 0, ErrBadSnapshot
	}
	return int(value), nil
}

func (reader *snapshotReader) str() (string, error) {
	size, err := reader.u64()
	if err != nil || size > uint64(reader.remaining()) {
		return "", ErrBadSnapshot
	}
	value := string(reader.data[reader.off : reader.off+int(size)])
	reader.off += int(size)
	return value, nil
}

func (reader *snapshotReader) boolean() (bool, error) {
	if reader.remaining() < 1 {
		return false, ErrBadSnapshot
	}
	value := reader.data[reader.off]
	reader.off++
	if value != 0 && value != 1 {
		return false, ErrBadSnapshot
	}
	return value == 1, nil
}

func (reader *snapshotReader) config() (ScoreboardConfig, error) {
	maxGuilds, err := reader.count()
	if err != nil {
		return ScoreboardConfig{}, err
	}
	maxReceipts, err := reader.count()
	if err != nil {
		return ScoreboardConfig{}, err
	}
	maxBatch, err := reader.count()
	if err != nil {
		return ScoreboardConfig{}, err
	}
	maxContribution, err := reader.i64()
	if err != nil {
		return ScoreboardConfig{}, err
	}
	maxTop, err := reader.count()
	if err != nil {
		return ScoreboardConfig{}, err
	}
	boardSize, err := reader.count()
	if err != nil {
		return ScoreboardConfig{}, err
	}
	retention, err := reader.u64()
	if err != nil {
		return ScoreboardConfig{}, err
	}
	return ScoreboardConfig{
		MaxGuilds:       maxGuilds,
		MaxReceipts:     maxReceipts,
		MaxBatch:        maxBatch,
		MaxContribution: maxContribution,
		MaxTop:          maxTop,
		BoardSize:       boardSize,
		WarRetention:    retention,
	}, nil
}

func (reader *snapshotReader) stats() (ScoreboardStats, error) {
	var values [12]int
	for i := range values {
		value, err := reader.count()
		if err != nil {
			return ScoreboardStats{}, err
		}
		values[i] = value
	}
	wars, err := reader.u64()
	if err != nil {
		return ScoreboardStats{}, err
	}
	war, err := reader.u64()
	if err != nil {
		return ScoreboardStats{}, err
	}
	topScore, err := reader.i64()
	if err != nil {
		return ScoreboardStats{}, err
	}
	return ScoreboardStats{
		Guilds:            values[0],
		Active:            values[1],
		Archived:          values[2],
		Receipts:          values[3],
		Registrations:     values[4],
		Submissions:       values[5],
		Rejections:        values[6],
		Removals:          values[7],
		Refreshes:         values[8],
		Compactions:       values[9],
		Reclaimed:         values[10],
		ReceiptsReclaimed: values[11],
		Wars:              wars,
		War:               war,
		TopScore:          topScore,
	}, nil
}

func (reader *snapshotReader) compaction() (CompactionStatus, error) {
	guilds, err := reader.count()
	if err != nil {
		return CompactionStatus{}, err
	}
	receipts, err := reader.count()
	if err != nil {
		return CompactionStatus{}, err
	}
	pending, err := reader.count()
	if err != nil {
		return CompactionStatus{}, err
	}
	war, err := reader.u64()
	if err != nil {
		return CompactionStatus{}, err
	}
	return CompactionStatus{Guilds: guilds, Receipts: receipts, Pending: pending, War: war}, nil
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func min(left, right int) int {
	if left < right {
		return left
	}
	return right
}
