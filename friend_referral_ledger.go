package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the friend referral ledger.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrChannelExists     = errors.New("referral channel already registered")
	ErrChannelMissing    = errors.New("referral channel not found")
	ErrChannelInactive   = errors.New("referral channel is not active")
	ErrChannelLimit      = errors.New("referral channel budget reached")
	ErrPlayerExists      = errors.New("player already registered")
	ErrPlayerMissing     = errors.New("player not found")
	ErrPlayerLimit       = errors.New("player budget reached")
	ErrInvitationExists  = errors.New("invitation already created")
	ErrInvitationMissing = errors.New("invitation not found")
	ErrInvitationLimit   = errors.New("invitation budget reached")
	ErrInviteeReferenced = errors.New("invitee already has an invitation")
	ErrInviterLimit      = errors.New("inviter invitation budget reached")
	ErrInvitationState   = errors.New("invitation is not in a usable state")
	ErrAlreadySettled    = errors.New("invitation reward already settled")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Invitation states kept by the ledger.
const (
	InvitationPending  = "pending"
	InvitationAccepted = "accepted"
	InvitationSettled  = "settled"
	InvitationExpired  = "expired"
)

const referralSnapshotVersion = 1

// Config bounds one friend referral ledger.
type Config struct {
	// MaxChannels caps the registered referral channels.
	MaxChannels int
	// MaxPlayers caps the registered players.
	MaxPlayers int
	// MaxInvitations caps the live invitations.
	MaxInvitations int
	// MaxInvitesPerPlayer caps the live invitations one inviter may hold.
	MaxInvitesPerPlayer int
	// ExpireBudget caps the pending invitations one expiry pass may inspect.
	ExpireBudget int
	// CompactBudget caps the expired invitations one compaction pass may remove.
	CompactBudget int
}

// Channel is one registered referral channel with a fixed reward. Sequence is
// the registration sequence.
type Channel struct {
	ChannelID string
	Name      string
	Reward    int64
	Active    bool
	Sequence  uint64
}

// Player is the externally visible state of one registered player. Sequence is
// the registration sequence.
type Player struct {
	PlayerID string
	Invited  int
	Settled  int
	Reward   int64
	Sequence uint64
}

// Invitation is one invitation from an inviter to an invitee over a channel.
// Sequence is the creation sequence and SettleSequence is the settlement
// sequence once the reward is paid.
type Invitation struct {
	InvitationID   string
	InviterID      string
	InviteeID      string
	ChannelID      string
	State          string
	Sequence       uint64
	SettleSequence uint64
}

