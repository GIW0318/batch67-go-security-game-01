package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// Errors reported by the achievement share card ledger.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrPlayerExists       = errors.New("player already registered")
	ErrPlayerMissing      = errors.New("player not found")
	ErrPlayerLimit        = errors.New("player budget reached")
	ErrAchievementExists  = errors.New("achievement already defined")
	ErrAchievementMissing = errors.New("achievement not found")
	ErrAchievementLimit   = errors.New("achievement budget reached")
	ErrUnlockExists       = errors.New("achievement already unlocked")
	ErrUnlockMissing      = errors.New("achievement is not unlocked")
	ErrUnlockLimit        = errors.New("unlock budget reached")
	ErrCardExists         = errors.New("share card already created")
	ErrCardMissing        = errors.New("share card not found")
	ErrCardLimit          = errors.New("share card budget reached")
	ErrCardExpired        = errors.New("share card has expired")
	ErrAlreadyClaimed     = errors.New("share card reward already claimed")
	ErrOwnCard            = errors.New("a player cannot claim their own share card")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Share card states kept by the ledger.
const (
	CardActive  = "active"
	CardClaimed = "claimed"
	CardExpired = "expired"
)

const shareCardSnapshotVersion = 1

// Config bounds one achievement share card ledger.
type Config struct {
	// MaxPlayers caps the registered players.
	MaxPlayers int
	// MaxAchievements caps the achievement definitions.
	MaxAchievements int
	// MaxUnlocks caps the unlock records.
	MaxUnlocks int
	// MaxCards caps the live share cards.
	MaxCards int
	// ExpireBudget caps the active cards one expiry pass may inspect.
	ExpireBudget int
	// CompactBudget caps the expired cards one compaction pass may remove.
	CompactBudget int
}

// AchievementDef is one global achievement definition with a fixed claim
// reward. Sequence is the registration sequence.
type AchievementDef struct {
	AchievementID string
	Name          string
	Reward        int64
	Sequence      uint64
}

// Player is the externally visible state of one registered player. Sequence is
// the registration sequence.
type Player struct {
	PlayerID   string
	Unlocks    int
	Cards      int
	Claimed    int
	OwnClaimed int
	Sequence   uint64
}

// Unlock records that one player unlocked one achievement. Sequence is the
// unlock sequence.
type Unlock struct {
	PlayerID      string
	AchievementID string
	Sequence      uint64
}

// ShareCard is one share card created from one unlocked achievement. Sequence
// is the creation sequence and ClaimSequence is the claim sequence once the
// reward is claimed.
type ShareCard struct {
	CardID        string
	PlayerID      string
	AchievementID string
	State         string
	Sequence      uint64
	ClaimSequence uint64
}

// ClaimRecord is one immutable share card reward claim. Sequence is the claim
// sequence.
type ClaimRecord struct {
	CardID        string
	PlayerID      string
	AchievementID string
	ClaimerID     string
	Amount        int64
	Sequence      uint64
}

