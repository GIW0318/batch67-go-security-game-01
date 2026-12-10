package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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

// playerState is one player plus the unlock and card indexes they own.
type playerState struct {
	info    Player
	unlocks map[string]*unlockState
	cards   []string
	claims  []string
}

// achievementState is one achievement definition plus its share card index.
type achievementState struct {
	def   AchievementDef
	cards []string
}

// unlockState is one unlock record.
type unlockState struct {
	record Unlock
}

// cardState is one share card plus its ownership bindings.
type cardState struct {
	card ShareCard
}

// claimState is one immutable claim record.
type claimState struct {
	record ClaimRecord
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

	cards        map[string]*cardState
	cardOrder    []string
	cardOfUnlock map[string]string

	claims        map[string]*claimState
	claimOrder    []string
	claimerClaims map[string][]string

	compactCursor int
	lastCompact   CompactionReport
	stats         ShareCardStats
}

// NewAchievementShareCard builds an empty ledger with the given bounds. The
// ledger starts at generation 1 and sequence 0.
func NewAchievementShareCard(cfg Config) *AchievementShareCard {
	return &AchievementShareCard{
		cfg:           cfg,
		generation:    1,
		players:       make(map[string]*playerState),
		achievements:  make(map[string]*achievementState),
		cards:         make(map[string]*cardState),
		cardOfUnlock:  make(map[string]string),
		claims:        make(map[string]*claimState),
		claimerClaims: make(map[string][]string),
		stats:         ShareCardStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (c *AchievementShareCard) Config() Config {
	return c.cfg
}

// Configure replaces the bounds and advances the generation while keeping every
// player, achievement, unlock, card and claim. Invalid bounds are rejected
// unchanged.
func (c *AchievementShareCard) Configure(cfg Config) error {
	return errNotImplemented
}

// Generation reports the current configuration generation.
func (c *AchievementShareCard) Generation() uint64 {
	return c.generation
}

// Sequence reports the latest accepted event sequence.
func (c *AchievementShareCard) Sequence() uint64 {
	return c.sequence
}

// RegisterPlayer registers one player. The identifier must be set, must be new
// and the player budget must have room. Registration advances the sequence.
func (c *AchievementShareCard) RegisterPlayer(playerID string) (Player, error) {
	return Player{}, errNotImplemented
}

// Player reports one registered player.
func (c *AchievementShareCard) Player(playerID string) (Player, bool) {
	return Player{}, false
}

// Players reports every registered player in registration order.
func (c *AchievementShareCard) Players() []Player {
	return nil
}

// RegisterAchievement registers one achievement definition. The identifier and
// name must be set, the reward must be positive, the identifier must be new and
// the achievement budget must have room. Registration advances the sequence.
func (c *AchievementShareCard) RegisterAchievement(def AchievementDef) (AchievementDef, error) {
	return AchievementDef{}, errNotImplemented
}

// Achievement reports one achievement definition.
func (c *AchievementShareCard) Achievement(achievementID string) (AchievementDef, bool) {
	return AchievementDef{}, false
}

// Achievements reports every achievement definition in registration order.
func (c *AchievementShareCard) Achievements() []AchievementDef {
	return nil
}

// Unlock records one player achievement unlock. Both identifiers must be set
// and registered, the player may unlock one achievement only once and the
// unlock budget must have room. Unlocking advances the sequence.
func (c *AchievementShareCard) Unlock(playerID, achievementID string) (Unlock, error) {
	return Unlock{}, errNotImplemented
}

// Unlocked reports the unlock records of one player in unlock order.
func (c *AchievementShareCard) Unlocked(playerID string) []Unlock {
	return nil
}

// IsUnlocked reports whether one player unlocked one achievement.
func (c *AchievementShareCard) IsUnlocked(playerID, achievementID string) bool {
	return false
}

// UnlockCount reports how many achievements one player unlocked.
func (c *AchievementShareCard) UnlockCount(playerID string) int {
	return 0
}

// CreateCard creates one active share card from one unlocked achievement. The
// card identifier must be new and set, the player and achievement must be
// registered, the achievement must be unlocked, the player may hold one card per
// unlocked achievement and the card budget must have room. Creating a card
// advances the sequence.
func (c *AchievementShareCard) CreateCard(cardID, playerID, achievementID string) (ShareCard, error) {
	return ShareCard{}, errNotImplemented
}

// Card reports one share card, expired cards included until compaction.
func (c *AchievementShareCard) Card(cardID string) (ShareCard, bool) {
	return ShareCard{}, false
}

// CardsOf reports the live cards of one player in creation order.
func (c *AchievementShareCard) CardsOf(playerID string) []ShareCard {
	return nil
}

// PlayerCard reports the live card of one player for one unlocked achievement.
func (c *AchievementShareCard) PlayerCard(playerID, achievementID string) (ShareCard, bool) {
	return ShareCard{}, false
}

// Claim pays the reward of one active share card to one registered claimer
// exactly once. The claimer must differ from the card owner; a claimed, expired
// or unknown card is rejected. An accepted claim appends one immutable record,
// moves the card to claimed, advances the owner and claimer counters and
// advances the sequence.
func (c *AchievementShareCard) Claim(cardID, claimerID string) (ClaimRecord, error) {
	return ClaimRecord{}, errNotImplemented
}

// ClaimOf reports the claim record of one card.
func (c *AchievementShareCard) ClaimOf(cardID string) (ClaimRecord, bool) {
	return ClaimRecord{}, false
}

// ClaimsOf reports the claim records of one claimer in claim order.
func (c *AchievementShareCard) ClaimsOf(claimerID string) []ClaimRecord {
	return nil
}

// CardClaimCount reports how many cards of one owner were claimed.
func (c *AchievementShareCard) CardClaimCount(playerID string) int {
	return 0
}

// ClaimedByCount reports how many cards one claimer claimed.
func (c *AchievementShareCard) ClaimedByCount(claimerID string) int {
	return 0
}

// ActiveCards reports how many active cards one player holds.
func (c *AchievementShareCard) ActiveCards(playerID string) int {
	return 0
}

// ExpireBefore expires active cards created at or before the given sequence,
// inspecting at most ExpireBudget active cards in creation order. A zero
// sequence is rejected. Claimed cards are not affected.
func (c *AchievementShareCard) ExpireBefore(sequence uint64) (ExpireReport, error) {
	return ExpireReport{}, errNotImplemented
}

// Compact removes expired cards up to CompactBudget per pass, oldest first.
// Removing an expired card releases its identifier and its slot for the owning
// unlock; claim records and claimed cards are preserved.
func (c *AchievementShareCard) Compact() (CompactionReport, error) {
	return CompactionReport{}, errNotImplemented
}

// LastCompact reports the outcome of the latest compaction pass.
func (c *AchievementShareCard) LastCompact() CompactionReport {
	return c.lastCompact
}

// Stats reports the counters of the share card and claim ledgers.
func (c *AchievementShareCard) Stats() ShareCardStats {
	return c.stats
}

// Snapshot exports players, achievements, unlocks, cards, claims and counters
// as opaque bytes.
func (c *AchievementShareCard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger with an opaque snapshot atomically. A
// malformed snapshot is rejected without changing the current ledger.
func (c *AchievementShareCard) Restore(data []byte) error {
	return errNotImplemented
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

// validShareCardConfig reports whether the bounds are usable.
func validShareCardConfig(cfg Config) bool {
	return cfg.MaxPlayers > 0 &&
		cfg.MaxAchievements > 0 &&
		cfg.MaxUnlocks > 0 &&
		cfg.MaxCards > 0 &&
		cfg.ExpireBudget > 0 &&
		cfg.CompactBudget > 0
}

// marshalShareCardSnapshot encodes a snapshot.
func marshalShareCardSnapshot(payload shareCardSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}
