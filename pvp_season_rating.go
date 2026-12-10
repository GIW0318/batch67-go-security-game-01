package task

import (
	"bytes"
	"encoding/gob"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the arena.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrRosterCapacity  = errors.New("rating roster capacity reached")
	ErrTicketCapacity  = errors.New("match ticket capacity reached")
	ErrTicketConsumed  = errors.New("match ticket already settled")
	ErrPlayerNotFound  = errors.New("player not found")
	ErrSeasonStale     = errors.New("rating belongs to an archived season")
	ErrBatchBudget     = errors.New("settlement batch exceeds the configured limit")
	ErrTopBudget       = errors.New("rating request exceeds the configured ceiling")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Rating states kept by the arena.
const (
	// RatingActive marks a rating earned in the current season.
	RatingActive = "active"
	// RatingArchived marks a rating from an earlier season.
	RatingArchived = "archived"
)

// ArenaConfig bounds one arena, its rating roster and its match ledger.
type ArenaConfig struct {
	// MaxPlayers caps the number of player records the roster holds,
	// archived records included.
	MaxPlayers int
	// MaxMatches caps how many settled match tickets the ledger retains.
	MaxMatches int
	// MaxBatch caps the entries accepted by one batch call.
	MaxBatch int
	// MinRating is the lowest rating a player may hold.
	MinRating int64
	// MaxRating is the highest rating a player may hold.
	MaxRating int64
	// PlacementRating is the rating a player starts a season with.
	PlacementRating int64
	// WinDelta is how much a won match adds before clamping.
	WinDelta int64
	// LossDelta is how much a lost match removes before clamping.
	LossDelta int64
	// TierWidth is the rating span of one tier.
	TierWidth int64
	// MaxTop caps one top rating request.
	MaxTop int
	// SeasonRetention is how many seasons an archived record stays on the
	// books before it may be reclaimed.
	SeasonRetention uint64
}

// MatchSettlement is one caller supplied match result.
type MatchSettlement struct {
	TicketID string
	PlayerID string
	Won      bool
}

// PlayerRecord is the externally visible state of one player's rating.
type PlayerRecord struct {
	PlayerID string
	Rating   int64
	Wins     int
	Losses   int
	Season   uint64
	State    string
	Sequence uint64
}

// SettleResult is the disposition of one accepted match settlement.
type SettleResult struct {
	TicketID string
	PlayerID string
	Rating   int64
	Won      bool
	Season   uint64
	Sequence uint64
	Clamped  bool
}

// RankReport is the disposition of one rank lookup.
type RankReport struct {
	PlayerID string
	Rank     int
	Rating   int64
	Season   uint64
}

// RatingEntry is one visible entry of the rating order.
type RatingEntry struct {
	PlayerID string
	Rank     int
	Rating   int64
}

// TierReport describes the tier one active rating falls into.
type TierReport struct {
	PlayerID string
	Tier     int
	Floor    int64
	Ceiling  int64
	Rating   int64
}

// TierCount is the population of one rating tier.
type TierCount struct {
	Tier    int
	Floor   int64
	Players int
}

// IndexReport reports the state of the materialised tier index.
type IndexReport struct {
	Season  uint64
	Tiers   int
	Players int
	Rebuilt bool
}

// BatchResult counts what one batch call did.
type BatchResult struct {
	Accepted int
	Rejected int
}

// CompactionStatus reports the outcome of one compaction pass.
type CompactionStatus struct {
	Records int
	Tickets int
	Pending int
	Season  uint64
}

// ArenaStats counts the activity of one arena.
type ArenaStats struct {
	Players          int
	Active           int
	Archived         int
	Matches          int
	Registrations    int
	Settlements      int
	Rejections       int
	Removals         int
	Rotations        uint64
	Refreshes        int
	Compactions      int
	Reclaimed        int
	TicketsReclaimed int
	Season           uint64
	TopRating        int64
}

// Arena keeps the rating roster, the settled match ledger and the tier index
// on one shared season and budget.
type Arena struct {
	cfg      ArenaConfig
	mu       sync.Mutex
	season   uint64
	seq      uint64
	players  map[string]*ratingState
	tickets  map[string]*ticketState
	tiers    []int
	order    []*ratingState
	active   int
	archived int
	stats    ArenaStats
	last     CompactionStatus
}

// ratingState is the private record of one player's rating.
type ratingState struct {
	playerID string
	rating   int64
	wins     int
	losses   int
	season   uint64
	sequence uint64
}

// ticketState is the private record of one settled match ticket.
type ticketState struct {
	ticketID string
	playerID string
	season   uint64
	sequence uint64
}

// NewArena builds an empty arena at season one. No player is registered and
// no match ticket has been settled.
func NewArena(cfg ArenaConfig) *Arena {
	a := &Arena{
		cfg:     cfg,
		season:  1,
		players: make(map[string]*ratingState),
		tickets: make(map[string]*ticketState),
	}
	if validArenaConfig(cfg) {
		a.tiers = make([]int, tierPopulation(cfg))
	}
	return a
}

// Config returns the bounds the arena was built with.
func (a *Arena) Config() ArenaConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Configure replaces the bounds of the arena. Invalid bounds and bounds that
// would shrink the roster or the match ledger below their current population
// are rejected without changing anything. A successful configure keeps every
// stored rating, ticket and tier count untouched.
func (a *Arena) Configure(cfg ArenaConfig) error {
	if !validArenaConfig(cfg) {
		return ErrInvalidArgument
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if cfg.MaxPlayers < len(a.players) || cfg.MaxMatches < len(a.tickets) {
		return ErrInvalidArgument
	}
	a.cfg = cfg
	a.rebuildTierIndexLocked()
	return nil
}

// RegisterPlayer enters one player into the current season at the placement
// rating. An empty identity or a player already active is rejected with
// ErrInvalidArgument, a full roster rejects a new identity with
// ErrRosterCapacity, and an archived player is reactivated without consuming a
// new slot. A successful registration consumes the next sequence number and
// updates the tier index.
func (a *Arena) RegisterPlayer(playerID string) (PlayerRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if playerID == "" {
		a.stats.Rejections++
		return PlayerRecord{}, ErrInvalidArgument
	}
	if rec, ok := a.players[playerID]; ok && rec.season == a.season {
		a.stats.Rejections++
		return PlayerRecord{}, ErrInvalidArgument
	}
	if _, ok := a.players[playerID]; !ok && len(a.players) >= a.cfg.MaxPlayers {
		a.stats.Rejections++
		return PlayerRecord{}, ErrRosterCapacity
	}
	return a.registerLocked(playerID), nil
}

// RegisterBatch enters several players into the current season. An empty
// batch, more entries than the configured batch limit, a duplicated or empty
// identity, or a player already active rejects the whole batch with
// ErrInvalidArgument or ErrRosterCapacity and changes nothing. A batch that
// needs more free slots than the roster has left is rejected with
// ErrRosterCapacity as a whole.
func (a *Arena) RegisterBatch(playerIDs []string) (BatchResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(playerIDs) == 0 {
		a.stats.Rejections++
		return BatchResult{}, ErrInvalidArgument
	}
	if len(playerIDs) > a.cfg.MaxBatch {
		a.stats.Rejections++
		return BatchResult{}, ErrBatchBudget
	}
	seen := make(map[string]struct{}, len(playerIDs))
	newSlots := 0
	for _, playerID := range playerIDs {
		if playerID == "" {
			a.stats.Rejections++
			return BatchResult{}, ErrInvalidArgument
		}
		if _, dup := seen[playerID]; dup {
			a.stats.Rejections++
			return BatchResult{}, ErrInvalidArgument
		}
		seen[playerID] = struct{}{}
		if rec, ok := a.players[playerID]; ok {
			if rec.season == a.season {
				a.stats.Rejections++
				return BatchResult{}, ErrInvalidArgument
			}
		} else {
			newSlots++
		}
	}
	if len(a.players)+newSlots > a.cfg.MaxPlayers {
		a.stats.Rejections++
		return BatchResult{}, ErrRosterCapacity
	}
	for _, playerID := range playerIDs {
		a.registerLocked(playerID)
	}
	return BatchResult{Accepted: len(playerIDs)}, nil
}

// SettleMatch applies one match result. An empty ticket or player identity is
// rejected with ErrInvalidArgument, an unknown player with ErrPlayerNotFound,
// an archived player with ErrSeasonStale, an already settled ticket with
// ErrTicketConsumed, and a full match ledger with ErrTicketCapacity. A won
// match adds WinDelta and a lost match subtracts LossDelta, both clamped to
// the configured rating range; the result reports whether clamping happened.
// A successful settlement consumes the next sequence number, records the
// ticket and updates the tier index.
func (a *Arena) SettleMatch(settlement MatchSettlement) (SettleResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	result, err := a.settleLocked(settlement)
	if err != nil {
		a.stats.Rejections++
		return SettleResult{}, err
	}
	return result, nil
}

// SettleBatch validates and applies one batch of match settlements. An empty
// batch, more entries than the configured batch limit, a duplicated ticket, an
// empty identity or any invalid player rejects the whole batch and changes
// nothing. A batch that needs more free ticket slots than the ledger has left
// is rejected with ErrTicketCapacity as a whole. Every accepted settlement
// applies exactly as a single settlement would.
func (a *Arena) SettleBatch(settlements []MatchSettlement) (BatchResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(settlements) == 0 {
		a.stats.Rejections++
		return BatchResult{}, ErrInvalidArgument
	}
	if len(settlements) > a.cfg.MaxBatch {
		a.stats.Rejections++
		return BatchResult{}, ErrBatchBudget
	}
	seen := make(map[string]struct{}, len(settlements))
	for _, settlement := range settlements {
		if settlement.TicketID == "" || settlement.PlayerID == "" {
			a.stats.Rejections++
			return BatchResult{}, ErrInvalidArgument
		}
		if _, dup := seen[settlement.TicketID]; dup {
			a.stats.Rejections++
			return BatchResult{}, ErrInvalidArgument
		}
		seen[settlement.TicketID] = struct{}{}
		rec, ok := a.players[settlement.PlayerID]
		if !ok {
			a.stats.Rejections++
			return BatchResult{}, ErrPlayerNotFound
		}
		if rec.season != a.season {
			a.stats.Rejections++
			return BatchResult{}, ErrSeasonStale
		}
		if _, consumed := a.tickets[settlement.TicketID]; consumed {
			a.stats.Rejections++
			return BatchResult{}, ErrTicketConsumed
		}
	}
	if len(a.tickets)+len(settlements) > a.cfg.MaxMatches {
		a.stats.Rejections++
		return BatchResult{}, ErrTicketCapacity
	}
	for _, settlement := range settlements {
		if _, err := a.settleLocked(settlement); err != nil {
			return BatchResult{}, err
		}
	}
	return BatchResult{Accepted: len(settlements)}, nil
}

// PlayerRating reports one record, archived records included, without
// exposing the private state behind it.
func (a *Arena) PlayerRating(playerID string) (PlayerRecord, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.players[playerID]
	if !ok {
		return PlayerRecord{}, false
	}
	return a.recordViewLocked(rec), true
}

// RankOf reports the one based rank of one active player. Archived records are
// rejected with ErrSeasonStale and unknown players with ErrPlayerNotFound.
// Players are ordered by rating from high to low, ties by the earlier sequence.
func (a *Arena) RankOf(playerID string) (RankReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.players[playerID]
	if !ok {
		return RankReport{}, ErrPlayerNotFound
	}
	if rec.season != a.season {
		return RankReport{}, ErrSeasonStale
	}
	rank := a.orderIndexLocked(rec) + 1
	return RankReport{PlayerID: rec.playerID, Rank: rank, Rating: rec.rating, Season: rec.season}, nil
}

// TopRated reports the leading active ratings. A limit below one is rejected
// with ErrInvalidArgument and a limit above the configured ceiling with
// ErrTopBudget.
func (a *Arena) TopRated(limit int) ([]RatingEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if limit < 1 {
		return nil, ErrInvalidArgument
	}
	if limit > a.cfg.MaxTop {
		return nil, ErrTopBudget
	}
	if limit > len(a.order) {
		limit = len(a.order)
	}
	entries := make([]RatingEntry, limit)
	for i := 0; i < limit; i++ {
		rec := a.order[i]
		entries[i] = RatingEntry{PlayerID: rec.playerID, Rank: i + 1, Rating: rec.rating}
	}
	return entries, nil
}

// TierOf reports the tier one active rating falls into. Unknown players are
// rejected with ErrPlayerNotFound and archived players with ErrSeasonStale.
func (a *Arena) TierOf(playerID string) (TierReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.players[playerID]
	if !ok {
		return TierReport{}, ErrPlayerNotFound
	}
	if rec.season != a.season {
		return TierReport{}, ErrSeasonStale
	}
	tier, floor, ceiling := tierRange(a.cfg, rec.rating)
	return TierReport{PlayerID: rec.playerID, Tier: tier, Floor: floor, Ceiling: ceiling, Rating: rec.rating}, nil
}

// TierDistribution reports the population of every tier in the configured
// range, empty tiers included, ordered by tier.
func (a *Arena) TierDistribution() []TierCount {
	a.mu.Lock()
	defer a.mu.Unlock()
	counts := make([]TierCount, len(a.tiers))
	for i := range counts {
		counts[i] = TierCount{
			Tier:    i + 1,
			Floor:   a.cfg.MinRating + int64(i)*a.cfg.TierWidth,
			Players: a.tiers[i],
		}
	}
	return counts
}

// RefreshTierIndex rebuilds the tier index from the roster and reports the
// resulting population. It never changes a rating.
func (a *Arena) RefreshTierIndex() (IndexReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rebuildTierIndexLocked()
	a.stats.Refreshes++
	return IndexReport{Season: a.season, Tiers: len(a.tiers), Players: a.active, Rebuilt: true}, nil
}

// TierIndexStatus reports the current season and the tier index population.
func (a *Arena) TierIndexStatus() IndexReport {
	a.mu.Lock()
	defer a.mu.Unlock()
	return IndexReport{Season: a.season, Tiers: len(a.tiers), Players: a.active}
}

// RemovePlayer withdraws one record, active or archived, and frees its roster
// slot immediately. Unknown players are rejected and a successful removal
// updates the tier index.
func (a *Arena) RemovePlayer(playerID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.players[playerID]
	if !ok {
		a.stats.Rejections++
		return ErrPlayerNotFound
	}
	if rec.season == a.season {
		a.tierAddLocked(rec.rating, -1)
		a.orderRemoveLocked(rec)
		a.active--
	} else {
		a.archived--
	}
	delete(a.players, playerID)
	a.stats.Removals++
	return nil
}

// RotateSeason advances the season and returns the new value. Every active
// rating becomes archived, so it leaves the rank order and the tier index but
// keeps occupying a roster slot until reclaimed. Settled tickets stay on the
// books.
func (a *Arena) RotateSeason() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.season++
	a.archived += a.active
	a.active = 0
	a.order = a.order[:0]
	for i := range a.tiers {
		a.tiers[i] = 0
	}
	a.stats.Rotations++
	return a.season
}

// Season returns the current season.
func (a *Arena) Season() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.season
}