// ExpireReport is the outcome of one bounded expiry pass.
type ExpireReport struct {
	Examined   int
	Expired    int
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

// ShareCardStats counts the activity of one share card ledger.
type ShareCardStats struct {
	Players      int
	Achievements int
	Unlocks      int
	Cards        int
	Active       int
	Claimed      int
	Expired      int
	ClaimsTotal  int64
	AmountPaid   int64
	Rejected     int64
	Reclaimed    int64
	Generation   uint64
	Sequence     uint64
}

// playerState is one player plus the unlock, card and claim indexes they own.
type playerState struct {
	info        Player
	unlocks     map[string]*unlockState
	unlockOrder []*unlockState
	cardHead    *cardState
	cardTail    *cardState
	claims      []*claimState
	activeCards int
}

// achievementState is one achievement definition.
type achievementState struct {
	def AchievementDef
}

// unlockState is one unlock record.
type unlockState struct {
	record Unlock
}

// cardState is one share card plus its ownership and queue bindings. A card is
// in either the active queue or the expired queue, never both, so one pair of
// queue links is sufficient.
type cardState struct {
	card  ShareCard
	owner *playerState

	ownerPrev *cardState
	ownerNext *cardState

	allPrev *cardState
	allNext *cardState

	queuePrev *cardState
	queueNext *cardState
}

// claimState is one immutable claim record.
type claimState struct {
	record ClaimRecord
}

type unlockKey struct {
	playerID      string
	achievementID string
}

// AchievementShareCard couples the share card ledger with the claim index over
// one shared sequence, player, unlock and card budgets and generation.
type AchievementShareCard struct {
	cfg Config

	mu         sync.Mutex
	generation uint64
	sequence   uint64

	players     map[string]*playerState
	playerOrder []string

	achievements     map[string]*achievementState
	achievementOrder []string

	unlockOrder []*unlockState

	cards        map[string]*cardState
	cardHead     *cardState
	cardTail     *cardState
	activeHead   *cardState
	activeTail   *cardState
	expiredHead  *cardState
	expiredTail  *cardState
	cardOfUnlock map[unlockKey]*cardState

	claimByCard map[string]*claimState
	claimOrder  []*claimState

	lastCompact CompactionReport
	stats       ShareCardStats
}

// NewAchievementShareCard builds an empty ledger with the given bounds. The
// ledger starts at generation 1 and sequence 0.
func NewAchievementShareCard(cfg Config) *AchievementShareCard {
	return &AchievementShareCard{
		cfg:          cfg,
		generation:   1,
		players:      make(map[string]*playerState),
		achievements: make(map[string]*achievementState),
		cards:        make(map[string]*cardState),
		cardOfUnlock: make(map[unlockKey]*cardState),
		claimByCard:  make(map[string]*claimState),
		stats:        ShareCardStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (c *AchievementShareCard) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds and advances the generation while keeping every
// player, achievement, unlock, card and claim. Invalid bounds are rejected
// unchanged.
func (c *AchievementShareCard) Configure(cfg Config) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validShareCardConfig(cfg) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.generation++
	c.stats.Generation = c.generation
	return nil
}

// Generation reports the current configuration generation.
func (c *AchievementShareCard) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Sequence reports the latest accepted event sequence.
func (c *AchievementShareCard) Sequence() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sequence
}

// RegisterPlayer registers one player. The identifier must be set, must be new
// and the player budget must have room. Registration advances the sequence.
func (c *AchievementShareCard) RegisterPlayer(playerID string) (Player, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if playerID == "" {
		c.stats.Rejected++
		return Player{}, ErrInvalidArgument
	}
	if _, ok := c.players[playerID]; ok {
		c.stats.Rejected++
		return Player{}, ErrPlayerExists
	}
	if len(c.players) >= c.cfg.MaxPlayers {
		c.stats.Rejected++
		return Player{}, ErrPlayerLimit
	}
	c.sequence++
	info := Player{PlayerID: playerID, Sequence: c.sequence}
	p := &playerState{info: info, unlocks: make(map[string]*unlockState)}
	c.players[playerID] = p
	c.playerOrder = append(c.playerOrder, playerID)
	c.stats.Players++
	c.stats.Sequence = c.sequence
	return info, nil
}

// Player reports one registered player.
func (c *AchievementShareCard) Player(playerID string) (Player, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[playerID]
	if !ok {
		return Player{}, false
	}
	return p.info, true
}

// Players reports every registered player in registration order.
func (c *AchievementShareCard) Players() []Player {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Player, 0, len(c.playerOrder))
	for _, playerID := range c.playerOrder {
		if p, ok := c.players[playerID]; ok {
			out = append(out, p.info)
		}
	}
	return out
}

// RegisterAchievement registers one achievement definition. The identifier and
// name must be set, the reward must be positive, the identifier must be new and
// the achievement budget must have room. Registration advances the sequence.
func (c *AchievementShareCard) RegisterAchievement(def AchievementDef) (AchievementDef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if def.AchievementID == "" || def.Name == "" || def.Reward <= 0 {
		c.stats.Rejected++
		return AchievementDef{}, ErrInvalidArgument
	}
	if _, ok := c.achievements[def.AchievementID]; ok {
		c.stats.Rejected++
		return AchievementDef{}, ErrAchievementExists
	}
	if len(c.achievements) >= c.cfg.MaxAchievements {
		c.stats.Rejected++
		return AchievementDef{}, ErrAchievementLimit
	}
	c.sequence++
	def.Sequence = c.sequence
	c.achievements[def.AchievementID] = &achievementState{def: def}
	c.achievementOrder = append(c.achievementOrder, def.AchievementID)
	c.stats.Achievements++
	c.stats.Sequence = c.sequence
	return def, nil
}

// Achievement reports one achievement definition.
func (c *AchievementShareCard) Achievement(achievementID string) (AchievementDef, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.achievements[achievementID]
	if !ok {
		return AchievementDef{}, false
	}
	return a.def, true
}

// Achievements reports every achievement definition in registration order.
func (c *AchievementShareCard) Achievements() []AchievementDef {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]AchievementDef, 0, len(c.achievementOrder))
	for _, achievementID := range c.achievementOrder {
		if a, ok := c.achievements[achievementID]; ok {
			out = append(out, a.def)
		}
	}
	return out
}

// Unlock records one player achievement unlock. Both identifiers must be set
// and registered, the player may unlock one achievement only once and the
// unlock budget must have room. Unlocking advances the sequence.
func (c *AchievementShareCard) Unlock(playerID, achievementID string) (Unlock, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if playerID == "" || achievementID == "" {
		c.stats.Rejected++
		return Unlock{}, ErrInvalidArgument
	}
	p, ok := c.players[playerID]
	if !ok {
		c.stats.Rejected++
		return Unlock{}, ErrPlayerMissing
	}
	if _, ok := c.achievements[achievementID]; !ok {
		c.stats.Rejected++
		return Unlock{}, ErrAchievementMissing
	}
	if _, ok := p.unlocks[achievementID]; ok {
		c.stats.Rejected++
		return Unlock{}, ErrUnlockExists
	}
	if c.stats.Unlocks >= c.cfg.MaxUnlocks {
		c.stats.Rejected++
		return Unlock{}, ErrUnlockLimit
	}
	c.sequence++
	record := Unlock{PlayerID: playerID, AchievementID: achievementID, Sequence: c.sequence}
	u := &unlockState{record: record}
	p.unlocks[achievementID] = u
	p.unlockOrder = append(p.unlockOrder, u)
	p.info.Unlocks++
	c.unlockOrder = append(c.unlockOrder, u)
	c.stats.Unlocks++
	c.stats.Sequence = c.sequence
	return record, nil
}

