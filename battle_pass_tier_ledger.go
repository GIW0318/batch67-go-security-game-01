package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// Errors reported while registering tiers, enrolling players, granting XP and
// claiming tier rewards.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTierExists      = errors.New("tier already registered")
	ErrTierMissing     = errors.New("tier not found")
	ErrTierOrder       = errors.New("tier does not follow the reward track")
	ErrTierLimit       = errors.New("tier limit reached")
	ErrPlayerExists    = errors.New("player already enrolled")
	ErrPlayerMissing   = errors.New("player not found")
	ErrPlayerLimit     = errors.New("player limit reached")
	ErrTierLocked      = errors.New("tier is not reached yet")
	ErrTierClaimed     = errors.New("tier reward already claimed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// BattlePassConfig bounds one battle pass season.
type BattlePassConfig struct {
	MaxPlayers     int // enrolled players
	MaxTiers       int // tiers on the reward track
	MaxXPGrant     int // XP accepted by one grant
	MaxRewardUnits int // reward units one tier may carry
	ClaimBudget    int // player records inspected by one audit pass
}

// TierRequest asks to register one tier on the reward track. Tiers are
// registered in ascending order starting at tier 1, and the required XP must
// grow strictly with the tier number.
type TierRequest struct {
	Tier        int
	RequiredXP  int
	RewardUnits int
}

// Tier is the visible definition of one reward track tier.
type Tier struct {
	Tier        int
	RequiredXP  int
	RewardUnits int
	Version     uint64
	Sequence    uint64
	Generation  uint64
}

// Player is the visible progress of one enrolled player. Claimed and Rewards
// are derived from the claims the player already made.
type Player struct {
	PlayerID   string
	XP         int
	Tier       int
	Claimed    int
	Rewards    int
	Sequence   uint64
	Generation uint64
}

// Claim is the visible record of one claimed tier reward. The reward units are
// the units the tier carried when the claim was accepted.
type Claim struct {
	PlayerID    string
	Tier        int
	RewardUnits int
	Sequence    uint64
	Generation  uint64
}

// ClaimReport is the outcome of claiming one tier reward.
type ClaimReport struct {
	PlayerID    string
	Tier        int
	RewardUnits int
	Claimed     int // claimed tiers after this claim
	Rewards     int // total reward units after this claim
	Generation  uint64
}

// GrantReport is the outcome of granting XP to one player.
type GrantReport struct {
	PlayerID   string
	Added      int
	XP         int
	FromTier   int
	ToTier     int
	Generation uint64
}

// AuditReport is the outcome of one bounded claim audit pass.
type AuditReport struct {
	Examined   int // player records inspected in this pass
	Repaired   int // players whose counters had to be rebuilt
	Retained   int // inspected players that already matched their claims
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// BattlePassStats counts the activity of one battle pass season.
type BattlePassStats struct {
	Players      int // enrolled players
	Tiers        int // tiers on the reward track
	ClaimedTiers int // claims accepted so far
	RewardUnits  int // reward units granted by claims
	Enrolled     int64
	Registered   int64
	Revised      int64
	Grants       int64
	Promotions   int64
	Claims       int64
	Repaired     int64
	Rejected     int64
	Generation   uint64
}

// playerRecord is one player plus its claims in claim order.
type playerRecord struct {
	player     Player
	claimHead  uint32
	claimTail  uint32
	claimCount uint32
}

// BattlePassTierLedger arbitrates tier definitions, player progress, the
// reward track index and tier claims over one shared generation and sequence.
type BattlePassTierLedger struct {
	cfg BattlePassConfig

	mu          sync.RWMutex
	generation  uint64
	sequence    uint64
	cursor      int
	tiers       []Tier
	players     []playerRecord
	playerIndex map[string]int
	claims      map[uint64]uint32 // claim key -> position in claimLog
	claimLog    []Claim
	claimNext   []uint32 // next claim position for the same player
	// xpTiers is a dense predecessor index. It is only built when the XP
	// range is small enough to fit the season's memory budget.
	xpTiers       []uint32
	denseDisabled bool
	stats         BattlePassStats
}

// maxDenseXP bounds the optional dense XP index at 16 MiB.
const maxDenseXP = 4 << 20

const maxAuditRecords = 32

const noClaim = ^uint32(0)

// NewBattlePassTierLedger builds a usable, empty season with the given bounds.
// The ledger starts at generation 1.
func NewBattlePassTierLedger(cfg BattlePassConfig) *BattlePassTierLedger {
	l := &BattlePassTierLedger{
		cfg:         cfg,
		generation:  1,
		playerIndex: make(map[string]int),
		claims:      make(map[uint64]uint32),
		stats:       BattlePassStats{Generation: 1},
	}
	l.rebuildDenseIndex()
	return l
}

// Config returns the bounds the season was built with.
func (l *BattlePassTierLedger) Config() BattlePassConfig {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// registered tier and enrolled player in place. Invalid bounds are rejected
// unchanged.
func (l *BattlePassTierLedger) Configure(cfg BattlePassConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validBattlePassConfig(cfg) {
		l.rejectLocked()
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Generation reports the current book generation. Configure advances it.
func (l *BattlePassTierLedger) Generation() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.generation
}

// RegisterTier appends one tier to the reward track. The tier number must be
// the next free position, the required XP must grow strictly over the previous
// tier, the reward units must fit the configured limit and the tier table must
// have room.
func (l *BattlePassTierLedger) RegisterTier(req TierRequest) (Tier, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.Tier < 1 || req.RequiredXP < 0 || req.RewardUnits < 1 || req.RewardUnits > l.cfg.MaxRewardUnits {
		l.rejectLocked()
		return Tier{}, ErrInvalidArgument
	}
	if req.Tier <= len(l.tiers) {
		l.rejectLocked()
		return Tier{}, ErrTierExists
	}
	if len(l.tiers) >= l.cfg.MaxTiers {
		l.rejectLocked()
		return Tier{}, ErrTierLimit
	}
	if req.Tier != len(l.tiers)+1 {
		l.rejectLocked()
		return Tier{}, ErrTierOrder
	}
	if len(l.tiers) != 0 && req.RequiredXP <= l.tiers[len(l.tiers)-1].RequiredXP {
		l.rejectLocked()
		return Tier{}, ErrInvalidArgument
	}

	l.sequence++
	tier := Tier{
		Tier:        req.Tier,
		RequiredXP:  req.RequiredXP,
		RewardUnits: req.RewardUnits,
		Version:     1,
		Sequence:    l.sequence,
		Generation:  l.generation,
	}
	l.tiers = append(l.tiers, tier)
	l.indexRegisteredTier(tier)
	l.stats.Registered++
	l.stats.Tiers = len(l.tiers)
	return tier, nil
}

// ReviseTier replaces the reward units of one registered tier, advances its
// version and the ledger sequence and leaves accepted claims untouched.
func (l *BattlePassTierLedger) ReviseTier(tier, rewardUnits int) (Tier, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if tier < 1 || rewardUnits < 1 || rewardUnits > l.cfg.MaxRewardUnits {
		l.rejectLocked()
		return Tier{}, ErrInvalidArgument
	}
	if tier > len(l.tiers) {
		l.rejectLocked()
		return Tier{}, ErrTierMissing
	}
	l.sequence++
	revised := l.tiers[tier-1]
	revised.RewardUnits = rewardUnits
	revised.Version++
	revised.Sequence = l.sequence
	revised.Generation = l.generation
	l.tiers[tier-1] = revised
	l.stats.Revised++
	return revised, nil
}

// Tier reports one registered tier definition.
func (l *BattlePassTierLedger) Tier(tier int) (Tier, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if tier < 1 || tier > len(l.tiers) {
		return Tier{}, false
	}
	return l.tiers[tier-1], true
}

// Tiers reports every registered tier in track order.
func (l *BattlePassTierLedger) Tiers() []Tier {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.tiers) == 0 {
		return nil
	}
	out := make([]Tier, 0, len(l.tiers))
	out = append(out, l.tiers...)
	return out
}

// TierCount reports how many tiers the reward track carries.
func (l *BattlePassTierLedger) TierCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.tiers)
}

// Track reports the first limit tiers in track order. A non-positive limit
// reports no tiers.
func (l *BattlePassTierLedger) Track(limit int) []Tier {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if limit <= 0 || len(l.tiers) == 0 {
		return nil
	}
	if limit > len(l.tiers) {
		limit = len(l.tiers)
	}
	out := make([]Tier, 0, limit)
	out = append(out, l.tiers[:limit]...)
	return out
}

// TrackFrom reports the tiers whose number is at or above start, in track
// order and at most limit of them. A non-positive start or limit reports no
// tiers.
func (l *BattlePassTierLedger) TrackFrom(start, limit int) []Tier {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if start < 1 || limit < 1 || start > len(l.tiers) {
		return nil
	}
	// Tier numbers are contiguous, so the starting position is an O(1)
	// array index rather than a search over every preceding tier.
	first := start - 1
	end := first + limit
	if end > len(l.tiers) || end < first {
		end = len(l.tiers)
	}
	out := make([]Tier, 0, end-first)
	out = append(out, l.tiers[first:end]...)
	return out
}

// Enroll registers one player at the given XP and derives the starting tier
// from the reward track. The identifier must be new and the player table must
// have room.
func (l *BattlePassTierLedger) Enroll(playerID string, xp int) (Player, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if playerID == "" || xp < 0 {
		l.rejectLocked()
		return Player{}, ErrInvalidArgument
	}
	if _, ok := l.playerIndex[playerID]; ok {
		l.rejectLocked()
		return Player{}, ErrPlayerExists
	}
	if len(l.players) >= l.cfg.MaxPlayers {
		l.rejectLocked()
		return Player{}, ErrPlayerLimit
	}
	if len(l.tiers) == 0 {
		l.rejectLocked()
		return Player{}, ErrTierMissing
	}
	tier := l.tierForXPLocked(xp)
	if tier == 0 {
		l.rejectLocked()
		return Player{}, ErrTierLocked
	}

	l.sequence++
	player := Player{
		PlayerID:   playerID,
		XP:         xp,
		Tier:       tier,
		Sequence:   l.sequence,
		Generation: l.generation,
	}
	l.playerIndex[playerID] = len(l.players)
	l.players = append(l.players, playerRecord{player: player})
	l.stats.Enrolled++
	l.stats.Players = len(l.players)
	return player, nil
}

// Player reports one enrolled player.
func (l *BattlePassTierLedger) Player(playerID string) (Player, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index, ok := l.playerIndex[playerID]
	if !ok {
		return Player{}, false
	}
	return l.players[index].player, true
}

// PlayerCount reports how many players are enrolled.
func (l *BattlePassTierLedger) PlayerCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.players)
}