// Compact reclaims archived records and settled tickets that lie more than
// SeasonRetention seasons behind the current season. It reports how many
// records and tickets were reclaimed together with how many archived records
// are still retained, and never changes an active record.
func (a *Arena) Compact() (CompactionStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	reclaimed := 0
	for playerID, rec := range a.players {
		if rec.season < a.season && a.season-rec.season > a.cfg.SeasonRetention {
			delete(a.players, playerID)
			a.archived--
			reclaimed++
		}
	}
	ticketsReclaimed := 0
	for ticketID, ticket := range a.tickets {
		if ticket.season < a.season && a.season-ticket.season > a.cfg.SeasonRetention {
			delete(a.tickets, ticketID)
			ticketsReclaimed++
		}
	}
	a.last = CompactionStatus{
		Records: reclaimed,
		Tickets: ticketsReclaimed,
		Pending: a.archived,
		Season:  a.season,
	}
	a.stats.Compactions++
	a.stats.Reclaimed += reclaimed
	a.stats.TicketsReclaimed += ticketsReclaimed
	return a.last, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (a *Arena) Compaction() CompactionStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last
}

// PlayerCount reports how many records the roster holds, archived records
// included.
func (a *Arena) PlayerCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.players)
}

// ActiveCount reports how many records belong to the current season.
func (a *Arena) ActiveCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.active
}