// Unlocked reports the unlock records of one player in unlock order.
func (c *AchievementShareCard) Unlocked(playerID string) []Unlock {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[playerID]
	if !ok {
		return nil
	}
	out := make([]Unlock, 0, len(p.unlockOrder))
	for _, u := range p.unlockOrder {
		out = append(out, u.record)
	}
	return out
}

// IsUnlocked reports whether one player unlocked one achievement.
func (c *AchievementShareCard) IsUnlocked(playerID, achievementID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[playerID]
	if !ok {
		return false
	}
	_, ok = p.unlocks[achievementID]
	return ok
}

// UnlockCount reports how many achievements one player unlocked.
func (c *AchievementShareCard) UnlockCount(playerID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[playerID]
	if !ok {
		return 0
	}
	return len(p.unlocks)
}

// CreateCard creates one active share card from one unlocked achievement. The
// card identifier must be new and set, the player and achievement must be
// registered, the achievement must be unlocked, the player may hold one card per
// unlocked achievement and the card budget must have room. Creating a card
// advances the sequence.
func (c *AchievementShareCard) CreateCard(cardID, playerID, achievementID string) (ShareCard, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cardID == "" || playerID == "" || achievementID == "" {
		c.stats.Rejected++
		return ShareCard{}, ErrInvalidArgument
	}
	p, ok := c.players[playerID]
	if !ok {
		c.stats.Rejected++
		return ShareCard{}, ErrPlayerMissing
	}
	if _, ok := c.achievements[achievementID]; !ok {
		c.stats.Rejected++
		return ShareCard{}, ErrAchievementMissing
	}
	if _, ok := c.cards[cardID]; ok {
		c.stats.Rejected++
		return ShareCard{}, ErrCardExists
	}
	key := unlockKey{playerID: playerID, achievementID: achievementID}
	if _, ok := c.cardOfUnlock[key]; ok {
		c.stats.Rejected++
		return ShareCard{}, ErrCardExists
	}
	if _, ok := p.unlocks[achievementID]; !ok {
		c.stats.Rejected++
		return ShareCard{}, ErrUnlockMissing
	}
	if len(c.cards) >= c.cfg.MaxCards {
		c.stats.Rejected++
		return ShareCard{}, ErrCardLimit
	}
	c.sequence++
	card := ShareCard{
		CardID:        cardID,
		PlayerID:      playerID,
		AchievementID: achievementID,
		State:         CardActive,
		Sequence:      c.sequence,
	}
	cs := &cardState{card: card, owner: p}
	c.cards[cardID] = cs
	c.cardOfUnlock[key] = cs
	c.appendOwnerCard(p, cs)
	c.appendAllCard(cs)
	c.appendActiveCard(cs)
	p.info.Cards++
	p.activeCards++
	c.stats.Cards++
	c.stats.Active++
	c.stats.Sequence = c.sequence
	return card, nil
}

// Card reports one share card, expired cards included until compaction.
func (c *AchievementShareCard) Card(cardID string) (ShareCard, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cs, ok := c.cards[cardID]
	if !ok {
		return ShareCard{}, false
	}
	return cs.card, true
}

// CardsOf reports the live cards of one player in creation order.
func (c *AchievementShareCard) CardsOf(playerID string) []ShareCard {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[playerID]
	if !ok {
		return nil
	}
	out := make([]ShareCard, 0, p.info.Cards)
	for cs := p.cardHead; cs != nil; cs = cs.ownerNext {
		out = append(out, cs.card)
	}
	return out
}

// PlayerCard reports the live card of one player for one unlocked achievement.
func (c *AchievementShareCard) PlayerCard(playerID, achievementID string) (ShareCard, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cs, ok := c.cardOfUnlock[unlockKey{playerID: playerID, achievementID: achievementID}]
	if !ok {
		return ShareCard{}, false
	}
	return cs.card, true
}

// Claim pays the reward of one active share card to one registered claimer
// exactly once. The claimer must differ from the card owner; a claimed, expired
// or unknown card is rejected. An accepted claim appends one immutable record,
// moves the card to claimed, advances the owner and claimer counters and
// advances the sequence.
func (c *AchievementShareCard) Claim(cardID, claimerID string) (ClaimRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cardID == "" || claimerID == "" {
		c.stats.Rejected++
		return ClaimRecord{}, ErrInvalidArgument
	}
	cs, ok := c.cards[cardID]
	if !ok {
		c.stats.Rejected++
		return ClaimRecord{}, ErrCardMissing
	}
	claimer, ok := c.players[claimerID]
	if !ok {
		c.stats.Rejected++
		return ClaimRecord{}, ErrPlayerMissing
	}
	if cs.owner.info.PlayerID == claimerID {
		c.stats.Rejected++
		return ClaimRecord{}, ErrOwnCard
	}
	switch cs.card.State {
	case CardClaimed:
		c.stats.Rejected++
		return ClaimRecord{}, ErrAlreadyClaimed
	case CardExpired:
		c.stats.Rejected++
		return ClaimRecord{}, ErrCardExpired
	case CardActive:
		// Continue below.
	default:
		c.stats.Rejected++
		return ClaimRecord{}, ErrCardMissing
	}
	achievement, ok := c.achievements[cs.card.AchievementID]
	if !ok {
		c.stats.Rejected++
		return ClaimRecord{}, ErrAchievementMissing
	}
	c.sequence++
	record := ClaimRecord{
		CardID:        cs.card.CardID,
		PlayerID:      cs.card.PlayerID,
		AchievementID: cs.card.AchievementID,
		ClaimerID:     claimerID,
		Amount:        achievement.def.Reward,
		Sequence:      c.sequence,
	}
	claim := &claimState{record: record}
	c.claimByCard[cardID] = claim
	c.claimOrder = append(c.claimOrder, claim)
	claimer.claims = append(claimer.claims, claim)

	c.removeActiveCard(cs)
	cs.card.State = CardClaimed
	cs.card.ClaimSequence = c.sequence
	cs.owner.activeCards--
	cs.owner.info.OwnClaimed++
	claimer.info.Claimed++
	c.stats.Active--
	c.stats.Claimed++
	c.stats.ClaimsTotal++
	c.stats.AmountPaid += record.Amount
	c.stats.Sequence = c.sequence
	return record, nil
}