// GrantXP adds XP to one player and promotes the player along the reward
// track. The grant must be positive and must fit the configured limit.
func (l *BattlePassTierLedger) GrantXP(playerID string, xp int) (GrantReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if playerID == "" || xp < 1 || xp > l.cfg.MaxXPGrant {
		l.rejectLocked()
		return GrantReport{}, ErrInvalidArgument
	}
	index, ok := l.playerIndex[playerID]
	if !ok {
		l.rejectLocked()
		return GrantReport{}, ErrPlayerMissing
	}
	player := &l.players[index].player
	if xp > maxInt-player.XP {
		l.rejectLocked()
		return GrantReport{}, ErrInvalidArgument
	}
	newXP := player.XP + xp
	toTier := l.tierForXPLocked(newXP)
	if toTier < 1 {
		l.rejectLocked()
		return GrantReport{}, ErrTierMissing
	}

	l.sequence++
	fromTier := player.Tier
	player.XP = newXP
	player.Tier = toTier
	player.Sequence = l.sequence
	player.Generation = l.generation
	l.stats.Grants++
	if toTier > fromTier {
		l.stats.Promotions++
	}
	return GrantReport{
		PlayerID:   playerID,
		Added:      xp,
		XP:         newXP,
		FromTier:   fromTier,
		ToTier:     toTier,
		Generation: l.generation,
	}, nil
}

