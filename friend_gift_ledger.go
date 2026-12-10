package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
)

// errNotImplemented is retained as the historical scaffold sentinel.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the friend gift ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSamePlayer      = errors.New("sender and recipient are the same player")
	ErrGiftExists      = errors.New("gift already exists")
	ErrGiftMissing     = errors.New("gift not found")
	ErrGiftState       = errors.New("gift is not in a usable state")
	ErrNotRecipient    = errors.New("player is not the gift recipient")
	ErrNotSender       = errors.New("player is not the gift sender")
	ErrSendQuota       = errors.New("daily send quota exhausted")
	ErrClaimQuota      = errors.New("daily claim quota exhausted")
	ErrGiftCapacity    = errors.New("gift record capacity reached")
	ErrGiftExpired     = errors.New("gift has expired")
	ErrBatchBudget     = errors.New("batch exceeds the configured limit")
	ErrDayBackwards    = errors.New("day does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Gift states kept by the ledger.
const (
	GiftSent    = "sent"
	GiftClaimed = "claimed"
	GiftRevoked = "revoked"
	GiftExpired = "expired"
)

const snapshotVersion = 1

// GiftConfig bounds one friend gift ledger and its daily quota index.
type GiftConfig struct {
	// MaxGifts caps the gift records retained, terminal records included.
	MaxGifts int
	// DailySendLimit caps the gifts one sender may send to one recipient per
	// day.
	DailySendLimit int
	// DailyClaimLimit caps the gifts one player may claim per day.
	DailyClaimLimit int
	// GiftTTL is how many days an unclaimed gift stays claimable.
	GiftTTL uint64
	// MaxBatch caps one send batch or one claim batch.
	MaxBatch int
	// ExpireBudget caps the gift records inspected by one expiry pass.
	ExpireBudget int
	// PruneBudget caps the terminal records removed by one prune pass.
	PruneBudget int
}

// GiftRequest asks to send one friend gift.
type GiftRequest struct {
	GiftID      string
	SenderID    string
	RecipientID string
	Item        string
	Quantity    int
}

// ClaimRequest asks one recipient to claim a gift.
type ClaimRequest struct {
	GiftID      string
	RecipientID string
}

// Gift is the externally visible state of one gift.
type Gift struct {
	GiftID      string
	SenderID    string
	RecipientID string
	Item        string
	Quantity    int
	Day         uint64
	Expires     uint64
	Status      string
	Sequence    uint64
	Generation  uint64
}

// SendReport counts what one send batch did.
type SendReport struct {
	Sent int
}

// ClaimReport counts what one claim batch did.
type ClaimReport struct {
	Claimed int
}

// SendQuota reports the daily send quota of one sender and recipient pair.
type SendQuota struct {
	SenderID    string
	RecipientID string
	Day         uint64
	Used        int
	Limit       int
	Left        int
}

// ClaimQuota reports the daily claim quota of one player.
type ClaimQuota struct {
	PlayerID string
	Day      uint64
	Used     int
	Limit    int
	Left     int
}

// ExpireReport is the outcome of one bounded expiry pass.
type ExpireReport struct {
	Day        uint64
	Examined   int
	Expired    int
	Retained   int
	BudgetLeft int
}

// PruneReport is the outcome of one prune pass over terminal gifts.
type PruneReport struct {
	Removed    int
	Remaining  int
	Generation uint64
}

// GiftStats counts the activity of one friend gift ledger.
type GiftStats struct {
	Gifts        int
	Unclaimed    int
	Claimed      int
	Revoked      int
	Expired      int
	SentTotal    int64
	ClaimedTotal int64
	RevokedTotal int64
	ExpiredTotal int64
	PrunedTotal  int64
	Day          uint64
	Generation   uint64
}

// giftRecord is one gift plus its insertion order. The quota keys and the
// expiry cursor stay inside the implementation.
type giftRecord struct {
	gift  Gift
	order uint64
}

// expiryCandidate is an ordered entry in the lazy expiry index.
type expiryCandidate struct {
	id       string
	expires  uint64
	sequence uint64
}

type expiryQueue []expiryCandidate

func (q expiryQueue) Len() int { return len(q) }

func (q expiryQueue) Less(i, j int) bool {
	if q[i].expires != q[j].expires {
		return q[i].expires < q[j].expires
	}
	return q[i].sequence < q[j].sequence
}

func (q expiryQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }

func (q *expiryQueue) Push(value any) {
	*q = append(*q, value.(expiryCandidate))
}

func (q *expiryQueue) Pop() any {
	old := *q
	last := len(old) - 1
	value := old[last]
	old[last] = expiryCandidate{}
	*q = old[:last]
	return value
}

// terminalCandidate keeps terminal removal ordered by original send sequence.
type terminalCandidate struct {
	id       string
	sequence uint64
}

type terminalQueue []terminalCandidate

func (q terminalQueue) Len() int { return len(q) }

func (q terminalQueue) Less(i, j int) bool {
	return q[i].sequence < q[j].sequence
}

func (q terminalQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }

func (q *terminalQueue) Push(value any) {
	*q = append(*q, value.(terminalCandidate))
}

func (q *terminalQueue) Pop() any {
	old := *q
	last := len(old) - 1
	value := old[last]
	old[last] = terminalCandidate{}
	*q = old[:last]
	return value
}

// FriendGiftLedger couples the gift ledger with the daily send and claim quota
// index over one shared day clock, sequence and generation.
type FriendGiftLedger struct {
	cfg        GiftConfig
	mu         sync.Mutex
	day        uint64
	generation uint64
	sequence   uint64
	gifts      map[string]*giftRecord
	giftOrder  []string
	sentBy     map[string][]string
	receivedBy map[string][]string
	sendQuota  map[string]int
	claimQuota map[string]int
	expiry     expiryQueue
	terminal   terminalQueue
	lastExpire ExpireReport
	lastPrune  PruneReport
	stats      GiftStats
}

// NewFriendGiftLedger builds an empty ledger at day zero.
func NewFriendGiftLedger(cfg GiftConfig) *FriendGiftLedger {
	return &FriendGiftLedger{
		cfg:        cfg,
		generation: 1,
		gifts:      make(map[string]*giftRecord),
		sentBy:     make(map[string][]string),
		receivedBy: make(map[string][]string),
		sendQuota:  make(map[string]int),
		claimQuota: make(map[string]int),
		stats:      GiftStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *FriendGiftLedger) Config() GiftConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and keeps every gift
// and quota count. Invalid bounds are rejected unchanged.
func (l *FriendGiftLedger) Configure(cfg GiftConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validGiftConfig(cfg) {
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Day reports the current ledger day.
func (l *FriendGiftLedger) Day() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.day
}

// AdvanceDay moves the ledger to a later day. A day that does not move forward
// is rejected with ErrDayBackwards.
func (l *FriendGiftLedger) AdvanceDay(day uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if day <= l.day {
		return ErrDayBackwards
	}
	l.day = day
	l.stats.Day = day
	return nil
}

// Generation reports the current configuration generation.
func (l *FriendGiftLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Send records one gift from a sender to a recipient. Identifiers and the item
// must be set, the sender and recipient must differ, the quantity must be
// positive, the gift identifier must be new, the record capacity must have
// room and the per pair daily send quota must not be exhausted. A gift expires
// GiftTTL days after the current day.
func (l *FriendGiftLedger) Send(req GiftRequest) (Gift, error) {
	if err := validateGiftRequest(req); err != nil {
		return Gift{}, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.gifts[req.GiftID]; exists {
		return Gift{}, ErrGiftExists
	}
	if len(l.gifts) >= l.cfg.MaxGifts {
		return Gift{}, ErrGiftCapacity
	}
	key := dailyQuotaKey(l.day, req.SenderID, req.RecipientID)
	if l.sendQuota[key] >= l.cfg.DailySendLimit {
		return Gift{}, ErrSendQuota
	}

	return l.commitSendLocked(req), nil
}

// SendBatch validates and sends one batch atomically. An empty batch, more
// entries than the batch limit, a duplicated gift identifier, an invalid gift
// or a per pair quota shortage rejects the whole batch and changes nothing.
func (l *FriendGiftLedger) SendBatch(reqs []GiftRequest) (SendReport, error) {
	if len(reqs) == 0 {
		return SendReport{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(reqs) > l.cfg.MaxBatch {
		return SendReport{}, ErrBatchBudget
	}

	seenIDs := make(map[string]struct{}, len(reqs))
	quotaDeltas := make(map[string]int)
	for _, req := range reqs {
		if err := validateGiftRequest(req); err != nil {
			return SendReport{}, ErrInvalidArgument
		}
		if _, duplicated := seenIDs[req.GiftID]; duplicated {
			return SendReport{}, ErrInvalidArgument
		}
		seenIDs[req.GiftID] = struct{}{}

		if _, exists := l.gifts[req.GiftID]; exists {
			return SendReport{}, ErrGiftExists
		}
		quotaDeltas[dailyQuotaKey(l.day, req.SenderID, req.RecipientID)]++
	}

	if len(l.gifts)+len(reqs) > l.cfg.MaxGifts {
		return SendReport{}, ErrGiftCapacity
	}
	for key, delta := range quotaDeltas {
		if l.sendQuota[key]+delta > l.cfg.DailySendLimit {
			return SendReport{}, ErrSendQuota
		}
	}

	for _, req := range reqs {
		l.commitSendLocked(req)
	}
	return SendReport{Sent: len(reqs)}, nil
}

// Claim hands one sent gift to its recipient and consumes one unit of the
// recipient's daily claim quota. A non-recipient, a gift that is not sent, an
// expired gift or an exhausted claim quota is rejected and nothing changes.
func (l *FriendGiftLedger) Claim(giftID, recipientID string) (Gift, error) {
	if giftID == "" || recipientID == "" {
		return Gift{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	return l.claimLocked(giftID, recipientID)
}

// ClaimBatch claims one batch atomically. An empty batch, more entries than
// the batch limit, a duplicated gift identifier, a wrong recipient, a gift
// that is not sent or a quota shortage rejects the whole batch and changes
// nothing.
func (l *FriendGiftLedger) ClaimBatch(reqs []ClaimRequest) (ClaimReport, error) {
	if len(reqs) == 0 {
		return ClaimReport{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(reqs) > l.cfg.MaxBatch {
		return ClaimReport{}, ErrBatchBudget
	}

	seenIDs := make(map[string]struct{}, len(reqs))
	quotaDeltas := make(map[string]int)
	for _, req := range reqs {
		if req.GiftID == "" || req.RecipientID == "" {
			return ClaimReport{}, ErrInvalidArgument
		}
		if _, duplicated := seenIDs[req.GiftID]; duplicated {
			return ClaimReport{}, ErrInvalidArgument
		}
		seenIDs[req.GiftID] = struct{}{}

		record, exists := l.gifts[req.GiftID]
		if !exists {
			return ClaimReport{}, ErrGiftMissing
		}
		if record.gift.RecipientID != req.RecipientID {
			return ClaimReport{}, ErrNotRecipient
		}
		if record.gift.Status != GiftSent {
			return ClaimReport{}, ErrGiftState
		}
		if record.gift.Expires <= l.day {
			return ClaimReport{}, ErrGiftExpired
		}
		quotaDeltas[claimQuotaKey(l.day, req.RecipientID)]++
	}

	for key, delta := range quotaDeltas {
		if l.claimQuota[key]+delta > l.cfg.DailyClaimLimit {
			return ClaimReport{}, ErrClaimQuota
		}
	}

	for _, req := range reqs {
		l.commitClaimLocked(l.gifts[req.GiftID])
	}
	return ClaimReport{Claimed: len(reqs)}, nil
}

// Revoke withdraws one sent gift for its sender. The caller must be the
// sender, and only a still sent gift may be revoked.
func (l *FriendGiftLedger) Revoke(giftID, senderID string) (Gift, error) {
	if giftID == "" || senderID == "" {
		return Gift{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	record, exists := l.gifts[giftID]
	if !exists {
		return Gift{}, ErrGiftMissing
	}
	if record.gift.SenderID != senderID {
		return Gift{}, ErrNotSender
	}
	if record.gift.Status != GiftSent {
		return Gift{}, ErrGiftState
	}

	record.gift.Status = GiftRevoked
	l.stats.Unclaimed--
	l.stats.Revoked++
	l.stats.RevokedTotal++
	heap.Push(&l.terminal, terminalCandidate{
		id:       record.gift.GiftID,
		sequence: record.gift.Sequence,
	})
	l.stats.Generation = l.generation
	return record.gift, nil
}

// Expire marks sent gifts whose expiry day has arrived as expired. One pass
// inspects at most ExpireBudget gifts in expiry order and resumes where the
// previous pass stopped.
func (l *FriendGiftLedger) Expire() (ExpireReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	budget := l.cfg.ExpireBudget
	report := ExpireReport{Day: l.day, BudgetLeft: budget}

	for report.Examined < budget && l.expiry.Len() > 0 {
		candidate := heap.Pop(&l.expiry).(expiryCandidate)
		report.Examined++

		record := l.gifts[candidate.id]
		if record == nil || record.gift.Status != GiftSent {
			continue
		}

		gift := record.gift
		if gift.Expires > l.day {
			heap.Push(&l.expiry, candidate)
			break
		}

		record.gift.Status = GiftExpired
		l.stats.Unclaimed--
		l.stats.Expired++
		l.stats.ExpiredTotal++
		heap.Push(&l.terminal, terminalCandidate{
			id:       gift.GiftID,
			sequence: gift.Sequence,
		})
		report.Expired++
	}

	report.Retained = report.Examined - report.Expired
	report.BudgetLeft = budget - report.Examined
	l.lastExpire = report
	l.stats.Day = l.day
	l.stats.Generation = l.generation
	return report, nil
}

// Gift reports one gift, terminal gifts included.
func (l *FriendGiftLedger) Gift(giftID string) (Gift, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	record, exists := l.gifts[giftID]
	if !exists {
		return Gift{}, false
	}
	return record.gift, true
}

// SentBy reports every gift one player sent in send order, terminal gifts
// included.
func (l *FriendGiftLedger) SentBy(playerID string) []Gift {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := l.sentBy[playerID]
	if len(ids) == 0 {
		return nil
	}
	gifts := make([]Gift, 0, len(ids))
	for _, id := range ids {
		if record, exists := l.gifts[id]; exists {
			gifts = append(gifts, record.gift)
		}
	}
	return gifts
}

// ReceivedBy reports every gift one player received in send order, terminal
// gifts included.
func (l *FriendGiftLedger) ReceivedBy(playerID string) []Gift {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := l.receivedBy[playerID]
	if len(ids) == 0 {
		return nil
	}
	gifts := make([]Gift, 0, len(ids))
	for _, id := range ids {
		if record, exists := l.gifts[id]; exists {
			gifts = append(gifts, record.gift)
		}
	}
	return gifts
}

// DailySendQuota reports how many gifts one sender sent to one recipient on
// the given day.
func (l *FriendGiftLedger) DailySendQuota(senderID, recipientID string, day uint64) SendQuota {
	l.mu.Lock()
	defer l.mu.Unlock()

	used := l.sendQuota[dailyQuotaKey(day, senderID, recipientID)]
	left := l.cfg.DailySendLimit - used
	if left < 0 {
		left = 0
	}
	return SendQuota{
		SenderID:    senderID,
		RecipientID: recipientID,
		Day:         day,
		Used:        used,
		Limit:       l.cfg.DailySendLimit,
		Left:        left,
	}
}

// DailyClaimQuota reports how many gifts one player claimed on the given day.
func (l *FriendGiftLedger) DailyClaimQuota(playerID string, day uint64) ClaimQuota {
	l.mu.Lock()
	defer l.mu.Unlock()

	used := l.claimQuota[claimQuotaKey(day, playerID)]
	left := l.cfg.DailyClaimLimit - used
	if left < 0 {
		left = 0
	}
	return ClaimQuota{
		PlayerID: playerID,
		Day:      day,
		Used:     used,
		Limit:    l.cfg.DailyClaimLimit,
		Left:     left,
	}
}

// PendingCount reports how many gifts are still sent and not terminal.
func (l *FriendGiftLedger) PendingCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Unclaimed
}

// TotalCount reports how many gift records the ledger retains.
func (l *FriendGiftLedger) TotalCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.gifts)
}

// ClaimedCount reports how many retained gifts are claimed.
func (l *FriendGiftLedger) ClaimedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Claimed
}

// ExpiredCount reports how many retained gifts are expired.
func (l *FriendGiftLedger) ExpiredCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Expired
}

// Prune removes terminal gift records in send order, up to PruneBudget per
// pass. Daily quota counters are not affected by pruning.
func (l *FriendGiftLedger) Prune() (PruneReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	budget := l.cfg.PruneBudget
	report := PruneReport{Generation: l.generation}
	dropped := make(map[string]struct{})
	removed := 0

	for removed < budget && l.terminal.Len() > 0 {
		candidate := heap.Pop(&l.terminal).(terminalCandidate)
		record, exists := l.gifts[candidate.id]
		if !exists || record.gift.Status == GiftSent {
			continue
		}

		dropped[candidate.id] = struct{}{}
		removed++
		l.stats.Gifts--
		switch record.gift.Status {
		case GiftClaimed:
			l.stats.Claimed--
		case GiftRevoked:
			l.stats.Revoked--
		case GiftExpired:
			l.stats.Expired--
		}
		delete(l.gifts, candidate.id)
	}

	if len(dropped) > 0 {
		for playerID, ids := range l.sentBy {
			l.sentBy[playerID] = filterGiftIDs(ids, dropped)
		}
		for playerID, ids := range l.receivedBy {
			l.receivedBy[playerID] = filterGiftIDs(ids, dropped)
		}
		l.giftOrder = filterGiftIDs(l.giftOrder, dropped)
	}

	report.Removed = removed
	report.Remaining = l.terminal.Len()
	report.Generation = l.generation
	l.lastPrune = report
	l.stats.PrunedTotal += int64(removed)
	l.stats.Generation = l.generation
	return report, nil
}

// LastExpire reports the outcome of the latest expiry pass.
func (l *FriendGiftLedger) LastExpire() ExpireReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastExpire
}

// LastPrune reports the outcome of the latest prune pass.
func (l *FriendGiftLedger) LastPrune() PruneReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastPrune
}

// Stats reports the counters of the gift ledger and quota index.
func (l *FriendGiftLedger) Stats() GiftStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Snapshot exports the gifts, day clock, quota index and counters as opaque
// bytes.
func (l *FriendGiftLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	payload := giftSnapshotPayload{
		Version:    snapshotVersion,
		Config:     l.cfg,
		Day:        l.day,
		Generation: l.generation,
		Sequence:   l.sequence,
		Gifts:      make([]Gift, 0, len(l.giftOrder)),
		SendQuota:  l.sendQuota,
		ClaimQuota: l.claimQuota,
		LastExpire: l.lastExpire,
		LastPrune:  l.lastPrune,
		Stats:      l.stats,
	}
	for _, id := range l.giftOrder {
		if record, exists := l.gifts[id]; exists {
			payload.Gifts = append(payload.Gifts, record.gift)
		}
	}

	return marshalGiftSnapshot(payload)
}

// Restore replaces the whole ledger with an opaque snapshot atomically. A
// malformed snapshot is rejected without changing the current ledger.
func (l *FriendGiftLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	var payload giftSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshotPayload(&payload); err != nil {
		return err
	}

	gifts := make(map[string]*giftRecord, len(payload.Gifts))
	giftOrder := make([]string, 0, len(payload.Gifts))
	sentBy := make(map[string][]string)
	receivedBy := make(map[string][]string)
	expiry := make(expiryQueue, 0, len(payload.Gifts))
	terminal := make(terminalQueue, 0, len(payload.Gifts))

	stats := payload.Stats
	stats.Gifts = len(payload.Gifts)
	stats.Unclaimed = 0
	stats.Claimed = 0
	stats.Revoked = 0
	stats.Expired = 0
	stats.Day = payload.Day
	stats.Generation = payload.Generation

	for _, gift := range payload.Gifts {
		giftCopy := gift
		gifts[giftCopy.GiftID] = &giftRecord{gift: giftCopy, order: giftCopy.Sequence}
		giftOrder = append(giftOrder, giftCopy.GiftID)
		sentBy[giftCopy.SenderID] = append(sentBy[giftCopy.SenderID], giftCopy.GiftID)
		receivedBy[giftCopy.RecipientID] = append(receivedBy[giftCopy.RecipientID], giftCopy.GiftID)

		switch giftCopy.Status {
		case GiftSent:
			stats.Unclaimed++
			expiry = append(expiry, expiryCandidate{
				id:       giftCopy.GiftID,
				expires:  giftCopy.Expires,
				sequence: giftCopy.Sequence,
			})
		case GiftClaimed:
			stats.Claimed++
			terminal = append(terminal, terminalCandidate{
				id:       giftCopy.GiftID,
				sequence: giftCopy.Sequence,
			})
		case GiftRevoked:
			stats.Revoked++
			terminal = append(terminal, terminalCandidate{
				id:       giftCopy.GiftID,
				sequence: giftCopy.Sequence,
			})
		case GiftExpired:
			stats.Expired++
			terminal = append(terminal, terminalCandidate{
				id:       giftCopy.GiftID,
				sequence: giftCopy.Sequence,
			})
		}
	}
	heap.Init(&expiry)
	heap.Init(&terminal)

	sendQuota := payload.SendQuota
	if sendQuota == nil {
		sendQuota = make(map[string]int)
	}
	claimQuota := payload.ClaimQuota
	if claimQuota == nil {
		claimQuota = make(map[string]int)
	}

	l.cfg = payload.Config
	l.day = payload.Day
	l.generation = payload.Generation
	l.sequence = payload.Sequence
	l.gifts = gifts
	l.giftOrder = giftOrder
	l.sentBy = sentBy
	l.receivedBy = receivedBy
	l.sendQuota = sendQuota
	l.claimQuota = claimQuota
	l.expiry = expiry
	l.terminal = terminal
	l.lastExpire = payload.LastExpire
	l.lastPrune = payload.LastPrune
	l.stats = stats
	return nil
}

func validateGiftRequest(req GiftRequest) error {
	if req.GiftID == "" || req.SenderID == "" || req.RecipientID == "" ||
		req.Item == "" || req.Quantity <= 0 {
		return ErrInvalidArgument
	}
	if req.SenderID == req.RecipientID {
		return ErrSamePlayer
	}
	return nil
}

func (l *FriendGiftLedger) claimLocked(giftID, recipientID string) (Gift, error) {
	record, exists := l.gifts[giftID]
	if !exists {
		return Gift{}, ErrGiftMissing
	}
	if record.gift.RecipientID != recipientID {
		return Gift{}, ErrNotRecipient
	}
	if record.gift.Status != GiftSent {
		return Gift{}, ErrGiftState
	}
	if record.gift.Expires <= l.day {
		return Gift{}, ErrGiftExpired
	}
	key := claimQuotaKey(l.day, recipientID)
	if l.claimQuota[key] >= l.cfg.DailyClaimLimit {
		return Gift{}, ErrClaimQuota
	}

	l.commitClaimLocked(record)
	return record.gift, nil
}

func (l *FriendGiftLedger) commitSendLocked(req GiftRequest) Gift {
	l.sequence++
	gift := Gift{
		GiftID:      req.GiftID,
		SenderID:    req.SenderID,
		RecipientID: req.RecipientID,
		Item:        req.Item,
		Quantity:    req.Quantity,
		Day:         l.day,
		Expires:     l.day + l.cfg.GiftTTL,
		Status:      GiftSent,
		Sequence:    l.sequence,
		Generation:  l.generation,
	}
	record := &giftRecord{gift: gift, order: l.sequence}
	l.gifts[gift.GiftID] = record
	l.giftOrder = append(l.giftOrder, gift.GiftID)
	l.sentBy[gift.SenderID] = append(l.sentBy[gift.SenderID], gift.GiftID)
	l.receivedBy[gift.RecipientID] = append(l.receivedBy[gift.RecipientID], gift.GiftID)
	l.sendQuota[dailyQuotaKey(l.day, gift.SenderID, gift.RecipientID)]++
	heap.Push(&l.expiry, expiryCandidate{
		id:       gift.GiftID,
		expires:  gift.Expires,
		sequence: gift.Sequence,
	})

	l.stats.Gifts++
	l.stats.Unclaimed++
	l.stats.SentTotal++
	l.stats.Day = l.day
	l.stats.Generation = l.generation
	return gift
}

func (l *FriendGiftLedger) commitClaimLocked(record *giftRecord) {
	record.gift.Status = GiftClaimed
	gift := record.gift
	l.claimQuota[claimQuotaKey(l.day, gift.RecipientID)]++
	heap.Push(&l.terminal, terminalCandidate{
		id:       gift.GiftID,
		sequence: gift.Sequence,
	})

	l.stats.Unclaimed--
	l.stats.Claimed++
	l.stats.ClaimedTotal++
	l.stats.Day = l.day
	l.stats.Generation = l.generation
}

func dailyQuotaKey(day uint64, senderID, recipientID string) string {
	return encodeDailyKey(day, senderID, recipientID)
}

func claimQuotaKey(day uint64, playerID string) string {
	return encodeDailyKey(day, playerID)
}

func encodeDailyKey(day uint64, parts ...string) string {
	key := strconv.FormatUint(day, 10)
	for _, part := range parts {
		key += "|" + strconv.Itoa(len(part)) + ":" + part
	}
	return key
}

func filterGiftIDs(ids []string, dropped map[string]struct{}) []string {
	write := 0
	for _, id := range ids {
		if _, ok := dropped[id]; ok {
			continue
		}
		ids[write] = id
		write++
	}
	for i := write; i < len(ids); i++ {
		ids[i] = ""
	}
	return ids[:write]
}

func validateSnapshotPayload(payload *giftSnapshotPayload) error {
	if payload.Version != snapshotVersion || !validGiftConfig(payload.Config) ||
		payload.Generation == 0 {
		return ErrBadSnapshot
	}

	seenIDs := make(map[string]struct{}, len(payload.Gifts))
	var maxSequence uint64
	for _, gift := range payload.Gifts {
		if gift.GiftID == "" || gift.SenderID == "" || gift.RecipientID == "" ||
			gift.Item == "" || gift.Quantity <= 0 {
			return ErrBadSnapshot
		}
		if gift.SenderID == gift.RecipientID {
			return ErrBadSnapshot
		}
		switch gift.Status {
		case GiftSent, GiftClaimed, GiftRevoked, GiftExpired:
		default:
			return ErrBadSnapshot
		}
		if gift.Sequence == 0 || gift.Generation == 0 || gift.Expires < gift.Day {
			return ErrBadSnapshot
		}
		if gift.Sequence > payload.Sequence {
			return ErrBadSnapshot
		}
		if _, duplicated := seenIDs[gift.GiftID]; duplicated {
			return ErrBadSnapshot
		}
		seenIDs[gift.GiftID] = struct{}{}
		if gift.Sequence > maxSequence {
			maxSequence = gift.Sequence
		}
	}
	if payload.Sequence < maxSequence {
		return ErrBadSnapshot
	}

	for _, used := range payload.SendQuota {
		if used < 0 {
			return ErrBadSnapshot
		}
	}
	for _, used := range payload.ClaimQuota {
		if used < 0 {
			return ErrBadSnapshot
		}
	}
	if payload.Stats.SentTotal < int64(len(payload.Gifts)) ||
		payload.Stats.ClaimedTotal < 0 || payload.Stats.RevokedTotal < 0 ||
		payload.Stats.ExpiredTotal < 0 || payload.Stats.PrunedTotal < 0 {
		return ErrBadSnapshot
	}
	return nil
}

// giftSnapshotPayload is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the daily quota keys or the expiry
// cursor directly.
type giftSnapshotPayload struct {
	Version    int
	Config     GiftConfig
	Day        uint64
	Generation uint64
	Sequence   uint64
	Gifts      []Gift
	SendQuota  map[string]int
	ClaimQuota map[string]int
	LastExpire ExpireReport
	LastPrune  PruneReport
	Stats      GiftStats
}

// validGiftConfig reports whether the bounds are usable.
func validGiftConfig(cfg GiftConfig) bool {
	return cfg.MaxGifts > 0 &&
		cfg.DailySendLimit > 0 &&
		cfg.DailyClaimLimit > 0 &&
		cfg.GiftTTL > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.ExpireBudget > 0 &&
		cfg.PruneBudget > 0
}

// marshalGiftSnapshot encodes a snapshot.
func marshalGiftSnapshot(payload giftSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}