// ClaimOf reports the claim record of one card.
func (c *AchievementShareCard) ClaimOf(cardID string) (ClaimRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	claim, ok := c.claimByCard[cardID]
	if !ok {
		return ClaimRecord{}, false
	}
	return claim.record, true
}

// ClaimsOf reports the claim records of one claimer in claim order.
func (c *AchievementShareCard) ClaimsOf(claimerID string) []ClaimRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[claimerID]
	if !ok {
		return nil
	}
	out := make([]ClaimRecord, 0, len(p.claims))
	for _, claim := range p.claims {
		out = append(out, claim.record)
	}
	return out
}

// CardClaimCount reports how many cards of one owner were claimed.
func (c *AchievementShareCard) CardClaimCount(playerID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[playerID]
	if !ok {
		return 0
	}
	return p.info.OwnClaimed
}

// ClaimedByCount reports how many cards one claimer claimed.
func (c *AchievementShareCard) ClaimedByCount(claimerID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[claimerID]
	if !ok {
		return 0
	}
	return p.info.Claimed
}

// ActiveCards reports how many active cards one player holds.
func (c *AchievementShareCard) ActiveCards(playerID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[playerID]
	if !ok {
		return 0
	}
	return p.activeCards
}

// ExpireBefore expires active cards created at or before the given sequence,
// inspecting at most ExpireBudget active cards in creation order. A zero
// sequence is rejected. Claimed cards are not affected.
func (c *AchievementShareCard) ExpireBefore(sequence uint64) (ExpireReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sequence == 0 {
		c.stats.Rejected++
		return ExpireReport{}, ErrInvalidArgument
	}
	examined := 0
	expired := 0
	for examined < c.cfg.ExpireBudget && c.activeHead != nil && c.activeHead.card.Sequence <= sequence {
		cs := c.activeHead
		c.removeActiveCard(cs)
		cs.card.State = CardExpired
		c.appendExpiredCard(cs)
		if cs.owner != nil {
			cs.owner.activeCards--
		}
		c.stats.Active--
		c.stats.Expired++
		examined++
		expired++
	}
	return ExpireReport{
		Examined:   examined,
		Expired:    expired,
		Remaining:  c.stats.Active,
		BudgetLeft: c.cfg.ExpireBudget - examined,
		Generation: c.generation,
	}, nil
}

// Compact removes expired cards up to CompactBudget per pass, oldest first.
// Removing an expired card releases its identifier and its slot for the owning
// unlock; claim records and claimed cards are preserved.
func (c *AchievementShareCard) Compact() (CompactionReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	removed := 0
	for removed < c.cfg.CompactBudget && c.expiredHead != nil {
		cs := c.expiredHead
		c.removeExpiredCard(cs)
		c.removeOwnerCard(cs)
		c.removeAllCard(cs)
		delete(c.cards, cs.card.CardID)
		delete(c.cardOfUnlock, unlockKey{playerID: cs.card.PlayerID, achievementID: cs.card.AchievementID})
		if cs.owner != nil {
			cs.owner.info.Cards--
		}
		c.stats.Cards--
		c.stats.Expired--
		c.stats.Reclaimed++
		removed++
	}
	report := CompactionReport{
		Removed:    removed,
		Remaining:  c.stats.Cards,
		Generation: c.generation,
	}
	c.lastCompact = report
	return report, nil
}

// LastCompact reports the outcome of the latest compaction pass.
func (c *AchievementShareCard) LastCompact() CompactionReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastCompact
}

// Stats reports the counters of the share card and claim ledgers.
func (c *AchievementShareCard) Stats() ShareCardStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Generation = c.generation
	stats.Sequence = c.sequence
	return stats
}

// playerSnapshot is the serialized form of one player.
type playerSnapshot struct {
	Info    Player
	Unlocks []string
	Cards   []string
	Claims  []string
}

// achievementSnapshot is the serialized form of one achievement definition.
type achievementSnapshot struct {
	Def   AchievementDef
	Cards []string
}

// unlockSnapshot is the serialized form of one unlock record.
type unlockSnapshot struct {
	Record Unlock
}