// ClaimReward hands the reward units of one reached tier to one player exactly
// once. The check for an earlier claim and the claim write are one atomic
// step: when several callers race with the same player and tier exactly one
// may succeed.
func (l *BattlePassTierLedger) ClaimReward(playerID string, tier int) (ClaimReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if playerID == "" || tier < 1 {
		l.rejectLocked()
		return ClaimReport{}, ErrInvalidArgument
	}
	playerIndex, ok := l.playerIndex[playerID]
	if !ok {
		l.rejectLocked()
		return ClaimReport{}, ErrPlayerMissing
	}
	if tier > len(l.tiers) {
		l.rejectLocked()
		return ClaimReport{}, ErrTierMissing
	}
	key := claimKey(playerIndex, tier)
	if _, ok := l.claims[key]; ok {
		l.rejectLocked()
		return ClaimReport{}, ErrTierClaimed
	}
	player := &l.players[playerIndex].player
	if player.Tier < tier {
		l.rejectLocked()
		return ClaimReport{}, ErrTierLocked
	}
	units := l.tiers[tier-1].RewardUnits
	if units > maxInt-player.Rewards || units > maxInt-l.stats.RewardUnits {
		l.rejectLocked()
		return ClaimReport{}, ErrInvalidArgument
	}

	l.sequence++
	claim := Claim{
		PlayerID:    playerID,
		Tier:        tier,
		RewardUnits: units,
		Sequence:    l.sequence,
		Generation:  l.generation,
	}
	l.claimLog = append(l.claimLog, claim)
	l.claimNext = append(l.claimNext, noClaim)
	position := uint32(len(l.claimLog) - 1)
	l.claims[key] = position
	record := &l.players[playerIndex]
	if record.claimCount == 0 {
		record.claimHead = position
	} else {
		l.claimNext[record.claimTail] = position
	}
	record.claimTail = position
	record.claimCount++
	player.Claimed++
	player.Rewards += units
	player.Sequence = l.sequence
	player.Generation = l.generation
	l.stats.Claims++
	l.stats.ClaimedTiers++
	l.stats.RewardUnits += units
	return ClaimReport{
		PlayerID:    playerID,
		Tier:        tier,
		RewardUnits: units,
		Claimed:     player.Claimed,
		Rewards:     player.Rewards,
		Generation:  l.generation,
	}, nil
}