// ArchivedCount reports how many records belong to an earlier season and have
// not been reclaimed yet.
func (a *Arena) ArchivedCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.archived
}

// MatchCount reports how many settled match tickets the ledger retains.
func (a *Arena) MatchCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.tickets)
}

// Stats reports the counters of the arena.
func (a *Arena) Stats() ArenaStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.statsLocked()
}

// Snapshot exports the whole arena, including ratings, tickets, the tier index
// and the stats, as opaque bytes.
func (a *Arena) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	snap := arenaSnapshot{
		Config:  a.cfg,
		Season:  a.season,
		Seq:     a.seq,
		Stats:   a.statsLocked(),
		Last:    a.last,
		Players: make([]snapshotPlayer, 0, len(a.players)),
		Tickets: make([]snapshotTicket, 0, len(a.tickets)),
	}
	for _, rec := range a.players {
		snap.Players = append(snap.Players, snapshotPlayer{
			PlayerID: rec.playerID,
			Rating:   rec.rating,
			Wins:     rec.wins,
			Losses:   rec.losses,
			Season:   rec.season,
			Sequence: rec.sequence,
		})
	}
	sort.Slice(snap.Players, func(i, j int) bool { return snap.Players[i].PlayerID < snap.Players[j].PlayerID })
	for _, ticket := range a.tickets {
		snap.Tickets = append(snap.Tickets, snapshotTicket{
			TicketID: ticket.ticketID,
			PlayerID: ticket.playerID,
			Season:   ticket.season,
			Sequence: ticket.sequence,
		})
	}
	sort.Slice(snap.Tickets, func(i, j int) bool { return snap.Tickets[i].TicketID < snap.Tickets[j].TicketID })
	var buf bytes.Buffer
	buf.WriteString(snapshotMagic)
	if err := gob.NewEncoder(&buf).Encode(snap); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Restore replaces the whole arena with an opaque snapshot. A malformed