// cardSnapshot is the serialized form of one share card.
type cardSnapshot struct {
	Card ShareCard
}

// claimSnapshot is the serialized form of one claim record.
type claimSnapshot struct {
	Record ClaimRecord
}

// shareCardSnapshotPayload is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the unlock or claim indexes directly.
type shareCardSnapshotPayload struct {
	Version      int
	Config       Config
	Generation   uint64
	Sequence     uint64
	Players      []playerSnapshot
	Achievements []achievementSnapshot
	Unlocks      []unlockSnapshot
	Cards        []cardSnapshot
	Claims       []claimSnapshot
	LastCompact  CompactionReport
	Stats        ShareCardStats
}

// Snapshot exports players, achievements, unlocks, cards, claims and counters
// as opaque bytes. The derived indexes are not trusted on restore; they are
// rebuilt from the card and claim facts.
func (c *AchievementShareCard) Snapshot() ([]byte, error) {
	c.mu.Lock()
	payload := c.snapshotPayloadLocked()
	c.mu.Unlock()
	return json.Marshal(payload)
}

// Restore replaces the whole ledger with an opaque snapshot atomically. A
// malformed snapshot is rejected without changing the current ledger.
func (c *AchievementShareCard) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload shareCardSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildShareCardFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}
	c.mu.Lock()
	c.cfg = restored.cfg
	c.generation = restored.generation
	c.sequence = restored.sequence
	c.players = restored.players
	c.playerOrder = restored.playerOrder
	c.achievements = restored.achievements
	c.achievementOrder = restored.achievementOrder
	c.unlockOrder = restored.unlockOrder
	c.cards = restored.cards
	c.cardHead = restored.cardHead
	c.cardTail = restored.cardTail
	c.activeHead = restored.activeHead
	c.activeTail = restored.activeTail
	c.expiredHead = restored.expiredHead
	c.expiredTail = restored.expiredTail
	c.cardOfUnlock = restored.cardOfUnlock
	c.claimByCard = restored.claimByCard
	c.claimOrder = restored.claimOrder
	c.lastCompact = restored.lastCompact
	c.stats = restored.stats
	c.mu.Unlock()
	return nil
}

func (c *AchievementShareCard) snapshotPayloadLocked() shareCardSnapshotPayload {
	payload := shareCardSnapshotPayload{
		Version:     shareCardSnapshotVersion,
		Config:      c.cfg,
		Generation:  c.generation,
		Sequence:    c.sequence,
		LastCompact: c.lastCompact,
		Stats:       c.stats,
	}
	payload.Stats.Generation = c.generation
	payload.Stats.Sequence = c.sequence

	achievementCards := make(map[string][]string, len(c.achievementOrder))
	for _, achievementID := range c.achievementOrder {
		achievementCards[achievementID] = nil
	}
	for cs := c.cardHead; cs != nil; cs = cs.allNext {
		achievementCards[cs.card.AchievementID] = append(achievementCards[cs.card.AchievementID], cs.card.CardID)
	}

	payload.Players = make([]playerSnapshot, 0, len(c.playerOrder))
	for _, playerID := range c.playerOrder {
		p, ok := c.players[playerID]
		if !ok {
			continue
		}
		player := playerSnapshot{Info: p.info}
		player.Unlocks = make([]string, 0, len(p.unlockOrder))
		for _, u := range p.unlockOrder {
			player.Unlocks = append(player.Unlocks, u.record.AchievementID)
		}
		for cs := p.cardHead; cs != nil; cs = cs.ownerNext {
			player.Cards = append(player.Cards, cs.card.CardID)
		}
		player.Claims = make([]string, 0, len(p.claims))
		for _, claim := range p.claims {
			player.Claims = append(player.Claims, claim.record.CardID)
		}
		payload.Players = append(payload.Players, player)
	}

	payload.Achievements = make([]achievementSnapshot, 0, len(c.achievementOrder))
	for _, achievementID := range c.achievementOrder {
		a, ok := c.achievements[achievementID]
		if !ok {
			continue
		}
		payload.Achievements = append(payload.Achievements, achievementSnapshot{
			Def:   a.def,
			Cards: achievementCards[achievementID],
		})
	}

	payload.Unlocks = make([]unlockSnapshot, 0, len(c.unlockOrder))
	for _, u := range c.unlockOrder {
		payload.Unlocks = append(payload.Unlocks, unlockSnapshot{Record: u.record})
	}

	payload.Cards = make([]cardSnapshot, 0, len(c.cards))
	for cs := c.cardHead; cs != nil; cs = cs.allNext {
		payload.Cards = append(payload.Cards, cardSnapshot{Card: cs.card})
	}

	payload.Claims = make([]claimSnapshot, 0, len(c.claimOrder))
	for _, claim := range c.claimOrder {
		payload.Claims = append(payload.Claims, claimSnapshot{Record: claim.record})
	}
	return payload
}

// validShareCardConfig reports whether the bounds are usable.
func validShareCardConfig(cfg Config) bool {
	return cfg.MaxPlayers > 0 &&
		cfg.MaxAchievements > 0 &&
		cfg.MaxUnlocks > 0 &&
		cfg.MaxCards > 0 &&
		cfg.ExpireBudget > 0 &&
		cfg.CompactBudget > 0
}