// Claim reports the claim one player made on one tier.
func (l *BattlePassTierLedger) Claim(playerID string, tier int) (Claim, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index, ok := l.playerIndex[playerID]
	if !ok || tier < 1 {
		return Claim{}, false
	}
	position, ok := l.claims[claimKey(index, tier)]
	if !ok {
		return Claim{}, false
	}
	return l.claimLog[position], true
}

// PlayerClaims reports every claim of one player in claim order.
func (l *BattlePassTierLedger) PlayerClaims(playerID string) []Claim {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index, ok := l.playerIndex[playerID]
	if !ok {
		return nil
	}
	record := &l.players[index]
	out := make([]Claim, record.claimCount)
	position := record.claimHead
	for i := range out {
		out[i] = l.claimLog[position]
		position = l.claimNext[position]
	}
	return out
}

// ClaimedCount reports how many tier rewards one player already claimed.
func (l *BattlePassTierLedger) ClaimedCount(playerID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index, ok := l.playerIndex[playerID]
	if !ok {
		return 0
	}
	return l.players[index].player.Claimed
}

// RewardTotal reports the reward units one player already claimed.
func (l *BattlePassTierLedger) RewardTotal(playerID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	index, ok := l.playerIndex[playerID]
	if !ok {
		return 0
	}
	return l.players[index].player.Rewards
}