// snapshot is rejected without changing the current arena.
func (a *Arena) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(data) < len(snapshotMagic) || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	var snap arenaSnapshot
	if err := gob.NewDecoder(bytes.NewReader(data[len(snapshotMagic):])).Decode(&snap); err != nil {
		return ErrBadSnapshot
	}
	if !validArenaConfig(snap.Config) || snap.Season == 0 {
		return ErrBadSnapshot
	}
	players := make(map[string]*ratingState, len(snap.Players))
	active, archived := 0, 0
	maxSeq := snap.Seq
	for _, p := range snap.Players {
		if p.PlayerID == "" || p.Season == 0 || p.Season > snap.Season {
			return ErrBadSnapshot
		}
		if _, dup := players[p.PlayerID]; dup {
			return ErrBadSnapshot
		}
		players[p.PlayerID] = &ratingState{
			playerID: p.PlayerID,
			rating:   p.Rating,
			wins:     p.Wins,
			losses:   p.Losses,
			season:   p.Season,
			sequence: p.Sequence,
		}
		if p.Season == snap.Season {
			active++
		} else {
			archived++
		}
		if p.Sequence > maxSeq {
			maxSeq = p.Sequence
		}
	}
	tickets := make(map[string]*ticketState, len(snap.Tickets))
	for _, t := range snap.Tickets {
		if t.TicketID == "" || t.Season == 0 || t.Season > snap.Season {
			return ErrBadSnapshot
		}
		if _, dup := tickets[t.TicketID]; dup {
			return ErrBadSnapshot
		}
		tickets[t.TicketID] = &ticketState{
			ticketID: t.TicketID,
			playerID: t.PlayerID,
			season:   t.Season,
			sequence: t.Sequence,
		}
		if t.Sequence > maxSeq {
			maxSeq = t.Sequence
		}
	}
	if len(players) > snap.Config.MaxPlayers || len(tickets) > snap.Config.MaxMatches {
		return ErrBadSnapshot
	}
	a.cfg = snap.Config
	a.season = snap.Season
	a.seq = maxSeq
	a.players = players
	a.tickets = tickets
	a.active = active
	a.archived = archived
	a.stats = snap.Stats
	a.last = snap.Last
	a.tiers = make([]int, tierPopulation(snap.Config))
	a.order = a.order[:0]
	for _, rec := range players {
		if rec.season == a.season {
			a.order = append(a.order, rec)
			a.tierAddLocked(rec.rating, 1)
		}
	}
	sort.Slice(a.order, func(i, j int) bool { return ratingBefore(a.order[i], a.order[j]) })
	return nil
}