func buildShareCardFromSnapshot(payload shareCardSnapshotPayload) (*AchievementShareCard, error) {
	if payload.Version != shareCardSnapshotVersion ||
		!validShareCardConfig(payload.Config) ||
		payload.Generation == 0 ||
		payload.Stats.Generation != payload.Generation ||
		payload.Stats.Sequence != payload.Sequence ||
		payload.Stats.Rejected < 0 ||
		payload.Stats.Reclaimed < 0 {
		return nil, ErrBadSnapshot
	}

	c := NewAchievementShareCard(payload.Config)
	c.generation = payload.Generation
	c.sequence = payload.Sequence
	c.stats = ShareCardStats{
		Rejected:   payload.Stats.Rejected,
		Reclaimed:  payload.Stats.Reclaimed,
		Generation: payload.Generation,
		Sequence:   payload.Sequence,
	}
	c.lastCompact = payload.LastCompact

	sectionSequences := make(map[uint64]string)
	playerUnlocks := make(map[string][]string)
	playerCards := make(map[string][]string)
	playerClaims := make(map[string][]string)
	achievementCards := make(map[string][]string)

	for i, snapshot := range payload.Players {
		info := snapshot.Info
		if info.PlayerID == "" || info.Sequence == 0 || info.Sequence > payload.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, err := addEventSequence(sectionSequences, info.Sequence, "player"); err != nil {
			return nil, err
		}
		if _, exists := c.players[info.PlayerID]; exists {
			return nil, ErrBadSnapshot
		}
		if i > 0 && payload.Players[i-1].Info.Sequence >= info.Sequence {
			return nil, ErrBadSnapshot
		}
		info.Unlocks = 0
		info.Cards = 0
		info.Claimed = 0
		info.OwnClaimed = 0
		p := &playerState{info: info, unlocks: make(map[string]*unlockState)}
		c.players[info.PlayerID] = p
		c.playerOrder = append(c.playerOrder, info.PlayerID)
		playerUnlocks[info.PlayerID] = snapshot.Unlocks
		playerCards[info.PlayerID] = snapshot.Cards
		playerClaims[info.PlayerID] = snapshot.Claims
	}

	for i, snapshot := range payload.Achievements {
		def := snapshot.Def
		if def.AchievementID == "" || def.Name == "" || def.Reward <= 0 || def.Sequence == 0 || def.Sequence > payload.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, err := addEventSequence(sectionSequences, def.Sequence, "achievement"); err != nil {
			return nil, err
		}
		if _, exists := c.achievements[def.AchievementID]; exists {
			return nil, ErrBadSnapshot
		}
		if i > 0 && payload.Achievements[i-1].Def.Sequence >= def.Sequence {
			return nil, ErrBadSnapshot
		}
		c.achievements[def.AchievementID] = &achievementState{def: def}
		c.achievementOrder = append(c.achievementOrder, def.AchievementID)
		achievementCards[def.AchievementID] = nil
	}

	for i, snapshot := range payload.Unlocks {
		record := snapshot.Record
		if record.PlayerID == "" || record.AchievementID == "" || record.Sequence == 0 || record.Sequence > payload.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, err := addEventSequence(sectionSequences, record.Sequence, "unlock"); err != nil {
			return nil, err
		}
		if i > 0 && payload.Unlocks[i-1].Record.Sequence >= record.Sequence {
			return nil, ErrBadSnapshot
		}
		p, ok := c.players[record.PlayerID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := c.achievements[record.AchievementID]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, exists := p.unlocks[record.AchievementID]; exists {
			return nil, ErrBadSnapshot
		}
		u := &unlockState{record: record}
		p.unlocks[record.AchievementID] = u
		p.unlockOrder = append(p.unlockOrder, u)
		p.info.Unlocks++
		c.unlockOrder = append(c.unlockOrder, u)
	}

	cardSequences := make([]uint64, 0, len(payload.Cards))
	for i, snapshot := range payload.Cards {
		card := snapshot.Card
		if card.CardID == "" || card.PlayerID == "" || card.AchievementID == "" || card.Sequence == 0 || card.Sequence > payload.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, err := addEventSequence(sectionSequences, card.Sequence, "card"); err != nil {
			return nil, err
		}
		if i > 0 && cardSequences[i-1] >= card.Sequence {
			return nil, ErrBadSnapshot
		}
		cardSequences = append(cardSequences, card.Sequence)
		p, ok := c.players[card.PlayerID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := c.achievements[card.AchievementID]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := p.unlocks[card.AchievementID]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, exists := c.cards[card.CardID]; exists {
			return nil, ErrBadSnapshot
		}
		key := unlockKey{playerID: card.PlayerID, achievementID: card.AchievementID}
		if _, exists := c.cardOfUnlock[key]; exists {
			return nil, ErrBadSnapshot
		}
		switch card.State {
		case CardActive, CardExpired:
			if card.ClaimSequence != 0 {
				return nil, ErrBadSnapshot
			}
		case CardClaimed:
			if card.ClaimSequence == 0 || card.ClaimSequence > payload.Sequence {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		cs := &cardState{card: card, owner: p}
		c.cards[card.CardID] = cs
		c.cardOfUnlock[key] = cs
		c.appendOwnerCard(p, cs)
		c.appendAllCard(cs)
		p.info.Cards++
		switch card.State {
		case CardActive:
			c.appendActiveCard(cs)
			p.activeCards++
		case CardExpired:
			c.appendExpiredCard(cs)
		}
		achievementCards[card.AchievementID] = append(achievementCards[card.AchievementID], card.CardID)
		c.stats.Cards++
	}

	claimSequences := make([]uint64, 0, len(payload.Claims))
	for i, snapshot := range payload.Claims {
		record := snapshot.Record
		if record.CardID == "" || record.PlayerID == "" || record.AchievementID == "" || record.ClaimerID == "" ||
			record.Amount <= 0 || record.Sequence == 0 || record.Sequence > payload.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, err := addEventSequence(sectionSequences, record.Sequence, "claim"); err != nil {
			return nil, err
		}
		if i > 0 && claimSequences[i-1] >= record.Sequence {
			return nil, ErrBadSnapshot
		}
		claimSequences = append(claimSequences, record.Sequence)
		cs, ok := c.cards[record.CardID]
		if !ok || cs.card.State != CardClaimed {
			return nil, ErrBadSnapshot
		}
		if cs.card.PlayerID != record.PlayerID || cs.card.AchievementID != record.AchievementID ||
			cs.card.ClaimSequence != record.Sequence {
			return nil, ErrBadSnapshot
		}
		achievement, ok := c.achievements[record.AchievementID]
		if !ok || achievement.def.Reward != record.Amount {
			return nil, ErrBadSnapshot
		}
		claimer, ok := c.players[record.ClaimerID]
		if !ok || record.ClaimerID == record.PlayerID {
			return nil, ErrBadSnapshot
		}
		if _, exists := c.claimByCard[record.CardID]; exists {
			return nil, ErrBadSnapshot
		}
		claim := &claimState{record: record}
		c.claimByCard[record.CardID] = claim
		c.claimOrder = append(c.claimOrder, claim)
		claimer.claims = append(claimer.claims, claim)
		cs.owner.info.OwnClaimed++
		claimer.info.Claimed++
		c.stats.AmountPaid += record.Amount
	}

	for cardID, cs := range c.cards {
		if cs.card.State == CardClaimed {
			if _, ok := c.claimByCard[cardID]; !ok {
				return nil, ErrBadSnapshot
			}
		}
	}
	for _, p := range c.players {
		if got, want := p.info.Unlocks, len(playerUnlocks[p.info.PlayerID]); got != want {
			return nil, ErrBadSnapshot
		}
		if err := validatePlayerIndexOrder(p.info.PlayerID, playerUnlocks[p.info.PlayerID], p.unlockOrder); err != nil {
			return nil, err
		}
		if err := validatePlayerCardIndex(p.info.PlayerID, playerCards[p.info.PlayerID], p.cardHead); err != nil {
			return nil, err
		}
		if err := validatePlayerClaimIndex(p.info.PlayerID, playerClaims[p.info.PlayerID], p.claims); err != nil {
			return nil, err
		}
	}
	for _, achievementID := range c.achievementOrder {
		if err := validateAchievementCardIndex(payload.Achievements, achievementID, achievementCards[achievementID]); err != nil {
			return nil, err
		}
	}

	c.stats.Players = len(c.players)
	c.stats.Achievements = len(c.achievements)
	c.stats.Unlocks = len(c.unlockOrder)
	c.stats.Cards = len(c.cards)
	c.stats.Active = 0
	c.stats.Claimed = 0
	c.stats.Expired = 0
	for _, cs := range c.cards {
		switch cs.card.State {
		case CardActive:
			c.stats.Active++
		case CardClaimed:
			c.stats.Claimed++
		case CardExpired:
			c.stats.Expired++
		}
	}
	c.stats.ClaimsTotal = int64(len(c.claimOrder))

	if c.stats.Players != payload.Stats.Players ||
		c.stats.Achievements != payload.Stats.Achievements ||
		c.stats.Unlocks != payload.Stats.Unlocks ||
		c.stats.Cards != payload.Stats.Cards ||
		c.stats.Active != payload.Stats.Active ||
		c.stats.Claimed != payload.Stats.Claimed ||
		c.stats.Expired != payload.Stats.Expired ||
		c.stats.ClaimsTotal != payload.Stats.ClaimsTotal ||
		c.stats.AmountPaid != payload.Stats.AmountPaid {
		return nil, ErrBadSnapshot
	}
	for playerID, p := range c.players {
		for _, original := range payload.Players {
			if original.Info.PlayerID == playerID {
				if original.Info.Unlocks != p.info.Unlocks || original.Info.Cards != p.info.Cards ||
					original.Info.Claimed != p.info.Claimed || original.Info.OwnClaimed != p.info.OwnClaimed {
					return nil, ErrBadSnapshot
				}
				break
			}
		}
	}
	return c, nil
}

func addEventSequence(sequences map[uint64]string, sequence uint64, section string) (uint64, error) {
	if _, exists := sequences[sequence]; exists {
		return 0, ErrBadSnapshot
	}
	sequences[sequence] = section
	return sequence, nil
}

func validatePlayerIndexOrder(playerID string, snapshot []string, actual []*unlockState) error {
	if len(snapshot) != len(actual) {
		return ErrBadSnapshot
	}
	seen := make(map[string]struct{}, len(snapshot))
	for i, achievementID := range snapshot {
		if _, exists := seen[achievementID]; exists || actual[i].record.AchievementID != achievementID {
			return ErrBadSnapshot
		}
		seen[achievementID] = struct{}{}
	}
	return nil
}

func validatePlayerCardIndex(playerID string, snapshot []string, actual *cardState) error {
	seen := make(map[string]struct{}, len(snapshot))
	cs := actual
	for _, cardID := range snapshot {
		if cs == nil || cs.card.CardID != cardID || cs.card.PlayerID != playerID {
			return ErrBadSnapshot
		}
		if _, exists := seen[cardID]; exists {
			return ErrBadSnapshot
		}
		seen[cardID] = struct{}{}
		cs = cs.ownerNext
	}
	if cs != nil {
		return ErrBadSnapshot
	}
	return nil
}

func validatePlayerClaimIndex(playerID string, snapshot []string, actual []*claimState) error {
	if len(snapshot) != len(actual) {
		return ErrBadSnapshot
	}
	seen := make(map[string]struct{}, len(snapshot))
	for i, cardID := range snapshot {
		if _, exists := seen[cardID]; exists || actual[i].record.CardID != cardID || actual[i].record.ClaimerID != playerID {
			return ErrBadSnapshot
		}
		seen[cardID] = struct{}{}
	}
	return nil
}

func validateAchievementCardIndex(snapshots []achievementSnapshot, achievementID string, actual []string) error {
	seen := make(map[string]struct{}, len(actual))
	for _, cardID := range actual {
		if _, exists := seen[cardID]; exists {
			return ErrBadSnapshot
		}
		seen[cardID] = struct{}{}
	}
	for _, snapshot := range snapshots {
		if snapshot.Def.AchievementID != achievementID {
			continue
		}
		if len(snapshot.Cards) != len(actual) {
			return ErrBadSnapshot
		}
		for i, cardID := range snapshot.Cards {
			if actual[i] != cardID {
				return ErrBadSnapshot
			}
		}
		return nil
	}
	return ErrBadSnapshot
}

func (c *AchievementShareCard) appendOwnerCard(p *playerState, cs *cardState) {
	cs.ownerPrev = p.cardTail
	cs.ownerNext = nil
	if p.cardTail == nil {
		p.cardHead = cs
	} else {
		p.cardTail.ownerNext = cs
	}
	p.cardTail = cs
}

func (c *AchievementShareCard) removeOwnerCard(cs *cardState) {
	if cs.owner == nil {
		return
	}
	p := cs.owner
	if cs.ownerPrev == nil {
		p.cardHead = cs.ownerNext
	} else {
		cs.ownerPrev.ownerNext = cs.ownerNext
	}
	if cs.ownerNext == nil {
		p.cardTail = cs.ownerPrev
	} else {
		cs.ownerNext.ownerPrev = cs.ownerPrev
	}
	cs.ownerPrev = nil
	cs.ownerNext = nil
}

func (c *AchievementShareCard) appendAllCard(cs *cardState) {
	cs.allPrev = c.cardTail
	cs.allNext = nil
	if c.cardTail == nil {
		c.cardHead = cs
	} else {
		c.cardTail.allNext = cs
	}
	c.cardTail = cs
}

func (c *AchievementShareCard) removeAllCard(cs *cardState) {
	if cs.allPrev == nil {
		c.cardHead = cs.allNext
	} else {
		cs.allPrev.allNext = cs.allNext
	}
	if cs.allNext == nil {
		c.cardTail = cs.allPrev
	} else {
		cs.allNext.allPrev = cs.allPrev
	}
	cs.allPrev = nil
	cs.allNext = nil
}

func (c *AchievementShareCard) appendActiveCard(cs *cardState) {
	cs.queuePrev = c.activeTail
	cs.queueNext = nil
	if c.activeTail == nil {
		c.activeHead = cs
	} else {
		c.activeTail.queueNext = cs
	}
	c.activeTail = cs
}

func (c *AchievementShareCard) removeActiveCard(cs *cardState) {
	if cs.queuePrev == nil {
		c.activeHead = cs.queueNext
	} else {
		cs.queuePrev.queueNext = cs.queueNext
	}
	if cs.queueNext == nil {
		c.activeTail = cs.queuePrev
	} else {
		cs.queueNext.queuePrev = cs.queuePrev
	}
	cs.queuePrev = nil
	cs.queueNext = nil
}

func (c *AchievementShareCard) appendExpiredCard(cs *cardState) {
	cs.queuePrev = c.expiredTail
	cs.queueNext = nil
	if c.expiredTail == nil {
		c.expiredHead = cs
	} else {
		c.expiredTail.queueNext = cs
	}
	c.expiredTail = cs
}

func (c *AchievementShareCard) removeExpiredCard(cs *cardState) {
	if cs.queuePrev == nil {
		c.expiredHead = cs.queueNext
	} else {
		cs.queuePrev.queueNext = cs.queueNext
	}
	if cs.queueNext == nil {
		c.expiredTail = cs.queuePrev
	} else {
		cs.queueNext.queuePrev = cs.queuePrev
	}
	cs.queuePrev = nil
	cs.queueNext = nil
}