// Audit rebuilds the visible claim counters of the next players on the track.
// One pass inspects at most ClaimBudget player records, resumes where the
// previous pass stopped and never moves XP or claims.
func (l *BattlePassTierLedger) Audit() (AuditReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	budget := l.cfg.ClaimBudget
	if budget > maxAuditRecords {
		budget = maxAuditRecords
	}
	if budget < 1 {
		budget = 1
	}
	report := AuditReport{Generation: l.generation, BudgetLeft: budget}
	count := len(l.players)
	if count == 0 {
		return report, nil
	}
	if l.cursor < 0 || l.cursor >= count {
		l.cursor = 0
	}
	examined := budget
	remaining := count - l.cursor
	if examined > remaining {
		examined = remaining
	}
	for offset := 0; offset < examined; offset++ {
		index := l.cursor + offset
		player := &l.players[index].player
		record := &l.players[index]
		claimed, rewards := int(record.claimCount), 0
		position := record.claimHead
		for i := 0; i < claimed; i++ {
			claim := l.claimLog[position]
			if claim.RewardUnits > maxInt-rewards {
				rewards = maxInt
				break
			}
			rewards += claim.RewardUnits
			position = l.claimNext[position]
		}
		if player.Claimed == claimed && player.Rewards == rewards {
			report.Retained++
			continue
		}
		player.Claimed = claimed
		player.Rewards = rewards
		report.Repaired++
	}
	l.cursor += examined
	if l.cursor >= count {
		l.cursor = 0
	}
	report.Examined = examined
	report.BudgetLeft = budget - examined
	l.stats.Repaired += int64(report.Repaired)
	return report, nil
}

// Stats reports the counters of the season.
func (l *BattlePassTierLedger) Stats() BattlePassStats {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats
}

// Snapshot exports the season as opaque bytes.
func (l *BattlePassTierLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	snap := battlePassSnapshot{
		Version:    1,
		Config:     l.cfg,
		Generation: l.generation,
		Sequence:   l.sequence,
		Cursor:     l.cursor,
		Tiers:      make([]Tier, len(l.tiers)),
		Players:    make([]Player, len(l.players)),
		Stats:      l.stats,
	}
	copy(snap.Tiers, l.tiers)
	claimCount := 0
	for i := range l.players {
		snap.Players[i] = l.players[i].player
		claimCount += int(l.players[i].claimCount)
	}
	snap.Claims = make([]Claim, 0, claimCount)
	for i := range l.players {
		record := &l.players[i]
		position := record.claimHead
		for j := uint32(0); j < record.claimCount; j++ {
			snap.Claims = append(snap.Claims, l.claimLog[position])
			position = l.claimNext[position]
		}
	}
	l.mu.RUnlock()
	return marshalBattlePassSnapshot(snap)
}

// Restore replaces the whole season state with one snapshot atomically. The
// snapshot carries its own bounds.
func (l *BattlePassTierLedger) Restore(data []byte) error {
	var snap battlePassSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildBattlePassState(snap)
	if err != nil {
		return ErrBadSnapshot
	}
	l.mu.Lock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.sequence = restored.sequence
	l.cursor = restored.cursor
	l.tiers = restored.tiers
	l.players = restored.players
	l.playerIndex = restored.playerIndex
	l.claims = restored.claims
	l.claimLog = restored.claimLog
	l.claimNext = restored.claimNext
	l.xpTiers = restored.xpTiers
	l.denseDisabled = restored.denseDisabled
	l.stats = restored.stats
	l.mu.Unlock()
	return nil
}

// battlePassSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal track or claim indexes
// directly.
type battlePassSnapshot struct {
	Version    int
	Config     BattlePassConfig
	Generation uint64
	Sequence   uint64
	Cursor     int
	Tiers      []Tier
	Players    []Player
	Claims     []Claim
	Stats      BattlePassStats
}

// validBattlePassConfig reports whether the bounds are usable.
func validBattlePassConfig(cfg BattlePassConfig) bool {
	return cfg.MaxPlayers > 0 &&
		cfg.MaxTiers > 0 &&
		cfg.MaxXPGrant > 0 &&
		cfg.MaxRewardUnits > 0 &&
		cfg.ClaimBudget > 0
}