// snapshotMagic prefixes every exported snapshot.
const snapshotMagic = "pvp-season-rating-snapshot-v1\n"

// snapshotPlayer is the serialised form of one rating record.
type snapshotPlayer struct {
	PlayerID string
	Rating   int64
	Wins     int
	Losses   int
	Season   uint64
	Sequence uint64
}

// snapshotTicket is the serialised form of one settled match ticket.
type snapshotTicket struct {
	TicketID string
	PlayerID string
	Season   uint64
	Sequence uint64
}

// arenaSnapshot is the serialised form of the whole arena.
type arenaSnapshot struct {
	Config  ArenaConfig
	Season  uint64
	Seq     uint64
	Players []snapshotPlayer
	Tickets []snapshotTicket
	Stats   ArenaStats
	Last    CompactionStatus
}

// ratingBefore reports whether the left record ranks ahead of the right one:
// rating from high to low, ties broken by the earlier sequence.
func ratingBefore(left, right *ratingState) bool {
	if left.rating != right.rating {
		return left.rating > right.rating
	}
	return left.sequence < right.sequence
}

// registerLocked enters or reactivates one player at the placement rating.
// The caller holds the lock and has already validated the registration.
func (a *Arena) registerLocked(playerID string) PlayerRecord {
	rec, ok := a.players[playerID]
	if ok {
		a.archived--
	} else {
		rec = &ratingState{playerID: playerID}
		a.players[playerID] = rec
	}
	a.seq++
	rec.rating = a.cfg.PlacementRating
	rec.wins = 0
	rec.losses = 0
	rec.season = a.season
	rec.sequence = a.seq
	a.active++
	a.tierAddLocked(rec.rating, 1)
	a.orderInsertLocked(rec)
	a.stats.Registrations++
	a.noteTopRatingLocked(rec.rating)
	return a.recordViewLocked(rec)
}