// Settlement is one immutable referral reward payment. Sequence is the
// settlement sequence.
type Settlement struct {
	InvitationID string
	InviterID    string
	InviteeID    string
	ChannelID    string
	Amount       int64
	Sequence     uint64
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

// ReferralStats counts the activity of one referral ledger.
type ReferralStats struct {
	Channels     int
	Players      int
	Invitations  int
	Pending      int
	Accepted     int
	Settled      int
	Expired      int
	RewardsTotal int64
	Rejected     int64
	Reclaimed    int64
	Generation   uint64
	Sequence     uint64
}

// channelState is the internal roll-up of one channel. The invitation and
// settlement order stays inside the ledger.
type channelState struct {
	info           Channel
	rewardTotal    int64
	settledCount   int
	pendingCount   int
	invitationHead *invitationState
	invitationTail *invitationState
	settlementHead *settlementState
	settlementTail *settlementState
}

// playerState is one player plus the invitations and settlements they own.
type playerState struct {
	info           Player
	invitationHead *invitationState
	invitationTail *invitationState
	settlementHead *settlementState
	settlementTail *settlementState
}

// invitationState is one invitation plus its indexes and bounded queues.
type invitationState struct {
	info    Invitation
	inviter *playerState
	channel *channelState

	orderPrev *invitationState
	orderNext *invitationState

	inviterPrev *invitationState
	inviterNext *invitationState

	channelPrev *invitationState
	channelNext *invitationState

	queuePrev *invitationState
	queueNext *invitationState
}

// settlementState is one immutable settlement record and its ordered indexes.
type settlementState struct {
	record  Settlement
	inviter *playerState
	channel *channelState

	inviterPrev *settlementState
	inviterNext *settlementState

	channelPrev *settlementState
	channelNext *settlementState
}

// FriendReferralLedger couples the invitation ledger with the channel index
// over one shared sequence, player, invitation and per-inviter budgets and
// generation.
type FriendReferralLedger struct {
	cfg Config

	mu         sync.Mutex
	generation uint64
	sequence   uint64

	channels     map[string]*channelState
	channelOrder []string

	players     map[string]*playerState
	playerOrder []string

	invitations    map[string]*invitationState
	invitationHead *invitationState
	invitationTail *invitationState
	inviteeIndex   map[string]*invitationState
	pendingHead    *invitationState
	pendingTail    *invitationState
	expiredHead    *invitationState
	expiredTail    *invitationState
	expiredBacklog int

	settlements     map[string]*settlementState
	settlementOrder []string

	lastCompact CompactionReport
	stats       ReferralStats
}

// NewFriendReferralLedger builds an empty ledger with the given bounds. The
// ledger starts at generation 1 and sequence 0.
func NewFriendReferralLedger(cfg Config) *FriendReferralLedger {
	return &FriendReferralLedger{
		cfg:          cfg,
		generation:   1,
		channels:     make(map[string]*channelState),
		players:      make(map[string]*playerState),
		invitations:  make(map[string]*invitationState),
		inviteeIndex: make(map[string]*invitationState),
		settlements:  make(map[string]*settlementState),
		stats:        ReferralStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *FriendReferralLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds and advances the generation while keeping every
// channel, player, invitation and settlement. Invalid bounds are rejected
// unchanged.
func (l *FriendReferralLedger) Configure(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validReferralConfig(cfg) {
		return l.reject(ErrInvalidArgument)
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Generation reports the current configuration generation.
func (l *FriendReferralLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Sequence reports the latest accepted event sequence.
func (l *FriendReferralLedger) Sequence() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sequence
}

func (l *FriendReferralLedger) reject(err error) error {
	l.stats.Rejected++
	return err
}

func (l *FriendReferralLedger) advanceSequence() uint64 {
	l.sequence++
	l.stats.Sequence = l.sequence
	return l.sequence
}

// RegisterChannel registers one active referral channel with a fixed positive
// reward. The identifier and name must be set, the reward must be positive, the
// identifier must be new and the channel budget must have room. Registration
// advances the sequence.
func (l *FriendReferralLedger) RegisterChannel(channel Channel) (Channel, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if channel.ChannelID == "" || channel.Name == "" || channel.Reward <= 0 {
		return Channel{}, l.reject(ErrInvalidArgument)
	}
	if _, exists := l.channels[channel.ChannelID]; exists {
		return Channel{}, l.reject(ErrChannelExists)
	}
	if len(l.channels) >= l.cfg.MaxChannels {
		return Channel{}, l.reject(ErrChannelLimit)
	}

	sequence := l.advanceSequence()
	state := &channelState{
		info: Channel{
			ChannelID: channel.ChannelID,
			Name:      channel.Name,
			Reward:    channel.Reward,
			Active:    true,
			Sequence:  sequence,
		},
	}
	l.channels[channel.ChannelID] = state
	l.channelOrder = append(l.channelOrder, channel.ChannelID)
	l.stats.Channels = len(l.channelOrder)
	return state.info, nil
}

// Channel reports one registered channel.
func (l *FriendReferralLedger) Channel(channelID string) (Channel, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	channel, ok := l.channels[channelID]
	if !ok {
		return Channel{}, false
	}
	return channel.info, true
}

// Channels reports every registered channel in registration order.
func (l *FriendReferralLedger) Channels() []Channel {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := make([]Channel, 0, len(l.channelOrder))
	for _, channelID := range l.channelOrder {
		result = append(result, l.channels[channelID].info)
	}
	return result
}

// SetChannelActive activates or deactivates one channel. Deactivation blocks new
// invitations but does not affect existing invitations or settlements.
func (l *FriendReferralLedger) SetChannelActive(channelID string, active bool) (Channel, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if channelID == "" {
		return Channel{}, l.reject(ErrInvalidArgument)
	}
	channel, ok := l.channels[channelID]
	if !ok {
		return Channel{}, l.reject(ErrChannelMissing)
	}
	channel.info.Active = active
	return channel.info, nil
}

// RegisterPlayer registers one player. The identifier must be set, must be new
// and the player budget must have room. Registration advances the sequence.
func (l *FriendReferralLedger) RegisterPlayer(playerID string) (Player, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if playerID == "" {
		return Player{}, l.reject(ErrInvalidArgument)
	}
	if _, exists := l.players[playerID]; exists {
		return Player{}, l.reject(ErrPlayerExists)
	}
	if len(l.players) >= l.cfg.MaxPlayers {
		return Player{}, l.reject(ErrPlayerLimit)
	}

	sequence := l.advanceSequence()
	state := &playerState{info: Player{PlayerID: playerID, Sequence: sequence}}
	l.players[playerID] = state
	l.playerOrder = append(l.playerOrder, playerID)
	l.stats.Players = len(l.playerOrder)
	return state.info, nil
}

// Player reports one registered player.
func (l *FriendReferralLedger) Player(playerID string) (Player, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	player, ok := l.players[playerID]
	if !ok {
		return Player{}, false
	}
	return player.info, true
}

// Players reports every registered player in registration order.
func (l *FriendReferralLedger) Players() []Player {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := make([]Player, 0, len(l.playerOrder))
	for _, playerID := range l.playerOrder {
		result = append(result, l.players[playerID].info)
	}
	return result
}

// CreateInvitation creates one pending invitation. The invitation identifier
// must be new and set, the inviter and invitee must be registered and distinct,
// the channel must exist and be active, the invitee must not already hold an
// invitation, and the total and per-inviter invitation budgets must have room.
// Creating an invitation advances the sequence.
func (l *FriendReferralLedger) CreateInvitation(invitationID, inviterID, inviteeID, channelID string) (Invitation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if invitationID == "" || inviterID == "" || inviteeID == "" || channelID == "" {
		return Invitation{}, l.reject(ErrInvalidArgument)
	}
	if inviterID == inviteeID {
		return Invitation{}, l.reject(ErrInvalidArgument)
	}

	inviter, ok := l.players[inviterID]
	if !ok {
		return Invitation{}, l.reject(ErrPlayerMissing)
	}
	invitee, ok := l.players[inviteeID]
	if !ok {
		return Invitation{}, l.reject(ErrPlayerMissing)
	}
	channel, ok := l.channels[channelID]
	if !ok {
		return Invitation{}, l.reject(ErrChannelMissing)
	}
	if !channel.info.Active {
		return Invitation{}, l.reject(ErrChannelInactive)
	}
	if _, exists := l.invitations[invitationID]; exists {
		return Invitation{}, l.reject(ErrInvitationExists)
	}
	if _, occupied := l.inviteeIndex[invitee.info.PlayerID]; occupied {
		return Invitation{}, l.reject(ErrInviteeReferenced)
	}
	if len(l.invitations) >= l.cfg.MaxInvitations {
		return Invitation{}, l.reject(ErrInvitationLimit)
	}
	if inviter.info.Invited >= l.cfg.MaxInvitesPerPlayer {
		return Invitation{}, l.reject(ErrInviterLimit)
	}

	sequence := l.advanceSequence()
	state := &invitationState{
		info: Invitation{
			InvitationID: invitationID,
			InviterID:    inviter.info.PlayerID,
			InviteeID:    invitee.info.PlayerID,
			ChannelID:    channel.info.ChannelID,
			State:        InvitationPending,
			Sequence:     sequence,
		},
		inviter: inviter,
		channel: channel,
	}

	l.invitations[invitationID] = state
	l.inviteeIndex[state.info.InviteeID] = state
	appendInvitationOrder(l, state)
	appendInviterInvitation(inviter, state)
	appendChannelInvitation(channel, state)
	appendPendingInvitation(l, state)

	inviter.info.Invited++
	channel.pendingCount++
	l.stats.Invitations++
	l.stats.Pending++
	return state.info, nil
}

// Invitation reports one invitation.
func (l *FriendReferralLedger) Invitation(invitationID string) (Invitation, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	invitation, ok := l.invitations[invitationID]
	if !ok {
		return Invitation{}, false
	}
	return invitation.info, true
}

// InvitationOf reports the live invitation that references one invitee.
func (l *FriendReferralLedger) InvitationOf(inviteeID string) (Invitation, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	invitation, ok := l.inviteeIndex[inviteeID]
	if !ok {
		return Invitation{}, false
	}
	return invitation.info, true
}

// InvitationsOf reports the live invitations of one inviter in creation order.
func (l *FriendReferralLedger) InvitationsOf(inviterID string) []Invitation {
	l.mu.Lock()
	defer l.mu.Unlock()
	player, ok := l.players[inviterID]
	if !ok {
		return nil
	}
	result := make([]Invitation, 0, player.info.Invited)
	for invitation := player.invitationHead; invitation != nil; invitation = invitation.inviterNext {
		result = append(result, invitation.info)
	}
	return result
}

// ChannelInvitations reports the live invitations of one channel in creation
// order.
func (l *FriendReferralLedger) ChannelInvitations(channelID string) []Invitation {
	l.mu.Lock()
	defer l.mu.Unlock()
	channel, ok := l.channels[channelID]
	if !ok {
		return nil
	}
	result := make([]Invitation, 0, channel.invitationCount())
	for invitation := channel.invitationHead; invitation != nil; invitation = invitation.channelNext {
		result = append(result, invitation.info)
	}
	return result
}

func (c *channelState) invitationCount() int {
	count := 0
	for invitation := c.invitationHead; invitation != nil; invitation = invitation.channelNext {
		count++
	}
	return count
}

// Accept moves one pending invitation to the accepted state exactly once. A
// settled, expired or already accepted invitation is rejected. Accepting
// advances the sequence.
func (l *FriendReferralLedger) Accept(invitationID string) (Invitation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if invitationID == "" {
		return Invitation{}, l.reject(ErrInvalidArgument)
	}
	invitation, ok := l.invitations[invitationID]
	if !ok {
		return Invitation{}, l.reject(ErrInvitationMissing)
	}
	if invitation.info.State != InvitationPending {
		return Invitation{}, l.reject(ErrInvitationState)
	}

	removePendingInvitation(l, invitation)
	invitation.info.State = InvitationAccepted
	invitation.channel.pendingCount--
	l.stats.Pending--
	l.stats.Accepted++
	l.advanceSequence()
	return invitation.info, nil
}

// Settle pays the channel reward of one accepted invitation exactly once. A
// pending, expired or already settled invitation is rejected. An accepted
// settlement appends one immutable record, advances the inviter and channel
// reward totals and advances the sequence.
func (l *FriendReferralLedger) Settle(invitationID string) (Settlement, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if invitationID == "" {
		return Settlement{}, l.reject(ErrInvalidArgument)
	}
	invitation, ok := l.invitations[invitationID]
	if !ok {
		return Settlement{}, l.reject(ErrInvitationMissing)
	}

	switch invitation.info.State {
	case InvitationAccepted:
		// Continue with the atomic settlement below.
	case InvitationSettled:
		return Settlement{}, l.reject(ErrAlreadySettled)
	default:
		return Settlement{}, l.reject(ErrInvitationState)
	}

	sequence := l.advanceSequence()
	record := Settlement{
		InvitationID: invitation.info.InvitationID,
		InviterID:    invitation.info.InviterID,
		InviteeID:    invitation.info.InviteeID,
		ChannelID:    invitation.info.ChannelID,
		Amount:       invitation.channel.info.Reward,
		Sequence:     sequence,
	}
	settlement := &settlementState{
		record:  record,
		inviter: invitation.inviter,
		channel: invitation.channel,
	}

	l.settlements[record.InvitationID] = settlement
	l.settlementOrder = append(l.settlementOrder, record.InvitationID)
	appendInviterSettlement(invitation.inviter, settlement)
	appendChannelSettlement(invitation.channel, settlement)

	invitation.info.State = InvitationSettled
	invitation.info.SettleSequence = sequence
	invitation.inviter.info.Settled++
	invitation.inviter.info.Reward += record.Amount
	invitation.channel.rewardTotal += record.Amount
	invitation.channel.settledCount++

	l.stats.Accepted--
	l.stats.Settled++
	l.stats.RewardsTotal += record.Amount
	return record, nil
}

// SettlementOf reports the settlement of one invitation.
func (l *FriendReferralLedger) SettlementOf(invitationID string) (Settlement, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	settlement, ok := l.settlements[invitationID]
	if !ok {
		return Settlement{}, false
	}
	return settlement.record, true
}

// SettlementsOf reports the settlements of one inviter in settlement order.
func (l *FriendReferralLedger) SettlementsOf(inviterID string) []Settlement {
	l.mu.Lock()
	defer l.mu.Unlock()
	player, ok := l.players[inviterID]
	if !ok {
		return nil
	}
	result := make([]Settlement, 0, player.info.Settled)
	for settlement := player.settlementHead; settlement != nil; settlement = settlement.inviterNext {
		result = append(result, settlement.record)
	}
	return result
}

// ChannelSettlements reports the settlements of one channel in settlement
// order.
func (l *FriendReferralLedger) ChannelSettlements(channelID string) []Settlement {
	l.mu.Lock()
	defer l.mu.Unlock()
	channel, ok := l.channels[channelID]
	if !ok {
		return nil
	}
	result := make([]Settlement, 0, channel.settledCount)
	for settlement := channel.settlementHead; settlement != nil; settlement = settlement.channelNext {
		result = append(result, settlement.record)
	}
	return result
}

// InviterReward reports the total reward paid to one inviter.
func (l *FriendReferralLedger) InviterReward(inviterID string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	player, ok := l.players[inviterID]
	if !ok {
		return 0
	}
	return player.info.Reward
}

// ChannelReward reports the total reward paid over one channel.
func (l *FriendReferralLedger) ChannelReward(channelID string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	channel, ok := l.channels[channelID]
	if !ok {
		return 0
	}
	return channel.rewardTotal
}

// PlayerSettledCount reports how many invitations of one inviter settled.
func (l *FriendReferralLedger) PlayerSettledCount(playerID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	player, ok := l.players[playerID]
	if !ok {
		return 0
	}
	return player.info.Settled
}

// ChannelSettledCount reports how many invitations of one channel settled.
func (l *FriendReferralLedger) ChannelSettledCount(channelID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	channel, ok := l.channels[channelID]
	if !ok {
		return 0
	}
	return channel.settledCount
}

// PendingInvitations reports how many live invitations of one channel are still
// pending.
func (l *FriendReferralLedger) PendingInvitations(channelID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	channel, ok := l.channels[channelID]
	if !ok {
		return 0
	}
	return channel.pendingCount
}

// ExpireBefore expires pending invitations created at or before the given
// sequence, inspecting at most ExpireBudget pending invitations in creation
// order. Accepted, settled and already expired invitations are not affected. A
// zero sequence is rejected.
func (l *FriendReferralLedger) ExpireBefore(sequence uint64) (ExpireReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if sequence == 0 {
		return ExpireReport{}, l.reject(ErrInvalidArgument)
	}

	examined := 0
	expired := 0
	for examined < l.cfg.ExpireBudget &&
		l.pendingHead != nil &&
		l.pendingHead.info.Sequence <= sequence {
		invitation := l.pendingHead
		removePendingInvitation(l, invitation)
		invitation.info.State = InvitationExpired
		appendExpiredInvitation(l, invitation)
		invitation.channel.pendingCount--
		l.stats.Pending--
		l.stats.Expired++
		l.expiredBacklog++
		examined++
		expired++
	}

	return ExpireReport{
		Examined:   examined,
		Expired:    expired,
		Remaining:  l.stats.Pending,
		BudgetLeft: l.cfg.ExpireBudget - examined,
		Generation: l.generation,
	}, nil
}

// Compact removes expired invitations up to CompactBudget per pass, oldest
// first. Removing an expired invitation releases its invitee binding and its
// slot in the inviter and channel indexes; settlements and finished
// invitations are preserved.
func (l *FriendReferralLedger) Compact() (CompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	removed := 0
	for removed < l.cfg.CompactBudget && l.expiredHead != nil {
		invitation := l.expiredHead
		inviter := invitation.inviter
		channel := invitation.channel
		inviteeID := invitation.info.InviteeID
		invitationID := invitation.info.InvitationID

		removeExpiredInvitation(l, invitation)
		removeInvitationOrder(l, invitation)
		removeInviterInvitation(inviter, invitation)
		removeChannelInvitation(channel, invitation)

		delete(l.invitations, invitationID)
		if l.inviteeIndex[inviteeID] == invitation {
			delete(l.inviteeIndex, inviteeID)
		}

		inviter.info.Invited--
		l.stats.Invitations--
		l.stats.Expired--
		l.stats.Reclaimed++
		l.expiredBacklog--
		removed++
	}

	report := CompactionReport{
		Removed:    removed,
		Remaining:  l.expiredBacklog,
		Generation: l.generation,
	}
	l.lastCompact = report
	return report, nil
}

// LastCompact reports the outcome of the latest compaction pass.
func (l *FriendReferralLedger) LastCompact() CompactionReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastCompact
}

// Stats reports the counters of the referral ledger.
func (l *FriendReferralLedger) Stats() ReferralStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Snapshot exports channels, players, invitations, settlements and counters as
// opaque bytes.
func (l *FriendReferralLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	payload := referralSnapshotPayload{
		Version:     referralSnapshotVersion,
		Config:      l.cfg,
		Generation:  l.generation,
		Sequence:    l.sequence,
		LastCompact: l.lastCompact,
		Stats:       l.stats,
	}

	payload.Channels = make([]channelSnapshot, 0, len(l.channelOrder))
	for _, channelID := range l.channelOrder {
		channel := l.channels[channelID]
		snapshot := channelSnapshot{Info: channel.info}
		for invitation := channel.invitationHead; invitation != nil; invitation = invitation.channelNext {
			snapshot.Invitations = append(snapshot.Invitations, invitation.info.InvitationID)
		}
		for settlement := channel.settlementHead; settlement != nil; settlement = settlement.channelNext {
			snapshot.Settlements = append(snapshot.Settlements, settlement.record.InvitationID)
		}
		payload.Channels = append(payload.Channels, snapshot)
	}

	payload.Players = make([]playerSnapshot, 0, len(l.playerOrder))
	for _, playerID := range l.playerOrder {
		player := l.players[playerID]
		snapshot := playerSnapshot{Info: player.info}
		for invitation := player.invitationHead; invitation != nil; invitation = invitation.inviterNext {
			snapshot.Invitations = append(snapshot.Invitations, invitation.info.InvitationID)
		}
		for settlement := player.settlementHead; settlement != nil; settlement = settlement.inviterNext {
			snapshot.Settlements = append(snapshot.Settlements, settlement.record.InvitationID)
		}
		payload.Players = append(payload.Players, snapshot)
	}

	payload.Invitations = make([]invitationSnapshot, 0, len(l.invitations))
	for invitation := l.invitationHead; invitation != nil; invitation = invitation.orderNext {
		payload.Invitations = append(payload.Invitations, invitationSnapshot{Info: invitation.info})
	}

	payload.Settlements = make([]settlementSnapshot, 0, len(l.settlementOrder))
	for _, invitationID := range l.settlementOrder {
		payload.Settlements = append(payload.Settlements, settlementSnapshot{
			Record: l.settlements[invitationID].record,
		})
	}

	return marshalReferralSnapshot(payload)
}

// Restore replaces the whole ledger with an opaque snapshot atomically. A
// malformed snapshot is rejected without changing the current ledger.
func (l *FriendReferralLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload referralSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildReferralLedgerFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.sequence = restored.sequence
	l.channels = restored.channels
	l.channelOrder = restored.channelOrder
	l.players = restored.players
	l.playerOrder = restored.playerOrder
	l.invitations = restored.invitations
	l.invitationHead = restored.invitationHead
	l.invitationTail = restored.invitationTail
	l.inviteeIndex = restored.inviteeIndex
	l.pendingHead = restored.pendingHead
	l.pendingTail = restored.pendingTail
	l.expiredHead = restored.expiredHead
	l.expiredTail = restored.expiredTail
	l.expiredBacklog = restored.expiredBacklog
	l.settlements = restored.settlements
	l.settlementOrder = restored.settlementOrder
	l.lastCompact = restored.lastCompact
	l.stats = restored.stats
	return nil
}

// channelSnapshot is the serialized form of one channel.
type channelSnapshot struct {
	Info        Channel
	Invitations []string
	Settlements []string
}

// playerSnapshot is the serialized form of one player.
type playerSnapshot struct {
	Info        Player
	Invitations []string
	Settlements []string
}

// invitationSnapshot is the serialized form of one invitation.
type invitationSnapshot struct {
	Info Invitation
}

// settlementSnapshot is the serialized form of one settlement.
type settlementSnapshot struct {
	Record Settlement
}

// referralSnapshotPayload is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the invitee or channel indexes directly.
type referralSnapshotPayload struct {
	Version     int
	Config      Config
	Generation  uint64
	Sequence    uint64
	Channels    []channelSnapshot
	Players     []playerSnapshot
	Invitations []invitationSnapshot
	Settlements []settlementSnapshot
	LastCompact CompactionReport
	Stats       ReferralStats
}

// validReferralConfig reports whether the bounds are usable.
func validReferralConfig(cfg Config) bool {
	return cfg.MaxChannels > 0 &&
		cfg.MaxPlayers > 0 &&
		cfg.MaxInvitations > 0 &&
		cfg.MaxInvitesPerPlayer > 0 &&
		cfg.ExpireBudget > 0 &&
		cfg.CompactBudget > 0
}

// marshalReferralSnapshot encodes a snapshot.
func marshalReferralSnapshot(payload referralSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}

func appendInvitationOrder(l *FriendReferralLedger, invitation *invitationState) {
	invitation.orderPrev = l.invitationTail
	invitation.orderNext = nil
	if l.invitationTail != nil {
		l.invitationTail.orderNext = invitation
	} else {
		l.invitationHead = invitation
	}
	l.invitationTail = invitation
}

func removeInvitationOrder(l *FriendReferralLedger, invitation *invitationState) {
	if invitation.orderPrev != nil {
		invitation.orderPrev.orderNext = invitation.orderNext
	} else {
		l.invitationHead = invitation.orderNext
	}
	if invitation.orderNext != nil {
		invitation.orderNext.orderPrev = invitation.orderPrev
	} else {
		l.invitationTail = invitation.orderPrev
	}
	invitation.orderPrev = nil
	invitation.orderNext = nil
}

func appendInviterInvitation(player *playerState, invitation *invitationState) {
	invitation.inviterPrev = player.invitationTail
	invitation.inviterNext = nil
	if player.invitationTail != nil {
		player.invitationTail.inviterNext = invitation
	} else {
		player.invitationHead = invitation
	}
	player.invitationTail = invitation
}

func removeInviterInvitation(player *playerState, invitation *invitationState) {
	if invitation.inviterPrev != nil {
		invitation.inviterPrev.inviterNext = invitation.inviterNext
	} else {
		player.invitationHead = invitation.inviterNext
	}
	if invitation.inviterNext != nil {
		invitation.inviterNext.inviterPrev = invitation.inviterPrev
	} else {
		player.invitationTail = invitation.inviterPrev
	}
	invitation.inviterPrev = nil
	invitation.inviterNext = nil
}

func appendChannelInvitation(channel *channelState, invitation *invitationState) {
	invitation.channelPrev = channel.invitationTail
	invitation.channelNext = nil
	if channel.invitationTail != nil {
		channel.invitationTail.channelNext = invitation
	} else {
		channel.invitationHead = invitation
	}
	channel.invitationTail = invitation
}

func removeChannelInvitation(channel *channelState, invitation *invitationState) {
	if invitation.channelPrev != nil {
		invitation.channelPrev.channelNext = invitation.channelNext
	} else {
		channel.invitationHead = invitation.channelNext
	}
	if invitation.channelNext != nil {
		invitation.channelNext.channelPrev = invitation.channelPrev
	} else {
		channel.invitationTail = invitation.channelPrev
	}
	invitation.channelPrev = nil
	invitation.channelNext = nil
}

func appendPendingInvitation(l *FriendReferralLedger, invitation *invitationState) {
	invitation.queuePrev = l.pendingTail
	invitation.queueNext = nil
	if l.pendingTail != nil {
		l.pendingTail.queueNext = invitation
	} else {
		l.pendingHead = invitation
	}
	l.pendingTail = invitation
}

func removePendingInvitation(l *FriendReferralLedger, invitation *invitationState) {
	if invitation.queuePrev != nil {
		invitation.queuePrev.queueNext = invitation.queueNext
	} else {
		l.pendingHead = invitation.queueNext
	}
	if invitation.queueNext != nil {
		invitation.queueNext.queuePrev = invitation.queuePrev
	} else {
		l.pendingTail = invitation.queuePrev
	}
	invitation.queuePrev = nil
	invitation.queueNext = nil
}

func appendExpiredInvitation(l *FriendReferralLedger, invitation *invitationState) {
	invitation.queuePrev = l.expiredTail
	invitation.queueNext = nil
	if l.expiredTail != nil {
		l.expiredTail.queueNext = invitation
	} else {
		l.expiredHead = invitation
	}
	l.expiredTail = invitation
}

func removeExpiredInvitation(l *FriendReferralLedger, invitation *invitationState) {
	if invitation.queuePrev != nil {
		invitation.queuePrev.queueNext = invitation.queueNext
	} else {
		l.expiredHead = invitation.queueNext
	}
	if invitation.queueNext != nil {
		invitation.queueNext.queuePrev = invitation.queuePrev
	} else {
		l.expiredTail = invitation.queuePrev
	}
	invitation.queuePrev = nil
	invitation.queueNext = nil
}

func appendInviterSettlement(player *playerState, settlement *settlementState) {
	settlement.inviterPrev = player.settlementTail
	settlement.inviterNext = nil
	if player.settlementTail != nil {
		player.settlementTail.inviterNext = settlement
	} else {
		player.settlementHead = settlement
	}
	player.settlementTail = settlement
}

func appendChannelSettlement(channel *channelState, settlement *settlementState) {
	settlement.channelPrev = channel.settlementTail
	settlement.channelNext = nil
	if channel.settlementTail != nil {
		channel.settlementTail.channelNext = settlement
	} else {
		channel.settlementHead = settlement
	}
	channel.settlementTail = settlement
}

func equalStringIDs(actual, expected []string) bool {
	if len(actual) != len(expected) {
		return false
	}
	for i := range actual {
		if actual[i] != expected[i] {
			return false
		}
	}
	return true
}

func channelInvitationIDs(channel *channelState) []string {
	result := make([]string, 0, channel.invitationCount())
	for invitation := channel.invitationHead; invitation != nil; invitation = invitation.channelNext {
		result = append(result, invitation.info.InvitationID)
	}
	return result
}

func channelSettlementIDs(channel *channelState) []string {
	result := make([]string, 0, channel.settledCount)
	for settlement := channel.settlementHead; settlement != nil; settlement = settlement.channelNext {
		result = append(result, settlement.record.InvitationID)
	}
	return result
}

func playerInvitationIDs(player *playerState) []string {
	result := make([]string, 0, player.info.Invited)
	for invitation := player.invitationHead; invitation != nil; invitation = invitation.inviterNext {
		result = append(result, invitation.info.InvitationID)
	}
	return result
}

func playerSettlementIDs(player *playerState) []string {
	result := make([]string, 0, player.info.Settled)
	for settlement := player.settlementHead; settlement != nil; settlement = settlement.inviterNext {
		result = append(result, settlement.record.InvitationID)
	}
	return result
}

func buildReferralLedgerFromSnapshot(payload referralSnapshotPayload) (*FriendReferralLedger, error) {
	if payload.Version != referralSnapshotVersion || !validReferralConfig(payload.Config) {
		return nil, ErrBadSnapshot
	}
	if payload.Generation == 0 || payload.Sequence < 0 || payload.Stats.Generation != payload.Generation || payload.Stats.Sequence != payload.Sequence {
		return nil, ErrBadSnapshot
	}
	if payload.LastCompact.Removed < 0 || payload.LastCompact.Remaining < 0 ||
		payload.Stats.Rejected < 0 || payload.Stats.Reclaimed < 0 {
		return nil, ErrBadSnapshot
	}

	restored := &FriendReferralLedger{
		cfg:          payload.Config,
		generation:   payload.Generation,
		sequence:     payload.Sequence,
		channels:     make(map[string]*channelState, len(payload.Channels)),
		players:      make(map[string]*playerState, len(payload.Players)),
		invitations:  make(map[string]*invitationState, len(payload.Invitations)),
		inviteeIndex: make(map[string]*invitationState, len(payload.Invitations)),
		settlements:  make(map[string]*settlementState, len(payload.Settlements)),
		lastCompact:  payload.LastCompact,
		stats:        payload.Stats,
	}

	seenSequences := make(map[uint64]string)
	checkSequence := func(sequence uint64, owner string) error {
		if sequence == 0 {
			return ErrBadSnapshot
		}
		if previous, exists := seenSequences[sequence]; exists {
			return errors.New("duplicate sequence " + previous + "/" + owner)
		}
		seenSequences[sequence] = owner
		return nil
	}

	for _, channelSnapshotItem := range payload.Channels {
		info := channelSnapshotItem.Info
		if info.ChannelID == "" || info.Name == "" || info.Reward <= 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.channels[info.ChannelID]; exists {
			return nil, ErrBadSnapshot
		}
		if err := checkSequence(info.Sequence, "channel:"+info.ChannelID); err != nil {
			return nil, ErrBadSnapshot
		}
		restored.channels[info.ChannelID] = &channelState{info: info}
		restored.channelOrder = append(restored.channelOrder, info.ChannelID)
	}

	for _, playerSnapshotItem := range payload.Players {
		info := playerSnapshotItem.Info
		if info.PlayerID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.players[info.PlayerID]; exists {
			return nil, ErrBadSnapshot
		}
		if err := checkSequence(info.Sequence, "player:"+info.PlayerID); err != nil {
			return nil, ErrBadSnapshot
		}
		restored.players[info.PlayerID] = &playerState{info: Player{
			PlayerID: info.PlayerID,
			Sequence: info.Sequence,
		}}
		restored.playerOrder = append(restored.playerOrder, info.PlayerID)
	}

	invitationSnapshots := append([]invitationSnapshot(nil), payload.Invitations...)
	sort.Slice(invitationSnapshots, func(i, j int) bool {
		return invitationSnapshots[i].Info.Sequence < invitationSnapshots[j].Info.Sequence
	})
	for _, item := range invitationSnapshots {
		info := item.Info
		if info.InvitationID == "" || info.InviterID == "" || info.InviteeID == "" || info.ChannelID == "" {
			return nil, ErrBadSnapshot
		}
		if info.InviterID == info.InviteeID {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.invitations[info.InvitationID]; exists {
			return nil, ErrBadSnapshot
		}
		inviter, ok := restored.players[info.InviterID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		channel, ok := restored.channels[info.ChannelID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if err := checkSequence(info.Sequence, "invitation:"+info.InvitationID); err != nil {
			return nil, ErrBadSnapshot
		}
		switch info.State {
		case InvitationPending, InvitationAccepted, InvitationSettled, InvitationExpired:
		default:
			return nil, ErrBadSnapshot
		}
		if info.State == InvitationSettled && info.SettleSequence == 0 {
			return nil, ErrBadSnapshot
		}
		if info.State != InvitationSettled && info.SettleSequence != 0 {
			return nil, ErrBadSnapshot
		}
		if _, occupied := restored.inviteeIndex[info.InviteeID]; occupied {
			return nil, ErrBadSnapshot
		}

		invitation := &invitationState{info: info, inviter: inviter, channel: channel}
		restored.invitations[info.InvitationID] = invitation
		restored.inviteeIndex[info.InviteeID] = invitation
		appendInvitationOrder(restored, invitation)
		appendInviterInvitation(inviter, invitation)
		appendChannelInvitation(channel, invitation)
		inviter.info.Invited++

		switch info.State {
		case InvitationPending:
			channel.pendingCount++
			appendPendingInvitation(restored, invitation)
		case InvitationExpired:
			restored.expiredBacklog++
			appendExpiredInvitation(restored, invitation)
		}
	}

	settlementSnapshots := append([]settlementSnapshot(nil), payload.Settlements...)
	sort.Slice(settlementSnapshots, func(i, j int) bool {
		return settlementSnapshots[i].Record.Sequence < settlementSnapshots[j].Record.Sequence
	})
	var rewardsTotal int64
	for _, item := range settlementSnapshots {
		record := item.Record
		if record.InvitationID == "" || record.InviterID == "" || record.InviteeID == "" ||
			record.ChannelID == "" || record.Amount <= 0 || record.Sequence == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.settlements[record.InvitationID]; exists {
			return nil, ErrBadSnapshot
		}
		invitation, ok := restored.invitations[record.InvitationID]
		if !ok || invitation.info.State != InvitationSettled || invitation.info.SettleSequence != record.Sequence {
			return nil, ErrBadSnapshot
		}
		if record.InviterID != invitation.info.InviterID ||
			record.InviteeID != invitation.info.InviteeID ||
			record.ChannelID != invitation.info.ChannelID ||
			record.Amount != invitation.channel.info.Reward {
			return nil, ErrBadSnapshot
		}
		if err := checkSequence(record.Sequence, "settlement:"+record.InvitationID); err != nil {
			return nil, ErrBadSnapshot
		}

		settlement := &settlementState{
			record:  record,
			inviter: invitation.inviter,
			channel: invitation.channel,
		}
		restored.settlements[record.InvitationID] = settlement
		restored.settlementOrder = append(restored.settlementOrder, record.InvitationID)
		appendInviterSettlement(invitation.inviter, settlement)
		appendChannelSettlement(invitation.channel, settlement)

		invitation.inviter.info.Settled++
		invitation.inviter.info.Reward += record.Amount
		invitation.channel.rewardTotal += record.Amount
		invitation.channel.settledCount++
		rewardsTotal += record.Amount
	}

	for invitationID, invitation := range restored.invitations {
		if invitation.info.State == InvitationSettled {
			if _, ok := restored.settlements[invitationID]; !ok {
				return nil, ErrBadSnapshot
			}
		}
	}

	for _, channelSnapshotItem := range payload.Channels {
		channelID := channelSnapshotItem.Info.ChannelID
		channel := restored.channels[channelID]
		if !equalStringIDs(channelSnapshotItem.Invitations, channelInvitationIDs(channel)) ||
			!equalStringIDs(channelSnapshotItem.Settlements, channelSettlementIDs(channel)) {
			return nil, ErrBadSnapshot
		}
	}
	for _, playerSnapshotItem := range payload.Players {
		playerID := playerSnapshotItem.Info.PlayerID
		player := restored.players[playerID]
		if playerSnapshotItem.Info.Invited != player.info.Invited ||
			playerSnapshotItem.Info.Settled != player.info.Settled ||
			playerSnapshotItem.Info.Reward != player.info.Reward {
			return nil, ErrBadSnapshot
		}
		if !equalStringIDs(playerSnapshotItem.Invitations, playerInvitationIDs(player)) ||
			!equalStringIDs(playerSnapshotItem.Settlements, playerSettlementIDs(player)) {
			return nil, ErrBadSnapshot
		}
	}

	var pending, accepted, settled, expired int
	for _, invitation := range restored.invitations {
		switch invitation.info.State {
		case InvitationPending:
			pending++
		case InvitationAccepted:
			accepted++
		case InvitationSettled:
			settled++
		case InvitationExpired:
			expired++
		}
	}
	if payload.Stats.Channels != len(restored.channelOrder) ||
		payload.Stats.Players != len(restored.playerOrder) ||
		payload.Stats.Invitations != len(restored.invitations) ||
		payload.Stats.Pending != pending ||
		payload.Stats.Accepted != accepted ||
		payload.Stats.Settled != settled ||
		payload.Stats.Expired != expired ||
		payload.Stats.RewardsTotal != rewardsTotal {
		return nil, ErrBadSnapshot
	}

	return restored, nil
}