// marshalBattlePassSnapshot encodes a snapshot.
func marshalBattlePassSnapshot(snap battlePassSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

const maxInt = int(^uint(0) >> 1)

func (l *BattlePassTierLedger) rejectLocked() {
	l.stats.Rejected++
}

func claimKey(playerIndex, tier int) uint64 {
	return uint64(uint32(playerIndex))<<32 | uint64(uint32(tier))
}

// tierForXPLocked returns the highest reached tier number, or zero when xp is
// below the first tier. The dense predecessor index makes the common case a
// direct lookup; the sparse fallback stays practical for large XP ranges.
func (l *BattlePassTierLedger) tierForXPLocked(xp int) int {
	count := len(l.tiers)
	if count == 0 {
		return 0
	}
	if xp < l.tiers[0].RequiredXP {
		return 0
	}
	if xp >= l.tiers[count-1].RequiredXP {
		return count
	}
	if l.xpTiers != nil {
		if xp >= 0 && xp < len(l.xpTiers) {
			return int(l.xpTiers[xp])
		}
		return count
	}
	return sparseTierForXP(l.tiers, xp)
}

// sparseTierForXP uses binary search for short tracks and interpolation for
// larger tracks so uneven XP thresholds remain practical.
func sparseTierForXP(tiers []Tier, xp int) int {
	count := len(tiers)
	if count <= 16 {
		low, high := 0, count
		for low < high {
			mid := low + (high-low)/2
			if tiers[mid].RequiredXP <= xp {
				low = mid + 1
			} else {
				high = mid
			}
		}
		if low == 0 {
			return 0
		}
		return low
	}
	// Invariant: tiers[low].RequiredXP <= xp < tiers[high].RequiredXP.
	low, high := 0, count-1
	for high-low > 1 {
		spanTier := high - low
		spanXP := tiers[high].RequiredXP - tiers[low].RequiredXP
		guess := low + 1
		if spanXP > 0 && xp >= tiers[low].RequiredXP {
			numerator := xp - tiers[low].RequiredXP
			// Use floating point for the interpolation estimate: the ratio is
			// bounded to [0,1], so this cannot overflow for large int values.
			guess = low + int(float64(numerator)/float64(spanXP)*float64(spanTier))
		}
		if guess <= low {
			guess = low + 1
		}
		if guess >= high {
			guess = high - 1
		}
		if tiers[guess].RequiredXP <= xp {
			low = guess
		} else {
			high = guess
		}
	}
	return low + 1
}

// indexRegisteredTier incrementally extends the dense XP predecessor table.
func (l *BattlePassTierLedger) indexRegisteredTier(tier Tier) {
	if l.denseDisabled {
		return
	}
	if tier.RequiredXP > maxDenseXP {
		l.xpTiers = nil
		l.denseDisabled = true
		return
	}
	if l.xpTiers == nil {
		l.xpTiers = make([]uint32, tier.RequiredXP+1)
		l.xpTiers[tier.RequiredXP] = uint32(tier.Tier)
		return
	}
	previousTier := uint32(tier.Tier - 1)
	for len(l.xpTiers) < tier.RequiredXP {
		l.xpTiers = append(l.xpTiers, previousTier)
	}
	l.xpTiers = append(l.xpTiers, uint32(tier.Tier))
}

// rebuildDenseIndex constructs the XP predecessor table after construction or
// restore.
func (l *BattlePassTierLedger) rebuildDenseIndex() {
	l.xpTiers = nil
	l.denseDisabled = false
	if len(l.tiers) == 0 {
		return
	}
	if l.tiers[len(l.tiers)-1].RequiredXP > maxDenseXP {
		l.denseDisabled = true
		return
	}
	size := l.tiers[len(l.tiers)-1].RequiredXP + 1
	l.xpTiers = make([]uint32, size)
	for i, tier := range l.tiers {
		if i == 0 {
			l.xpTiers[tier.RequiredXP] = uint32(tier.Tier)
			continue
		}
		previousXP := l.tiers[i-1].RequiredXP
		for xp := previousXP + 1; xp < tier.RequiredXP; xp++ {
			l.xpTiers[xp] = uint32(i)
		}
		l.xpTiers[tier.RequiredXP] = uint32(i + 1)
	}
}

// buildBattlePassState validates a snapshot in an isolated candidate state
// before Restore swaps it into place.
func buildBattlePassState(snap battlePassSnapshot) (*BattlePassTierLedger, error) {
	if snap.Version != 1 || !validBattlePassConfig(snap.Config) || snap.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snap.Cursor < 0 {
		return nil, ErrBadSnapshot
	}
	if len(snap.Players) == 0 && snap.Cursor != 0 {
		return nil, ErrBadSnapshot
	}
	if len(snap.Players) > 0 && snap.Cursor >= len(snap.Players) {
		return nil, ErrBadSnapshot
	}

	tiers := make([]Tier, len(snap.Tiers))
	copy(tiers, snap.Tiers)
	for i := range tiers {
		tier := &tiers[i]
		if tier.Tier != i+1 || tier.RequiredXP < 0 || tier.RewardUnits < 1 ||
			tier.Version == 0 || tier.Sequence == 0 ||
			tier.Generation == 0 || tier.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if i > 0 && tier.RequiredXP <= tiers[i-1].RequiredXP {
			return nil, ErrBadSnapshot
		}
		if tier.Sequence > snap.Sequence {
			return nil, ErrBadSnapshot
		}
	}

	players := make([]playerRecord, len(snap.Players))
	playerIndex := make(map[string]int, len(snap.Players))
	for i := range snap.Players {
		player := snap.Players[i]
		if player.PlayerID == "" || player.XP < 0 || player.Claimed < 0 || player.Rewards < 0 ||
			player.Sequence == 0 || player.Sequence > snap.Sequence ||
			player.Generation == 0 || player.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := playerIndex[player.PlayerID]; exists {
			return nil, ErrBadSnapshot
		}
		playerIndex[player.PlayerID] = i
		players[i].player = player
	}

	candidate := &BattlePassTierLedger{
		cfg:         snap.Config,
		generation:  snap.Generation,
		sequence:    snap.Sequence,
		cursor:      snap.Cursor,
		tiers:       tiers,
		players:     players,
		playerIndex: playerIndex,
		claims:      make(map[uint64]uint32, len(snap.Claims)),
		claimLog:    make([]Claim, 0, len(snap.Claims)),
		claimNext:   make([]uint32, 0, len(snap.Claims)),
		stats:       snap.Stats,
	}
	candidate.rebuildDenseIndex()

	for i := range players {
		player := &players[i].player
		derived := candidate.tierForXPLocked(player.XP)
		if derived == 0 || player.Tier != derived {
			return nil, ErrBadSnapshot
		}
	}

	rewardUnits := 0
	claimCount := 0
	for _, claim := range snap.Claims {
		index, ok := playerIndex[claim.PlayerID]
		if !ok || claim.Tier < 1 || claim.Tier > len(tiers) ||
			claim.RewardUnits < 1 || claim.Sequence == 0 ||
			claim.Sequence > snap.Sequence || claim.Generation == 0 ||
			claim.Generation > snap.Generation {
			return nil, ErrBadSnapshot
		}
		if players[index].player.Tier < claim.Tier {
			return nil, ErrBadSnapshot
		}
		key := claimKey(index, claim.Tier)
		if _, exists := candidate.claims[key]; exists {
			return nil, ErrBadSnapshot
		}
		if claim.RewardUnits > maxInt-rewardUnits {
			return nil, ErrBadSnapshot
		}
		candidate.claimLog = append(candidate.claimLog, claim)
		candidate.claimNext = append(candidate.claimNext, noClaim)
		position := uint32(len(candidate.claimLog) - 1)
		candidate.claims[key] = position
		record := &players[index]
		if record.claimCount == 0 {
			record.claimHead = position
		} else {
			candidate.claimNext[record.claimTail] = position
		}
		record.claimTail = position
		record.claimCount++
		rewardUnits += claim.RewardUnits
		claimCount++
	}

	stats := snap.Stats
	if stats.Generation != snap.Generation ||
		stats.Players != len(players) || stats.Tiers != len(tiers) ||
		stats.ClaimedTiers != claimCount || stats.Claims != int64(claimCount) ||
		stats.RewardUnits != rewardUnits ||
		stats.Enrolled != int64(len(players)) || stats.Registered != int64(len(tiers)) ||
		stats.Revised < 0 || stats.Grants < 0 || stats.Promotions < 0 ||
		stats.Repaired < 0 || stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}
	operationCount := uint64(stats.Registered) + uint64(stats.Enrolled) +
		uint64(stats.Grants) + uint64(stats.Revised) + uint64(stats.Claims)
	if operationCount != snap.Sequence {
		return nil, ErrBadSnapshot
	}

	candidate.stats = stats
	return candidate, nil
}