// settleLocked applies one match result. The caller holds the lock.
func (a *Arena) settleLocked(settlement MatchSettlement) (SettleResult, error) {
	if settlement.TicketID == "" || settlement.PlayerID == "" {
		return SettleResult{}, ErrInvalidArgument
	}
	rec, ok := a.players[settlement.PlayerID]
	if !ok {
		return SettleResult{}, ErrPlayerNotFound
	}
	if rec.season != a.season {
		return SettleResult{}, ErrSeasonStale
	}
	if _, consumed := a.tickets[settlement.TicketID]; consumed {
		return SettleResult{}, ErrTicketConsumed
	}
	if len(a.tickets) >= a.cfg.MaxMatches {
		return SettleResult{}, ErrTicketCapacity
	}
	delta := a.cfg.WinDelta
	if !settlement.Won {
		delta = -a.cfg.LossDelta
	}
	raw := rec.rating + delta
	clamped := false
	rating := raw
	if rating < a.cfg.MinRating {
		rating = a.cfg.MinRating
		clamped = true
	}
	if rating > a.cfg.MaxRating {
		rating = a.cfg.MaxRating
		clamped = true
	}
	a.orderRemoveLocked(rec)
	a.tierAddLocked(rec.rating, -1)
	rec.rating = rating
	if settlement.Won {
		rec.wins++
	} else {
		rec.losses++
	}
	a.seq++
	rec.sequence = a.seq
	a.tierAddLocked(rec.rating, 1)
	a.orderInsertLocked(rec)
	a.tickets[settlement.TicketID] = &ticketState{
		ticketID: settlement.TicketID,
		playerID: settlement.PlayerID,
		season:   a.season,
		sequence: rec.sequence,
	}
	a.stats.Settlements++
	a.noteTopRatingLocked(rating)
	return SettleResult{
		TicketID: settlement.TicketID,
		PlayerID: settlement.PlayerID,
		Rating:   rating,
		Won:      settlement.Won,
		Season:   a.season,
		Sequence: rec.sequence,
		Clamped:  clamped,
	}, nil
}

// recordViewLocked exposes one stored record. The caller holds the lock.
func (a *Arena) recordViewLocked(rec *ratingState) PlayerRecord {
	state := RatingActive
	if rec.season != a.season {
		state = RatingArchived
	}
	return PlayerRecord{
		PlayerID: rec.playerID,
		Rating:   rec.rating,
		Wins:     rec.wins,
		Losses:   rec.losses,
		Season:   rec.season,
		State:    state,
		Sequence: rec.sequence,
	}
}

// statsLocked reports the counters with the derived population fields filled
// in. The caller holds the lock.
func (a *Arena) statsLocked() ArenaStats {
	stats := a.stats
	stats.Players = len(a.players)
	stats.Active = a.active
	stats.Archived = a.archived
	stats.Matches = len(a.tickets)
	stats.Season = a.season
	return stats
}

// noteTopRatingLocked keeps the highest rating ever reached. The caller holds
// the lock.
func (a *Arena) noteTopRatingLocked(rating int64) {
	if rating > a.stats.TopRating {
		a.stats.TopRating = rating
	}
}

// tierAddLocked adjusts the population of the tier one rating falls into. The
// caller holds the lock.
func (a *Arena) tierAddLocked(rating int64, delta int) {
	if len(a.tiers) == 0 {
		return
	}
	tier := 1
	if a.cfg.TierWidth > 0 && rating > a.cfg.MinRating {
		tier = int((rating-a.cfg.MinRating)/a.cfg.TierWidth) + 1
	}
	if tier < 1 {
		tier = 1
	}
	if tier > len(a.tiers) {
		tier = len(a.tiers)
	}
	a.tiers[tier-1] += delta
}

// rebuildTierIndexLocked recomputes the tier population from the active
// records. The caller holds the lock.
func (a *Arena) rebuildTierIndexLocked() {
	a.tiers = make([]int, tierPopulation(a.cfg))
	for _, rec := range a.players {
		if rec.season == a.season {
			a.tierAddLocked(rec.rating, 1)
		}
	}
}

// orderInsertLocked places one active record into the rank order. The caller
// holds the lock.
func (a *Arena) orderInsertLocked(rec *ratingState) {
	i := sort.Search(len(a.order), func(i int) bool {
		return !ratingBefore(a.order[i], rec)
	})
	a.order = append(a.order, nil)
	copy(a.order[i+1:], a.order[i:])
	a.order[i] = rec
}

// orderRemoveLocked drops one active record from the rank order. The caller
// holds the lock.
func (a *Arena) orderRemoveLocked(rec *ratingState) {
	i := a.orderIndexLocked(rec)
	if i < len(a.order) && a.order[i] == rec {
		copy(a.order[i:], a.order[i+1:])
		a.order[len(a.order)-1] = nil
		a.order = a.order[:len(a.order)-1]
	}
}

// orderIndexLocked locates one active record inside the rank order. The
// caller holds the lock.
func (a *Arena) orderIndexLocked(rec *ratingState) int {
	return sort.Search(len(a.order), func(i int) bool {
		return !ratingBefore(a.order[i], rec)
	})
}

// validArenaConfig reports whether the bounds are usable.
func validArenaConfig(cfg ArenaConfig) bool {
	return cfg.MaxPlayers > 0 &&
		cfg.MaxMatches > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.MaxBatch <= cfg.MaxPlayers &&
		cfg.MinRating >= 0 &&
		cfg.MaxRating > cfg.MinRating &&
		cfg.PlacementRating >= cfg.MinRating &&
		cfg.PlacementRating <= cfg.MaxRating &&
		cfg.WinDelta > 0 &&
		cfg.LossDelta > 0 &&
		cfg.TierWidth > 0 &&
		cfg.MaxTop > 0 &&
		cfg.MaxTop <= cfg.MaxPlayers
}

// tierRange returns the tier, floor and ceiling of one rating.
func tierRange(cfg ArenaConfig, rating int64) (int, int64, int64) {
	tier := int((rating-cfg.MinRating)/cfg.TierWidth) + 1
	floor := cfg.MinRating + int64(tier-1)*cfg.TierWidth
	ceiling := floor + cfg.TierWidth - 1
	if ceiling > cfg.MaxRating {
		ceiling = cfg.MaxRating
	}
	return tier, floor, ceiling
}

// tierPopulation reports how many tiers the configured rating range covers.
func tierPopulation(cfg ArenaConfig) int {
	return int((cfg.MaxRating-cfg.MinRating)/cfg.TierWidth) + 1
}
